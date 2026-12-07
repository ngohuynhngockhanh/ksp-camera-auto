package tplink

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// Native TP-Link VIGI & Tapo TCP :8800 multipart MPEG-TS live streaming constants.
const (
	// DefaultStreamPort is the native TP-Link Tapo/VIGI multipart TCP stream port.
	DefaultStreamPort = 8800

	// ClientStreamBoundary is the MIME multipart boundary declared by the client
	// on `POST /stream` (wire delimiter: `--` + ClientStreamBoundary).
	ClientStreamBoundary = "--client-stream-boundary--"

	// DeviceStreamBoundary is the default MIME multipart boundary emitted by
	// TP-Link Tapo/VIGI devices on `:8800` responses.
	DeviceStreamBoundary = "--device-stream-boundary--"

	defaultRealPlayTimeout     = 8 * time.Second
	defaultRealPlayReadTimeout = 15 * time.Second
	defaultONVIFSyncTimeout    = 2 * time.Second

	maxRealPlayHTTPHeaders = 64
	maxRealPlayLineBytes   = 8192
	maxRealPlayAuthBody    = 64 << 10
	maxRealPlayPartHeaders = 32
	maxRealPlayPartBody    = 8 << 20 // 8 MiB safety cap per multipart part
	maxMPEGTSPESBytes      = 4 << 20 // 4 MiB safety cap per reassembled PES packet
	maxMPEGTSBufferBytes   = 4 << 20
	mpegTSPacketSize       = 188
	mpegTSSyncByte         = 0x47
)

// ErrSessionClosed is returned when operating on a closed RealPlaySession.
var ErrSessionClosed = errors.New("tplink: realplay session closed")

// RealPlayOptions configures a pure-Go TP-Link VIGI/Tapo native TCP :8800
// multipart realtime stream session (and optional ONVIF SetSynchronizationPoint).
type RealPlayOptions struct {
	Host        string
	Port        int // Control HTTP/HTTPS/ONVIF port (e.g. 443, 80, 2020)
	StreamPort  int // Native multipart TCP stream port (default DefaultStreamPort = 8800)
	RTSPPort    int // RTSP fallback port hint (default DefaultRTSPPort = 554)
	User        string
	Password    string
	IsNVR       bool
	Timeout     time.Duration // Dial + handshake timeout (default 8s)
	ReadTimeout time.Duration // Per-read idle timeout during streaming (default 15s)

	// DialContext optionally supplies a custom TCP dialer (e.g. proxy.RouterDialer).
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)

	// MakeKeyFrameFn optionally hooks MakeKeyFrame (for example, triggering ONVIF
	// SetSynchronizationPoint when provided by a livehub wrapper).
	MakeKeyFrameFn func(ctx context.Context, channel0, stream int) error
}

// DeriveStreamAESKeys derives the standard TP-Link Tapo/VIGI `:8800` AES-128-CBC
// key and IV from the `Key-Exchange: nonce="<nonce>"` header.
//
// Standard TP-Link Tapo/VIGI `:8800` firmware uses the raw 16-byte MD5 digests:
//
//	key = MD5(user + ":" + keyNonce)       (16 raw bytes)
//	iv  = MD5(keyNonce + ":" + hashedPwd)  (16 raw bytes)
//
// where hashedPwd is the exact credential string negotiated in HTTP Digest
// (HashPasswordSHA256 for encrypt_type="3", HashPasswordMD5 for legacy firmware,
// or raw password if raw fallback succeeded).
func DeriveStreamAESKeys(user, keyNonce, hashedPwd string) (key, iv []byte) {
	kSum := md5.Sum([]byte(user + ":" + keyNonce))
	ivSum := md5.Sum([]byte(keyNonce + ":" + hashedPwd))
	key = make([]byte, aes.BlockSize)
	iv = make([]byte, aes.BlockSize)
	copy(key, kSum[:])
	copy(iv, ivSum[:])
	return key, iv
}

func deriveStreamAESKeysHexPrefix(user, keyNonce, hashedPwd string, upper bool) (key, iv []byte) {
	kSum := md5.Sum([]byte(user + ":" + keyNonce))
	ivSum := md5.Sum([]byte(keyNonce + ":" + hashedPwd))
	kHex := hex.EncodeToString(kSum[:])
	ivHex := hex.EncodeToString(ivSum[:])
	if upper {
		kHex = strings.ToUpper(kHex)
		ivHex = strings.ToUpper(ivHex)
	}
	key = make([]byte, aes.BlockSize)
	iv = make([]byte, aes.BlockSize)
	copy(key, kHex[:aes.BlockSize])
	copy(iv, ivHex[:aes.BlockSize])
	return key, iv
}

type aesKeyMode uint8

const (
	aesKeyModeAuto aesKeyMode = iota
	aesKeyModeRaw
	aesKeyModeHexLower
	aesKeyModeHexUpper
)

type streamKeyPair struct {
	mode aesKeyMode
	key  []byte
	iv   []byte
}

// RealPlaySession reads realtime video/audio frames from a TP-Link VIGI/Tapo
// native TCP `:8800` multipart MPEG-TS stream.
//
// ReadFrame is intended to be called sequentially by a single reader goroutine;
// Close and MakeKeyFrame are safe to call concurrently from other goroutines.
type RealPlaySession struct {
	conn        net.Conn
	br          *bufio.Reader
	displayHost string
	channel0    int
	stream      int
	readTimeout time.Duration
	boundary    string
	sessionID   string

	// Guarded by cryptoMu so Close() can safely wipe key material without racing ReadFrame.
	cryptoMu   sync.Mutex
	keyMode    aesKeyMode
	keyPairs   []streamKeyPair
	hasAESKeys bool

	// Multipart & MPEG-TS demux state (owned exclusively by ReadFrame caller).
	boundaryConsumed bool
	demux            *mpegTSDemuxer
	pending          []dahua.MediaFrame
	eofSeen          bool
	sessionStart     time.Time
	directSeq        uint32

	makeKeyFrameFn func(ctx context.Context, channel0, stream int) error
	lifeCtx        context.Context
	lifeCancel     context.CancelFunc

	closed    atomic.Bool
	closeOnce sync.Once
}

// OpenRealPlay dials a TP-Link VIGI or Tapo camera/NVR on TCP `:8800` (or
// opts.StreamPort), negotiates HTTP/1.1 Digest authentication (`encrypt_type="3"`
// SHA-256 pre-hash or legacy MD5 pre-hash with safe fallback), parses optional
// `Key-Exchange` AES-128-CBC parameters, and sends the JSON preview request part
// for 0-based `channel0` and `stream` (0="HD", >0="VGA").
func OpenRealPlay(ctx context.Context, opts RealPlayOptions, channel0, stream int) (*RealPlaySession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("tplink realplay: empty host: %w", ErrInvalidParam)
	}
	streamPort := opts.StreamPort
	if streamPort <= 0 {
		streamPort = DefaultStreamPort
	}
	if streamPort > 65535 {
		return nil, fmt.Errorf("tplink realplay: invalid stream port %d: %w", streamPort, ErrInvalidParam)
	}
	if channel0 < 0 {
		channel0 = 0
	}
	if stream < 0 {
		stream = 0
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultRealPlayTimeout
	}
	readTimeout := opts.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = defaultRealPlayReadTimeout
	}

	user := strings.TrimSpace(opts.User)
	if user == "" {
		user = "admin"
	}

	addr := net.JoinHostPort(host, strconv.Itoa(streamPort))
	dialFn := opts.DialContext
	if dialFn == nil {
		dialFn = proxy.DialContextWithTimeoutFunc(timeout)
	}

	hsDeadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(hsDeadline) {
		hsDeadline = dl
	}

	dialConn := func() (net.Conn, *bufio.Reader, error) {
		rem := time.Until(hsDeadline)
		if rem <= 0 {
			return nil, nil, context.DeadlineExceeded
		}
		dCtx, dCancel := context.WithTimeout(ctx, rem)
		c, err := dialFn(dCtx, "tcp", addr)
		dCancel()
		if err != nil {
			return nil, nil, fmt.Errorf("tplink realplay %s: dial failed: %w", addr, err)
		}
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		_ = c.SetDeadline(hsDeadline)
		return c, bufio.NewReaderSize(c, 64*1024), nil
	}

	conn, br, err := dialConn()
	if err != nil {
		return nil, err
	}

	var connMu sync.Mutex
	curConn := conn
	setCurConn := func(c net.Conn) {
		connMu.Lock()
		curConn = c
		connMu.Unlock()
	}
	closeCurConn := func() {
		connMu.Lock()
		c := curConn
		curConn = nil
		connMu.Unlock()
		if c != nil {
			_ = c.Close()
		}
	}

	stopCancel := bindRealPlayContextCancel(ctx, func() {
		connMu.Lock()
		c := curConn
		connMu.Unlock()
		if c != nil {
			_ = c.SetDeadline(time.Now())
		}
	})

	cleanupOnErr := func() {
		stopCancel()
		closeCurConn()
	}

	// Step 1: Send unauthenticated POST /stream probe with Content-Length: 0.
	probeReq := buildStreamHTTPRequest(addr, "", true)
	if _, err := io.WriteString(conn, probeReq); err != nil {
		cleanupOnErr()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("tplink realplay %s: send probe: %w", addr, err)
	}

	resp, err := readRealPlayHTTPResponse(br)
	if err != nil {
		cleanupOnErr()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("tplink realplay %s: read probe response: %w", addr, err)
	}

	usedHashedPwd := HashPasswordMD5(opts.Password)

	// Step 2: Negotiate 401 HTTP Digest (Gen3 SHA-256 or Legacy MD5 with safe fallback).
	if resp.statusCode == 401 {
		if lockErr := checkAuthBodyLockout(resp); lockErr != nil {
			cleanupOnErr()
			return nil, lockErr
		}
		challenge, ok := parseDigestChallenge(resp.headers["www-authenticate"])
		if !ok {
			cleanupOnErr()
			return nil, fmt.Errorf("tplink realplay %s: HTTP 401 without Digest challenge: %w", addr, ErrAuthFailed)
		}

		candidates := buildDigestCredCandidates(opts.Password, challenge.encryptType)
		authed := false

		for idx, cand := range candidates {
			if ctx.Err() != nil {
				cleanupOnErr()
				return nil, ctx.Err()
			}
			// Reconnect if server asked to close or previous attempt closed the socket.
			if strings.EqualFold(resp.firstHeader("connection"), "close") || conn == nil {
				closeCurConn()
				conn, br, err = dialConn()
				if err != nil {
					cleanupOnErr()
					return nil, err
				}
				setCurConn(conn)
			}

			authHeader, aerr := buildDigestAuthHeader(user, cand, "POST", "/stream", challenge)
			if aerr != nil {
				cleanupOnErr()
				return nil, aerr
			}

			// Authenticated POST /stream omits Content-Length because client preview
			// parts are streamed on the same open TCP socket after 200 OK.
			reqStr := buildStreamHTTPRequest(addr, authHeader, false)
			if _, werr := io.WriteString(conn, reqStr); werr != nil {
				// Server may have closed the TCP socket right after 401 without Connection: close.
				closeCurConn()
				conn, br, err = dialConn()
				if err != nil {
					cleanupOnErr()
					return nil, err
				}
				setCurConn(conn)
				if _, werr2 := io.WriteString(conn, reqStr); werr2 != nil {
					cleanupOnErr()
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					return nil, fmt.Errorf("tplink realplay %s: send auth request: %w", addr, werr2)
				}
			}

			resp, err = readRealPlayHTTPResponse(br)
			if err != nil && idx == 0 && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
				// Same recovery if the server silently dropped keep-alive after 401.
				closeCurConn()
				conn, br, err = dialConn()
				if err != nil {
					cleanupOnErr()
					return nil, err
				}
				setCurConn(conn)
				if _, werr2 := io.WriteString(conn, reqStr); werr2 != nil {
					cleanupOnErr()
					return nil, fmt.Errorf("tplink realplay %s: retry auth write: %w", addr, werr2)
				}
				resp, err = readRealPlayHTTPResponse(br)
			}
			if err != nil {
				cleanupOnErr()
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, fmt.Errorf("tplink realplay %s: read auth response: %w", addr, err)
			}

			if resp.statusCode == 200 {
				usedHashedPwd = cand
				authed = true
				break
			}
			if resp.statusCode == 403 {
				cleanupOnErr()
				return nil, fmt.Errorf("tplink realplay %s: HTTP 403: %w", addr, ErrAuthorityDenied)
			}
			if lockErr := checkAuthBodyLockout(resp); lockErr != nil {
				cleanupOnErr()
				return nil, lockErr
			}
			if resp.statusCode != 401 {
				cleanupOnErr()
				return nil, fmt.Errorf("tplink realplay %s: unexpected HTTP %d %s", addr, resp.statusCode, resp.statusText)
			}
			// Guard against triggering camera lockout when remaining attempts are low.
			if isNearLockout(resp) {
				cleanupOnErr()
				return nil, fmt.Errorf("tplink realplay %s: auth rejected near lockout: %w", addr, ErrAuthFailed)
			}
			// Refresh Digest challenge if the server issued a new nonce.
			if nextCh, ok := parseDigestChallenge(resp.headers["www-authenticate"]); ok {
				challenge = nextCh
			}
		}

		if !authed {
			cleanupOnErr()
			return nil, fmt.Errorf("tplink realplay %s: digest authentication rejected: %w", addr, ErrAuthFailed)
		}
	} else if resp.statusCode == 403 {
		cleanupOnErr()
		return nil, fmt.Errorf("tplink realplay %s: HTTP 403: %w", addr, ErrAuthorityDenied)
	} else if resp.statusCode != 200 {
		cleanupOnErr()
		return nil, fmt.Errorf("tplink realplay %s: HTTP %d %s", addr, resp.statusCode, resp.statusText)
	}

	// Step 3: Parse 200 OK headers (Key-Exchange, X-Session-Id, multipart boundary).
	boundary := extractMultipartBoundary(resp.firstHeader("content-type"))
	if boundary == "" {
		boundary = DeviceStreamBoundary
	}
	sessionID := strings.TrimSpace(resp.firstHeader("x-session-id"))
	keyNonce := extractKeyExchangeNonce(resp.firstHeader("key-exchange"))

	var keyPairs []streamKeyPair
	if keyNonce != "" {
		rawKey, rawIV := DeriveStreamAESKeys(user, keyNonce, usedHashedPwd)
		hexLKey, hexLIV := deriveStreamAESKeysHexPrefix(user, keyNonce, usedHashedPwd, false)
		hexUKey, hexUIV := deriveStreamAESKeysHexPrefix(user, keyNonce, usedHashedPwd, true)
		keyPairs = []streamKeyPair{
			{mode: aesKeyModeRaw, key: rawKey, iv: rawIV},
			{mode: aesKeyModeHexLower, key: hexLKey, iv: hexLIV},
			{mode: aesKeyModeHexUpper, key: hexUKey, iv: hexUIV},
		}
	}

	// Step 4: Write JSON preview request part on the same open TCP socket.
	resolution := "HD"
	if stream > 0 {
		resolution = "VGA"
	}
	previewBody, err := json.Marshal(streamPreviewRequest{
		Type: "request",
		Seq:  1,
		Params: streamPreviewParams{
			Preview: streamPreviewTarget{
				Channels:    []int{channel0},
				Resolutions: []string{resolution},
				Audio:       []string{"default"},
			},
			Method: "get",
		},
	})
	if err != nil {
		cleanupOnErr()
		wipeKeyPairs(keyPairs)
		return nil, fmt.Errorf("tplink realplay: marshal preview request: %w", err)
	}

	var partBuf bytes.Buffer
	partBuf.WriteString("--")
	partBuf.WriteString(ClientStreamBoundary)
	partBuf.WriteString("\r\nContent-Type: application/json\r\nContent-Length: ")
	partBuf.WriteString(strconv.Itoa(len(previewBody)))
	partBuf.WriteString("\r\n\r\n")
	partBuf.Write(previewBody)

	if _, err := conn.Write(partBuf.Bytes()); err != nil {
		cleanupOnErr()
		wipeKeyPairs(keyPairs)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("tplink realplay %s: write preview request: %w", addr, err)
	}

	stopCancel()
	// Clear handshake deadline before entering live media streaming phase.
	_ = conn.SetDeadline(time.Time{})

	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	return &RealPlaySession{
		conn:           conn,
		br:             br,
		displayHost:    addr,
		channel0:       channel0,
		stream:         stream,
		readTimeout:    readTimeout,
		boundary:       boundary,
		sessionID:      sessionID,
		keyMode:        aesKeyModeAuto,
		keyPairs:       keyPairs,
		hasAESKeys:     len(keyPairs) > 0,
		demux:          newMPEGTSDemuxer(channel0),
		sessionStart:   time.Now(),
		makeKeyFrameFn: opts.MakeKeyFrameFn,
		lifeCtx:        lifeCtx,
		lifeCancel:     lifeCancel,
	}, nil
}

// SessionID returns the X-Session-Id reported by the camera on HTTP 200 OK or
// JSON preview acknowledgment.
func (s *RealPlaySession) SessionID() string {
	if s == nil {
		return ""
	}
	return s.sessionID
}

// Encrypted reports whether AES-128-CBC Key-Exchange material was negotiated
// during the `:8800` handshake.
func (s *RealPlaySession) Encrypted() bool {
	if s == nil {
		return false
	}
	s.cryptoMu.Lock()
	defer s.cryptoMu.Unlock()
	return s.hasAESKeys
}

// MakeKeyFrame requests a keyframe if an optional hook (such as ONVIF
// SetSynchronizationPoint) was configured via RealPlayOptions.MakeKeyFrameFn;
// otherwise returns nil.
func (s *RealPlaySession) MakeKeyFrame() error {
	if s == nil || s.closed.Load() {
		return ErrSessionClosed
	}
	if s.makeKeyFrameFn == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(s.lifeCtx, defaultONVIFSyncTimeout)
	defer cancel()
	return s.makeKeyFrameFn(ctx, s.channel0, s.stream)
}

// Close unblocks any in-flight ReadFrame via immediate socket deadline, closes
// the TCP socket, and wipes session AES keys in memory. Safe to call multiple times.
func (s *RealPlaySession) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		if s.lifeCancel != nil {
			s.lifeCancel()
		}
		if s.conn != nil {
			_ = s.conn.SetDeadline(time.Now())
			closeErr = s.conn.Close()
		}
		s.cryptoMu.Lock()
		wipeKeyPairs(s.keyPairs)
		s.keyPairs = nil
		s.hasAESKeys = false
		s.cryptoMu.Unlock()
	})
	return closeErr
}

// ReadFrame reads multipart parts from the `:8800` stream, decrypts AES-128-CBC
// parts when `X-If-Encrypt: 1` is set, demuxes 188-byte MPEG-TS packets and
// direct G.711/AAC audio parts, and returns the next Annex-B video or raw audio
// dahua.MediaFrame.
func (s *RealPlaySession) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(s.pending) > 0 {
		f := s.pending[0]
		s.pending = s.pending[1:]
		return f, nil
	}
	if s.eofSeen || s.closed.Load() {
		return dahua.MediaFrame{}, io.EOF
	}
	if err := ctx.Err(); err != nil {
		return dahua.MediaFrame{}, err
	}

	stopCancel := bindRealPlayContextCancel(ctx, func() {
		if s.conn != nil {
			_ = s.conn.SetReadDeadline(time.Now())
		}
	})
	defer stopCancel()

	for {
		if len(s.pending) > 0 {
			f := s.pending[0]
			s.pending = s.pending[1:]
			return f, nil
		}
		if s.closed.Load() {
			return dahua.MediaFrame{}, io.EOF
		}
		if err := ctx.Err(); err != nil {
			return dahua.MediaFrame{}, err
		}

		_ = s.conn.SetReadDeadline(time.Now().Add(s.readTimeout))
		part, err := s.readNextPart()
		if err != nil {
			if s.closed.Load() {
				return dahua.MediaFrame{}, io.EOF
			}
			if ctx.Err() != nil {
				return dahua.MediaFrame{}, ctx.Err()
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				s.eofSeen = true
				if flushed := s.demux.Flush(); len(flushed) > 0 {
					s.pending = append(s.pending, flushed...)
					f := s.pending[0]
					s.pending = s.pending[1:]
					return f, nil
				}
				return dahua.MediaFrame{}, io.EOF
			}
			return dahua.MediaFrame{}, fmt.Errorf("tplink realplay %s: read part: %w", s.displayHost, err)
		}

		ct, ctParams := parseMediaType(part.contentType)
		payload := part.body
		if part.encrypted {
			dec, derr := s.decryptPart(ct, payload)
			if derr != nil {
				return dahua.MediaFrame{}, fmt.Errorf("tplink realplay %s: decrypt %s part: %w", s.displayHost, ct, derr)
			}
			payload = dec
		}

		switch ct {
		case "application/json", "text/json":
			if err := s.handleJSONPart(payload); err != nil {
				return dahua.MediaFrame{}, err
			}
		case "video/mp2t", "audio/mp2t", "video/mpeg", "application/mp2t":
			if len(payload) == 0 {
				continue
			}
			frames := s.demux.Push(payload)
			if len(frames) > 0 {
				s.pending = append(s.pending, frames...)
			}
		case "audio/g711", "audio/pcma", "audio/g711a", "audio/g711-alaw", "audio/g711alaw", "audio/alaw":
			if len(payload) > 0 {
				s.pending = append(s.pending, s.buildDirectAudioFrame(dahua.CodecG711A, payload, part.timestampMs, ctParams))
			}
		case "audio/pcmu", "audio/g711u", "audio/g711-ulaw", "audio/g711ulaw", "audio/ulaw":
			if len(payload) > 0 {
				s.pending = append(s.pending, s.buildDirectAudioFrame(dahua.CodecG711U, payload, part.timestampMs, ctParams))
			}
		case "audio/aac", "audio/mpeg4-generic":
			if len(payload) > 0 {
				s.pending = append(s.pending, s.buildDirectAACFrames(payload, part.timestampMs, ctParams)...)
			}
		default:
			// Ignore unknown auxiliary/metadata parts without tearing down the stream.
		}
	}
}

func (s *RealPlaySession) handleJSONPart(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil
	}
	var env struct {
		Type      string `json:"type"`
		Seq       int    `json:"seq"`
		ErrorCode int    `json:"error_code"`
		Params    struct {
			ErrorCode int    `json:"error_code"`
			SessionID string `json:"session_id"`
		} `json:"params"`
		Result struct {
			ErrorCode int    `json:"error_code"`
			SessionID string `json:"session_id"`
		} `json:"result"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		// Non-fatal if a firmware emits an informational non-JSON notice; ignore.
		return nil
	}
	if s.sessionID == "" {
		if env.Params.SessionID != "" {
			s.sessionID = env.Params.SessionID
		} else if env.Result.SessionID != "" {
			s.sessionID = env.Result.SessionID
		}
	}
	code := env.ErrorCode
	if code == 0 {
		code = env.Params.ErrorCode
	}
	if code == 0 {
		code = env.Result.ErrorCode
	}
	if code != 0 {
		return mapStokError("realplay", code)
	}
	return nil
}

func (s *RealPlaySession) nextDirectTimestampMs(explicitMs int64, hasExplicit bool) int64 {
	if hasExplicit {
		return explicitMs
	}
	if ts := s.demux.lastTimestampMs(); ts > 0 {
		return ts
	}
	return time.Since(s.sessionStart).Milliseconds()
}

func (s *RealPlaySession) buildDirectAudioFrame(codec dahua.CodecType, payload []byte, partTS *int64, params map[string]string) dahua.MediaFrame {
	sr := 8000
	if rStr := params["rate"]; rStr != "" {
		if n, err := strconv.Atoi(rStr); err == nil && n > 0 {
			sr = n
		}
	}
	ch := 1
	if cStr := params["channels"]; cStr != "" {
		if n, err := strconv.Atoi(cStr); err == nil && n > 0 {
			ch = n
		}
	}
	var tsMs int64
	if partTS != nil {
		tsMs = *partTS
	} else {
		tsMs = s.nextDirectTimestampMs(0, false)
	}
	s.directSeq++
	out := make([]byte, len(payload))
	copy(out, payload)
	return dahua.MediaFrame{
		Kind:          dahua.FrameAudio,
		Codec:         codec,
		Channel:       uint8(s.channel0),
		Sequence:      s.directSeq,
		PTSMs:         uint16(tsMs % 1000),
		TimestampMs:   tsMs,
		SampleRate:    sr,
		Channels:      ch,
		BitsPerSample: 8,
		Payload:       out,
	}
}

func (s *RealPlaySession) buildDirectAACFrames(payload []byte, partTS *int64, params map[string]string) []dahua.MediaFrame {
	var baseTS int64
	if partTS != nil {
		baseTS = *partTS
	} else {
		baseTS = s.nextDirectTimestampMs(0, false)
	}
	frames := splitADTSFrames(payload, uint8(s.channel0), baseTS, &s.directSeq)
	if len(frames) > 0 {
		return frames
	}
	sr := 16000
	if rStr := params["rate"]; rStr != "" {
		if n, err := strconv.Atoi(rStr); err == nil && n > 0 {
			sr = n
		}
	}
	s.directSeq++
	out := make([]byte, len(payload))
	copy(out, payload)
	return []dahua.MediaFrame{{
		Kind:        dahua.FrameAudio,
		Codec:       dahua.CodecAAC,
		Channel:     uint8(s.channel0),
		Sequence:    s.directSeq,
		PTSMs:       uint16(baseTS % 1000),
		TimestampMs: baseTS,
		SampleRate:  sr,
		Channels:    1,
		Payload:     out,
	}}
}

// decryptPart decrypts an AES-128-CBC encrypted multipart body (`X-If-Encrypt: 1`).
//
// Standard Tapo/VIGI uses raw 16-byte MD5 key/IV with PKCS#7 padding. On the first
// encrypted part, if strict raw-key PKCS#7 unpadding fails or does not produce a
// valid MPEG-TS sync / JSON start byte, the hex-prefix fallback candidates are
// checked cleanly and the winning derivation is latched for the rest of the session.
func (s *RealPlaySession) decryptPart(contentType string, raw []byte) ([]byte, error) {
	if len(raw) == 0 || len(raw)%aes.BlockSize != 0 {
		return nil, ErrInvalidCiphertext
	}

	s.cryptoMu.Lock()
	if !s.hasAESKeys || len(s.keyPairs) == 0 {
		s.cryptoMu.Unlock()
		return nil, fmt.Errorf("no Key-Exchange AES keys negotiated: %w", ErrInvalidCiphertext)
	}
	mode := s.keyMode
	// Snapshot candidate key/IV pairs under lock so Close() can zero s.keyPairs safely.
	cands := make([]streamKeyPair, 0, len(s.keyPairs))
	for _, kp := range s.keyPairs {
		if mode != aesKeyModeAuto && kp.mode != mode {
			continue
		}
		kc := make([]byte, len(kp.key))
		ivc := make([]byte, len(kp.iv))
		copy(kc, kp.key)
		copy(ivc, kp.iv)
		cands = append(cands, streamKeyPair{mode: kp.mode, key: kc, iv: ivc})
	}
	s.cryptoMu.Unlock()
	defer wipeKeyPairs(cands)

	isMP2T := contentType == "video/mp2t" || contentType == "audio/mp2t" ||
		contentType == "video/mpeg" || contentType == "application/mp2t"
	isJSON := contentType == "application/json" || contentType == "text/json"

	for _, cand := range cands {
		plain, err := aesCBCDecryptRaw(cand.key, cand.iv, raw)
		if err != nil {
			continue
		}
		if unpadded, uerr := PKCS7Unpad(plain, aes.BlockSize); uerr == nil {
			if payloadLooksValid(unpadded, isMP2T, isJSON) {
				s.latchKeyMode(cand.mode)
				return unpadded, nil
			}
			// If mode was already latched (or non-structured raw audio), accept valid PKCS#7.
			if mode != aesKeyModeAuto || (!isMP2T && !isJSON) {
				s.latchKeyMode(cand.mode)
				return unpadded, nil
			}
			continue
		}
		// Handle unpadded block-aligned MPEG-TS (multiple of lcm(16, 188) = 752 bytes = 4 TS packets)
		// only when every single 188-byte packet starts with sync byte 0x47.
		if isMP2T && isAlignedUnpaddedTS(plain) {
			s.latchKeyMode(cand.mode)
			return plain, nil
		}
	}
	return nil, ErrInvalidCiphertext
}

func (s *RealPlaySession) latchKeyMode(m aesKeyMode) {
	s.cryptoMu.Lock()
	if s.keyMode == aesKeyModeAuto {
		s.keyMode = m
	}
	s.cryptoMu.Unlock()
}

func aesCBCDecryptRaw(key, iv, ct []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ct)
	return plain, nil
}

func payloadLooksValid(data []byte, isMP2T, isJSON bool) bool {
	if isMP2T {
		if len(data) == 0 {
			return true
		}
		if data[0] == mpegTSSyncByte {
			if len(data) < mpegTSPacketSize*2 || data[mpegTSPacketSize] == mpegTSSyncByte {
				return true
			}
		}
		return false
	}
	if isJSON {
		tr := bytes.TrimSpace(data)
		return len(tr) >= 2 && tr[0] == '{' && tr[len(tr)-1] == '}'
	}
	return true
}

func isAlignedUnpaddedTS(plain []byte) bool {
	if len(plain) < mpegTSPacketSize*4 || len(plain)%mpegTSPacketSize != 0 {
		return false
	}
	for off := 0; off < len(plain); off += mpegTSPacketSize {
		if plain[off] != mpegTSSyncByte {
			return false
		}
	}
	return true
}

func wipeKeyPairs(pairs []streamKeyPair) {
	for i := range pairs {
		ZeroBytes(pairs[i].key)
		ZeroBytes(pairs[i].iv)
	}
}

// --- HTTP/1.1 & Digest Handshake Helpers ---

type streamPreviewRequest struct {
	Type   string              `json:"type"`
	Seq    int                 `json:"seq"`
	Params streamPreviewParams `json:"params"`
}

type streamPreviewParams struct {
	Preview streamPreviewTarget `json:"preview"`
	Method  string              `json:"method"`
}

type streamPreviewTarget struct {
	Channels    []int    `json:"channels"`
	Resolutions []string `json:"resolutions"`
	Audio       []string `json:"audio"`
}

func buildStreamHTTPRequest(hostPort, authHeader string, includeZeroLength bool) string {
	var b strings.Builder
	b.WriteString("POST /stream HTTP/1.1\r\n")
	b.WriteString("Host: ")
	b.WriteString(hostPort)
	b.WriteString("\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=")
	b.WriteString(ClientStreamBoundary)
	b.WriteString("\r\n")
	b.WriteString("Connection: keep-alive\r\n")
	if authHeader != "" {
		b.WriteString("Authorization: ")
		b.WriteString(authHeader)
		b.WriteString("\r\n")
	}
	if includeZeroLength {
		b.WriteString("Content-Length: 0\r\n")
	}
	b.WriteString("\r\n")
	return b.String()
}

type realPlayHTTPResponse struct {
	statusCode int
	statusText string
	headers    map[string][]string
	body       []byte
}

func (r *realPlayHTTPResponse) firstHeader(key string) string {
	vals := r.headers[strings.ToLower(key)]
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

func readLineBounded(br *bufio.Reader, maxLen int) (string, error) {
	var buf []byte
	for {
		frag, isPrefix, err := br.ReadLine()
		if err != nil {
			return "", err
		}
		if len(buf)+len(frag) > maxLen {
			return "", errors.New("line exceeds maximum length")
		}
		buf = append(buf, frag...)
		if !isPrefix {
			return string(buf), nil
		}
	}
}

func readRealPlayHTTPResponse(br *bufio.Reader) (*realPlayHTTPResponse, error) {
	statusLine, err := readLineBounded(br, maxRealPlayLineBytes)
	if err != nil {
		return nil, err
	}
	// Skip any leading blank keep-alive lines.
	for statusLine == "" {
		statusLine, err = readLineBounded(br, maxRealPlayLineBytes)
		if err != nil {
			return nil, err
		}
	}
	parts := strings.SplitN(statusLine, " ", 3)
	if len(parts) < 2 || !strings.HasPrefix(strings.ToUpper(parts[0]), "HTTP/") {
		return nil, fmt.Errorf("malformed HTTP status line %q", statusLine)
	}
	code, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return nil, fmt.Errorf("invalid HTTP status code %q", parts[1])
	}
	reason := ""
	if len(parts) == 3 {
		reason = strings.TrimSpace(parts[2])
	}

	hdrs := make(map[string][]string)
	for i := 0; i < maxRealPlayHTTPHeaders; i++ {
		line, err := readLineBounded(br, maxRealPlayLineBytes)
		if err != nil {
			return nil, err
		}
		if line == "" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		lk := strings.ToLower(strings.TrimSpace(k))
		hdrs[lk] = append(hdrs[lk], strings.TrimSpace(v))
	}

	resp := &realPlayHTTPResponse{
		statusCode: code,
		statusText: reason,
		headers:    hdrs,
	}

	// For non-200 auth/error responses, drain any bounded Content-Length body
	// so keep-alive sockets stay aligned and lockout JSON fields can be inspected.
	if code != 200 {
		if clStr := resp.firstHeader("content-length"); clStr != "" {
			if cl, cerr := strconv.Atoi(clStr); cerr == nil && cl > 0 {
				if cl > maxRealPlayAuthBody {
					cl = maxRealPlayAuthBody
				}
				body := make([]byte, cl)
				if _, rerr := io.ReadFull(br, body); rerr == nil {
					resp.body = body
				}
			}
		}
	}
	return resp, nil
}

type digestChallenge struct {
	realm       string
	nonce       string
	qop         string
	opaque      string
	algorithm   string
	encryptType string
}

func parseDigestChallenge(headers []string) (digestChallenge, bool) {
	for _, h := range headers {
		trimmed := strings.TrimSpace(h)
		if len(trimmed) < 7 || !strings.EqualFold(trimmed[:6], "digest") {
			continue
		}
		if trimmed[6] != ' ' && trimmed[6] != '\t' {
			continue
		}
		params := parseKeyValueParams(trimmed[7:])
		ch := digestChallenge{
			realm:       params["realm"],
			nonce:       params["nonce"],
			qop:         params["qop"],
			opaque:      params["opaque"],
			algorithm:   params["algorithm"],
			encryptType: params["encrypt_type"],
		}
		if ch.nonce != "" {
			return ch, true
		}
	}
	return digestChallenge{}, false
}

func parseKeyValueParams(raw string) map[string]string {
	out := make(map[string]string)
	n := len(raw)
	i := 0
	for i < n {
		for i < n && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == ',' || raw[i] == ';') {
			i++
		}
		if i >= n {
			break
		}
		kStart := i
		for i < n && raw[i] != '=' && raw[i] != ',' && raw[i] != ';' {
			i++
		}
		key := strings.ToLower(strings.TrimSpace(raw[kStart:i]))
		if i >= n || raw[i] != '=' {
			continue
		}
		i++ // skip '='
		for i < n && (raw[i] == ' ' || raw[i] == '\t') {
			i++
		}
		var val string
		if i < n && raw[i] == '"' {
			i++
			var sb strings.Builder
			for i < n {
				if raw[i] == '\\' && i+1 < n {
					sb.WriteByte(raw[i+1])
					i += 2
					continue
				}
				if raw[i] == '"' {
					i++
					break
				}
				sb.WriteByte(raw[i])
				i++
			}
			val = sb.String()
		} else {
			vStart := i
			for i < n && raw[i] != ',' && raw[i] != ';' {
				i++
			}
			val = strings.TrimSpace(raw[vStart:i])
		}
		if key != "" {
			out[key] = val
		}
	}
	return out
}

func challengeUsesEncryptType3(encType string) bool {
	for _, tok := range strings.Split(encType, ",") {
		if strings.TrimSpace(tok) == "3" {
			return true
		}
	}
	return false
}

func buildDigestCredCandidates(plain, encType string) []string {
	sha := HashPasswordSHA256(plain)
	md5h := HashPasswordMD5(plain)
	var ordered []string
	if challengeUsesEncryptType3(encType) {
		ordered = []string{sha, md5h, plain}
	} else {
		ordered = []string{md5h, sha, plain}
	}
	out := make([]string, 0, len(ordered))
	seen := make(map[string]bool, len(ordered))
	for _, c := range ordered {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

func digestHashHex(alg, s string) string {
	if strings.EqualFold(strings.TrimSpace(alg), "SHA-256") || strings.EqualFold(strings.TrimSpace(alg), "SHA256") {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func qopSupportsAuth(qop string) bool {
	for _, tok := range strings.Split(qop, ",") {
		if strings.EqualFold(strings.TrimSpace(tok), "auth") {
			return true
		}
	}
	return false
}

func buildDigestAuthHeader(user, pwdCandidate, method, uri string, ch digestChallenge) (string, error) {
	ha1 := digestHashHex(ch.algorithm, user+":"+ch.realm+":"+pwdCandidate)
	ha2 := digestHashHex(ch.algorithm, method+":"+uri)

	var b strings.Builder
	b.WriteString("Digest username=")
	b.WriteString(strconv.Quote(user))
	b.WriteString(", realm=")
	b.WriteString(strconv.Quote(ch.realm))
	b.WriteString(", nonce=")
	b.WriteString(strconv.Quote(ch.nonce))
	b.WriteString(", uri=")
	b.WriteString(strconv.Quote(uri))

	if qopSupportsAuth(ch.qop) {
		var rnd [8]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return "", fmt.Errorf("tplink realplay: generate digest cnonce: %w", err)
		}
		cnonce := hex.EncodeToString(rnd[:])
		const nc = "00000001"
		respHex := digestHashHex(ch.algorithm, ha1+":"+ch.nonce+":"+nc+":"+cnonce+":auth:"+ha2)
		b.WriteString(", qop=auth, nc=")
		b.WriteString(nc)
		b.WriteString(", cnonce=")
		b.WriteString(strconv.Quote(cnonce))
		b.WriteString(", response=")
		b.WriteString(strconv.Quote(respHex))
	} else {
		respHex := digestHashHex(ch.algorithm, ha1+":"+ch.nonce+":"+ha2)
		b.WriteString(", response=")
		b.WriteString(strconv.Quote(respHex))
	}

	if ch.opaque != "" {
		b.WriteString(", opaque=")
		b.WriteString(strconv.Quote(ch.opaque))
	}
	if ch.algorithm != "" {
		b.WriteString(", algorithm=")
		b.WriteString(ch.algorithm)
	}
	return b.String(), nil
}

func checkAuthBodyLockout(resp *realPlayHTTPResponse) error {
	if resp == nil {
		return nil
	}
	for _, hdr := range []string{"x-lock-time", "lock-time"} {
		if v := strings.TrimSpace(resp.firstHeader(hdr)); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				return fmt.Errorf("tplink realplay: %w (lock_time=%d)", ErrAccountLocked, n)
			}
		}
	}
	if len(resp.body) == 0 {
		return nil
	}
	var obj struct {
		ErrorCode int `json:"error_code"`
		LockTime  int `json:"lock_time"`
		Result    struct {
			Data struct {
				Time int `json:"time"`
			} `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(resp.body, &obj); err == nil {
		if obj.ErrorCode == -40404 || obj.ErrorCode == -40407 || obj.LockTime > 0 || obj.Result.Data.Time > 0 {
			return fmt.Errorf("tplink realplay: %w (code %d)", ErrAccountLocked, obj.ErrorCode)
		}
	}
	return nil
}

func isNearLockout(resp *realPlayHTTPResponse) bool {
	if resp == nil || len(resp.body) == 0 {
		return false
	}
	var obj struct {
		RemainAttempts *int `json:"remain_attempts"`
		Result         struct {
			Data struct {
				Attempts *int `json:"attempts"`
			} `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(resp.body, &obj); err == nil {
		if obj.RemainAttempts != nil && *obj.RemainAttempts <= 2 {
			return true
		}
		if obj.Result.Data.Attempts != nil && *obj.Result.Data.Attempts <= 2 {
			return true
		}
	}
	return false
}

func extractMultipartBoundary(contentType string) string {
	if contentType == "" {
		return ""
	}
	_, rest, ok := strings.Cut(contentType, ";")
	if !ok {
		return ""
	}
	params := parseKeyValueParams(rest)
	return strings.TrimSpace(params["boundary"])
}

func extractKeyExchangeNonce(headerVal string) string {
	if strings.TrimSpace(headerVal) == "" {
		return ""
	}
	params := parseKeyValueParams(headerVal)
	return strings.TrimSpace(params["nonce"])
}

func parseMediaType(raw string) (string, map[string]string) {
	mt, rest, ok := strings.Cut(raw, ";")
	mt = strings.ToLower(strings.TrimSpace(mt))
	if !ok {
		return mt, nil
	}
	return mt, parseKeyValueParams(rest)
}

// --- Multipart Stream Reader ---

type multipartPart struct {
	contentType string
	encrypted   bool
	timestampMs *int64
	body        []byte
}

func (s *RealPlaySession) isStartBoundary(line string) bool {
	return line == "--"+s.boundary || line == s.boundary
}

func (s *RealPlaySession) isCloseBoundary(line string) bool {
	return line == "--"+s.boundary+"--" || line == s.boundary+"--"
}

func (s *RealPlaySession) readNextPart() (multipartPart, error) {
	// 1. Locate part boundary unless the previous unbounded part already consumed it.
	if !s.boundaryConsumed {
		for {
			line, err := readLineBounded(s.br, maxRealPlayLineBytes)
			if err != nil {
				return multipartPart{}, err
			}
			if line == "" {
				continue
			}
			if s.isCloseBoundary(line) {
				return multipartPart{}, io.EOF
			}
			if s.isStartBoundary(line) {
				break
			}
		}
	}
	s.boundaryConsumed = false

	// 2. Read part MIME headers until blank line.
	var (
		ct          string
		contentLen  = -1
		encrypted   bool
		timestampMs *int64
	)
	for i := 0; i < maxRealPlayPartHeaders; i++ {
		line, err := readLineBounded(s.br, maxRealPlayLineBytes)
		if err != nil {
			return multipartPart{}, err
		}
		if line == "" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		lk := strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		switch lk {
		case "content-type":
			ct = v
		case "content-length":
			if n, cerr := strconv.Atoi(v); cerr == nil && n >= 0 {
				contentLen = n
			}
		case "x-if-encrypt":
			lv := strings.ToLower(v)
			encrypted = lv == "1" || lv == "true"
		case "x-timestamp", "x-audio-timestamp", "timestamp":
			if ts, terr := strconv.ParseInt(v, 10, 64); terr == nil && ts >= 0 {
				timestampMs = &ts
			}
		}
	}

	// 3. Read part body (exact Content-Length when provided; boundary scan fallback otherwise).
	var body []byte
	if contentLen >= 0 {
		if contentLen > maxRealPlayPartBody {
			return multipartPart{}, fmt.Errorf("multipart part too large (%d bytes)", contentLen)
		}
		body = make([]byte, contentLen)
		if contentLen > 0 {
			if _, err := io.ReadFull(s.br, body); err != nil {
				return multipartPart{}, err
			}
		}
	} else {
		var err error
		body, err = s.readPartUntilBoundary()
		if err != nil {
			return multipartPart{}, err
		}
	}

	return multipartPart{
		contentType: ct,
		encrypted:   encrypted,
		timestampMs: timestampMs,
		body:        body,
	}, nil
}

func (s *RealPlaySession) readPartUntilBoundary() ([]byte, error) {
	var out bytes.Buffer
	first := true
	for {
		line, err := s.br.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		trimmed := strings.TrimRight(string(line), "\r\n")
		if s.isStartBoundary(trimmed) {
			s.boundaryConsumed = true
			return bytes.TrimSuffix(out.Bytes(), []byte("\r\n")), nil
		}
		if s.isCloseBoundary(trimmed) {
			s.eofSeen = true
			return bytes.TrimSuffix(out.Bytes(), []byte("\r\n")), nil
		}
		if len(line) > 0 {
			if out.Len()+len(line) > maxRealPlayPartBody {
				return nil, errors.New("unbounded multipart part exceeds maximum size")
			}
			_, _ = out.Write(line)
			first = false
		}
		if errors.Is(err, io.EOF) {
			if first && out.Len() == 0 {
				return nil, io.EOF
			}
			s.eofSeen = true
			return out.Bytes(), nil
		}
	}
}

// --- Pure-Go 188-Byte MPEG-TS Demuxer (ISO/IEC 13818-1) ---

type pts33Unwrapper struct {
	init    bool
	lastRaw uint64
	acc90k  int64
}

func (u *pts33Unwrapper) Unwrap(raw uint64) int64 {
	const (
		ptsMod  = int64(1 << 33)
		ptsHalf = int64(1 << 32)
		ptsMask = uint64((1 << 33) - 1)
	)
	raw &= ptsMask
	if !u.init {
		u.init = true
		u.lastRaw = raw
		u.acc90k = int64(raw)
		return u.acc90k
	}
	delta := int64(raw) - int64(u.lastRaw)
	if delta < -ptsHalf {
		delta += ptsMod // 33-bit forward wraparound
	} else if delta > ptsHalf {
		delta -= ptsMod // slight backward reorder across wrap boundary
	}
	u.lastRaw = raw
	u.acc90k += delta
	if u.acc90k < 0 {
		u.acc90k = 0
	}
	return u.acc90k
}

type tsPESStream struct {
	pid         uint16
	kind        dahua.FrameKind
	codec       dahua.CodecType
	buf         []byte
	active      bool
	expectedLen int
	lastTSMs    int64
}

type tsPSIBuf struct {
	buf      []byte
	expected int
	active   bool
}

type mpegTSDemuxer struct {
	channel0 uint8
	buf      []byte

	pmtPID     uint16
	hasPMTPID  bool
	patPSI     tsPSIBuf
	pmtPSI     tsPSIBuf
	streams    map[uint16]*tsPESStream
	streamPIDs []uint16 // deterministic flush order

	pts       pts33Unwrapper
	lastTSMs  int64
	seq       uint32
	cachedVPS []byte
	cachedSPS []byte
	cachedPPS []byte
}

func newMPEGTSDemuxer(channel0 int) *mpegTSDemuxer {
	return &mpegTSDemuxer{
		channel0: uint8(channel0),
		streams:  make(map[uint16]*tsPESStream),
	}
}

func (d *mpegTSDemuxer) lastTimestampMs() int64 {
	return d.lastTSMs
}

// Push feeds raw MPEG-TS bytes into the demuxer and returns all completed
// video/audio MediaFrames produced so far.
func (d *mpegTSDemuxer) Push(data []byte) []dahua.MediaFrame {
	if len(data) == 0 {
		return nil
	}
	if len(d.buf)+len(data) > maxMPEGTSBufferBytes {
		// Prevent unbounded growth on corrupt input.
		d.buf = d.buf[:0]
	}
	d.buf = append(d.buf, data...)

	var out []dahua.MediaFrame
	pos := 0
	n := len(d.buf)

	for n-pos >= mpegTSPacketSize {
		if d.buf[pos] != mpegTSSyncByte {
			// Resynchronize to next 0x47 sync byte (preferring double-sync verification).
			found := -1
			for i := pos + 1; i < n; i++ {
				if d.buf[i] != mpegTSSyncByte {
					continue
				}
				if i+mpegTSPacketSize < n {
					if d.buf[i+mpegTSPacketSize] == mpegTSSyncByte {
						found = i
						break
					}
					continue
				}
				found = i
				break
			}
			if found < 0 {
				pos = n
				break
			}
			pos = found
			if n-pos < mpegTSPacketSize {
				break
			}
		}

		pkt := d.buf[pos : pos+mpegTSPacketSize]
		pos += mpegTSPacketSize
		d.processPacket(pkt, &out)
	}

	if pos > 0 {
		rem := n - pos
		if rem > 0 {
			copy(d.buf[:rem], d.buf[pos:n])
		}
		d.buf = d.buf[:rem]
	}
	return out
}

// Flush emits any remaining buffered unbounded PES packets (e.g. on stream EOF).
func (d *mpegTSDemuxer) Flush() []dahua.MediaFrame {
	var out []dahua.MediaFrame
	for _, pid := range d.streamPIDs {
		st := d.streams[pid]
		if st != nil && st.active && len(st.buf) > 0 {
			d.emitPES(st, st.buf, &out)
			st.buf = st.buf[:0]
			st.active = false
			st.expectedLen = 0
		}
	}
	return out
}

func (d *mpegTSDemuxer) processPacket(pkt []byte, out *[]dahua.MediaFrame) {
	// Byte 1: TEI (0x80) | PUSI (0x40) | Priority (0x20) | PID[12:8]
	if pkt[1]&0x80 != 0 {
		return // transport error indicator set
	}
	pusi := (pkt[1] & 0x40) != 0
	pid := (uint16(pkt[1]&0x1F) << 8) | uint16(pkt[2])
	if pid == 0x1FFF {
		return // null stuffing packet
	}

	afc := (pkt[3] >> 4) & 0x03
	if afc == 0 || afc == 2 {
		return // no payload
	}

	off := 4
	if afc == 3 {
		if off >= mpegTSPacketSize {
			return
		}
		afLen := int(pkt[off])
		off += 1 + afLen
		if off >= mpegTSPacketSize {
			return
		}
	}
	payload := pkt[off:mpegTSPacketSize]
	if len(payload) == 0 {
		return
	}

	if pid == 0x0000 {
		if sec := d.patPSI.push(pusi, payload); len(sec) > 0 {
			d.parsePAT(sec)
		}
		return
	}
	if d.hasPMTPID && pid == d.pmtPID {
		if sec := d.pmtPSI.push(pusi, payload); len(sec) > 0 {
			d.parsePMT(sec)
		}
		return
	}

	st, ok := d.streams[pid]
	if !ok {
		return
	}
	d.pushElementary(st, pusi, payload, out)
}

func (p *tsPSIBuf) push(pusi bool, payload []byte) []byte {
	if pusi {
		ptr := int(payload[0])
		start := 1 + ptr
		if start >= len(payload) {
			return nil
		}
		sec := payload[start:]
		if len(sec) < 3 {
			return nil
		}
		secLen := (int(sec[1]&0x0F) << 8) | int(sec[2])
		total := 3 + secLen
		if total <= 3 || total > 4096 {
			return nil
		}
		p.buf = append(p.buf[:0], sec...)
		p.expected = total
		p.active = true
	} else {
		if !p.active {
			return nil
		}
		p.buf = append(p.buf, payload...)
	}

	if p.active && len(p.buf) >= p.expected {
		res := make([]byte, p.expected)
		copy(res, p.buf[:p.expected])
		p.buf = p.buf[:0]
		p.expected = 0
		p.active = false
		return res
	}
	return nil
}

func (d *mpegTSDemuxer) parsePAT(sec []byte) {
	// PAT table_id must be 0x00, header is 8 bytes + 4-byte CRC.
	if len(sec) < 12 || sec[0] != 0x00 {
		return
	}
	secLen := (int(sec[1]&0x0F) << 8) | int(sec[2])
	end := 3 + secLen - 4
	if end > len(sec) {
		end = len(sec)
	}
	for i := 8; i+4 <= end; i += 4 {
		progNum := binary.BigEndian.Uint16(sec[i : i+2])
		entryPID := binary.BigEndian.Uint16(sec[i+2:i+4]) & 0x1FFF
		if progNum != 0 && entryPID != 0 {
			d.pmtPID = entryPID
			d.hasPMTPID = true
			return
		}
	}
}

func (d *mpegTSDemuxer) parsePMT(sec []byte) {
	// PMT table_id must be 0x02, header is 12 bytes + 4-byte CRC.
	if len(sec) < 16 || sec[0] != 0x02 {
		return
	}
	secLen := (int(sec[1]&0x0F) << 8) | int(sec[2])
	end := 3 + secLen - 4
	if end > len(sec) {
		end = len(sec)
	}
	progInfoLen := (int(sec[10]&0x0F) << 8) | int(sec[11])
	pos := 12 + progInfoLen
	if pos > end {
		return
	}

	for pos+5 <= end {
		streamType := sec[pos]
		esPID := binary.BigEndian.Uint16(sec[pos+1:pos+3]) & 0x1FFF
		esInfoLen := (int(sec[pos+3]&0x0F) << 8) | int(sec[pos+4])
		descStart := pos + 5
		descEnd := descStart + esInfoLen
		if descEnd > end {
			descEnd = end
		}
		var desc []byte
		if descStart < descEnd {
			desc = sec[descStart:descEnd]
		}

		kind, codec := mapMPEGTSStreamType(streamType, desc)
		if kind != dahua.FrameUnknown && esPID != 0 && esPID != 0x1FFF {
			if existing, ok := d.streams[esPID]; ok {
				existing.kind = kind
				existing.codec = codec
			} else {
				d.streams[esPID] = &tsPESStream{
					pid:   esPID,
					kind:  kind,
					codec: codec,
				}
				d.streamPIDs = append(d.streamPIDs, esPID)
			}
		}
		pos = descEnd
	}
}

func mapMPEGTSStreamType(streamType byte, desc []byte) (dahua.FrameKind, dahua.CodecType) {
	switch streamType {
	case 0x1B:
		return dahua.FrameVideo, dahua.CodecH264
	case 0x24:
		return dahua.FrameVideo, dahua.CodecH265
	case 0x0F:
		return dahua.FrameAudio, dahua.CodecAAC
	case 0x90:
		if descriptorSuggestsULaw(desc) {
			return dahua.FrameAudio, dahua.CodecG711U
		}
		return dahua.FrameAudio, dahua.CodecG711A
	case 0x91:
		return dahua.FrameAudio, dahua.CodecG711U
	case 0x06:
		if descriptorSuggestsULaw(desc) {
			return dahua.FrameAudio, dahua.CodecG711U
		}
		return dahua.FrameAudio, dahua.CodecG711A
	default:
		return dahua.FrameUnknown, dahua.CodecUnknown
	}
}

func descriptorSuggestsULaw(desc []byte) bool {
	if len(desc) == 0 {
		return false
	}
	u := strings.ToUpper(string(desc))
	return strings.Contains(u, "PCMU") || strings.Contains(u, "ULAW") || strings.Contains(u, "G711U")
}

func (d *mpegTSDemuxer) pushElementary(st *tsPESStream, pusi bool, payload []byte, out *[]dahua.MediaFrame) {
	if pusi {
		if st.active && len(st.buf) > 0 {
			d.emitPES(st, st.buf, out)
		}
		st.buf = append(st.buf[:0], payload...)
		st.active = true
		st.expectedLen = 0
		if len(st.buf) >= 6 && st.buf[0] == 0x00 && st.buf[1] == 0x00 && st.buf[2] == 0x01 {
			pesLen := int(binary.BigEndian.Uint16(st.buf[4:6]))
			if pesLen > 0 {
				st.expectedLen = 6 + pesLen
			}
		}
	} else {
		if !st.active {
			return
		}
		if len(st.buf)+len(payload) > maxMPEGTSPESBytes {
			st.buf = st.buf[:0]
			st.active = false
			st.expectedLen = 0
			return
		}
		st.buf = append(st.buf, payload...)
		if st.expectedLen == 0 && len(st.buf) >= 6 && st.buf[0] == 0x00 && st.buf[1] == 0x00 && st.buf[2] == 0x01 {
			pesLen := int(binary.BigEndian.Uint16(st.buf[4:6]))
			if pesLen > 0 {
				st.expectedLen = 6 + pesLen
			}
		}
	}

	// Emit immediately once a bounded PES packet is complete (typical for audio
	// and small video PES), avoiding unnecessary 1-frame buffering delay.
	if st.active && st.expectedLen > 0 && len(st.buf) >= st.expectedLen {
		d.emitPES(st, st.buf[:st.expectedLen], out)
		st.buf = st.buf[:0]
		st.active = false
		st.expectedLen = 0
	}
}

func (d *mpegTSDemuxer) emitPES(st *tsPESStream, pes []byte, out *[]dahua.MediaFrame) {
	if len(pes) < 9 || pes[0] != 0x00 || pes[1] != 0x00 || pes[2] != 0x01 {
		return
	}
	ptsDtsFlags := (pes[7] >> 6) & 0x03
	hdrDataLen := int(pes[8])
	esOffset := 9 + hdrDataLen
	if esOffset > len(pes) {
		return
	}

	tsMs := st.lastTSMs
	if (ptsDtsFlags == 0x02 || ptsDtsFlags == 0x03) && hdrDataLen >= 5 && len(pes) >= 14 {
		rawPTS := decodePES33BitPTS(pes[9:14])
		unwrapped90k := d.pts.Unwrap(rawPTS)
		tsMs = unwrapped90k / 90
		st.lastTSMs = tsMs
		d.lastTSMs = tsMs
	}

	es := pes[esOffset:]
	if len(es) == 0 {
		return
	}

	switch st.kind {
	case dahua.FrameVideo:
		d.emitVideoES(st.codec, es, tsMs, out)
	case dahua.FrameAudio:
		d.emitAudioES(st.codec, es, tsMs, out)
	}
}

func decodePES33BitPTS(b []byte) uint64 {
	return (uint64(b[0]&0x0E) << 29) |
		(uint64(b[1]) << 22) |
		(uint64(b[2]&0xFE) << 14) |
		(uint64(b[3]) << 7) |
		(uint64(b[4]&0xFE) >> 1)
}

func (d *mpegTSDemuxer) emitVideoES(codec dahua.CodecType, es []byte, tsMs int64, out *[]dahua.MediaFrame) {
	nalus := splitAnnexBNALUs(es)
	if len(nalus) == 0 {
		return
	}

	var (
		hasVCL bool
		isKey  bool
		hasVPS bool
		hasSPS bool
		hasPPS bool
	)

	switch codec {
	case dahua.CodecH264:
		for _, nalu := range nalus {
			if len(nalu) == 0 {
				continue
			}
			nt := nalu[0] & 0x1F
			switch nt {
			case 7:
				d.cachedSPS = cloneBytes(nalu)
				hasSPS = true
			case 8:
				d.cachedPPS = cloneBytes(nalu)
				hasPPS = true
			case 5:
				isKey = true
				hasVCL = true
			case 1, 2, 3, 4:
				hasVCL = true
			}
		}
	case dahua.CodecH265:
		for _, nalu := range nalus {
			if len(nalu) < 2 {
				continue
			}
			nt := (nalu[0] >> 1) & 0x3F
			switch {
			case nt == 32:
				d.cachedVPS = cloneBytes(nalu)
				hasVPS = true
			case nt == 33:
				d.cachedSPS = cloneBytes(nalu)
				hasSPS = true
			case nt == 34:
				d.cachedPPS = cloneBytes(nalu)
				hasPPS = true
			case nt >= 16 && nt <= 21: // BLA / IDR_W_RADL (19) / IDR_N_LP (20) / CRA (21)
				isKey = true
				hasVCL = true
			case nt <= 31:
				hasVCL = true
			}
		}
	default:
		return
	}

	// Parameter-set-only PES units are cached and injected onto the subsequent IDR.
	if !hasVCL {
		return
	}

	var payload []byte
	if isKey {
		var prefix bytes.Buffer
		if codec == dahua.CodecH265 && !hasVPS && len(d.cachedVPS) > 0 {
			prefix.Write([]byte{0x00, 0x00, 0x00, 0x01})
			prefix.Write(d.cachedVPS)
		}
		if !hasSPS && len(d.cachedSPS) > 0 {
			prefix.Write([]byte{0x00, 0x00, 0x00, 0x01})
			prefix.Write(d.cachedSPS)
		}
		if !hasPPS && len(d.cachedPPS) > 0 {
			prefix.Write([]byte{0x00, 0x00, 0x00, 0x01})
			prefix.Write(d.cachedPPS)
		}
		if prefix.Len() > 0 {
			payload = make([]byte, prefix.Len()+len(es))
			copy(payload, prefix.Bytes())
			copy(payload[prefix.Len():], es)
		}
	}
	if payload == nil {
		payload = cloneBytes(es)
	}

	d.seq++
	*out = append(*out, dahua.MediaFrame{
		Kind:        dahua.FrameVideo,
		Codec:       codec,
		IsKeyframe:  isKey,
		Channel:     d.channel0,
		Sequence:    d.seq,
		PTSMs:       uint16(tsMs % 1000),
		TimestampMs: tsMs,
		Payload:     payload,
	})
}

func (d *mpegTSDemuxer) emitAudioES(codec dahua.CodecType, es []byte, tsMs int64, out *[]dahua.MediaFrame) {
	switch codec {
	case dahua.CodecAAC:
		frames := splitADTSFrames(es, d.channel0, tsMs, &d.seq)
		if len(frames) > 0 {
			*out = append(*out, frames...)
			return
		}
		d.seq++
		*out = append(*out, dahua.MediaFrame{
			Kind:        dahua.FrameAudio,
			Codec:       dahua.CodecAAC,
			Channel:     d.channel0,
			Sequence:    d.seq,
			PTSMs:       uint16(tsMs % 1000),
			TimestampMs: tsMs,
			SampleRate:  16000,
			Channels:    1,
			Payload:     cloneBytes(es),
		})
	case dahua.CodecG711A, dahua.CodecG711U:
		d.seq++
		*out = append(*out, dahua.MediaFrame{
			Kind:          dahua.FrameAudio,
			Codec:         codec,
			Channel:       d.channel0,
			Sequence:      d.seq,
			PTSMs:         uint16(tsMs % 1000),
			TimestampMs:   tsMs,
			SampleRate:    8000,
			Channels:      1,
			BitsPerSample: 8,
			Payload:       cloneBytes(es),
		})
	}
}

var tsAACSampleRates = [13]int{
	96000, 88200, 64000, 48000, 44100, 32000,
	24000, 22050, 16000, 12000, 11025, 8000, 7350,
}

func splitADTSFrames(es []byte, channel0 uint8, baseTSMs int64, seq *uint32) []dahua.MediaFrame {
	var frames []dahua.MediaFrame
	off := 0
	idx := int64(0)
	for off+7 <= len(es) {
		if es[off] != 0xFF || (es[off+1]&0xF0) != 0xF0 {
			off++
			continue
		}
		frameLen := (int(es[off+3]&0x03) << 11) | (int(es[off+4]) << 3) | int((es[off+5]>>5)&0x07)
		if frameLen < 7 || off+frameLen > len(es) {
			break
		}
		srIdx := (es[off+2] >> 2) & 0x0F
		sr := 16000
		if int(srIdx) < len(tsAACSampleRates) {
			sr = tsAACSampleRates[srIdx]
		}
		ch := int(((es[off+2] & 0x01) << 2) | ((es[off+3] >> 6) & 0x03))
		if ch <= 0 {
			ch = 1
		}
		tsMs := baseTSMs + (idx*1024*1000)/int64(sr)
		*seq++
		frames = append(frames, dahua.MediaFrame{
			Kind:        dahua.FrameAudio,
			Codec:       dahua.CodecAAC,
			Channel:     channel0,
			Sequence:    *seq,
			PTSMs:       uint16(tsMs % 1000),
			TimestampMs: tsMs,
			SampleRate:  sr,
			Channels:    ch,
			Payload:     cloneBytes(es[off : off+frameLen]),
		})
		off += frameLen
		idx++
	}
	return frames
}

func splitAnnexBNALUs(data []byte) [][]byte {
	var nalus [][]byte
	n := len(data)
	i := 0
	start := -1

	for i+2 < n {
		if data[i] == 0 && data[i+1] == 0 {
			if data[i+2] == 1 {
				start = i + 3
				i = start
				break
			}
			if i+3 < n && data[i+2] == 0 && data[i+3] == 1 {
				start = i + 4
				i = start
				break
			}
		}
		i++
	}
	if start < 0 {
		return nil
	}

	for i+2 < n {
		if data[i] == 0 && data[i+1] == 0 {
			if data[i+2] == 1 {
				if i > start {
					nalus = append(nalus, data[start:i])
				}
				start = i + 3
				i = start
				continue
			}
			if i+3 < n && data[i+2] == 0 && data[i+3] == 1 {
				if i > start {
					nalus = append(nalus, data[start:i])
				}
				start = i + 4
				i = start
				continue
			}
		}
		i++
	}
	if start < n {
		nalus = append(nalus, data[start:n])
	}
	return nalus
}

func cloneBytes(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func bindRealPlayContextCancel(ctx context.Context, onCancel func()) func() {
	if ctx == nil || ctx.Done() == nil {
		return func() {}
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		select {
		case <-ctx.Done():
			onCancel()
		case <-done:
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

// SetSynchronizationPointONVIF sends an ONVIF Media SetSynchronizationPoint
// SOAP call on port 2020/80 (or opts.Port when explicitly configured) to request
// an immediate IDR keyframe on TP-Link Tapo/VIGI cameras.
func SetSynchronizationPointONVIF(ctx context.Context, opts RealPlayOptions, channel0, stream int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return fmt.Errorf("tplink onvif sync point: empty host: %w", ErrInvalidParam)
	}
	if channel0 < 0 {
		channel0 = 0
	}
	if stream < 0 {
		stream = 0
	}

	timeout := opts.Timeout
	if timeout <= 0 || timeout > defaultONVIFSyncTimeout {
		timeout = defaultONVIFSyncTimeout
	}

	ports := make([]int, 0, 2)
	switch {
	case opts.Port == DefaultONVIFPort:
		ports = append(ports, DefaultONVIFPort, DefaultHTTPPort)
	case opts.Port == DefaultHTTPPort:
		ports = append(ports, DefaultHTTPPort, DefaultONVIFPort)
	case opts.Port > 0 && opts.Port != DefaultHTTPSPort && opts.Port != DefaultRTSPPort && opts.Port != DefaultStreamPort:
		ports = append(ports, opts.Port)
	default:
		ports = append(ports, DefaultONVIFPort, DefaultHTTPPort)
	}

	var lastErr error
	for _, p := range ports {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ob, err := newBuiltinONVIFBackend(ONVIFBackendConfig{
			Host:        host,
			Port:        p,
			Username:    opts.User,
			Password:    opts.Password,
			Timeout:     timeout,
			DialContext: opts.DialContext,
		})
		if err != nil {
			lastErr = err
			continue
		}
		b, ok := ob.(*builtinONVIFBackend)
		if !ok {
			_ = ob.Close()
			continue
		}
		prof, perr := b.pickProfile(ctx, channel0, stream)
		if perr != nil {
			_ = b.Close()
			lastErr = perr
			if errors.Is(perr, ErrUnsupported) || errors.Is(perr, ErrAuthFailed) {
				return perr
			}
			continue
		}
		body := fmt.Sprintf(`<trt:SetSynchronizationPoint><trt:ProfileToken>%s</trt:ProfileToken></trt:SetSynchronizationPoint>`, xmlEscape(prof.Token))
		_, serr := b.postSOAP(ctx, b.serviceURL(ctx, "media"), body)
		_ = b.Close()
		if serr == nil {
			return nil
		}
		lastErr = serr
		if errors.Is(serr, ErrUnsupported) || errors.Is(serr, ErrAuthFailed) {
			return serr
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return ErrUnsupported
}
