// Package dahua implements a pure-Go client for the Dahua/KBVision private
// protocol on TCP (default port 37777). Devices on this port speak "DVRIP": a
// binary login handshake (\xa0/\xb0 framed) followed by JSON-RPC carried in
// \xf6-framed packets. configManager.getConfig/setConfig read and write camera
// settings. No cgo, no vendor SDK.
//
// Reverse-engineered from mcw0's DahuaConsole (see docs-sdk/dahua, reference
// only). Frame headers are 32 bytes; length/id/session fields are little-endian.
package dahua

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const headerLen = 32

// ErrDialUnreachable wraps the error from Dial when the initial TCP connect
// itself failed (refused/timeout/no route) — as opposed to a failure once a
// TCP session was established (wrong credentials, protocol mismatch). Callers
// use this to decide whether retrying on a different port (e.g. KBVision's
// 8888 instead of the DVRIP default 37777) is worth attempting, without
// risking masking a real login failure as "unreachable".
var ErrDialUnreachable = errors.New("dahua: connection unreachable")

// Typed login errors returned by DVRIP authentication (\xa0/\xb0 handshake).
var (
	ErrAuthFailed          = errors.New("dahua: authentication failed")
	ErrAccountLocked       = errors.New("dahua: account locked")
	ErrUserAlreadyLoggedIn = errors.New("dahua: user already logged in")
)

// AccountLockedError wraps ErrAccountLocked with the remaining lockout duration
// parsed from the device's 0xb0 login-error payload ("LockLeftTime:<seconds>").
// errors.Is(err, ErrAccountLocked) is always true for this error.
type AccountLockedError struct {
	LockLeftTime time.Duration
}

func (e *AccountLockedError) Error() string {
	if e != nil && e.LockLeftTime > 0 {
		return fmt.Sprintf("%s (LockLeftTime: %ds)", ErrAccountLocked.Error(), int(e.LockLeftTime/time.Second))
	}
	return ErrAccountLocked.Error()
}

func (e *AccountLockedError) Unwrap() error {
	return ErrAccountLocked
}

// Client is a connected, authenticated DVRIP session. Not safe for concurrent
// JSON-RPC calls; RealPlay coordinates control-channel access via ctrlMu.
type Client struct {
	conn      net.Conn
	sessionID uint32
	id        uint32
	txSeq     atomic.Uint32 // monotonic TransactionID for 0xf4 param-protocol frames
	ctrlMu    sync.Mutex    // serializes control-socket operations during RealPlay
	timeout   time.Duration
	user      string // remembered for operations needing the current credential
	pass      string
	realm     string // login realm ("Login to XXXX"), for the modifyPassword hash
	host      string
	port      int
	dial      DialFunc
	p2pMode   bool
	proxied   bool

	ptzCapable *bool // lazy per-session PTZ hardware probe; see PTZControl
}

// rpcResp is the generic JSON-RPC response envelope. Error is left raw because
// firmware returns it inconsistently: sometimes an object {code,message},
// sometimes a bare string.
type rpcResp struct {
	ID      int             `json:"id"`
	Session int64           `json:"session"`
	Result  json.RawMessage `json:"result"`
	Params  json.RawMessage `json:"params"`
	Error   json.RawMessage `json:"error"`
	Binary  []byte          `json:"-"` // optional binary attachment (header[20:24]) in \xf6 responses
}

func (r rpcResp) ok() bool {
	switch strings.TrimSpace(string(r.Result)) {
	case "", "false", "null", "0":
		return false
	}
	return true
}

// errMessage decodes Error whether it is an object {code,message} or a string.
func (r rpcResp) errMessage() string {
	raw := strings.TrimSpace(string(r.Error))
	if raw == "" || raw == "null" {
		return ""
	}
	var obj struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(r.Error, &obj); err == nil && obj.Message != "" {
		if obj.Code != 0 {
			return fmt.Sprintf("%s (code %d)", obj.Message, obj.Code)
		}
		return obj.Message
	}
	var s string
	if err := json.Unmarshal(r.Error, &s); err == nil {
		return s
	}
	return raw
}

// Dial connects and logs in to a Dahua/KBVision device over DVRIP.
func Dial(addr, username, password string, timeout time.Duration) (*Client, error) {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	host := addr
	port := 37777
	if h, pStr, err := net.SplitHostPort(addr); err == nil {
		host = h
		if p, perr := strconv.Atoi(pStr); perr == nil && p > 0 {
			port = p
		} else {
			return nil, fmt.Errorf("dial %s: %w: invalid port %q", addr, ErrDialUnreachable, pStr)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return DialWithOptions(ctx, host, port, username, password, DialOptions{Timeout: timeout})
}

// Close terminates the session.
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *Client) login(username, password string) error {
	// Step 1: realm/random request (\xa0\x01 control frame, no payload).
	realmReq := make([]byte, headerLen)
	binary.BigEndian.PutUint32(realmReq[0:4], 0xa0010000)
	binary.BigEndian.PutUint64(realmReq[24:32], 0x050201010000a1aa)
	if err := c.writeRaw(realmReq); err != nil {
		return fmt.Errorf("realm request: %w", err)
	}
	_, body, err := c.readFrame()
	if err != nil {
		return fmt.Errorf("realm response: %w", err)
	}
	realm, random, err := parseRealm(string(body))
	if err != nil {
		return err
	}
	c.realm = realm

	// Step 2: send login hash (\xa0\x05 frame) and check the response ErrorCode.
	hash := dvripLoginHash(username, password, realm, random)
	loginReq := make([]byte, headerLen)
	binary.BigEndian.PutUint32(loginReq[0:4], 0xa0050000)
	binary.LittleEndian.PutUint32(loginReq[4:8], uint32(len(hash)))
	binary.BigEndian.PutUint64(loginReq[24:32], 0x050200080000a1aa)
	if c.p2pMode {
		loginReq[0x1a] = 0x09
	}
	if err := c.writeRaw(append(loginReq, []byte(hash)...)); err != nil {
		return fmt.Errorf("login request: %w", err)
	}
	hdr, respBody, err := c.readFrame()
	if err != nil {
		return fmt.Errorf("login response: %w", err)
	}
	// ErrorCode lives in header[8:12]; errCode[1] == 0x08 (e.g. 0x0008 on IPCs,
	// 0x080800 on some Dahua NVRs) indicates login success. SessionID in header[16:20].
	errCode := hdr[8:12]
	if errCode[1] != 0x08 {
		return fmt.Errorf("login failed: %w", dvripLoginErr(errCode, respBody))
	}
	c.sessionID = binary.LittleEndian.Uint32(hdr[16:20])
	return nil
}

// parseRealm extracts the realm ("Login to XXXX") and random from the DVRIP
// realm response body, e.g. "Realm:Login to 1803..\r\nRandom:1660..\r\n\r\n".
func parseRealm(body string) (realm, random string, err error) {
	i := strings.Index(body, "Login to")
	if i < 0 {
		return "", "", fmt.Errorf("realm not found in response: %q", body)
	}
	j := strings.Index(body[i:], "\r\n")
	if j < 0 {
		return "", "", fmt.Errorf("malformed realm line: %q", body)
	}
	realm = body[i : i+j]

	r := strings.Index(body, "Random:")
	if r < 0 {
		return "", "", fmt.Errorf("random not found in response: %q", body)
	}
	rest := body[r+len("Random:"):]
	if k := strings.Index(rest, "\r\n"); k >= 0 {
		rest = rest[:k]
	}
	random = strings.TrimSpace(rest)
	if realm == "" || random == "" {
		return "", "", fmt.Errorf("empty realm/random: %q", body)
	}
	return realm, random, nil
}

func dvripLoginErr(code, body []byte) error {
	switch {
	case code[0] == 0x01 && code[1] == 0x00:
		return fmt.Errorf("%w (wrong password)", ErrAuthFailed)
	case code[0] == 0x01 && code[1] == 0x01:
		return fmt.Errorf("%w (username invalid)", ErrAuthFailed)
	case code[0] == 0x01 && code[1] == 0x04:
		if secs, ok := parseLockLeftTime(body); ok && secs > 0 {
			return &AccountLockedError{LockLeftTime: time.Duration(secs) * time.Second}
		}
		return ErrAccountLocked
	case code[0] == 0x01 && code[1] == 0x11:
		return errors.New("device not initialised")
	case code[0] == 0x03 && code[1] == 0x03:
		return ErrUserAlreadyLoggedIn
	default:
		return fmt.Errorf("error code % x", code)
	}
}

// parseLockLeftTime extracts the remaining lockout seconds from a DVRIP 0xb0
// login-error response body such as "LockLeftTime:1474\r\n" (including bodies
// with a NUL-terminated device-type prefix when hdr[12] is 0xfe/0xff, matching
// NetSDK parse_login_respond).
func parseLockLeftTime(body []byte) (int, bool) {
	const key = "LockLeftTime:"
	s := string(body)
	idx := strings.Index(s, key)
	if idx < 0 {
		return 0, false
	}
	rest := s[idx+len(key):]
	if cut := strings.IndexAny(rest, "\r\n\x00"); cut >= 0 {
		rest = rest[:cut]
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return 0, false
	}
	secs, err := strconv.Atoi(rest)
	if err != nil || secs < 0 {
		return 0, false
	}
	return secs, true
}

// PingControl sends a 32-byte DVRIP 0xa1 keepalive frame on the control TCP
// socket (serialized via ctrlMu) and drains any immediate 0xb1 keepalive echo
// or 0x80 ack so long-lived 24/7 Path A control sessions neither time out on
// the NVR nor accumulate unread echo frames in the kernel receive buffer.
func (c *Client) PingControl(timeout time.Duration) error {
	if c == nil || c.conn == nil {
		return net.ErrClosed
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	var ka [headerLen]byte
	ka[0] = 0xa1

	c.ctrlMu.Lock()
	defer c.ctrlMu.Unlock()

	_ = c.conn.SetWriteDeadline(time.Now().Add(timeout))
	if _, err := c.conn.Write(ka[:]); err != nil {
		return fmt.Errorf("dahua: control keepalive write: %w", err)
	}
	_ = c.conn.SetWriteDeadline(time.Time{})

	// Drain any immediate 0xb1/0x80 echo without stalling if firmware stays silent.
	drainWait := 250 * time.Millisecond
	if timeout < drainWait {
		drainWait = timeout
	}
	for i := 0; i < 4; i++ {
		hdr, _, err := readDVRIPFrame(c.conn, time.Now().Add(drainWait))
		if err != nil {
			_ = c.conn.SetReadDeadline(time.Time{})
			if isTimeoutErr(err) {
				return nil
			}
			return fmt.Errorf("dahua: control keepalive read: %w", err)
		}
		if hdr[0] != 0xb1 && hdr[0] != 0x80 {
			break
		}
		// After draining one echo, only peek briefly for any queued duplicates.
		drainWait = 15 * time.Millisecond
	}
	_ = c.conn.SetReadDeadline(time.Time{})
	return nil
}

// Call issues a JSON-RPC method with params over the DVRIP JSON (\xf6) frame.
func (c *Client) Call(method string, params any) (rpcResp, error) {
	return c.callEnv(method, params, nil)
}

// CallObject is Call plus a top-level "object" field, needed by the
// object-oriented RPC families (e.g. ptz.moveContinuously operates on the
// handle returned by ptz.factory.instance).
func (c *Client) CallObject(method string, object int64, params any) (rpcResp, error) {
	return c.callEnv(method, params, &object)
}

// CallObjectWithBinary issues an object-scoped JSON-RPC method with an attached
// binary payload in the same \xf6 frame (header[16:20] = JSON length including
// newline+null terminator, header[20:24] = binary length, header[4:8] = total length).
// Verified against Dahua sonia F6Services_Req and RpcUpgrader.appendData.
func (c *Client) CallObjectWithBinary(method string, object int64, params any, binData []byte) (rpcResp, error) {
	c.id++
	env := map[string]any{
		"method":  method,
		"id":      c.id,
		"session": c.sessionID,
		"object":  object,
	}
	if params != nil {
		env["params"] = params
	}
	jsonBytes, err := json.Marshal(env)
	if err != nil {
		return rpcResp{}, err
	}
	// Sonia's F6Services_Req invokes cJSON_Parse directly on the frame buffer
	// before reading binary attachment bytes at offset header[16:20]. Appending
	// "\n\x00" guarantees clean null termination between JSON and binary bytes.
	jsonPayload := make([]byte, 0, len(jsonBytes)+2)
	jsonPayload = append(jsonPayload, jsonBytes...)
	jsonPayload = append(jsonPayload, '\n', 0)

	totalLen := len(jsonPayload) + len(binData)
	frame := make([]byte, headerLen+totalLen)
	binary.BigEndian.PutUint32(frame[0:4], 0xf6000000)
	binary.LittleEndian.PutUint32(frame[4:8], uint32(totalLen))
	binary.LittleEndian.PutUint32(frame[8:12], c.id)
	binary.LittleEndian.PutUint32(frame[16:20], uint32(len(jsonPayload)))
	binary.LittleEndian.PutUint32(frame[20:24], uint32(len(binData)))
	binary.LittleEndian.PutUint32(frame[24:28], c.sessionID)
	copy(frame[headerLen:], jsonPayload)
	copy(frame[headerLen+len(jsonPayload):], binData)

	if err := c.writeRaw(frame); err != nil {
		return rpcResp{}, err
	}
	for {
		hdr, body, err := c.readFrame()
		if err != nil {
			return rpcResp{}, err
		}
		jsonBody, binResp := splitDVRIPJSONAndBinary(hdr, body)
		jsonBody = bytesTrimNull(jsonBody)
		var resp rpcResp
		if err := json.Unmarshal(jsonBody, &resp); err != nil {
			return rpcResp{}, fmt.Errorf("decode response: %w (raw: %.200s)", err, jsonBody)
		}
		resp.Binary = binResp
		if uint32(resp.ID) == c.id || resp.ID == 0 {
			return resp, nil
		}
	}
}

func bytesTrimNull(b []byte) []byte {
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	return b
}

func (c *Client) callEnv(method string, params any, object *int64) (rpcResp, error) {
	c.id++
	env := map[string]any{
		"method":  method,
		"id":      c.id,
		"session": c.sessionID,
	}
	if params != nil {
		env["params"] = params
	}
	if object != nil {
		env["object"] = *object
	}
	payload, err := json.Marshal(env)
	if err != nil {
		return rpcResp{}, err
	}
	hdr := make([]byte, headerLen)
	binary.BigEndian.PutUint32(hdr[0:4], 0xf6000000)
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(len(payload)))
	binary.LittleEndian.PutUint32(hdr[8:12], c.id)
	binary.LittleEndian.PutUint32(hdr[16:20], uint32(len(payload)))
	binary.LittleEndian.PutUint32(hdr[24:28], c.sessionID)
	if err := c.writeRaw(append(hdr, payload...)); err != nil {
		return rpcResp{}, err
	}
	hdr, body, err := c.readFrame()
	if err != nil {
		return rpcResp{}, err
	}
	jsonBody, binData := splitDVRIPJSONAndBinary(hdr, body)
	jsonBody = bytesTrimNull(jsonBody)
	var resp rpcResp
	if err := json.Unmarshal(jsonBody, &resp); err != nil {
		return rpcResp{}, fmt.Errorf("decode response: %w (raw: %.200s)", err, jsonBody)
	}
	resp.Binary = binData
	return resp, nil
}

// splitDVRIPJSONAndBinary separates the JSON envelope (header[16:20]) from any
// trailing binary attachment (header[20:24]) on a \xf6 response frame, such as
// configManager.exportPackConfig. Ordinary JSON-only frames (binLen == 0)
// return body untouched.
func splitDVRIPJSONAndBinary(hdr, body []byte) (jsonBody, binData []byte) {
	if len(hdr) < headerLen || hdr[0] != 0xf6 {
		return body, nil
	}
	jsonLen := int(binary.LittleEndian.Uint32(hdr[16:20]))
	binLen := int(binary.LittleEndian.Uint32(hdr[20:24]))
	if binLen <= 0 || jsonLen <= 0 || jsonLen > len(body) {
		return body, nil
	}
	jsonBody = body[:jsonLen]
	end := jsonLen + binLen
	if end > len(body) {
		end = len(body)
	}
	binData = make([]byte, end-jsonLen)
	copy(binData, body[jsonLen:end])
	return jsonBody, binData
}

func (c *Client) writeRaw(b []byte) error {
	_ = c.conn.SetWriteDeadline(time.Now().Add(c.timeout))
	if _, err := c.conn.Write(b); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

const maxFrame = 32 << 20 // 32 MiB sanity cap

// readFrame reads a DVRIP frame and returns the first header + full payload.
// Each frame is a 32-byte header + a chunk of length header[4:8]. A large JSON
// (\xf6) response — e.g. an NVR's whole Encode config — is FRAGMENTED across
// several such frames, with header[16:20] carrying the total JSON size; we
// accumulate frames until we have all of it. \xb0 login frames are single.
func (c *Client) readFrame() (header, payload []byte, err error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(c.timeout))
	header = make([]byte, headerLen)
	if _, err := io.ReadFull(c.conn, header); err != nil {
		return nil, nil, fmt.Errorf("read header: %w", err)
	}
	chunk := binary.LittleEndian.Uint32(header[4:8])
	if chunk == 0 {
		return header, []byte{}, nil
	}
	if chunk > maxFrame {
		return nil, nil, fmt.Errorf("frame too large: chunk=%d", chunk)
	}
	payload = make([]byte, chunk)
	if _, err := io.ReadFull(c.conn, payload); err != nil {
		return nil, nil, fmt.Errorf("read payload: %w", err)
	}

	// JSON (\xf6) responses fragment: keep reading (header + chunk) frames and
	// appending their payloads until we have the full `jsonLen + binLen` bytes.
	// header[16:20] is the total JSON size and header[20:24] is an optional
	// binary attachment size (e.g. configManager.exportPackConfig). On \xb0
	// login frames these offsets are not lengths, so this block must not run.
	if header[0] == 0xf6 {
		jsonLen := binary.LittleEndian.Uint32(header[16:20])
		binLen := binary.LittleEndian.Uint32(header[20:24])
		if jsonLen > maxFrame || binLen > maxFrame || uint64(jsonLen)+uint64(binLen) > maxFrame {
			return nil, nil, fmt.Errorf("json frame too large: jsonLen=%d binLen=%d", jsonLen, binLen)
		}
		total := jsonLen + binLen
		for uint32(len(payload)) < total {
			_ = c.conn.SetReadDeadline(time.Now().Add(c.timeout))
			h := make([]byte, headerLen)
			if _, err := io.ReadFull(c.conn, h); err != nil {
				return nil, nil, fmt.Errorf("read continuation header: %w", err)
			}
			cn := binary.LittleEndian.Uint32(h[4:8])
			if cn == 0 {
				break
			}
			if cn > maxFrame || uint32(len(payload))+cn > maxFrame {
				return nil, nil, fmt.Errorf("continuation frame too large: %d", cn)
			}
			p := make([]byte, cn)
			if _, err := io.ReadFull(c.conn, p); err != nil {
				return nil, nil, fmt.Errorf("read continuation payload: %w", err)
			}
			payload = append(payload, p...)
		}
	}
	return header, payload, nil
}
