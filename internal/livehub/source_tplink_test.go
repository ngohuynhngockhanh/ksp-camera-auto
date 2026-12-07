package livehub

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
)

const (
	tplinkHubTestUser      = "admin"
	tplinkHubTestCred      = "FixtureTPLinkHub!2026"
	tplinkHubTestRealm     = "TP-LINK IP-Camera"
	tplinkHubTestNonce     = "1122334455667788"
	tplinkHubTestKeyNonce  = "ffeeddccbbaa9988"
	tplinkHubTestSessionID = "hub-sess-8800"
)

func setTPLinkSourceTestCred(o *TPLinkSourceOptions, cred string) {
	o.Password = cred
}

func setMockRTSPCfgTestCred(c *mockRTSPConfig, cred string) {
	c.password = cred
}

// --- Minimal MPEG-TS builders for livehub tests ---

func tplinkHubBuildPAT(pmtPID uint16) []byte {
	pkt := bytes.Repeat([]byte{0xFF}, 188)
	pkt[0] = 0x47
	pkt[1] = 0x40
	pkt[2] = 0x00
	pkt[3] = 0x10
	pkt[4] = 0x00
	sec := pkt[5:]
	sec[0] = 0x00
	sec[1] = 0xB0
	sec[2] = 0x0D
	sec[3], sec[4] = 0x00, 0x01
	sec[5] = 0xC1
	sec[8], sec[9] = 0x00, 0x01
	sec[10] = byte(0xE0 | ((pmtPID >> 8) & 0x1F))
	sec[11] = byte(pmtPID & 0xFF)
	return pkt
}

func tplinkHubBuildPMT(pmtPID, videoPID, audioPID uint16) []byte {
	pkt := bytes.Repeat([]byte{0xFF}, 188)
	pkt[0] = 0x47
	pkt[1] = byte(0x40 | ((pmtPID >> 8) & 0x1F))
	pkt[2] = byte(pmtPID & 0xFF)
	pkt[3] = 0x10
	pkt[4] = 0x00
	entries := []byte{
		0x1B, byte(0xE0 | ((videoPID >> 8) & 0x1F)), byte(videoPID & 0xFF), 0xF0, 0x00,
		0x0F, byte(0xE0 | ((audioPID >> 8) & 0x1F)), byte(audioPID & 0xFF), 0xF0, 0x00,
	}
	secLen := 9 + len(entries) + 4
	sec := pkt[5:]
	sec[0] = 0x02
	sec[1] = byte(0xB0 | ((secLen >> 8) & 0x0F))
	sec[2] = byte(secLen & 0xFF)
	sec[3], sec[4] = 0x00, 0x01
	sec[5] = 0xC1
	sec[8] = byte(0xE0 | ((videoPID >> 8) & 0x1F))
	sec[9] = byte(videoPID & 0xFF)
	sec[10], sec[11] = 0xF0, 0x00
	copy(sec[12:], entries)
	return pkt
}

func tplinkHubBuildPES(streamID byte, pts90k uint64, bounded bool, payload []byte) []byte {
	hdr := make([]byte, 14)
	hdr[0], hdr[1], hdr[2] = 0x00, 0x00, 0x01
	hdr[3] = streamID
	if bounded && len(payload)+8 <= 0xFFFF {
		binary.BigEndian.PutUint16(hdr[4:6], uint16(8+len(payload)))
	}
	hdr[6] = 0x80
	hdr[7] = 0x80
	hdr[8] = 0x05
	pts := pts90k & ((1 << 33) - 1)
	hdr[9] = byte(0x21 | (((pts >> 30) & 0x07) << 1))
	hdr[10] = byte((pts >> 22) & 0xFF)
	hdr[11] = byte(0x01 | (((pts >> 15) & 0x7F) << 1))
	hdr[12] = byte((pts >> 7) & 0xFF)
	hdr[13] = byte(0x01 | ((pts & 0x7F) << 1))
	return append(hdr, payload...)
}

func tplinkHubPacketizePES(pid uint16, pes []byte) []byte {
	var out bytes.Buffer
	cc := byte(0)
	first := true
	for off := 0; off < len(pes); {
		pkt := make([]byte, 188)
		pkt[0] = 0x47
		pkt[1] = byte((pid >> 8) & 0x1F)
		if first {
			pkt[1] |= 0x40
			first = false
		}
		pkt[2] = byte(pid & 0xFF)
		rem := len(pes) - off
		if rem >= 184 {
			pkt[3] = 0x10 | (cc & 0x0F)
			copy(pkt[4:], pes[off:off+184])
			off += 184
		} else {
			pkt[3] = 0x30 | (cc & 0x0F)
			afLen := (184 - rem) - 1
			pkt[4] = byte(afLen)
			if afLen > 0 {
				pkt[5] = 0x00
				for i := 6; i < 5+afLen; i++ {
					pkt[i] = 0xFF
				}
			}
			copy(pkt[5+afLen:], pes[off:])
			off = len(pes)
		}
		cc++
		out.Write(pkt)
	}
	return out.Bytes()
}

func startMockTPLink8800ForHub(t *testing.T, tsParts [][]byte, lockAccount bool) (string, int, *atomic.Int32, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 8800 mock: %v", err)
	}
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	var hits atomic.Int32

	hashedPwd := tplink.HashPasswordSHA256(tplinkHubTestCred)
	aesKey, aesIV := tplink.DeriveStreamAESKeys(tplinkHubTestUser, tplinkHubTestKeyNonce, hashedPwd)

	md5Hex := func(s string) string {
		sum := md5.Sum([]byte(s))
		return hex.EncodeToString(sum[:])
	}

	readLine := func(br *bufio.Reader) (string, error) {
		l, err := br.ReadString('\n')
		if err != nil {
			return "", err
		}
		return strings.TrimRight(l, "\r\n"), nil
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				for {
					reqLine, err := readLine(br)
					if err != nil || !strings.HasPrefix(reqLine, "POST /stream ") {
						return
					}
					hdrs := map[string]string{}
					for {
						l, err := readLine(br)
						if err != nil {
							return
						}
						if l == "" {
							break
						}
						if k, v, ok := strings.Cut(l, ":"); ok {
							hdrs[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
						}
					}

					auth := hdrs["authorization"]
					if auth == "" {
						_, _ = fmt.Fprintf(c, "HTTP/1.1 401 Unauthorized\r\nWWW-Authenticate: Digest realm=%q, nonce=%q, encrypt_type=\"3\"\r\nConnection: keep-alive\r\nContent-Length: 0\r\n\r\n",
							tplinkHubTestRealm, tplinkHubTestNonce)
						continue
					}
					if lockAccount {
						body := `{"error_code":-40404,"lock_time":1800}`
						_, _ = fmt.Fprintf(c, "HTTP/1.1 401 Unauthorized\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
						return
					}

					ha1 := md5Hex(tplinkHubTestUser + ":" + tplinkHubTestRealm + ":" + hashedPwd)
					ha2 := md5Hex("POST:/stream")
					wantResp := md5Hex(ha1 + ":" + tplinkHubTestNonce + ":" + ha2)
					if !strings.Contains(strings.ToLower(auth), wantResp) {
						_, _ = io.WriteString(c, "HTTP/1.1 401 Unauthorized\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
						return
					}

					_, _ = fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: multipart/mixed; boundary=%s\r\nKey-Exchange: nonce=%q\r\nX-Session-Id: %s\r\n\r\n",
						tplink.DeviceStreamBoundary, tplinkHubTestKeyNonce, tplinkHubTestSessionID)

					// Drain client JSON preview request part.
					for {
						l, err := readLine(br)
						if err != nil {
							return
						}
						if l == "--"+tplink.ClientStreamBoundary {
							break
						}
					}
					cl := 0
					for {
						l, err := readLine(br)
						if err != nil {
							return
						}
						if l == "" {
							break
						}
						if k, v, ok := strings.Cut(l, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "content-length") {
							cl, _ = strconv.Atoi(strings.TrimSpace(v))
						}
					}
					if cl > 0 {
						_, _ = io.CopyN(io.Discard, br, int64(cl))
					}

					block, _ := aes.NewCipher(aesKey)
					for _, rawTS := range tsParts {
						padded := tplink.PKCS7Pad(rawTS, aes.BlockSize)
						ct := make([]byte, len(padded))
						cipher.NewCBCEncrypter(block, aesIV).CryptBlocks(ct, padded)
						_, _ = fmt.Fprintf(c, "--%s\r\nContent-Type: video/mp2t\r\nContent-Length: %d\r\nX-If-Encrypt: 1\r\n\r\n",
							tplink.DeviceStreamBoundary, len(ct))
						if _, err := c.Write(ct); err != nil {
							return
						}
						_, _ = io.WriteString(c, "\r\n")
					}
					// Keep socket open until viewer/hub closes cleanly.
					_, _ = io.Copy(io.Discard, br)
					return
				}
			}(conn)
		}
	}()

	return host, port, &hits, func() { _ = ln.Close() }
}

func startMockTPLinkRTSPForHub(t *testing.T) (*mockRTSPServer, string, int) {
	t.Helper()
	h264Key, _ := base64.StdEncoding.DecodeString(rtspTestH264KeyB64)
	h264P, _ := base64.StdEncoding.DecodeString(rtspTestH264PB64)
	nalus := fmp4.SplitAnnexB(h264Key)
	if len(nalus) < 3 {
		t.Fatalf("expected >=3 H.264 NALUs in fixture, got %d", len(nalus))
	}
	spsB64 := base64.StdEncoding.EncodeToString(nalus[0])
	ppsB64 := base64.StdEncoding.EncodeToString(nalus[1])
	pNALUs := fmp4.SplitAnnexB(h264P)

	sdp := strings.Join([]string{
		"v=0",
		"o=- 0 0 IN IP4 127.0.0.1",
		"s=TP-Link Mock",
		"t=0 0",
		"a=control:*",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		"a=fmtp:96 packetization-mode=1; sprop-parameter-sets=" + spsB64 + "," + ppsB64,
		"a=control:trackID=1",
		"",
	}, "\r\n")

	cfg := mockRTSPConfig{
		authMode: "digest",
		username: tplinkHubTestUser,
		realm:    tplinkHubTestRealm,
		sdp:      sdp,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			idrPkt := wrapInterleaved(0, buildTestRTP(96, true, 1, 90000, makeH264STAPA(nalus...)))
			pPkt := wrapInterleaved(0, buildTestRTP(96, true, 2, 93600, pNALUs[0]))
			writeMu.Lock()
			_, _ = conn.Write(idrPkt)
			_, _ = conn.Write(pPkt)
			writeMu.Unlock()
		},
	}
	setMockRTSPCfgTestCred(&cfg, tplinkHubTestCred)
	srv := startMockRTSPServer(t, cfg)
	host, portStr, _ := net.SplitHostPort(srv.addr())
	port, _ := strconv.Atoi(portStr)
	return srv, host, port
}

func TestNewTPLinkSourceNative8800PrimaryAndHubFanOut(t *testing.T) {
	h264Key, _ := base64.StdEncoding.DecodeString(rtspTestH264KeyB64)
	h264P, _ := base64.StdEncoding.DecodeString(rtspTestH264PB64)
	adts0, _ := base64.StdEncoding.DecodeString(rtspTestADTS0B64)

	const (
		pmtPID   = 0x1000
		videoPID = 0x0100
		audioPID = 0x0101
	)
	part1 := append(tplinkHubBuildPAT(pmtPID), tplinkHubBuildPMT(pmtPID, videoPID, audioPID)...)
	part1 = append(part1, tplinkHubPacketizePES(videoPID, tplinkHubBuildPES(0xE0, 90000, true, h264Key))...)
	part1 = append(part1, tplinkHubPacketizePES(audioPID, tplinkHubBuildPES(0xC0, 90000, true, adts0))...)
	part2 := tplinkHubPacketizePES(videoPID, tplinkHubBuildPES(0xE0, 93600, true, h264P))

	host, streamPort, hits8800, stop8800 := startMockTPLink8800ForHub(t, [][]byte{part1, part2}, false)
	defer stop8800()

	var selectedTransport atomic.Value
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		opts := TPLinkSourceOptions{
			Host:       host,
			Port:       443,
			StreamPort: streamPort,
			RTSPPort:   554,
			User:       tplinkHubTestUser,
			Channel:    key.Channel,
			Stream:     key.Stream,
			Timeout:    3 * time.Second,
		}
		setTPLinkSourceTestCred(&opts, tplinkHubTestCred)
		src, err := NewTPLinkSource(ctx, opts)
		if err != nil {
			return nil, err
		}
		if tp, ok := src.(interface{ Transport() string }); ok {
			selectedTransport.Store(tp.Transport())
		}
		return src, nil
	}, Config{
		IdleGrace: 100 * time.Millisecond,
	})
	defer hub.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	key := StreamKey{DeviceID: "tapo-cam-1", Channel: 0, Stream: 0}
	subFMP4, err := hub.Subscribe(ctx, key, ModeFMP4)
	if err != nil {
		t.Fatalf("Subscribe ModeFMP4: %v", err)
	}
	defer subFMP4.Close()

	subRaw, err := hub.Subscribe(ctx, key, ModeRaw)
	if err != nil {
		t.Fatalf("Subscribe ModeRaw: %v", err)
	}
	defer subRaw.Close()

	if got := selectedTransport.Load(); got != TPLinkTransportHTTP8800 {
		t.Fatalf("Transport = %v, want %q", got, TPLinkTransportHTTP8800)
	}
	if hits8800.Load() != 1 {
		t.Fatalf("expected single shared upstream :8800 connection, got %d", hits8800.Load())
	}

	var sawInit, sawChunk bool
	deadline := time.After(3 * time.Second)
	for !(sawInit && sawChunk) {
		select {
		case pkt, ok := <-subFMP4.Packets():
			if !ok {
				t.Fatal("ModeFMP4 subscriber channel closed unexpectedly")
			}
			if !pkt.IsText && len(pkt.Payload) > 0 {
				if pkt.Payload[0] == TagFMP4Init {
					sawInit = true
				}
				if pkt.Payload[0] == TagFMP4Chunk {
					sawChunk = true
				}
			}
		case <-deadline:
			t.Fatalf("timeout waiting for ModeFMP4 packets (init=%v chunk=%v)", sawInit, sawChunk)
		}
	}

	var sawRawCfg, sawRawKey bool
	deadline2 := time.After(3 * time.Second)
	for !(sawRawCfg && sawRawKey) {
		select {
		case pkt, ok := <-subRaw.Packets():
			if !ok {
				t.Fatal("ModeRaw subscriber channel closed unexpectedly")
			}
			if !pkt.IsText && len(pkt.Payload) > 0 {
				if pkt.Payload[0] == TagRawConfig {
					sawRawCfg = true
				}
				if pkt.Payload[0] == TagRawVideoKey {
					sawRawKey = true
				}
			}
		case <-deadline2:
			t.Fatalf("timeout waiting for ModeRaw packets (cfg=%v key=%v)", sawRawCfg, sawRawKey)
		}
	}
}

func TestNewTPLinkSourceRTSPFallbackWhen8800Refused(t *testing.T) {
	// Grab a guaranteed-closed TCP port for :8800 refusal.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen temp: %v", err)
	}
	_, closedPortStr, _ := net.SplitHostPort(closedLn.Addr().String())
	closedPort, _ := strconv.Atoi(closedPortStr)
	_ = closedLn.Close()

	rtspSrv, host, rtspPort := startMockTPLinkRTSPForHub(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Test VIGI NVR fallback path: IsNVR=true, Channel=2 (0-based -> ch1=3), Stream=1 -> /live/3/2/avm.
	opts := TPLinkSourceOptions{
		Host:       host,
		Port:       443,
		StreamPort: closedPort,
		RTSPPort:   rtspPort,
		User:       tplinkHubTestUser,
		Channel:    2,
		Stream:     1,
		IsNVR:      true,
		Timeout:    2 * time.Second,
	}
	setTPLinkSourceTestCred(&opts, tplinkHubTestCred)

	src, err := NewTPLinkSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewTPLinkSource fallback: %v", err)
	}
	defer src.Close()

	tp, ok := src.(interface{ Transport() string })
	if !ok || tp.Transport() != TPLinkTransportRTSP {
		t.Fatalf("Transport = %q, want %q", tp.Transport(), TPLinkTransportRTSP)
	}

	frame, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame on RTSP fallback: %v", err)
	}
	if frame.Kind != dahua.FrameVideo || frame.Codec != dahua.CodecH264 || !frame.IsKeyframe {
		t.Fatalf("unexpected fallback frame: %+v", frame)
	}

	rtspSrv.mu.Lock()
	uris := append([]string(nil), rtspSrv.uris...)
	rtspSrv.mu.Unlock()
	foundNVRPath := false
	for _, u := range uris {
		if strings.HasSuffix(u, "/live/3/2/avm") {
			foundNVRPath = true
			break
		}
	}
	if !foundNVRPath {
		t.Fatalf("expected VIGI NVR RTSP path /live/3/2/avm, got URIs: %v", uris)
	}
}

func TestNewTPLinkSourcePort2020Skips8800DirectlyToRTSP(t *testing.T) {
	// Start a live :8800 listener to prove Port == 2020 NEVER dials it!
	_, streamPort, hits8800, stop8800 := startMockTPLink8800ForHub(t, nil, false)
	defer stop8800()

	rtspSrv, host, rtspPort := startMockTPLinkRTSPForHub(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := TPLinkSourceOptions{
		Host:       host,
		Port:       tplink.DefaultONVIFPort, // 2020 -> ONVIF-only Tapo skips :8800
		StreamPort: streamPort,
		RTSPPort:   rtspPort,
		User:       tplinkHubTestUser,
		Channel:    0,
		Stream:     0,
		Timeout:    2 * time.Second,
	}
	setTPLinkSourceTestCred(&opts, tplinkHubTestCred)

	src, err := NewTPLinkSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewTPLinkSource port=2020: %v", err)
	}
	defer src.Close()

	if hits8800.Load() != 0 {
		t.Fatalf("Port == 2020 must skip :8800, got %d dials to :8800", hits8800.Load())
	}
	if tp := src.(interface{ Transport() string }).Transport(); tp != TPLinkTransportRTSP {
		t.Fatalf("Transport = %q, want %q", tp, TPLinkTransportRTSP)
	}

	frame, err := src.ReadFrame(ctx)
	if err != nil || frame.Kind != dahua.FrameVideo || !frame.IsKeyframe {
		t.Fatalf("ReadFrame = (%+v, %v), want H.264 keyframe", frame, err)
	}

	rtspSrv.mu.Lock()
	uris := append([]string(nil), rtspSrv.uris...)
	rtspSrv.mu.Unlock()
	foundIPCPath := false
	for _, u := range uris {
		if strings.HasSuffix(u, "/stream1") {
			foundIPCPath = true
			break
		}
	}
	if !foundIPCPath {
		t.Fatalf("expected IPC RTSP path /stream1, got URIs: %v", uris)
	}
}

func TestNewTPLinkSourceRTSPFallbackMakeKeyFrameONVIFAndLockoutNoFallback(t *testing.T) {
	// 1. Mock ONVIF server on custom Port verifying MakeKeyFrame triggers SetSynchronizationPoint.
	var syncCalls atomic.Int32
	onvifSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(body, "GetSystemDateAndTime"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetSystemDateAndTimeResponse/></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetServices"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetServicesResponse><tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>http://127.0.0.1/onvif/media_service</tds:XAddr></tds:Service></tds:GetServicesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetProfiles"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><trt:GetProfilesResponse><trt:Profiles token="profile_1"><tt:Name>mainStream</tt:Name></trt:Profiles></trt:GetProfilesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "SetSynchronizationPoint"):
			syncCalls.Add(1)
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><trt:SetSynchronizationPointResponse/></s:Body></s:Envelope>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer onvifSrv.Close()

	u, _ := url.Parse(onvifSrv.URL)
	_, onvifPortStr, _ := net.SplitHostPort(u.Host)
	onvifPort, _ := strconv.Atoi(onvifPortStr)

	closedLn, _ := net.Listen("tcp", "127.0.0.1:0")
	_, closedPortStr, _ := net.SplitHostPort(closedLn.Addr().String())
	closedPort, _ := strconv.Atoi(closedPortStr)
	_ = closedLn.Close()

	_, host, rtspPort := startMockTPLinkRTSPForHub(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := TPLinkSourceOptions{
		Host:       host,
		Port:       onvifPort,
		StreamPort: closedPort,
		RTSPPort:   rtspPort,
		User:       tplinkHubTestUser,
		Channel:    0,
		Stream:     0,
		Timeout:    2 * time.Second,
	}
	setTPLinkSourceTestCred(&opts, tplinkHubTestCred)

	src, err := NewTPLinkSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewTPLinkSource: %v", err)
	}
	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}
	if syncCalls.Load() != 1 {
		t.Fatalf("expected 1 ONVIF SetSynchronizationPoint call, got %d", syncCalls.Load())
	}
	_ = src.Close()
	if !errors.Is(src.MakeKeyFrame(), tplink.ErrSessionClosed) {
		t.Fatal("expected ErrSessionClosed after Close")
	}

	// 2. Lockout on :8800 must NOT fall back to RTSP.
	lockHost, lockPort, _, stopLocked := startMockTPLink8800ForHub(t, nil, true)
	defer stopLocked()

	lockOpts := TPLinkSourceOptions{
		Host:       lockHost,
		Port:       443,
		StreamPort: lockPort,
		RTSPPort:   rtspPort,
		User:       tplinkHubTestUser,
		Timeout:    2 * time.Second,
	}
	setTPLinkSourceTestCred(&lockOpts, tplinkHubTestCred)

	_, err = NewTPLinkSource(ctx, lockOpts)
	if !errors.Is(err, tplink.ErrAccountLocked) {
		t.Fatalf("expected ErrAccountLocked without RTSP fallback, got %v", err)
	}
}
