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
	CodeSetMotion      = "822"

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

// Client manages one authenticated persistent TCP 8091 control session to a
// Seetong / Topsee IP camera, serialized by a mutex to respect the device's
// single-session comm_server behavior.
type Client struct {
	host         string
	port         int
	rtspPort     int
	username     string
	password     string
	timeout      time.Duration
	dialContext  func(ctx context.Context, network, addr string) (net.Conn, error)
	onAlarm      func(AlarmReport)
	snapshotFunc func(ctx context.Context, host, rtspURL string) ([]byte, error)

	mu        sync.Mutex
	conn      net.Conn
	sessionID string
	userGroup string
}

// New creates a lazy Client for a Seetong/Topsee camera. New never touches the
// network; the first RPC dials and authenticates on TCP port (default 8091).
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

// Close cleanly closes any open TCP 8091 session so the camera's comm_server
// immediately releases the session slot.
func (c *Client) Close() error {
	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.sessionID = ""
	c.userGroup = ""
	c.mu.Unlock()
	if conn != nil {
		return conn.Close()
	}
	return nil
}

// Connect dials and authenticates on TCP 8091 if not already connected.
func (c *Client) Connect(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	alarms, err := c.ensureLoggedInLocked(ctx)
	handler := c.onAlarm
	c.mu.Unlock()
	dispatchAlarms(handler, alarms)
	return err
}

// Login forces a fresh TCP 8091 dial and USER_AUTH_MESSAGE handshake.
func (c *Client) Login(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	c.resetConnLocked()
	alarms, err := c.ensureLoggedInLocked(ctx)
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
// for the matching reply Envelope.
func (c *Client) RoundTripChannel(ctx context.Context, msgType, msgCode string, channel int, bodyXML string) (*Envelope, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	var alarms []AlarmReport
	var env *Envelope
	var err error

	for attempt := 0; attempt < 2; attempt++ {
		reused := c.conn != nil && c.sessionID != ""
		var loginAlarms []AlarmReport
		loginAlarms, err = c.ensureLoggedInLocked(ctx)
		alarms = append(alarms, loginAlarms...)
		if err != nil {
			if attempt == 0 && reused && isReconnectableErr(err) && ctx.Err() == nil {
				c.resetConnLocked()
				continue
			}
			break
		}

		var rpcAlarms []AlarmReport
		env, rpcAlarms, err = c.exchangeLocked(ctx, msgType, msgCode, channel, bodyXML)
		alarms = append(alarms, rpcAlarms...)
		if err == nil {
			break
		}
		if errors.Is(err, ErrEncryptedFrame) || errors.Is(err, ErrInvalidMagic) || errors.Is(err, ErrFrameTooLarge) {
			c.resetConnLocked()
			break
		}
		if attempt == 0 && isReconnectableErr(err) && ctx.Err() == nil {
			c.resetConnLocked()
			continue
		}
		if isReconnectableErr(err) {
			c.resetConnLocked()
		}
		break
	}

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

func (c *Client) resetConnLocked() {
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
	c.sessionID = ""
	c.userGroup = ""
}

func (c *Client) ensureLoggedInLocked(ctx context.Context) ([]AlarmReport, error) {
	if c.conn != nil && c.sessionID != "" {
		return nil, nil
	}
	if c.host == "" {
		return nil, fmt.Errorf("seetong: empty host")
	}

	c.resetConnLocked()

	addr := net.JoinHostPort(c.host, strconv.Itoa(c.port))
	dialFn := c.dialContext
	if dialFn == nil {
		dialFn = proxy.DialContextWithTimeoutFunc(c.timeout)
	}

	dialCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		dialCtx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	conn, err := dialFn(dialCtx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("seetong: dial %s: %w", addr, err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	c.conn = conn

	authBody := fmt.Sprintf(`<USER_AUTH_PARAM Username="%s" Password="%s" AuthMethod="1"/>`,
		EscapeXMLAttr(c.username), EscapeXMLAttr(c.password))
	// Notice wantCode == "" on login: cameras may reply with Msg_code="0",
	// "CMD_USER_AUTH", or "" while pushing unsolicited ALARM_REPORT_MESSAGE
	// frames before USER_AUTH_RESPONSE.
	env, alarms, err := c.exchangeLocked(ctx, MsgTypeUserAuth, CodeUserAuth, 0, authBody, true)
	if err != nil {
		c.resetConnLocked()
		if errors.Is(err, ErrAuthFailed) {
			return alarms, err
		}
		return alarms, fmt.Errorf("seetong: login %s: %w", addr, err)
	}

	if env.FlagInt() < 0 {
		c.resetConnLocked()
		return alarms, fmt.Errorf("%w: flag=%d", ErrAuthFailed, env.FlagInt())
	}

	elems, parseErr := parseXMLFragment(env.Body.InnerXML)
	if parseErr != nil {
		c.resetConnLocked()
		return alarms, fmt.Errorf("%w: malformed auth response: %v", ErrAuthFailed, parseErr)
	}
	respEl := findElem(elems, "USER_AUTH_RESPONSE")
	sessionID := ""
	group := ""
	if respEl != nil {
		sessionID = strings.TrimSpace(respEl.AttrOr("Sessionid", ""))
		group = strings.TrimSpace(respEl.AttrOr("Group", ""))
		if res := strings.ToLower(strings.TrimSpace(respEl.AttrOr("Result", ""))); res == "fail" || res == "failed" || res == "error" || res == "false" {
			c.resetConnLocked()
			return alarms, fmt.Errorf("%w: result=%s", ErrAuthFailed, res)
		}
	}
	if sessionID == "" {
		sessionID = strings.TrimSpace(env.Header.SessionID)
	}
	if sessionID == "" || sessionID == "0" {
		c.resetConnLocked()
		return alarms, fmt.Errorf("%w: empty session id", ErrAuthFailed)
	}

	c.sessionID = sessionID
	c.userGroup = group
	return alarms, nil
}

// exchangeLocked writes one framed request and reads until the matching reply.
// matchAnyCode (used for login) matches any Msg_code on wantType.
func (c *Client) exchangeLocked(ctx context.Context, msgType, msgCode string, channel int, bodyXML string, matchAnyCode ...bool) (*Envelope, []AlarmReport, error) {
	conn := c.conn
	if conn == nil {
		return nil, nil, io.EOF
	}

	deadline := time.Now().Add(c.timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	defer func() {
		stopCancel()
		_ = conn.SetDeadline(time.Time{})
	}()

	req := BuildEnvelope(msgType, msgCode, channel, 0, c.sessionID, bodyXML)
	if err := WriteFrame(conn, req); err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, err
	}

	wantCode := msgCode
	if len(matchAnyCode) > 0 && matchAnyCode[0] {
		wantCode = ""
	}
	return c.recvUntilLocked(ctx, msgType, wantCode)
}

// recvUntilLocked reads frames until a reply matching (wantType, wantCode)
// arrives, transparently skipping unsolicited ALARM_REPORT_MESSAGE and
// AUXPTZ_HEARTBEAT_MESSAGE frames (including those sent prior to login reply).
func (c *Client) recvUntilLocked(ctx context.Context, wantType, wantCode string) (*Envelope, []AlarmReport, error) {
	var alarms []AlarmReport

	for i := 0; i < maxUnsolicitedSkip; i++ {
		raw, err := ReadFrame(c.conn)
		if err != nil {
			if ctx.Err() != nil {
				return nil, alarms, ctx.Err()
			}
			return nil, alarms, err
		}
		env, err := DecodeEnvelope(raw)
		if err != nil {
			return nil, alarms, err
		}

		// Unsolicited alarm push (e.g. HumanFormAlarmOn) — record and continue.
		if isUnsolicitedAlarm(env) {
			if rep, perr := parseAlarmFromEnvelope(env); perr == nil && rep != nil {
				alarms = append(alarms, *rep)
			}
			continue
		}
		// Unsolicited heartbeat push — skip cleanly.
		if strings.EqualFold(env.Header.MsgType, MsgTypeHeartbeat) {
			continue
		}

		typeMatch := wantType == "" || strings.EqualFold(env.Header.MsgType, wantType)
		codeMatch := wantCode == "" || strings.EqualFold(env.Header.MsgCode, wantCode)
		if typeMatch && codeMatch {
			return env, alarms, nil
		}
	}
	return nil, alarms, fmt.Errorf("seetong: exceeded %d unsolicited frames waiting for %s/%s", maxUnsolicitedSkip, wantType, wantCode)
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
