package seetong

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"regexp"
)

// snapshotCredRe redacts username/password query parameters from ffmpeg stderr
// so credentials (even MD5 hashes) never leak into error messages or logs.
var snapshotCredRe = regexp.MustCompile(`(?i)(username|password)=[^&\s"']+`)

// Snapshot grabs a single JPEG frame over RTSP using ffmpeg, matching the safe
// timeout/cleanup pattern of internal/tiandy/snapshot.go.
//
// TR38Y22 & TR38Y51 report no_picture_capture (no HTTP or TCP 8091 JPEG still
// endpoint), so Snapshot pulls one keyframe from sub-stream /mpeg4cif first
// (cheapest & fastest) and falls back to main stream /mpeg4 on failure.
// Credentials are strictly redacted from all error strings.
func (c *Client) Snapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	host := c.host
	rtspPort := c.rtspPort
	user := c.username
	pass := c.password
	timeout := c.timeout
	runner := c.snapshotFunc
	c.mu.Unlock()

	if host == "" {
		return nil, fmt.Errorf("seetong: snapshot: empty host")
	}
	if runner == nil {
		runner = grabSingleRTSPFrame
	}

	snapCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		snapCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	// Primary: sub-stream (/mpeg4cif), fallback: main stream (/mpeg4).
	streamsToTry := []int{1, 0}

	var lastErr error
	for _, st := range streamsToTry {
		if snapCtx.Err() != nil {
			return nil, fmt.Errorf("seetong: snapshot %s: %w", host, snapCtx.Err())
		}
		rtspURL := BuildRTSPURL(host, rtspPort, user, pass, st)
		jpegBytes, err := runner(snapCtx, host, rtspURL)
		if err == nil {
			return jpegBytes, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func grabSingleRTSPFrame(ctx context.Context, host, rtspURL string) ([]byte, error) {
	var out, errb bytes.Buffer
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-nostdin",
		"-rtsp_transport", "tcp",
		"-i", rtspURL,
		"-frames:v", "1",
		"-f", "image2",
		"-c:v", "mjpeg",
		"-y", "pipe:1",
	)
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("seetong: snapshot %s: %w: %s", host, err, sanitizeSnapshotStderr(errb.Bytes(), 300))
	}
	if out.Len() == 0 {
		return nil, fmt.Errorf("seetong: snapshot %s: empty frame", host)
	}
	return out.Bytes(), nil
}

func sanitizeSnapshotStderr(b []byte, maxLen int) string {
	s := snapshotCredRe.ReplaceAllString(string(b), "$1=<REDACTED>")
	if len(s) > maxLen {
		s = s[len(s)-maxLen:]
	}
	return s
}
