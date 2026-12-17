package talk

import (
	"bufio"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const onvifBackchannelRequire = "www.onvif.org/ver20/backchannel"

// RTSPBackchannelOptions configures an ONVIF RTSP Audio Backchannel session.
type RTSPBackchannelOptions struct {
	RTSPURL     string
	Username    string
	Password    string
	Timeout     time.Duration
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
}

type rtspAuthState struct {
	user  string
	pass  string
	basic bool
	chal  isapi.Challenge
	nc    int
}

func (a *rtspAuthState) header(method, uri string) string {
	if a.user == "" && a.pass == "" {
		return ""
	}
	if a.basic {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(a.user+":"+a.pass))
	}
	if a.chal.Realm == "" || a.chal.Nonce == "" {
		return ""
	}
	ha1 := rtspMD5Hex(a.user + ":" + a.chal.Realm + ":" + a.pass)
	ha2 := rtspMD5Hex(method + ":" + uri)
	if strings.Contains(strings.ToLower(a.chal.QOP), "auth") {
		a.nc++
		ncHex := fmt.Sprintf("%08x", a.nc)
		cnonce := rtspRandomHex(8)
		resp := rtspMD5Hex(fmt.Sprintf("%s:%s:%s:%s:auth:%s", ha1, a.chal.Nonce, ncHex, cnonce, ha2))
		var b strings.Builder
		fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s", qop=auth, nc=%s, cnonce="%s"`,
			a.user, a.chal.Realm, a.chal.Nonce, uri, resp, ncHex, cnonce)
		if a.chal.Opaque != "" {
			fmt.Fprintf(&b, `, opaque="%s"`, a.chal.Opaque)
		}
		return b.String()
	}
	resp := rtspMD5Hex(fmt.Sprintf("%s:%s:%s", ha1, a.chal.Nonce, ha2))
	var b strings.Builder
	fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s"`,
		a.user, a.chal.Realm, a.chal.Nonce, uri, resp)
	if a.chal.Opaque != "" {
		fmt.Fprintf(&b, `, opaque="%s"`, a.chal.Opaque)
	}
	return b.String()
}

func (a *rtspAuthState) parseWWWAuthenticate(hdrs []string) bool {
	for _, h := range hdrs {
		h = strings.TrimSpace(h)
		if len(h) >= 6 && strings.EqualFold(h[:6], "Digest") {
			if c, err := isapi.ParseChallenge(h); err == nil {
				a.chal = c
				a.basic = false
				a.nc = 0
				return true
			}
		}
	}
	for _, h := range hdrs {
		h = strings.TrimSpace(h)
		if len(h) >= 5 && strings.EqualFold(h[:5], "Basic") {
			a.basic = true
			return true
		}
	}
	return false
}

func rtspMD5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func rtspRandomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type rtspResponse struct {
	StatusCode int
	StatusText string
	Headers    map[string][]string
	Body       []byte
}

func (r rtspResponse) get(key string) string {
	vals := r.Headers[strings.ToLower(key)]
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

// RTSPBackchannelSession streams interleaved RTP/AVP/TCP G.711 audio packets to
// an ONVIF Profile T/G RTSP audio backchannel track.
type RTSPBackchannelSession struct {
	conn         net.Conn
	br           *bufio.Reader
	baseURL      string
	sessionID    string
	auth         rtspAuthState
	cseq         int
	interleaveCh byte
	codec        Codec
	payloadType  uint8
	sampleRate   int
	timeout      time.Duration

	mu        sync.Mutex
	closed    bool
	rtpSeq    uint16
	rtpTS     uint32
	rtpSSRC   uint32
	sentFirst bool
}

// OpenRTSPBackchannel negotiates DESCRIBE/SETUP/PLAY with
// `Require: www.onvif.org/ver20/backchannel` and opens an interleaved TCP RTP audio channel.
func OpenRTSPBackchannel(ctx context.Context, opts RTSPBackchannelOptions) (*RTSPBackchannelSession, error) {
	rawURL := strings.TrimSpace(opts.RTSPURL)
	if rawURL == "" {
		return nil, errors.New("talk/rtsp: missing rtsp URL")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("talk/rtsp: invalid rtsp URL: %w", err)
	}
	user := opts.Username
	pass := opts.Password
	if u.User != nil {
		if user == "" {
			user = u.User.Username()
		}
		if pass == "" {
			pass, _ = u.User.Password()
		}
	}
	cleanURL := *u
	cleanURL.User = nil
	baseURL := cleanURL.String()

	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "554"
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	dialFn := opts.DialContext
	if dialFn == nil {
		dialFn = proxy.DialContext
	}

	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	conn, err := dialFn(dialCtx, "tcp", net.JoinHostPort(host, port))
	cancel()
	if err != nil {
		return nil, fmt.Errorf("talk/rtsp: dial %s:%s: %w", host, port, err)
	}

	var ssrcBuf [4]byte
	_, _ = rand.Read(ssrcBuf[:])
	s := &RTSPBackchannelSession{
		conn:       conn,
		br:         bufio.NewReaderSize(conn, 16*1024),
		baseURL:    baseURL,
		auth:       rtspAuthState{user: user, pass: pass},
		sampleRate: DefaultSampleRate,
		timeout:    timeout,
		rtpSSRC:    binary.BigEndian.Uint32(ssrcBuf[:]),
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = conn.Close()
		}
	}()

	// 1. DESCRIBE with ONVIF Backchannel Require header.
	descResp, err := s.doRequest(ctx, "DESCRIBE", baseURL, map[string]string{
		"Accept":  "application/sdp",
		"Require": onvifBackchannelRequire,
	})
	if err != nil {
		return nil, err
	}
	if descResp.StatusCode != 200 {
		return nil, fmt.Errorf("talk/rtsp: DESCRIBE failed: HTTP/RTSP %d %s", descResp.StatusCode, descResp.StatusText)
	}

	contentBase := strings.TrimSpace(descResp.get("content-base"))
	if contentBase == "" {
		contentBase = strings.TrimSpace(descResp.get("content-location"))
	}
	if contentBase == "" {
		contentBase = baseURL
	}

	track, err := parseBackchannelSDP(string(descResp.Body), contentBase)
	if err != nil {
		return nil, err
	}
	s.codec = track.codec
	s.payloadType = track.payloadType
	s.sampleRate = track.sampleRate

	// 2. SETUP backchannel track with interleaved RTP/AVP/TCP.
	setupResp, err := s.doRequest(ctx, "SETUP", track.controlURL, map[string]string{
		"Require":   onvifBackchannelRequire,
		"Transport": "RTP/AVP/TCP;unicast;interleaved=0-1",
	})
	if err != nil {
		return nil, err
	}
	if setupResp.StatusCode != 200 {
		return nil, fmt.Errorf("talk/rtsp: SETUP failed: %d %s", setupResp.StatusCode, setupResp.StatusText)
	}
	s.sessionID = parseRTSPSessionID(setupResp.get("session"))
	if ch, ok := parseInterleavedChannel(setupResp.get("transport")); ok {
		s.interleaveCh = ch
	}

	// 3. PLAY to activate backchannel media plane.
	playHeaders := map[string]string{
		"Require": onvifBackchannelRequire,
	}
	if s.sessionID != "" {
		playHeaders["Session"] = s.sessionID
	}
	playResp, err := s.doRequest(ctx, "PLAY", baseURL, playHeaders)
	if err != nil {
		return nil, err
	}
	if playResp.StatusCode != 200 {
		return nil, fmt.Errorf("talk/rtsp: PLAY failed: %d %s", playResp.StatusCode, playResp.StatusText)
	}

	cleanup = false
	return s, nil
}

func (s *RTSPBackchannelSession) Transport() TransportKind { return TransportRTSPBackchannel }
func (s *RTSPBackchannelSession) Codec() Codec             { return s.codec }
func (s *RTSPBackchannelSession) SampleRate() int          { return s.sampleRate }

// WriteAudio packetizes G.711 bytes into 160-byte (20ms) interleaved RTP/TCP frames.
func (s *RTSPBackchannelSession) WriteAudio(ctx context.Context, g711 []byte) error {
	if len(g711) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSessionClosed
	}

	const maxChunk = DefaultFrameSamples // 160 bytes = 20ms @ 8 kHz
	for off := 0; off < len(g711); off += maxChunk {
		end := off + maxChunk
		if end > len(g711) {
			end = len(g711)
		}
		chunk := g711[off:end]

		rtpLen := 12 + len(chunk)
		frame := make([]byte, 4+rtpLen)
		// RTSP interleaved frame header: '$' + channel + 2-byte big-endian RTP length.
		frame[0] = '$'
		frame[1] = s.interleaveCh
		binary.BigEndian.PutUint16(frame[2:4], uint16(rtpLen))

		// RTP v2 header (RFC 3550).
		frame[4] = 0x80 // V=2, P=0, X=0, CC=0
		pt := s.payloadType & 0x7F
		if !s.sentFirst {
			pt |= 0x80 // Marker bit on first talkspurt packet
			s.sentFirst = true
		}
		frame[5] = pt
		binary.BigEndian.PutUint16(frame[6:8], s.rtpSeq)
		binary.BigEndian.PutUint32(frame[8:12], s.rtpTS)
		binary.BigEndian.PutUint32(frame[12:16], s.rtpSSRC)
		copy(frame[16:], chunk)

		s.rtpSeq++
		s.rtpTS += uint32(len(chunk))

		dl := time.Now().Add(s.timeout)
		if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
			dl = cdl
		}
		_ = s.conn.SetWriteDeadline(dl)
		if _, err := s.conn.Write(frame); err != nil {
			return fmt.Errorf("talk/rtsp: write RTP audio: %w", err)
		}
	}
	return nil
}

// Close sends RTSP TEARDOWN (best effort) and closes the TCP connection.
func (s *RTSPBackchannelSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	sessID := s.sessionID
	s.mu.Unlock()

	if sessID != "" {
		tdCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = s.doRequest(tdCtx, "TEARDOWN", s.baseURL, map[string]string{
			"Session": sessID,
			"Require": onvifBackchannelRequire,
		})
		cancel()
	}
	return s.conn.Close()
}

func (s *RTSPBackchannelSession) doRequest(ctx context.Context, method, uri string, extra map[string]string) (rtspResponse, error) {
	resp, err := s.sendOnce(ctx, method, uri, extra)
	if err != nil {
		return resp, err
	}
	if resp.StatusCode == 401 {
		if s.auth.parseWWWAuthenticate(resp.Headers["www-authenticate"]) {
			return s.sendOnce(ctx, method, uri, extra)
		}
	}
	return resp, nil
}

func (s *RTSPBackchannelSession) sendOnce(ctx context.Context, method, uri string, extra map[string]string) (rtspResponse, error) {
	s.cseq++
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s RTSP/1.0\r\n", method, uri)
	fmt.Fprintf(&b, "CSeq: %d\r\n", s.cseq)
	fmt.Fprintf(&b, "User-Agent: kspcam-talk/1.0\r\n")
	if authHdr := s.auth.header(method, uri); authHdr != "" {
		fmt.Fprintf(&b, "Authorization: %s\r\n", authHdr)
	}
	for k, v := range extra {
		fmt.Fprintf(&b, "%s: %s\r\n", k, v)
	}
	b.WriteString("\r\n")

	dl := time.Now().Add(s.timeout)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
		dl = cdl
	}
	_ = s.conn.SetDeadline(dl)
	if _, err := io.WriteString(s.conn, b.String()); err != nil {
		return rtspResponse{}, fmt.Errorf("talk/rtsp: write %s: %w", method, err)
	}
	return readRTSPResponse(s.br)
}

func readRTSPResponse(br *bufio.Reader) (rtspResponse, error) {
	// Skip any interleaved binary frames ('$'+ch+len+payload) that might arrive
	// before an RTSP status response (e.g. during TEARDOWN).
	for {
		peek, err := br.Peek(1)
		if err != nil {
			return rtspResponse{}, fmt.Errorf("talk/rtsp: read response: %w", err)
		}
		if peek[0] != '$' {
			break
		}
		var hdr [4]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return rtspResponse{}, fmt.Errorf("talk/rtsp: read interleaved skip: %w", err)
		}
		n := int(binary.BigEndian.Uint16(hdr[2:4]))
		if _, err := io.CopyN(io.Discard, br, int64(n)); err != nil {
			return rtspResponse{}, fmt.Errorf("talk/rtsp: discard interleaved: %w", err)
		}
	}

	statusLine, err := br.ReadString('\n')
	if err != nil {
		return rtspResponse{}, fmt.Errorf("talk/rtsp: read status line: %w", err)
	}
	statusLine = strings.TrimRight(statusLine, "\r\n")
	parts := strings.SplitN(statusLine, " ", 3)
	if len(parts) < 2 || !strings.HasPrefix(parts[0], "RTSP/") {
		return rtspResponse{}, fmt.Errorf("talk/rtsp: malformed status line %q", statusLine)
	}
	code, err := strconv.Atoi(parts[1])
	if err != nil {
		return rtspResponse{}, fmt.Errorf("talk/rtsp: invalid status code %q", parts[1])
	}
	statusText := ""
	if len(parts) == 3 {
		statusText = parts[2]
	}

	hdrs := make(map[string][]string)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return rtspResponse{}, fmt.Errorf("talk/rtsp: read header: %w", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		kv := strings.SplitN(line, ":", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])
		hdrs[k] = append(hdrs[k], v)
	}

	var body []byte
	if clVals := hdrs["content-length"]; len(clVals) > 0 {
		if cl, err := strconv.Atoi(clVals[0]); err == nil && cl > 0 {
			if cl > 1<<20 {
				return rtspResponse{}, fmt.Errorf("talk/rtsp: response body too large (%d)", cl)
			}
			body = make([]byte, cl)
			if _, err := io.ReadFull(br, body); err != nil {
				return rtspResponse{}, fmt.Errorf("talk/rtsp: read body: %w", err)
			}
		}
	}

	return rtspResponse{
		StatusCode: code,
		StatusText: statusText,
		Headers:    hdrs,
		Body:       body,
	}, nil
}

type sdpBackchannelTrack struct {
	controlURL  string
	codec       Codec
	payloadType uint8
	sampleRate  int
}

func parseBackchannelSDP(sdp, baseURL string) (sdpBackchannelTrack, error) {
	type mediaSection struct {
		kind       string
		fmts       []string
		sendonly   bool
		control    string
		rtpmap     map[uint8]string // pt -> "PCMA/8000"
	}

	var sections []mediaSection
	var cur *mediaSection
	for _, rawLine := range strings.Split(sdp, "\n") {
		line := strings.TrimSpace(strings.TrimRight(rawLine, "\r"))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "m=") {
			fields := strings.Fields(line[2:])
			if len(fields) >= 4 {
				sections = append(sections, mediaSection{
					kind:   strings.ToLower(fields[0]),
					fmts:   fields[3:],
					rtpmap: make(map[uint8]string),
				})
				cur = &sections[len(sections)-1]
			} else {
				cur = nil
			}
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case line == "a=sendonly":
			cur.sendonly = true
		case strings.HasPrefix(line, "a=control:"):
			cur.control = strings.TrimSpace(strings.TrimPrefix(line, "a=control:"))
		case strings.HasPrefix(line, "a=rtpmap:"):
			val := strings.TrimSpace(strings.TrimPrefix(line, "a=rtpmap:"))
			parts := strings.SplitN(val, " ", 2)
			if len(parts) == 2 {
				if pt, err := strconv.Atoi(parts[0]); err == nil && pt >= 0 && pt <= 127 {
					cur.rtpmap[uint8(pt)] = strings.TrimSpace(parts[1])
				}
			}
		}
	}

	for _, sec := range sections {
		if sec.kind != "audio" || !sec.sendonly {
			continue
		}
		track := sdpBackchannelTrack{
			controlURL:  resolveRTSPControlURL(baseURL, sec.control),
			codec:       CodecPCMA,
			payloadType: 8,
			sampleRate:  DefaultSampleRate,
		}
		// Match explicit rtpmap first (prefer PCMA or PCMU in advertised order).
		matched := false
		for _, f := range sec.fmts {
			ptInt, err := strconv.Atoi(f)
			if err != nil || ptInt < 0 || ptInt > 127 {
				continue
			}
			pt := uint8(ptInt)
			if spec, ok := sec.rtpmap[pt]; ok {
				upper := strings.ToUpper(spec)
				if strings.HasPrefix(upper, "PCMA") {
					track.codec = CodecPCMA
					track.payloadType = pt
					track.sampleRate = parseSDPSampleRate(spec)
					matched = true
					break
				}
				if strings.HasPrefix(upper, "PCMU") {
					track.codec = CodecPCMU
					track.payloadType = pt
					track.sampleRate = parseSDPSampleRate(spec)
					matched = true
					break
				}
			}
		}
		if !matched {
			for _, f := range sec.fmts {
				if f == "8" {
					track.codec = CodecPCMA
					track.payloadType = 8
					matched = true
					break
				}
				if f == "0" {
					track.codec = CodecPCMU
					track.payloadType = 0
					matched = true
					break
				}
			}
		}
		return track, nil
	}
	return sdpBackchannelTrack{}, ErrBackchannelUnsupported
}

func parseSDPSampleRate(spec string) int {
	parts := strings.Split(spec, "/")
	if len(parts) >= 2 {
		if sr, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil && sr > 0 {
			return sr
		}
	}
	return DefaultSampleRate
}

func resolveRTSPControlURL(baseURL, control string) string {
	control = strings.TrimSpace(control)
	if control == "" || control == "*" {
		return baseURL
	}
	if strings.HasPrefix(strings.ToLower(control), "rtsp://") || strings.HasPrefix(strings.ToLower(control), "rtsps://") {
		return control
	}
	baseTrim := strings.TrimRight(baseURL, "/")
	if strings.HasPrefix(control, "/") {
		if u, err := url.Parse(baseURL); err == nil {
			u.Path = control
			u.RawQuery = ""
			return u.String()
		}
	}
	return baseTrim + "/" + control
}

func parseRTSPSessionID(hdr string) string {
	if hdr == "" {
		return ""
	}
	if idx := strings.IndexByte(hdr, ';'); idx >= 0 {
		hdr = hdr[:idx]
	}
	return strings.TrimSpace(hdr)
}

func parseInterleavedChannel(transportHdr string) (byte, bool) {
	for _, part := range strings.Split(transportHdr, ";") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(strings.ToLower(part), "interleaved=") {
			val := part[len("interleaved="):]
			if dash := strings.IndexByte(val, '-'); dash >= 0 {
				val = val[:dash]
			}
			if ch, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && ch >= 0 && ch <= 255 {
				return byte(ch), true
			}
		}
	}
	return 0, false
}
