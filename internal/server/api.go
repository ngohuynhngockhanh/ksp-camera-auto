package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/bulk"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/importer"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mediaexport"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/shinobi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

// openCamera defaults to camera.Open and may be swapped in package tests to
// exercise HTTP handlers with deterministic mock camera.Camera stubs.
var openCamera = camera.Open

// exportJob is the observable state of one chunked playback export, keyed by
// the client-chosen job id (&job= on /api/playback). The review page polls
// /api/export-progress with the same id to draw a MEGA-style in-page progress
// bar — a plain navigation download gives the page no visibility otherwise.
type exportJob struct {
	Done, Total int
	Phase       string // "start" | "fetch" | "concat" | "send" | "done" | "error"
	Error       string
	updated     time.Time
}

var (
	exportJobsMu sync.Mutex
	exportJobs   = map[string]*exportJob{}
)

// setExportJob updates (creating if needed) a job under the lock and prunes
// stale entries so the map can't grow unboundedly.
func setExportJob(id string, f func(*exportJob)) {
	exportJobsMu.Lock()
	defer exportJobsMu.Unlock()
	j := exportJobs[id]
	if j == nil {
		j = &exportJob{Phase: "start"}
		exportJobs[id] = j
	}
	f(j)
	j.updated = time.Now()
	for k, v := range exportJobs {
		if time.Since(v.updated) > 10*time.Minute {
			delete(exportJobs, k)
		}
	}
}

// handleExportProgress handles GET /api/export-progress?job= — the polling
// side of the in-page download progress bar.
func (s *Server) handleExportProgress(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("job")
	exportJobsMu.Lock()
	j, ok := exportJobs[id]
	var cp exportJob
	if ok {
		cp = *j
	}
	exportJobsMu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, "job not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"done": cp.Done, "total": cp.Total, "phase": cp.Phase, "error": cp.Error})
}

// reqTimeout resolves a per-request device timeout: the request's
// timeoutSeconds (clamped to 5..600s) if given, else the configured default.
// The user can wait for slow NVRs by raising it from the web UI.
func (s *Server) reqTimeout(sec int) time.Duration {
	if sec <= 0 {
		sec = s.cfg.Defaults.TimeoutSeconds
	}
	if sec < 5 {
		sec = 5
	}
	if sec > 600 {
		sec = 600
	}
	return time.Duration(sec) * time.Second
}

// deviceView is the JSON projection of config.Device sent to the (already
// authenticated) web UI. Password is included in plain text — deliberately,
// at the operator's request, so the fleet's stored credentials can be seen
// without a blind reset — but this only ever reaches a session that already
// passed login, the same trust boundary every other admin action here relies
// on (ChangePassword, network/Wi-Fi config, etc.).
type deviceView struct {
	ID                  string        `json:"id"`
	Name                string        `json:"name"`
	Host                string        `json:"host"`
	Port                int           `json:"port"`
	RTSPPort            int           `json:"rtspPort,omitempty"`
	Vendor              config.Vendor `json:"vendor"`
	Username            string        `json:"username"`
	Password            string        `json:"password"`
	Proxy               string        `json:"proxy,omitempty"`
	HasProxyAuth        bool          `json:"hasProxyAuth,omitempty"`
	SerialNumber        string        `json:"serialNumber,omitempty"`
	Model               string        `json:"model,omitempty"`
	NVRID               string        `json:"nvrId,omitempty"`
	NVRChannel          int           `json:"nvrChannel,omitempty"`
	NVRName             string        `json:"nvrName,omitempty"`
	ChannelName         string        `json:"channelName,omitempty"`
	NoStorage           bool          `json:"noStorage,omitempty"`
	IsNVR               bool          `json:"isNvr,omitempty"`
	NVRWatchdog         bool          `json:"nvrWatchdog,omitempty"`
	NVRSyncTimeFromHost bool          `json:"nvrSyncTimeFromHost,omitempty"`
	Tags                []string      `json:"tags,omitempty"`
}

func toView(d config.Device) deviceView {
	var tags []string
	if len(d.Tags) > 0 {
		tags = append([]string(nil), d.Tags...)
	}
	return deviceView{
		ID:                  d.ID,
		Name:                d.Name,
		Host:                d.Host,
		Port:                d.Port,
		RTSPPort:            d.RTSPPort,
		Vendor:              d.Vendor,
		Username:            d.Username,
		Password:            d.Password,
		Proxy:               proxy.RedactURL(d.Proxy),
		HasProxyAuth:        proxy.HasPassword(d.Proxy),
		SerialNumber:        d.SerialNumber,
		Model:               d.Model,
		NVRID:               d.NVRID,
		NVRChannel:          d.NVRChannel,
		NVRName:             d.NVRName,
		ChannelName:         d.ChannelName,
		NoStorage:           d.NoStorage,
		IsNVR:               d.IsNVR,
		NVRWatchdog:         d.NVRWatchdog,
		NVRSyncTimeFromHost: d.NVRSyncTimeFromHost,
		Tags:                tags,
	}
}

// writeJSON encodes v as the response body with the given status code.
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if v == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// Headers are already sent; nothing more to do but log.
		log.Printf("encode response: %v", err)
	}
}

// writeErr writes a {"error": msg} JSON body.
func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// handleCameras handles GET (list inventory) and POST (add/update a camera).
func (s *Server) handleCameras(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleCamerasList(w, r)
	case http.MethodPost:
		s.handleCamerasUpsert(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleCamerasList(w http.ResponseWriter, r *http.Request) {
	devices := s.inv.List()
	redactSecrets := s.sessionRole(r) == "viewer"
	out := make([]deviceView, 0, len(devices))
	for _, d := range devices {
		v := toView(d)
		if redactSecrets {
			v.Password = ""
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// cameraUpsertReq is the body of POST /api/cameras.
type cameraUpsertReq struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Host     string        `json:"host"`
	Port     int           `json:"port"`
	RTSPPort *int          `json:"rtspPort,omitempty"`
	Vendor   config.Vendor `json:"vendor"`
	Username string        `json:"username"`
	Password string        `json:"password"`
	Proxy    *string       `json:"proxy,omitempty"`
	IsNVR    *bool         `json:"isNvr,omitempty"`
	Tags     *[]string     `json:"tags,omitempty"`
}

func (s *Server) handleCamerasUpsert(w http.ResponseWriter, r *http.Request) {
	var req cameraUpsertReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	req.Host = strings.TrimSpace(req.Host)
	req.Username = strings.TrimSpace(req.Username)
	if req.Host == "" {
		writeErr(w, http.StatusBadRequest, "host is required")
		return
	}
	if !config.IsValidVendor(req.Vendor) {
		writeErr(w, http.StatusBadRequest, "vendor must be dahua, hikvision, tiandy, raysharp, xiongmai, tvt, seetong, uniview, tplink or onvif")
		return
	}
	if req.Port == 0 {
		req.Port = s.cfg.Defaults.DefaultPortForVendor(req.Vendor)
	}
	// A scan submits no ID. Reuse the existing host's stable ID so changing a
	// discovered port (for example 8888 -> 37777) updates the old row instead
	// of creating a second inventory entry. Explicit IDs keep edit semantics.
	matchedByHost := false
	var existing config.Device
	existingOK := false
	if req.ID != "" {
		existing, existingOK = s.inv.Get(req.ID)
	} else if existing, existingOK = s.inv.FindByHost(req.Host, req.Port); existingOK {
		req.ID = existing.ID
		matchedByHost = true
	}
	if req.Username == "" {
		if existingOK && existing.Username != "" {
			req.Username = existing.Username
		} else {
			req.Username = s.cfg.Defaults.Username
		}
	}
	if req.Password == "" {
		// Editing an existing camera with a blank password keeps the stored one
		// (so users can fix the name/username without re-typing the password);
		// a brand-new camera falls back to the configured default.
		if existingOK && existing.Password != "" {
			req.Password = existing.Password
		} else {
			req.Password = s.cfg.Defaults.Password
		}
	}
	if matchedByHost && req.Name == "" {
		// An absent model/name in a discovery result should not erase the
		// operator's existing inventory label.
		req.Name = existing.Name
	}

	d := config.Device{
		ID:       req.ID,
		Name:     req.Name,
		Host:     req.Host,
		Port:     req.Port,
		Vendor:   req.Vendor,
		Username: req.Username,
		Password: req.Password,
	}
	// The NVR link fields aren't in this form — preserve them when editing an
	// existing device so a name/password edit doesn't wipe the fallback mapping.
	id := d.ID
	if id == "" {
		id = fmt.Sprintf("%s:%d", d.Host, d.Port)
	}
	var existingByID config.Device
	if ex, ok := s.inv.Get(id); ok {
		existingByID = ex
		d.NVRID, d.NVRChannel, d.NVRName, d.NoStorage, d.IsNVR = ex.NVRID, ex.NVRChannel, ex.NVRName, ex.NoStorage, ex.IsNVR
		d.NVRWatchdog, d.NVRSyncTimeFromHost = ex.NVRWatchdog, ex.NVRSyncTimeFromHost
		d.ChannelName = ex.ChannelName
		d.SerialNumber = ex.SerialNumber
		d.Model = ex.Model
		d.RTSPPort = ex.RTSPPort
		d.Proxy = ex.Proxy
		if len(ex.Tags) > 0 {
			d.Tags = append([]string(nil), ex.Tags...)
		}
	} else if existingOK {
		existingByID = existing
		d.RTSPPort = existing.RTSPPort
		d.Proxy = existing.Proxy
		if len(existing.Tags) > 0 {
			d.Tags = append([]string(nil), existing.Tags...)
		}
	}
	if req.RTSPPort != nil {
		if *req.RTSPPort < 0 || *req.RTSPPort > 65535 {
			writeErr(w, http.StatusBadRequest, "rtspPort must be between 0 and 65535")
			return
		}
		d.RTSPPort = *req.RTSPPort
	}
	if req.Proxy != nil {
		submittedProxy := strings.TrimSpace(*req.Proxy)
		mergedProxy, err := proxy.MergePreservedPassword(submittedProxy, existingByID.Proxy)
		if err != nil {
			writeErr(w, http.StatusBadRequest, proxy.SanitizeString(err.Error(), submittedProxy, existingByID.Proxy))
			return
		}
		if err := proxy.ValidateDeviceProxy(mergedProxy); err != nil {
			writeErr(w, http.StatusBadRequest, proxy.SanitizeString(err.Error(), mergedProxy))
			return
		}
		d.Proxy = strings.TrimSpace(mergedProxy)
	}
	if req.IsNVR != nil {
		d.IsNVR = *req.IsNVR
	}
	if req.Tags != nil {
		seen := make(map[string]struct{}, len(*req.Tags))
		clean := make([]string, 0, len(*req.Tags))
		for _, rawTag := range *req.Tags {
			tag := strings.TrimSpace(rawTag)
			if tag == "" {
				continue
			}
			if _, dup := seen[tag]; dup {
				continue
			}
			seen[tag] = struct{}{}
			clean = append(clean, tag)
		}
		d.Tags = clean
	}
	if err := s.inv.Upsert(d); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.events != nil {
		s.events.SyncInventory()
	}
	if s.mqttRelay != nil {
		s.mqttRelay.PublishInventoryNow()
	}
	// Upsert derives the ID (host:port) for new entries; mirror that so we
	// echo back the saved device rather than an empty lookup.
	if d.ID == "" {
		d.ID = d.Addr()
	}
	saved, _ := s.inv.Get(d.ID)
	writeJSON(w, http.StatusOK, toView(saved))
}

// importReq is the body of POST /api/import (Shinobi monitor JSON).
type importReq struct {
	JSON      string `json:"json"`
	HikPort   int    `json:"hikPort"`
	DahuaPort int    `json:"dahuaPort"`
}

// handleImport parses a Shinobi monitor config, auto-detecting vendor +
// credentials from each RTSP URL, and adds the cameras to the inventory.
func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req importReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.HikPort == 0 {
		req.HikPort = s.cfg.Defaults.HikvisionPort
	}
	if req.DahuaPort == 0 {
		req.DahuaPort = s.cfg.Defaults.DahuaPort
	}
	res, err := importer.ParseShinobi([]byte(req.JSON), req.HikPort, req.DahuaPort)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	added := make([]deviceView, 0, len(res.Devices))
	for _, d := range res.Devices {
		id := d.ID
		if id == "" {
			id = d.Addr()
		}
		if ex, ok := s.inv.Get(id); ok {
			d.Proxy = ex.Proxy
		} else if ex, ok := s.inv.FindByHost(d.Host, d.Port); ok {
			d.Proxy = ex.Proxy
		}
		if err := s.inv.Upsert(d); err != nil {
			continue
		}
		if d.ID == "" {
			d.ID = d.Addr()
		}
		if saved, ok := s.inv.Get(d.ID); ok {
			added = append(added, toView(saved))
		}
	}
	if len(added) > 0 {
		if s.events != nil {
			s.events.SyncInventory()
		}
		if s.mqttRelay != nil {
			s.mqttRelay.PublishInventoryNow()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": added, "skipped": res.Skipped})
}

// passwordReq is the body of POST /api/password.
type passwordReq struct {
	DeviceIDs      []string `json:"deviceIds"`
	NewUsername    string   `json:"newUsername"`
	NewPassword    string   `json:"newPassword"`
	TimeoutSeconds int      `json:"timeoutSeconds"`
}

// handlePassword changes the password on a set of devices, one at a time,
// streaming progress like /api/apply. On success it updates the stored
// credential in lock-step so the tool keeps working (no lockout).
func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req passwordReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if len(req.DeviceIDs) == 0 {
		writeErr(w, http.StatusBadRequest, "deviceIds is required")
		return
	}
	if req.NewUsername == "" {
		req.NewUsername = s.cfg.Defaults.Username
	}
	if req.NewPassword == "" {
		req.NewPassword = s.cfg.Defaults.NewPassword
	}

	// Auto-backup current credentials of target devices before changing passwords
	targetDevices := make([]config.Device, 0, len(req.DeviceIDs))
	for _, id := range req.DeviceIDs {
		if d, ok := s.inv.Get(id); ok {
			targetDevices = append(targetDevices, d)
		}
	}
	_ = s.savePasswordBackup(targetDevices)

	to := s.reqTimeout(req.TimeoutSeconds)
	ctx, cancel := context.WithTimeout(r.Context(), to*time.Duration(len(req.DeviceIDs)+1))
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	emit := func(ev bulk.Event) {
		if r.Context().Err() != nil {
			return
		}
		b, err := json.Marshal(ev)
		if err != nil {
			return
		}
		if _, err := w.Write([]byte("data: " + string(b) + "\n\n")); err != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}

	changedHosts := make(map[string]bool)
	total := len(req.DeviceIDs)
	for i, id := range req.DeviceIDs {
		if ctx.Err() != nil {
			break
		}
		d, ok := s.inv.Get(id)
		emit(bulk.Event{Type: "device_start", DeviceID: id, Name: d.Name, Host: d.Host, Index: i + 1, Total: total})
		if !ok {
			emit(bulk.Event{Type: "device_done", DeviceID: id, OK: false, Err: "không có trong kho"})
			continue
		}

		// If a previous channel on the same physical host:port already updated the device password in this run,
		// avoid dialling with the old credentials. Just update inventory and report OK.
		hostKey := d.Addr()
		if changedHosts[hostKey] {
			d.Username, d.Password = req.NewUsername, req.NewPassword
			_ = s.inv.Upsert(d)
			emit(bulk.Event{Type: "step", DeviceID: id, Name: d.Name, Step: "đổi mật khẩu", Detail: "OK — đã cập nhật kho (chung thiết bị)", OK: true})
			emit(bulk.Event{Type: "device_done", DeviceID: id, Name: d.Name, OK: true})
			continue
		}

		cam, err := camera.Open(ctx, d, to)
		if err != nil {
			emit(bulk.Event{Type: "device_done", DeviceID: id, Name: d.Name, OK: false, Err: err.Error()})
			continue
		}
		err = cam.ChangePassword(ctx, req.NewUsername, req.NewPassword)
		cam.Close()
		if err != nil {
			emit(bulk.Event{Type: "step", DeviceID: id, Name: d.Name, Step: "đổi mật khẩu", OK: false, Err: err.Error()})
			emit(bulk.Event{Type: "device_done", DeviceID: id, Name: d.Name, OK: false, Err: err.Error()})
			continue
		}
		changedHosts[hostKey] = true

		// Update the stored credential so we can still connect. Re-read the
		// entry first: Open() may have just hard-set a fallback DVRIP port
		// (OnDahuaPortFallback) and the local d predates that.
		if cur, ok := s.inv.Get(id); ok {
			d = cur
		}
		d.Username, d.Password = req.NewUsername, req.NewPassword
		_ = s.inv.Upsert(d)

		// Sync all sibling inventory entries sharing the same host:port
		for _, sib := range s.inv.List() {
			if sib.Host == d.Host && sib.Port == d.Port {
				sib.Username, sib.Password = req.NewUsername, req.NewPassword
				_ = s.inv.Upsert(sib)
			}
		}

		emit(bulk.Event{Type: "step", DeviceID: id, Name: d.Name, Step: "đổi mật khẩu", Detail: "OK — đã cập nhật kho", OK: true})
		emit(bulk.Event{Type: "device_done", DeviceID: id, Name: d.Name, OK: true})
	}
	emit(bulk.Event{Type: "done"})
}

// handlePasswordBackup returns status of the latest password backup.
func (s *Server) handlePasswordBackup(w http.ResponseWriter, r *http.Request) {
	backup, err := s.loadPasswordBackup()
	if err != nil || len(backup.Items) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"hasBackup": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"hasBackup": true,
		"timestamp": backup.Timestamp,
		"count":     len(backup.Items),
	})
}

// handlePasswordRestore restores passwords from the latest password backup file.
func (s *Server) handlePasswordRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	backup, err := s.loadPasswordBackup()
	if err != nil || len(backup.Items) == 0 {
		writeErr(w, http.StatusBadRequest, "không tìm thấy bản sao lưu mật khẩu nào")
		return
	}

	to := s.reqTimeout(0)
	ctx, cancel := context.WithTimeout(r.Context(), to*time.Duration(len(backup.Items)+1))
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	emit := func(ev bulk.Event) {
		if r.Context().Err() != nil {
			return
		}
		b, err := json.Marshal(ev)
		if err != nil {
			return
		}
		if _, err := w.Write([]byte("data: " + string(b) + "\n\n")); err != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}

	changedHosts := make(map[string]bool)
	total := len(backup.Items)
	for i, item := range backup.Items {
		if ctx.Err() != nil {
			break
		}
		d, ok := s.inv.Get(item.DeviceID)
		if !ok {
			// Find by host:port
			if found, okFound := s.inv.FindByHost(item.Host, item.Port); okFound {
				d = found
				ok = true
			}
		}
		emit(bulk.Event{Type: "device_start", DeviceID: item.DeviceID, Name: item.Name, Host: item.Host, Index: i + 1, Total: total})
		if !ok {
			emit(bulk.Event{Type: "device_done", DeviceID: item.DeviceID, OK: false, Err: "không có trong kho"})
			continue
		}

		hostKey := d.Addr()
		if changedHosts[hostKey] {
			d.Username, d.Password = item.Username, item.Password
			_ = s.inv.Upsert(d)
			emit(bulk.Event{Type: "step", DeviceID: item.DeviceID, Name: d.Name, Step: "khôi phục mật khẩu", Detail: "OK — đã khôi phục kho (chung thiết bị)", OK: true})
			emit(bulk.Event{Type: "device_done", DeviceID: item.DeviceID, Name: d.Name, OK: true})
			continue
		}

		cam, err := camera.Open(ctx, d, to)
		if err != nil {
			emit(bulk.Event{Type: "device_done", DeviceID: item.DeviceID, Name: d.Name, OK: false, Err: err.Error()})
			continue
		}
		err = cam.ChangePassword(ctx, item.Username, item.Password)
		cam.Close()
		if err != nil {
			emit(bulk.Event{Type: "step", DeviceID: item.DeviceID, Name: d.Name, Step: "khôi phục mật khẩu", OK: false, Err: err.Error()})
			emit(bulk.Event{Type: "device_done", DeviceID: item.DeviceID, Name: d.Name, OK: false, Err: err.Error()})
			continue
		}
		changedHosts[hostKey] = true

		if cur, ok := s.inv.Get(item.DeviceID); ok {
			d = cur
		}
		d.Username, d.Password = item.Username, item.Password
		_ = s.inv.Upsert(d)

		for _, sib := range s.inv.List() {
			if sib.Host == d.Host && sib.Port == d.Port {
				sib.Username, sib.Password = item.Username, item.Password
				_ = s.inv.Upsert(sib)
			}
		}

		emit(bulk.Event{Type: "step", DeviceID: item.DeviceID, Name: d.Name, Step: "khôi phục mật khẩu", Detail: "OK — đã khôi phục kho", OK: true})
		emit(bulk.Event{Type: "device_done", DeviceID: item.DeviceID, Name: d.Name, OK: true})
	}
	emit(bulk.Event{Type: "done"})
}

// idReq is a body carrying only a device ID, used by delete/probe.
type idReq struct {
	ID             string `json:"id"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

// handleCamerasDelete handles POST /api/cameras/delete.
func (s *Server) handleCamerasDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req idReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.ID == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}
	if err := s.inv.Delete(req.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.events != nil {
		s.events.SyncInventory()
	}
	if s.mqttRelay != nil {
		s.mqttRelay.PublishInventoryNow()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type idsReq struct {
	IDs []string `json:"ids"`
}

// handleCamerasDeleteBulk handles POST /api/cameras/delete-bulk.
func (s *Server) handleCamerasDeleteBulk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req idsReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	deleted, skipped, err := s.inv.DeleteMany(req.IDs)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if deleted > 0 {
		if s.events != nil {
			s.events.SyncInventory()
		}
		if s.mqttRelay != nil {
			s.mqttRelay.PublishInventoryNow()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "deleted": deleted, "skipped": skipped,
	})
}

type probeView struct {
	Streams      []camera.StreamInfo `json:"streams"`
	SerialNumber string              `json:"serialNumber,omitempty"`
	Model        string              `json:"model,omitempty"`
	Port         int                 `json:"port"`
}

// handleProbe handles POST /api/probe: connect to a device and read back its
// current stream settings plus a Dahua serial number when the verified port
// remains 37777.
func (s *Server) handleProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req idReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	d, ok := s.inv.Get(req.ID)
	if !ok {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}

	to := s.reqTimeout(req.TimeoutSeconds)
	ctx, cancel := context.WithTimeout(r.Context(), to)
	defer cancel()

	cam, err := openCamera(ctx, d, to)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer cam.Close()

	info, err := cam.Probe(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}

	// Open may have verified the known KBVision 8888 fallback and persisted
	// that port. Re-read before reporting identity so the UI always shows the
	// actual saved port, never the stale value from the request lookup.
	if current, found := s.inv.Get(req.ID); found {
		d = current
	}
	if (d.Vendor == config.VendorDahua && d.Port == 37777) || d.Vendor != config.VendorDahua {
		dirty := false
		if identity, supported := cam.(camera.DeviceIdentity); supported {
			if serial, serialErr := identity.GetSerialNumber(ctx); serialErr == nil && strings.TrimSpace(serial) != "" {
				serial = strings.TrimSpace(serial)
				if d.SerialNumber != serial {
					d.SerialNumber = serial
					dirty = true
				}
			}
		}
		if telem, supported := cam.(camera.SystemTelemetryDevice); supported {
			if tel, telErr := telem.GetSystemTelemetry(ctx); telErr == nil {
				if model := strings.TrimSpace(tel.DeviceType); model != "" && d.Model != model {
					d.Model = model
					dirty = true
				}
				if d.SerialNumber == "" {
					if sn := strings.TrimSpace(tel.SerialNumber); sn != "" {
						d.SerialNumber = sn
						dirty = true
					}
				}
			}
		}
		if dirty {
			if err := s.inv.Upsert(d); err != nil {
				log.Printf("%s %s: save probe identity: %v", d.Vendor, d.ID, err)
			}
		}
	}
	writeJSON(w, http.StatusOK, probeView{Streams: info, SerialNumber: d.SerialNumber, Model: d.Model, Port: d.Port})
}

// handleFPSCapability returns a safe per-stream FPS ceiling. Vendor
// capability errors are swallowed by the camera adapter and reported as a
// fallback source, so opening the editor never fails just because caps do.
func (s *Server) handleFPSCapability(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID             string `json:"id"`
		Channel        int    `json:"channel"`
		Stream         int    `json:"stream"`
		Width          int    `json:"width"`
		Height         int    `json:"height"`
		Codec          string `json:"codec"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.ID == "" || req.Channel < 0 || req.Stream < 0 || req.Stream > 2 {
		writeErr(w, http.StatusBadRequest, "id, channel and stream are required")
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()
	fps, ok := cam.(camera.FPSSettings)
	if !ok {
		writeErr(w, http.StatusBadRequest, "camera này không hỗ trợ chỉnh FPS")
		return
	}
	cap, err := fps.GetFPSCapability(ctx, req.Channel, req.Stream, req.Width, req.Height, req.Codec)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cap)
}

// openDeviceCamera resolves id from the inventory and opens a Camera with
// the request's (or default) timeout, writing a JSON error and returning
// ok=false on any failure. Callers must Close() the returned camera when
// ok is true.
func (s *Server) openDeviceCamera(w http.ResponseWriter, r *http.Request, id string, timeoutSeconds int) (cam camera.Camera, ctx context.Context, cancel context.CancelFunc, ok bool) {
	d, found := s.inv.Get(id)
	if !found {
		writeErr(w, http.StatusNotFound, "device not found")
		return nil, nil, nil, false
	}
	to := s.reqTimeout(timeoutSeconds)
	ctx, cancel = context.WithTimeout(r.Context(), to)
	cam, err := openCamera(ctx, d, to)
	if err != nil {
		cancel()
		writeErr(w, http.StatusBadGateway, err.Error())
		return nil, nil, nil, false
	}
	return cam, ctx, cancel, true
}

// openDeviceCameraForChannel opens a device for a channel-scoped operation
// (PTZ, PTZ presets, Imou PTZ extras) and returns the effective 0-based channel.
//   - Virtual per-channel NVR entries (IsNVR=false, NVRID="", NVRChannel>1) map
//     channel=0 to NVRChannel-1 via Device.ResolveChannel.
//   - Virtual linked entries (NVRID!="" with same host as parent NVR) route
//     directly to the parent NVR on NVRChannel-1.
//   - Standalone NVR-linked cameras try direct first and fall back to the parent
//     NVR on NVRChannel-1 if direct connection fails.
func (s *Server) openDeviceCameraForChannel(w http.ResponseWriter, r *http.Request, id string, reqChannel, timeoutSeconds int) (cam camera.Camera, effChannel int, ctx context.Context, cancel context.CancelFunc, ok bool) {
	d, found := s.inv.Get(id)
	if !found {
		writeErr(w, http.StatusNotFound, "device not found")
		return nil, 0, nil, nil, false
	}
	src := d
	effChannel = d.ResolveChannel(reqChannel)
	var fallbackNVR *config.Device
	if d.NVRID != "" && d.NVRID != d.ID && d.NVRChannel > 0 {
		if nvr, hasNVR := s.inv.Get(d.NVRID); hasNVR {
			if strings.EqualFold(strings.TrimSpace(d.Host), strings.TrimSpace(nvr.Host)) {
				src = nvr
				effChannel = d.NVRChannel - 1
			} else {
				nvrCopy := nvr
				fallbackNVR = &nvrCopy
			}
		}
	}
	to := s.reqTimeout(timeoutSeconds)
	ctx, cancel = context.WithTimeout(r.Context(), to)
	cam, err := openCamera(ctx, src, to)
	if err != nil && fallbackNVR != nil {
		if nvrCam, nvrErr := openCamera(ctx, *fallbackNVR, to); nvrErr == nil {
			cam = nvrCam
			effChannel = d.NVRChannel - 1
			err = nil
		}
	}
	if err != nil {
		cancel()
		writeErr(w, http.StatusBadGateway, err.Error())
		return nil, 0, nil, nil, false
	}
	return cam, effChannel, ctx, cancel, true
}

// nvrDeviceFrom builds an NVR config.Device from a scan/link request, defaulting
// the port (per-vendor: Dahua's DVRIP port or Hik's ISAPI port) and carrying an
// existing stored password when the field is blank. vendor is whatever the
// request specified (see nvrScanReq.Vendor/nvrLinkReq.NVR.Vendor); an empty or
// unrecognized value falls back to VendorDahua, which is the ONLY vendor this
// endpoint supported before Hik NVR scanning existed — so old requests that
// never set the field (the frontend doesn't send it yet) keep behaving
// byte-identically to before this method grew a vendor parameter.
func (s *Server) nvrDeviceFrom(host string, port int, user, pass, name string, vendor config.Vendor) config.Device {
	if !config.IsValidVendor(vendor) {
		vendor = config.VendorDahua
	}
	if port == 0 {
		port = s.cfg.Defaults.DefaultPortForVendor(vendor)
	}
	if user == "" {
		user = s.cfg.Defaults.Username
	}
	id := fmt.Sprintf("%s:%d", host, port)
	if pass == "" {
		if ex, ok := s.inv.Get(id); ok && ex.Password != "" {
			pass = ex.Password
		} else {
			pass = s.cfg.Defaults.Password
		}
	}
	return config.Device{ID: id, Name: name, Host: host, Port: port, Vendor: vendor, Username: user, Password: pass, IsNVR: true}
}

type nvrScanReq struct {
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Username       string `json:"username"`
	Password       string `json:"password"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	// Vendor is optional and additive: omitted/empty defaults to
	// VendorDahua (nvrDeviceFrom's fallback), so existing callers that never
	// send it keep scanning a Dahua NVR exactly as before. Set to
	// "hikvision" to scan a Hik NVR's InputProxy channels instead.
	Vendor config.Vendor `json:"vendor,omitempty"`
}

type nvrScanRow struct {
	NVRChannel          int    `json:"nvrChannel"` // 1-based
	NVRCamIP            string `json:"nvrCamIP"`
	NVRCamName          string `json:"nvrCamName"`
	Enable              bool   `json:"enable"`
	SuggestedCameraID   string `json:"suggestedCameraId"`
	SuggestedCameraName string `json:"suggestedCameraName"`
	NoStorage           bool   `json:"noStorage"`
}

func (s *Server) handleNVRChannels(w http.ResponseWriter, r *http.Request) {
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
	lister, ok := cam.(camera.RemoteDeviceLister)
	if !ok {
		writeErr(w, http.StatusBadRequest, "thiết bị không hỗ trợ danh sách kênh NVR")
		return
	}
	channels, err := lister.GetRemoteDevices(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": channels})
}

func (s *Server) handleNVRHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := r.URL.Query().Get("id")
	if d, ok := s.inv.Get(id); !ok || !d.IsNVR {
		writeErr(w, http.StatusNotFound, "không tìm thấy đầu ghi")
		return
	}
	if report, ok := s.nvrWatch.get(id); ok {
		writeJSON(w, http.StatusOK, report)
		return
	}
	s.nvrWatch.check(id, true)
	report, _ := s.nvrWatch.get(id)
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleNVRHealthCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if d, ok := s.inv.Get(req.ID); !ok || !d.IsNVR {
		writeErr(w, http.StatusNotFound, "không tìm thấy đầu ghi")
		return
	}
	s.nvrWatch.check(req.ID, true)
	report, _ := s.nvrWatch.get(req.ID)
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleNVRWatchdog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID               string `json:"id"`
		Enabled          bool   `json:"enabled"`
		SyncTimeFromHost bool   `json:"syncTimeFromHost"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	d, ok := s.inv.Get(req.ID)
	if !ok || !d.IsNVR {
		writeErr(w, http.StatusNotFound, "không tìm thấy đầu ghi")
		return
	}
	d.NVRWatchdog, d.NVRSyncTimeFromHost = req.Enabled, req.SyncTimeFromHost
	if err := s.inv.Upsert(d); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if req.Enabled {
		s.nvrWatch.trigger(req.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "enabled": d.NVRWatchdog, "syncTimeFromHost": d.NVRSyncTimeFromHost})
}

// handleNVRScan reads an NVR's channel→camera map (RemoteDevice) and, for each
// channel, suggests the matching inventory camera (by IP, then name) and whether
// that camera lacks usable local storage. It does NOT persist anything — the UI
// shows the result as an editable table, then POSTs /api/nvr/link to save.
func (s *Server) handleNVRScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req nvrScanReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Host == "" {
		writeErr(w, http.StatusBadRequest, "host is required")
		return
	}
	nvr := s.nvrDeviceFrom(req.Host, req.Port, req.Username, req.Password, "", req.Vendor)
	to := s.reqTimeout(req.TimeoutSeconds)
	ctx, cancel := context.WithTimeout(r.Context(), to)
	defer cancel()
	// camera.Open dispatches on nvr.Vendor (Dahua DVRIP vs Hik ISAPI); the
	// rest of this function only ever touches the result through the
	// camera.Camera/RemoteDeviceLister/StorageManager interfaces below, so it
	// works unchanged for either vendor once the concrete type implements them
	// (hikCamera does, since Milestone 2).
	cam, err := camera.Open(ctx, nvr, to)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "mở đầu ghi lỗi: "+err.Error())
		return
	}
	defer cam.Close()
	rdl, ok := cam.(camera.RemoteDeviceLister)
	if !ok {
		writeErr(w, http.StatusBadRequest, "thiết bị này không đọc được danh sách kênh (không phải NVR?)")
		return
	}
	remotes, err := rdl.GetRemoteDevices(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "đọc RemoteDevice lỗi: "+err.Error())
		return
	}

	// Index inventory cameras by host (IP) and lower-cased name for matching.
	byHost := map[string]config.Device{}
	byName := map[string]config.Device{}
	for _, d := range s.inv.List() {
		if d.IsNVR {
			continue
		}
		byHost[d.Host] = d
		byName[strings.ToLower(strings.TrimSpace(d.Name))] = d
	}

	rows := make([]nvrScanRow, 0, len(remotes))
	type match struct {
		row int
		dev config.Device
	}
	var toCheck []match
	for _, rc := range remotes {
		row := nvrScanRow{NVRChannel: rc.Channel + 1, NVRCamIP: rc.Address, NVRCamName: rc.Name, Enable: rc.Enable}
		cand, ok := byHost[rc.Address]
		if !ok {
			cand, ok = byName[strings.ToLower(strings.TrimSpace(rc.Name))]
		}
		if ok {
			row.SuggestedCameraID = cand.ID
			row.SuggestedCameraName = cand.Name
			toCheck = append(toCheck, match{row: len(rows), dev: cand})
		}
		rows = append(rows, row)
	}

	// Check each matched camera's storage in parallel (bounded). A camera that's
	// unreachable stays NoStorage=false (unknown) — the operator can tick it.
	var wg sync.WaitGroup
	sem := make(chan struct{}, 5)
	for _, m := range toCheck {
		wg.Add(1)
		go func(m match) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			cctx, ccancel := context.WithTimeout(r.Context(), 12*time.Second)
			defer ccancel()
			cc, err := camera.Open(cctx, m.dev, 12*time.Second)
			if err != nil {
				return
			}
			defer cc.Close()
			sm, ok := cc.(camera.StorageManager)
			if !ok {
				return
			}
			devs, err := sm.GetStorageInfo(cctx)
			if err == nil && !dahua.HasUsableStorage(devs) {
				rows[m.row].NoStorage = true
			}
		}(m)
	}
	wg.Wait()

	writeJSON(w, http.StatusOK, map[string]any{"nvr": toView(nvr), "rows": rows})
}

type nvrLinkReq struct {
	NVR struct {
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Username string `json:"username"`
		Password string `json:"password"`
		Name     string `json:"name"`
		// Vendor is optional and additive — see nvrScanReq.Vendor. Omitted/
		// empty defaults to VendorDahua, matching /api/nvr/scan.
		Vendor config.Vendor `json:"vendor,omitempty"`
	} `json:"nvr"`
	Mappings []struct {
		CameraID   string `json:"cameraId"`
		NVRChannel int    `json:"nvrChannel"` // 1-based
		NVRName    string `json:"nvrName"`
		NoStorage  bool   `json:"noStorage"`
	} `json:"mappings"`
}

// handleNVRLink persists the NVR device and writes each camera's fallback
// mapping (NVR id + channel + no-storage flag). Cameras not listed are left
// untouched; a mapping with an empty cameraId is skipped.
func (s *Server) handleNVRLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req nvrLinkReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.NVR.Host == "" {
		writeErr(w, http.StatusBadRequest, "NVR host is required")
		return
	}
	nvr := s.nvrDeviceFrom(req.NVR.Host, req.NVR.Port, req.NVR.Username, req.NVR.Password, req.NVR.Name, req.NVR.Vendor)
	if existing, ok := s.inv.Get(nvr.ID); ok {
		nvr.NVRWatchdog = existing.NVRWatchdog
		nvr.NVRSyncTimeFromHost = existing.NVRSyncTimeFromHost
		if nvr.Password == "" {
			nvr.Password = existing.Password
		}
	}
	if nvr.Name == "" {
		nvr.Name = "Đầu ghi " + req.NVR.Host
	}
	if err := s.inv.Upsert(nvr); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	linked := 0
	for _, m := range req.Mappings {
		if m.CameraID == "" {
			continue
		}
		cam, ok := s.inv.Get(m.CameraID)
		if !ok {
			continue
		}
		cam.NVRID = nvr.ID
		cam.NVRChannel = m.NVRChannel
		cam.NVRName = m.NVRName
		cam.NoStorage = m.NoStorage
		if err := s.inv.Upsert(cam); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		linked++
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "nvrId": nvr.ID, "linked": linked})
}

type channelNamesReq struct {
	IDs            []string `json:"ids"` // empty = all Dahua cameras
	TimeoutSeconds int      `json:"timeoutSeconds"`
}

// handleChannelNames probes each camera's on-device channel/OSD title (channel
// 0) and stores it as Device.ChannelName, so the review dropdown can show
// "Camera01 - <channel name>". Batch (ids empty = every Dahua camera), parallel.
func (s *Server) handleChannelNames(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req channelNamesReq
	_ = json.NewDecoder(r.Body).Decode(&req)
	var targets []config.Device
	if len(req.IDs) > 0 {
		for _, id := range req.IDs {
			if d, ok := s.inv.Get(id); ok {
				targets = append(targets, d)
			}
		}
	} else {
		for _, d := range s.inv.List() {
			if d.Vendor == config.VendorDahua && !d.IsNVR {
				targets = append(targets, d)
			}
		}
	}
	to := s.reqTimeout(req.TimeoutSeconds)
	names := map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 5)
	for _, d := range targets {
		wg.Add(1)
		go func(d config.Device) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(r.Context(), to)
			defer cancel()
			cam, err := camera.Open(ctx, d, to)
			if err != nil {
				return
			}
			defer cam.Close()
			name, _, _, _, err := cam.ChannelInfo(ctx, 0)
			if err != nil || strings.TrimSpace(name) == "" {
				return
			}
			d.ChannelName = strings.TrimSpace(name)
			if err := s.inv.Upsert(d); err == nil {
				mu.Lock()
				names[d.ID] = d.ChannelName
				mu.Unlock()
			}
		}(d)
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "names": names, "count": len(names)})
}

// recordingSource returns the device + 0-based channel that a camera's
// RECORDINGS (timeline, playback, .dav download) should be read from. A camera
// with no local storage that is linked to an NVR reads from that NVR's channel;
// a direct NVR entry with a 1-based NVRChannel uses NVRChannel-1 when channel 0
// is requested; otherwise it reads from itself at reqChannel.
func (s *Server) recordingSource(cam config.Device, reqChannel int) (config.Device, int) {
	if cam.NoStorage && cam.NVRID != "" {
		if nvr, ok := s.inv.Get(cam.NVRID); ok {
			ch := cam.NVRChannel - 1
			if ch < 0 {
				ch = 0
			}
			return nvr, ch
		}
	}
	if reqChannel == 0 && cam.NVRChannel > 1 {
		return cam, cam.NVRChannel - 1
	}
	return cam, reqChannel
}

// liveSource returns the device + 0-based channel that a camera's LIVE view /
// snapshot should come from. The camera itself is primary; only when it's
// unreachable on its DVRIP port and it's linked to an NVR do we fall back to the
// NVR channel (so an offline camera still shows a picture).
func (s *Server) liveSource(cam config.Device, reqChannel int) (config.Device, int) {
	if cam.NVRID == "" {
		return cam, cam.ResolveChannel(reqChannel)
	}
	if nvr, ok := s.inv.Get(cam.NVRID); ok && cam.NVRID != cam.ID && cam.NVRChannel > 0 &&
		strings.EqualFold(strings.TrimSpace(cam.Host), strings.TrimSpace(nvr.Host)) {
		return nvr, cam.NVRChannel - 1
	}
	probeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	conn, err := s.dialContextForDevice(cam, 2*time.Second)(probeCtx, "tcp", cam.Addr())
	cancel()
	if err == nil {
		conn.Close()
		return cam, reqChannel
	}
	if nvr, ok := s.inv.Get(cam.NVRID); ok {
		return nvr, cam.NVRChannel - 1
	}
	return cam, reqChannel
}

// handleSnapshot handles GET /api/snapshot?id=&channel=&stream=&timeoutSeconds=:
// fetch a single JPEG frame. Deliberately GET-with-query-params (unlike the
// rest of this API's POST-with-JSON-body convention) so a plain <img
// src="/api/snapshot?..."> can load it directly — the session cookie is sent
// automatically, no fetch/blob plumbing needed in the UI.
func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	id := q.Get("id")
	channel := atoiDefault(q.Get("channel"), 0)
	stream := atoiDefault(q.Get("stream"), 0)
	timeoutSeconds := atoiDefault(q.Get("timeoutSeconds"), 0)

	// A cache hit skips both opening the device (a DVRIP login for Dahua) and
	// the ffmpeg decode — the point of the cache on low-RAM boxes. Resolve
	// the device first so a bad id is still a clean 404 rather than a cached
	// miss. `nocache` (or `_r` cache-bust) forces a fresh grab (the UI's
	// reload buttons send it).
	d, found := s.inv.Get(id)
	if !found {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}
	key := fmt.Sprintf("%s|%d|%d", id, channel, stream)
	force := q.Get("nocache") != "" || q.Get("_r") != ""

	fetch := func() ([]byte, error) {
		// On a cache miss, if the camera is offline fall back to its NVR channel
		// (liveSource only dials for NVR-linked cameras, so others are unaffected).
		src, ch := s.liveSource(d, channel)
		to := s.reqTimeout(timeoutSeconds)
		primaryTo := to
		if st, stErr := os.Stat("/dev/shm/streams"); stErr == nil && st.IsDir() && primaryTo > 2*time.Second {
			primaryTo = 2 * time.Second
		}
		ctx, cancel := context.WithTimeout(r.Context(), primaryTo)
		defer cancel()
		cam, err := camera.Open(ctx, src, primaryTo)
		if err != nil && d.NVRID != "" && d.NVRID != d.ID && src.ID == d.ID {
			if nvr, ok := s.inv.Get(d.NVRID); ok {
				src, ch = nvr, d.NVRChannel-1
				cam, err = camera.Open(ctx, src, primaryTo)
			}
		}
		var snap []byte
		if err == nil {
			snap, err = cam.Snapshot(ctx, ch, stream)
			_ = cam.Close()
		}
		if err != nil {
			if errors.Is(err, dahua.ErrAuthFailed) || errors.Is(err, dahua.ErrAccountLocked) ||
				errors.Is(err, hik8000.ErrAuthFailed) || errors.Is(err, hik8000.ErrUserLocked) {
				return nil, err
			}
			fbCtx, fbCancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer fbCancel()
			if fb, fbErr := s.fallbackSnapshotFromShinobiOrRTSP(fbCtx, src, ch); fbErr == nil && len(fb) > 200 {
				return fb, nil
			}
			return nil, err
		}
		return snap, nil
	}

	var (
		data []byte
		err  error
	)
	if force {
		data, err = fetch()
	} else {
		data, err = s.snaps.get(key, fetch)
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// tryFastRAMStreamSnapshot checks if a fresh (<15s old) .ts segment exists in /dev/shm/streams
// for this camera (by cameraNN prefix or DeviceToMid) without making any network/HTTP calls.
func (s *Server) tryFastRAMStreamSnapshot(ctx context.Context, d config.Device, channel int) ([]byte, error) {
	var candidateMids []string
	if m := camPrefixMidRe.FindStringSubmatch(d.Name); len(m) > 1 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			candidateMids = append(candidateMids, fmt.Sprintf("camera%02d", n))
		}
	}
	if mid := shinobi.DeviceToMid(d); mid != "" {
		candidateMids = append(candidateMids, mid)
	}
	if d.IsNVR {
		wantCh := channel + 1
		for _, peer := range s.inv.List() {
			if !peer.IsNVR && peer.NVRID == d.ID && peer.NVRChannel == wantCh {
				if mid := shinobi.DeviceToMid(peer); mid != "" {
					candidateMids = append([]string{mid}, candidateMids...)
				}
			}
		}
	}
	if len(candidateMids) == 0 {
		return nil, fmt.Errorf("no candidate mid")
	}
	var groupDirs []string
	if gk := strings.TrimSpace(s.cfg.Shinobi.GroupKey); gk != "" {
		groupDirs = append(groupDirs, filepath.Join("/dev/shm/streams", gk))
	}
	if entries, err := os.ReadDir("/dev/shm/streams"); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				groupDirs = append(groupDirs, filepath.Join("/dev/shm/streams", e.Name()))
			}
		}
	}
	cutoff := time.Now().Add(-15 * time.Second)
	for _, gdir := range groupDirs {
		for _, mid := range candidateMids {
			if out, ok := decodeFrameFromRecentTS(ctx, filepath.Join(gdir, mid), cutoff); ok {
				return out, nil
			}
		}
	}
	return nil, fmt.Errorf("no fresh RAM stream segment")
}
func decodeFrameFromRecentTS(ctx context.Context, dir string, cutoff time.Time) ([]byte, bool) {
	type segCand struct {
		path string
		mod  time.Time
	}
	collect := func(pattern string) []segCand {
		files, _ := filepath.Glob(filepath.Join(dir, pattern))
		var out []segCand
		for _, f := range files {
			st, err := os.Stat(f)
			if err != nil || st.Size() <= 1024 {
				continue
			}
			if !cutoff.IsZero() && !st.ModTime().After(cutoff) {
				continue
			}
			out = append(out, segCand{path: f, mod: st.ModTime()})
		}
		for i := range len(out) {
			for j := i + 1; j < len(out); j++ {
				if out[j].mod.After(out[i].mod) {
					out[i], out[j] = out[j], out[i]
				}
			}
		}
		if len(out) > 3 {
			out = out[:3]
		}
		return out
	}

	inputFmt := "mpegts"
	var buf bytes.Buffer
	if cands := collect("*.ts"); len(cands) > 0 {
		for i := len(cands) - 1; i >= 0; i-- {
			if b, err := os.ReadFile(cands[i].path); err == nil && len(b) > 1024 {
				_, _ = buf.Write(b)
			}
		}
	} else if m4sCands := collect("*.m4s"); len(m4sCands) > 0 {
		initBytes, err := os.ReadFile(filepath.Join(dir, "init.mp4"))
		if err == nil && len(initBytes) > 128 {
			inputFmt = "mp4"
			_, _ = buf.Write(initBytes)
			if segBytes, serr := os.ReadFile(m4sCands[0].path); serr == nil && len(segBytes) > 1024 {
				_, _ = buf.Write(segBytes)
			}
		}
	}
	if buf.Len() <= 1024 {
		return nil, false
	}
	snapshotFFmpegSem <- struct{}{}
	defer func() { <-snapshotFFmpegSem }()
	subCtx, cancel := context.WithTimeout(ctx, 6500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(subCtx, "ffmpeg",
		"-loglevel", "error",
		"-probesize", "262144",
		"-analyzeduration", "500000",
		"-skip_frame", "nokey",
		"-f", inputFmt,
		"-i", "pipe:0",
		"-vf", "scale=640:-2",
		"-frames:v", "1",
		"-f", "image2",
		"-c:v", "mjpeg",
		"-q:v", "5",
		"pipe:1",
	)
	cmd.Stdin = bytes.NewReader(buf.Bytes())
	out, err := cmd.Output()
	if err == nil && len(out) > 200 && out[0] == 0xff && out[1] == 0xd8 {
		return out, true
	}
	return nil, false
}

var snapshotFFmpegSem = make(chan struct{}, 2)

var camPrefixMidRe = regexp.MustCompile(`(?i)camera\s*0*(\d+)`)

// fallbackSnapshotFromShinobiOrRTSP extracts a single JPEG frame from either:
//  1. The live HLS .ts segment in /dev/shm/streams/<groupKey>/<mid>/*.ts (~35ms, zero camera load), or
//  2. The monitor's RTSP stream URL (auto_host) via ffmpeg -frames:v 1.
//
// This guarantees snapshots load on custom-port NVRs (e.g. :1554), RTSP-only Wi-Fi cameras
// (EZVIZ/Imou), or cameras whose HTTP/ISAPI snapshot endpoint is disabled.
func (s *Server) fallbackSnapshotFromShinobiOrRTSP(ctx context.Context, d config.Device, channel int) ([]byte, error) {
	var candidateMids []string
	if m := camPrefixMidRe.FindStringSubmatch(d.Name); len(m) > 1 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			candidateMids = append(candidateMids, fmt.Sprintf("camera%02d", n))
		}
	}
	if mid := shinobi.DeviceToMid(d); mid != "" {
		candidateMids = append(candidateMids, mid)
	}
	if d.IsNVR {
		wantCh := channel + 1
		for _, peer := range s.inv.List() {
			if !peer.IsNVR && peer.NVRID == d.ID && peer.NVRChannel == wantCh {
				if mid := shinobi.DeviceToMid(peer); mid != "" {
					candidateMids = append([]string{mid}, candidateMids...)
				}
			}
		}
	}

	var autoHostRTSP string
	gk := strings.TrimSpace(s.cfg.Shinobi.GroupKey)
	if s.shinobi != nil {
		if mons, err := s.shinobi.ListMonitors(ctx); err == nil {
			wantCh := channel + 1
			if d.NVRChannel > 0 {
				wantCh = d.NVRChannel
			}
			hikChStr := fmt.Sprintf("/channels/%d", wantCh*100+1)
			dahuaChStr := fmt.Sprintf("channel=%d", wantCh)
			for _, mon := range mons {
				var det struct {
					AutoHost string `json:"auto_host"`
				}
				rawDet := strings.TrimSpace(string(mon.Details))
				if len(rawDet) > 0 && rawDet[0] == '"' {
					var s string
					if json.Unmarshal(mon.Details, &s) == nil {
						_ = json.Unmarshal([]byte(s), &det)
					}
				} else if len(rawDet) > 0 {
					_ = json.Unmarshal(mon.Details, &det)
				}
				ah := strings.TrimSpace(det.AutoHost)
				ahLower := strings.ToLower(ah)
				nameMatch := strings.EqualFold(strings.TrimSpace(mon.Name), strings.TrimSpace(d.Name))
				hostMatch := mon.Host == d.Host || strings.Contains(ahLower, strings.ToLower(d.Host))
				chMatch := strings.Contains(ahLower, hikChStr) || strings.Contains(ahLower, dahuaChStr) || wantCh == 1
				if nameMatch || (hostMatch && chMatch) {
					candidateMids = append([]string{mon.Mid}, candidateMids...)
					if autoHostRTSP == "" && strings.HasPrefix(ahLower, "rtsp://") {
						autoHostRTSP = ah
					}
					if gk == "" && mon.Ke != "" {
						gk = mon.Ke
					}
				}
			}
		}
	}

	// 1. Try decoding 1 frame from the newest .ts segment in /dev/shm/streams/<gk>/<mid>/
	var groupDirs []string
	if gk != "" {
		groupDirs = append(groupDirs, filepath.Join("/dev/shm/streams", gk))
	}
	if entries, err := os.ReadDir("/dev/shm/streams"); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				groupDirs = append(groupDirs, filepath.Join("/dev/shm/streams", e.Name()))
			}
		}
	}
	for _, gdir := range groupDirs {
		for _, mid := range candidateMids {
			if out, ok := decodeFrameFromRecentTS(ctx, filepath.Join(gdir, mid), time.Time{}); ok {
				return out, nil
			}
		}
	}

	// 2. Fallback to grabbing 1 frame directly over RTSP via ffmpeg
	if autoHostRTSP == "" && d.Host != "" {
		wantCh := channel + 1
		if d.NVRChannel > 0 {
			wantCh = d.NVRChannel
		}
		rtspPort := 554
		if d.RTSPPort > 0 && d.RTSPPort <= 65535 {
			rtspPort = d.RTSPPort
		}
		isNVR := d.IsNVR || d.NVRChannel > 0 || wantCh > 1
		switch d.Vendor {
		case config.VendorSeetong:
			autoHostRTSP = seetong.BuildRTSPURL(d.Host, rtspPort, d.Username, d.Password, 1)
		case config.VendorONVIF:
			if u, uerr := resolveVendorLiveRTSPURL(ctx, d, wantCh-1, 0); uerr == nil {
				autoHostRTSP = u
			}
		default:
			rtspPath := fmt.Sprintf("/cam/realmonitor?channel=%d&subtype=0", wantCh)
			switch d.Vendor {
			case config.VendorHikvision:
				rtspPath = fmt.Sprintf("/Streaming/Channels/%d", wantCh*100+1)
			case config.VendorTiandy:
				rtspPath = tiandy.BuildRTSPLivePath(isNVR, wantCh, 0)
			case config.VendorRaysharp:
				rtspPath = fmt.Sprintf("/rtsp/streaming?channel=%d&subtype=0", wantCh)
			case config.VendorXiongmai:
				rtspPath = xiongmai.BuildRTSPPath(d.Username, d.Password, wantCh, 0)
			case config.VendorTVT:
				rtspPath = tvt.BuildRTSPLivePath(wantCh, 0)
			case config.VendorUniview:
				rtspPath = uniview.BuildRTSPLivePath(isNVR, wantCh, 0)
			case config.VendorTPLink:
				rtspPath = tplink.BuildRTSPLivePath(isNVR, wantCh, 0)
			}
			u := &url.URL{
				Scheme: "rtsp",
				Host:   fmt.Sprintf("%s:%d", d.Host, rtspPort),
			}
			if d.Username != "" {
				u.User = url.UserPassword(d.Username, d.Password)
			}
			autoHostRTSP = u.String() + rtspPath
		}
	}
	if autoHostRTSP != "" {
		out, err := exec.CommandContext(ctx, "ffmpeg",
			"-loglevel", "error",
			"-rtsp_transport", "tcp",
			"-i", autoHostRTSP,
			"-frames:v", "1",
			"-f", "image2",
			"-c:v", "mjpeg",
			"-q:v", "4",
			"pipe:1",
		).Output()
		if err == nil && len(out) > 200 && out[0] == 0xff && out[1] == 0xd8 {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("no fallback snapshot source available")
}

// atoiDefault parses s as an int, returning def on empty/invalid input.
func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// handleChannelInfo handles GET /api/channel-info?id=&channel=&timeoutSeconds=:
// read back one channel's device-side name and OSD text lines, for
// prefilling the "sửa tên & OSD" edit panel.
func (s *Server) handleChannelInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	id := q.Get("id")
	reqChannel := atoiDefault(q.Get("channel"), 0)
	timeoutSeconds := atoiDefault(q.Get("timeoutSeconds"), 0)

	cam, channel, ctx, cancel, ok := s.openDeviceCameraForChannel(w, r, id, reqChannel, timeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	name, osdLines, osdEnabled, osdSupported, err := cam.ChannelInfo(ctx, channel)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "osdLines": osdLines, "osdEnabled": osdEnabled, "osdSupported": osdSupported,
	})
}

// channelWriteReq is the shared body shape for /api/channel-name and /api/osd.
// Enabled carries each OSD line's on-screen toggle for /api/osd (ignored by
// /api/channel-name); a shorter/omitted Enabled falls back to enabling
// exactly the lines with non-empty text, so callers that don't care about
// enable state keep the old behavior for free.
type channelWriteReq struct {
	ID             string   `json:"id"`
	Channel        int      `json:"channel"`
	Name           string   `json:"name"`
	Lines          []string `json:"lines"`
	Enabled        []bool   `json:"enabled"`
	TimeoutSeconds int      `json:"timeoutSeconds"`
}

// handleChannelName handles POST /api/channel-name: write the device's own
// channel name (distinct from our inventory label, which POST /api/cameras
// already covers).
func (s *Server) handleChannelName(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req channelWriteReq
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

	if err := cam.SetChannelName(ctx, effChannel, req.Name); err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleOSD handles POST /api/osd: write free-text OSD overlay lines for a
// channel. appliedLines may be less than len(lines) when the device has
// fewer overlay slots than lines supplied.
func (s *Server) handleOSD(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req channelWriteReq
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

	applied, err := cam.SetOSDLines(ctx, effChannel, req.Lines, req.Enabled)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "appliedLines": applied})
}

// notDahuaErr is the message returned when a vendor-specific endpoint is hit
// for a device whose Camera implementation doesn't support that surface — e.g.
// picture tuning / PTZ (Dahua/KBVision only), or network config on a vendor
// that implements neither the Dahua nor the Hikvision path.
const notDahuaErr = "camera này không hỗ trợ tính năng này"

// handlePicture handles GET /api/picture?id=&channel=&timeoutSeconds= (read
// color+options+caps) and POST /api/picture (write changes), mirroring the
// GET/POST split already used by /api/channel-info + /api/channel-name.
// Supported by cameras implementing camera.PictureSettings (Dahua/KBVision,
// Hikvision/EZVIZ, and Raysharp).
func (s *Server) handlePicture(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handlePictureGet(w, r)
	case http.MethodPost:
		s.handlePictureSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handlePictureGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("id")
	reqChannel := atoiDefault(q.Get("channel"), 0)
	timeoutSeconds := atoiDefault(q.Get("timeoutSeconds"), 0)

	cam, channel, ctx, cancel, ok := s.openDeviceCameraForChannel(w, r, id, reqChannel, timeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	ps, ok := cam.(camera.PictureSettings)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	color, options, err := ps.GetPicture(ctx, channel)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	resp := map[string]any{"color": color, "options": options, "channel": channel}
	if caps, err := ps.GetPictureCaps(ctx, channel); err == nil {
		resp["caps"] = caps
	} else {
		// Capability flags are best-effort (a separate HTTP:80 CGI call,
		// often unreachable when only the DVRIP port is forwarded/open) —
		// the UI still gets color/options and just skips capability-based
		// disabling.
		resp["capsError"] = err.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

// pictureSetReq is the body shape for POST /api/picture. Color/Options carry
// only the fields being changed (merged server-side onto the live device
// config), matching dahua.Client.SetPicture's GET-modify-SET semantics.
type pictureSetReq struct {
	ID             string         `json:"id"`
	Channel        int            `json:"channel"`
	Config         *int           `json:"config,omitempty"`
	Color          map[string]any `json:"color"`
	Options        map[string]any `json:"options"`
	TimeoutSeconds int            `json:"timeoutSeconds"`
}

func (s *Server) handlePictureSet(w http.ResponseWriter, r *http.Request) {
	var req pictureSetReq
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

	ps, ok := cam.(camera.PictureSettings)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	color, options, err := ps.SetPicture(ctx, effChannel, req.Color, req.Options)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "channel": effChannel, "color": color, "options": options})
}

// handleNetwork handles GET /api/network?id=&timeoutSeconds= (read the
// device's static IP / DHCP config for every interface) and POST
// /api/network (write one interface's static IP) for cameras implementing
// camera.NetworkSettings (Dahua, Hikvision/EZVIZ, Tiandy, Raysharp, Xiongmai).
// This is a high-risk write (a bad IP/mask/gateway can make the device
// unreachable) — implementations validate every address before sending
// anything, and the UI requires explicit user confirmation before POSTing.
func (s *Server) handleNetwork(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleNetworkGet(w, r)
	case http.MethodPost:
		s.handleNetworkSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleNetworkGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("id")
	timeoutSeconds := atoiDefault(q.Get("timeoutSeconds"), 0)

	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, timeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	ns, ok := cam.(camera.NetworkSettings)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	cfg, err := ns.GetNetworkConfig(ctx)
	if err != nil {
		writeCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

// staticIPReq is the body shape for POST /api/network.
type staticIPReq struct {
	ID             string   `json:"id"`
	Interface      string   `json:"interface"`
	DhcpEnable     bool     `json:"dhcpEnable"`
	IPAddress      string   `json:"ipAddress"`
	SubnetMask     string   `json:"subnetMask"`
	Gateway        string   `json:"gateway"`
	DNS            []string `json:"dns"`
	TimeoutSeconds int      `json:"timeoutSeconds"`
}

func (s *Server) handleNetworkSet(w http.ResponseWriter, r *http.Request) {
	var req staticIPReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.Interface == "" {
		writeErr(w, http.StatusBadRequest, "interface is required")
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	ns, ok := cam.(camera.NetworkSettings)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	if err := ns.SetStaticIP(ctx, req.Interface, req.DhcpEnable, req.IPAddress, req.SubnetMask, req.Gateway, req.DNS); err != nil {
		writeCameraErr(w, err)
		return
	}
	// Reading the config back confirms it applied — but changing a static IP
	// moves the device onto its NEW address, so this GET (still aimed at the
	// old one) legitimately fails on success. Treat a read-back failure as a
	// soft note, not an error: the write already returned OK. The UI shows the
	// note and, for an IP change, the operator must re-add the device at the
	// new address.
	cfg, err := ns.GetNetworkConfig(ctx)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":   true,
			"note": "đã áp dụng cấu hình. Không đọc lại được — thiết bị có thể đang khởi động lại và/hoặc đã chuyển sang IP mới. Hãy chờ ~30–60s rồi kết nối lại ở địa chỉ mới.",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "network": cfg})
}

// handleWiFi handles GET /api/wifi?id=&timeoutSeconds= (read the currently
// configured SSID/security per Wi-Fi interface) and POST /api/wifi (write
// SSID/password) for cameras implementing camera.NetworkSettings (Dahua/KBVision
// and Hikvision/EZVIZ Port 8000/8443). Writing carries the same "could
// disconnect the device" risk as /api/network, so the UI requires confirmation
// before POSTing.
func (s *Server) handleWiFi(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleWiFiGet(w, r)
	case http.MethodPost:
		s.handleWiFiSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleWiFiGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("id")
	timeoutSeconds := atoiDefault(q.Get("timeoutSeconds"), 0)

	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, id, timeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	ns, ok := cam.(camera.NetworkSettings)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	cfg, err := ns.GetWiFiConfig(ctx)
	if err != nil {
		writeCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

// wifiSetReq is the body shape for POST /api/wifi.
type wifiSetReq struct {
	ID             string `json:"id"`
	Interface      string `json:"interface"`
	SSID           string `json:"ssid"`
	Password       string `json:"password"`
	Encryption     string `json:"encryption"`
	Disable        bool   `json:"disable,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

func (s *Server) handleWiFiSet(w http.ResponseWriter, r *http.Request) {
	var req wifiSetReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.Disable {
		cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
		if !ok {
			return
		}
		defer cancel()
		defer cam.Close()

		wd, ok := cam.(camera.WiFiDisabler)
		if !ok {
			writeErr(w, http.StatusBadRequest, notDahuaErr)
			return
		}
		if err := wd.DisableWiFi(ctx); err != nil {
			writeCameraErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "note": "Đã gửi lệnh tắt Wi-Fi (CloseWiFi)."})
		return
	}
	if req.Interface == "" || req.SSID == "" {
		writeErr(w, http.StatusBadRequest, "interface and ssid are required")
		return
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	ns, ok := cam.(camera.NetworkSettings)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	if err := ns.SetWiFiConfig(ctx, req.Interface, req.SSID, req.Password, req.Encryption); err != nil {
		writeCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleWiFiScan handles POST /api/wifi-scan: trigger a live Wi-Fi
// access-point scan. Separate from GET /api/wifi (which just reads the
// currently configured SSID) since a scan is a slow, active operation over a
// different transport (HTTP CGI port 80, not the DVRIP session) — it may
// fail with a clean error on setups where only the DVRIP port is reachable
// (see docs/GOTCHAS.md's snapshot.cgi note for the same caveat).
func (s *Server) handleWiFiScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID             string `json:"id"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
	}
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

	ns, ok := cam.(camera.NetworkSettings)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	aps, err := ns.ScanWiFi(ctx)
	if err != nil {
		writeCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": aps})
}

func writeCameraErr(w http.ResponseWriter, err error) {
	writeIVMSCameraErr(w, err)
}

func isPTZPresetCode(code string) bool {
	base := strings.TrimSpace(code)
	if idx := strings.IndexByte(base, ':'); idx >= 0 {
		base = strings.TrimSpace(base[:idx])
	}
	switch base {
	case "GotoPreset", "SetPreset", "ClearPreset":
		return true
	default:
		return false
	}
}

// handlePTZ handles POST /api/ptz: issue one PTZ start/stop or preset command.
// The UI's PTZ pad posts {start:true} on button press and {start:false} on
// release (same code), so pan/tilt runs while held. Preset commands
// (GotoPreset/SetPreset/ClearPreset) also accept an optional "preset": 1..32
// field and default start=true when omitted.
func (s *Server) handlePTZ(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID             string `json:"id"`
		Channel        int    `json:"channel"`
		Code           string `json:"code"`
		Speed          int    `json:"speed"`
		Preset         int    `json:"preset,omitempty"`
		Start          *bool  `json:"start,omitempty"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.Preset < 0 {
		writeErr(w, http.StatusBadRequest, "preset must be >= 1")
		return
	}
	speed := req.Speed
	start := false
	if req.Start != nil {
		start = *req.Start
	}
	if isPTZPresetCode(req.Code) {
		maxPreset := 32
		if dev, found := s.inv.Get(req.ID); found {
			switch dev.Vendor {
			case config.VendorDahua:
				maxPreset = 300
			case config.VendorTiandy:
				maxPreset = 256
			case config.VendorSeetong, config.VendorTVT, config.VendorXiongmai,
				config.VendorRaysharp, config.VendorUniview, config.VendorTPLink, config.VendorONVIF:
				maxPreset = 255
			}
		}
		if req.Preset > 0 {
			if req.Preset > maxPreset {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("preset must be between 1 and %d", maxPreset))
				return
			}
			speed = req.Preset
		}
		if req.Start == nil {
			start = true
		}
	}
	cam, effChannel, ctx, cancel, ok := s.openDeviceCameraForChannel(w, r, req.ID, req.Channel, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	ptz, ok := cam.(camera.PTZControl)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	if err := ptz.PTZMove(ctx, effChannel, req.Code, speed, start); err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleApply handles POST /api/apply: push a profile to a set of devices,
// one at a time via the bulk orchestrator, streaming each progress event to
// the client as a Server-Sent-Events-style body so the UI can render a live,
// transparent log instead of waiting for the whole batch to finish.
func (s *Server) handleApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req bulk.Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if len(req.DeviceIDs) == 0 {
		writeErr(w, http.StatusBadRequest, "deviceIds is required")
		return
	}

	// Sequential apply can take a while for a large batch; scale the overall
	// deadline by device count so a big inventory isn't cut off mid-run.
	to := s.reqTimeout(req.TimeoutSeconds)
	ctx, cancel := context.WithTimeout(r.Context(), to*time.Duration(len(req.DeviceIDs)+1))
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)

	emit := func(ev bulk.Event) {
		if r.Context().Err() != nil {
			return
		}
		b, err := json.Marshal(ev)
		if err != nil {
			log.Printf("encode apply event: %v", err)
			return
		}
		if _, err := w.Write([]byte("data: " + string(b) + "\n\n")); err != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}

	bulk.Apply(ctx, s.inv, req, to, emit)
}

// handleReboot handles POST /api/reboot — restart one device now. Works for
// any camera implementing camera.Rebooter (Dahua via DVRIP, Hikvision via
// ISAPI). High-impact but reversible; the UI requires a confirmation.
func (s *Server) handleReboot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID             string `json:"id"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
	}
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

	rb, ok := cam.(camera.Rebooter)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	if err := rb.Reboot(ctx); err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "note": "đã gửi lệnh khởi động lại. Camera sẽ mất kết nối ~30–60s."})
}

// handleStorage handles GET /api/storage?id=&timeoutSeconds= (read SD-card /
// storage status) and POST /api/storage (format one device — ERASES ALL DATA).
// Dahua-only.
func (s *Server) handleStorage(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleStorageGet(w, r)
	case http.MethodPost:
		s.handleStorageFormat(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleStorageGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, q.Get("id"), atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	sm, ok := cam.(camera.StorageManager)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	info, err := sm.GetStorageInfo(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": info})
}

func (s *Server) handleStorageFormat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.Name == "" {
		writeErr(w, http.StatusBadRequest, "name (thiết bị lưu trữ) là bắt buộc")
		return
	}
	timeoutSec := req.TimeoutSeconds
	if timeoutSec < 120 {
		timeoutSec = 120
	}
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, timeoutSec)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	sm, ok := cam.(camera.StorageManager)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	if err := sm.FormatStorage(ctx, req.Name); err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"name": req.Name,
		"note": "đã gửi lệnh format. Thẻ đang được định dạng, đọc lại sau ít giây.",
	})
}

type deviceTimeResponse struct {
	dahua.TimeConfig
	TimezoneIndex *int                     `json:"timezoneIndex,omitempty"`
	DSTEnabled    *bool                    `json:"dstEnabled,omitempty"`
	DSTBiasMin    *int                     `json:"dstBiasMin,omitempty"`
	BeginPoint    *camera.DSTTimePointInfo `json:"beginPoint,omitempty"`
	EndPoint      *camera.DSTTimePointInfo `json:"endPoint,omitempty"`
}

func populateDeviceTimeZoneDST(ctx context.Context, cam camera.Camera, resp *deviceTimeResponse) {
	zm, ok := cam.(camera.ZoneDSTManager)
	if !ok {
		return
	}
	z, err := zm.GetZoneAndDST(ctx)
	if err != nil {
		return
	}
	tzIdx := z.TimezoneIndex
	dstEn := z.DSTEnabled
	dstBias := z.DSTBiasMin
	resp.TimezoneIndex = &tzIdx
	resp.DSTEnabled = &dstEn
	resp.DSTBiasMin = &dstBias
	resp.BeginPoint = z.BeginPoint
	resp.EndPoint = z.EndPoint
}

func (s *Server) handleDeviceTime(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		cam, ctx, cancel, ok := s.openDeviceCamera(w, r, q.Get("id"), atoiDefault(q.Get("timeoutSeconds"), 0))
		if !ok {
			return
		}
		defer cancel()
		defer cam.Close()
		tc, ok := cam.(camera.DeviceTimeConfig)
		if !ok {
			writeErr(w, http.StatusBadRequest, notDahuaErr)
			return
		}
		cfg, err := tc.GetTimeConfig(ctx)
		if err != nil {
			writeIVMSCameraErr(w, err)
			return
		}
		resp := deviceTimeResponse{TimeConfig: cfg}
		populateDeviceTimeZoneDST(ctx, cam, &resp)
		writeJSON(w, http.StatusOK, resp)
	case http.MethodPost:
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
			return
		}
		var req struct {
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeoutSeconds"`
			dahua.TimeConfig
			camera.ZoneAndDSTUpdate
		}
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		var rawFields map[string]json.RawMessage
		_ = json.Unmarshal(rawBody, &rawFields)
		hasZoneDST := req.TimezoneIndex != nil || req.DSTEnabled != nil || req.DSTBiasMin != nil ||
			req.BeginPoint != nil || req.EndPoint != nil
		hasTimeFields := false
		for _, k := range []string{"currentTime", "ntpEnable", "ntpAddress", "ntpPort", "updatePeriod", "timeZone", "timeZoneDesc"} {
			if _, present := rawFields[k]; present {
				hasTimeFields = true
				break
			}
		}

		cam, ctx, cancel, ok := s.openDeviceCamera(w, r, req.ID, req.TimeoutSeconds)
		if !ok {
			return
		}
		defer cancel()
		defer cam.Close()
		tc, ok := cam.(camera.DeviceTimeConfig)
		if !ok {
			writeErr(w, http.StatusBadRequest, notDahuaErr)
			return
		}
		if hasTimeFields || !hasZoneDST {
			if err := tc.SetTimeConfig(ctx, req.TimeConfig); err != nil {
				writeIVMSCameraErr(w, err)
				return
			}
		}
		if hasZoneDST {
			zm, ok := cam.(camera.ZoneDSTManager)
			if !ok {
				writeErr(w, http.StatusBadRequest, notDahuaErr)
				return
			}
			if _, err := zm.SetZoneAndDST(ctx, req.ZoneAndDSTUpdate); err != nil {
				writeIVMSCameraErr(w, err)
				return
			}
		}
		cfg, err := tc.GetTimeConfig(ctx)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		resp := deviceTimeResponse{TimeConfig: cfg}
		populateDeviceTimeZoneDST(ctx, cam, &resp)
		writeJSON(w, http.StatusOK, resp)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleAutoReboot handles GET /api/autoreboot?id=&timeoutSeconds= (read the
// scheduled auto-reboot) and POST /api/autoreboot (write it). Dahua-only.
func (s *Server) handleAutoReboot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleAutoRebootGet(w, r)
	case http.MethodPost:
		s.handleAutoRebootSet(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleAutoRebootGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, q.Get("id"), atoiDefault(q.Get("timeoutSeconds"), 0))
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	ar, ok := cam.(camera.AutoRebootConfig)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	cfg, err := ar.GetAutoReboot(ctx)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleAutoRebootSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID             string `json:"id"`
		Enable         bool   `json:"enable"`
		Day            int    `json:"day"`
		Hour           int    `json:"hour"`
		Minute         int    `json:"minute"`
		TimeoutSeconds int    `json:"timeoutSeconds"`
	}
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

	arc, ok := cam.(camera.AutoRebootConfig)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	if err := arc.SetAutoReboot(ctx, dahua.AutoReboot{Enable: req.Enable, Day: req.Day, Hour: req.Hour, Minute: req.Minute}); err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	cfg, err := arc.GetAutoReboot(ctx)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "autoReboot": cfg})
}

// parsePlaybackTime accepts the wall-clock time formats the recordings/playback
// UI sends (datetime-local gives "2006-01-02T15:04", with or without seconds;
// the API also accepts a space separator). The time is treated as the device's
// own local wall clock — parsed and re-formatted without any timezone shift, so
// the digits reach the camera unchanged.
func parsePlaybackTime(s string) (time.Time, error) {
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("thời gian %q không hợp lệ (định dạng YYYY-MM-DDTHH:MM:SS)", s)
}

// handleRecordings handles GET /api/recordings?id=&channel=&start=&end= —
// list stored recording segments (the playback timeline) for one channel over
// a time range. Works for any vendor whose camera.Camera implements
// camera.Recorder (currently Dahua and Hikvision).
func (s *Server) handleRecordings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	start, err := parsePlaybackTime(q.Get("start"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	end, err := parsePlaybackTime(q.Get("end"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	channel := atoiDefault(q.Get("channel"), 0)
	d, found := s.inv.Get(q.Get("id"))
	if !found {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}
	// A camera with no local storage reads its recordings from the linked NVR
	// channel instead (transparent to the client).
	src, ch := s.recordingSource(d, channel)
	to := s.reqTimeout(atoiDefault(q.Get("timeoutSeconds"), 0))
	ctx, cancel := context.WithTimeout(r.Context(), to)
	defer cancel()
	cam, err := openCamera(ctx, src, to)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer cam.Close()

	rec, ok := cam.(camera.Recorder)
	if !ok {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	list, err := rec.FindRecordings(ctx, ch, start, end)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recordings": list})
}

// countingWriter tracks whether any bytes have reached the client yet, so the
// playback handler knows if it can still change the HTTP status on error (once
// a byte is sent, the 200 + headers are committed).
type countingWriter struct {
	w io.Writer
	n int64
	// beforeFirst, if set, runs once right before the first byte is written —
	// the last moment HTTP headers can still be set. Lets the playback handler
	// keep the response error-able (plain JSON) until a stream actually
	// produces output.
	beforeFirst func()
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if c.n == 0 && len(p) > 0 && c.beforeFirst != nil {
		c.beforeFirst()
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// SetContentLength forwards the final file size to the HTTP response, so the
// browser's download UI can show a real percentage and time-remaining. Only
// the exports that build the whole file before sending (mediaexport's fast
// MP4/MKV — see fastRemux) know their size up front and call this; it must
// arrive before the first Write, after which headers are already flushed.
func (c *countingWriter) SetContentLength(size int64) {
	if c.n > 0 || size <= 0 {
		return
	}
	if rw, ok := c.w.(http.ResponseWriter); ok {
		rw.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
}

// handlePlayback handles GET /api/playback?id=&channel=&start=&end=&download= —
// stream one channel's [start,end] recording to the client as fragmented MP4,
// remuxed from the device's own RTSP playback with nothing buffered on the
// box (dahua.StreamPlayback / hik.StreamPlayback). download=1 forces a file
// download; otherwise it plays inline (HTML5 <video>). format=native (legacy
// alias: format=dav) switches to each vendor's most-original container instead
// of the MP4 remux: Dahua's DHAV .dav, Hikvision's IMKH, Tiandy's
// stream-copied MKV — see the per-vendor branch below.
func (s *Server) handlePlayback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	start, err := parsePlaybackTime(q.Get("start"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	end, err := parsePlaybackTime(q.Get("end"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !end.After(start) {
		writeErr(w, http.StatusBadRequest, "thời gian kết thúc phải sau thời gian bắt đầu")
		return
	}
	maxHours := s.cfg.Defaults.MaxReviewHours
	if maxHours <= 0 {
		maxHours = 72
	}
	if end.Sub(start) > time.Duration(maxHours)*time.Hour {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("khoảng thời gian tối đa là %d giờ", maxHours))
		return
	}
	channel := atoiDefault(q.Get("channel"), 0)

	// Playback is pure RTSP+ffmpeg and deliberately does NOT open a DVRIP
	// session: the recorded stream comes over port 554, and skipping the DVRIP
	// login means a download isn't blocked when the camera's config port is
	// busy (these field cameras are often also recorded by another system).
	// So resolve the device straight from inventory instead of openDeviceCamera.
	d, found := s.inv.Get(q.Get("id"))
	if !found {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}
	// A camera with no local storage serves its recordings/downloads from the
	// linked NVR channel instead.
	d, channel = s.recordingSource(d, channel)
	if !config.IsValidVendor(d.Vendor) || d.Vendor == config.VendorSeetong {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	// A long range streams far faster than realtime but can still take a
	// minute+; give it a generous floor so a multi-hour download isn't cut off.
	timeoutSeconds := atoiDefault(q.Get("timeoutSeconds"), 0)
	if timeoutSeconds < 1800 {
		timeoutSeconds = 1800
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(timeoutSeconds)*time.Second)
	defer cancel()

	native := q.Get("format") == "native" || q.Get("format") == "dav"
	ext, ctype := "mp4", "video/mp4"
	var streamErr error

	switch d.Vendor {
	case config.VendorDahua:
		// Playback is pure RTSP+ffmpeg and deliberately does NOT open a DVRIP
		// session: the recorded stream comes over port 554, and skipping the
		// DVRIP login means a download isn't blocked when the camera's config
		// port is busy (these field cameras are often also recorded by
		// another system). So it streams straight off d, resolved from
		// inventory above — no camera.Open here.
		//
		// Always use normal (paced) playback: it is fragmented MP4 with EVERY
		// frame, playable everywhere. The RTSP "Rate-Control: no" fast path
		// (StreamPlaybackFast) is retained but NOT used for downloads — on
		// these camera firmwares that mode only emits keyframes (~1 fps), so
		// the file looked choppy/frozen. fast=1 is accepted for backward
		// compat but routed to the same full-frame stream.
		// format=dav downloads the camera's native .dav (DHAV) over DVRIP,
		// byte-exact with no remux; anything else is the default fragmented
		// MP4 over RTSP. Both stream funcs share the same signature, so this
		// is a drop-in swap.
		stream := dahua.StreamPlayback
		if native {
			// StreamDav additionally needs the DVRIP config port (which may be
			// the KBVision 8888 instead of 37777); adapt it to the shared
			// RTSP-shaped signature by capturing d.Port and proxy DialOptions.
			davOpts := s.dahuaDialOptions(d, 15*time.Second)
			stream = func(ctx context.Context, w io.Writer, host, user, pass string, channel int, start, end time.Time) error {
				return dahua.StreamDavWithOptions(s.proxyContextForDevice(ctx, d), w, host, d.Port, user, pass, channel, start, end, davOpts)
			}
			ext, ctype = "dav", "application/octet-stream"
		}
		fname := fmt.Sprintf("playback_ch%d_%s.%s", channel, start.Format("20060102_150405"), ext)
		w.Header().Set("Content-Type", ctype)
		if q.Get("download") != "" {
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fname))
		}
		cw := &countingWriter{w: w}
		streamErr = stream(s.proxyContextForDevice(ctx, d), cw, d.Host, d.Username, d.Password, channel, start, end)
		if streamErr != nil {
			if cw.n == 0 {
				writeErr(w, http.StatusBadGateway, streamErr.Error())
				return
			}
			log.Printf("playback %s ch%d: stream error after %d bytes: %v", q.Get("id"), channel, cw.n, streamErr)
		}
		return
	case config.VendorHikvision, config.VendorTiandy, config.VendorRaysharp, config.VendorXiongmai, config.VendorTVT,
		config.VendorUniview, config.VendorTPLink, config.VendorONVIF:
		// Non-Dahua playback/download goes through camera.Open and the
		// camera.Recorder interface.
		cam, err := openCamera(ctx, d, time.Duration(timeoutSeconds)*time.Second)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		defer cam.Close()
		rec, ok := cam.(camera.Recorder)
		if !ok {
			writeErr(w, http.StatusBadRequest, notDahuaErr)
			return
		}
		// format=native on Hik is its own proprietary container (magic "IMKH" —
		// see hik.StreamNative): keep Hik's own ".mp4" file-naming convention
		// (that's what the device itself calls it) but an octet-stream
		// content-type since it's NOT a standard, browser-playable MP4. On
		// RTSP-only exporters (Tiandy, Uniview, TP-Link, Generic ONVIF) it is a
		// stream-copied MKV, so name it what it is.
		isRTSPNativeMKV := d.Vendor == config.VendorTiandy || d.Vendor == config.VendorUniview ||
			d.Vendor == config.VendorTPLink || d.Vendor == config.VendorONVIF
		fast := q.Get("format") == "fastmp4"
		if native {
			ctype = "application/octet-stream"
			if isRTSPNativeMKV {
				ext, ctype = "mkv", "video/x-matroska"
			}
		}
		// The chunked exporters (fast MP4, and RTSP native MKV) build the
		// whole file in the box's /tmp before sending — which is a ~1 GB tmpfs
		// on the deploy boxes, holding chunks AND the concat result at peak.
		// Cap those exports at 20 minutes (~760 MB peak for 2560×1440 HEVC) so
		// a long range fails with a clear message instead of dying mid-build
		// with an opaque one.
		if fast || (native && isRTSPNativeMKV) {
			if end.Sub(start) > 20*time.Minute {
				writeErr(w, http.StatusBadRequest, "tải nhanh tối đa 20 phút mỗi lần — hãy cắt đoạn ngắn hơn (tốt nhất 5 phút mỗi clip)")
				return
			}
		}
		fname := fmt.Sprintf("playback_ch%d_%s.%s", channel, start.Format("20060102_150405"), ext)
		// Headers go out lazily, on the first body byte (beforeFirst): the
		// chunked exporters spend up to a minute building the file first, and
		// if that build FAILS the response must still be able to become a
		// plain JSON error the browser shows — headers already sent as
		// video/mp4 + attachment would instead turn the error into a broken
		// 1 KB "download" (or nothing at all, which reads as "nút tải không
		// ra clip").
		cw := &countingWriter{w: w}
		cw.beforeFirst = func() {
			w.Header().Set("Content-Type", ctype)
			if q.Get("download") != "" {
				w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fname))
			}
		}
		// &job= opts into progress reporting: the chunked exporters publish
		// fetch/concat/send phases the review page polls for its progress bar.
		jobID := q.Get("job")
		if jobID != "" {
			setExportJob(jobID, func(j *exportJob) {})
			ctx = mediaexport.WithProgress(ctx, func(done, total int, phase string) {
				setExportJob(jobID, func(j *exportJob) { j.Done, j.Total, j.Phase = done, total, phase })
			})
		}
		switch {
		case native:
			streamErr = rec.StreamNative(ctx, cw, channel, start, end)
		case fast:
			// Fast MP4: parallel RTSP chunks (Hik/Tiandy realtime → ~10× faster).
			streamErr = rec.StreamPlaybackFast(ctx, cw, channel, start, end)
		default:
			streamErr = rec.StreamPlayback(ctx, cw, channel, start, end)
		}
		if jobID != "" {
			msg := ""
			if streamErr != nil {
				msg = streamErr.Error()
			}
			setExportJob(jobID, func(j *exportJob) {
				if msg != "" {
					j.Phase, j.Error = "error", msg
				} else {
					j.Phase = "done"
				}
			})
		}
		if streamErr != nil {
			if cw.n == 0 {
				writeErr(w, http.StatusBadGateway, streamErr.Error())
				return
			}
			log.Printf("playback %s ch%d: stream error after %d bytes: %v", q.Get("id"), channel, cw.n, streamErr)
		}
	}
}

// hikLiveSem caps concurrent Hikvision/EZVIZ MJPEG fallback loops so a
// constrained ARM box never spawns unbounded snapshot loops.
var hikLiveSem = make(chan struct{}, 3)

// streamHikSnapshotMJPEG streams multipart/x-mixed-replace MJPEG frames using
// a single open camera.Camera session (works over HTTP ISAPI OR pure-Go
// hik8000 CaptureJPEG 0x30009), serving as Tier-3 rescue for H.265-only EZVIZ
// cameras on browsers without HEVC hardware decoding.
func streamHikSnapshotMJPEG(ctx context.Context, w io.Writer, flush func(), d config.Device, channel, fps int, boundary string) error {
	select {
	case hikLiveSem <- struct{}{}:
		defer func() { <-hikLiveSem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if fps < 1 {
		fps = 1
	}
	if fps > 10 {
		fps = 10
	}
	cam, err := camera.Open(ctx, d, 10*time.Second)
	if err != nil {
		return fmt.Errorf("hik mjpeg %s: open: %w", d.Host, err)
	}
	defer cam.Close()

	writeFrame := func() (bool, error) {
		fctx, fcancel := context.WithTimeout(ctx, 5*time.Second)
		jpeg, err := cam.Snapshot(fctx, channel, 1)
		fcancel()
		if err != nil {
			if ctx.Err() != nil {
				return false, nil
			}
			return false, err
		}
		if len(jpeg) < 2 || jpeg[0] != 0xFF || jpeg[1] != 0xD8 {
			return false, fmt.Errorf("hik mjpeg %s: invalid JPEG (%dB)", d.Host, len(jpeg))
		}
		if _, err := fmt.Fprintf(w, "--%s\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", boundary, len(jpeg)); err != nil {
			return false, nil // client disconnected
		}
		if _, err := w.Write(jpeg); err != nil {
			return false, nil
		}
		if _, err := w.Write([]byte("\r\n")); err != nil {
			return false, nil
		}
		if flush != nil {
			flush()
		}
		return true, nil
	}

	if ok, err := writeFrame(); err != nil || !ok {
		return err
	}

	ticker := time.NewTicker(time.Second / time.Duration(fps))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if ok, err := writeFrame(); err != nil || !ok {
				return err
			}
		}
	}
}

// handleLive handles GET /api/live?id=&channel=&fps= — a low-latency live view
// for realtime PTZ operation and Tier-3 MJPEG fallback (e.g. H.265-only EZVIZ
// on browsers without HEVC decode), streamed as multipart/x-mixed-replace MJPEG.
// Capped at 5 minutes; the client reconnects to extend. Leaving the page drops
// the connection, stopping the stream cleanly.
func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	d, found := s.inv.Get(q.Get("id"))
	if !found {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}
	channel := atoiDefault(q.Get("channel"), 0)
	// If the camera is offline, fall the live view back to its NVR channel.
	d, channel = s.liveSource(d, channel)
	if d.Vendor != config.VendorDahua && d.Vendor != config.VendorTiandy && d.Vendor != config.VendorHikvision {
		writeErr(w, http.StatusBadRequest, notDahuaErr)
		return
	}
	fps := atoiDefault(q.Get("fps"), 6)

	// Cap a live session at 5 minutes so a forgotten tab can't hold a camera
	// connection + frame loop forever; the UI reconnects to extend.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	const boundary = "kspcamframe"
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+boundary)
	w.Header().Set("Cache-Control", "no-store")
	flusher, _ := w.(http.Flusher)
	flush := func() {
		if flusher != nil {
			flusher.Flush()
		}
	}
	var liveErr error
	switch d.Vendor {
	case config.VendorTiandy:
		liveErr = tiandy.StreamMJPEG(ctx, w, flush, d.Host, d.Username, d.Password, channel, fps, boundary)
	case config.VendorHikvision:
		liveErr = streamHikSnapshotMJPEG(ctx, w, flush, d, channel, fps, boundary)
		if liveErr != nil && d.NVRID != "" {
			if nvr, ok := s.inv.Get(d.NVRID); ok {
				nvrCh := d.NVRChannel - 1
				if nvrCh < 0 {
					nvrCh = 0
				}
				switch nvr.Vendor {
				case config.VendorHikvision:
					liveErr = streamHikSnapshotMJPEG(ctx, w, flush, nvr, nvrCh, fps, boundary)
				case config.VendorDahua:
					liveErr = dahua.StreamMJPEGWithOptions(s.proxyContextForDevice(ctx, nvr), w, flush, nvr.Host, nvr.Port, nvr.Username, nvr.Password, nvrCh, fps, boundary, s.dahuaDialOptions(nvr, 10*time.Second))
				}
			}
		}
	default:
		liveErr = dahua.StreamMJPEGWithOptions(s.proxyContextForDevice(ctx, d), w, flush, d.Host, d.Port, d.Username, d.Password, channel, fps, boundary, s.dahuaDialOptions(d, 10*time.Second))
		if liveErr != nil && d.NVRID != "" {
			if nvr, ok := s.inv.Get(d.NVRID); ok {
				liveErr = dahua.StreamMJPEGWithOptions(s.proxyContextForDevice(ctx, nvr), w, flush, nvr.Host, nvr.Port, nvr.Username, nvr.Password, d.NVRChannel-1, fps, boundary, s.dahuaDialOptions(nvr, 10*time.Second))
			}
		}
	}
	if liveErr != nil {
		log.Printf("live %s ch%d: %v", q.Get("id"), channel, liveErr)
	}
}

// playbackSig is the HMAC that authorizes a specific tokenized playback link
// (used by the QR download so a phone with no session cookie can fetch a
// pre-authorized clip). It binds the token to the exact playback params + expiry.
func (s *Server) playbackSig(id string, channel int, start, end, fast, download, exp string) string {
	mac := hmac.New(sha256.New, s.dlKey)
	fmt.Fprintf(mac, "%s|%d|%s|%s|%s|%s|%s", id, channel, start, end, fast, download, exp)
	return hex.EncodeToString(mac.Sum(nil))
}

// validPlaybackToken reports whether the request carries a valid, unexpired
// signed playback token matching its own query params.
func (s *Server) validPlaybackToken(r *http.Request) bool {
	q := r.URL.Query()
	tok, exp := q.Get("token"), q.Get("exp")
	if tok == "" || exp == "" {
		return false
	}
	expUnix, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || time.Now().Unix() > expUnix {
		return false
	}
	want := s.playbackSig(q.Get("id"), atoiDefault(q.Get("channel"), 0), q.Get("start"), q.Get("end"), q.Get("fast"), q.Get("download"), exp)
	return hmac.Equal([]byte(tok), []byte(want))
}

// handlePlaybackToken issues a short-lived signed token for the playback params
// the caller intends to use, so the review UI can build a QR download link that
// works on a phone without a session. Session-gated (only an authenticated
// operator can mint tokens).
func (s *Server) handlePlaybackToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	exp := strconv.FormatInt(time.Now().Add(6*time.Hour).Unix(), 10)
	tok := s.playbackSig(q.Get("id"), atoiDefault(q.Get("channel"), 0), q.Get("start"), q.Get("end"), q.Get("fast"), q.Get("download"), exp)
	writeJSON(w, http.StatusOK, map[string]string{"token": tok, "exp": exp})
}

// handleConfig exposes the bootstrap payload used to gate optional UI surfaces.
func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	max := s.cfg.Defaults.MaxReviewHours
	if max <= 0 {
		max = 72
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"maxReviewHours": max,
		"role":           s.sessionRole(r),
		"redbidaEnabled": s.cfg.Redbida.Enabled,
	})
}
