package talk

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// HikISAPITalkOptions configures a Hikvision ISAPI TwoWayAudio HTTP Digest session.
type HikISAPITalkOptions struct {
	Host        string
	Port        int
	HTTPS       bool
	Channel     int // 1-based TwoWayAudio channel (defaults to 1)
	Username    string
	Password    string
	Codec       Codec // optional preferred codec (auto-detected from channel info if empty)
	Timeout     time.Duration
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
}

// HikISAPISession streams G.711 audio over Hikvision ISAPI
// `/ISAPI/System/TwoWayAudio/channels/{ch}/{open,audioData,close}` using RFC 2617 Digest auth.
type HikISAPISession struct {
	baseURL    string
	channel    int
	sessionID  string
	codec      Codec
	sampleRate int
	ctrlClient *http.Client
	transport  *isapi.DigestTransport
	timeout    time.Duration

	mu        sync.Mutex
	closed    bool
	pipeW     *io.PipeWriter
	streamCtx context.Context
	cancel    context.CancelFunc
	streamErr chan error
	done      bool
	lastErr   error
}

type hikTwoWayAudioChannel struct {
	XMLName              xml.Name `xml:"TwoWayAudioChannel"`
	ID                   string   `xml:"id"`
	Enabled              bool     `xml:"enabled"`
	AudioCompressionType string   `xml:"audioCompressionType"`
}

type hikTwoWayAudioSession struct {
	XMLName   xml.Name `xml:"TwoWayAudioSession"`
	SessionID string   `xml:"sessionId"`
}

// OpenHikISAPITalk opens a Hikvision ISAPI two-way audio session:
//  1. Optional GET /ISAPI/System/TwoWayAudio/channels/{ch} to detect G.711 A-law vs u-law.
//  2. PUT /ISAPI/System/TwoWayAudio/channels/{ch}/open (also warms the Digest challenge cache).
//  3. Streaming chunked PUT /ISAPI/System/TwoWayAudio/channels/{ch}/audioData via io.Pipe.
func OpenHikISAPITalk(ctx context.Context, opts HikISAPITalkOptions) (*HikISAPISession, error) {
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return nil, errors.New("talk/hik_isapi: host is required")
	}
	port := opts.Port
	if port <= 0 {
		if opts.HTTPS {
			port = 443
		} else {
			port = 80
		}
	}
	ch := opts.Channel
	if ch <= 0 {
		ch = 1
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	dialFn := opts.DialContext
	if dialFn == nil {
		dialFn = proxy.DialContext
	}

	scheme := "http"
	var tlsConf *tls.Config
	if opts.HTTPS {
		scheme = "https"
		tlsConf = &tls.Config{InsecureSkipVerify: true} // #nosec G402 -- Hikvision devices ship self-signed certificates
	}
	baseRT := &http.Transport{
		TLSClientConfig: tlsConf,
		Proxy:           nil,
		DialContext:     dialFn,
	}
	digestRT := isapi.NewDigestTransport(opts.Username, opts.Password, baseRT)
	ctrlClient := &http.Client{Transport: digestRT, Timeout: timeout}
	streamClient := &http.Client{Transport: digestRT, Timeout: 0} // unbounded while PTT stream is open
	baseURL := fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(host, fmt.Sprintf("%d", port)))

	codec := opts.Codec
	if codec == "" {
		codec = CodecPCMU // Hikvision standard default
		if det, ok := probeHikTwoWayCodec(ctx, ctrlClient, baseURL, ch); ok {
			codec = det
		}
	} else {
		codec = NormalizeCodec(string(codec))
		if codec == CodecPCM16 {
			codec = CodecPCMU
		}
	}

	// Open the two-way audio channel via PUT .../open.
	openPath := fmt.Sprintf("/ISAPI/System/TwoWayAudio/channels/%d/open", ch)
	openReq, err := http.NewRequestWithContext(ctx, http.MethodPut, baseURL+openPath, bytes.NewReader(nil))
	if err != nil {
		return nil, err
	}
	openResp, err := ctrlClient.Do(openReq)
	if err != nil {
		return nil, fmt.Errorf("talk/hik_isapi: open channel %d: %w", ch, err)
	}
	openBody, _ := io.ReadAll(io.LimitReader(openResp.Body, 64*1024))
	_ = openResp.Body.Close()
	if openResp.StatusCode < 200 || openResp.StatusCode >= 300 {
		return nil, fmt.Errorf("talk/hik_isapi: open channel %d HTTP %d: %s", ch, openResp.StatusCode, strings.TrimSpace(string(openBody)))
	}

	var openXML hikTwoWayAudioSession
	_ = xml.Unmarshal(openBody, &openXML)

	// Launch persistent streaming PUT .../audioData over io.Pipe.
	// Because PUT .../open already populated digestRT's cached challenge for this host,
	// PUT .../audioData sends a pre-emptive Digest Authorization header immediately.
	pr, pw := io.Pipe()
	streamCtx, cancel := context.WithCancel(context.Background())
	audioPath := fmt.Sprintf("/ISAPI/System/TwoWayAudio/channels/%d/audioData", ch)
	if sid := strings.TrimSpace(openXML.SessionID); sid != "" {
		audioPath += "?sessionId=" + sid
	}
	audioReq, err := http.NewRequestWithContext(streamCtx, http.MethodPut, baseURL+audioPath, pr)
	if err != nil {
		cancel()
		_ = pr.Close()
		_ = pw.Close()
		return nil, err
	}
	audioReq.Header.Set("Content-Type", "application/octet-stream")
	audioReq.ContentLength = -1 // chunked transfer encoding for continuous audio frames

	streamErr := make(chan error, 1)
	go func() {
		resp, derr := streamClient.Do(audioReq)
		if derr != nil {
			_ = pr.CloseWithError(derr)
			streamErr <- derr
			return
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := fmt.Errorf("talk/hik_isapi: audioData HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
			_ = pr.CloseWithError(err)
			streamErr <- err
			return
		}
		streamErr <- nil
	}()

	return &HikISAPISession{
		baseURL:    baseURL,
		channel:    ch,
		sessionID:  strings.TrimSpace(openXML.SessionID),
		codec:      codec,
		sampleRate: DefaultSampleRate,
		ctrlClient: ctrlClient,
		transport:  digestRT,
		timeout:    timeout,
		pipeW:      pw,
		streamCtx:  streamCtx,
		cancel:     cancel,
		streamErr:  streamErr,
	}, nil
}

func probeHikTwoWayCodec(ctx context.Context, client *http.Client, baseURL string, ch int) (Codec, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/ISAPI/System/TwoWayAudio/channels/%d", baseURL, ch), nil)
	if err != nil {
		return "", false
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var info hikTwoWayAudioChannel
	if err := xml.Unmarshal(body, &info); err != nil {
		return "", false
	}
	comp := strings.ToLower(strings.TrimSpace(info.AudioCompressionType))
	switch {
	case strings.Contains(comp, "alaw"):
		return CodecPCMA, true
	case strings.Contains(comp, "ulaw"):
		return CodecPCMU, true
	default:
		return "", false
	}
}

func (s *HikISAPISession) Transport() TransportKind { return TransportHikISAPI }
func (s *HikISAPISession) Codec() Codec             { return s.codec }
func (s *HikISAPISession) SampleRate() int          { return s.sampleRate }

// WriteAudio writes G.711 audio bytes into the open ISAPI /audioData stream.
func (s *HikISAPISession) WriteAudio(ctx context.Context, g711 []byte) error {
	if len(g711) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrSessionClosed
	}
	select {
	case err := <-s.streamErr:
		s.done = true
		s.lastErr = err
		s.mu.Unlock()
		if err != nil {
			return err
		}
		return ErrSessionClosed
	default:
	}
	pw := s.pipeW
	s.mu.Unlock()

	if _, err := pw.Write(g711); err != nil {
		return fmt.Errorf("talk/hik_isapi: write audioData: %w", err)
	}
	return nil
}

// Close finishes the audioData HTTP PUT stream and issues PUT .../close.
func (s *HikISAPISession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	pw := s.pipeW
	alreadyDone := s.done
	s.mu.Unlock()

	if pw != nil {
		_ = pw.Close()
	}

	var firstErr error
	if !alreadyDone {
		select {
		case err := <-s.streamErr:
			firstErr = err
		case <-time.After(2 * time.Second):
			s.cancel()
		}
	}
	s.cancel()

	closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	closePath := fmt.Sprintf("/ISAPI/System/TwoWayAudio/channels/%d/close", s.channel)
	if s.sessionID != "" {
		closePath += "?sessionId=" + s.sessionID
	}
	if req, err := http.NewRequestWithContext(closeCtx, http.MethodPut, s.baseURL+closePath, bytes.NewReader(nil)); err == nil {
		if resp, cerr := s.ctrlClient.Do(req); cerr == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16*1024))
			_ = resp.Body.Close()
		}
	}
	return firstErr
}
