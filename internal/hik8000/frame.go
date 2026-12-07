package hik8000

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"syscall"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// Default network ports and timeouts for Hikvision/EZVIZ native SDK protocol.
const (
	DefaultPort    = 8000
	DefaultTLSPort = 8443
	DefaultTimeout = 8 * time.Second

	sdkVersion   uint32 = 0x05013d4b
	devVerStep1  uint32 = 0x020220ce
	devVerV30    uint32 = 0x0300209c
	ifVerLegacy  byte   = 0x5a // 90
	ifVerModern  byte   = 0x63 // 99
	maxRespBytes        = 16 << 20
)

// Wire command opcodes (verified against HCNetSDK v6.1.9.4).
const (
	CmdLogin          uint32 = 0x00010000
	CmdLoginLegacyDES uint32 = 0x00010010
	CmdLogout         uint32 = 0x00010100
	CmdKeepAlive      uint32 = 0x00010200

	CmdSTDXMLGet    uint32 = 0x00117000
	CmdSTDXMLPut    uint32 = 0x00117001
	CmdSTDXMLPost   uint32 = 0x00117002
	CmdSTDXMLDelete uint32 = 0x00117003

	CmdGetDeviceCfgV1  uint32 = 0x00020000
	CmdSetDeviceCfgV1  uint32 = 0x00020001
	CmdGetDeviceCfgV40 uint32 = 0x001110c2
	CmdSetDeviceCfgV40 uint32 = 0x001110c3

	CmdGetCompressCfgV30 uint32 = 0x00110040
	CmdSetCompressCfgV30 uint32 = 0x00110041

	CmdGetPicCfgV30 uint32 = 0x00110010
	CmdSetPicCfgV30 uint32 = 0x00110011

	CmdSetCCDParamCfg   uint32 = 0x00111095 // NET_DVR_SET_CCDPARAMCFG (152B INTER_CAMERAPARAMCFG)
	CmdGetCCDParamCfg   uint32 = 0x00111096 // NET_DVR_GET_CCDPARAMCFG (152B INTER_CAMERAPARAMCFG)
	CmdSetCCDParamCfgEx uint32 = 0x00111097 // NET_DVR_SET_CCDPARAMCFG_EX (496B INTER_CAMERAPARAMCFG_EX)
	CmdGetCCDParamCfgEx uint32 = 0x00111098 // NET_DVR_GET_CCDPARAMCFG_EX (496B INTER_CAMERAPARAMCFG_EX)

	CmdGetVideoEffect uint32 = 0x00030007
	CmdSetVideoEffect uint32 = 0x00030008
	CmdCaptureJPEG    uint32 = 0x00030009

	CmdPTZControl      uint32 = 0x00030200
	CmdPTZControlSpeed uint32 = 0x00030203

	CmdGetTime uint32 = 0x00020500
	CmdSetTime uint32 = 0x00020501

	CmdGetNTP uint32 = 0x00020112
	CmdSetNTP uint32 = 0x00020113

	CmdReboot uint32 = 0x00030900

	CmdGetHDCfg uint32 = 0x00111050
	CmdSetHDCfg uint32 = 0x00111051

	CmdFormatDisk    uint32 = 0x00030C00 // NET_DVR_FormatDisk (4B BE32 diskNo)
	CmdFormatDiskV50 uint32 = 0x00030C01 // NET_DVR_FormatDisk_V50 (48B INTER_FORMAT_HDD)

	CmdGetNetCfgV30 uint32 = 0x00110000
	CmdSetNetCfgV30 uint32 = 0x00110001
	CmdGetNetCfgV50 uint32 = 0x00110002
	CmdSetNetCfgV50 uint32 = 0x00110003

	CmdGetAPInfoList uint32 = 0x00020140
	CmdGetWiFiCfg    uint32 = 0x00020141
	CmdSetWiFiCfg    uint32 = 0x00020142
	CmdGetWiFiStatus uint32 = 0x00020145

	CmdGetRTSPCfg uint32 = 0x00020C02
	CmdSetRTSPCfg uint32 = 0x00020C03

	CmdMakeKeyFrameMain uint32 = 0x00090100
	CmdMakeKeyFrameSub  uint32 = 0x00090101

	CmdRealPlayMain      uint32 = 0x00030000
	CmdRealPlaySub       uint32 = 0x00130000
	CmdRealPlayMulti     uint32 = 0x00111273
	CmdRealPlayRTP       uint32 = 0x0003000c
	CmdRealPlayHeartbeat uint32 = 0x00030006
)

// Sentinel errors returned by Client operations.
var (
	ErrDialUnreachable             = errors.New("hik8000: connection unreachable")
	ErrAuthFailed                  = errors.New("hik8000: authentication failed")
	ErrUserLocked                  = errors.New("hik8000: user account locked")
	ErrNoPermission                = errors.New("hik8000: insufficient privilege or operation not permitted")
	ErrUnsupported                 = errors.New("hik8000: command or feature unsupported")
	ErrSessionExpired              = errors.New("hik8000: session expired or user does not exist")
	ErrChannelError                = errors.New("hik8000: invalid channel number")
	ErrNoDisk                      = errors.New("hik8000: no disk or SD card")
	ErrOverMaxLink                 = errors.New("hik8000: max client links exceeded")
	ErrClientClosed                = errors.New("hik8000: client is closed")
	ErrEncryptedStream             = errors.New("hik8000: stream is AES encrypted and no decryption key was provided")
	ErrConnectionDroppedAfterWrite = errors.New("hik8000: connection dropped after write")
)

// StatusError captures a non-OK device response status code from Port 8000/8443.
type StatusError struct {
	Command   uint32
	Status    uint32
	RawStatus uint32
	SubErr1   uint32
	SubErr2   uint32
	SDKCode   int
	Message   string
}

func (e *StatusError) Error() string {
	if e.SubErr1 != 0 || e.SubErr2 != 0 {
		return fmt.Sprintf("hik8000: cmd 0x%x failed: status=%d (raw=0x%08x sdk=%d sub=0x%x/0x%x): %s",
			e.Command, e.Status, e.RawStatus, e.SDKCode, e.SubErr1, e.SubErr2, e.Message)
	}
	return fmt.Sprintf("hik8000: cmd 0x%x failed: status=%d (sdk=%d): %s",
		e.Command, e.Status, e.SDKCode, e.Message)
}

func (e *StatusError) Unwrap() error {
	switch e.Status {
	case 3, 152:
		return ErrAuthFailed
	case 153:
		return ErrUserLocked
	case 4, 5:
		return ErrNoPermission
	case 7:
		return ErrChannelError
	case 12:
		return ErrNoDisk
	case 13:
		return ErrUnsupported
	case 18:
		return ErrOverMaxLink
	case 30, 154:
		return ErrSessionExpired
	default:
		return nil
	}
}

func wireStatusInfo(status uint32) (sdkCode int, msg string) {
	switch status {
	case 1:
		return 0, "OK"
	case 3:
		return 1, "NET_DVR_PASSWORD_ERROR"
	case 4:
		return 2, "NET_DVR_NOENOUGHPRI"
	case 5:
		return 13, "NET_DVR_OPERNOPERMIT"
	case 6:
		return 6, "NET_DVR_VERSIONNOMATCH"
	case 7:
		return 4, "NET_DVR_CHANNEL_ERROR"
	case 11:
		return 20, "NET_DVR_ERRORDISKNUM"
	case 12:
		return 19, "NET_DVR_NODISK"
	case 13:
		return 23, "NET_DVR_NOSUPPORT"
	case 14:
		return 11, "NET_DVR_NETWORK_ERRORDATA"
	case 16:
		return 22, "NET_DVR_DISK_ERROR"
	case 17:
		return 14, "NET_DVR_COMMANDTIMEOUT"
	case 18:
		return 5, "NET_DVR_OVER_MAXLINK"
	case 30:
		return 47, "NET_DVR_USERNOTEXIST"
	case 152:
		return 152, "USERNAME_NOT_EXIST"
	case 153:
		return 153, "USER_LOCKED"
	case 154:
		return 154, "INVALID_USERID"
	case 155:
		return 155, "LOW_LOGIN_VERSION"
	default:
		if status >= 150 && status <= 198 {
			return int(status), fmt.Sprintf("SDK_ERR_%d", status)
		}
		return int(status), fmt.Sprintf("WIRE_STATUS_%d", status)
	}
}

func newStatusError(cmd uint32, rf respFrame) *StatusError {
	code, msg := wireStatusInfo(rf.Status)
	return &StatusError{
		Command:   cmd,
		Status:    rf.Status,
		RawStatus: rf.RawStatus,
		SubErr1:   rf.SubErr1,
		SubErr2:   rf.SubErr2,
		SDKCode:   code,
		Message:   msg,
	}
}

// DialFunc dials a TCP or SDK-over-TLS connection. Exposed via Options.DialFunc
// for deterministic unit tests and custom transport injection (e.g. tunnels).
type DialFunc func(ctx context.Context, addr string, useTLS bool) (net.Conn, error)

// WrapDialContext adapts a standard TCP DialContext function (such as an outbound
// proxy dialer) into a hik8000.DialFunc, layering TLS with HandshakeContext when
// useTLS is true.
func WrapDialContext(dialFn func(ctx context.Context, network, addr string) (net.Conn, error)) DialFunc {
	return func(ctx context.Context, addr string, useTLS bool) (net.Conn, error) {
		rawConn, err := dialFn(ctx, "tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("%w: dial %s (tls=%v): %w", ErrDialUnreachable, addr, useTLS, err)
		}
		if tc, ok := rawConn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		if !useTLS {
			return rawConn, nil
		}
		tlsConn := tls.Client(rawConn, &tls.Config{
			InsecureSkipVerify: true, // #nosec G402 -- Hikvision/EZVIZ cameras use self-signed certificates
			MinVersion:         tls.VersionTLS12,
		})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return nil, fmt.Errorf("%w: dial %s (tls=true): %w", ErrDialUnreachable, addr, err)
		}
		return tlsConn, nil
	}
}

func defaultDialConn(ctx context.Context, addr string, useTLS bool, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return WrapDialContext(proxy.DialContextWithTimeoutFunc(timeout))(ctx, addr, useTLS)
}

// bindContextCancel registers fn to execute when ctx is cancelled and returns a
// cleanup function that unregisters fn — waiting for fn to finish if it already
// started — preventing late deadline mutations from racing with subsequent I/O.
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

func ifVerForDevVer(devVer uint32) byte {
	if devVer < devVerV30 {
		return ifVerLegacy
	}
	return ifVerModern
}

func localIPFromConn(conn net.Conn) net.IP {
	if conn != nil {
		if la := conn.LocalAddr(); la != nil {
			if ta, ok := la.(*net.TCPAddr); ok && len(ta.IP) > 0 {
				if v4 := ta.IP.To4(); v4 != nil {
					return v4
				}
				if v6 := ta.IP.To16(); v6 != nil {
					return v6
				}
			}
		}
	}
	return net.IPv4(127, 0, 0, 1).To4()
}

// packLoginHeader encodes the 36-byte IPv4 (or 52-byte IPv6) login request
// header per libHCCore.so FUN_00143108.
func packLoginHeader(cmd, devVer uint32, payloadLen int, clientIP net.IP, mac [6]byte, loginFlags byte) []byte {
	v4 := clientIP.To4()
	if v4 != nil {
		hdr := make([]byte, 36)
		binary.BigEndian.PutUint32(hdr[0x00:0x04], uint32(36+payloadLen))
		hdr[0x04] = ifVerForDevVer(devVer)
		hdr[0x05] = 0 // IPv4
		binary.BigEndian.PutUint32(hdr[0x0C:0x10], cmd)
		binary.BigEndian.PutUint32(hdr[0x10:0x14], sdkVersion)
		hdr[0x17] = 0x01
		copy(hdr[0x18:0x1C], v4)
		copy(hdr[0x1C:0x22], mac[:])
		hdr[0x22] = loginFlags
		return hdr
	}
	v6 := clientIP.To16()
	if v6 == nil {
		v6 = net.IPv6loopback
	}
	hdr := make([]byte, 52)
	binary.BigEndian.PutUint32(hdr[0x00:0x04], uint32(52+payloadLen))
	hdr[0x04] = ifVerForDevVer(devVer)
	hdr[0x05] = 1 // IPv6
	binary.BigEndian.PutUint32(hdr[0x0C:0x10], cmd)
	binary.BigEndian.PutUint32(hdr[0x10:0x14], sdkVersion)
	hdr[0x17] = 0x01
	copy(hdr[0x1C:0x22], mac[:])
	hdr[0x22] = loginFlags
	copy(hdr[0x24:0x34], v6)
	return hdr
}

// packStdHeader encodes the 32-byte IPv4 (or 48-byte IPv6) post-login command
// request header per libHCCore.so FUN_00143616.
func packStdHeader(cmd, devVer uint32, headerPayloadLen int, userID, checkSum uint32, clientIP net.IP, mac [6]byte, encrypted bool, seqTag *uint16) []byte {
	var flag2 byte
	if encrypted {
		flag2 |= 0x01
	}
	if seqTag != nil {
		flag2 |= 0x02
	}
	v4 := clientIP.To4()
	if v4 != nil {
		hdr := make([]byte, 32)
		binary.BigEndian.PutUint32(hdr[0x00:0x04], uint32(32+headerPayloadLen))
		hdr[0x04] = ifVerForDevVer(devVer)
		hdr[0x05] = 0 // IPv4
		hdr[0x07] = flag2
		binary.BigEndian.PutUint32(hdr[0x08:0x0C], checkSum)
		binary.BigEndian.PutUint32(hdr[0x0C:0x10], cmd)
		copy(hdr[0x10:0x14], v4)
		binary.BigEndian.PutUint32(hdr[0x14:0x18], userID)
		copy(hdr[0x18:0x1E], mac[:])
		if seqTag != nil {
			binary.BigEndian.PutUint16(hdr[0x1E:0x20], *seqTag)
		}
		return hdr
	}
	v6 := clientIP.To16()
	if v6 == nil {
		v6 = net.IPv6loopback
	}
	hdr := make([]byte, 48)
	binary.BigEndian.PutUint32(hdr[0x00:0x04], uint32(48+headerPayloadLen))
	hdr[0x04] = ifVerForDevVer(devVer)
	hdr[0x05] = 1 // IPv6
	hdr[0x07] = flag2
	binary.BigEndian.PutUint32(hdr[0x08:0x0C], checkSum)
	binary.BigEndian.PutUint32(hdr[0x0C:0x10], cmd)
	binary.BigEndian.PutUint32(hdr[0x14:0x18], userID)
	copy(hdr[0x18:0x1E], mac[:])
	if seqTag != nil {
		binary.BigEndian.PutUint16(hdr[0x1E:0x20], *seqTag)
	}
	copy(hdr[0x20:0x30], v6)
	return hdr
}

type respFrame struct {
	Length    uint32
	CheckSum  uint32
	RawStatus uint32
	Status    uint32
	Flags     uint32
	ExtLen    uint32
	SubErr1   uint32
	SubErr2   uint32
	Payload   []byte
}

// readRespFrame reads a 16-byte response header (+ optional extended header
// when bit 31 of dwStatusRaw is set and != 0xFFFFFFFF) plus payload from conn.
// Matches libHCCore.so PRO_RecvProData_NewMemory & PRO_AnalyzeHeaderV60.
func readRespFrame(ctx context.Context, conn net.Conn, deadline time.Time, maxPayload int) (respFrame, error) {
	if maxPayload <= 0 {
		maxPayload = maxRespBytes
	}
	if !deadline.IsZero() {
		_ = conn.SetReadDeadline(deadline)
	}
	stopCancel := bindContextCancel(ctx, func() {
		_ = conn.SetReadDeadline(time.Now())
	})
	defer func() {
		stopCancel()
		_ = conn.SetReadDeadline(time.Time{})
	}()

	var base [16]byte
	if _, err := io.ReadFull(conn, base[:]); err != nil {
		if ctx != nil && ctx.Err() != nil {
			return respFrame{}, ctx.Err()
		}
		return respFrame{}, fmt.Errorf("read response header: %w", err)
	}

	rf := respFrame{
		Length:    binary.BigEndian.Uint32(base[0x00:0x04]),
		CheckSum:  binary.BigEndian.Uint32(base[0x04:0x08]),
		RawStatus: binary.BigEndian.Uint32(base[0x08:0x0C]),
		Flags:     binary.BigEndian.Uint32(base[0x0C:0x10]),
	}
	if rf.RawStatus == 0xFFFFFFFF {
		rf.Status = 0xFFFFFFFF
	} else {
		rf.Status = rf.RawStatus & 0x7FFFFFFF
	}

	if int32(rf.RawStatus) < 0 && rf.RawStatus != 0xFFFFFFFF {
		var extLenBuf [1]byte
		if _, err := io.ReadFull(conn, extLenBuf[:]); err != nil {
			if ctx != nil && ctx.Err() != nil {
				return respFrame{}, ctx.Err()
			}
			return respFrame{}, fmt.Errorf("read ext header len: %w", err)
		}
		extLen := int(extLenBuf[0])
		if extLen < 1 {
			return respFrame{}, fmt.Errorf("invalid ext header length %d", extLen)
		}
		ext := make([]byte, extLen)
		ext[0] = extLenBuf[0]
		if extLen > 1 {
			if _, err := io.ReadFull(conn, ext[1:]); err != nil {
				if ctx != nil && ctx.Err() != nil {
					return respFrame{}, ctx.Err()
				}
				return respFrame{}, fmt.Errorf("read ext header body (%dB): %w", extLen-1, err)
			}
		}
		rf.ExtLen = uint32(extLen)
		if extLen >= 8 {
			rf.SubErr1 = binary.BigEndian.Uint32(ext[4:8])
		}
		if extLen >= 12 {
			rf.SubErr2 = binary.BigEndian.Uint32(ext[8:12])
		}
	}

	headerTotal := uint32(16) + rf.ExtLen
	if rf.Length < headerTotal {
		return respFrame{}, fmt.Errorf("invalid response length %d < header %d", rf.Length, headerTotal)
	}
	payloadLen := int(rf.Length - headerTotal)
	if payloadLen > maxPayload {
		return respFrame{}, fmt.Errorf("response payload %d exceeds cap %d", payloadLen, maxPayload)
	}
	if payloadLen > 0 {
		rf.Payload = make([]byte, payloadLen)
		if _, err := io.ReadFull(conn, rf.Payload); err != nil {
			if ctx != nil && ctx.Err() != nil {
				return respFrame{}, ctx.Err()
			}
			return respFrame{}, fmt.Errorf("read response payload (%dB): %w", payloadLen, err)
		}
	}
	return rf, nil
}

func writeAllContext(ctx context.Context, conn net.Conn, data []byte, deadline time.Time) error {
	if !deadline.IsZero() {
		_ = conn.SetWriteDeadline(deadline)
	}
	stopCancel := bindContextCancel(ctx, func() {
		_ = conn.SetWriteDeadline(time.Now())
	})
	defer func() {
		stopCancel()
		_ = conn.SetWriteDeadline(time.Time{})
	}()
	for len(data) > 0 {
		n, err := conn.Write(data)
		if err != nil {
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		data = data[n:]
	}
	return nil
}

type cmdOptions struct {
	forceEncrypt bool
	maxPayload   int
}

func (c *Client) effectiveDeadline(ctx context.Context) time.Time {
	timeout := c.timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	dl := time.Now().Add(timeout)
	if ctx != nil {
		if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
			dl = cdl
		}
	}
	return dl
}

func (c *Client) dialAddr(ctx context.Context, port int, useTLS bool) (net.Conn, error) {
	addr := net.JoinHostPort(c.host, strconv.Itoa(port))
	if c.dialFn != nil {
		conn, err := c.dialFn(ctx, addr, useTLS)
		if err != nil {
			if errors.Is(err, ErrDialUnreachable) {
				return nil, err
			}
			return nil, fmt.Errorf("%w: dial %s (tls=%v): %w", ErrDialUnreachable, addr, useTLS, err)
		}
		return conn, nil
	}
	return defaultDialConn(ctx, addr, useTLS, c.timeout)
}

type sessionSnapshot struct {
	userID        uint32
	userIndexSeed uint32
	devVer        uint32
	devTimeTick   uint32
	mac           [6]byte
	sessionKey    [16]byte
	msgEncrypt    bool
	port          int
	useTLS        bool
}

func (c *Client) snapshotSession() (sessionSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return sessionSnapshot{}, ErrClientClosed
	}
	elapsed := time.Since(c.loginTime)
	var tick uint32
	if c.msTick {
		tick = c.step1Tick + uint32(elapsed.Milliseconds())
	} else {
		tick = c.step1Tick + uint32(elapsed/time.Second)
	}
	return sessionSnapshot{
		userID:        c.userID,
		userIndexSeed: c.userIndexSeed,
		devVer:        c.devVer,
		devTimeTick:   tick,
		mac:           c.mac,
		sessionKey:    c.sessionKey,
		msgEncrypt:    c.msgEncrypt,
		port:          c.port,
		useTLS:        c.useTLS,
	}, nil
}

// buildStdFrame packs a post-login command frame (header + wire payload) using
// the current session snapshot, handling AES-128-ECB message encryption and
// SET_TIMECFG's logical header length quirk.
func buildStdFrame(snap sessionSnapshot, cmd uint32, payload []byte, clientIP net.IP, forceEncrypt bool) []byte {
	encryptReq := snap.msgEncrypt && forceEncrypt && len(payload) > 0
	wirePayload := payload
	hdrPayloadLen := len(payload)
	if encryptReq {
		wirePayload = encryptMessageECB(payload, snap.sessionKey)
		hdrPayloadLen = len(wirePayload)
	}
	// Quirk per FUN_0015386c line 84: SET_TIMECFG (0x20501) sets header
	// logical payload length to 0x18 even when encrypted-padded.
	if cmd == CmdSetTime {
		hdrPayloadLen = 0x18
	}
	cs := computeCheckSum(snap.userID, snap.userIndexSeed, cmd, snap.devTimeTick, snap.mac, snap.sessionKey)
	hdr := packStdHeader(cmd, snap.devVer, hdrPayloadLen, snap.userID, cs, clientIP, snap.mac, encryptReq, nil)
	frame := make([]byte, len(hdr)+len(wirePayload))
	copy(frame, hdr)
	copy(frame[len(hdr):], wirePayload)
	return frame
}

// doCommand executes one short-link post-login binary command: opens a fresh
// TCP/TLS socket, sends one framed request, reads one framed response, decrypts
// the response payload if dwFlags bit 24 (0x01000000) is set, and closes the
// socket. Never logs credentials, keys, or raw auth payloads.
func (c *Client) doCommand(ctx context.Context, cmd uint32, payload []byte, opts cmdOptions) (respFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return respFrame{}, err
	}
	snap, err := c.snapshotSession()
	if err != nil {
		return respFrame{}, err
	}

	dl := c.effectiveDeadline(ctx)
	dialCtx, dialCancel := context.WithDeadline(ctx, dl)
	conn, err := c.dialAddr(dialCtx, snap.port, snap.useTLS)
	dialCancel()
	if err != nil {
		return respFrame{}, err
	}
	defer func() { _ = conn.Close() }()

	frame := buildStdFrame(snap, cmd, payload, localIPFromConn(conn), opts.forceEncrypt)
	if err := writeAllContext(ctx, conn, frame, dl); err != nil {
		return respFrame{}, fmt.Errorf("hik8000: write cmd 0x%x: %w", cmd, err)
	}

	rf, err := readRespFrame(ctx, conn, dl, opts.maxPayload)
	if err != nil {
		if ctx.Err() == nil && isSocketDropErr(err) {
			return respFrame{}, fmt.Errorf("hik8000: read cmd 0x%x: %w: %w", cmd, ErrConnectionDroppedAfterWrite, err)
		}
		return respFrame{}, fmt.Errorf("hik8000: read cmd 0x%x: %w", cmd, err)
	}

	if (rf.Flags&0x01000000) != 0 && len(rf.Payload) > 0 {
		decryptMessageECBInPlace(rf.Payload, snap.sessionKey)
	}

	if rf.Status != 1 {
		return rf, newStatusError(cmd, rf)
	}
	return rf, nil
}

func isSocketDropErr(err error) bool {
	return errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE)
}
