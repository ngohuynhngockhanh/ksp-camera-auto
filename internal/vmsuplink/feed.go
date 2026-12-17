package vmsuplink

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
)

const (
	vmsFeedWriteTimeout  = 10 * time.Second
	vmsFeedPingInterval  = 20 * time.Second
	vmsFeedStatsInterval = 2 * time.Second
	vmsFeedMaxReadBytes  = 4096
)

// FilterFMP4Packet converts one livehub.Packet into raw ISO-BMFF bytes suitable
// for continuous HTTP chunked `video/mp4` streaming (/api/vms/feed/{id}?format=fmp4):
//   - Skips pkt.IsText JSON metadata (StreamMeta / error envelopes).
//   - Drops 0x03 (TagG711A) and 0x04 (TagG711U) non-ISO-BMFF audio packets (AAC stays in track 2).
//   - Drops raw WebCodecs tags (0x10..0x13).
//   - Strips the 1-byte WS framing prefix (pkt.Payload[0]) from TagFMP4Init (0x01)
//     and TagFMP4Chunk (0x02), leaving pure ISO-BMFF ftyp+moov / moof+mdat bytes.
func FilterFMP4Packet(pkt livehub.Packet) ([]byte, bool) {
	if pkt.IsText || len(pkt.Payload) < 2 {
		return nil, false
	}
	switch pkt.Payload[0] {
	case livehub.TagFMP4Init, livehub.TagFMP4Chunk:
		return pkt.Payload[1:], true
	case livehub.TagG711A, livehub.TagG711U:
		return nil, false
	default:
		return nil, false
	}
}

// ServeFMP4Feed streams raw ISO-BMFF fMP4 boxes from a livehub.Subscription over
// HTTP chunked transfer encoding (`Content-Type: video/mp4`, `Cache-Control: no-store`).
// It flushes every chunk immediately and intentionally has NO 10-minute session
// timeout so 24/7 KSP VMS Desktop recorders stream continuously until disconnect.
func ServeFMP4Feed(ctx context.Context, w http.ResponseWriter, sub *livehub.Subscription) error {
	if sub == nil {
		return errors.New("vmsuplink: nil livehub subscription")
	}
	flusher, _ := w.(http.Flusher)

	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	headersSent := false
	commitHeaders := func() {
		if headersSent {
			return
		}
		headersSent = true
		w.WriteHeader(http.StatusOK)
		if flusher != nil {
			flusher.Flush()
		}
	}

	pkts := sub.Packets()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case pkt, ok := <-pkts:
			if !ok {
				return nil
			}
			// Capture optional StreamMeta telemetry headers before first media byte commits status 200.
			if pkt.IsText {
				if !headersSent {
					var meta livehub.StreamMeta
					if json.Unmarshal(pkt.Payload, &meta) == nil && meta.Type == "meta" {
						if meta.Codec != "" {
							w.Header().Set("X-Ksp-Codec", meta.Codec)
						}
						if meta.Transport != "" {
							w.Header().Set("X-Ksp-Transport", meta.Transport)
						}
					}
				}
				continue
			}

			rawISO, keep := FilterFMP4Packet(pkt)
			if !keep || len(rawISO) == 0 {
				continue
			}
			commitHeaders()
			if _, err := w.Write(rawISO); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}

type wsFeedClientCmd struct {
	Cmd    string `json:"cmd"`
	Stream int    `json:"stream"`
}

// ServeWSFeed forwards raw livehub binary/text frames over WebSocket for KSP VMS
// Desktop Live Wall preview (preserving TagFMP4Init/Chunk + G.711 audio + StreamMeta).
// Intentionally has NO 10-minute session timeout for continuous control room operation.
func ServeWSFeed(
	ctx context.Context,
	conn *websocket.Conn,
	hub *livehub.Hub,
	initialKey livehub.StreamKey,
	mode livehub.ViewerMode,
) error {
	if hub == nil {
		return errors.New("vmsuplink: live hub unavailable")
	}
	conn.SetReadLimit(vmsFeedMaxReadBytes)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	key := initialKey
	sub, err := hub.Subscribe(runCtx, key, mode)
	if err != nil {
		_ = writeFeedWSJSON(runCtx, conn, map[string]string{
			"type":    "error",
			"code":    feedErrorCode(err),
			"message": err.Error(),
		})
		_ = conn.Close(websocket.StatusPolicyViolation, feedErrorCode(err))
		return err
	}
	defer func() {
		if sub != nil {
			sub.Close()
		}
	}()

	cmdCh := make(chan wsFeedClientCmd, 8)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			typ, data, rerr := conn.Read(runCtx)
			if rerr != nil {
				cancel()
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			var cmd wsFeedClientCmd
			if json.Unmarshal(data, &cmd) != nil {
				continue
			}
			select {
			case cmdCh <- cmd:
			case <-runCtx.Done():
				return
			}
		}
	}()

	statsTicker := time.NewTicker(vmsFeedStatsInterval)
	defer statsTicker.Stop()
	pingTicker := time.NewTicker(vmsFeedPingInterval)
	defer pingTicker.Stop()

	for {
		select {
		case <-runCtx.Done():
			_ = conn.Close(websocket.StatusNormalClosure, "done")
			<-readDone
			return nil

		case <-pingTicker.C:
			pctx, pcancel := context.WithTimeout(runCtx, 5*time.Second)
			perr := conn.Ping(pctx)
			pcancel()
			if perr != nil {
				_ = conn.Close(websocket.StatusGoingAway, "ping_timeout")
				cancel()
				<-readDone
				return perr
			}

		case <-statsTicker.C:
			st := sub.Stats()
			if werr := writeFeedWSJSON(runCtx, conn, map[string]any{
				"type":    "stats",
				"fps":     math.Round(st.FPS*10) / 10,
				"kbps":    math.Round(st.Kbps),
				"viewers": st.Viewers,
				"dropped": st.Dropped,
				"stream":  st.Stream,
			}); werr != nil {
				cancel()
				<-readDone
				return werr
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

				newSub, serr := hub.Subscribe(runCtx, newKey, mode)
				if serr != nil {
					code := feedErrorCode(serr)
					_ = writeFeedWSJSON(runCtx, conn, map[string]string{
						"type":    "error",
						"code":    code,
						"message": serr.Error(),
					})
					_ = conn.Close(websocket.StatusTryAgainLater, code)
					cancel()
					<-readDone
					return serr
				}
				key = newKey
				sub = newSub

			case "keyframe":
				sub.RequestKeyFrame()
			}

		case pkt, ok := <-sub.Packets():
			if !ok {
				_ = conn.Close(websocket.StatusNormalClosure, "stream_ended")
				cancel()
				<-readDone
				return nil
			}
			msgType := websocket.MessageBinary
			if pkt.IsText {
				msgType = websocket.MessageText
			}
			wctx, wcancel := context.WithTimeout(runCtx, vmsFeedWriteTimeout)
			werr := conn.Write(wctx, msgType, pkt.Payload)
			wcancel()
			if werr != nil {
				cancel()
				<-readDone
				return werr
			}
		}
	}
}

func writeFeedWSJSON(ctx context.Context, conn *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, vmsFeedWriteTimeout)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, b)
}

func feedErrorCode(err error) string {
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
