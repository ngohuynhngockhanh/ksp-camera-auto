package tvt

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const (
	// SHFLMagic is TVT's inner StreamHeader signature ("SHFL" little-endian, wire 53 48 46 4C).
	SHFLMagic uint32 = 0x4C464853

	// FourCCHEVC is TVT's video ExtInfo FourCC for H.265/HEVC ("HEVC" little-endian, wire 48 45 56 43).
	FourCCHEVC uint32 = 0x43564548

	// TVT inner FrameHeader byFrameType values (verified in libffmpeg.wasm pushWebAVPacket).
	tvtFrameTypeVideo byte = 1
	tvtFrameTypeAudio byte = 2
	tvtFrameTypePOS   byte = 5

	// TVT inner Audio ExtInfo subType values (verified in libffmpeg.wasm audio_decode).
	tvtAudioSubTypeG711A uint16 = 3
	tvtAudioSubTypePCM   uint16 = 4
	tvtAudioSubTypeG711U uint16 = 6
	tvtAudioSubTypeAAC   uint16 = 7

	tvtStreamHeaderSize = 44
	tvtFrameHeaderSize  = 24
	tvtMinAVPacketSize  = tvtStreamHeaderSize + tvtFrameHeaderSize // 68 bytes

	defaultRealPlayTimeout      = 10 * time.Second
	defaultRealPlayReadIdle     = 15 * time.Second
	defaultPreviewCloseTimeout  = 500 * time.Millisecond
	defaultONVIFSyncTimeout     = 2 * time.Second
	maxRealPlayWSFrameBytes     = 8 << 20 // 8 MiB safety cap for 4K/8K keyframes
	maxRealPlayHandshakeSkipped = 32
)

var (
	// ErrNotXMLAuthed is returned by OpenRealPlay when NVMS-9000 web XML login
	// is unavailable (for example, an ONVIF/RTSP-only media account returning
	// errorCode 536870948) so callers cleanly fall back to Plane 2 (ONVIF+RTSP).
	ErrNotXMLAuthed = errors.New("tvt: NVMS-9000 XML login unavailable")

	// ErrSessionClosed is returned when operating on a closed RealPlaySession.
	ErrSessionClosed = errors.New("tvt: realplay session closed")
)

// RealPlayOptions configures a TVT/Secuvision Dual-Plane live stream:
//   - Plane 1: Native NVMS-9000 WebSocket RealPlay (/requestWebsocketConnection + /device/preview/open + SHFL parser)
//   - Plane 2: ONVIF SetSynchronizationPoint helper for RTSP fallback sessions
type RealPlayOptions struct {
	Host        string
	Port        int // HTTP/HTTPS port (default 80, or 443 when UseHTTPS is true)
	UseHTTPS    bool
	RTSPPort    int // RTSP port hint (default 554)
	User        string
	Password    string
	Timeout     time.Duration
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
}

func newRealPlayClient(opts RealPlayOptions, timeout time.Duration) (*Client, error) {
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("tvt realplay: empty host: %w", ErrInvalidParam)
	}
	if timeout <= 0 {
		timeout = defaultRealPlayTimeout
	}
	port := opts.Port
	if port <= 0 || port == DefaultRTSPPort {
		if opts.UseHTTPS {
			port = 443
		} else {
			port = DefaultHTTPPort
		}
	}
	cli := New(host, port, opts.User, opts.Password, timeout)
	if opts.RTSPPort > 0 && opts.RTSPPort <= 65535 {
		cli.rtspPort = opts.RTSPPort
	}
	scheme := "http"
	if opts.UseHTTPS {
		scheme = "https"
	}
	cli.baseURL = scheme + "://" + net.JoinHostPort(host, strconv.Itoa(port))

	tr := proxy.HTTPTransportWithTimeout(nil, timeout)
	if opts.DialContext != nil {
		tr.DialContext = opts.DialContext
	}
	if opts.UseHTTPS {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	cli.httpClient = &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}
	return cli, nil
}

// resolveChannelID returns the NVMS-9000 channel GUID (or 1-based numeric string fallback)
// for 0-based channel0, reusing the client's cached queryDevList/queryNodeList lookup.
func (c *Client) resolveChannelID(ctx context.Context, channel0 int) string {
	return c.ChannelID(ctx, channel0)
}

// RealPlaySession is an active Plane 1 TVT/Secuvision NVMS-9000 WebSocket
// realtime media stream delivering Annex-B H.264/H.265 video and raw audio
// (G.711A/G.711U/AAC with optional 4-byte Hisilicon header stripped) as
// dahua.MediaFrame values.
//
// It satisfies livehub.StreamSource (ReadFrame, MakeKeyFrame, Close).
type RealPlaySession struct {
	client    *Client
	ownClient bool
	conn      *websocket.Conn
	taskID    string
	channelID string
	channel   int // 0-based
	stream    int // 0=Main, 1=Sub
	readIdle  time.Duration

	sessionCtx    context.Context
	sessionCancel context.CancelFunc

	// Owned exclusively by ReadFrame caller.
	pending       []dahua.MediaFrame
	videoCodec    dahua.CodecType
	width         int
	height        int
	audioCodec    dahua.CodecType
	audioChannels int
	audioSR       int
	videoSeq      uint32
	audioSeq      uint32
	videoTS       tvtTSNormalizer
	audioTS       tvtTSNormalizer

	writeMu          sync.Mutex
	forceMu          sync.Mutex
	onvifUnsupported atomic.Bool
	closed           atomic.Bool
	closeOnce        sync.Once
}

// OpenRealPlay opens a Plane 1 NVMS-9000 WebSocket realtime preview stream for
// 0-based channel0 and stream (0=Main, >=1=Sub).
//
// If NVMS-9000 XML login is unavailable (for example, an ONVIF/RTSP-only account
// failing /doLogin with errorCode 536870948), OpenRealPlay returns an error
// matching ErrNotXMLAuthed so callers cleanly fall back to Plane 2 (ONVIF+RTSP).
func OpenRealPlay(ctx context.Context, opts RealPlayOptions, channel0, stream int) (*RealPlaySession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultRealPlayTimeout
	}

	hsCtx := ctx
	var hsCancel context.CancelFunc
	if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > timeout {
		hsCtx, hsCancel = context.WithTimeout(ctx, timeout)
		defer hsCancel()
	}

	cli, err := newRealPlayClient(opts, timeout)
	if err != nil {
		return nil, err
	}

	if err := cli.loginXML(hsCtx); err != nil {
		_ = cli.Close()
		if errors.Is(err, ErrAccountLocked) {
			return nil, err
		}
		if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAuthorityDenied) {
			return nil, fmt.Errorf("%w: %w", ErrNotXMLAuthed, err)
		}
		return nil, fmt.Errorf("tvt realplay xml login: %w", err)
	}
	if !cli.IsXMLAuthed() {
		_ = cli.Close()
		return nil, ErrNotXMLAuthed
	}

	sess, err := cli.openRealPlayWS(hsCtx, channel0, stream, true)
	if err != nil {
		_ = cli.Close()
		return nil, err
	}
	return sess, nil
}

// OpenRealPlay opens a Plane 1 NVMS-9000 WebSocket realtime preview stream
// using an existing authenticated Client. Returns ErrNotXMLAuthed if the
// client is not XML-authenticated.
func (c *Client) OpenRealPlay(ctx context.Context, channel0, stream int) (*RealPlaySession, error) {
	if c == nil {
		return nil, fmt.Errorf("tvt realplay: nil client: %w", ErrInvalidParam)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	c.mu.Lock()
	timeout := c.timeout
	onvifOnly := c.onvifOnly
	xmlAuthed := c.xmlAuthed
	c.mu.Unlock()

	if onvifOnly {
		return nil, ErrNotXMLAuthed
	}
	if timeout <= 0 {
		timeout = defaultRealPlayTimeout
	}

	hsCtx := ctx
	var hsCancel context.CancelFunc
	if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > timeout {
		hsCtx, hsCancel = context.WithTimeout(ctx, timeout)
		defer hsCancel()
	}

	if !xmlAuthed {
		if err := c.ensureAuth(hsCtx); err != nil {
			if errors.Is(err, ErrAccountLocked) {
				return nil, err
			}
			if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAuthorityDenied) {
				return nil, fmt.Errorf("%w: %w", ErrNotXMLAuthed, err)
			}
			return nil, err
		}
		if !c.IsXMLAuthed() {
			return nil, ErrNotXMLAuthed
		}
	}

	return c.openRealPlayWS(hsCtx, channel0, stream, false)
}

func (c *Client) openRealPlayWS(hsCtx context.Context, channel0, stream int, ownClient bool) (*RealPlaySession, error) {
	if channel0 < 0 {
		channel0 = 0
	}
	if stream < 0 {
		stream = 0
	}

	chlGUID := c.resolveChannelID(hsCtx, channel0)

	c.mu.Lock()
	sid := c.sessionID
	base := c.baseURL
	var transport http.RoundTripper
	if c.httpClient != nil {
		transport = c.httpClient.Transport
	}
	c.mu.Unlock()

	if sid == "" {
		return nil, fmt.Errorf("tvt realplay: %w: missing sessionID", ErrSessionTimeout)
	}

	wsBase := base
	switch {
	case strings.HasPrefix(wsBase, "https://"):
		wsBase = "wss://" + strings.TrimPrefix(wsBase, "https://")
	case strings.HasPrefix(wsBase, "http://"):
		wsBase = "ws://" + strings.TrimPrefix(wsBase, "http://")
	default:
		wsBase = "ws://" + wsBase
	}
	wsURL := fmt.Sprintf("%s/requestWebsocketConnection?sessionID=%s",
		strings.TrimRight(wsBase, "/"), url.QueryEscape(sid))

	headers := http.Header{}
	headers.Set("Cookie", "sessionId="+sid)
	wsHTTPClient := &http.Client{Transport: transport}

	conn, _, err := websocket.Dial(hsCtx, wsURL, &websocket.DialOptions{
		HTTPClient: wsHTTPClient,
		HTTPHeader: headers,
	})
	if err != nil {
		return nil, fmt.Errorf("tvt realplay ws dial: %w", err)
	}
	conn.SetReadLimit(maxRealPlayWSFrameBytes)

	// Wait for /device/create_connection#response with code == 0.
	if err := waitTVTCreateConnection(hsCtx, conn); err != nil {
		_ = conn.CloseNow()
		return nil, err
	}

	taskID := newTVTTaskUUID()
	streamIndex := 1 // 1 = Main
	if stream > 0 {
		streamIndex = 2 // 2 = Sub
	}

	openReq := map[string]any{
		"url": "/device/preview/open",
		"basic": map[string]any{
			"ver":   "1.0",
			"time":  time.Now().UnixMilli(),
			"id":    1,
			"nonce": randomNonce31(),
		},
		"data": map[string]any{
			"task_id":      taskID,
			"channel_id":   chlGUID,
			"stream_index": streamIndex,
			"audio":        true,
		},
	}
	openBytes, err := json.Marshal(openReq)
	if err != nil {
		_ = conn.CloseNow()
		return nil, fmt.Errorf("tvt realplay marshal open: %w", err)
	}
	if err := conn.Write(hsCtx, websocket.MessageText, openBytes); err != nil {
		_ = conn.CloseNow()
		return nil, fmt.Errorf("tvt realplay write /device/preview/open: %w", err)
	}

	sessCtx, sessCancel := context.WithCancel(context.Background())
	return &RealPlaySession{
		client:        c,
		ownClient:     ownClient,
		conn:          conn,
		taskID:        taskID,
		channelID:     chlGUID,
		channel:       channel0,
		stream:        stream,
		readIdle:      defaultRealPlayReadIdle,
		sessionCtx:    sessCtx,
		sessionCancel: sessCancel,
		videoTS:       tvtTSNormalizer{defaultStepMs: 40, startTime: time.Now()},
		audioTS:       tvtTSNormalizer{defaultStepMs: 20, startTime: time.Now()},
	}, nil
}

// TaskID returns the negotiated preview task UUID sent in /device/preview/open.
func (s *RealPlaySession) TaskID() string { return s.taskID }

// ChannelID returns the resolved NVMS-9000 channel GUID/ID for this session.
func (s *RealPlaySession) ChannelID() string { return s.channelID }

// ReadFrame reads the next decoded video or audio MediaFrame from the NVMS-9000
// WebSocket binary stream, skipping POS frames and benign text control messages.
func (s *RealPlaySession) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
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

		readCtx, cancel := context.WithTimeout(ctx, s.readIdle)
		stopSession := context.AfterFunc(s.sessionCtx, cancel)
		msgType, rawFrame, err := s.conn.Read(readCtx)
		stopSession()
		cancel()

		if err != nil {
			if s.closed.Load() {
				return dahua.MediaFrame{}, io.EOF
			}
			if ctx.Err() != nil {
				return dahua.MediaFrame{}, ctx.Err()
			}
			cs := websocket.CloseStatus(err)
			if cs == websocket.StatusNormalClosure || cs == websocket.StatusGoingAway || errors.Is(err, io.EOF) {
				return dahua.MediaFrame{}, io.EOF
			}
			return dahua.MediaFrame{}, fmt.Errorf("tvt realplay ws read: %w", err)
		}

		switch msgType {
		case websocket.MessageText:
			if ctrlErr := checkPreviewTextControlError(rawFrame); ctrlErr != nil {
				return dahua.MediaFrame{}, ctrlErr
			}
			continue

		case websocket.MessageBinary:
			av, perr := extractTVTPreviewAVPayload(rawFrame)
			if perr != nil {
				return dahua.MediaFrame{}, perr
			}
			if len(av) == 0 {
				continue
			}
			s.parseSHFLBuffer(av)
		}
	}
}

// MakeKeyFrame attempts a best-effort ONVIF SetSynchronizationPoint request so
// newly attached viewers receive a fresh IDR rapidly. Never fatal; caches
// unsupported devices and returns nil when unsupported or unreachable.
func (s *RealPlaySession) MakeKeyFrame() error {
	if s.closed.Load() {
		return ErrSessionClosed
	}
	if s.onvifUnsupported.Load() || s.client == nil {
		return nil
	}
	s.forceMu.Lock()
	defer s.forceMu.Unlock()
	if s.closed.Load() {
		return ErrSessionClosed
	}
	if s.onvifUnsupported.Load() {
		return nil
	}
	reqCtx, cancel := context.WithTimeout(s.sessionCtx, defaultONVIFSyncTimeout)
	defer cancel()
	if err := s.client.SetSynchronizationPointONVIF(reqCtx, s.channel, s.stream); err != nil {
		if errors.Is(err, ErrUnsupported) {
			s.onvifUnsupported.Store(true)
		}
		// Best-effort on Plane 1 WS: never fatal to the active preview session.
		return nil
	}
	return nil
}

// Close sends a best-effort /device/preview/close message, closes the WebSocket
// cleanly, and releases any owned NVMS-9000 XML session. Safe to call multiple
// times and concurrently with ReadFrame/MakeKeyFrame.
func (s *RealPlaySession) Close() error {
	var firstErr error
	s.closeOnce.Do(func() {
		s.closed.Store(true)

		if s.conn != nil {
			closeReq, _ := json.Marshal(map[string]any{
				"url": "/device/preview/close",
				"basic": map[string]any{
					"ver":   "1.0",
					"time":  time.Now().UnixMilli(),
					"id":    2,
					"nonce": randomNonce31(),
				},
				"data": map[string]any{
					"task_id": s.taskID,
				},
			})
			s.writeMu.Lock()
			wctx, wcancel := context.WithTimeout(context.Background(), defaultPreviewCloseTimeout)
			_ = s.conn.Write(wctx, websocket.MessageText, closeReq)
			wcancel()
			s.writeMu.Unlock()
		}

		if s.sessionCancel != nil {
			s.sessionCancel()
		}
		if s.conn != nil {
			if err := s.conn.Close(websocket.StatusNormalClosure, "closed"); err != nil {
				_ = s.conn.CloseNow()
			}
		}
		if s.ownClient && s.client != nil {
			if err := s.client.Close(); err != nil {
				firstErr = err
			}
		}
	})
	return firstErr
}

// --- WebSocket Control & Binary Frame Parsers ---

type previewControlEnvelope struct {
	URL  string `json:"url"`
	Code any    `json:"code"`
	Data struct {
		Code           any    `json:"code"`
		LiveStreamData string `json:"live_stream_data"`
		TaskID         string `json:"task_id"`
	} `json:"data"`
}

func waitTVTCreateConnection(ctx context.Context, conn *websocket.Conn) error {
	for i := 0; i < maxRealPlayHandshakeSkipped; i++ {
		msgType, raw, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("tvt realplay create_connection read: %w", err)
		}
		if msgType != websocket.MessageText {
			continue
		}
		var env previewControlEnvelope
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		if env.URL != "/device/create_connection#response" {
			continue
		}
		if code, ok := parsePreviewCode(env.Data.Code); ok && code != 0 && code != 200 {
			return mapPreviewError("create_connection", code)
		}
		if code, ok := parsePreviewCode(env.Code); ok && code != 0 && code != 200 {
			return mapPreviewError("create_connection", code)
		}
		return nil
	}
	return fmt.Errorf("tvt realplay: missing /device/create_connection#response")
}

func checkPreviewTextControlError(raw []byte) error {
	var env previewControlEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return nil
	}
	if code, ok := parsePreviewCode(env.Data.Code); ok && code != 0 && code != 200 {
		action := env.URL
		if action == "" {
			action = "preview"
		}
		return mapPreviewError(action, code)
	}
	if code, ok := parsePreviewCode(env.Code); ok && code != 0 && code != 200 {
		action := env.URL
		if action == "" {
			action = "preview"
		}
		return mapPreviewError(action, code)
	}
	return nil
}

func parsePreviewCode(v any) (int64, bool) {
	if v == nil {
		return 0, false
	}
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case int64:
		return x, true
	case int:
		return int64(x), true
	case string:
		s := strings.TrimSpace(x)
		if s == "" || strings.EqualFold(s, "success") {
			return 0, true
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n, true
		}
	}
	return 0, false
}

func mapPreviewError(action string, code int64) error {
	switch code {
	case 536870953:
		return fmt.Errorf("tvt %s: %w (%w, code 536870953)", action, ErrAuthorityDenied, dahua.ErrNoPermission)
	case 536870931, 536870935:
		return fmt.Errorf("tvt %s: %w (code %d)", action, dahua.ErrChannelOffline, code)
	default:
		return mapNVMSError(action, strconv.FormatInt(code, 10))
	}
}

// extractTVTPreviewAVPayload decodes NVMS-9000's WebSocket binary frame layout
// (matching decoder.js:readStreamFromBuf):
//   - [0:4] uint32-LE flag: 0 => hdrSz = 8, else hdrSz = 16
//   - [4:8] uint32-LE jsonLen
//   - [hdrSz : hdrSz+jsonLen] UTF-8 JSON with url=="/device/preview/data",
//     data.code, and data.live_stream_data=="<off>,<len>"
//   - [hdrSz+jsonLen+off : hdrSz+jsonLen+off+len] inner TVT AV packet bytes
func extractTVTPreviewAVPayload(frame []byte) ([]byte, error) {
	if len(frame) < 8 {
		return nil, nil
	}
	flag := binary.LittleEndian.Uint32(frame[0:4])
	hdrSz := 8
	if flag != 0 {
		hdrSz = 16
	}
	if len(frame) < hdrSz {
		return nil, nil
	}
	jsonLen := int(binary.LittleEndian.Uint32(frame[4:8]))
	// Defensive fallback for "1111" frames that place jsonLen at [8:12].
	if flag == 0x31313131 && (jsonLen < 2 || uint64(hdrSz)+uint64(jsonLen) > uint64(len(frame)) || frame[hdrSz] != '{') {
		altLen := int(binary.LittleEndian.Uint32(frame[8:12]))
		if altLen >= 2 && uint64(hdrSz)+uint64(altLen) <= uint64(len(frame)) && frame[hdrSz] == '{' {
			jsonLen = altLen
		}
	}
	if jsonLen < 2 || uint64(hdrSz)+uint64(jsonLen) > uint64(len(frame)) {
		return nil, nil
	}

	var env previewControlEnvelope
	if err := json.Unmarshal(frame[hdrSz:hdrSz+jsonLen], &env); err != nil {
		return nil, nil
	}
	if code, ok := parsePreviewCode(env.Data.Code); ok && code != 0 && code != 200 {
		return nil, mapPreviewError("preview/data", code)
	}
	if env.URL != "" && env.URL != "/device/preview/data" {
		return nil, nil
	}
	off, length, ok := parseLiveStreamDataRange(env.Data.LiveStreamData)
	if !ok || length <= 0 {
		return nil, nil
	}
	base := uint64(hdrSz) + uint64(jsonLen)
	start := base + uint64(off)
	end := start + uint64(length)
	if end > uint64(len(frame)) {
		return nil, nil
	}
	return frame[start:end], nil
}

func parseLiveStreamDataRange(s string) (off, length int, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0, false
	}
	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		return 0, 0, false
	}
	o, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	l, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || o < 0 || l <= 0 {
		return 0, 0, false
	}
	return o, l, true
}

// --- Inner TVT SHFL AV Packet Parser (libffmpeg.wasm offsets) ---

func (s *RealPlaySession) parseSHFLBuffer(av []byte) {
	for len(av) >= tvtMinAVPacketSize {
		if binary.LittleEndian.Uint32(av[0:4]) != SHFLMagic {
			break
		}

		// StreamHeader [0:44]
		byIsKeyFrame := av[7]
		streamTS := int64(binary.LittleEndian.Uint64(av[28:36]))
		frameIndex := binary.LittleEndian.Uint32(av[36:40])

		// FrameHeader [44:68]
		byFrameType := av[44]
		extLen := int(av[45])
		realLen := int(binary.LittleEndian.Uint32(av[48:52]))
		frameTime := int64(binary.LittleEndian.Uint64(av[60:68]))

		esStart := tvtMinAVPacketSize + extLen
		if esStart > len(av) || realLen <= 0 {
			break
		}
		esEnd := esStart + realLen
		if esEnd > len(av) {
			// Incomplete/truncated packet at tail; do not emit partial garbage.
			break
		}

		ext := av[tvtMinAVPacketSize:esStart]
		es := av[esStart:esEnd]

		switch byFrameType {
		case tvtFrameTypeVideo:
			if f, ok := s.decodeVideoSHFL(byIsKeyFrame != 0, streamTS, frameTime, frameIndex, ext, es); ok {
				s.pending = append(s.pending, f)
			}
		case tvtFrameTypeAudio:
			if f, ok := s.decodeAudioSHFL(streamTS, frameTime, frameIndex, ext, es); ok {
				s.pending = append(s.pending, f)
			}
		case tvtFrameTypePOS:
			// POS / metadata overlay packet — skip cleanly.
		default:
			// Unknown auxiliary packet — skip cleanly.
		}

		av = av[esEnd:]
	}
}

func (s *RealPlaySession) decodeVideoSHFL(hdrKey bool, streamTS, frameTime int64, frameIndex uint32, ext, es []byte) (dahua.MediaFrame, bool) {
	if len(es) == 0 {
		return dahua.MediaFrame{}, false
	}

	var codec dahua.CodecType
	if len(ext) >= 8 {
		fourCC := binary.LittleEndian.Uint32(ext[4:8])
		switch {
		case fourCC == FourCCHEVC:
			codec = dahua.CodecH265
		case fourCC != 0:
			codec = dahua.CodecH264
		}
	}
	if len(ext) >= 12 {
		w := int(binary.LittleEndian.Uint16(ext[8:10]))
		h := int(binary.LittleEndian.Uint16(ext[10:12]))
		if w > 0 && h > 0 {
			s.width = w
			s.height = h
		}
	}

	sniffCodec, hasIDR := sniffTVTAnnexB(es, codec, s.videoCodec)
	if codec == dahua.CodecUnknown {
		codec = sniffCodec
	}
	if codec == dahua.CodecUnknown {
		codec = dahua.CodecH264
	}
	s.videoCodec = codec

	tsMs := s.videoTS.Normalize(frameTime, streamTS)
	s.videoSeq++
	seq := frameIndex
	if seq == 0 {
		seq = s.videoSeq
	}

	payload := make([]byte, len(es))
	copy(payload, es)

	return dahua.MediaFrame{
		Kind:        dahua.FrameVideo,
		Codec:       codec,
		IsKeyframe:  hdrKey || hasIDR,
		Channel:     uint8(s.channel),
		Sequence:    seq,
		PTSMs:       uint16(tsMs & 0xFFFF),
		TimestampMs: tsMs,
		Width:       s.width,
		Height:      s.height,
		Payload:     payload,
	}, true
}

func (s *RealPlaySession) decodeAudioSHFL(streamTS, frameTime int64, frameIndex uint32, ext, es []byte) (dahua.MediaFrame, bool) {
	raw := stripHisiAudioHeader(es)
	if len(raw) == 0 {
		return dahua.MediaFrame{}, false
	}

	if len(ext) >= 2 && ext[1] > 0 {
		s.audioChannels = int(ext[1])
	}
	if len(ext) >= 4 {
		subType := binary.LittleEndian.Uint16(ext[2:4])
		switch subType {
		case tvtAudioSubTypeG711A:
			s.audioCodec = dahua.CodecG711A
		case tvtAudioSubTypeG711U, tvtAudioSubTypePCM:
			s.audioCodec = dahua.CodecG711U
		case tvtAudioSubTypeAAC:
			s.audioCodec = dahua.CodecAAC
		}
	}

	aCodec := s.audioCodec
	sr := s.audioSR
	ch := s.audioChannels

	if adtsSR, adtsCh, ok := parseTVTADTSHeader(raw); ok {
		if aCodec == dahua.CodecUnknown {
			aCodec = dahua.CodecAAC
			s.audioCodec = aCodec
		}
		if sr <= 0 && adtsSR > 0 {
			sr = adtsSR
			s.audioSR = sr
		}
		if ch <= 0 && adtsCh > 0 {
			ch = adtsCh
			s.audioChannels = ch
		}
	}
	if aCodec == dahua.CodecUnknown {
		aCodec = dahua.CodecG711U
	}
	if sr <= 0 {
		sr = 8000
	}
	if ch <= 0 {
		ch = 1
	}
	bps := 8
	if aCodec == dahua.CodecAAC {
		bps = 16
	}

	tsMs := s.audioTS.Normalize(frameTime, streamTS)
	s.audioSeq++
	seq := frameIndex
	if seq == 0 {
		seq = s.audioSeq
	}

	payload := make([]byte, len(raw))
	copy(payload, raw)

	return dahua.MediaFrame{
		Kind:          dahua.FrameAudio,
		Codec:         aCodec,
		IsKeyframe:    false,
		Channel:       uint8(s.channel),
		Sequence:      seq,
		PTSMs:         uint16(tsMs & 0xFFFF),
		TimestampMs:   tsMs,
		SampleRate:    sr,
		Channels:      ch,
		BitsPerSample: bps,
		Payload:       payload,
	}, true
}

// stripHisiAudioHeader removes TVT/Hisilicon's optional 4-byte framing prefix
// (00 01 <len/2 LE> 00) confirmed in libffmpeg.wasm audio_decode. Handles both
// a single framed block and consecutive Hisilicon sub-blocks inside one packet.
func stripHisiAudioHeader(raw []byte) []byte {
	if len(raw) <= 4 || raw[0] != 0x00 || raw[1] != 0x01 {
		return raw
	}
	words := int(binary.LittleEndian.Uint16(raw[2:4]))
	if words <= 0 {
		return raw
	}
	blockLen := words * 2
	if blockLen == len(raw)-4 {
		return raw[4:]
	}
	// Check if raw is an exact concatenation of multiple Hisi audio blocks.
	if 4+blockLen < len(raw) && raw[4+blockLen] == 0x00 && 4+blockLen+1 < len(raw) && raw[4+blockLen+1] == 0x01 {
		var out []byte
		cur := raw
		for len(cur) > 4 && cur[0] == 0x00 && cur[1] == 0x01 {
			w := int(binary.LittleEndian.Uint16(cur[2:4]))
			bl := w * 2
			if w <= 0 || 4+bl > len(cur) {
				return raw
			}
			out = append(out, cur[4:4+bl]...)
			cur = cur[4+bl:]
		}
		if len(cur) == 0 && len(out) > 0 {
			return out
		}
	}
	return raw
}

var tvtADTSSampleRates = [...]int{
	96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050,
	16000, 12000, 11025, 8000, 7350,
}

func parseTVTADTSHeader(b []byte) (sampleRate, channels int, ok bool) {
	if len(b) < 7 || b[0] != 0xFF || (b[1]&0xF6) != 0xF0 {
		return 0, 0, false
	}
	srIdx := int((b[2] >> 2) & 0x0F)
	if srIdx >= len(tvtADTSSampleRates) {
		return 0, 0, false
	}
	ch := int(((b[2] & 0x01) << 2) | ((b[3] >> 6) & 0x03))
	if ch == 0 {
		ch = 1
	}
	return tvtADTSSampleRates[srIdx], ch, true
}

// sniffTVTAnnexB inspects Annex-B start-code NALUs to detect H.265 vs H.264
// when ExtInfo FourCC is absent and to detect IDR/CRA keyframes.
func sniffTVTAnnexB(payload []byte, explicit, cached dahua.CodecType) (dahua.CodecType, bool) {
	codec := explicit
	if codec == dahua.CodecUnknown {
		if vps, sps, _ := fmp4.ExtractH265ParamSets(payload); len(vps) > 0 && len(sps) > 0 {
			codec = dahua.CodecH265
		} else if sps, pps := fmp4.ExtractH264ParamSets(payload); len(sps) > 0 && len(pps) > 0 {
			codec = dahua.CodecH264
		} else if cached != dahua.CodecUnknown {
			codec = cached
		}
	}

	var hasIDR bool
	var sawH265Param, sawH264Param bool

	for i := 0; i+3 < len(payload); {
		scLen := 0
		if payload[i] == 0x00 && payload[i+1] == 0x00 {
			if payload[i+2] == 0x01 {
				scLen = 3
			} else if i+3 < len(payload) && payload[i+2] == 0x00 && payload[i+3] == 0x01 {
				scLen = 4
			}
		}
		if scLen == 0 {
			i++
			continue
		}
		nalPos := i + scLen
		if nalPos >= len(payload) {
			break
		}
		b0 := payload[nalPos]
		switch codec {
		case dahua.CodecH265:
			nt := (b0 >> 1) & 0x3F
			if nt == 19 || nt == 20 || nt == 21 {
				hasIDR = true
			}
		case dahua.CodecH264:
			nt := b0 & 0x1F
			if nt == 5 {
				hasIDR = true
			}
		default:
			nt265 := (b0 >> 1) & 0x3F
			if nt265 == 32 || nt265 == 33 || nt265 == 34 {
				sawH265Param = true
			}
			nt264 := b0 & 0x1F
			if nt264 == 7 || nt264 == 8 {
				sawH264Param = true
			}
		}
		i = nalPos + 1
	}

	if codec == dahua.CodecUnknown {
		switch {
		case sawH265Param && !sawH264Param:
			codec = dahua.CodecH265
		case sawH264Param:
			codec = dahua.CodecH264
		default:
			codec = dahua.CodecH264
		}
		// Re-scan once for IDR under the inferred codec.
		_, hasIDR = sniffTVTAnnexB(payload, codec, codec)
	}
	return codec, hasIDR
}

// tvtTSNormalizer converts TVT's llFrameTime / StreamHeader.timestamp into
// strictly monotonic millisecond timestamps whether the NVR emits microseconds
// (epoch or relative) or milliseconds (epoch or relative).
type tvtTSNormalizer struct {
	defaultStepMs int64
	startTime     time.Time

	initialized bool
	unitKnown   bool
	isMicros    bool
	prevRaw     int64
	lastMs      int64
}

func (n *tvtTSNormalizer) Normalize(frameTime, streamTS int64) int64 {
	step := n.defaultStepMs
	if step <= 0 {
		step = 40
	}
	raw := frameTime
	if raw <= 0 {
		raw = streamTS
	}
	if raw <= 0 {
		var cur int64
		if !n.startTime.IsZero() {
			cur = time.Since(n.startTime).Milliseconds()
		}
		if !n.initialized {
			n.initialized = true
			n.lastMs = cur
			return n.lastMs
		}
		if cur <= n.lastMs {
			cur = n.lastMs + step
		}
		n.lastMs = cur
		return n.lastMs
	}

	if !n.initialized {
		n.initialized = true
		n.prevRaw = raw
		switch {
		case raw >= 1_000_000_000_000_000: // Unix epoch in microseconds
			n.unitKnown = true
			n.isMicros = true
			n.lastMs = raw / 1000
		case raw >= 1_000_000_000_000: // Unix epoch in milliseconds
			n.unitKnown = true
			n.isMicros = false
			n.lastMs = raw
		default:
			// Relative timestamp: wait for frame 2 delta to disambiguate us vs ms.
			n.lastMs = raw
		}
		return n.lastMs
	}

	deltaRaw := raw - n.prevRaw
	n.prevRaw = raw

	if !n.unitKnown && deltaRaw > 0 {
		if deltaRaw >= 5000 && deltaRaw <= 10_000_000 {
			n.isMicros = true
			n.unitKnown = true
		} else if deltaRaw < 5000 {
			n.isMicros = false
			n.unitKnown = true
		}
	}

	var deltaMs int64
	switch {
	case deltaRaw == 0:
		deltaMs = 0
	case deltaRaw < 0:
		deltaMs = step
	case n.isMicros:
		deltaMs = deltaRaw / 1000
		if deltaMs <= 0 {
			deltaMs = 1
		}
	default:
		deltaMs = deltaRaw
	}
	if deltaMs > 10_000 {
		deltaMs = step
	}

	n.lastMs += deltaMs
	return n.lastMs
}

func newTVTTaskUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0F) | 0x40 // version 4
	b[8] = (b[8] & 0x3F) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("{%08x-%04x-%04x-%04x-%012x}",
		binary.BigEndian.Uint32(b[0:4]),
		binary.BigEndian.Uint16(b[4:6]),
		binary.BigEndian.Uint16(b[6:8]),
		binary.BigEndian.Uint16(b[8:10]),
		b[10:16],
	)
}

func randomNonce31() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return binary.LittleEndian.Uint32(b[:]) & 0x7FFFFFFF
}

// --- Plane 2 Helper: ONVIF SetSynchronizationPoint ---

// SetSynchronizationPointONVIF requests an immediate IDR keyframe via ONVIF
// Media2 (tr2:SetSynchronizationPoint) with automatic fallback to Media1
// (trt:SetSynchronizationPoint) for 0-based channel0 and stream.
//
// Profile token resolution explicitly matches Profile_<ch1>_<stream> so TVT
// NVRs that return Profile_10_0 alphabetically before Profile_1_0 always target
// the exact requested channel and stream.
func (c *Client) SetSynchronizationPointONVIF(ctx context.Context, channel0, stream int) error {
	if c == nil {
		return fmt.Errorf("tvt onvif SetSynchronizationPoint: nil client: %w", ErrInvalidParam)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ch1 := channel0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	if stream < 0 {
		stream = 0
	}

	profToken := c.resolveONVIFProfileToken(ctx, ch1, stream)

	body2 := fmt.Sprintf(`<tr2:SetSynchronizationPoint><tr2:ProfileToken>%s</tr2:ProfileToken></tr2:SetSynchronizationPoint>`,
		xmlEscapeText(profToken))
	_, err2 := c.soapCallPaths(ctx, onvifMedia2Paths, body2)
	if err2 == nil {
		return nil
	}
	if errors.Is(err2, ErrAuthFailed) || ctx.Err() != nil {
		return err2
	}

	body1 := fmt.Sprintf(`<trt:SetSynchronizationPoint><trt:ProfileToken>%s</trt:ProfileToken></trt:SetSynchronizationPoint>`,
		xmlEscapeText(profToken))
	_, err1 := c.soapCallPaths(ctx, onvifMedia1Paths, body1)
	if err1 == nil {
		return nil
	}
	if errors.Is(err1, ErrUnsupported) {
		return err1
	}
	if errors.Is(err2, ErrUnsupported) && isONVIFNotFoundErr(err1) {
		return err2
	}
	if isONVIFNotFoundErr(err2) && isONVIFNotFoundErr(err1) {
		return fmt.Errorf("%w: %v", ErrUnsupported, err1)
	}
	return err1
}

// SetSynchronizationPointONVIF is a standalone helper that sends ONVIF
// SetSynchronizationPoint using RealPlayOptions (honoring UseHTTPS, Port,
// credentials, Timeout, and DialContext).
func SetSynchronizationPointONVIF(ctx context.Context, opts RealPlayOptions, channel0, stream int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	to := opts.Timeout
	if to <= 0 {
		to = defaultONVIFSyncTimeout
	}
	reqCtx := ctx
	var cancel context.CancelFunc
	if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > to {
		reqCtx, cancel = context.WithTimeout(ctx, to)
		defer cancel()
	}

	cli, err := newRealPlayClient(opts, to)
	if err != nil {
		return err
	}
	return cli.SetSynchronizationPointONVIF(reqCtx, channel0, stream)
}

func (c *Client) resolveONVIFProfileToken(ctx context.Context, ch1, stream int) string {
	var tokens []string
	if data, err := c.soapCallPaths(ctx, onvifMedia2Paths, `<tr2:GetProfiles/>`); err == nil {
		tokens = parseONVIFProfileTokens(data)
	}
	if len(tokens) == 0 {
		if data, err := c.soapCallPaths(ctx, onvifMedia1Paths, `<trt:GetProfiles/>`); err == nil {
			tokens = parseONVIFProfileTokens(data)
		}
	}
	return matchONVIFProfileToken(tokens, ch1, stream)
}

func parseONVIFProfileTokens(data []byte) []string {
	var env struct {
		Body struct {
			Resp struct {
				Profiles []struct {
					Token string `xml:"token,attr"`
				} `xml:"Profiles"`
			} `xml:"GetProfilesResponse"`
		} `xml:"Body"`
	}
	if xml.Unmarshal(data, &env) != nil || len(env.Body.Resp.Profiles) == 0 {
		return nil
	}
	out := make([]string, 0, len(env.Body.Resp.Profiles))
	for _, p := range env.Body.Resp.Profiles {
		if tok := strings.TrimSpace(p.Token); tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

// matchONVIFProfileToken resolves the exact ONVIF profile token for (ch1, stream).
// CRITICAL TVT quirk: GetProfiles returns Profile_10_0 before Profile_1_0
// alphabetically, so this explicitly matches Profile_<ch1>_<stream> rather than
// prefix or list index.
func matchONVIFProfileToken(tokens []string, ch1, stream int) string {
	want := fmt.Sprintf("Profile_%d_%d", ch1, stream)
	hasTVTStyle := false

	for _, tok := range tokens {
		if strings.EqualFold(tok, want) {
			return tok
		}
		if onvifProfileRe.MatchString(tok) {
			hasTVTStyle = true
		}
	}
	for _, tok := range tokens {
		if m := onvifProfileRe.FindStringSubmatch(tok); len(m) == 3 {
			pCh, _ := strconv.Atoi(m[1])
			pSt, _ := strconv.Atoi(m[2])
			if pCh == ch1 && pSt == stream {
				return tok
			}
		}
	}
	if hasTVTStyle || len(tokens) == 0 {
		return want
	}
	// Non-TVT profile naming fallback (e.g. generic IPC profile tokens).
	var chTokens []string
	for _, tok := range tokens {
		if onvifParseChannelToken(tok) == ch1 {
			chTokens = append(chTokens, tok)
		}
	}
	if stream >= 0 && stream < len(chTokens) {
		return chTokens[stream]
	}
	if len(chTokens) > 0 {
		return chTokens[0]
	}
	return want
}
