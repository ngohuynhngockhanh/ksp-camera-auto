package seetong

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// Default network ports and timeout for Seetong / Topsee (TpseeCAM) devices.
const (
	DefaultPort     = 8091
	DefaultRTSPPort = 554
	DefaultHTTPPort = 80
	DefaultTimeout  = 15 * time.Second

	// maxUnsolicitedSkip bounds how many interleaved alarm/heartbeat frames a
	// single RPC will skip before giving up so a broken peer cannot spin forever.
	maxUnsolicitedSkip = 256
)

// Native Topsee/Seetong TCP 8091 XML message types.
const (
	MsgTypeUserAuth    = "USER_AUTH_MESSAGE"
	MsgTypeConfigGet   = "SYSTEM_CONFIG_GET_MESSAGE"
	MsgTypeConfigSet   = "SYSTEM_CONFIG_SET_MESSAGE"
	MsgTypeControl     = "SYSTEM_CONTROL_MESSAGE"
	MsgTypePTZ         = "PTZ_CONTROL_MESSAGE"
	MsgTypeAlarm       = "ALARM_MESSAGE"
	MsgTypeAlarmReport = "ALARM_REPORT_MESSAGE"
	MsgTypeHeartbeat   = "AUXPTZ_HEARTBEAT_MESSAGE"
	MsgTypeSearchIPC   = "SYSTEM_SEARCHIPC_MESSAGE"
)

// Live-verified Topsee/Seetong Msg_code constants across TR38Y22 & TR38Y51.
// Dangerous destructive commands (CTRL 1002 Factory Reset, CTRL 1017 Format SD)
// are deliberately excluded.
const (
	CodeUserAuth = "0"

	// GET codes (SYSTEM_CONFIG_GET_MESSAGE)
	CodeGetSystemAll  = "200"
	CodeGetTime       = "202"
	CodeGetUsers      = "203"
	CodeGetMisc       = "205"
	CodeGetMaintain   = "206"
	CodeGetUptimeTemp = "207"
	CodeGetNetworkAll = "300"
	CodeGetLAN        = "305"
	CodeGetP2P        = "315"
	CodeGetGB28181    = "316"
	CodeGetMediaAll   = "500"
	CodeGetVideo      = "501"
	CodeGetAudio      = "502"
	CodeGetStreamAcc  = "600"
	CodeGetRecord     = "700"
	CodeGetAlarmAll   = "800"
	CodeGetMotion     = "802"

	// Smart AI, Light & Active Deterrence GET codes (live-verified on TR38Y22 & TR38Y51)
	CodeGetLightConfig      = "1300"
	CodeGetSmartPerimeter   = "1402"
	CodeGetVehiclePerimeter = "1412"
	CodeGetVehicleDetect    = "1415"
	CodeGetHumanFormDetect  = "1417"
	CodeGetLightAudioAlarm  = "1492"
	CodeGetSmartDetection   = "1498"

	// SET codes (SYSTEM_CONFIG_SET_MESSAGE)
	CodeSetTime        = "222"
	CodeSetUsers       = "223"
	CodeSetMisc        = "227"
	CodeSetMaintain    = "228"
	CodeSetLAN         = "325"
	CodeSetP2P         = "335"
	CodeSetAudioEncode = "522"
	CodeSetVideoEncode = "523"
	CodeSetVideoCap    = "524"
	CodeSetOverlay     = "525"
	CodeSetAudioCap    = "527"
	CodeSetMask        = "529"
	CodeSetStreamAcc   = "620"
	CodeSetRecord      = "720"
	CodeSetAlarmAll    = "820"
	CodeSetMotion      = "822"

	// Smart AI, Light & Active Deterrence SET codes (live-verified lossless RMW on TR38Y22 & TR38Y51).
	// Note: VehicleDetection (1415->1414) and HumanFormDetection (1417->1416) use SET = GET - 1!
	CodeSetLightConfig      = "1301"
	CodeSetSmartPerimeter   = "1403"
	CodeSetVehiclePerimeter = "1413"
	CodeSetVehicleDetect    = "1414"
	CodeSetHumanFormDetect  = "1416"
	CodeSetLightAudioAlarm  = "1493"
	CodeSetSmartDetection   = "1499"

	// CTRL codes (SYSTEM_CONTROL_MESSAGE)
	CodeCtrlSetTime      = "1005"
	CodeCtrlReboot       = "1007"
	CodeCtrlVersionInfo  = "1012"
	CodeCtrlStorageInfo  = "1014"
	CodeCtrlSerialNumber = "1019"
	CodeCtrlCapabilities = "1020"
	CodeCtrlDeviceType   = "1030"
	CodeCtrlMediaCap     = "1031"
	CodeCtrlGetTime      = "1048"

	// PTZ & Alarm codes
	CodePTZCmd         = "PTZ_CMD"
	CodeAlarmSubscribe = "CMD_ALARM_SUBSCRIBE"
	CodeReportAlarm    = "CMD_REPORT_ALARM"
)

// Client manages an authenticated TCP 8091 control handle to a Seetong /
// Topsee IP camera, backed by SharedPool so short-lived config/PTZ/ForceIFrame
// RPCs transparently share the single persistent :8091 comm_server session with
// any active EventBus alarm subscribers.
type Client struct {
	host         string
	port         int
	rtspPort     int
	username     string
	password     string
	timeout      time.Duration
	pool         *SharedPool
	dialContext  func(ctx context.Context, network, addr string) (net.Conn, error)
	onAlarm      func(AlarmReport)
	snapshotFunc func(ctx context.Context, host, rtspURL string) ([]byte, error)

	mu        sync.Mutex
	lease     *muxConn
	sessionID string
	userGroup string
}

// New creates a lazy Client for a Seetong/Topsee camera bound to
// DefaultSharedPool(). New never touches the network; the first RPC dials and
// authenticates on TCP port (default 8091) or transparently reuses an active
// shared session for the same (host, port, credentials).
func New(host string, port int, username, password string, timeout time.Duration) *Client {
	if port <= 0 {
		port = DefaultPort
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Client{
		host:     strings.TrimSpace(host),
		port:     port,
		rtspPort: DefaultRTSPPort,
		username: username,
		password: password,
		timeout:  timeout,
		pool:     DefaultSharedPool(),
	}
}

// SetDialContext installs a custom TCP dialer (e.g. outbound proxy or test stub).
func (c *Client) SetDialContext(fn func(ctx context.Context, network, addr string) (net.Conn, error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dialContext = fn
}

// SetRTSPPort overrides the default RTSP port (554) used for Snapshot and URL helpers.
func (c *Client) SetRTSPPort(port int) {
	if port <= 0 || port > 65535 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rtspPort = port
}

// SetAlarmHandler registers an optional callback invoked whenever an unsolicited
// ALARM_REPORT_MESSAGE frame arrives during an RPC (or login). Callbacks are
// executed outside the client mutex.
func (c *Client) SetAlarmHandler(fn func(AlarmReport)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onAlarm = fn
}

// Host returns the configured camera host/IP.
func (c *Client) Host() string { return c.host }

// Port returns the configured TCP control port (default 8091).
func (c *Client) Port() int { return c.port }

// RTSPPort returns the configured RTSP port (default 554).
func (c *Client) RTSPPort() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rtspPort
}

// Username returns the configured login username.
func (c *Client) Username() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.username
}

// SessionID returns the active authenticated session ID, or "" if disconnected.
func (c *Client) SessionID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionID
}

// UserGroup returns the role/group reported by USER_AUTH_RESPONSE (e.g. "Administrator").
func (c *Client) UserGroup() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.userGroup
}

// Close cleanly releases this Client's lease on the shared TCP 8091 session.
// When zero RPC leases and zero alarm subscribers remain, the underlying TCP
// socket is closed immediately so the camera's comm_server releases its slot.
func (c *Client) Close() error {
	c.mu.Lock()
	lease := c.lease
	c.lease = nil
	c.sessionID = ""
	c.userGroup = ""
	c.mu.Unlock()
	if lease != nil {
		lease.releaseRPC()
	}
	return nil
}

// Connect dials and authenticates on TCP 8091 (or reuses an active pooled
// session) if this Client does not already hold a live lease.
func (c *Client) Connect(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	_, alarms, _, err := c.ensureLease(ctx, false)
	c.mu.Lock()
	handler := c.onAlarm
	c.mu.Unlock()
	dispatchAlarms(handler, alarms)
	return err
}

// Login acquires a fresh TCP 8091 USER_AUTH_MESSAGE session (retiring any idle
// unsubscribed pooled connection first).
func (c *Client) Login(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	_, alarms, _, err := c.ensureLease(ctx, true)
	c.mu.Lock()
	handler := c.onAlarm
	c.mu.Unlock()
	dispatchAlarms(handler, alarms)
	return err
}

// RoundTrip sends one framed XML message on channel 0 and returns the matching
// reply Envelope, skipping any unsolicited ALARM_REPORT_MESSAGE or
// AUXPTZ_HEARTBEAT_MESSAGE frames. Performs one automatic reconnect retry on
// EOF / broken pipe / connection reset.
func (c *Client) RoundTrip(ctx context.Context, msgType, msgCode, bodyXML string) (*Envelope, error) {
	return c.RoundTripChannel(ctx, msgType, msgCode, 0, bodyXML)
}

// RoundTripChannel sends one framed XML message on the given channel and waits
// for the matching reply Envelope over the shared :8091 session.
func (c *Client) RoundTripChannel(ctx context.Context, msgType, msgCode string, channel int, bodyXML string) (*Envelope, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	c.mu.Lock()
	timeout := c.timeout
	c.mu.Unlock()

	var alarms []AlarmReport
	var env *Envelope
	var err error

	for attempt := 0; attempt < 2; attempt++ {
		var mc *muxConn
		var loginAlarms []AlarmReport
		var reused bool
		mc, loginAlarms, reused, err = c.ensureLease(ctx, false)
		alarms = append(alarms, loginAlarms...)
		if err != nil {
			if attempt == 0 && reused && isReconnectableErr(err) && ctx.Err() == nil {
				continue
			}
			break
		}

		var rpcAlarms []AlarmReport
		env, rpcAlarms, err = mc.roundTrip(ctx, timeout, msgType, msgCode, channel, bodyXML)
		alarms = append(alarms, rpcAlarms...)
		if err == nil {
			break
		}
		if errors.Is(err, ErrEncryptedFrame) || errors.Is(err, ErrInvalidMagic) || errors.Is(err, ErrFrameTooLarge) {
			c.dropLease(mc, true)
			break
		}
		if attempt == 0 && isReconnectableErr(err) && ctx.Err() == nil {
			c.dropLease(mc, true)
			continue
		}
		if isReconnectableErr(err) {
			c.dropLease(mc, true)
		}
		break
	}

	c.mu.Lock()
	handler := c.onAlarm
	c.mu.Unlock()

	dispatchAlarms(handler, alarms)
	if err != nil {
		return nil, err
	}
	return env, nil
}

// doOK wraps RoundTripChannel and converts negative Msg_flag replies into a
// typed *ProtocolError wrapping ErrDeviceRejected.
func (c *Client) doOK(ctx context.Context, msgType, msgCode string, channel int, bodyXML string) (*Envelope, error) {
	env, err := c.RoundTripChannel(ctx, msgType, msgCode, channel, bodyXML)
	if err != nil {
		return nil, err
	}
	if flag := env.FlagInt(); flag < 0 {
		return nil, &ProtocolError{
			MsgType: msgType,
			MsgCode: msgCode,
			MsgFlag: flag,
			Detail:  strings.TrimSpace(string(sanitizeXMLBytes(env.Body.InnerXML))),
		}
	}
	return env, nil
}

func (c *Client) ensureLease(ctx context.Context, forceFresh bool) (*muxConn, []AlarmReport, bool, error) {
	c.mu.Lock()
	if !forceFresh && c.lease != nil && !c.lease.isDead() {
		mc := c.lease
		c.mu.Unlock()
		return mc, nil, true, nil
	}
	old := c.lease
	c.lease = nil
	c.sessionID = ""
	c.userGroup = ""
	pool := c.pool
	host := c.host
	port := c.port
	user := c.username
	pass := c.password
	timeout := c.timeout
	dialer := c.dialContext
	c.mu.Unlock()

	if old != nil {
		old.releaseRPC()
	}
	if pool == nil {
		pool = DefaultSharedPool()
	}

	mc, alarms, reused, err := pool.acquireRPC(ctx, host, port, user, pass, timeout, dialer, forceFresh)
	if err != nil {
		return nil, alarms, false, err
	}

	c.mu.Lock()
	if !forceFresh && c.lease != nil && !c.lease.isDead() {
		existing := c.lease
		c.mu.Unlock()
		mc.releaseRPC()
		return existing, alarms, true, nil
	}
	c.lease = mc
	c.sessionID = mc.sessionID
	c.userGroup = mc.userGroup
	c.mu.Unlock()
	return mc, alarms, reused, nil
}

func (c *Client) dropLease(mc *muxConn, retire bool) {
	if mc == nil {
		return
	}
	if retire {
		mc.retire()
	}
	c.mu.Lock()
	if c.lease == mc {
		c.lease = nil
		c.sessionID = ""
		c.userGroup = ""
		c.mu.Unlock()
		mc.releaseRPC()
		return
	}
	c.mu.Unlock()
}

func isUnsolicitedAlarm(env *Envelope) bool {
	if env == nil {
		return false
	}
	return strings.EqualFold(env.Header.MsgType, MsgTypeAlarmReport) ||
		strings.EqualFold(env.Header.MsgCode, CodeReportAlarm)
}

func dispatchAlarms(handler func(AlarmReport), alarms []AlarmReport) {
	if handler == nil || len(alarms) == 0 {
		return
	}
	for _, a := range alarms {
		handler(a)
	}
}

func isReconnectableErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrEncryptedFrame) ||
		errors.Is(err, ErrInvalidMagic) || errors.Is(err, ErrFrameTooLarge) ||
		errors.Is(err, ErrDeviceRejected) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && !opErr.Timeout() {
		return true
	}
	return false
}

// BuildRTSPPath returns the Seetong / Topsee LIVE555 RTSP request path with
// lowercase MD5 query authentication:
//   - stream == 0 (main): /mpeg4?username=<u>&password=<md5_lower>
//   - stream != 0 (sub):  /mpeg4cif?username=<u>&password=<md5_lower>
func BuildRTSPPath(user, pass string, stream int) string {
	sum := md5.Sum([]byte(pass))
	passMD5 := hex.EncodeToString(sum[:])
	path := "/mpeg4"
	if stream != 0 {
		path = "/mpeg4cif"
	}
	return fmt.Sprintf("%s?username=%s&password=%s", path, url.QueryEscape(user), passMD5)
}

// BuildRTSPURL constructs the full rtsp://<host>:<port><path> URL for a Seetong
// camera. Defaults rtspPort to 554 when <= 0.
func BuildRTSPURL(host string, rtspPort int, user, pass string, stream int) string {
	if rtspPort <= 0 {
		rtspPort = DefaultRTSPPort
	}
	return "rtsp://" + net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(rtspPort)) + BuildRTSPPath(user, pass, stream)
}

// ProbeHTTPBanner performs a lightweight HTTP GET against baseURL and reports
// whether the response Server header identifies a Seetong/Topsee device
// ("Server: TpseeCAM"). Both 200 (TR38Y22) and 404 (TR38Y51 stripped web UI)
// carry the TpseeCAM banner.
func ProbeHTTPBanner(ctx context.Context, baseURL string) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	u := strings.TrimSpace(baseURL)
	if u == "" {
		return false
	}
	if !strings.Contains(u, "://") {
		u = "http://" + u
	}

	timeout := 2 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem > 0 && rem < timeout {
			timeout = rem
		}
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext:       proxy.DialContextWithTimeoutFunc(timeout),
	}
	defer tr.CloseIdleConnections()

	httpClient := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, u, nil)
	if err != nil {
		return false
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.CopyN(io.Discard, resp.Body, 4096)
	_ = resp.Body.Close()

	srv := strings.ToLower(strings.TrimSpace(resp.Header.Get("Server")))
	return strings.Contains(srv, "tpseecam") || strings.Contains(srv, "topsee")
}
