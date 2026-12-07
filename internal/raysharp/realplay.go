package raysharp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/tls"
	"encoding/binary"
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

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const (
	// DefaultHTTPPort is the default Raysharp HTTP web/API port.
	DefaultHTTPPort = 80
	// DefaultHTTPSPort is the default Raysharp HTTPS web/API port.
	DefaultHTTPSPort = 443
	// DefaultRTSPPort is the default Raysharp RTSP streaming port.
	DefaultRTSPPort = 554

	defaultRealPlayTimeout     = 10 * time.Second
	defaultRealPlayReadTimeout = 15 * time.Second
	defaultRealPlayHeartbeat   = 25 * time.Second

	maxFMP4BoxPayloadBytes = 8 << 20 // 8 MiB safety cap per ISO BMFF box
	maxPreMoovBoxes        = 16
	maxTRUNSamples         = 4096
)

var (
	// ErrEncryptedStream is returned when a Raysharp fMP4 fragment carries
	// an encrypted RSFmB/RSFmC/RSFmJ/RSFmK free box without KI key material.
	ErrEncryptedStream = errors.New("raysharp: encrypted fMP4 stream missing KI decryption key")

	// ErrSessionClosed is returned when operating on a closed RealPlaySession.
	ErrSessionClosed = errors.New("raysharp: realplay session closed")

	annexBStartCode = []byte{0x00, 0x00, 0x00, 0x01}
)

// RealPlayOptions configures OpenRealPlay for Raysharp's native HTTP chunked
// low-latency fragmented MP4 (/live.mp4) realtime streaming protocol.
type RealPlayOptions struct {
	Host              string
	Port              int
	UseHTTPS          bool
	User              string
	Password          string
	Timeout           time.Duration
	ReadTimeout       time.Duration
	HeartbeatInterval time.Duration
	DialContext       func(ctx context.Context, network, addr string) (net.Conn, error)
	IsNVR             bool
	RTSPPort          int
}

// BuildLiveMP4Path builds Raysharp's native HTTP chunked fMP4 live path.
//
// Channel invariant: channel is ALWAYS 0-based on BOTH NVR and IPC
// (channel=0 is CH1, channel=2 is CH3). stream is 0=Main, 1=Sub, 2=Mobile.
func BuildLiveMP4Path(channel0, stream int) string {
	if channel0 < 0 {
		channel0 = 0
	}
	if stream < 0 {
		stream = 0
	}
	if stream > 2 {
		stream = 2
	}
	return fmt.Sprintf("/live.mp4?channel=%d&type=%d&chrome=1", channel0, stream)
}

// BuildRTSPLivePath constructs the Raysharp RTSP live path and query string:
//
//	/rtsp/streaming?channel=<1..N>&subtype=<0|1|2>
//
// Unlike /live.mp4 (0-based), Raysharp RTSP uses 1-based channel indices
// (channel=1 for CH1 / standalone IPC; channel=1..N on NVR).
func BuildRTSPLivePath(isNVR bool, channel1Based, stream int) string {
	ch1 := channel1Based
	if ch1 <= 0 {
		ch1 = 1
	}
	_ = isNVR // Raysharp uses /rtsp/streaming?channel=<1..N>&subtype=<st> on both IPC (ch1=1) and NVR (ch1=1..N).
	if stream < 0 {
		stream = 0
	}
	if stream > 2 {
		stream = 2
	}
	return fmt.Sprintf("/rtsp/streaming?channel=%d&subtype=%d", ch1, stream)
}

// BuildRTSPLiveURL constructs a full Raysharp RTSP live stream URL with
// optional credentials and custom RTSP port (default 554).
func BuildRTSPLiveURL(host string, rtspPort int, user, pass string, isNVR bool, channel1Based, stream int) string {
	if rtspPort <= 0 {
		rtspPort = DefaultRTSPPort
	}
	pathAndQuery := BuildRTSPLivePath(isNVR, channel1Based, stream)
	pathOnly, rawQuery, _ := strings.Cut(pathAndQuery, "?")
	u := &url.URL{
		Scheme:   "rtsp",
		Host:     net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(rtspPort)),
		Path:     pathOnly,
		RawQuery: rawQuery,
	}
	if user != "" {
		u.User = url.UserPassword(user, pass)
	}
	return u.String()
}

// RealPlaySession streams live video and audio frames demuxed from Raysharp's
// HTTP chunked fragmented MP4 endpoint (/live.mp4) into dahua.MediaFrame units.
type RealPlaySession struct {
	client     *Client
	ownsClient bool
	channel0   int
	stream     int

	streamTr     *http.Transport
	streamCancel context.CancelFunc
	respBody     io.ReadCloser
	br           *bufio.Reader

	connMu      sync.Mutex
	streamConn  net.Conn
	readTimeout time.Duration

	demux   *fmp4StreamDemuxer
	pending []dahua.MediaFrame

	kaCtx    context.Context
	kaCancel context.CancelFunc
	stopCh   chan struct{}
	kaWG     sync.WaitGroup

	closed    atomic.Bool
	closeOnce sync.Once
}

// OpenRealPlay authenticates with a Raysharp NVR or IP camera and opens a
// native low-latency HTTP chunked fMP4 (/live.mp4) live stream.
//
// channel0 is ALWAYS 0-based on both NVR and IPC (0=CH1, 2=CH3).
// stream is 0=Main HD, 1=Sub SD, 2=Mobile.
func OpenRealPlay(ctx context.Context, opts RealPlayOptions, channel0, stream int) (*RealPlaySession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, fmt.Errorf("raysharp realplay: empty host: %w", ErrInvalidParam)
	}
	port := opts.Port
	if port <= 0 {
		if opts.UseHTTPS {
			port = DefaultHTTPSPort
		} else {
			port = DefaultHTTPPort
		}
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultRealPlayTimeout
	}

	cli := NewWithTLS(host, port, opts.UseHTTPS, opts.User, opts.Password, timeout)
	if opts.DialContext != nil {
		cli.SetDialContext(opts.DialContext)
	}

	sess, err := cli.openRealPlay(ctx, channel0, stream, opts.ReadTimeout, opts.HeartbeatInterval, true)
	if err != nil {
		_ = cli.Close()
		return nil, err
	}
	return sess, nil
}

// OpenRealPlay opens a native HTTP chunked fMP4 (/live.mp4) live stream using
// this Client's authenticated session. Closing the returned session leaves the
// parent Client logged in.
func (c *Client) OpenRealPlay(ctx context.Context, channel0, stream int) (*RealPlaySession, error) {
	if c == nil {
		return nil, fmt.Errorf("raysharp realplay: nil client: %w", ErrInvalidParam)
	}
	return c.openRealPlay(ctx, channel0, stream, 0, 0, false)
}

func (c *Client) openRealPlay(ctx context.Context, channel0, stream int, readTimeout, hbInterval time.Duration, ownsClient bool) (*RealPlaySession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if channel0 < 0 {
		channel0 = 0
	}
	if stream < 0 {
		stream = 0
	}
	if stream > 2 {
		stream = 2
	}

	hsTimeout := c.timeout
	if hsTimeout <= 0 {
		hsTimeout = defaultRealPlayTimeout
	}
	if readTimeout <= 0 {
		readTimeout = defaultRealPlayReadTimeout
	}
	if hbInterval <= 0 {
		hbInterval = defaultRealPlayHeartbeat
	}

	hsCtx, hsCancel := context.WithTimeout(ctx, hsTimeout)
	defer hsCancel()

	// Ensure authenticated session (Digest MD5/SHA-256 -> Cookie + X-csrftoken).
	cookie, csrf, ki, loggedIn := c.SessionCredentials()
	if !loggedIn {
		if err := c.Login(hsCtx); err != nil {
			return nil, err
		}
		cookie, csrf, ki, _ = c.SessionCredentials()
	}

	streamURL := c.BaseURL() + BuildLiveMP4Path(channel0, stream)
	useHTTPS := strings.HasPrefix(strings.ToLower(streamURL), "https://")

	var (
		connMu     sync.Mutex
		streamConn net.Conn
	)

	baseDial := c.dialContextFunc()
	if baseDial == nil {
		baseDial = proxy.DialContextWithTimeoutFunc(hsTimeout)
	}

	newStreamTransport := func() *http.Transport {
		tr := &http.Transport{
			Proxy:                 nil,
			DisableKeepAlives:     true,
			DisableCompression:    true,
			TLSHandshakeTimeout:   hsTimeout,
			ResponseHeaderTimeout: hsTimeout,
			DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := baseDial(dctx, network, addr)
				if err != nil {
					return nil, err
				}
				if tc, ok := conn.(*net.TCPConn); ok {
					_ = tc.SetNoDelay(true)
				}
				connMu.Lock()
				streamConn = conn
				connMu.Unlock()
				return conn, nil
			},
		}
		if useHTTPS {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // self-signed camera certs
		}
		return tr
	}

	// Session-lifetime context: MUST NOT be bound to hsCtx, otherwise cancelling
	// hsCtx on OpenRealPlay return would kill the long-lived chunked body!
	streamCtx, streamCancel := context.WithCancel(context.Background())

	// Tie hsCtx cancellation to streamCancel ONLY during the handshake phase.
	stopHSCancel := context.AfterFunc(hsCtx, func() {
		streamCancel()
		connMu.Lock()
		if streamConn != nil {
			_ = streamConn.SetDeadline(time.Now())
		}
		connMu.Unlock()
	})

	cleanupOnErr := func(body io.ReadCloser, tr *http.Transport) {
		stopHSCancel()
		streamCancel()
		if body != nil {
			_ = body.Close()
		}
		if tr != nil {
			tr.CloseIdleConnections()
		}
	}

	var (
		resp     *http.Response
		streamTr *http.Transport
	)

	for attempt := 0; attempt < 2; attempt++ {
		if hsCtx.Err() != nil {
			cleanupOnErr(nil, streamTr)
			return nil, hsCtx.Err()
		}
		streamTr = newStreamTransport()
		streamClient := &http.Client{
			Timeout:   0, // Streaming client MUST have Timeout: 0!
			Transport: streamTr,
		}

		req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, streamURL, nil)
		if err != nil {
			cleanupOnErr(nil, streamTr)
			return nil, err
		}
		req.Header.Set("Accept", "*/*")
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		if csrf != "" {
			req.Header.Set("X-csrftoken", csrf)
		}

		r, err := streamClient.Do(req)
		if err != nil {
			cleanupOnErr(nil, streamTr)
			if hsCtx.Err() != nil {
				return nil, fmt.Errorf("raysharp live.mp4: %w", hsCtx.Err())
			}
			return nil, fmt.Errorf("raysharp live.mp4 request failed: %w", err)
		}

		if r.StatusCode == http.StatusUnauthorized && attempt == 0 {
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 4096))
			_ = r.Body.Close()
			streamTr.CloseIdleConnections()
			if lerr := c.Login(hsCtx); lerr != nil {
				cleanupOnErr(nil, nil)
				return nil, lerr
			}
			cookie, csrf, ki, _ = c.SessionCredentials()
			continue
		}

		if r.StatusCode != http.StatusOK {
			snippet, _ := io.ReadAll(io.LimitReader(r.Body, 1024))
			cleanupOnErr(r.Body, streamTr)
			return nil, &APIError{
				Path:       "live.mp4",
				HTTPStatus: r.StatusCode,
				Reason:     strings.TrimSpace(string(snippet)),
			}
		}

		// Reject obvious JSON/HTML error replies returned with HTTP 200.
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if strings.HasPrefix(ct, "application/json") || strings.HasPrefix(ct, "text/html") || strings.HasPrefix(ct, "text/plain") {
			snippet, _ := io.ReadAll(io.LimitReader(r.Body, 1024))
			cleanupOnErr(r.Body, streamTr)
			return nil, fmt.Errorf("raysharp live.mp4 unexpected content-type %q: %s", ct, strings.TrimSpace(string(snippet)))
		}

		resp = r
		break
	}

	if resp == nil {
		cleanupOnErr(nil, streamTr)
		return nil, fmt.Errorf("raysharp live.mp4: no response received")
	}

	// Bound ftyp+moov init parsing by hsCtx deadline.
	if dl, ok := hsCtx.Deadline(); ok {
		connMu.Lock()
		if streamConn != nil {
			_ = streamConn.SetReadDeadline(dl)
		}
		connMu.Unlock()
	}

	br := bufio.NewReaderSize(resp.Body, 64*1024)
	demux := newFMP4StreamDemuxer(channel0, ki)

	moovParsed := false
	for i := 0; i < maxPreMoovBoxes && !moovParsed; i++ {
		box, err := readFMP4Box(br)
		if err != nil {
			cleanupOnErr(resp.Body, streamTr)
			if hsCtx.Err() != nil {
				return nil, fmt.Errorf("raysharp live.mp4 init: %w", hsCtx.Err())
			}
			return nil, fmt.Errorf("raysharp live.mp4 init box read: %w", err)
		}
		switch box.boxType {
		case "ftyp", "free", "skip", "wide", "styp":
			continue
		case "moov":
			if err := demux.parseMoov(box.payload); err != nil {
				cleanupOnErr(resp.Body, streamTr)
				return nil, fmt.Errorf("raysharp live.mp4 moov parse: %w", err)
			}
			moovParsed = true
		default:
			// Ignore benign leading metadata boxes, but abort if a media box
			// arrives before moov (corrupt/unsupported stream).
			if box.boxType == "moof" || box.boxType == "mdat" {
				cleanupOnErr(resp.Body, streamTr)
				return nil, fmt.Errorf("raysharp live.mp4: unexpected %q before moov", box.boxType)
			}
		}
	}

	if !moovParsed || len(demux.tracks) == 0 {
		cleanupOnErr(resp.Body, streamTr)
		return nil, fmt.Errorf("raysharp live.mp4: missing valid moov initialization segment")
	}

	// Disarm handshake cancellation hook; if it already fired concurrently, abort cleanly.
	if !stopHSCancel() {
		cleanupOnErr(resp.Body, streamTr)
		if hsCtx.Err() != nil {
			return nil, hsCtx.Err()
		}
		return nil, context.Canceled
	}

	// Clear handshake deadline before entering continuous streaming mode.
	connMu.Lock()
	activeConn := streamConn
	if activeConn != nil {
		_ = activeConn.SetReadDeadline(time.Time{})
	}
	connMu.Unlock()

	kaCtx, kaCancel := context.WithCancel(context.Background())
	sess := &RealPlaySession{
		client:       c,
		ownsClient:   ownsClient,
		channel0:     channel0,
		stream:       stream,
		streamTr:     streamTr,
		streamCancel: streamCancel,
		respBody:     resp.Body,
		br:           br,
		streamConn:   activeConn,
		readTimeout:  readTimeout,
		demux:        demux,
		kaCtx:        kaCtx,
		kaCancel:     kaCancel,
		stopCh:       make(chan struct{}),
	}

	sess.kaWG.Add(1)
	go sess.keepaliveLoop(hbInterval)
	return sess, nil
}

func (s *RealPlaySession) keepaliveLoop(interval time.Duration) {
	defer s.kaWG.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			if s.closed.Load() {
				return
			}
			hbCtx, hbCancel := context.WithTimeout(s.kaCtx, 5*time.Second)
			_, _ = s.client.Call(hbCtx, "Login/Heartbeat", map[string]any{})
			hbCancel()
		}
	}
}

// ReadFrame reads the next demuxed video (Annex-B H.264/H.265) or audio
// (G.711A/G.711U/AAC/PCM) MediaFrame from the live fMP4 stream.
func (s *RealPlaySession) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if ctx == nil {
		ctx = context.Background()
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

		dl := time.Now().Add(s.readTimeout)
		if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
			dl = cdl.Add(5 * time.Millisecond)
		}

		s.connMu.Lock()
		if s.closed.Load() {
			s.connMu.Unlock()
			return dahua.MediaFrame{}, io.EOF
		}
		if s.streamConn != nil {
			_ = s.streamConn.SetReadDeadline(dl)
		}
		s.connMu.Unlock()

		stopCancel := context.AfterFunc(ctx, func() {
			s.connMu.Lock()
			if s.streamConn != nil {
				_ = s.streamConn.SetReadDeadline(time.Now())
			}
			s.connMu.Unlock()
		})

		box, err := readFMP4Box(s.br)
		stopCancel()

		s.connMu.Lock()
		if !s.closed.Load() && s.streamConn != nil {
			_ = s.streamConn.SetReadDeadline(time.Time{})
		}
		s.connMu.Unlock()

		if err != nil {
			if s.closed.Load() {
				return dahua.MediaFrame{}, io.EOF
			}
			if ctx.Err() != nil {
				return dahua.MediaFrame{}, ctx.Err()
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return dahua.MediaFrame{}, io.EOF
			}
			return dahua.MediaFrame{}, fmt.Errorf("raysharp live.mp4 read: %w", err)
		}

		frames, derr := s.demux.handleBox(box)
		if derr != nil {
			return dahua.MediaFrame{}, derr
		}
		if len(frames) > 0 {
			if len(frames) > 1 {
				s.pending = append(s.pending, frames[1:]...)
			}
			return frames[0], nil
		}
	}
}

// MakeKeyFrame is a no-op returning nil: Raysharp HTTP API has no ForceIFrame
// endpoint and /live.mp4 always starts with an immediate IDR keyframe (seq=1).
func (s *RealPlaySession) MakeKeyFrame() error {
	return nil
}

// Close stops the background Login/Heartbeat goroutine, tears down the active
// HTTP chunked stream, and logs out if OpenRealPlay created its own Client.
func (s *RealPlaySession) Close() error {
	var firstErr error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		close(s.stopCh)
		if s.kaCancel != nil {
			s.kaCancel()
		}
		if s.streamCancel != nil {
			s.streamCancel()
		}
		s.connMu.Lock()
		if s.streamConn != nil {
			_ = s.streamConn.SetDeadline(time.Now())
		}
		s.connMu.Unlock()

		if s.respBody != nil {
			if err := s.respBody.Close(); err != nil {
				firstErr = err
			}
		}
		if s.streamTr != nil {
			s.streamTr.CloseIdleConnections()
		}
		s.kaWG.Wait()

		if s.ownsClient && s.client != nil {
			if err := s.client.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	})
	return firstErr
}

// --- Pure-Go Streaming ISO BMFF fMP4 Box Demuxer ---

type rawFMP4Box struct {
	boxType    string
	headerSize int
	payload    []byte
}

func readFMP4Box(r io.Reader) (rawFMP4Box, error) {
	var hdr [8]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return rawFMP4Box{}, err
	}
	size32 := binary.BigEndian.Uint32(hdr[0:4])
	boxType := string(hdr[4:8])

	headerSize := 8
	var payloadSize uint64
	switch size32 {
	case 0:
		return rawFMP4Box{}, fmt.Errorf("raysharp fmp4: unbounded box %q (size=0) unsupported in live stream", boxType)
	case 1:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return rawFMP4Box{}, err
		}
		large := binary.BigEndian.Uint64(ext[:])
		if large < 16 {
			return rawFMP4Box{}, fmt.Errorf("raysharp fmp4: invalid largesize %d for box %q", large, boxType)
		}
		headerSize = 16
		payloadSize = large - 16
	default:
		if size32 < 8 {
			return rawFMP4Box{}, fmt.Errorf("raysharp fmp4: invalid box size %d for %q", size32, boxType)
		}
		payloadSize = uint64(size32 - 8)
	}

	if payloadSize > maxFMP4BoxPayloadBytes {
		return rawFMP4Box{}, fmt.Errorf("raysharp fmp4: box %q payload %d exceeds %d-byte safety limit", boxType, payloadSize, maxFMP4BoxPayloadBytes)
	}

	payload := make([]byte, payloadSize)
	if payloadSize > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return rawFMP4Box{}, err
		}
	}
	return rawFMP4Box{
		boxType:    boxType,
		headerSize: headerSize,
		payload:    payload,
	}, nil
}

func walkFMP4Boxes(data []byte, fn func(boxType string, payload []byte) error) error {
	pos := 0
	for pos+8 <= len(data) {
		size32 := binary.BigEndian.Uint32(data[pos : pos+4])
		boxType := string(data[pos+4 : pos+8])
		hdrLen := 8
		var total uint64
		switch size32 {
		case 0:
			total = uint64(len(data) - pos)
		case 1:
			if pos+16 > len(data) {
				return fmt.Errorf("truncated extended box %q", boxType)
			}
			total = binary.BigEndian.Uint64(data[pos+8 : pos+16])
			hdrLen = 16
		default:
			total = uint64(size32)
		}
		if total < uint64(hdrLen) || total > uint64(len(data)-pos) {
			return fmt.Errorf("invalid child box %q size %d (remaining %d)", boxType, total, len(data)-pos)
		}
		payload := data[pos+hdrLen : pos+int(total)]
		if err := fn(boxType, payload); err != nil {
			return err
		}
		pos += int(total)
	}
	return nil
}

type fmp4Track struct {
	id         uint32
	kind       dahua.FrameKind
	codec      dahua.CodecType
	timescale  uint32
	width      int
	height     int
	fps        int
	nalLenSize int

	vps [][]byte
	sps [][]byte
	pps [][]byte

	sampleRate int
	channels   int

	// Defaults from mvex/trex (fallback when tfhd/trun omits them).
	trexDuration uint32
	trexSize     uint32
	trexFlags    uint32
	hasTrexFlags bool
}

type fmp4SampleMeta struct {
	trackID    uint32
	seq        uint32
	decodeTime uint64
	duration   uint32
	size       uint32
	flags      uint32
	hasFlags   bool
	dataOffset int32
	hasOffset  bool
	trunIndex  int // index within this trun (0 = first sample of trun)
}

type fmp4PendingFragment struct {
	moofTotalSize int
	freeTotalSize int
	samples       []fmp4SampleMeta
}

type rsFreeCryptoEntry struct {
	tag      string // "RSFmB", "RSFmC", "RSFmJ", "RSFmK", or unencrypted "RSFmA"/"RSFmI"/etc.
	ivSuffix [8]byte
}

type fmp4StreamDemuxer struct {
	channel0 int
	tracks   map[uint32]*fmp4Track

	hasKI    bool
	kiKey    [32]byte
	kiIVPref [8]byte

	pendingFrag *fmp4PendingFragment
	pendingFree []rsFreeCryptoEntry
}

func newFMP4StreamDemuxer(channel0 int, ki string) *fmp4StreamDemuxer {
	d := &fmp4StreamDemuxer{
		channel0: channel0,
		tracks:   make(map[uint32]*fmp4Track),
	}
	if ki != "" {
		d.setKI(ki)
	}
	return d
}

func (d *fmp4StreamDemuxer) setKI(ki string) {
	raw, err := decodeBase64URLRaw(ki)
	if err != nil || len(raw) < 40 {
		// Also support callers supplying raw >=40-byte key+iv material directly.
		if len(ki) >= 40 {
			raw = []byte(ki)
		} else {
			return
		}
	}
	copy(d.kiKey[:], raw[0:32])
	copy(d.kiIVPref[:], raw[32:40])
	d.hasKI = true
}

func (d *fmp4StreamDemuxer) parseMoov(payload []byte) error {
	tracks := make(map[uint32]*fmp4Track)
	type trexDefaults struct {
		dur   uint32
		size  uint32
		flags uint32
	}
	trexMap := make(map[uint32]trexDefaults)

	err := walkFMP4Boxes(payload, func(boxType string, body []byte) error {
		switch boxType {
		case "trak":
			tr, err := parseTrakBox(body)
			if err == nil && tr != nil && tr.id != 0 {
				tracks[tr.id] = tr
			}
		case "mvex":
			_ = walkFMP4Boxes(body, func(ct string, cb []byte) error {
				if ct == "trex" && len(cb) >= 24 {
					// FullBox: 4B ver/flags, 4B track_id, 4B default_sample_description_index,
					// 4B default_sample_duration, 4B default_sample_size, 4B default_sample_flags.
					tid := binary.BigEndian.Uint32(cb[4:8])
					trexMap[tid] = trexDefaults{
						dur:   binary.BigEndian.Uint32(cb[12:16]),
						size:  binary.BigEndian.Uint32(cb[16:20]),
						flags: binary.BigEndian.Uint32(cb[20:24]),
					}
				}
				return nil
			})
		}
		return nil
	})
	if err != nil {
		return err
	}
	for tid, td := range trexMap {
		if tr, ok := tracks[tid]; ok {
			tr.trexDuration = td.dur
			tr.trexSize = td.size
			tr.trexFlags = td.flags
			tr.hasTrexFlags = true
		}
	}
	if len(tracks) == 0 {
		return errors.New("moov contains no supported video/audio tracks")
	}
	d.tracks = tracks
	return nil
}

func parseTrakBox(payload []byte) (*fmp4Track, error) {
	tr := &fmp4Track{
		timescale:  1000,
		nalLenSize: 4,
	}
	var handler string
	var stsdPayload []byte

	err := walkFMP4Boxes(payload, func(boxType string, body []byte) error {
		switch boxType {
		case "tkhd":
			parseTKHDBox(body, tr)
		case "mdia":
			_ = walkFMP4Boxes(body, func(mt string, mb []byte) error {
				switch mt {
				case "mdhd":
					parseMDHDBox(mb, tr)
				case "hdlr":
					if len(mb) >= 12 {
						handler = string(mb[8:12])
					}
				case "minf":
					_ = walkFMP4Boxes(mb, func(nt string, nb []byte) error {
						if nt == "stbl" {
							_ = walkFMP4Boxes(nb, func(st string, sb []byte) error {
								if st == "stsd" {
									stsdPayload = sb
								}
								return nil
							})
						}
						return nil
					})
				}
				return nil
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	switch handler {
	case "vide":
		tr.kind = dahua.FrameVideo
		if len(stsdPayload) >= 8 {
			parseVideoSTSD(stsdPayload[8:], tr)
		}
	case "soun":
		tr.kind = dahua.FrameAudio
		if len(stsdPayload) >= 8 {
			parseAudioSTSD(stsdPayload[8:], tr)
		}
	default:
		return nil, nil
	}
	return tr, nil
}

func parseTKHDBox(body []byte, tr *fmp4Track) {
	if len(body) < 4 {
		return
	}
	ver := body[0]
	if ver == 0 && len(body) >= 84 {
		tr.id = binary.BigEndian.Uint32(body[12:16])
		tr.width = int(binary.BigEndian.Uint32(body[76:80]) >> 16)
		tr.height = int(binary.BigEndian.Uint32(body[80:84]) >> 16)
	} else if ver == 1 && len(body) >= 96 {
		tr.id = binary.BigEndian.Uint32(body[20:24])
		tr.width = int(binary.BigEndian.Uint32(body[88:92]) >> 16)
		tr.height = int(binary.BigEndian.Uint32(body[92:96]) >> 16)
	}
}

func parseMDHDBox(body []byte, tr *fmp4Track) {
	if len(body) < 4 {
		return
	}
	ver := body[0]
	var ts uint32
	if ver == 0 && len(body) >= 16 {
		ts = binary.BigEndian.Uint32(body[12:16])
	} else if ver == 1 && len(body) >= 24 {
		ts = binary.BigEndian.Uint32(body[20:24])
	}
	if ts > 0 {
		tr.timescale = ts
	}
}

func parseVideoSTSD(entries []byte, tr *fmp4Track) {
	_ = walkFMP4Boxes(entries, func(fourCC string, body []byte) error {
		if len(body) < 78 {
			return nil
		}
		if tr.width == 0 {
			tr.width = int(binary.BigEndian.Uint16(body[24:26]))
		}
		if tr.height == 0 {
			tr.height = int(binary.BigEndian.Uint16(body[26:28]))
		}
		switch fourCC {
		case "avc1", "avc3":
			tr.codec = dahua.CodecH264
			_ = walkFMP4Boxes(body[78:], func(ct string, cb []byte) error {
				if ct == "avcC" {
					parseAVCC(cb, tr)
				}
				return nil
			})
		case "hvc1", "hev1":
			tr.codec = dahua.CodecH265
			_ = walkFMP4Boxes(body[78:], func(ct string, cb []byte) error {
				if ct == "hvcC" {
					parseHVCC(cb, tr)
				}
				return nil
			})
		}
		return nil
	})
}

func parseAVCC(avcC []byte, tr *fmp4Track) {
	// ISO/IEC 14496-15 §5.2.4.1 AVCDecoderConfigurationRecord
	if len(avcC) < 7 {
		return
	}
	tr.nalLenSize = int(avcC[4]&0x03) + 1
	numSPS := int(avcC[5] & 0x1F)
	pos := 6
	for i := 0; i < numSPS; i++ {
		if pos+2 > len(avcC) {
			return
		}
		n := int(binary.BigEndian.Uint16(avcC[pos : pos+2]))
		pos += 2
		if pos+n > len(avcC) {
			return
		}
		if n > 0 {
			tr.sps = append(tr.sps, append([]byte(nil), avcC[pos:pos+n]...))
		}
		pos += n
	}
	if pos >= len(avcC) {
		return
	}
	numPPS := int(avcC[pos])
	pos++
	for i := 0; i < numPPS; i++ {
		if pos+2 > len(avcC) {
			return
		}
		n := int(binary.BigEndian.Uint16(avcC[pos : pos+2]))
		pos += 2
		if pos+n > len(avcC) {
			return
		}
		if n > 0 {
			tr.pps = append(tr.pps, append([]byte(nil), avcC[pos:pos+n]...))
		}
		pos += n
	}
}

func parseHVCC(hvcC []byte, tr *fmp4Track) {
	// ISO/IEC 14496-15 §8.3.3.1 HEVCDecoderConfigurationRecord
	if len(hvcC) < 23 {
		return
	}
	tr.nalLenSize = int(hvcC[21]&0x03) + 1
	numArrays := int(hvcC[22])
	pos := 23
	for i := 0; i < numArrays; i++ {
		if pos+3 > len(hvcC) {
			return
		}
		nalType := hvcC[pos] & 0x3F
		numNalus := int(binary.BigEndian.Uint16(hvcC[pos+1 : pos+3]))
		pos += 3
		for j := 0; j < numNalus; j++ {
			if pos+2 > len(hvcC) {
				return
			}
			n := int(binary.BigEndian.Uint16(hvcC[pos : pos+2]))
			pos += 2
			if pos+n > len(hvcC) {
				return
			}
			if n > 0 {
				naluCopy := append([]byte(nil), hvcC[pos:pos+n]...)
				switch nalType {
				case 32:
					tr.vps = append(tr.vps, naluCopy)
				case 33:
					tr.sps = append(tr.sps, naluCopy)
				case 34:
					tr.pps = append(tr.pps, naluCopy)
				}
			}
			pos += n
		}
	}
}

func parseAudioSTSD(entries []byte, tr *fmp4Track) {
	_ = walkFMP4Boxes(entries, func(fourCC string, body []byte) error {
		switch fourCC {
		case "alaw":
			tr.codec = dahua.CodecG711A
		case "ulaw":
			tr.codec = dahua.CodecG711U
		case "mp4a":
			tr.codec = dahua.CodecAAC
		case "sowt", "twos", "lpcm", "raw ":
			tr.codec = dahua.CodecPCM
		default:
			return nil
		}
		// ISO/IEC 14496-12 AudioSampleEntry:
		// +16..+18: channelcount (uint16 BE)
		// +24..+28: samplerate (16.16 fixed-point, integer Hz at +24..+26)
		if len(body) >= 18 {
			tr.channels = int(binary.BigEndian.Uint16(body[16:18]))
		}
		if len(body) >= 26 {
			tr.sampleRate = int(binary.BigEndian.Uint16(body[24:26]))
		}
		if tr.channels <= 0 {
			tr.channels = 1
		}
		if tr.sampleRate <= 0 {
			if tr.codec == dahua.CodecG711A || tr.codec == dahua.CodecG711U {
				tr.sampleRate = 8000
			} else if tr.timescale >= 8000 {
				tr.sampleRate = int(tr.timescale)
			} else {
				tr.sampleRate = 8000
			}
		}
		return nil
	})
}

func (d *fmp4StreamDemuxer) handleBox(box rawFMP4Box) ([]dahua.MediaFrame, error) {
	switch box.boxType {
	case "moov":
		if err := d.parseMoov(box.payload); err != nil {
			return nil, err
		}
		return nil, nil
	case "moof":
		frag, err := d.parseMoof(box.payload, box.headerSize+len(box.payload))
		if err != nil {
			return nil, err
		}
		d.pendingFrag = frag
		return nil, nil
	case "free":
		if d.pendingFrag != nil {
			d.pendingFrag.freeTotalSize += box.headerSize + len(box.payload)
		}
		if entries := parseRSFreeBox(box.payload); len(entries) > 0 {
			d.pendingFree = entries
		}
		return nil, nil
	case "mdat":
		frag := d.pendingFrag
		freeEntries := d.pendingFree
		d.pendingFrag = nil
		d.pendingFree = nil
		if frag == nil {
			return nil, nil
		}
		return d.decodeMdat(frag, freeEntries, box.headerSize, box.payload)
	default:
		return nil, nil
	}
}

func parseRSFreeBox(payload []byte) []rsFreeCryptoEntry {
	// Raysharp free box payload starts with "RSFm" (box bytes [8:12]).
	// Single-sample free box is 48 bytes total (40-byte payload);
	// multi-sample free box holds N consecutive 40-byte records.
	if len(payload) < 40 || string(payload[0:4]) != "RSFm" {
		return nil
	}
	n := len(payload) / 40
	out := make([]rsFreeCryptoEntry, 0, n)
	for i := 0; i < n; i++ {
		off := i * 40
		var entry rsFreeCryptoEntry
		entry.tag = string(payload[off : off+5])
		copy(entry.ivSuffix[:], payload[off+16:off+24])
		out = append(out, entry)
	}
	return out
}

func (d *fmp4StreamDemuxer) parseMoof(payload []byte, moofTotalSize int) (*fmp4PendingFragment, error) {
	frag := &fmp4PendingFragment{
		moofTotalSize: moofTotalSize,
	}
	var seq uint32

	err := walkFMP4Boxes(payload, func(boxType string, body []byte) error {
		switch boxType {
		case "mfhd":
			if len(body) >= 8 {
				seq = binary.BigEndian.Uint32(body[4:8])
			}
		case "traf":
			samples, err := d.parseTraf(body, seq)
			if err != nil {
				return err
			}
			frag.samples = append(frag.samples, samples...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return frag, nil
}

func (d *fmp4StreamDemuxer) parseTraf(payload []byte, seq uint32) ([]fmp4SampleMeta, error) {
	var (
		trackID      uint32
		defDur       uint32
		defSize      uint32
		defFlags     uint32
		hasDefDur    bool
		hasDefSize   bool
		hasDefFlags  bool
		baseDecTime  uint64
		curDecTime   uint64
		trunPayloads [][]byte
	)

	err := walkFMP4Boxes(payload, func(boxType string, body []byte) error {
		switch boxType {
		case "tfhd":
			if len(body) < 8 {
				return nil
			}
			flags := binary.BigEndian.Uint32(body[0:4]) & 0x00FFFFFF
			trackID = binary.BigEndian.Uint32(body[4:8])
			pos := 8
			if flags&0x000001 != 0 { // base-data-offset-present
				pos += 8
			}
			if flags&0x000002 != 0 { // sample-description-index-present
				pos += 4
			}
			if flags&0x000008 != 0 && pos+4 <= len(body) { // default-sample-duration-present
				defDur = binary.BigEndian.Uint32(body[pos : pos+4])
				hasDefDur = true
				pos += 4
			}
			if flags&0x000010 != 0 && pos+4 <= len(body) { // default-sample-size-present
				defSize = binary.BigEndian.Uint32(body[pos : pos+4])
				hasDefSize = true
				pos += 4
			}
			if flags&0x000020 != 0 && pos+4 <= len(body) { // default-sample-flags-present
				defFlags = binary.BigEndian.Uint32(body[pos : pos+4])
				hasDefFlags = true
			}
		case "tfdt":
			if len(body) < 8 {
				return nil
			}
			ver := body[0]
			if ver == 1 && len(body) >= 12 {
				baseDecTime = binary.BigEndian.Uint64(body[4:12])
			} else {
				baseDecTime = uint64(binary.BigEndian.Uint32(body[4:8]))
			}
		case "trun":
			trunPayloads = append(trunPayloads, body)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Fill missing tfhd defaults from moov/mvex/trex if available.
	if tr, ok := d.tracks[trackID]; ok {
		if !hasDefDur {
			defDur = tr.trexDuration
		}
		if !hasDefSize {
			defSize = tr.trexSize
		}
		if !hasDefFlags && tr.hasTrexFlags {
			defFlags = tr.trexFlags
			hasDefFlags = true
		}
	}

	curDecTime = baseDecTime
	var out []fmp4SampleMeta
	for _, body := range trunPayloads {
		if len(body) < 8 {
			continue
		}
		flags := binary.BigEndian.Uint32(body[0:4]) & 0x00FFFFFF
		sampleCount := int(binary.BigEndian.Uint32(body[4:8]))
		if sampleCount > maxTRUNSamples {
			return nil, fmt.Errorf("raysharp fmp4: trun sample_count %d exceeds safety cap", sampleCount)
		}
		pos := 8
		var dataOffset int32
		hasDataOffset := false
		if flags&0x000001 != 0 {
			if pos+4 > len(body) {
				break
			}
			dataOffset = int32(binary.BigEndian.Uint32(body[pos : pos+4]))
			hasDataOffset = true
			pos += 4
		}
		var firstFlags uint32
		hasFirstFlags := false
		if flags&0x000004 != 0 {
			if pos+4 > len(body) {
				break
			}
			firstFlags = binary.BigEndian.Uint32(body[pos : pos+4])
			hasFirstFlags = true
			pos += 4
		}

		for i := 0; i < sampleCount; i++ {
			dur := defDur
			if flags&0x000100 != 0 {
				if pos+4 > len(body) {
					break
				}
				dur = binary.BigEndian.Uint32(body[pos : pos+4])
				pos += 4
			}
			sz := defSize
			if flags&0x000200 != 0 {
				if pos+4 > len(body) {
					break
				}
				sz = binary.BigEndian.Uint32(body[pos : pos+4])
				pos += 4
			}
			sflags := defFlags
			hasSFlags := hasDefFlags
			if flags&0x000400 != 0 {
				if pos+4 > len(body) {
					break
				}
				sflags = binary.BigEndian.Uint32(body[pos : pos+4])
				hasSFlags = true
				pos += 4
			} else if i == 0 && hasFirstFlags {
				sflags = firstFlags
				hasSFlags = true
			}
			if flags&0x000800 != 0 { // sample-composition-time-offset-present
				if pos+4 > len(body) {
					break
				}
				pos += 4
			}

			out = append(out, fmp4SampleMeta{
				trackID:    trackID,
				seq:        seq,
				decodeTime: curDecTime,
				duration:   dur,
				size:       sz,
				flags:      sflags,
				hasFlags:   hasSFlags,
				dataOffset: dataOffset,
				hasOffset:  hasDataOffset,
				trunIndex:  i,
			})
			curDecTime += uint64(dur)
		}
	}
	return out, nil
}

func (d *fmp4StreamDemuxer) decodeMdat(frag *fmp4PendingFragment, freeEntries []rsFreeCryptoEntry, mdatHeaderSize int, mdat []byte) ([]dahua.MediaFrame, error) {
	if len(frag.samples) == 0 || len(mdat) == 0 {
		return nil, nil
	}
	frames := make([]dahua.MediaFrame, 0, len(frag.samples))
	mdatPos := 0
	prefixBytes := frag.moofTotalSize + frag.freeTotalSize + mdatHeaderSize

	for i, smp := range frag.samples {
		// If trun specifies an explicit data_offset on the first sample of a run
		// and it resolves cleanly inside mdat, honor it.
		if smp.trunIndex == 0 && smp.hasOffset {
			rel := int(smp.dataOffset) - prefixBytes
			if rel >= 0 && rel < len(mdat) {
				mdatPos = rel
			}
		}

		sz := int(smp.size)
		if sz == 0 && len(frag.samples) == 1 {
			sz = len(mdat) - mdatPos
		}
		if sz <= 0 || mdatPos+sz > len(mdat) {
			break
		}
		sampleBytes := make([]byte, sz)
		copy(sampleBytes, mdat[mdatPos:mdatPos+sz])
		mdatPos += sz

		// Apply optional Raysharp RSFmB/C/J/K AES-CBC decryption if free box indicates encryption.
		if i < len(freeEntries) {
			if err := d.decryptSampleInPlace(sampleBytes, freeEntries[i]); err != nil {
				return nil, err
			}
		} else if len(freeEntries) == 1 && len(frag.samples) == 1 {
			if err := d.decryptSampleInPlace(sampleBytes, freeEntries[0]); err != nil {
				return nil, err
			}
		}

		tr, ok := d.tracks[smp.trackID]
		if !ok {
			continue
		}

		tsMs := scaleToMillis(smp.decodeTime, tr.timescale)

		switch tr.kind {
		case dahua.FrameVideo:
			if tr.codec != dahua.CodecH264 && tr.codec != dahua.CodecH265 {
				continue
			}
			flagKey := smp.hasFlags && ((smp.flags&0x02000000) != 0 && (smp.flags&0x00010000) == 0)
			annexB, hasIDR := convertSampleToAnnexB(sampleBytes, tr, flagKey)
			if len(annexB) == 0 {
				continue
			}
			isKey := hasIDR || flagKey

			if smp.duration > 0 && tr.timescale > 0 {
				fps := int((uint64(tr.timescale) + uint64(smp.duration)/2) / uint64(smp.duration))
				if fps >= 1 && fps <= 120 {
					tr.fps = fps
				}
			}

			frames = append(frames, dahua.MediaFrame{
				Kind:        dahua.FrameVideo,
				Codec:       tr.codec,
				IsKeyframe:  isKey,
				Channel:     uint8(d.channel0),
				Sequence:    smp.seq,
				TimestampMs: tsMs,
				Width:       tr.width,
				Height:      tr.height,
				FPS:         tr.fps,
				Payload:     annexB,
			})

		case dahua.FrameAudio:
			if tr.codec == dahua.CodecUnknown {
				continue
			}
			frames = append(frames, dahua.MediaFrame{
				Kind:        dahua.FrameAudio,
				Codec:       tr.codec,
				Channel:     uint8(d.channel0),
				Sequence:    smp.seq,
				TimestampMs: tsMs,
				SampleRate:  tr.sampleRate,
				Channels:    tr.channels,
				Payload:     sampleBytes,
			})
		}
	}
	return frames, nil
}

func (d *fmp4StreamDemuxer) decryptSampleInPlace(sample []byte, entry rsFreeCryptoEntry) error {
	var (
		keyLen  int
		head256 bool
	)
	switch entry.tag {
	case "RSFmB":
		keyLen = 16
	case "RSFmC":
		keyLen = 32
	case "RSFmJ":
		keyLen = 16
		head256 = true
	case "RSFmK":
		keyLen = 32
		head256 = true
	default:
		// Unencrypted RSFmA/RSFmI/RSFmP/RSFmV or non-crypto free box.
		return nil
	}

	if !d.hasKI {
		return ErrEncryptedStream
	}
	if len(sample) < aes.BlockSize {
		return nil
	}

	var iv [16]byte
	copy(iv[0:8], d.kiIVPref[:])
	copy(iv[8:16], entry.ivSuffix[:])

	block, err := aes.NewCipher(d.kiKey[:keyLen])
	if err != nil {
		return fmt.Errorf("raysharp fmp4 aes init: %w", err)
	}
	cbc := cipher.NewCBCDecrypter(block, iv[:])

	if head256 {
		n := 256
		if len(sample) < n {
			n = len(sample) - (len(sample) % aes.BlockSize)
		}
		if n >= aes.BlockSize {
			cbc.CryptBlocks(sample[:n], sample[:n])
		}
		return nil
	}

	// RSFmB / RSFmC: decrypt block-aligned tail mdat[len%16:].
	rem := len(sample) % aes.BlockSize
	encLen := len(sample) - rem
	if encLen >= aes.BlockSize {
		cbc.CryptBlocks(sample[rem:], sample[rem:])
	}
	return nil
}

func scaleToMillis(t uint64, timescale uint32) int64 {
	if timescale == 0 || timescale == 1000 {
		return int64(t)
	}
	ts := uint64(timescale)
	return int64((t/ts)*1000 + ((t%ts)*1000)/ts)
}

// convertSampleToAnnexB converts an AVCC/HVCC length-prefixed video sample to
// Annex-B (00 00 00 01 [nalu]). On keyframes (either detected via IDR NALU or
// trun flagKey), missing cached SPS/PPS (H.264) or VPS/SPS/PPS (H.265) from
// moov avcC/hvcC are prepended automatically.
func convertSampleToAnnexB(sample []byte, tr *fmp4Track, flagKey bool) ([]byte, bool) {
	nalLenSize := tr.nalLenSize
	if nalLenSize < 1 || nalLenSize > 4 {
		nalLenSize = 4
	}

	var nalus [][]byte
	pos := 0
	parsedLenPrefixed := true
	for pos < len(sample) {
		if pos+nalLenSize > len(sample) {
			parsedLenPrefixed = false
			break
		}
		nLen := 0
		for b := 0; b < nalLenSize; b++ {
			nLen = (nLen << 8) | int(sample[pos+b])
		}
		pos += nalLenSize
		if nLen == 0 {
			continue
		}
		if nLen < 0 || pos+nLen > len(sample) {
			parsedLenPrefixed = false
			break
		}
		nalus = append(nalus, sample[pos:pos+nLen])
		pos += nLen
	}

	// Graceful fallback if firmware unexpectedly emitted Annex-B directly in mdat.
	if !parsedLenPrefixed && len(nalus) == 0 && (bytes.HasPrefix(sample, annexBStartCode) || (len(sample) >= 3 && sample[0] == 0 && sample[1] == 0 && sample[2] == 1)) {
		nalus = splitAnnexBSimple(sample)
	}
	if len(nalus) == 0 {
		return nil, false
	}

	var hasVPS, hasSPS, hasPPS, hasIDR bool
	for _, nalu := range nalus {
		if len(nalu) == 0 {
			continue
		}
		if tr.codec == dahua.CodecH265 {
			if len(nalu) < 2 {
				continue
			}
			nt := (nalu[0] >> 1) & 0x3F
			switch nt {
			case 32:
				hasVPS = true
				tr.vps = [][]byte{append([]byte(nil), nalu...)}
			case 33:
				hasSPS = true
				tr.sps = [][]byte{append([]byte(nil), nalu...)}
			case 34:
				hasPPS = true
				tr.pps = [][]byte{append([]byte(nil), nalu...)}
			case 19, 20, 21: // IDR_W_RADL, IDR_N_LP, CRA_NUT
				hasIDR = true
			}
		} else {
			nt := nalu[0] & 0x1F
			switch nt {
			case 7:
				hasSPS = true
				tr.sps = [][]byte{append([]byte(nil), nalu...)}
			case 8:
				hasPPS = true
				tr.pps = [][]byte{append([]byte(nil), nalu...)}
			case 5: // Coded slice of an IDR picture
				hasIDR = true
			}
		}
	}

	isKey := hasIDR || flagKey

	// Precompute output capacity for single allocation.
	totalCap := 0
	if isKey {
		if tr.codec == dahua.CodecH265 {
			if !hasVPS {
				for _, v := range tr.vps {
					totalCap += 4 + len(v)
				}
			}
			if !hasSPS {
				for _, s := range tr.sps {
					totalCap += 4 + len(s)
				}
			}
			if !hasPPS {
				for _, p := range tr.pps {
					totalCap += 4 + len(p)
				}
			}
		} else {
			if !hasSPS {
				for _, s := range tr.sps {
					totalCap += 4 + len(s)
				}
			}
			if !hasPPS {
				for _, p := range tr.pps {
					totalCap += 4 + len(p)
				}
			}
		}
	}
	for _, nalu := range nalus {
		totalCap += 4 + len(nalu)
	}

	out := make([]byte, 0, totalCap)
	if isKey {
		if tr.codec == dahua.CodecH265 {
			if !hasVPS {
				for _, v := range tr.vps {
					out = append(out, annexBStartCode...)
					out = append(out, v...)
				}
			}
			if !hasSPS {
				for _, s := range tr.sps {
					out = append(out, annexBStartCode...)
					out = append(out, s...)
				}
			}
			if !hasPPS {
				for _, p := range tr.pps {
					out = append(out, annexBStartCode...)
					out = append(out, p...)
				}
			}
		} else {
			if !hasSPS {
				for _, s := range tr.sps {
					out = append(out, annexBStartCode...)
					out = append(out, s...)
				}
			}
			if !hasPPS {
				for _, p := range tr.pps {
					out = append(out, annexBStartCode...)
					out = append(out, p...)
				}
			}
		}
	}

	for _, nalu := range nalus {
		out = append(out, annexBStartCode...)
		out = append(out, nalu...)
	}
	return out, hasIDR
}

func splitAnnexBSimple(data []byte) [][]byte {
	var nalus [][]byte
	n := len(data)
	i := 0
	start := -1
	for i+2 < n {
		if data[i] == 0 && data[i+1] == 0 {
			if data[i+2] == 1 {
				if start >= 0 && i > start {
					end := i
					for end > start && data[end-1] == 0 {
						end--
					}
					if end > start {
						nalus = append(nalus, data[start:end])
					}
				}
				start = i + 3
				i = start
				continue
			}
			if i+3 < n && data[i+2] == 0 && data[i+3] == 1 {
				if start >= 0 && i > start {
					end := i
					for end > start && data[end-1] == 0 {
						end--
					}
					if end > start {
						nalus = append(nalus, data[start:end])
					}
				}
				start = i + 4
				i = start
				continue
			}
		}
		i++
	}
	if start >= 0 && start < n {
		nalus = append(nalus, data[start:n])
	}
	return nalus
}
