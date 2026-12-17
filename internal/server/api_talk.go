package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/talk"
)

const (
	talkWSMaxReadBytes = 64 * 1024
	talkWSWriteTimeout = 5 * time.Second
)

// Injectable hooks for deterministic unit tests (never mutated in production).
var (
	talkOpener            talk.OpenerFunc = talk.OpenDeviceTalk
	talkToneFrameInterval                 = 20 * time.Millisecond
)

// registerTalkRoutes mounts pure-Go 2-way Audio PTT & Broadcast routes (Admin only).
func (s *Server) registerTalkRoutes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	adminAPI := func(h http.HandlerFunc) http.Handler {
		return s.requireAdminOnly(limitBody(1<<20, h))
	}
	mux.Handle("/api/talk/capabilities", adminAPI(s.handleTalkCapabilities))
	mux.Handle("/api/talk/ws", s.requireAdminOnly(http.HandlerFunc(s.handleTalkWS)))
	mux.Handle("/api/talk/tone", adminAPI(s.handleTalkTone))
}

// requireAdminOnly enforces an authenticated admin session (defense-in-depth on
// top of requireAuth, ensuring viewers and anonymous callers never reach sensitive
// W3 admin endpoints such as /api/talk/* or /api/vms/pair-token).
func (s *Server) requireAdminOnly(next http.Handler) http.Handler {
	return s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.sessionRole(r) != "admin" {
			writeErr(w, http.StatusForbidden, "chỉ tài khoản quản trị viên mới có quyền thực hiện thao tác này")
			return
		}
		next.ServeHTTP(w, r)
	}))
}

func (s *Server) talkMaxTargets() int {
	return talk.ClampMaxTargets(s.cfg.Talk.MaxBroadcastTargets)
}

func (s *Server) buildTalkOpenOptions(channel int, prefTransport talk.TransportKind, prefCodec talk.Codec, timeoutSec int) talk.OpenOptions {
	to := s.reqTimeout(timeoutSec)
	if to <= 0 || to > 15*time.Second {
		to = 8 * time.Second
	}
	rd := proxy.NewRouterDialer(s.proxyConfig(), "", to)
	return talk.OpenOptions{
		Channel:            channel,
		PreferredTransport: prefTransport,
		PreferredCodec:     prefCodec,
		Timeout:            to,
		DialContext:        rd.DialContext,
	}
}

func (s *Server) resolveTalkDevices(rawIDs []string) ([]config.Device, []string) {
	seen := make(map[string]struct{}, len(rawIDs))
	var devices []config.Device
	var missing []string
	for _, raw := range rawIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		dev, ok := s.inv.Get(id)
		if !ok {
			missing = append(missing, id)
			continue
		}
		devices = append(devices, dev)
	}
	return devices, missing
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// handleTalkCapabilities serves GET /api/talk/capabilities?id=<devId>&channel=0 (Admin only).
func (s *Server) handleTalkCapabilities(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "missing device id")
		return
	}
	dev, ok := s.inv.Get(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}
	caps := talk.DeviceCapabilities(dev)
	writeJSON(w, http.StatusOK, caps)
}

type talkToneReq struct {
	ID         string   `json:"id,omitempty"`
	IDs        []string `json:"ids,omitempty"`
	Channel    int      `json:"channel,omitempty"`
	FreqHz     float64  `json:"freqHz,omitempty"`
	DurationMs int      `json:"durationMs,omitempty"`
	Transport  string   `json:"transport,omitempty"`
	TimeoutSec int      `json:"timeoutSeconds,omitempty"`
}

// handleTalkTone serves POST /api/talk/tone (Admin only): broadcasts a pure-Go
// deterrence alert tone (default 587 Hz, 1500ms) across 1..N cameras concurrently.
func (s *Server) handleTalkTone(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req talkToneReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	ids := append([]string(nil), req.IDs...)
	if strings.TrimSpace(req.ID) != "" {
		ids = append(ids, req.ID)
	}
	if len(ids) == 0 {
		writeErr(w, http.StatusBadRequest, "at least one camera id is required")
		return
	}
	devices, missing := s.resolveTalkDevices(ids)
	if len(devices) == 0 {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("device(s) not found: %s", strings.Join(missing, ", ")))
		return
	}
	maxTargets := s.talkMaxTargets()
	if len(devices) > maxTargets {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("too many broadcast targets (%d > max %d)", len(devices), maxTargets))
		return
	}

	freqHz, durMs, _ := talk.ClampToneParams(req.FreqHz, req.DurationMs, talk.DefaultSampleRate)
	openOpts := s.buildTalkOpenOptions(req.Channel, talk.TransportKind(strings.TrimSpace(req.Transport)), "", req.TimeoutSec)

	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(durMs)*time.Millisecond+15*time.Second)
	defer cancel()

	results, err := talk.BroadcastTone(ctx, devices, openOpts, freqHz, durMs, maxTargets, talkToneFrameInterval, talkOpener)
	for _, mid := range missing {
		results = append(results, talk.TargetStatus{ID: mid, OK: false, Error: "device not found"})
	}
	if err != nil && errors.Is(err, talk.ErrTooManyTargets) {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	status := http.StatusOK
	okResp := true
	if errors.Is(err, talk.ErrNoActiveTargets) {
		status = http.StatusBadGateway
		okResp = false
	}
	writeJSON(w, status, map[string]any{
		"ok":         okResp,
		"freqHz":     freqHz,
		"durationMs": durMs,
		"results":    results,
	})
}

// handleTalkWS serves WS /api/talk/ws?ids=cam1,cam2&channel=0&codec=pcm16&rate=8000 (Admin only).
func (s *Server) handleTalkWS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !isAllowedWSOrigin(r) {
		writeErr(w, http.StatusForbidden, "origin not allowed")
		return
	}
	q := r.URL.Query()
	ids := splitCSV(q.Get("ids"))
	if id := strings.TrimSpace(q.Get("id")); id != "" {
		ids = append(ids, id)
	}
	ch := atoiDefault(q.Get("channel"), atoiDefault(q.Get("ch"), 0))
	if ch < 0 {
		writeErr(w, http.StatusBadRequest, "invalid channel")
		return
	}
	codecRaw := strings.TrimSpace(q.Get("codec"))
	if codecRaw == "" {
		codecRaw = string(talk.CodecPCM16) // Browser AudioWorklet default
	}
	inCodec := talk.NormalizeCodec(codecRaw)
	inRate := atoiDefault(q.Get("rate"), talk.DefaultSampleRate)
	if inRate < 4000 || inRate > 48000 {
		inRate = talk.DefaultSampleRate
	}
	prefTransport := talk.TransportKind(strings.TrimSpace(q.Get("transport")))

	s.serveTalkWS(w, r, ids, ch, inCodec, inRate, prefTransport)
}

type talkWSControlCmd struct {
	Cmd        string  `json:"cmd"`
	FreqHz     float64 `json:"freqHz,omitempty"`
	DurationMs int     `json:"durationMs,omitempty"`
}

// serveTalkWS upgrades r to a WebSocket, opens a bounded talk.Broadcaster across
// ids, and streams incoming browser AudioWorklet PCM16 / G.711 binary frames to
// all healthy camera talk sessions with per-target error isolation.
func (s *Server) serveTalkWS(
	w http.ResponseWriter,
	r *http.Request,
	ids []string,
	channel int,
	inCodec talk.Codec,
	inRate int,
	prefTransport talk.TransportKind,
) {
	if len(ids) == 0 {
		writeErr(w, http.StatusBadRequest, "missing camera ids")
		return
	}
	devices, missing := s.resolveTalkDevices(ids)
	if len(devices) == 0 {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("device(s) not found: %s", strings.Join(missing, ", ")))
		return
	}
	maxTargets := s.talkMaxTargets()
	if len(devices) > maxTargets {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("too many broadcast targets (%d > max %d)", len(devices), maxTargets))
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Origin verified by caller or Bearer auth
	})
	if err != nil {
		return
	}
	conn.SetReadLimit(talkWSMaxReadBytes)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	openOpts := s.buildTalkOpenOptions(channel, prefTransport, "", 8)
	bc, results, bErr := talk.NewBroadcaster(ctx, devices, openOpts, maxTargets, talkOpener)
	for _, mid := range missing {
		results = append(results, talk.TargetStatus{ID: mid, OK: false, Error: "device not found"})
	}
	if bErr != nil {
		_ = writeTalkWSJSON(ctx, conn, map[string]any{
			"type":    "error",
			"code":    "no_active_targets",
			"message": bErr.Error(),
			"targets": results,
		})
		_ = conn.Close(websocket.StatusInternalError, "no_active_targets")
		return
	}
	defer func() {
		_ = bc.Close()
	}()

	if err := writeTalkWSJSON(ctx, conn, map[string]any{
		"type":    "ready",
		"codec":   inCodec,
		"rate":    inRate,
		"active":  bc.ActiveCount(),
		"targets": results,
	}); err != nil {
		return
	}

	for {
		msgType, data, rerr := conn.Read(ctx)
		if rerr != nil {
			_ = conn.Close(websocket.StatusNormalClosure, "done")
			return
		}

		switch msgType {
		case websocket.MessageBinary:
			if len(data) == 0 {
				continue
			}
			samples, terr := talk.TranscodeToPCM16(data, inCodec, inRate)
			if terr != nil {
				_ = writeTalkWSJSON(ctx, conn, map[string]any{
					"type":    "error",
					"code":    "decode_error",
					"message": terr.Error(),
				})
				continue
			}
			if werr := bc.WritePCM16(samples); werr != nil {
				_ = writeTalkWSJSON(ctx, conn, map[string]any{
					"type":    "error",
					"code":    "all_targets_lost",
					"message": werr.Error(),
					"targets": bc.Status(),
				})
				_ = conn.Close(websocket.StatusInternalError, "all_targets_lost")
				return
			}

		case websocket.MessageText:
			var cmd talkWSControlCmd
			if json.Unmarshal(data, &cmd) != nil {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(cmd.Cmd)) {
			case "status":
				_ = writeTalkWSJSON(ctx, conn, map[string]any{
					"type":    "status",
					"active":  bc.ActiveCount(),
					"targets": bc.Status(),
				})
			case "tone":
				pcm := talk.GenerateTonePCM16(cmd.FreqHz, cmd.DurationMs, talk.DefaultSampleRate, talk.DefaultToneGain)
				for off := 0; off < len(pcm); off += talk.DefaultFrameSamples {
					end := off + talk.DefaultFrameSamples
					if end > len(pcm) {
						end = len(pcm)
					}
					if err := bc.WritePCM16(pcm[off:end]); err != nil {
						break
					}
				}
				_ = writeTalkWSJSON(ctx, conn, map[string]any{
					"type":    "tone_queued",
					"active":  bc.ActiveCount(),
					"targets": bc.Status(),
				})
			case "stop":
				_ = conn.Close(websocket.StatusNormalClosure, "stopped")
				return
			}
		}
	}
}

func writeTalkWSJSON(ctx context.Context, conn *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, talkWSWriteTimeout)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, b)
}
