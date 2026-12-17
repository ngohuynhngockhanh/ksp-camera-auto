package talk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

func TestG711RoundTripAndTranscode(t *testing.T) {
	// Verify silence encodings per ITU-T G.711.
	if got := EncodeALawSample(0); got != 0xD5 {
		t.Fatalf("EncodeALawSample(0) = 0x%02X, want 0xD5", got)
	}
	if got := EncodeMuLawSample(0); got != 0xFF {
		t.Fatalf("EncodeMuLawSample(0) = 0x%02X, want 0xFF", got)
	}
	if got := DecodeMuLawSample(0xFF); got != 0 {
		t.Fatalf("DecodeMuLawSample(0xFF) = %d, want 0", got)
	}

	// Full-range monotonicity and bounded quantization error for 587 Hz sine wave.
	pcm := GenerateTonePCM16(DefaultToneFreqHz, 500, DefaultSampleRate, 0.75)
	if len(pcm) == 0 || len(pcm)%DefaultFrameSamples != 0 {
		t.Fatalf("unexpected tone sample length %d", len(pcm))
	}

	for _, tc := range []struct {
		name  string
		codec Codec
	}{
		{"alaw", CodecPCMA},
		{"ulaw", CodecPCMU},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enc, err := EncodeG711(pcm, tc.codec)
			if err != nil {
				t.Fatalf("EncodeG711: %v", err)
			}
			if len(enc) != len(pcm) {
				t.Fatalf("encoded len %d != %d", len(enc), len(pcm))
			}
			dec, err := DecodeG711(enc, tc.codec)
			if err != nil {
				t.Fatalf("DecodeG711: %v", err)
			}

			var sigPow, errPow float64
			for i := range pcm {
				s := float64(pcm[i])
				d := float64(dec[i]) - s
				sigPow += s * s
				errPow += d * d
			}
			snrDB := 10 * math.Log10(sigPow/errPow)
			if snrDB < 34.0 {
				t.Fatalf("%s SNR too low: %.2f dB (want >= 34 dB)", tc.name, snrDB)
			}
		})
	}

	// Extreme sample boundaries must not panic or wrap sign.
	for _, s := range []int16{math.MinInt16, -32767, -16384, -1000, -1, 0, 1, 1000, 16384, 32767} {
		da := DecodeALawSample(EncodeALawSample(s))
		du := DecodeMuLawSample(EncodeMuLawSample(s))
		if s > 50 && (da <= 0 || du <= 0) {
			t.Fatalf("sign flip for positive %d: alaw=%d ulaw=%d", s, da, du)
		}
		if s < -50 && (da >= 0 || du >= 0) {
			t.Fatalf("sign flip for negative %d: alaw=%d ulaw=%d", s, da, du)
		}
	}

	// PCM16 LE round-trip and 48kHz -> 8kHz resampling via TranscodeToPCM16.
	pcm48 := GenerateTonePCM16(587, 100, 48000, 0.7)
	rawLE := SamplesToPCM16LE(pcm48)
	down, err := TranscodeToPCM16(rawLE, CodecPCM16, 48000)
	if err != nil {
		t.Fatalf("TranscodeToPCM16: %v", err)
	}
	if len(down) < 750 || len(down) > 850 {
		t.Fatalf("resampled 100ms 48k->8k len = %d, want ~800", len(down))
	}
}

func TestGenerateTone587HzFrequencyAndEnvelope(t *testing.T) {
	pcm := GenerateTonePCM16(0, 0, 0, 0) // defaults: 587 Hz, 1500ms, 8000 Hz
	if len(pcm) != 12000 {
		t.Fatalf("default 1500ms @ 8kHz len = %d, want 12000", len(pcm))
	}
	// Smooth fade-in and fade-out keep endpoints near 0.
	if math.Abs(float64(pcm[0])) > 10 || math.Abs(float64(pcm[len(pcm)-1])) > 10 {
		t.Fatalf("expected smooth zero endpoints, got start=%d end=%d", pcm[0], pcm[len(pcm)-1])
	}
	// Count rising zero-crossings over steady-state middle 1.0s [1000..9000].
	crossings := 0
	for i := 1001; i < 9000; i++ {
		if pcm[i-1] <= 0 && pcm[i] > 0 {
			crossings++
		}
	}
	if crossings < 580 || crossings > 594 {
		t.Fatalf("expected ~587 Hz rising zero crossings in 1s, got %d", crossings)
	}
}

func TestRTSPBackchannelLoopbackMock(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var (
		mu             sync.Mutex
		sawRequire     bool
		sawDigestAuth  bool
		sawSetup       bool
		sawPlay        bool
		sawTeardown    bool
		rtpFrames      [][]byte
		interleaveChs  []byte
	)

	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		authed := false

		for {
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			peek, err := br.Peek(1)
			if err != nil {
				return
			}
			if peek[0] == '$' {
				var hdr [4]byte
				if _, err := io.ReadFull(br, hdr[:]); err != nil {
					return
				}
				n := int(binary.BigEndian.Uint16(hdr[2:4]))
				pkt := make([]byte, n)
				if _, err := io.ReadFull(br, pkt); err != nil {
					return
				}
				mu.Lock()
				interleaveChs = append(interleaveChs, hdr[1])
				rtpFrames = append(rtpFrames, pkt)
				mu.Unlock()
				continue
			}

			reqLine, err := br.ReadString('\n')
			if err != nil {
				return
			}
			parts := strings.Fields(strings.TrimSpace(reqLine))
			if len(parts) < 2 {
				return
			}
			method := parts[0]
			hdrs := map[string]string{}
			for {
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				line = strings.TrimRight(line, "\r\n")
				if line == "" {
					break
				}
				if kv := strings.SplitN(line, ":", 2); len(kv) == 2 {
					hdrs[strings.ToLower(strings.TrimSpace(kv[0]))] = strings.TrimSpace(kv[1])
				}
			}

			cseq := hdrs["cseq"]
			if strings.Contains(hdrs["require"], onvifBackchannelRequire) {
				mu.Lock()
				sawRequire = true
				mu.Unlock()
			}
			if method == "DESCRIBE" && !authed {
				if strings.HasPrefix(hdrs["authorization"], "Digest ") {
					authed = true
					mu.Lock()
					sawDigestAuth = true
					mu.Unlock()
				} else {
					resp := fmt.Sprintf("RTSP/1.0 401 Unauthorized\r\nCSeq: %s\r\nWWW-Authenticate: Digest realm=\"kspcam-test\", nonce=\"abc123456\", qop=\"auth\"\r\n\r\n", cseq)
					_, _ = io.WriteString(conn, resp)
					continue
				}
			}

			switch method {
			case "DESCRIBE":
				sdp := strings.Join([]string{
					"v=0",
					"o=- 1 1 IN IP4 127.0.0.1",
					"s=TestCam",
					"m=video 0 RTP/AVP 96",
					"a=recvonly",
					"a=control:trackID=1",
					"m=audio 0 RTP/AVP 8",
					"a=rtpmap:8 PCMA/8000",
					"a=sendonly",
					"a=control:trackID=3",
					"",
				}, "\r\n")
				resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nContent-Base: rtsp://%s/live/\r\nContent-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
					cseq, ln.Addr().String(), len(sdp), sdp)
				_, _ = io.WriteString(conn, resp)
			case "SETUP":
				mu.Lock()
				sawSetup = true
				mu.Unlock()
				resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: BACKCH99;timeout=60\r\nTransport: RTP/AVP/TCP;unicast;interleaved=2-3\r\n\r\n", cseq)
				_, _ = io.WriteString(conn, resp)
			case "PLAY":
				mu.Lock()
				sawPlay = true
				mu.Unlock()
				resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: BACKCH99\r\n\r\n", cseq)
				_, _ = io.WriteString(conn, resp)
			case "TEARDOWN":
				mu.Lock()
				sawTeardown = true
				mu.Unlock()
				resp := fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: %s\r\nSession: BACKCH99\r\n\r\n", cseq)
				_, _ = io.WriteString(conn, resp)
				return
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := OpenRTSPBackchannel(ctx, RTSPBackchannelOptions{
		RTSPURL:  "rtsp://" + ln.Addr().String() + "/live",
		Username: "admin",
		Password: "secret",
		Timeout:  3 * time.Second,
	})
	if err != nil {
		t.Fatalf("OpenRTSPBackchannel: %v", err)
	}
	if sess.Codec() != CodecPCMA || sess.SampleRate() != 8000 || sess.Transport() != TransportRTSPBackchannel {
		t.Fatalf("unexpected session metadata: codec=%s rate=%d transport=%s", sess.Codec(), sess.SampleRate(), sess.Transport())
	}

	payload := bytes.Repeat([]byte{0xD5, 0xAA}, 160) // 320 bytes -> 2 RTP frames of 160 bytes each
	if err := sess.WriteAudio(ctx, payload); err != nil {
		t.Fatalf("WriteAudio: %v", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	<-done

	mu.Lock()
	defer mu.Unlock()
	if !sawRequire || !sawDigestAuth || !sawSetup || !sawPlay || !sawTeardown {
		t.Fatalf("RTSP handshake incomplete: require=%v digest=%v setup=%v play=%v teardown=%v",
			sawRequire, sawDigestAuth, sawSetup, sawPlay, sawTeardown)
	}
	if len(rtpFrames) != 2 {
		t.Fatalf("expected 2 interleaved RTP frames, got %d", len(rtpFrames))
	}
	if interleaveChs[0] != 2 || interleaveChs[1] != 2 {
		t.Fatalf("expected negotiated interleaved channel 2, got %v", interleaveChs)
	}
	// Check RTP header: V=2, PT=8 (first has marker bit 0x88, second 0x08), seq 0->1, ts 0->160.
	if rtpFrames[0][0] != 0x80 || rtpFrames[0][1] != 0x88 {
		t.Fatalf("unexpected RTP frame 0 header: % x", rtpFrames[0][:12])
	}
	if rtpFrames[1][0] != 0x80 || rtpFrames[1][1] != 0x08 {
		t.Fatalf("unexpected RTP frame 1 header: % x", rtpFrames[1][:12])
	}
	if ts0, ts1 := binary.BigEndian.Uint32(rtpFrames[0][4:8]), binary.BigEndian.Uint32(rtpFrames[1][4:8]); ts1-ts0 != 160 {
		t.Fatalf("expected RTP timestamp increment 160, got %d -> %d", ts0, ts1)
	}
	gotAudio := append(append([]byte(nil), rtpFrames[0][12:]...), rtpFrames[1][12:]...)
	if !bytes.Equal(gotAudio, payload) {
		t.Fatalf("RTP payload mismatch")
	}
}

func TestHikISAPITalkLoopbackMock(t *testing.T) {
	var (
		mu          sync.Mutex
		sawOpen     bool
		sawClose    bool
		gotAudio    []byte
		digestCount int
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			w.Header().Set("WWW-Authenticate", `Digest realm="hik-talk", nonce="n12345678", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		digestCount++
		mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/ISAPI/System/TwoWayAudio/channels/1":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<TwoWayAudioChannel><id>1</id><enabled>true</enabled><audioCompressionType>G.711alaw</audioCompressionType></TwoWayAudioChannel>`)
		case r.Method == http.MethodPut && r.URL.Path == "/ISAPI/System/TwoWayAudio/channels/1/open":
			mu.Lock()
			sawOpen = true
			mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<TwoWayAudioSession><sessionId>42</sessionId></TwoWayAudioSession>`)
		case r.Method == http.MethodPut && r.URL.Path == "/ISAPI/System/TwoWayAudio/channels/1/audioData":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			gotAudio = append(gotAudio, b...)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && r.URL.Path == "/ISAPI/System/TwoWayAudio/channels/1/close":
			mu.Lock()
			sawClose = true
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	host, portStr, _ := net.SplitHostPort(u.Host)
	port, _ := strconv.Atoi(portStr)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := OpenHikISAPITalk(ctx, HikISAPITalkOptions{
		Host:     host,
		Port:     port,
		Channel:  1,
		Username: "admin",
		Password: "Password123",
		Timeout:  3 * time.Second,
	})
	if err != nil {
		t.Fatalf("OpenHikISAPITalk: %v", err)
	}
	if sess.Codec() != CodecPCMA || sess.Transport() != TransportHikISAPI {
		t.Fatalf("unexpected codec=%s transport=%s", sess.Codec(), sess.Transport())
	}

	wantAudio := EncodeALaw(GenerateTonePCM16(587, 100, DefaultSampleRate, 0.7))
	if err := sess.WriteAudio(ctx, wantAudio); err != nil {
		t.Fatalf("WriteAudio: %v", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !sawOpen || !sawClose || digestCount < 3 {
		t.Fatalf("expected open=%v close=%v digestCount=%d", sawOpen, sawClose, digestCount)
	}
	if !bytes.Equal(gotAudio, wantAudio) {
		t.Fatalf("ISAPI audioData mismatch: got %d bytes, want %d bytes", len(gotAudio), len(wantAudio))
	}
}

func TestDahuaDVRIPAndXMeyeOPTalkFraming(t *testing.T) {
	// 1. Dahua DVRIP loopback talk test
	t.Run("dahua_dvrip", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer ln.Close()

		var (
			mu         sync.Mutex
			sawStart   bool
			sawStop    bool
			audioBytes []byte
		)
		done := make(chan struct{})
		go func() {
			defer close(done)
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			for {
				var hdr [dahuaDVRIPHeaderLen]byte
				if _, err := io.ReadFull(c, hdr[:]); err != nil {
					return
				}
				n := binary.LittleEndian.Uint32(hdr[4:8])
				body := make([]byte, n)
				if n > 0 {
					if _, err := io.ReadFull(c, body); err != nil {
						return
					}
				}
				op := binary.BigEndian.Uint32(hdr[0:4])
				switch op {
				case 0xa0010000:
					payload := []byte("Realm:Login to TEST01\r\nRandom:123456\r\n\r\n")
					resp := make([]byte, dahuaDVRIPHeaderLen+len(payload))
					binary.BigEndian.PutUint32(resp[0:4], 0xb0010000)
					binary.LittleEndian.PutUint32(resp[4:8], uint32(len(payload)))
					copy(resp[dahuaDVRIPHeaderLen:], payload)
					_, _ = c.Write(resp)
				case 0xa0050000:
					resp := make([]byte, dahuaDVRIPHeaderLen)
					binary.BigEndian.PutUint32(resp[0:4], 0xb0050000)
					resp[9] = 0x08 // success
					binary.LittleEndian.PutUint32(resp[16:20], 0x11223344)
					_, _ = c.Write(resp)
				case 0x1d000000:
					mu.Lock()
					if hdr[8] == 1 {
						sawStart = true
					} else {
						sawStop = true
					}
					mu.Unlock()
					if hdr[8] == 1 {
						ack := make([]byte, dahuaDVRIPHeaderLen)
						binary.BigEndian.PutUint32(ack[0:4], 0x1d000000)
						_, _ = c.Write(ack)
					} else {
						return
					}
				case 0xc0000000:
					if len(body) > 8 && body[0] == 0x00 && body[1] == 0x00 && body[2] == 0x01 && body[3] == 0xf0 {
						mu.Lock()
						audioBytes = append(audioBytes, body[8:]...)
						mu.Unlock()
					}
				}
			}
		}()

		host, portStr, _ := net.SplitHostPort(ln.Addr().String())
		port, _ := strconv.Atoi(portStr)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		sess, err := OpenDahuaDVRIPTalk(ctx, DahuaDVRIPTalkOptions{
			Host:     host,
			Port:     port,
			Username: "admin",
			Password: "secret",
			Codec:    CodecPCMA,
		})
		if err != nil {
			t.Fatalf("OpenDahuaDVRIPTalk: %v", err)
		}
		want := bytes.Repeat([]byte{0xD5}, 160)
		if err := sess.WriteAudio(ctx, want); err != nil {
			t.Fatalf("WriteAudio: %v", err)
		}
		_ = sess.Close()
		<-done

		mu.Lock()
		defer mu.Unlock()
		if !sawStart || !sawStop || !bytes.Equal(audioBytes, want) {
			t.Fatalf("dahua talk mismatch: start=%v stop=%v audioLen=%d", sawStart, sawStop, len(audioBytes))
		}
	})

	// 2. XMeye Sofia OPTalk loopback test
	t.Run("xmeye_optalk", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer ln.Close()

		var (
			mu         sync.Mutex
			sawLogin   bool
			sawStart   bool
			sawStop    bool
			audioBytes []byte
		)
		done := make(chan struct{})
		go func() {
			defer close(done)
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			for {
				var hdr [xmSofiaHeaderLen]byte
				if _, err := io.ReadFull(c, hdr[:]); err != nil {
					return
				}
				msgID := binary.LittleEndian.Uint16(hdr[14:16])
				n := binary.LittleEndian.Uint32(hdr[16:20])
				body := make([]byte, n)
				if n > 0 {
					if _, err := io.ReadFull(c, body); err != nil {
						return
					}
				}
				switch msgID {
				case xiongmai.MsgLoginReq:
					mu.Lock()
					sawLogin = true
					mu.Unlock()
					respJSON, _ := json.Marshal(map[string]any{"Ret": 100, "SessionID": "0x0000002A"})
					_, _ = c.Write(encodeXMSofiaPacket(0x2A, 0, xiongmai.MsgLoginRsp, append(respJSON, '\n', 0)))
				case xmMsgTalkReq:
					clean := bytes.TrimRight(body, "\x00\r\n ")
					var req map[string]any
					_ = json.Unmarshal(clean, &req)
					if opt, ok := req["OPTalk"].(map[string]any); ok {
						mu.Lock()
						if opt["Action"] == "Start" {
							sawStart = true
						} else if opt["Action"] == "Stop" {
							sawStop = true
						}
						mu.Unlock()
					}
					respJSON, _ := json.Marshal(map[string]any{"Ret": 100, "Name": "OPTalk"})
					_, _ = c.Write(encodeXMSofiaPacket(0x2A, 1, xmMsgTalkRsp, append(respJSON, '\n', 0)))
					if sawStop {
						return
					}
				case xmMsgTalkData:
					if len(body) > 8 && body[0] == 0x00 && body[1] == 0x00 && body[2] == 0x01 && body[3] == 0xfa {
						mu.Lock()
						audioBytes = append(audioBytes, body[8:]...)
						mu.Unlock()
					}
				}
			}
		}()

		host, portStr, _ := net.SplitHostPort(ln.Addr().String())
		port, _ := strconv.Atoi(portStr)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		sess, err := OpenXMeyeOPTalk(ctx, XMeyeOPTalkOptions{
			Host:     host,
			Port:     port,
			Username: "admin",
			Password: "secret",
			Codec:    CodecPCMA,
		})
		if err != nil {
			t.Fatalf("OpenXMeyeOPTalk: %v", err)
		}
		want := bytes.Repeat([]byte{0xD5, 0x55}, 80)
		if err := sess.WriteAudio(ctx, want); err != nil {
			t.Fatalf("WriteAudio: %v", err)
		}
		_ = sess.Close()
		<-done

		mu.Lock()
		defer mu.Unlock()
		if !sawLogin || !sawStart || !sawStop || !bytes.Equal(audioBytes, want) {
			t.Fatalf("xmeye talk mismatch: login=%v start=%v stop=%v audioLen=%d", sawLogin, sawStart, sawStop, len(audioBytes))
		}
	})
}

type fakeTalkSession struct {
	transport TransportKind
	codec     Codec
	failWrite bool

	mu     sync.Mutex
	buf    []byte
	closed bool
}

func (f *fakeTalkSession) Transport() TransportKind { return f.transport }
func (f *fakeTalkSession) Codec() Codec             { return f.codec }
func (f *fakeTalkSession) SampleRate() int          { return DefaultSampleRate }
func (f *fakeTalkSession) WriteAudio(_ context.Context, g711 []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWrite {
		return errors.New("simulated camera disconnect")
	}
	f.buf = append(f.buf, g711...)
	return nil
}
func (f *fakeTalkSession) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func TestBroadcasterFanOutAndErrorIsolation(t *testing.T) {
	devs := []config.Device{
		{ID: "cam-pcma", Host: "10.0.0.1", Vendor: config.VendorDahua},
		{ID: "cam-pcmu", Host: "10.0.0.2", Vendor: config.VendorHikvision},
		{ID: "cam-offline", Host: "10.0.0.3", Vendor: config.VendorONVIF},
	}

	// Verify MaxBroadcastTargets cap enforcement.
	if _, _, err := NewBroadcaster(context.Background(), devs, OpenOptions{}, 2, nil); !errors.Is(err, ErrTooManyTargets) {
		t.Fatalf("expected ErrTooManyTargets when 3 > max 2, got %v", err)
	}

	sA := &fakeTalkSession{transport: TransportRTSPBackchannel, codec: CodecPCMA}
	sU := &fakeTalkSession{transport: TransportHikISAPI, codec: CodecPCMU}
	opener := func(_ context.Context, dev config.Device, _ OpenOptions) (Session, error) {
		switch dev.ID {
		case "cam-pcma":
			return sA, nil
		case "cam-pcmu":
			return sU, nil
		default:
			return nil, errors.New("connection refused")
		}
	}

	bc, results, err := NewBroadcaster(context.Background(), devs, OpenOptions{}, 16, opener)
	if err != nil {
		t.Fatalf("NewBroadcaster: %v", err)
	}
	if len(results) != 3 || !results[0].OK || !results[1].OK || results[2].OK {
		t.Fatalf("unexpected open results: %+v", results)
	}
	if bc.ActiveCount() != 2 {
		t.Fatalf("ActiveCount = %d, want 2", bc.ActiveCount())
	}

	pcm := GenerateTonePCM16(587, 40, DefaultSampleRate, 0.7)
	if err := bc.WritePCM16(pcm); err != nil {
		t.Fatalf("WritePCM16: %v", err)
	}
	// Allow target goroutines to drain their channel before closing.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sA.mu.Lock()
		nA := len(sA.buf)
		sA.mu.Unlock()
		sU.mu.Lock()
		nU := len(sU.buf)
		sU.mu.Unlock()
		if nA == len(pcm) && nU == len(pcm) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = bc.Close()

	if !bytes.Equal(sA.buf, EncodeALaw(pcm)) {
		t.Fatalf("cam-pcma did not receive exact A-law bytes (got %d, want %d)", len(sA.buf), len(pcm))
	}
	if !bytes.Equal(sU.buf, EncodeMuLaw(pcm)) {
		t.Fatalf("cam-pcmu did not receive exact u-law bytes (got %d, want %d)", len(sU.buf), len(pcm))
	}
}
