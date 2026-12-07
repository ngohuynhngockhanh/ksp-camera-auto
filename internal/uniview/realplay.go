package uniview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"weak"
)

// RealPlayOptions configures a Uniview/Uniarch LAPI + RTSP live session.
type RealPlayOptions struct {
	Host        string
	Port        int
	UseHTTPS    bool
	RTSPPort    int
	User        string
	Password    string
	IsNVR       bool
	Timeout     time.Duration
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
}

// NewRealPlayClient constructs a pure-Go Uniview LAPI Client from RealPlayOptions.
func NewRealPlayClient(opts RealPlayOptions) (*Client, error) {
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("uniview: empty host: %w", ErrInvalidParam)
	}
	port := opts.Port
	if port <= 0 || port == DefaultRTSPPort {
		if opts.UseHTTPS {
			port = DefaultHTTPSPort
		} else {
			port = DefaultHTTPPort
		}
	}
	cli := New(host, port, opts.User, opts.Password, opts.Timeout)
	if opts.UseHTTPS {
		cli.SetUseHTTPS(true)
	}
	if opts.RTSPPort > 0 && opts.RTSPPort <= 65535 {
		cli.SetRTSPPort(opts.RTSPPort)
	}
	if opts.IsNVR {
		cli.SetNVRHint(true)
	}
	if opts.DialContext != nil {
		cli.SetDialContext(opts.DialContext)
	}
	return cli, nil
}

type forceIFrameKey struct {
	ch0    int
	stream int
}

type forceIFrameClientState struct {
	mu          sync.Mutex
	unsupported map[forceIFrameKey]bool
	preferPost  map[forceIFrameKey]bool
}

var forceIFrameStates sync.Map // weak.Pointer[Client] -> *forceIFrameClientState

func getForceIFrameState(c *Client) *forceIFrameClientState {
	wp := weak.Make(c)
	if v, ok := forceIFrameStates.Load(wp); ok {
		return v.(*forceIFrameClientState)
	}
	st := &forceIFrameClientState{
		unsupported: make(map[forceIFrameKey]bool),
		preferPost:  make(map[forceIFrameKey]bool),
	}
	actual, loaded := forceIFrameStates.LoadOrStore(wp, st)
	if !loaded {
		runtime.AddCleanup(c, func(key weak.Pointer[Client]) {
			forceIFrameStates.Delete(key)
		}, wp)
	}
	return actual.(*forceIFrameClientState)
}

func normalizeLiveChannelStream(ch0, stream int) (int, int) {
	if ch0 < 0 {
		ch0 = 0
	}
	if stream < 0 {
		stream = 0
	}
	if stream > 2 {
		stream = 2
	}
	return ch0, stream
}

func parseLAPIForceStatus(op string, status int, raw []byte) (methodNotAllowed bool, err error) {
	trimmed := bytes.TrimSpace(raw)
	var env Envelope
	hasEnvelope := false
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if uerr := json.Unmarshal(trimmed, &env); uerr == nil {
			if env.Response.ResponseURL != "" || env.Response.ResponseString != "" ||
				env.Response.StatusString != "" || env.Response.ResponseCode != 0 ||
				env.Response.StatusCode != 0 || len(env.Response.Data) > 0 ||
				bytes.Contains(trimmed, []byte(`"Response"`)) {
				hasEnvelope = true
			}
		}
	}
	if status == http.StatusMethodNotAllowed ||
		(hasEnvelope && (env.Response.ResponseCode == http.StatusMethodNotAllowed || env.Response.StatusCode == http.StatusMethodNotAllowed)) {
		methodNotAllowed = true
	}
	if hasEnvelope {
		return methodNotAllowed, mapLAPIError(op, status, &env, string(trimmed))
	}
	if status >= 400 {
		return methodNotAllowed, mapLAPIError(op, status, nil, string(trimmed))
	}
	return false, nil
}

func (c *Client) doForceIFrameMethod(ctx context.Context, method string, ch0 int, suffix string) (methodNotAllowed bool, err error) {
	lapiCh := c.LAPIChannel(ctx, ch0)
	path := fmt.Sprintf("/LAPI/V1.0/Channels/%d%s", lapiCh, suffix)
	status, _, raw, reqErr := c.doRaw(ctx, method, path, []byte("{}"), "application/json")
	if reqErr != nil {
		return false, reqErr
	}
	mna, lerr := parseLAPIForceStatus(method+" "+path, status, raw)
	if lerr == nil || mna {
		return mna, lerr
	}

	// Automatic one-shot 0 -> 1 fallback for NVRs when channel base was still 0.
	if lapiCh == 0 && ch0 == 0 && errors.Is(lerr, ErrUnsupported) {
		altPath := fmt.Sprintf("/LAPI/V1.0/Channels/1%s", suffix)
		st2, _, raw2, reqErr2 := c.doRaw(ctx, method, altPath, []byte("{}"), "application/json")
		if reqErr2 != nil {
			return false, reqErr2
		}
		mna2, lerr2 := parseLAPIForceStatus(method+" "+altPath, st2, raw2)
		if lerr2 == nil {
			c.mu.Lock()
			c.chBase = 1
			c.isNVR = true
			c.mu.Unlock()
			return false, nil
		}
		if mna2 || !errors.Is(lerr2, ErrUnsupported) {
			return mna2, lerr2
		}
	}
	return false, lerr
}

// ForceIFrame triggers an immediate IDR keyframe on Uniview/Uniarch LAPI V1.0
// via PUT /LAPI/V1.0/Channels/<lapiCh>/Media/Video/Streams/<st>/ForceIFrame {}
// (with automatic 0 -> 1 NVR channel fallback, Digest challenge prefetch, and
// HTTP 405 -> POST fallback). Returns ErrUnsupported (cached per client+stream)
// on HTTP 404 / unsupported firmwares so callers can avoid spamming LAPI.
func (c *Client) ForceIFrame(ctx context.Context, ch0, stream int) error {
	if c == nil {
		return fmt.Errorf("uniview ForceIFrame: nil client: %w", ErrInvalidParam)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ch0, stream = normalizeLiveChannelStream(ch0, stream)
	key := forceIFrameKey{ch0: ch0, stream: stream}

	state := getForceIFrameState(c)
	state.mu.Lock()
	if state.unsupported[key] {
		state.mu.Unlock()
		return fmt.Errorf("uniview ForceIFrame ch=%d stream=%d: %w", ch0, stream, ErrUnsupported)
	}
	preferPost := state.preferPost[key]
	state.mu.Unlock()

	suffix := fmt.Sprintf("/Media/Video/Streams/%d/ForceIFrame", stream)

	if !preferPost {
		mna, err := c.doForceIFrameMethod(ctx, http.MethodPut, ch0, suffix)
		if err == nil {
			return nil
		}
		if mna {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			_, postErr := c.doForceIFrameMethod(ctx, http.MethodPost, ch0, suffix)
			if postErr == nil {
				state.mu.Lock()
				state.preferPost[key] = true
				state.mu.Unlock()
				return nil
			}
			if errors.Is(postErr, ErrUnsupported) {
				state.mu.Lock()
				state.unsupported[key] = true
				state.mu.Unlock()
			}
			return postErr
		}
		if errors.Is(err, ErrUnsupported) {
			state.mu.Lock()
			state.unsupported[key] = true
			state.mu.Unlock()
		}
		return err
	}

	_, err := c.doForceIFrameMethod(ctx, http.MethodPost, ch0, suffix)
	if err != nil && errors.Is(err, ErrUnsupported) {
		state.mu.Lock()
		state.unsupported[key] = true
		state.mu.Unlock()
	}
	return err
}

// GetLiveStreamURL probes GET /LAPI/V1.0/Channels/<lapiCh>/Media/Video/Streams/<st>/LiveStream
// to extract Data.URL / Data.RTSPUrl (rewriting LAN host to c.host and embedding
// credentials when missing), cleanly falling back to BuildRTSPLiveURL if the
// LAPI endpoint is unsupported, unreachable, or returns no valid RTSP URL.
func (c *Client) GetLiveStreamURL(ctx context.Context, ch0, stream int) (string, error) {
	if c == nil || strings.TrimSpace(c.host) == "" {
		return "", fmt.Errorf("uniview GetLiveStreamURL: empty host: %w", ErrInvalidParam)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ch0, stream = normalizeLiveChannelStream(ch0, stream)
	user, secret := c.credentials()

	suffix := fmt.Sprintf("/Media/Video/Streams/%d/LiveStream", stream)
	var raw map[string]any
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, suffix, nil, &raw); err == nil && len(raw) > 0 {
		if cand := extractLiveStreamURL(raw); cand != "" {
			if normalized, ok := c.normalizeLiveRTSPURL(cand, user, secret); ok {
				return normalized, nil
			}
		}
	}

	isNVR := c.IsNVR() || ch0 > 0
	return BuildRTSPLiveURL(c.host, c.RTSPPort(), user, secret, isNVR, ch0+1, stream), nil
}

func extractLiveStreamURL(raw map[string]any) string {
	// Ordered priority for common Uniview LAPI LiveStream payload keys.
	priorities := []string{"url", "rtspurl", "streamurl", "liveurl", "uri"}
	lowerMap := make(map[string]string, len(raw))
	for k, v := range raw {
		if s, ok := v.(string); ok {
			s = strings.TrimSpace(s)
			if s != "" {
				lowerMap[strings.ToLower(strings.TrimSpace(k))] = s
			}
		}
	}
	for _, key := range priorities {
		if s, ok := lowerMap[key]; ok && s != "" {
			return s
		}
	}
	// Check one level nested (e.g. {"LiveStream":{"URL":"..."}}).
	for _, v := range raw {
		if sub, ok := v.(map[string]any); ok {
			if s := extractLiveStreamURL(sub); s != "" {
				return s
			}
		}
	}
	return ""
}

func (c *Client) normalizeLiveRTSPURL(rawURL, user, secret string) (string, bool) {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return "", false
	}
	rtspPort := c.RTSPPort()
	if strings.HasPrefix(s, "/") {
		rel, err := url.Parse(s)
		if err != nil {
			return "", false
		}
		u := &url.URL{
			Scheme:   "rtsp",
			Host:     net.JoinHostPort(c.host, strconv.Itoa(rtspPort)),
			Path:     rel.Path,
			RawPath:  rel.RawPath,
			RawQuery: rel.RawQuery,
		}
		if user != "" {
			u.User = url.UserPassword(user, secret)
		}
		return u.String(), true
	}

	u, err := url.Parse(s)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "rtsp" && scheme != "rtsps" {
		return "", false
	}
	u.Scheme = scheme

	portStr := u.Port()
	if portStr == "" || (portStr == strconv.Itoa(DefaultRTSPPort) && rtspPort != DefaultRTSPPort) {
		portStr = strconv.Itoa(rtspPort)
	}
	u.Host = net.JoinHostPort(c.host, portStr)
	if u.User == nil && user != "" {
		u.User = url.UserPassword(user, secret)
	}
	return u.String(), true
}
