package dahua

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// ffmpegSem caps how many ffmpeg snapshot processes may run at once across
// the whole process. Each ffmpeg RTSP grab costs ~30-40 MB RSS plus decode
// CPU, and the gallery ("Tất cả kênh" / "Xem hình hàng loạt") fires a
// snapshot per channel — unbounded, that OOMs a small box. This bound makes
// snapshot load flat regardless of how many the UI requests: excess calls
// block on the channel until a slot frees. Default 2; override with
// KSPCAM_FFMPEG_CONCURRENCY (e.g. 1 on the tightest boxes).
var ffmpegSem = make(chan struct{}, ffmpegConcurrency())

func ffmpegConcurrency() int {
	if v := os.Getenv("KSPCAM_FFMPEG_CONCURRENCY"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			return n
		}
	}
	return 2
}

// ffmpegSnapTimeout caps a single ffmpeg grab regardless of the (larger)
// per-request timeout, so a hung/unreachable camera doesn't hold an ffmpeg
// process — and its RAM, and a concurrency slot — for the full request
// deadline. The overall request timeout still applies on top (whichever is
// shorter wins).
const ffmpegSnapTimeout = 12 * time.Second

// GetSnapshot fetches a single JPEG frame for any channel (0-based), trying
// pure DVRIP (0x11 -> 0xbc) FIRST on every channel, then falling back to HTTP
// CGI (using dynamically discovered Web.Port) and RTSP via ffmpeg (using
// dynamically discovered RTSP.Port from GetRTSPPort() instead of hardcoded
// :554). Authentication and lockout failures return immediately with strictly
// one login attempt.
func GetSnapshot(ctx context.Context, host string, port int, user, pass string, channel int, timeout time.Duration) ([]byte, error) {
	if channel < 0 {
		channel = 0
	}
	data, dvripErr := GetSnapshotDVRIP(ctx, host, port, user, pass, channel, timeout)
	if dvripErr == nil {
		return data, nil
	}
	if errors.Is(dvripErr, ErrAuthFailed) || errors.Is(dvripErr, ErrAccountLocked) {
		return nil, dvripErr
	}
	return snapshotFallback(ctx, host, port, user, pass, channel, timeout, dvripErr)
}

// snapshotFallback discovers Web.Port and RTSP.Port over DVRIP (when DVRIP was
// reachable), then tries HTTP CGI followed by RTSP (ffmpeg).
func snapshotFallback(ctx context.Context, host string, dvripPort int, user, pass string, channel int, timeout time.Duration, dvripErr error) ([]byte, error) {
	webPort := 80
	rtspPort := 554
	if !errors.Is(dvripErr, ErrDialUnreachable) && (ctx == nil || ctx.Err() == nil) {
		probeTimeout := 2500 * time.Millisecond
		if timeout > 0 && timeout < probeTimeout {
			probeTimeout = timeout
		}
		wp, rp, pErr := discoverSnapshotPortsWithOptions(ctx, host, dvripPort, user, pass, DialOptions{Timeout: probeTimeout})
		if errors.Is(pErr, ErrAuthFailed) || errors.Is(pErr, ErrAccountLocked) {
			return nil, pErr
		}
		if wp > 0 {
			webPort = wp
		}
		if rp > 0 {
			rtspPort = rp
		}
	}

	cgiTimeout := timeout
	if cgiTimeout <= 0 || cgiTimeout > 3*time.Second {
		cgiTimeout = 3 * time.Second
	}
	data, cgiErr := GetSnapshotCGIPort(ctx, host, webPort, user, pass, channel, cgiTimeout)
	if cgiErr == nil && len(data) >= 2 && data[0] == 0xff && data[1] == 0xd8 {
		return data, nil
	}
	data, rtspErr := GetSnapshotRTSPPort(ctx, host, rtspPort, user, pass, channel, timeout)
	if rtspErr == nil {
		return data, nil
	}
	if dvripErr != nil {
		return nil, fmt.Errorf("dahua: snapshot %s ch=%d: dvrip: %v; cgi(port %d): %v; rtsp(port %d): %v", host, channel, dvripErr, webPort, cgiErr, rtspPort, rtspErr)
	}
	return nil, fmt.Errorf("dahua: snapshot %s ch=%d: cgi(port %d): %v; rtsp(port %d): %v", host, channel, webPort, cgiErr, rtspPort, rtspErr)
}

// discoverSnapshotPortsWithOptions opens one DVRIP session to read Web.Port and
// RTSP.Port, returning defaults (80, 554) if either table is unavailable.
func discoverSnapshotPortsWithOptions(ctx context.Context, host string, dvripPort int, user, pass string, opts DialOptions) (webPort, rtspPort int, err error) {
	webPort, rtspPort = 80, 554
	if ctx == nil {
		ctx = context.Background()
	}
	bareHost, portToTry, tryDVRIP := shouldTryDVRIPForHost(host, dvripPort)
	if !tryDVRIP {
		return webPort, rtspPort, nil
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 2500 * time.Millisecond
	}
	cli, _, dialErr := dialDahuaWithKBVisionFallback(ctx, bareHost, portToTry, user, pass, opts)
	if dialErr != nil {
		return webPort, rtspPort, dialErr
	}
	defer cli.Close()
	if wp, werr := cli.GetWebPort(); werr == nil && wp > 0 && wp <= 65535 {
		webPort = wp
	}
	if rp, rerr := cli.GetRTSPPort(); rerr == nil && rp > 0 && rp <= 65535 {
		rtspPort = rp
	}
	return webPort, rtspPort, nil
}

// resolveSnapshotRTSPPort determines the RTSP port for host: if host already
// contains an explicit port, it is honored directly; otherwise it discovers
// RTSP.Port via DVRIP GetRTSPPort() (falling back to 554 when unreachable).
func resolveSnapshotRTSPPort(ctx context.Context, host string, dvripPort int, user, pass string, opts DialOptions) (bareHost string, rtspPort int, err error) {
	bare, explicitPort, hasPort := splitHostAndOptionalPort(host)
	if hasPort && explicitPort > 0 {
		return bare, explicitPort, nil
	}
	_, rp, pErr := discoverSnapshotPortsWithOptions(ctx, bare, dvripPort, user, pass, opts)
	if errors.Is(pErr, ErrAuthFailed) || errors.Is(pErr, ErrAccountLocked) {
		return bare, 0, pErr
	}
	if rp <= 0 || rp > 65535 {
		rp = 554
	}
	return bare, rp, nil
}

func snapshotRTSPURL(host string, rtspPort int, user, pass string, channel int) string {
	bare, explicit, hasPort := splitHostAndOptionalPort(host)
	port := rtspPort
	if port <= 0 || port > 65535 {
		if hasPort && explicit > 0 {
			port = explicit
		} else {
			port = 554
		}
	}
	if channel < 0 {
		channel = 0
	}
	u := url.URL{
		Scheme: "rtsp",
		User:   url.UserPassword(user, pass),
		Host:   net.JoinHostPort(bare, strconv.Itoa(port)),
		Path:   "/cam/realmonitor",
		RawQuery: url.Values{
			"channel": {strconv.Itoa(channel + 1)},
			"subtype": {"1"},
		}.Encode(),
	}
	return u.String()
}

// GetSnapshotRTSP grabs one JPEG frame from the camera's RTSP stream by
// shelling out to ffmpeg. It dynamically discovers the device's configured
// RTSP.Port via DVRIP GetRTSPPort() (falling back to 554 if DVRIP is
// unreachable or the RTSP table is unavailable) instead of hardcoding :554.
func GetSnapshotRTSP(ctx context.Context, host, user, pass string, channel int, timeout time.Duration) ([]byte, error) {
	probeTimeout := 2500 * time.Millisecond
	if timeout > 0 && timeout < probeTimeout {
		probeTimeout = timeout
	}
	bareHost, rtspPort, err := resolveSnapshotRTSPPort(ctx, host, 0, user, pass, DialOptions{Timeout: probeTimeout})
	if err != nil {
		return nil, err
	}
	return GetSnapshotRTSPPort(ctx, bareHost, rtspPort, user, pass, channel, timeout)
}

// GetSnapshotRTSPPort grabs one JPEG frame from the camera's RTSP stream on an
// explicit RTSP port (defaulting to 554 when rtspPort <= 0).
func GetSnapshotRTSPPort(ctx context.Context, host string, rtspPort int, user, pass string, channel int, timeout time.Duration) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 || timeout > ffmpegSnapTimeout {
		timeout = ffmpegSnapTimeout
	}

	// Acquire a concurrency slot before spending the timeout budget or
	// spawning anything, so a burst of gallery requests queues instead of
	// launching a process each. Give up if the caller's context ends while
	// we're still queued.
	select {
	case ffmpegSem <- struct{}{}:
		defer func() { <-ffmpegSem }()
	case <-ctx.Done():
		return nil, fmt.Errorf("dahua: snapshot %s: %w (waiting for ffmpeg slot)", host, ctx.Err())
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rtspURL := snapshotRTSPURL(host, rtspPort, user, pass, channel)

	// Deliberately minimal flags: -nostdin/-threads 1 are safe caps on
	// input/CPU, but stream-probing limiters (-probesize/-analyzeduration)
	// and socket-timeout flags (-rw_timeout/-stimeout) vary by ffmpeg version
	// and can make older builds fail to detect an H.265 RTSP stream at all —
	// the concurrency semaphore above and the context deadline below already
	// bound resources, so we don't need them. -skip_frame nokey + -frames:v 1
	// still stop at the first keyframe (cheap single-frame grab).
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-nostdin",
		"-threads", "1",
		"-rtsp_transport", "tcp",
		"-skip_frame", "nokey",
		"-i", rtspURL,
		"-frames:v", "1",
		"-q:v", "6",
		"-f", "image2",
		"-y", "-",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("dahua: ffmpeg not installed: %w", err)
		}
		// Show the TAIL of stderr — ffmpeg's actual error line comes after
		// its multi-line build banner, so a head-truncation would only ever
		// surface the version string, not the diagnosis.
		return nil, fmt.Errorf("dahua: ffmpeg snapshot %s: %w: %s", host, err, snapshotTail(stderr.Bytes(), 300))
	}
	if stdout.Len() == 0 {
		return nil, fmt.Errorf("dahua: ffmpeg snapshot %s: empty output: %s", host, snapshotTail(stderr.Bytes(), 300))
	}
	return stdout.Bytes(), nil
}

// GetSnapshotCGI fetches a single JPEG frame for a channel via Dahua's HTTP
// CGI (GET /cgi-bin/snapshot.cgi?channel=<channelNo>), using port 80 when host
// is bare or honoring an explicit host:port.
func GetSnapshotCGI(ctx context.Context, host, user, pass string, channel int, timeout time.Duration) ([]byte, error) {
	return GetSnapshotCGIPort(ctx, host, 0, user, pass, channel, timeout)
}

// GetSnapshotCGIPort fetches a single JPEG frame via Dahua's HTTP CGI using an
// explicit HTTP web port (e.g. discovered Web.Port=81; defaults to 80 when <=0
// and host has no explicit port).
func GetSnapshotCGIPort(ctx context.Context, host string, webPort int, user, pass string, channel int, timeout time.Duration) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if channel < 0 {
		channel = 0
	}
	hostPort := formatHTTPHostPort(host, webPort)
	digest := isapi.NewDigestTransport(user, pass, proxy.HTTPTransportWithTimeout(nil, timeout))
	client := &http.Client{Transport: digest, Timeout: timeout}
	for _, chParam := range []int{channel + 1, channel} {
		u := fmt.Sprintf("http://%s/cgi-bin/snapshot.cgi?channel=%d", hostPort, chParam)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, fmt.Errorf("dahua: build snapshot request: %w", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("dahua: snapshot %s: %w", hostPort, err)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err == nil && resp.StatusCode == http.StatusOK && len(data) >= 2 && data[0] == 0xff && data[1] == 0xd8 {
			return data, nil
		}
		if chParam == channel {
			return nil, fmt.Errorf("dahua: snapshot %s: HTTP %d: %s", hostPort, resp.StatusCode, snapshotTruncate(data, 200))
		}
	}
	return nil, fmt.Errorf("dahua: snapshot %s: failed", hostPort)
}

func snapshotTruncate(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return string(b[:n]) + "..."
}

// snapshotTail returns the last n bytes of b (with a leading ellipsis when
// truncated), used for ffmpeg stderr where the meaningful error is at the end.
func snapshotTail(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return "..." + string(b[len(b)-n:])
}
