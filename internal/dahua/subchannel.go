package dahua

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

type dvripRawFrame struct {
	hdr     [headerLen]byte
	payload []byte
}

type subChannelOptions struct {
	CtrlTimeout    time.Duration
	DialTimeout    time.Duration
	WaitAckTimeout time.Duration
}

// passiveSubChannel manages a Dahua DVRIP v6 0xf4 ControlConnection.Passive
// media/data TCP sub-connection shared by PlayBack.download (davdownload.go)
// and Live RealPlay (realplay.go).
type passiveSubChannel struct {
	client *Client
	conn   net.Conn
	connID uint32 // masked with 0x00ffffff per NetSDK CreateTcpSubConn

	earlyMu     sync.Mutex
	earlyFrames []dvripRawFrame

	kaMu      sync.Mutex
	kaStop    chan struct{}
	kaDone    chan struct{}
	kaRunning bool

	closeConnOnce sync.Once
	deleteOnce    sync.Once
}

func (c *Client) nextTxID() uint32 {
	return c.txSeq.Add(1)
}

func (c *Client) dialFunc() DialFunc {
	if c.dial != nil {
		return c.dial
	}
	return proxy.DialContextWithTimeoutFunc(c.timeout)
}

func isPrivateOrUnspecifiedIP(raw string) bool {
	ip := net.ParseIP(strings.TrimSpace(raw))
	if ip == nil {
		return false
	}
	return ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
}

// openPassiveSubChannel executes the DVRIP v6 passive sub-channel handshake:
//
//  1. Control TCP: 0xf4 AddObject Dahua.Device.Network.ControlConnection.Passive
//  2. Parse IP, Port (reusing control host/port when 0.0.0.0/0 or P2PMode),
//     and ConnectionID (masked with 0x00ffffff).
//  3. Dial 2nd TCP socket (TCP_NODELAY=1) using Client's DialFunc.
//  4. 2nd TCP: 0xf4 AckSubChannel (SessionID + masked ConnectionID).
//  5. Optionally wait briefly for AckSubChannel reply (buffering any early 0xbc).
func openPassiveSubChannel(ctx context.Context, c *Client, opts subChannelOptions) (*passiveSubChannel, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctrlTimeout := opts.CtrlTimeout
	if ctrlTimeout <= 0 {
		ctrlTimeout = c.timeout
	}
	if ctrlTimeout <= 0 {
		ctrlTimeout = 8 * time.Second
	}
	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}

	tx := c.nextTxID()
	addReq := fmt.Sprintf("TransactionID:%d\r\nMethod:AddObject\r\n"+
		"ParameterName:Dahua.Device.Network.ControlConnection.Passive\r\nConnectProtocol:0\r\n\r\n", tx)

	c.ctrlMu.Lock()
	_, addResp, err := c.callF4ContextLocked(ctx, addReq, ctrlTimeout)
	c.ctrlMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("AddObject: %w", err)
	}
	if err := f4ResponseError(addResp); err != nil {
		return nil, fmt.Errorf("AddObject: %w", err)
	}

	connIDStr := paramValue(addResp, "ConnectionID")
	if connIDStr == "" {
		return nil, fmt.Errorf("AddObject: no ConnectionID (resp: %.200s)", addResp)
	}
	rawConnID, err := strconv.ParseUint(connIDStr, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("AddObject: invalid ConnectionID %q: %w", connIDStr, err)
	}
	connID := uint32(rawConnID) & 0x00ffffff

	rawIP := paramValue(addResp, "IP")
	dataHost := rawIP
	proxiedPrivateFallback := c.proxied && (rawIP == "" || isPrivateOrUnspecifiedIP(rawIP))
	if dataHost == "" || dataHost == "0.0.0.0" || c.p2pMode || proxiedPrivateFallback {
		dataHost = c.host
	}
	dataPort := c.port
	if dataPort <= 0 {
		dataPort = 37777
	}
	if !c.p2pMode && !proxiedPrivateFallback {
		if portStr := paramValue(addResp, "Port"); portStr != "" && portStr != "0" {
			if p, perr := strconv.Atoi(portStr); perr == nil && p > 0 {
				dataPort = p
			}
		}
	}

	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	dataConn, err := c.dialFunc()(dialCtx, "tcp", net.JoinHostPort(dataHost, strconv.Itoa(dataPort)))
	cancel()
	if err != nil {
		sub := &passiveSubChannel{client: c, connID: connID}
		sub.deleteObject(1500 * time.Millisecond)
		return nil, fmt.Errorf("data dial %s:%d: %w", dataHost, dataPort, err)
	}
	if tc, ok := dataConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

	sub := &passiveSubChannel{
		client: c,
		conn:   dataConn,
		connID: connID,
	}

	ack := fmt.Sprintf("TransactionID:0\r\nMethod:GetParameterNames\r\n"+
		"ParameterName:Dahua.Device.Network.ControlConnection.AckSubChannel\r\n"+
		"SessionID:%d\r\nConnectionID:%d\r\n\r\n", c.sessionID, connID)
	if err := writeF4(dataConn, []byte(ack), ctrlTimeout); err != nil {
		sub.closeConn()
		sub.deleteObject(1500 * time.Millisecond)
		return nil, fmt.Errorf("AckSubChannel: %w", err)
	}

	if opts.WaitAckTimeout > 0 {
		waitDur := opts.WaitAckTimeout
		if dl, ok := ctx.Deadline(); ok {
			if rem := time.Until(dl); rem < waitDur {
				waitDur = rem
			}
		}
		if waitDur > 0 {
			stopCancel := bindContextCancel(ctx, func() {
				_ = dataConn.SetReadDeadline(time.Now())
			})
			hdr, payload, rerr := readDVRIPFrame(dataConn, time.Now().Add(waitDur))
			stopCancel()
			_ = dataConn.SetReadDeadline(time.Time{})

			if rerr == nil {
				switch hdr[0] {
				case 0xf4:
					if ferr := f4ResponseError(payload); ferr != nil {
						sub.closeConn()
						sub.deleteObject(1500 * time.Millisecond)
						return nil, fmt.Errorf("AckSubChannel reply: %w", ferr)
					}
				case 0xbc:
					sub.pushEarlyFrame(hdr, payload)
				}
			} else if !isTimeoutErr(rerr) {
				sub.closeConn()
				sub.deleteObject(1500 * time.Millisecond)
				if ctx.Err() != nil {
					return nil, fmt.Errorf("AckSubChannel: %w", ctx.Err())
				}
				return nil, fmt.Errorf("AckSubChannel read: %w", rerr)
			}
		}
	}

	return sub, nil
}

func (s *passiveSubChannel) pushEarlyFrame(hdr [headerLen]byte, payload []byte) {
	s.earlyMu.Lock()
	s.earlyFrames = append(s.earlyFrames, dvripRawFrame{hdr: hdr, payload: payload})
	s.earlyMu.Unlock()
}

func (s *passiveSubChannel) popEarlyFrame() (dvripRawFrame, bool) {
	s.earlyMu.Lock()
	defer s.earlyMu.Unlock()
	if len(s.earlyFrames) == 0 {
		return dvripRawFrame{}, false
	}
	f := s.earlyFrames[0]
	s.earlyFrames = s.earlyFrames[1:]
	return f, true
}

func (s *passiveSubChannel) startKeepalive(interval time.Duration) {
	if interval <= 0 {
		interval = 1500 * time.Millisecond
	}
	s.kaMu.Lock()
	if s.kaRunning {
		s.kaMu.Unlock()
		return
	}
	s.kaStop = make(chan struct{})
	s.kaDone = make(chan struct{})
	s.kaRunning = true
	stopCh := s.kaStop
	doneCh := s.kaDone
	conn := s.conn
	s.kaMu.Unlock()

	go func() {
		defer close(doneCh)
		t := time.NewTicker(interval)
		defer t.Stop()
		ka := make([]byte, headerLen)
		ka[0] = 0xa1
		for {
			select {
			case <-stopCh:
				return
			case <-t.C:
				_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, err := conn.Write(ka); err != nil {
					return
				}
			}
		}
	}()
}

func (s *passiveSubChannel) stopKeepalive() {
	s.kaMu.Lock()
	if !s.kaRunning {
		s.kaMu.Unlock()
		return
	}
	stopCh := s.kaStop
	doneCh := s.kaDone
	conn := s.conn
	s.kaRunning = false
	s.kaMu.Unlock()

	close(stopCh)
	if conn != nil {
		_ = conn.SetWriteDeadline(time.Now())
	}
	<-doneCh
}

func (s *passiveSubChannel) closeConn() {
	s.closeConnOnce.Do(func() {
		if s.conn != nil {
			_ = s.conn.Close()
		}
	})
}

func (s *passiveSubChannel) deleteObject(timeout time.Duration) {
	s.deleteOnce.Do(func() {
		if s.client == nil || s.client.conn == nil {
			return
		}
		if timeout <= 0 {
			timeout = 1500 * time.Millisecond
		}
		tx := s.client.nextTxID()
		req := fmt.Sprintf("TransactionID:%d\r\nMethod:DeleteObject\r\n"+
			"ParameterName:Dahua.Device.Network.ControlConnection.Passive\r\n"+
			"ConnectionID:%d\r\n\r\n", tx, s.connID)
		s.client.ctrlMu.Lock()
		_, _, _ = s.client.callF4Locked(req, timeout)
		s.client.ctrlMu.Unlock()
	})
}

// callF4 sends one 0xf4 param-protocol frame on the control connection and
// returns the response payload.
func (c *Client) callF4(payload string) ([]byte, error) {
	c.ctrlMu.Lock()
	defer c.ctrlMu.Unlock()
	_, resp, err := c.callF4Locked(payload, c.timeout)
	return resp, err
}

func (c *Client) callF4ContextLocked(ctx context.Context, payload string, timeout time.Duration) ([headerLen]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return [headerLen]byte{}, nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem < timeout {
			timeout = rem
		}
	}
	if timeout <= 0 {
		return [headerLen]byte{}, nil, context.DeadlineExceeded
	}
	stopCancel := bindContextCancel(ctx, func() {
		_ = c.conn.SetDeadline(time.Now())
	})
	hdr, resp, err := c.callF4Locked(payload, timeout)
	stopCancel()
	_ = c.conn.SetDeadline(time.Time{})
	if err != nil && ctx.Err() != nil {
		return [headerLen]byte{}, nil, ctx.Err()
	}
	return hdr, resp, err
}

func (c *Client) callF4Locked(payload string, timeout time.Duration) ([headerLen]byte, []byte, error) {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	wantTx := paramValue([]byte(payload), "TransactionID")
	if err := writeF4(c.conn, []byte(payload), timeout); err != nil {
		return [headerLen]byte{}, nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		hdr, body, err := readDVRIPFrame(c.conn, deadline)
		if err != nil {
			return [headerLen]byte{}, nil, err
		}
		// Skip keepalive echoes (0xb1) and MakeKeyFrame acks (0x80) while
		// waiting for our 0xf4 reply.
		if hdr[0] == 0xb1 || hdr[0] == 0x80 {
			continue
		}
		// If a stale 0xf4 reply from an earlier TransactionID arrives first,
		// drain it so we return the reply matching this request.
		if hdr[0] == 0xf4 && wantTx != "" {
			if gotTx := paramValue(body, "TransactionID"); gotTx != "" && gotTx != wantTx {
				continue
			}
		}
		return hdr, body, nil
	}
}

// writeF4 writes a 0xf4 frame: 32-byte header (magic 0xf4, payload length at
// [4:8] little-endian, rest zero) followed by the payload.
func writeF4(conn net.Conn, payload []byte, timeout time.Duration) error {
	hdr := make([]byte, headerLen+len(payload))
	binary.BigEndian.PutUint32(hdr[0:4], 0xf4000000)
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(len(payload)))
	copy(hdr[headerLen:], payload)
	_ = conn.SetWriteDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(hdr); err != nil {
		return fmt.Errorf("write f4: %w", err)
	}
	return nil
}

// readDVRIPFrame reads a single 32-byte DVRIP header + payload from conn.
func readDVRIPFrame(conn net.Conn, deadline time.Time) ([headerLen]byte, []byte, error) {
	var hdr [headerLen]byte
	if !deadline.IsZero() {
		_ = conn.SetReadDeadline(deadline)
	}
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return hdr, nil, fmt.Errorf("read header: %w", err)
	}
	n := binary.LittleEndian.Uint32(hdr[4:8])
	if n == 0 {
		return hdr, nil, nil
	}
	if n > maxFrame {
		return hdr, nil, fmt.Errorf("frame too large: %d", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(conn, payload); err != nil {
		return hdr, nil, fmt.Errorf("read payload: %w", err)
	}
	return hdr, payload, nil
}

// paramValue extracts a "Key:Value" line's value from a 0xf4 payload.
func paramValue(payload []byte, key string) string {
	for _, line := range strings.Split(string(payload), "\r\n") {
		if v, ok := strings.CutPrefix(line, key+":"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// f4ResponseError inspects a 0xf4 text response for explicit device-side error
// markers (Result:false, Error:<msg>, or non-zero ErrorCode) and wraps typed
// permission/offline sentinels when the device reports them explicitly.
func f4ResponseError(payload []byte) error {
	if strings.EqualFold(paramValue(payload, "Result"), "false") {
		if msg := paramValue(payload, "Error"); msg != "" {
			return wrapF4Error(msg, fmt.Errorf("rejected: %s", msg))
		}
		if ec := paramValue(payload, "ErrorCode"); ec != "" && ec != "0" {
			return wrapF4ErrorCode(ec, fmt.Errorf("rejected (ErrorCode=%s)", ec))
		}
		return fmt.Errorf("rejected (Result:false)")
	}
	if ec := paramValue(payload, "ErrorCode"); ec != "" && ec != "0" {
		return wrapF4ErrorCode(ec, fmt.Errorf("ErrorCode=%s", ec))
	}
	if msg := paramValue(payload, "Error"); msg != "" &&
		msg != "0" &&
		!strings.EqualFold(msg, "ok") &&
		!strings.EqualFold(msg, "success") {
		return wrapF4Error(msg, fmt.Errorf("error: %s", msg))
	}
	return nil
}

func wrapF4Error(msg string, fallback error) error {
	low := strings.ToLower(strings.TrimSpace(msg))
	switch {
	case strings.Contains(low, "forbidden"):
		return fmt.Errorf("%w (%s)", ErrNetForbidden, msg)
	case strings.Contains(low, "permission"),
		strings.Contains(low, "authority"),
		strings.Contains(low, "unauthoriz"),
		strings.Contains(low, "denied"):
		return fmt.Errorf("%w (%s)", ErrNoPermission, msg)
	case strings.Contains(low, "offline"),
		strings.Contains(low, "no video"),
		strings.Contains(low, "disconnect"):
		return fmt.Errorf("%w (%s)", ErrChannelOffline, msg)
	default:
		return fallback
	}
}

func wrapF4ErrorCode(code string, fallback error) error {
	switch strings.TrimSpace(code) {
	case "1":
		return fmt.Errorf("%w (ErrorCode=%s)", ErrNoPermission, code)
	case "2":
		return fmt.Errorf("%w (ErrorCode=%s)", ErrUnsupportedStream, code)
	case "3":
		return fmt.Errorf("%w (ErrorCode=%s)", ErrInsufficientRes, code)
	case "11":
		return fmt.Errorf("%w (ErrorCode=%s)", ErrPreempted, code)
	case "12":
		return fmt.Errorf("%w (ErrorCode=%s)", ErrNetForbidden, code)
	case "16":
		return fmt.Errorf("%w (ErrorCode=%s)", ErrChannelOffline, code)
	default:
		return fallback
	}
}

func isTimeoutErr(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// bindContextCancel registers fn to execute when ctx is cancelled and returns
// a cleanup function that unregisters fn — waiting for fn to finish if it has
// already started — so late deadline mutations cannot race with subsequent I/O
// on the same net.Conn.
func bindContextCancel(ctx context.Context, fn func()) func() {
	if ctx == nil || ctx.Done() == nil {
		return func() {}
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		fn()
	})
	return func() {
		if !stop() {
			<-done
		}
	}
}
