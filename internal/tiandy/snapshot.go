package tiandy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
)

// Snapshot grabs a single JPEG frame for a channel (0-based vendor-neutral).
//
// Primary path (100% pure Go, ~30ms, zero ffmpeg CPU):
//
//	GET /onvif/getsnapshot/?channel={ch1} (HTTP Digest realm="gSOAP Web Service")
//
// Live-verified on TC-C130N / TC-C131N / TC-C14XN (138-155 KB valid JPEG).
//
// Fallback path (for legacy NVRs such as TC-R3440 that do not expose
// /onvif/getsnapshot/): decodes one JPEG frame from the RTSP sub-stream via
// ffmpeg. Authentication errors (ErrAuthFailed / ErrAccountLocked) are returned
// immediately without falling back to ffmpeg.
func (c *Client) Snapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ch1 := tiandyChannel(channel)
	if ch1 < 1 {
		ch1 = 1
	}

	// 1. Primary pure-Go HTTP JPEG snapshot (/onvif/getsnapshot/?channel={ch1}).
	data, _, status, err := c.getTransport().doBinary(ctx, http.MethodGet, fmt.Sprintf("/onvif/getsnapshot/?channel=%d", ch1), nil, "", nil)
	if err == nil && status == http.StatusOK && isJPEG(data) {
		return data, nil
	}
	if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) {
		return nil, fmt.Errorf("tiandy: snapshot %s: %w", c.host, err)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// 2. Fallback: single-frame RTSP sub-stream capture via ffmpeg.
	return c.snapshotRTSP(ctx, ch1)
}

func isJPEG(b []byte) bool {
	return len(b) >= 4 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF
}

func (c *Client) snapshotRTSP(ctx context.Context, ch1 int) ([]byte, error) {
	u := url.URL{
		Scheme: "rtsp",
		User:   url.UserPassword(c.user, c.pass),
		Host:   fmt.Sprintf("%s:%d", c.host, c.effectiveRTSPPort()),
		Path:   "/cam/realmonitor",
	}
	u.RawQuery = fmt.Sprintf("channel=%d&subtype=1", ch1)

	var out, errb bytes.Buffer
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-nostdin",
		"-rtsp_transport", "tcp",
		"-i", u.String(),
		"-frames:v", "1",
		"-f", "image2",
		"-c:v", "mjpeg",
		"-y", "pipe:1",
	)
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("tiandy: snapshot %s: %w: %s", c.host, err, tail(errb.Bytes(), 300))
	}
	if out.Len() == 0 {
		return nil, fmt.Errorf("tiandy: snapshot %s: empty frame", c.host)
	}
	return out.Bytes(), nil
}
