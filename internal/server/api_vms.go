package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/talk"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/vmsuplink"
)

// Per-Server VMS uplink service registry (avoids adding fields to server.go so
// W3 has zero file collisions with W0/W1/W2/W4/W5/W6).
var (
	w3VMSMu       sync.Mutex
	w3VMSServices = map[*Server]*vmsuplink.Service{}
)

// registerW3Routes mounts all Wave-1 W3 endpoints (Pure-Go 2-Way Audio PTT/Broadcast
// and Hardware-Locked KSP VMS Uplink /api/vms/*) onto mux.
func (s *Server) registerW3Routes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	// Ensure VMS uplink service is initialized and bound to MCP read-only status tool.
	svc := s.vmsUplink()
	if s.mcp != nil && svc != nil {
		s.mcp.SetVMSUplinkStatusProvider(func() vmsuplink.StatusSnapshot {
			return svc.Status()
		})
	}

	// 1. Pure-Go 2-Way Audio PTT & Multi-Cam Broadcast (/api/talk/*)
	s.registerTalkRoutes(mux)

	// 2. Hardware-Locked VMS Uplink / Feeder (/api/vms/*)
	// Box Web Admin ONLY for pairing token mint/info/revoke (never accessible via VMS Bearer or viewer!).
	mux.Handle("/api/vms/pair-token", s.requireAdminOnly(limitBody(64<<10, http.HandlerFunc(s.handleVMSPairToken))))

	// Challenge-response cryptographic hardware attestation handshake (pairing token authenticated).
	mux.Handle("/api/vms/handshake", limitBody(64<<10, http.HandlerFunc(s.handleVMSHandshake)))

	// Strict Bearer-only authenticated VMS endpoints (NEVER accept ?token= query param!).
	vmsAuth := func(h http.HandlerFunc) http.Handler {
		return s.requireVMSSession(limitBody(1<<20, h))
	}
	vmsStreamAuth := func(h http.HandlerFunc) http.Handler {
		return s.requireVMSSession(http.HandlerFunc(h))
	}

	mux.Handle("/api/vms/catalog", vmsAuth(s.handleVMSCatalog))
	mux.Handle("/api/vms/feed/", vmsStreamAuth(s.handleVMSFeed))
	mux.Handle("/api/vms/snapshot", vmsStreamAuth(s.handleVMSSnapshot))
	mux.Handle("/api/vms/snapshot/", vmsStreamAuth(s.handleVMSSnapshot))
	mux.Handle("/api/vms/events/stream", vmsStreamAuth(s.handleVMSEventsStream))
	mux.Handle("/api/vms/ptz", vmsAuth(s.handleVMSPTZ))
	mux.Handle("/api/vms/talk", vmsStreamAuth(s.handleVMSTalk))
	mux.Handle("/api/vms/talk/", vmsStreamAuth(s.handleVMSTalk))
	mux.Handle("/api/vms/deterrence", vmsAuth(s.handleVMSDeterrence))
	mux.Handle("/api/vms/recordings", vmsAuth(s.handleVMSRecordings))
	mux.Handle("/api/vms/recordings/", vmsAuth(s.handleVMSRecordings))
	mux.Handle("/api/vms/playback", vmsStreamAuth(s.handleVMSPlayback))
	mux.Handle("/api/vms/playback/", vmsStreamAuth(s.handleVMSPlayback))
}

func (s *Server) vmsUplink() *vmsuplink.Service {
	w3VMSMu.Lock()
	defer w3VMSMu.Unlock()
	if svc, ok := w3VMSServices[s]; ok && svc != nil {
		return svc
	}

	id, err := vmsuplink.LoadOrCreateIdentity(vmsuplink.IdentityOptions{
		ConfigPath:     s.cfg.ConfigPath,
		BoxID:          s.cfg.VMSUplink.BoxID,
		BoxName:        s.cfg.VMSUplink.BoxName,
		EventsBoxID:    s.cfg.Events.BoxID,
		Ed25519KeyPath: s.cfg.VMSUplink.Ed25519KeyPath,
		BoxCertPath:    s.cfg.VMSUplink.BoxCertPath,
	})
	if err != nil {
		// Fall back to ephemeral in-memory key if disk path is read-only.
		id, _ = vmsuplink.LoadOrCreateIdentity(vmsuplink.IdentityOptions{
			BoxID:       s.cfg.VMSUplink.BoxID,
			BoxName:     s.cfg.VMSUplink.BoxName,
			EventsBoxID: s.cfg.Events.BoxID,
		})
	}

	var saveTokenFn func(string) error
	if strings.TrimSpace(s.cfg.ConfigPath) != "" {
		cfgPath := s.cfg.ConfigPath
		baseCfg := s.cfg
		saveTokenFn = func(tok string) error {
			updated := baseCfg.VMSUplink
			updated.PairingToken = tok
			return config.SaveVMSUplinkConfig(cfgPath, updated, baseCfg)
		}
	}

	svc, _ := vmsuplink.NewService(vmsuplink.ServiceOptions{
		Identity:         id,
		Enabled:          s.cfg.VMSUplink.Enabled,
		KspcamVersion:    s.version,
		InitialToken:     s.cfg.VMSUplink.PairingToken,
		SessionTTLHours:  s.cfg.VMSUplink.SessionTTLHours,
		HMACKey:          s.dlKey,
		SavePairingToken: saveTokenFn,
	})
	w3VMSServices[s] = svc
	return svc
}

func (s *Server) cleanupW3State() {
	w3VMSMu.Lock()
	delete(w3VMSServices, s)
	w3VMSMu.Unlock()
}

// requireVMSSession enforces Authorization: Bearer <session_token> ONLY and
// strictly rejects ?token= / ?access_token= / ?session_token= query params (401).
func (s *Server) requireVMSSession(next http.Handler) http.Handler {
	return s.vmsUplink().RequireSession(next)
}

// --- 1. Pairing Token Provisioning (Box Web Admin ONLY) ---

func (s *Server) handleVMSPairToken(w http.ResponseWriter, r *http.Request) {
	svc := s.vmsUplink()
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, svc.PairingInfo())

	case http.MethodPost:
		var req struct {
			TTLMinutes int    `json:"ttlMinutes"`
			Label      string `json:"label"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&req)
		}
		info, err := svc.MintPairingToken(req.TTLMinutes, req.Label)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, info)

	case http.MethodDelete:
		if err := svc.RevokePairingToken(); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// --- 2. Hardware-Locked Ed25519 Attestation Handshake (POST /api/vms/handshake) ---

func (s *Server) handleVMSHandshake(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req vmsuplink.HandshakeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	resp, err := s.vmsUplink().Handshake(req)
	if err != nil {
		switch {
		case errors.Is(err, vmsuplink.ErrInvalidNonce):
			writeErr(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, vmsuplink.ErrPairingNotConfigured),
			errors.Is(err, vmsuplink.ErrPairingTokenInvalid),
			errors.Is(err, vmsuplink.ErrPairingTokenExpired):
			writeErr(w, http.StatusUnauthorized, err.Error())
		default:
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- 3. Sanitized Camera Catalog (GET /api/vms/catalog — 0 passwords, 0 rtsp://) ---

type vmsCatalogResponse struct {
	BoxID     string         `json:"box_id"`
	MachineID string         `json:"machine_id"`
	Cameras   []vmsBoxCamera `json:"cameras"`
}

type vmsBoxCamera struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Vendor   string          `json:"vendor"`
	IsNVR    bool            `json:"isNvr"`
	Online   bool            `json:"online"`
	Channels []vmsBoxChannel `json:"channels"`
}

type vmsBoxChannel struct {
	Channel    int    `json:"channel"`
	Name       string `json:"name"`
	Codec      string `json:"codec"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	FPS        int    `json:"fps"`
	AudioCodec string `json:"audioCodec,omitempty"`
	PTZ        bool   `json:"ptz"`
	Talk       bool   `json:"talk"`
	Deterrence bool   `json:"deterrence"`
}

func sanitizeVMSLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.Contains(lower, "rtsp://") || strings.Contains(lower, "rtsps://") || strings.Contains(lower, "onvif://") {
		return "camera"
	}
	return s
}

func (s *Server) handleVMSCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := s.vmsUplink().Identity()
	devices := s.inv.List()

	cameras := make([]vmsBoxCamera, 0, len(devices))
	for _, d := range devices {
		name := sanitizeVMSLabel(d.Name)
		if name == "" {
			name = sanitizeVMSLabel(d.ChannelName)
		}
		if name == "" {
			name = sanitizeVMSLabel(d.NVRName)
		}
		if name == "" {
			name = sanitizeVMSLabel(d.ID)
		}

		chNum := 0
		if d.NVRID == "" && d.NVRChannel > 1 {
			chNum = d.NVRChannel - 1
		}
		chName := sanitizeVMSLabel(d.ChannelName)
		if chName == "" {
			chName = name
		}

		talkCaps := talk.DeviceCapabilities(d)
		deterrenceCap := d.Vendor == config.VendorDahua ||
			d.Vendor == config.VendorHikvision ||
			d.Vendor == config.VendorTiandy ||
			d.Vendor == config.VendorUniview ||
			d.Vendor == config.VendorONVIF

		cameras = append(cameras, vmsBoxCamera{
			ID:     d.ID,
			Name:   name,
			Vendor: string(d.Vendor),
			IsNVR:  d.IsNVR,
			Online: true,
			Channels: []vmsBoxChannel{
				{
					Channel:    chNum,
					Name:       chName,
					Codec:      "H265",
					Width:      1920,
					Height:     1080,
					FPS:        20,
					AudioCodec: string(talkCaps.Codec),
					PTZ:        true,
					Talk:       talkCaps.Supported,
					Deterrence: deterrenceCap,
				},
			},
		})
	}

	writeJSON(w, http.StatusOK, vmsCatalogResponse{
		BoxID:     id.BoxID,
		MachineID: id.MachineID,
		Cameras:   cameras,
	})
}

// --- 4. LiveHub Single-Pull Feed (GET /api/vms/feed/{id}?ch=0&stream=0|1&format=fmp4|ws) ---

func extractPathOrQueryID(r *http.Request, prefix string) string {
	if strings.HasPrefix(r.URL.Path, prefix) {
		rest := strings.TrimPrefix(r.URL.Path, prefix)
		rest = strings.Trim(rest, "/")
		if rest != "" {
			if unesc, err := url.PathUnescape(rest); err == nil && strings.TrimSpace(unesc) != "" {
				return strings.TrimSpace(unesc)
			}
			return strings.TrimSpace(rest)
		}
	}
	return strings.TrimSpace(r.URL.Query().Get("id"))
}

func (s *Server) handleVMSFeed(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	devID := extractPathOrQueryID(r, "/api/vms/feed/")
	if devID == "" {
		writeErr(w, http.StatusBadRequest, "missing device id")
		return
	}
	if _, found := s.inv.Get(devID); !found {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}
	q := r.URL.Query()
	ch := atoiDefault(q.Get("ch"), atoiDefault(q.Get("channel"), 0))
	if ch < 0 {
		writeErr(w, http.StatusBadRequest, "invalid channel")
		return
	}
	stream := atoiDefault(q.Get("stream"), 0)
	if stream < 0 || stream > 2 {
		writeErr(w, http.StatusBadRequest, "invalid stream (must be 0, 1, or 2)")
		return
	}
	if s.liveHub == nil {
		writeErr(w, http.StatusServiceUnavailable, "live hub unavailable")
		return
	}

	key := livehub.StreamKey{
		DeviceID: devID,
		Channel:  ch,
		Stream:   stream,
	}

	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "ws" || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		mode := livehub.ModeFMP4
		if strings.EqualFold(strings.TrimSpace(q.Get("mode")), "raw") {
			mode = livehub.ModeRaw
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			InsecureSkipVerify: true, // Authenticated via Authorization: Bearer session token
		})
		if err != nil {
			return
		}
		_ = vmsuplink.ServeWSFeed(r.Context(), conn, s.liveHub, key, mode)
		return
	}

	// Default: continuous HTTP chunked ISO-BMFF fMP4 feed (zero extra RTSP pull,
	// strips 1-byte WS tag, drops IsText & G.711, NO 10-minute session timeout!).
	sub, err := s.liveHub.Subscribe(r.Context(), key, livehub.ModeFMP4)
	if err != nil {
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, livehub.ErrDeviceNotFound):
			status = http.StatusNotFound
		case errors.Is(err, livehub.ErrTooManyStreams), errors.Is(err, livehub.ErrTooManyViewers), errors.Is(err, livehub.ErrHubClosed):
			status = http.StatusServiceUnavailable
		case errors.Is(err, livehub.ErrUnsupportedVendor):
			status = http.StatusNotImplemented
		}
		writeErr(w, status, err.Error())
		return
	}
	defer sub.Close()

	_ = vmsuplink.ServeFMP4Feed(r.Context(), w, sub)
}

// --- 5. Snapshot (GET /api/vms/snapshot/{id} or /api/vms/snapshot?id=&ch=&stream=) ---

func (s *Server) handleVMSSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	devID := extractPathOrQueryID(r, "/api/vms/snapshot/")
	if devID == "" {
		writeErr(w, http.StatusBadRequest, "missing device id")
		return
	}
	clone := r.Clone(r.Context())
	q := clone.URL.Query()
	q.Set("id", devID)
	if !q.Has("channel") && q.Has("ch") {
		q.Set("channel", q.Get("ch"))
	}
	clone.URL.RawQuery = q.Encode()
	s.handleSnapshot(w, clone)
}

// --- 6. Live Events SSE with Last-Event-ID Cursor Replay (GET /api/vms/events/stream) ---

func (s *Server) handleVMSEventsStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// Subscribe BEFORE cursor replay so no event published during replay is lost.
	var (
		ch    <-chan eventbus.Event
		unsub func()
	)
	if s.events != nil {
		ch, unsub = s.events.Subscribe()
		defer unsub()
	}

	seenReplay := make(map[string]struct{})
	lastID := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if lastID == "" {
		lastID = strings.TrimSpace(r.URL.Query().Get("lastEventId"))
	}
	if lastID != "" && s.EventStore() != nil {
		if missed, err := s.EventStore().EventsSinceID(r.Context(), lastID, 200); err == nil {
			boxID := s.vmsUplink().Identity().BoxID
			for _, m := range missed {
				ev := eventbus.Event{
					ID:          m.ID,
					BoxID:       m.BoxID,
					DeviceID:    m.DeviceID,
					DeviceName:  m.DeviceName,
					Vendor:      m.Vendor,
					Host:        m.Host,
					Channel:     m.Channel,
					EventType:   m.EventType,
					SubType:     m.SubType,
					State:       m.State,
					Source:      m.Source,
					Summary:     m.Summary,
					Timestamp:   m.TSISO,
					HasSnapshot: m.HasSnapshot,
					SnapshotURL: m.SnapshotPath,
					Metadata:    m.Metadata,
				}
				if ev.BoxID == "" {
					ev.BoxID = boxID
				}
				if b, merr := json.Marshal(ev); merr == nil {
					if ev.ID != "" {
						seenReplay[ev.ID] = struct{}{}
						_, _ = fmt.Fprintf(w, "id: %s\n", ev.ID)
					}
					_, _ = fmt.Fprintf(w, "event: security_event\ndata: %s\n\n", b)
					flusher.Flush()
				}
			}
		}
	}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	boxID := s.vmsUplink().Identity().BoxID

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprintf(w, ": keepalive\n\n")
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.ID != "" {
				if _, dup := seenReplay[ev.ID]; dup {
					continue
				}
			}
			if ev.BoxID == "" {
				ev.BoxID = boxID
			}
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if ev.ID != "" {
				_, _ = fmt.Fprintf(w, "id: %s\n", ev.ID)
			}
			_, _ = fmt.Fprintf(w, "event: security_event\ndata: %s\n\n", b)
			flusher.Flush()
		}
	}
}

// --- 7. PTZ Control (POST /api/vms/ptz) ---

func (s *Server) handleVMSPTZ(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		DeviceID       string `json:"deviceId"`
		ID             string `json:"id"`
		Channel        int    `json:"channel"`
		Code           string `json:"code"`
		Speed          int    `json:"speed"`
		Preset         int    `json:"preset,omitempty"`
		Start          *bool  `json:"start,omitempty"`
		TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	devID := strings.TrimSpace(req.DeviceID)
	if devID == "" {
		devID = strings.TrimSpace(req.ID)
	}
	if devID == "" {
		writeErr(w, http.StatusBadRequest, "missing deviceId")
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
		if req.Preset > 0 {
			speed = req.Preset
		}
		if req.Start == nil {
			start = true
		}
	}

	cam, ctx, cancel, ok := s.openDeviceCamera(w, r, devID, req.TimeoutSeconds)
	if !ok {
		return
	}
	defer cancel()
	defer cam.Close()

	ptz, ok := cam.(camera.PTZControl)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ điều khiển PTZ")
		return
	}
	if err := ptz.PTZMove(ctx, req.Channel, req.Code, speed, start); err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- 8. 2-Way Audio Talk (WS /api/vms/talk/{id} or /api/vms/talk?ids=cam1,cam2) ---

func (s *Server) handleVMSTalk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	var ids []string
	if pathID := extractPathOrQueryID(r, "/api/vms/talk/"); pathID != "" {
		ids = append(ids, pathID)
	}
	ids = append(ids, splitCSV(q.Get("ids"))...)
	ch := atoiDefault(q.Get("ch"), atoiDefault(q.Get("channel"), 0))
	if ch < 0 {
		writeErr(w, http.StatusBadRequest, "invalid channel")
		return
	}
	codecRaw := strings.TrimSpace(q.Get("codec"))
	if codecRaw == "" {
		codecRaw = string(talk.CodecPCMA)
	}
	inCodec := talk.NormalizeCodec(codecRaw)
	inRate := atoiDefault(q.Get("rate"), talk.DefaultSampleRate)
	if inRate < 4000 || inRate > 48000 {
		inRate = talk.DefaultSampleRate
	}
	prefTransport := talk.TransportKind(strings.TrimSpace(q.Get("transport")))

	s.serveTalkWS(w, r, ids, ch, inCodec, inRate, prefTransport)
}

// --- 9. Active Deterrence & Alarm-Out Relay (POST /api/vms/deterrence) ---

func (s *Server) handleVMSDeterrence(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		DeviceID       string `json:"deviceId"`
		ID             string `json:"id"`
		Channel        int    `json:"channel"`
		Target         string `json:"target"`
		Enable         bool   `json:"enable"`
		PulseMs        int    `json:"pulseMs,omitempty"`
		TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	devID := strings.TrimSpace(req.DeviceID)
	if devID == "" {
		devID = strings.TrimSpace(req.ID)
	}
	if devID == "" {
		writeErr(w, http.StatusBadRequest, "missing deviceId")
		return
	}
	if strings.TrimSpace(req.Target) == "" {
		writeErr(w, http.StatusBadRequest, "target is required (white_light, light, speaker, or alarm_out)")
		return
	}

	// Delegate directly to W0's Server.triggerDeterrence (supports white_light|light|speaker|alarm_out + pulseMs).
	res, err := s.triggerDeterrence(r.Context(), deterrenceTriggerReq{
		ID:             devID,
		Channel:        req.Channel,
		Target:         req.Target,
		Enable:         req.Enable,
		PulseMs:        req.PulseMs,
		TimeoutSeconds: req.TimeoutSeconds,
	})
	if err != nil {
		if errors.Is(err, errDeterrenceDeviceNotFound) {
			writeErr(w, http.StatusNotFound, "device not found")
			return
		}
		writeIVMSCameraErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"target":  res.Target,
		"enable":  res.Enable,
		"pulseMs": res.PulseMs,
		"state":   res.Info,
	})
}

// --- 10. Edge Recordings (GET /api/vms/recordings/{id} or /api/vms/recordings?id=&ch=&start=&end=) ---

type vmsRecordingSegment struct {
	StartTime string `json:"startTime"`
	EndTime   string `json:"endTime"`
	Size      int64  `json:"size,omitempty"`
	Type      string `json:"type,omitempty"`
	Channel   int    `json:"channel,omitempty"`
}

func parseVMSTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return parsePlaybackTime(s)
}

func (s *Server) handleVMSRecordings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	devID := extractPathOrQueryID(r, "/api/vms/recordings/")
	if devID == "" {
		writeErr(w, http.StatusBadRequest, "missing device id")
		return
	}
	q := r.URL.Query()
	start, err := parseVMSTime(q.Get("start"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	end, err := parseVMSTime(q.Get("end"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ch := atoiDefault(q.Get("ch"), atoiDefault(q.Get("channel"), 0))
	d, found := s.inv.Get(devID)
	if !found {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}
	src, recCh := s.recordingSource(d, ch)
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
		writeErr(w, http.StatusNotImplemented, "thiết bị không hỗ trợ tra cứu lịch sử ghi hình")
		return
	}
	list, err := rec.FindRecordings(ctx, recCh, start, end)
	if err != nil {
		writeIVMSCameraErr(w, err)
		return
	}
	segs := make([]vmsRecordingSegment, 0, len(list))
	for _, item := range list {
		segs = append(segs, vmsRecordingSegment{
			StartTime: item.StartTime,
			EndTime:   item.EndTime,
			Size:      item.Length,
			Type:      item.Type,
			Channel:   item.Channel,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"segments": segs})
}

// --- 11. Edge Playback (GET /api/vms/playback/{id} or /api/vms/playback?id=&ch=&start=&end=&format=) ---

func (s *Server) handleVMSPlayback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	devID := extractPathOrQueryID(r, "/api/vms/playback/")
	if devID == "" {
		writeErr(w, http.StatusBadRequest, "missing device id")
		return
	}
	clone := r.Clone(r.Context())
	q := clone.URL.Query()
	q.Set("id", devID)
	if !q.Has("channel") && q.Has("ch") {
		q.Set("channel", strconv.Itoa(atoiDefault(q.Get("ch"), 0)))
	}
	if st, err := parseVMSTime(q.Get("start")); err == nil {
		q.Set("start", st.Local().Format("2006-01-02T15:04:05"))
	}
	if et, err := parseVMSTime(q.Get("end")); err == nil {
		q.Set("end", et.Local().Format("2006-01-02T15:04:05"))
	}
	clone.URL.RawQuery = q.Encode()
	s.handlePlayback(w, clone)
}
