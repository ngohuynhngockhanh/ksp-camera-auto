package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
)

const (
	liveWSWriteTimeout   = 10 * time.Second
	liveWSStatsInterval  = 2 * time.Second
	liveWSPingInterval   = 20 * time.Second
	liveWSSessionTimeout = 10 * time.Minute
	liveWSMaxReadBytes   = 4096
)

type liveWSClientCmd struct {
	Cmd    string `json:"cmd"`
	Stream int    `json:"stream"`
}

// isAllowedWSOrigin defends /api/live/ws against Cross-Site WebSocket Hijacking
// (CSWSH) while remaining 100% compatible with direct LAN access, FRPC HTTP
// vhosts (X-Forwarded-Host), and 2-hop Yamux Fleet Proxy SSO requests where
// req.Host was rewritten to 127.0.0.1:2028 by inut-bida-agent.
func isAllowedWSOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	if xfh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xfh != "" {
		first := strings.TrimSpace(strings.Split(xfh, ",")[0])
		if first != "" && strings.EqualFold(u.Host, first) {
			return true
		}
	}
	if isValidStaffProxyRequest(r) {
		return true
	}
	return false
}

// handleLiveWS serves GET /api/live/ws?id=&channel=0&stream=1&mode=fmp4|raw.
// It multiplexes live fMP4 (Tier 1) or raw WebCodecs (Tier 2) frames from the
// shared livehub onto a single WebSocket, supporting seamless SD<->HD stream
// switching over JSON text control frames without reconnecting.
func (s *Server) handleLiveWS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !isAllowedWSOrigin(r) {
		writeErr(w, http.StatusForbidden, "origin not allowed")
		return
	}

	q := r.URL.Query()
	id := strings.TrimSpace(q.Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "missing device id")
		return
	}
	if _, found := s.inv.Get(id); !found {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}
	channel := atoiDefault(q.Get("channel"), 0)
	if channel < 0 {
		writeErr(w, http.StatusBadRequest, "invalid channel")
		return
	}
	stream := atoiDefault(q.Get("stream"), 1) // Sub1 SD default
	if stream < 0 || stream > 2 {
		writeErr(w, http.StatusBadRequest, "invalid stream (must be 0, 1, or 2)")
		return
	}
	mode := livehub.ModeFMP4
	if strings.EqualFold(strings.TrimSpace(q.Get("mode")), "raw") {
		mode = livehub.ModeRaw
	}

	if s.liveHub == nil {
		writeErr(w, http.StatusServiceUnavailable, "live hub unavailable")
		return
	}

	// Origin has already been explicitly verified by isAllowedWSOrigin above.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	conn.SetReadLimit(liveWSMaxReadBytes)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	key := livehub.StreamKey{
		DeviceID: id,
		Channel:  channel,
		Stream:   stream,
	}

	sub, err := s.liveHub.Subscribe(ctx, key, mode)
	if err != nil {
		code := liveWSErrorCode(err)
		_ = writeLiveWSJSON(ctx, conn, map[string]string{
			"type":    "error",
			"code":    code,
			"message": err.Error(),
		})
		_ = conn.Close(websocket.StatusPolicyViolation, code)
		return
	}
	defer func() {
		if sub != nil {
			sub.Close()
		}
	}()

	cmdCh := make(chan liveWSClientCmd, 8)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			typ, data, rerr := conn.Read(ctx)
			if rerr != nil {
				cancel()
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			var cmd liveWSClientCmd
			if json.Unmarshal(data, &cmd) != nil {
				continue
			}
			select {
			case cmdCh <- cmd:
			case <-ctx.Done():
				return
			}
		}
	}()

	statsTicker := time.NewTicker(liveWSStatsInterval)
	defer statsTicker.Stop()
	pingTicker := time.NewTicker(liveWSPingInterval)
	defer pingTicker.Stop()
	sessionTimer := time.NewTimer(liveWSSessionTimeout)
	defer sessionTimer.Stop()

	closeStatus := websocket.StatusNormalClosure
	closeReason := "done"

	for {
		select {
		case <-ctx.Done():
			_ = conn.Close(closeStatus, closeReason)
			<-readDone
			return

		case <-sessionTimer.C:
			_ = writeLiveWSJSON(ctx, conn, map[string]string{
				"type":    "error",
				"code":    "session_timeout",
				"message": "live session timeout",
			})
			_ = conn.Close(websocket.StatusNormalClosure, "session_timeout")
			cancel()
			<-readDone
			return

		case <-pingTicker.C:
			pctx, pcancel := context.WithTimeout(ctx, 5*time.Second)
			perr := conn.Ping(pctx)
			pcancel()
			if perr != nil {
				_ = conn.Close(websocket.StatusGoingAway, "ping_timeout")
				cancel()
				<-readDone
				return
			}

		case <-statsTicker.C:
			st := sub.Stats()
			if werr := writeLiveWSJSON(ctx, conn, map[string]any{
				"type":    "stats",
				"fps":     math.Round(st.FPS*10) / 10,
				"kbps":    math.Round(st.Kbps),
				"viewers": st.Viewers,
				"dropped": st.Dropped,
				"stream":  st.Stream,
			}); werr != nil {
				cancel()
				<-readDone
				return
			}

		case cmd := <-cmdCh:
			switch cmd.Cmd {
			case "switch_stream":
				if cmd.Stream < 0 || cmd.Stream > 2 {
					continue
				}
				if cmd.Stream == key.Stream {
					sub.RequestKeyFrame()
					continue
				}
				newKey := livehub.StreamKey{
					DeviceID: key.DeviceID,
					Channel:  key.Channel,
					Stream:   cmd.Stream,
				}
				oldSub := sub
				sub = nil
				oldSub.Close()

				newSub, serr := s.liveHub.Subscribe(ctx, newKey, mode)
				if serr != nil {
					code := liveWSErrorCode(serr)
					_ = writeLiveWSJSON(ctx, conn, map[string]string{
						"type":    "error",
						"code":    code,
						"message": serr.Error(),
					})
					_ = conn.Close(websocket.StatusTryAgainLater, code)
					cancel()
					<-readDone
					return
				}
				key = newKey
				sub = newSub

			case "keyframe":
				sub.RequestKeyFrame()

			case "extend":
				if !sessionTimer.Stop() {
					select {
					case <-sessionTimer.C:
					default:
					}
				}
				sessionTimer.Reset(liveWSSessionTimeout)
			}

		case pkt, ok := <-sub.Packets():
			if !ok {
				_ = conn.Close(websocket.StatusNormalClosure, "stream_ended")
				cancel()
				<-readDone
				return
			}
			msgType := websocket.MessageBinary
			if pkt.IsText {
				msgType = websocket.MessageText
			}
			wctx, wcancel := context.WithTimeout(ctx, liveWSWriteTimeout)
			werr := conn.Write(wctx, msgType, pkt.Payload)
			wcancel()
			if werr != nil {
				if ctx.Err() == nil {
					log.Printf("live-ws %s ch%d s%d: write error: %v", key.DeviceID, key.Channel, key.Stream, werr)
				}
				cancel()
				<-readDone
				return
			}
		}
	}
}

func writeLiveWSJSON(ctx context.Context, conn *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, liveWSWriteTimeout)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, b)
}

func liveWSErrorCode(err error) string {
	switch {
	case errors.Is(err, livehub.ErrUnsupportedVendor):
		return "unsupported_vendor"
	case errors.Is(err, livehub.ErrDeviceNotFound):
		return "device_not_found"
	case errors.Is(err, livehub.ErrTooManyStreams):
		return "too_many_streams"
	case errors.Is(err, livehub.ErrTooManyViewers):
		return "too_many_viewers"
	case errors.Is(err, livehub.ErrHubClosed):
		return "server_closing"
	default:
		return "upstream_error"
	}
}
