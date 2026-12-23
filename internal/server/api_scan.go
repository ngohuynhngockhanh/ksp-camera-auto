package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/bulk"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/discovery"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/scheduler"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/updater"
)

// scanTimeout bounds how long a single /api/scan request may take: UDP
// discovery methods run concurrently and the nmap fallback is a bounded TCP
// connect scan, so a modest ceiling keeps the request from hanging the UI.
const scanTimeout = 6 * time.Second

// Package-level hooks swappable in unit tests.
var (
	runDiscoveryScan   = discovery.Scan
	runSubnetScan      = discovery.ScanSubnet
	listScanInterfaces = discovery.ListScanInterfaces
)

// w2RuntimeState holds per-Server W2 runtime components without altering the
// frozen Server struct in server.go.
type w2RuntimeState struct {
	mu             sync.Mutex
	ipRecoverer    *discovery.IPRecoverer
	patrols        *scheduler.PatrolManager
	updaterFactory func(*Server) (*updater.Updater, error)
}

var (
	w2StatesMu sync.Mutex
	w2States   = make(map[*Server]*w2RuntimeState)
)

func (s *Server) w2State() *w2RuntimeState {
	w2StatesMu.Lock()
	defer w2StatesMu.Unlock()
	st, ok := w2States[s]
	if !ok {
		st = &w2RuntimeState{
			patrols: scheduler.NewPatrolManager(),
		}
		w2States[s] = st
	}
	return st
}

// stopW2Workers cleanly halts any W2 background workers associated with s.
func (s *Server) stopW2Workers() {
	w2StatesMu.Lock()
	st, ok := w2States[s]
	if ok {
		delete(w2States, s)
	}
	w2StatesMu.Unlock()
	if !ok || st == nil {
		return
	}
	st.mu.Lock()
	rec := st.ipRecoverer
	pm := st.patrols
	st.mu.Unlock()
	if rec != nil {
		rec.Stop()
	}
	if pm != nil {
		pm.StopAll()
	}
}

func (s *Server) getOrInitIPRecoverer() *discovery.IPRecoverer {
	st := s.w2State()
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.ipRecoverer != nil {
		return st.ipRecoverer
	}
	mins := s.cfg.IPRecovery.IntervalMinutes
	if mins <= 0 {
		mins = 10
	}
	st.ipRecoverer = discovery.NewIPRecoverer(s.inv, discovery.RecoveryOptions{
		Enabled:   s.cfg.IPRecovery.Enabled,
		AutoApply: s.cfg.IPRecovery.AutoApply,
		Interval:  time.Duration(mins) * time.Minute,
		ScanFunc: func(ctx context.Context) ([]discovery.RecoveryCandidate, error) {
			res, err := runDiscoveryScan(ctx, scanTimeout)
			if err != nil {
				return nil, err
			}
			return discovery.CandidatesFromResults(res), nil
		},
		OnRecovered: func(rec discovery.RecoveryRecord) {
			if s.events != nil {
				s.events.SyncInventory()
			}
			s.writeW2Audit("system", "system", "", "ip_recovery.update", rec.DeviceID, true,
				fmt.Sprintf("DHCP IP updated %s -> %s (match=%s)", rec.OldHost, rec.NewHost, rec.MatchBy))
		},
	})
	return st.ipRecoverer
}

func (s *Server) writeW2Audit(actor, role, clientIP, action, target string, ok bool, detail string) {
	if s == nil || s.EventStore() == nil {
		return
	}
	now := time.Now().UTC()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.EventStore().InsertAudit(ctx, eventstore.AuditEntry{
		TSUnix:   now.Unix(),
		TSISO:    now.Format(time.RFC3339),
		Actor:    actor,
		Role:     role,
		ClientIP: clientIP,
		Action:   action,
		Target:   target,
		OK:       ok,
		Detail:   detail,
	})
}

func (s *Server) requireAdminRole(w http.ResponseWriter, r *http.Request) bool {
	role := s.sessionRole(r)
	if role == "" {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return false
	}
	if role != "admin" {
		writeErr(w, http.StatusForbidden, "chỉ tài khoản quản trị (admin) mới có quyền này")
		return false
	}
	return true
}

// registerW2Routes mounts all Wave 1 Slice W2 HTTP routes onto mux (per-NIC
// discovery, DHCP IP recovery, password-free CSV import/export, PTZ preset
// patrol, encrypted .kspcfg backup/import, redacted SupportBundle.zip, and
// Ed25519 self-OTA check/apply).
func (s *Server) registerW2Routes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	api := func(h http.HandlerFunc) http.Handler {
		return s.requireAuth(limitBody(8<<20, h))
	}
	// Per-NIC LAN discovery & DHCP MAC/Serial auto-IP recovery
	mux.Handle("/api/scan/interfaces", api(s.handleScanInterfaces))
	mux.Handle("/api/ip-recovery/status", api(s.handleIPRecoveryStatus))
	mux.Handle("/api/ip-recovery/run", api(s.handleIPRecoveryRun))

	// 200-channel password-free CSV import/export
	mux.Handle("/api/cameras/csv", api(s.handleCamerasCSVExport))
	mux.Handle("/api/cameras/csv/import", api(s.handleCamerasCSVImport))

	// PTZ preset patrol scheduler
	mux.Handle("/api/ptz/patrol", api(s.handlePTZPatrol))

	// Encrypted .kspcfg backup/import (16 MiB cap) & redacted SupportBundle.zip
	mux.Handle("/api/backup/kspcfg/export", api(s.handleBackupKspcfgExport))
	mux.Handle("/api/backup/kspcfg/import", s.requireAuth(limitBody(16<<20, http.HandlerFunc(s.handleBackupKspcfgImport))))
	mux.Handle("/api/support/bundle", api(s.handleSupportBundle))

	// Ed25519 + SHA-256 self-OTA (Admin web ONLY — never exposed to MCP)
	mux.Handle("/api/updater/check", api(s.handleUpdaterCheck))
	mux.Handle("/api/updater/apply", api(s.handleUpdaterApply))
}

// scanReq is the body of POST /api/scan.
type scanReq struct {
	Method string `json:"method"`          // "all" (default), "onvif", "dahua", "hikvision", "xiongmai", "seetong", "tplink", "nmap"
	Subnet string `json:"subnet"`          // required when method == "nmap" unless iface is set, e.g. "192.168.1.0/24"
	Iface  string `json:"iface,omitempty"` // optional NIC name (e.g. "eth0", "end0") to target a specific NIC subnet
}

// handleScanInterfaces handles GET /api/scan/interfaces: enumerate active,
// non-loopback, non-virtual NICs with their IPv4 CIDRs and MAC addresses.
func (s *Server) handleScanInterfaces(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireAdminRole(w, r) {
		return
	}
	ifaces, err := listScanInterfaces()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "enumerate interfaces: "+err.Error())
		return
	}
	if ifaces == nil {
		ifaces = []discovery.ScanInterface{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"interfaces": ifaces,
	})
}

func resolveRequestedScanIface(name string) (discovery.ScanInterface, error) {
	target := strings.TrimSpace(name)
	ifaces, err := listScanInterfaces()
	if err != nil {
		return discovery.ScanInterface{}, fmt.Errorf("list scan interfaces: %w", err)
	}
	for _, nic := range ifaces {
		if strings.EqualFold(nic.Name, target) {
			return nic, nil
		}
	}
	return discovery.ScanInterface{}, fmt.Errorf("interface %q not found or inactive", target)
}

// handleScan handles POST /api/scan: run LAN camera discovery and return the
// candidates found so the UI can offer a one-click "add to inventory".
func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req scanReq
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
	}
	if req.Method == "" {
		req.Method = "all"
	}

	var targetNIC *discovery.ScanInterface
	if strings.TrimSpace(req.Iface) != "" {
		nic, err := resolveRequestedScanIface(req.Iface)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		targetNIC = &nic
		if req.Method == "nmap" && strings.TrimSpace(req.Subnet) == "" {
			req.Subnet = nic.CIDR
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), scanTimeout)
	defer cancel()

	var (
		results []discovery.Result
		err     error
	)
	switch req.Method {
	case "all":
		results, err = runDiscoveryScan(ctx, scanTimeout)
	case "onvif", "dahua", "hikvision", "xiongmai", "seetong", "tplink":
		results, err = scanAndFilter(ctx, req.Method)
	case "nmap":
		if strings.TrimSpace(req.Subnet) == "" {
			writeErr(w, http.StatusBadRequest, "subnet is required for nmap scan")
			return
		}
		results, err = runSubnetScan(ctx, req.Subnet)
	default:
		writeErr(w, http.StatusBadRequest, "method must be one of: all, onvif, dahua, hikvision, xiongmai, seetong, tplink, nmap")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if targetNIC != nil && req.Method != "nmap" {
		cidrs := targetNIC.CIDRs
		if len(cidrs) == 0 && targetNIC.CIDR != "" {
			cidrs = []string{targetNIC.CIDR}
		}
		results = discovery.FilterResultsByCIDRs(results, cidrs)
	}
	if results == nil {
		results = []discovery.Result{}
	}
	writeJSON(w, http.StatusOK, results)
}

// handleIPRecoveryStatus handles GET /api/ip-recovery/status.
func (s *Server) handleIPRecoveryStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireAdminRole(w, r) {
		return
	}
	rec := s.getOrInitIPRecoverer()
	writeJSON(w, http.StatusOK, rec.Status())
}

// handleIPRecoveryRun handles POST /api/ip-recovery/run: triggers an on-demand
// DHCP MAC/Serial IP recovery pass (with optional dry_run preview and optional
// background config updates).
func (s *Server) handleIPRecoveryRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireAdminRole(w, r) {
		return
	}

	var req struct {
		Apply           *bool  `json:"apply,omitempty"`
		DryRun          bool   `json:"dry_run,omitempty"`
		DryRunAlt       bool   `json:"dryRun,omitempty"`
		Iface           string `json:"iface,omitempty"`
		Enabled         *bool  `json:"enabled,omitempty"`
		AutoApply       *bool  `json:"auto_apply,omitempty"`
		AutoApplyAlt    *bool  `json:"autoApply,omitempty"`
		IntervalMinutes *int   `json:"interval_minutes,omitempty"`
		IntervalAlt     *int   `json:"intervalMinutes,omitempty"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
	}

	rec := s.getOrInitIPRecoverer()

	// Optional background configuration update.
	cfgChanged := false
	newCfg := s.cfg.IPRecovery
	if req.Enabled != nil {
		newCfg.Enabled = *req.Enabled
		cfgChanged = true
	}
	if req.AutoApply != nil {
		newCfg.AutoApply = *req.AutoApply
		cfgChanged = true
	} else if req.AutoApplyAlt != nil {
		newCfg.AutoApply = *req.AutoApplyAlt
		cfgChanged = true
	}
	var intervalMin *int
	if req.IntervalMinutes != nil {
		intervalMin = req.IntervalMinutes
	} else if req.IntervalAlt != nil {
		intervalMin = req.IntervalAlt
	}
	if intervalMin != nil {
		v := *intervalMin
		if v < 1 {
			v = 1
		}
		if v > 1440 {
			v = 1440
		}
		newCfg.IntervalMinutes = v
		cfgChanged = true
	}
	if cfgChanged {
		s.cfg.IPRecovery = newCfg
		rec.UpdateConfig(newCfg.Enabled, newCfg.AutoApply, time.Duration(newCfg.IntervalMinutes)*time.Minute)
		if newCfg.Enabled {
			rec.Start(context.Background())
		} else {
			rec.Stop()
		}
		if s.cfg.ConfigPath != "" {
			_ = config.SaveSection(s.cfg.ConfigPath, "ip_recovery", newCfg, s.cfg)
		}
	}

	dryRun := req.DryRun || req.DryRunAlt
	apply := !dryRun
	if req.Apply != nil {
		apply = *req.Apply
		dryRun = !apply
	}

	ctx, cancel := context.WithTimeout(r.Context(), scanTimeout+5*time.Second)
	defer cancel()

	// Optional NIC filtering via temporary scoped recoverer pass if iface requested.
	var (
		recovered []discovery.RecoveryRecord
		err       error
	)
	if strings.TrimSpace(req.Iface) != "" {
		nic, nicErr := resolveRequestedScanIface(req.Iface)
		if nicErr != nil {
			writeErr(w, http.StatusBadRequest, nicErr.Error())
			return
		}
		cidrs := nic.CIDRs
		if len(cidrs) == 0 && nic.CIDR != "" {
			cidrs = []string{nic.CIDR}
		}
		scoped := discovery.NewIPRecoverer(s.inv, discovery.RecoveryOptions{
			ScanFunc: func(c context.Context) ([]discovery.RecoveryCandidate, error) {
				res, sErr := runDiscoveryScan(c, scanTimeout)
				if sErr != nil {
					return nil, sErr
				}
				return discovery.CandidatesFromResults(discovery.FilterResultsByCIDRs(res, cidrs)), nil
			},
			OnRecovered: func(rrec discovery.RecoveryRecord) {
				if s.events != nil {
					s.events.SyncInventory()
				}
				s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "ip_recovery.update", rrec.DeviceID, true,
					fmt.Sprintf("DHCP IP updated %s -> %s (iface=%s match=%s)", rrec.OldHost, rrec.NewHost, nic.Name, rrec.MatchBy))
			},
		})
		recovered, err = scoped.RunOnce(ctx, apply)
	} else {
		recovered, err = rec.RunOnce(ctx, apply)
	}

	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if recovered == nil {
		recovered = []discovery.RecoveryRecord{}
	}
	s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "ip_recovery.run", req.Iface, true,
		fmt.Sprintf("dry_run=%v matched=%d", dryRun, len(recovered)))

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"dry_run":   dryRun,
		"recovered": recovered,
		"status":    rec.Status(),
	})
}

// handlePTZPatrol handles GET /api/ptz/patrol and POST /api/ptz/patrol.
func (s *Server) handlePTZPatrol(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminRole(w, r) {
		return
	}
	pm := s.w2State().patrols

	switch r.Method {
	case http.MethodGet:
		active := pm.List()
		if active == nil {
			active = []scheduler.PatrolStatus{}
		}
		scheduled := make([]*scheduler.Job, 0)
		if s.scheduler != nil {
			for _, j := range s.scheduler.ListJobs() {
				if j != nil && j.ActionType == scheduler.ActionTypePTZPatrol {
					scheduled = append(scheduled, j)
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"active":    active,
			"scheduled": scheduled,
		})

	case http.MethodPost:
		var req struct {
			Action    string                 `json:"action"` // "start" (default), "stop", "schedule", "status"
			DeviceID  string                 `json:"deviceId"`
			DeviceAlt string                 `json:"device_id"`
			Channel   int                    `json:"channel"`
			Steps     []scheduler.PatrolStep `json:"steps"`
			Loop      bool                   `json:"loop"`
			Cycles    int                    `json:"cycles"`
			All       bool                   `json:"all"`
			JobID     string                 `json:"jobId"`
			JobName   string                 `json:"jobName"`
			Schedule  *scheduler.Schedule    `json:"schedule,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		devID := strings.TrimSpace(req.DeviceID)
		if devID == "" {
			devID = strings.TrimSpace(req.DeviceAlt)
		}
		if devID != "" {
			if dev, ok := s.inv.Get(devID); ok {
				req.Channel = dev.ResolveChannel(req.Channel)
			}
		}
		action := strings.ToLower(strings.TrimSpace(req.Action))
		if action == "" {
			if req.Schedule != nil {
				action = "schedule"
			} else if len(req.Steps) > 0 {
				action = "start"
			} else {
				action = "status"
			}
		}

		switch action {
		case "status":
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":     true,
				"active": pm.List(),
			})

		case "stop":
			if req.All {
				n := pm.StopAll()
				s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "ptz_patrol.stop_all", "*", true, fmt.Sprintf("stopped=%d", n))
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stopped": n})
				return
			}
			if devID == "" {
				writeErr(w, http.StatusBadRequest, "deviceId is required (or set all:true)")
				return
			}
			stopped := pm.Stop(devID, req.Channel)
			s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "ptz_patrol.stop", devID, true, fmt.Sprintf("channel=%d stopped=%v", req.Channel, stopped))
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stopped": stopped, "deviceId": devID, "channel": req.Channel})

		case "start":
			st, err := pm.Start(s.inv, scheduler.PatrolStartConfig{
				DeviceID: devID,
				Channel:  req.Channel,
				Steps:    req.Steps,
				Loop:     req.Loop,
				Cycles:   req.Cycles,
			})
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "ptz_patrol.start", st.DeviceID, true,
				fmt.Sprintf("channel=%d steps=%d loop=%v", st.Channel, len(st.Steps), st.Loop))
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "patrol": st})

		case "schedule":
			if s.scheduler == nil {
				writeErr(w, http.StatusServiceUnavailable, "scheduler is not initialized")
				return
			}
			if req.Schedule == nil {
				writeErr(w, http.StatusBadRequest, "schedule is required for action=schedule")
				return
			}
			act := &scheduler.PTZPatrolAction{
				DeviceID: devID,
				Channel:  req.Channel,
				Steps:    req.Steps,
				Cycles:   req.Cycles,
			}
			if err := act.Validate(); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			jobName := strings.TrimSpace(req.JobName)
			if jobName == "" {
				jobName = act.Summary()
			}
			job := &scheduler.Job{
				ID:         strings.TrimSpace(req.JobID),
				Name:       jobName,
				Enabled:    true,
				Schedule:   *req.Schedule,
				ActionType: scheduler.ActionTypePTZPatrol,
				Action:     act,
			}
			if err := s.scheduler.AddJob(job); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "ptz_patrol.schedule", devID, true, fmt.Sprintf("jobId=%s", job.ID))
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job": job})

		default:
			writeErr(w, http.StatusBadRequest, "action must be one of: start, stop, schedule, status")
		}

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// tryPasswordReq is the body of POST /api/scan/try-password.
type tryPasswordReq struct {
	Targets        []bulk.CredTestTarget `json:"targets"`
	Username       string                `json:"username"`
	Password       string                `json:"password"`
	TimeoutSeconds int                   `json:"timeoutSeconds"`
}

// handleTryPassword handles POST /api/scan/try-password: sequentially try
// one username/password against a caller-supplied list of scanned (not yet
// in inventory) devices, streaming a "result" event per device as it
// completes (SSE, same wire format as /api/apply) so the UI can highlight
// each row live rather than waiting for the whole batch.
func (s *Server) handleTryPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req tryPasswordReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if len(req.Targets) == 0 {
		writeErr(w, http.StatusBadRequest, "targets is required")
		return
	}
	if req.Username == "" {
		writeErr(w, http.StatusBadRequest, "username is required")
		return
	}

	// Sequential run can take a while for a large selection; scale the
	// overall deadline by target count, same reasoning as handleApply.
	to := s.reqTimeout(req.TimeoutSeconds)
	ctx, cancel := context.WithTimeout(r.Context(), to*time.Duration(len(req.Targets)+1))
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)

	emit := func(ev bulk.CredTestEvent) {
		if r.Context().Err() != nil {
			return
		}
		b, err := json.Marshal(ev)
		if err != nil {
			log.Printf("encode try-password event: %v", err)
			return
		}
		if _, err := w.Write([]byte("data: " + string(b) + "\n\n")); err != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}

	bulk.TryPasswords(ctx, req.Targets, req.Username, req.Password, s.cfg.Defaults, to, emit)
}

// viaForMethod maps a request "method" value to the discovery.Result.Via tag
// it corresponds to.
func viaForMethod(method string) string {
	if method == "hikvision" {
		return "hikvision-sadp"
	}
	return method
}

// scanAndFilter runs the full multi-method Scan and keeps only the results
// that came from the requested method, so a single-protocol request still
// benefits from Scan's concurrent fan-out instead of needing a bespoke
// single-method entry point.
func scanAndFilter(ctx context.Context, method string) ([]discovery.Result, error) {
	all, err := runDiscoveryScan(ctx, scanTimeout)
	if err != nil {
		return nil, err
	}
	via := viaForMethod(method)
	out := make([]discovery.Result, 0, len(all))
	for _, r := range all {
		if r.Via == via {
			out = append(out, r)
		}
	}
	return out, nil
}
