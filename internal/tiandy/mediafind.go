package tiandy

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const rtspProbeTimeout = 2 * time.Second

// FindRecordings returns the recording index for a channel over [start,end].
// See FindRecordingsContext for reachability probing and synthetic-index details.
func (c *Client) FindRecordings(channel int, start, end time.Time) ([]dahua.Recording, error) {
	return c.FindRecordingsContext(context.Background(), channel, start, end)
}

// FindRecordingsContext probes TCP reachability of host:554 before returning
// Tiandy's synthetic recording index for [start,end].
//
// Tiandy exposes no pure-Go recording index: it has no ONVIF Profile G
// (Search/Replay), and its DVRIP/ONVIF-authenticated config surfaces reject the
// web-admin credentials (separate user lists) — see the package doc and the
// Phase-0 findings. So this DEGRADES to a synthetic index when the camera's
// RTSP port (:554) is actually reachable, while returning an error immediately
// (<=2s) when the camera is offline so callers never fabricate hundreds of
// broken virtual clips for an unreachable device.
//
// start/end are device-local wall-clock times (the review UI's convention) and
// are echoed straight into the segment's wall-clock strings without clamping to
// time.Now() so playback and index stay perfectly consistent across timezones.
func (c *Client) FindRecordingsContext(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	if !end.After(start) {
		return []dahua.Recording{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	addr := net.JoinHostPort(c.host, strconv.Itoa(rtspPort))
	probeCtx, cancel := context.WithTimeout(ctx, rtspProbeTimeout)
	defer cancel()

	dialFn := c.dialContext
	if dialFn == nil {
		dialFn = proxy.DialContextWithTimeoutFunc(rtspProbeTimeout)
	}
	conn, err := dialFn(probeCtx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("tiandy: camera %s unreachable: %w", addr, err)
	}
	_ = conn.Close()

	const f = "2006-01-02 15:04:05"
	return []dahua.Recording{{
		Channel:   channel,
		StartTime: start.Format(f),
		EndTime:   end.Format(f),
		Duration:  int(end.Sub(start).Seconds()),
		Type:      "mp4",
	}}, nil
}
