package hik8000

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	loginFlagsBase    byte = 0x01 | 0x02 | 0x20 | 0x40 // 0x63
	loginFlagsRSA1024 byte = loginFlagsBase | 0x04     // 0x67
	loginFlagsRSA2048 byte = loginFlagsRSA1024 | 0x08  // 0x6F
)

// Options configures a Hikvision/EZVIZ Port 8000 / TLS 8443 client connection.
type Options struct {
	Host      string
	Port      int           // Plain TCP port (defaults to 8000)
	TLSPort   int           // SDK-over-TLS port (defaults to 8443)
	UseTLS    bool          // Force SDK-over-TLS on TLSPort (or Port if TLSPort == 0)
	AutoTLS   bool          // Try plain TCP first, fall back to SDK-over-TLS on transport/handshake failure (never on auth error)
	Username  string        // Device username (e.g. "admin")
	Password  string        // Device password (never logged)
	Timeout   time.Duration // Per-operation dial/read/write timeout (defaults to 8s)
	ClientMAC *[6]byte      // Optional deterministic 6-byte client MAC (defaults to local NIC MAC or synthetic MAC)
	DialFunc  DialFunc      // Optional custom dialer (for tests or tunnels)
}

// DeviceInfo holds parsed metadata from the Login Success reply (NET_DVR_DEVICEINFO_V30/V40).
type DeviceInfo struct {
	UserID               uint32
	SerialNumber         string
	DevType              uint16
	AnalogChanNum        uint8
	StartChan            uint8
	IPChanNum            uint16
	StartDChan           uint8
	AudioChanNum         uint8
	DiskNum              uint8
	AlarmInNum           uint8
	AlarmOutNum          uint8
	ZeroChanNum          uint8
	ProtoFlags           uint8
	StreamPacketFlags    uint8 // Wire 0x4A (or 0x3A & 0x0F when 0xF1..0xFE): selects RealPlay packet type
	Support              uint8
	Support1             uint8
	Support2             uint8
	Support3             uint8
	Support4             uint8
	Support5             uint8
	Support6             uint8
	Support7             uint8    // Wire 0x50: bit 0x80 = AES-128-ECB message encryption
	SupportExt0          uint8    // Wire 0x5C: bit 0x01 = millisecond-granularity tick checksum
	SupportExt           [32]byte // Wire 0x5C..0x7B: Core_GetDevSupportFromArr(0..31); [8]&0x80 = FormatDisk_V50
	SupportStreamEncrypt uint8    // Wire 0x56
	MaxSegmentLenKB      uint16
	DevVersion           uint32 // From Step 2 reply header dwFlags
	RawReply             []byte // Raw login success payload (device info only, zero credentials)
}

// DefaultChannel returns the first usable 1-based channel number advertised by the device.
func (d DeviceInfo) DefaultChannel() int {
	if d.AnalogChanNum > 0 && d.StartChan > 0 {
		return int(d.StartChan)
	}
	if d.IPChanNum > 0 && d.StartDChan > 0 {
		return int(d.StartDChan)
	}
	if d.StartChan > 0 {
		return int(d.StartChan)
	}
	return 1
}

// LoginInfo records non-secret diagnostic details negotiated during Login.
type LoginInfo struct {
	UsedTLS         bool
	Port            int
	Step1RawStatus  uint32
	Step1Status     uint32
	RSABits         int
	Salted          bool
	SHA256Mode      bool
	ChallengeLen    int
	Step1Tick       uint32
	Step2CheckSum   uint32
	UserIndexSeed   uint32
	UserIndexActive bool
	UserIndexMatch  bool
	MSTick          bool
	MsgEncrypt      bool
}

// Client is an authenticated Hikvision/EZVIZ Port 8000 / TLS 8443 session.
// Post-login commands use short-lived TCP/TLS sockets (matching HCNetSDK's
// short-link architecture); RealPlay opens a dedicated persistent stream socket.
// Client is safe for concurrent use.
type Client struct {
	host    string
	port    int
	useTLS  bool
	timeout time.Duration
	dialFn  DialFunc

	mu            sync.Mutex
	closed        bool
	userID        uint32
	userIndexSeed uint32
	devVer        uint32
	step1Tick     uint32
	loginTime     time.Time
	msTick        bool
	msgEncrypt    bool
	mac           [6]byte
	sessionKey    [16]byte
	devInfo       DeviceInfo
	loginInfo     LoginInfo
}

// Dial connects to a Hikvision/EZVIZ camera and performs the 2-step RSA +
// Salted-SHA256 + HMAC login handshake.
func Dial(ctx context.Context, opts Options) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(opts.Host) == "" {
		return nil, fmt.Errorf("hik8000: host is required")
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}

	plainPort := opts.Port
	if plainPort <= 0 {
		plainPort = DefaultPort
	}
	tlsPort := opts.TLSPort
	if tlsPort <= 0 {
		if opts.UseTLS && opts.Port > 0 {
			tlsPort = opts.Port
		} else {
			tlsPort = DefaultTLSPort
		}
	}

	if opts.UseTLS {
		return dialAndLogin(ctx, opts, tlsPort, true)
	}

	if !opts.AutoTLS {
		return dialAndLogin(ctx, opts, plainPort, false)
	}

	// AutoTLS: try plain TCP first; fall back to SDK-over-TLS only if the
	// failure is NOT a credential/lockout error or caller cancellation.
	c, err := dialAndLogin(ctx, opts, plainPort, false)
	if err == nil {
		return c, nil
	}
	if ctx.Err() != nil || errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrUserLocked) {
		return nil, err
	}
	cTLS, tlsErr := dialAndLogin(ctx, opts, tlsPort, true)
	if tlsErr == nil {
		return cTLS, nil
	}
	return nil, fmt.Errorf("hik8000: login failed on TCP :%d (%v) and TLS :%d (%w)", plainPort, err, tlsPort, tlsErr)
}

func dialAndLogin(ctx context.Context, opts Options, port int, useTLS bool) (*Client, error) {
	mac := selectClientMAC(opts.ClientMAC)

	c := &Client{
		host:    opts.Host,
		port:    port,
		useTLS:  useTLS,
		timeout: opts.Timeout,
		dialFn:  opts.DialFunc,
		mac:     mac,
	}

	dl := c.effectiveDeadline(ctx)
	dialCtx, dialCancel := context.WithDeadline(ctx, dl)
	conn, err := c.dialAddr(dialCtx, port, useTLS)
	dialCancel()
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	clientIP := localIPFromConn(conn)

	// Step 1: Generate ephemeral RSA-1024 keypair and send PKCS#1 DER public key.
	rsaBits := 1024
	privKey, err := rsa.GenerateKey(rand.Reader, rsaBits)
	if err != nil {
		return nil, fmt.Errorf("hik8000: generate RSA-1024 key: %w", err)
	}
	pubDER := x509.MarshalPKCS1PublicKey(&privKey.PublicKey)

	devVer := devVerStep1
	loginFlags := loginFlagsRSA1024
	step1Payload := buildLoginStep1Payload(opts.Username, pubDER, false)
	step1Frame := append(packLoginHeader(CmdLogin, devVer, len(step1Payload), clientIP, mac, loginFlags), step1Payload...)

	if err := writeAllContext(ctx, conn, step1Frame, dl); err != nil {
		return nil, fmt.Errorf("hik8000: login step1 write: %w", err)
	}
	step1Resp, err := readRespFrame(ctx, conn, dl, 64<<10)
	if err != nil {
		return nil, fmt.Errorf("hik8000: login step1 read: %w", err)
	}

	// Case A: Device demands RSA-2048 (dwStatus == 0x514 and payload[0]&0x02 != 0).
	if step1Resp.Status == 0x514 {
		if len(step1Resp.Payload) == 0 || (step1Resp.Payload[0]&0x02) == 0 {
			return nil, newStatusError(CmdLogin, step1Resp)
		}
		rsaBits = 2048
		privKey, err = rsa.GenerateKey(rand.Reader, rsaBits)
		if err != nil {
			return nil, fmt.Errorf("hik8000: generate RSA-2048 key: %w", err)
		}
		pubDER2048 := x509.MarshalPKCS1PublicKey(&privKey.PublicKey)
		loginFlags = loginFlagsRSA2048
		retryPayload := buildLoginStep1Payload(opts.Username, pubDER2048, true)
		retryFrame := append(packLoginHeader(CmdLogin, devVer, len(retryPayload), clientIP, mac, loginFlags), retryPayload...)

		if err := writeAllContext(ctx, conn, retryFrame, dl); err != nil {
			return nil, fmt.Errorf("hik8000: login step1 RSA-2048 retry write: %w", err)
		}
		step1Resp, err = readRespFrame(ctx, conn, dl, 64<<10)
		if err != nil {
			return nil, fmt.Errorf("hik8000: login step1 RSA-2048 retry read: %w", err)
		}
	}

	// Case B: Parse top byte flags (bit 24 = salted SHA-256, bit 25 = HMAC-SHA256)
	// per libHCCore.so FUN_001c4b1e.
	topByte := uint8(step1Resp.Status >> 24)
	salted := (topByte & 0x01) != 0
	sha256Mode := ((topByte & 0x02) != 0) && (topByte != 0x63)

	if !salted && topByte != 0 {
		return nil, fmt.Errorf("hik8000: login step1 unexpected status 0x%08x (topByte=0x%02x)", step1Resp.RawStatus, topByte)
	}

	effectiveStatus := step1Resp.Status
	challengeBlob := step1Resp.Payload
	var salt64 []byte
	if salted {
		effectiveStatus = step1Resp.Status & 0x00FFFFFF
		if len(step1Resp.Payload) < 64 {
			return nil, fmt.Errorf("hik8000: login step1 salted reply too short (%dB < 64B)", len(step1Resp.Payload))
		}
		salt64 = step1Resp.Payload[len(step1Resp.Payload)-64:]
		challengeBlob = step1Resp.Payload[:len(step1Resp.Payload)-64]
	}

	var challenge []byte
	switch effectiveStatus {
	case 99: // 0x63: RSA PKCS#1 v1.5 encrypted challenge
		challenge, err = rsa.DecryptPKCS1v15(rand.Reader, privKey, challengeBlob)
		if err != nil {
			return nil, fmt.Errorf("hik8000: login step1 RSA decrypt challenge failed: %w", err)
		}
	case 100: // 0x64: Base64 challenge
		clean := strings.TrimRight(string(challengeBlob), "\x00")
		challenge, err = base64.StdEncoding.DecodeString(clean)
		if err != nil {
			return nil, fmt.Errorf("hik8000: login step1 base64 decode challenge failed: %w", err)
		}
		devVer = devVerV30
	default:
		errResp := step1Resp
		errResp.Status = effectiveStatus
		return nil, newStatusError(CmdLogin, errResp)
	}

	step1Tick := step1Resp.CheckSum
	loginTime := time.Now()

	// Challenge key for HMAC is C-string strlen(challenge) (stop at first NUL).
	challengeKey := trimAtNUL(challenge)
	if len(challengeKey) == 0 {
		return nil, fmt.Errorf("hik8000: login step1 empty challenge")
	}

	// Step 2: Compute auth tokens and send on the SAME socket.
	step2Payload := buildLoginStep2Payload(opts.Username, opts.Password, challengeKey, salt64, salted, sha256Mode)
	step2Frame := append(packLoginHeader(CmdLogin, devVer, len(step2Payload), clientIP, mac, loginFlags), step2Payload...)

	if err := writeAllContext(ctx, conn, step2Frame, dl); err != nil {
		return nil, fmt.Errorf("hik8000: login step2 write: %w", err)
	}
	step2Resp, err := readRespFrame(ctx, conn, dl, 64<<10)
	if err != nil {
		return nil, fmt.Errorf("hik8000: login step2 read: %w", err)
	}
	if step2Resp.Status != 1 {
		return nil, newStatusError(CmdLogin, step2Resp)
	}

	info, err := parseDeviceInfo(step2Resp.Payload, step2Resp.Flags)
	if err != nil {
		return nil, fmt.Errorf("hik8000: parse login device info: %w", err)
	}

	// Derive 16-byte session AES key from challenge (zero-padded if < 16B).
	sessionKey := defaultCheckSumKey
	if len(challengeKey) > 0 {
		sessionKey = [16]byte{}
		copy(sessionKey[:], challengeKey)
	}

	// Handle bySupport4 & 0x40 userIndexSeed verification (ENCRYPT_UserIndexDecrypt).
	var userIndexSeed uint32
	userIndexActive := (info.Support4 & 0x40) != 0
	userIndexMatch := false
	if userIndexActive {
		expected := expectedUserIndex(step1Tick, mac)
		if info.UserID == expected {
			userIndexSeed = step2Resp.CheckSum
			userIndexMatch = true
		}
	}

	// Post-login devVer comes from Step 2 reply header dwFlags (dwDevVersion).
	postDevVer := devVer
	if step2Resp.Flags != 0 {
		postDevVer = step2Resp.Flags
	}

	// Check millisecond tick (wire offset 0x5C bit 0 per FUN_001c4c9c + FUN_001ba28e + FUN_001ba3e4)
	// and post-login message encryption (bySupport7 wire offset 0x50 bit 7).
	msTick := (info.SupportExt0 & 0x01) != 0
	msgEncrypt := (info.Support7 & 0x80) != 0

	c.userID = info.UserID
	c.userIndexSeed = userIndexSeed
	c.devVer = postDevVer
	c.step1Tick = step1Tick
	c.loginTime = loginTime
	c.msTick = msTick
	c.msgEncrypt = msgEncrypt
	c.sessionKey = sessionKey
	c.devInfo = info
	c.loginInfo = LoginInfo{
		UsedTLS:         useTLS,
		Port:            port,
		Step1RawStatus:  step1Resp.RawStatus,
		Step1Status:     effectiveStatus,
		RSABits:         rsaBits,
		Salted:          salted,
		SHA256Mode:      sha256Mode,
		ChallengeLen:    len(challengeKey),
		Step1Tick:       step1Tick,
		Step2CheckSum:   step2Resp.CheckSum,
		UserIndexSeed:   userIndexSeed,
		UserIndexActive: userIndexActive,
		UserIndexMatch:  userIndexMatch,
		MSTick:          msTick,
		MsgEncrypt:      msgEncrypt,
	}

	return c, nil
}

func buildLoginStep1Payload(username string, pubDER []byte, rsa2048 bool) []byte {
	var payload []byte
	if rsa2048 {
		payload = make([]byte, 0x34+len(pubDER))
		binary.BigEndian.PutUint32(payload[0x30:0x34], 2)
		copy(payload[0x34:], pubDER)
	} else {
		payload = make([]byte, 0x30+len(pubDER))
		copy(payload[0x30:], pubDER)
	}
	u := truncateBytes([]byte(username), 32)
	copy(payload[0x00:0x20], u)
	return payload
}

func buildLoginStep2Payload(username, password string, challengeKey, salt64 []byte, salted, sha256Mode bool) []byte {
	userBytes := truncateBytes([]byte(username), 32)
	var pwInput []byte
	if salted {
		h := sha256.New()
		h.Write([]byte(username))
		h.Write(salt64)
		h.Write([]byte(password))
		pwInput = []byte(hex.EncodeToString(h.Sum(nil)))
	} else {
		pwInput = truncateBytes([]byte(password), 32)
	}

	if sha256Mode {
		out := make([]byte, 64)
		hu := hmac.New(sha256.New, challengeKey)
		hu.Write(userBytes)
		copy(out[0:32], hu.Sum(nil))

		hp := hmac.New(sha256.New, challengeKey)
		hp.Write(pwInput)
		copy(out[32:64], hp.Sum(nil))
		return out
	}

	out := make([]byte, 48)
	hu := hmac.New(md5.New, challengeKey)
	hu.Write(userBytes)
	copy(out[0:16], hu.Sum(nil))

	hp := hmac.New(md5.New, challengeKey)
	hp.Write(pwInput)
	copy(out[32:48], hp.Sum(nil))
	return out
}

func expectedUserIndex(step1Tick uint32, mac [6]byte) uint32 {
	sum := uint32(mac[0]&0xf0) +
		uint32(mac[1]&0x01) +
		uint32(mac[2]&0xf2) +
		uint32(mac[3]&0x03) +
		uint32(mac[4]&0xf4) +
		uint32(mac[5]&0x05)
	return step1Tick + 5*sum
}

func parseDeviceInfo(payload []byte, devVer uint32) (DeviceInfo, error) {
	if len(payload) < 0x34 {
		return DeviceInfo{}, fmt.Errorf("login reply payload too short (%dB < 52B)", len(payload))
	}
	raw := make([]byte, len(payload))
	copy(raw, payload)

	var buf [0xFC]byte
	copy(buf[:], payload)

	info := DeviceInfo{
		UserID:       binary.BigEndian.Uint32(buf[0x00:0x04]),
		SerialNumber: string(trimAtNUL(buf[0x04:0x34])),
		DevVersion:   devVer,
		RawReply:     raw,
	}

	byDVRType := buf[0x34]
	info.DevType = uint16(byDVRType)
	info.AnalogChanNum = buf[0x35]
	info.StartChan = buf[0x36]
	info.AlarmInNum = buf[0x37]
	info.AlarmOutNum = buf[0x38]
	info.DiskNum = buf[0x39]

	if len(payload) >= 0x3B {
		info.ProtoFlags = buf[0x3A]
	}
	if len(payload) >= 0x3D {
		info.AudioChanNum = buf[0x3B]
		lowIP := uint16(buf[0x3C])
		info.ZeroChanNum = buf[0x3E]
		info.Support = buf[0x3F]
		info.Support1 = buf[0x40]
		info.Support2 = buf[0x41]
		if byDVRType == 0 && len(payload) >= 0x44 {
			info.DevType = binary.BigEndian.Uint16(buf[0x42:0x44])
		}
		info.Support3 = buf[0x44]
		info.StartDChan = buf[0x46]
		highIP := uint16(buf[0x48])
		info.IPChanNum = lowIP + (highIP << 8)
		if info.StartDChan == 0 && info.IPChanNum > 0 {
			if info.IPChanNum < 64 {
				info.StartDChan = 33
			} else {
				info.StartDChan = 1
			}
		}
		info.Support4 = buf[0x49]
		info.StreamPacketFlags = buf[0x4A]
		if (info.Support4&0x01) == 0 && info.ProtoFlags > 0xF0 && info.ProtoFlags < 0xFF {
			info.StreamPacketFlags = info.ProtoFlags & 0x0F
		}
		info.Support5 = buf[0x4E]
		info.Support6 = buf[0x4F]
		info.Support7 = buf[0x50]
		if len(payload) >= 0x56 {
			info.MaxSegmentLenKB = binary.BigEndian.Uint16(buf[0x54:0x56])
		}
		if info.MaxSegmentLenKB == 0 {
			info.MaxSegmentLenKB = 256
		}
		info.SupportStreamEncrypt = buf[0x56]
		copy(info.SupportExt[:], buf[0x5C:0x7C])
		info.SupportExt0 = info.SupportExt[0]
	} else {
		info.AudioChanNum = 1
		info.MaxSegmentLenKB = 256
	}

	return info, nil
}

// DeviceInfo returns the device metadata parsed during Login.
func (c *Client) DeviceInfo() DeviceInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	info := c.devInfo
	if len(c.devInfo.RawReply) > 0 {
		info.RawReply = append([]byte(nil), c.devInfo.RawReply...)
	}
	return info
}

// LoginInfo returns non-secret negotiation diagnostics captured during Login.
func (c *Client) LoginInfo() LoginInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loginInfo
}

// KeepAlive sends a Port 8000 session heartbeat (0x10200).
func (c *Client) KeepAlive(ctx context.Context) error {
	_, err := c.doCommand(ctx, CmdKeepAlive, nil, cmdOptions{})
	return err
}

// Logout ends the session on the device (0x10100) and marks the Client closed.
// Safe to call multiple times.
func (c *Client) Logout(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	_, err := c.doCommand(ctx, CmdLogout, nil, cmdOptions{})

	c.mu.Lock()
	c.closed = true
	// Zero session key material on close.
	c.sessionKey = [16]byte{}
	c.mu.Unlock()
	return err
}

// Close logs out cleanly with a bounded 2-second timeout.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return c.Logout(ctx)
}

func selectClientMAC(override *[6]byte) [6]byte {
	if override != nil {
		return *override
	}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			if len(iface.HardwareAddr) >= 6 {
				var m [6]byte
				copy(m[:], iface.HardwareAddr[:6])
				if m != ([6]byte{}) {
					return m
				}
			}
		}
	}
	return [6]byte{0x02, 0x00, 0x48, 0x4b, 0x00, 0x01}
}

func trimAtNUL(b []byte) []byte {
	if idx := bytes.IndexByte(b, 0); idx >= 0 {
		return b[:idx]
	}
	return b
}

func truncateBytes(b []byte, max int) []byte {
	if len(b) > max {
		return b[:max]
	}
	return b
}
