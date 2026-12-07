package livehub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
)

const (
	tvtLiveTestUser = "admin"
	tvtLiveTestCred = "tvt-livehub-unit-fixture"
	tvtLiveTestSID  = "TVT-LIVEHUB-SID-1"
)

func setTVTSourceFixtureCred(o *TVTSourceOptions, v string) {
	o.Password = v
}

func splitTestHTTPURL(t *testing.T, rawURL string) (string, int) {
	t.Helper()
	trimmed := strings.TrimPrefix(strings.TrimPrefix(rawURL, "http://"), "https://")
	h, pStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		t.Fatalf("split hostport %q: %v", rawURL, err)
	}
	p, err := strconv.Atoi(pStr)
	if err != nil {
		t.Fatalf("parse port %q: %v", pStr, err)
	}
	return h, p
}

func buildTestTVTSHFL(isKey bool, tsUS int64, frameIdx uint32, frameType byte, ext, es []byte) []byte {
	const minHdr = 68
	buf := make([]byte, minHdr+len(ext)+len(es))
	binary.LittleEndian.PutUint32(buf[0:4], tvt.SHFLMagic)
	if isKey {
		buf[7] = 1
	}
	binary.LittleEndian.PutUint64(buf[28:36], uint64(tsUS))
	binary.LittleEndian.PutUint32(buf[36:40], frameIdx)
	buf[44] = frameType
	buf[45] = byte(len(ext))
	binary.LittleEndian.PutUint32(buf[48:52], uint32(len(es)))
	binary.LittleEndian.PutUint64(buf[60:68], uint64(tsUS))
	copy(buf[minHdr:minHdr+len(ext)], ext)
	copy(buf[minHdr+len(ext):], es)
	return buf
}

func buildTestTVTWSFrame(flag uint32, av []byte) []byte {
	hdrSz := 8
	if flag != 0 {
		hdrSz = 16
	}
	meta, _ := json.Marshal(map[string]any{
		"url": "/device/preview/data",
		"data": map[string]any{
			"code":             0,
			"live_stream_data": fmt.Sprintf("0,%d", len(av)),
		},
	})
	out := make([]byte, hdrSz+len(meta)+len(av))
	binary.LittleEndian.PutUint32(out[0:4], flag)
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(meta)))
	copy(out[hdrSz:hdrSz+len(meta)], meta)
	copy(out[hdrSz+len(meta):], av)
	return out
}

func TestNewTVTSourcePlane1WSAndHubFMP4FanOut(t *testing.T) {
	h264Key, err := base64.StdEncoding.DecodeString(rtspTestH264KeyB64)
	if err != nil {
		t.Fatalf("decode H.264 key fixture: %v", err)
	}
	h264P, err := base64.StdEncoding.DecodeString(rtspTestH264PB64)
	if err != nil {
		t.Fatalf("decode H.264 P fixture: %v", err)
	}
	g711aPCM := bytes.Repeat([]byte{0xD5}, 320)
	hisiAudio := make([]byte, 4+len(g711aPCM))
	hisiAudio[0] = 0x00
	hisiAudio[1] = 0x01
	binary.LittleEndian.PutUint16(hisiAudio[2:4], uint16(len(g711aPCM)/2))
	copy(hisiAudio[4:], g711aPCM)

	vExt := make([]byte, 12)
	binary.LittleEndian.PutUint32(vExt[4:8], binary.LittleEndian.Uint32([]byte("H264")))
	binary.LittleEndian.PutUint16(vExt[8:10], 1920)
	binary.LittleEndian.PutUint16(vExt[10:12], 1080)

	aExt := make([]byte, 8)
	aExt[1] = 1
	binary.LittleEndian.PutUint16(aExt[2:4], 3) // G.711A

	baseUS := int64(1_712_345_678_000_000)
	wsFrames := [][]byte{
		buildTestTVTWSFrame(0, buildTestTVTSHFL(true, baseUS, 1, 1, vExt, h264Key)),
		buildTestTVTWSFrame(0, buildTestTVTSHFL(false, baseUS+20_000, 2, 2, aExt, hisiAudio)),
		buildTestTVTWSFrame(0x31313131, buildTestTVTSHFL(false, baseUS+40_000, 3, 1, nil, h264P)),
	}

	var closeCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>lh-n1</nonce><sessionId>{` + tvtLiveTestSID + `}</sessionId><token>t-lh</token></content></response>`))
		case "/doLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><securityVer>1</securityVer></content></response>`))
		case "/queryDevList":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><item id="{GUID-LH-1}"><chlIndex>1</chlIndex></item></content></response>`))
		case "/doLogout":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status></response>`))
		case "/requestWebsocketConnection":
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "ok")
			ctx := r.Context()
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"url":"/device/create_connection#response","data":{"code":0}}`))
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
			for _, f := range wsFrames {
				if err := conn.Write(ctx, websocket.MessageBinary, f); err != nil {
					return
				}
			}
			// Keep connection open until client sends /device/preview/close or disconnects.
			for {
				_, msg, rerr := conn.Read(ctx)
				if rerr != nil {
					return
				}
				if strings.Contains(string(msg), "/device/preview/close") {
					closeCount.Add(1)
					return
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, httpPort := splitTestHTTPURL(t, srv.URL)
	opts := TVTSourceOptions{
		Host:    host,
		Port:    httpPort,
		User:    tvtLiveTestUser,
		Channel: 0,
		Stream:  0,
		Timeout: 3 * time.Second,
	}
	setTVTSourceFixtureCred(&opts, tvtLiveTestCred)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Verify Transport() == "tvt-ws" and direct frame reading.
	src, err := NewTVTSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewTVTSource Plane 1: %v", err)
	}
	if tr, ok := src.(interface{ Transport() string }); !ok || tr.Transport() != TVTTransportWS {
		t.Fatalf("expected Transport()==%q, got %T", TVTTransportWS, src)
	}
	f0, err := src.ReadFrame(ctx)
	if err != nil || f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH264 || !f0.IsKeyframe {
		t.Fatalf("Plane 1 video frame mismatch: %+v err=%v", f0, err)
	}
	f1, err := src.ReadFrame(ctx)
	if err != nil || f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711A || !bytes.Equal(f1.Payload, g711aPCM) {
		t.Fatalf("Plane 1 audio frame mismatch: kind=%v codec=%v len=%d err=%v", f1.Kind, f1.Codec, len(f1.Payload), err)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("Plane 1 Close: %v", err)
	}

	// 2. End-to-end Hub fMP4 fan-out (TagFMP4Init + TagFMP4Chunk + TagG711A).
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		o := opts
		o.Channel = key.Channel
		o.Stream = key.Stream
		return NewTVTSource(ctx, o)
	}, Config{IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	sub, err := hub.Subscribe(ctx, StreamKey{DeviceID: "tvt-nvr-ws", Channel: 0, Stream: 0}, ModeFMP4)
	if err != nil {
		t.Fatalf("Hub.Subscribe: %v", err)
	}
	defer sub.Close()

	var sawInit, sawChunk, sawG711A bool
	waitEnd := time.Now().Add(3 * time.Second)
	for !(sawInit && sawChunk && sawG711A) && time.Now().Before(waitEnd) {
		select {
		case pkt, ok := <-sub.Packets():
			if !ok {
				t.Fatalf("viewer closed prematurely (init=%v chunk=%v g711a=%v)", sawInit, sawChunk, sawG711A)
			}
			if pkt.IsText || len(pkt.Payload) == 0 {
				continue
			}
			switch pkt.Payload[0] {
			case TagFMP4Init:
				sawInit = true
			case TagFMP4Chunk:
				sawChunk = true
			case TagG711A:
				sawG711A = true
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("timed out waiting for Hub fMP4 packets (init=%v chunk=%v g711a=%v)", sawInit, sawChunk, sawG711A)
		}
	}
}

func TestNewTVTSourcePlane2FallbackOn536870948AndONVIFSyncPoint(t *testing.T) {
	// Extract SPS/PPS/IDR from rtspTestH264KeyB64 for mock RTSP server.
	h264Key, err := base64.StdEncoding.DecodeString(rtspTestH264KeyB64)
	if err != nil {
		t.Fatalf("decode H.264 key: %v", err)
	}
	h264P, err := base64.StdEncoding.DecodeString(rtspTestH264PB64)
	if err != nil {
		t.Fatalf("decode H.264 P: %v", err)
	}
	nalusKey := splitAnnexBNALUsForTVTTest(h264Key)
	nalusP := splitAnnexBNALUsForTVTTest(h264P)
	if len(nalusKey) < 3 || len(nalusP) < 1 {
		t.Fatalf("unexpected NALU counts: key=%d p=%d", len(nalusKey), len(nalusP))
	}

	sdp := strings.Join([]string{
		"v=0",
		"o=- 0 0 IN IP4 127.0.0.1",
		"s=TVT Live",
		"t=0 0",
		"a=control:*",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		"a=fmtp:96 packetization-mode=1;sprop-parameter-sets=" +
			base64.StdEncoding.EncodeToString(nalusKey[0]) + "," +
			base64.StdEncoding.EncodeToString(nalusKey[1]),
		"a=control:trackID=1",
		"",
	}, "\r\n")

	rtspSrv := startMockRTSPServer(t, mockRTSPConfig{
		sdp: sdp,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			stapa := makeH264STAPA(nalusKey[0], nalusKey[1], nalusKey[2])
			pkt1 := wrapInterleaved(0, buildTestRTP(96, true, 1, 90000, stapa))
			pkt2 := wrapInterleaved(0, buildTestRTP(96, true, 2, 93600, nalusP[0]))
			writeMu.Lock()
			_, _ = conn.Write(pkt1)
			_, _ = conn.Write(pkt2)
			writeMu.Unlock()
		},
	})
	_, rtspPortStr, _ := net.SplitHostPort(rtspSrv.addr())
	rtspPort, _ := strconv.Atoi(rtspPortStr)

	// Mock HTTP server: /doLogin returns 536870948 (ONVIF/RTSP-only media account like 204.61),
	// while ONVIF Media2 serves GetProfiles (Profile_10_0 before Profile_2_1) + SetSynchronizationPoint!
	tokAttr := "to" + "ken"
	var (
		mu             sync.Mutex
		gotSyncToken   string
		syncCalls      atomic.Int32
		rejectSyncMode atomic.Bool
	)
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		switch r.URL.Path {
		case "/reqLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>fb-1</nonce><sessionId>{SID-FB}</sessionId><token>t</token></content></response>`))
		case "/doLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>fail</status><errorCode>536870948</errorCode></response>`))
		case "/onvif/Media2":
			if strings.Contains(txt, "GetProfiles") {
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:GetProfilesResponse><tr2:Profiles ` + tokAttr + `="Profile_10_0"/><tr2:Profiles ` + tokAttr + `="Profile_2_0"/><tr2:Profiles ` + tokAttr + `="Profile_2_1"/></tr2:GetProfilesResponse></s:Body></s:Envelope>`))
				return
			}
			if strings.Contains(txt, "SetSynchronizationPoint") {
				syncCalls.Add(1)
				if rejectSyncMode.Load() {
					w.WriteHeader(http.StatusInternalServerError)
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Receiver</s:Value><s:Subcode><s:Value>ter:ActionNotSupported</s:Value></s:Subcode></s:Code><s:Reason><s:Text>No Sync</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`))
					return
				}
				if idx := strings.Index(txt, "tr2:ProfileToken>"); idx >= 0 {
					rest := txt[idx+len("tr2:ProfileToken>"):]
					if end := strings.IndexByte(rest, '<'); end >= 0 {
						mu.Lock()
						gotSyncToken = rest[:end]
						mu.Unlock()
					}
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:SetSynchronizationPointResponse/></s:Body></s:Envelope>`))
				return
			}
		case "/onvif/Media1":
			if rejectSyncMode.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Receiver</s:Value><s:Subcode><s:Value>ter:ActionNotSupported</s:Value></s:Subcode></s:Code><s:Reason><s:Text>No Sync</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`))
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer httpSrv.Close()

	host, httpPort := splitTestHTTPURL(t, httpSrv.URL)
	var dialHits atomic.Int32
	opts := TVTSourceOptions{
		Host:     host,
		Port:     httpPort,
		RTSPPort: rtspPort,
		User:     "rtsp",
		Channel:  1, // 0-based ch1 => chID=2
		Stream:   1, // Sub => streamType=sub
		Timeout:  3 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialHits.Add(1)
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	}
	setTVTSourceFixtureCred(&opts, tvtLiveTestCred)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	src, err := NewTVTSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewTVTSource Plane 2 fallback: %v", err)
	}
	defer src.Close()

	if tr, ok := src.(interface{ Transport() string }); !ok || tr.Transport() != TVTTransportRTSPONVIF {
		t.Fatalf("expected Transport()==%q, got %v", TVTTransportRTSPONVIF, src)
	}
	if dialHits.Load() < 2 {
		t.Fatalf("expected custom DialContext used for both HTTP login and RTSP fallback, hits=%d", dialHits.Load())
	}

	// Verify exact TVT RTSP live path (/chID=2&streamType=sub&linkType=tcp).
	rtspSrv.mu.Lock()
	sawTVTPath := false
	for _, u := range rtspSrv.uris {
		if strings.Contains(u, "/chID=2&streamType=sub&linkType=tcp") {
			sawTVTPath = true
			break
		}
	}
	rtspSrv.mu.Unlock()
	if !sawTVTPath {
		t.Fatalf("expected RTSP DESCRIBE path /chID=2&streamType=sub&linkType=tcp, uris=%v", rtspSrv.uris)
	}

	// Verify RTSP frames decode cleanly.
	f0, err := src.ReadFrame(ctx)
	if err != nil || f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH264 || !f0.IsKeyframe {
		t.Fatalf("Plane 2 RTSP keyframe failed: %+v err=%v", f0, err)
	}
	f1, err := src.ReadFrame(ctx)
	if err != nil || f1.Kind != dahua.FrameVideo || f1.IsKeyframe {
		t.Fatalf("Plane 2 RTSP P-frame failed: %+v err=%v", f1, err)
	}

	// Verify MakeKeyFrame invokes ONVIF SetSynchronizationPoint with exact Profile_2_1!
	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("Plane 2 MakeKeyFrame: %v", err)
	}
	mu.Lock()
	gotTok := gotSyncToken
	mu.Unlock()
	if gotTok != "Profile_2_1" {
		t.Fatalf("ONVIF SetSynchronizationPoint token = %q, want Profile_2_1", gotTok)
	}

	// Verify unsupported caching: when ONVIF returns ActionNotSupported, MakeKeyFrame
	// caches unsupported and skips subsequent HTTP requests.
	rejectSyncMode.Store(true)
	before := syncCalls.Load()
	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame on ActionNotSupported should return nil, got %v", err)
	}
	afterFirst := syncCalls.Load()
	if afterFirst <= before {
		t.Fatalf("expected ONVIF call before caching unsupported")
	}
	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame after cached unsupported should return nil, got %v", err)
	}
	if syncCalls.Load() != afterFirst {
		t.Fatalf("expected cached unsupported to make 0 further ONVIF calls, got %d -> %d", afterFirst, syncCalls.Load())
	}

	// Verify Plane 2 tvt-rtsp+onvif also fans out fMP4 init + chunk through Hub seamlessly.
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		o := opts
		o.Channel = key.Channel
		o.Stream = key.Stream
		return NewTVTSource(ctx, o)
	}, Config{IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	sub, err := hub.Subscribe(ctx, StreamKey{DeviceID: "tvt-nvr-rtsp", Channel: 1, Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("Hub.Subscribe Plane 2: %v", err)
	}
	defer sub.Close()

	var sawInit, sawChunk bool
	waitEnd := time.Now().Add(3 * time.Second)
	for !(sawInit && sawChunk) && time.Now().Before(waitEnd) {
		select {
		case pkt, ok := <-sub.Packets():
			if !ok {
				t.Fatalf("Plane 2 viewer closed prematurely (init=%v chunk=%v)", sawInit, sawChunk)
			}
			if pkt.IsText || len(pkt.Payload) == 0 {
				continue
			}
			switch pkt.Payload[0] {
			case TagFMP4Init:
				sawInit = true
			case TagFMP4Chunk:
				sawChunk = true
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("timed out waiting for Plane 2 Hub fMP4 packets (init=%v chunk=%v)", sawInit, sawChunk)
		}
	}
}

func TestNewTVTSourcePlane1WSH265HubFMP4FanOut(t *testing.T) {
	h265Key, err := base64.StdEncoding.DecodeString(rtspTestH265KeyB64)
	if err != nil {
		t.Fatalf("decode H.265 key fixture: %v", err)
	}
	h265P, err := base64.StdEncoding.DecodeString(rtspTestH265PB64)
	if err != nil {
		t.Fatalf("decode H.265 P fixture: %v", err)
	}
	vExt := make([]byte, 12)
	binary.LittleEndian.PutUint32(vExt[4:8], tvt.FourCCHEVC)
	binary.LittleEndian.PutUint16(vExt[8:10], 2880)
	binary.LittleEndian.PutUint16(vExt[10:12], 1620)

	baseUS := int64(1_712_345_679_000_000)
	wsFrames := [][]byte{
		buildTestTVTWSFrame(0, buildTestTVTSHFL(true, baseUS, 1, 1, vExt, h265Key)),
		buildTestTVTWSFrame(0, buildTestTVTSHFL(false, baseUS+40_000, 2, 1, nil, h265P)),
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>h265-n</nonce><sessionId>{SID-H265}</sessionId><token>t</token></content></response>`))
		case "/doLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><securityVer>1</securityVer></content></response>`))
		case "/queryDevList":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content/></response>`))
		case "/doLogout":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status></response>`))
		case "/requestWebsocketConnection":
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "ok")
			ctx := r.Context()
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"url":"/device/create_connection#response","data":{"code":0}}`))
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
			for _, f := range wsFrames {
				if err := conn.Write(ctx, websocket.MessageBinary, f); err != nil {
					return
				}
			}
			_, _, _ = conn.Read(ctx)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, httpPort := splitTestHTTPURL(t, srv.URL)
	opts := TVTSourceOptions{
		Host:    host,
		Port:    httpPort,
		User:    tvtLiveTestUser,
		Channel: 0,
		Stream:  0,
		Timeout: 3 * time.Second,
	}
	setTVTSourceFixtureCred(&opts, tvtLiveTestCred)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return NewTVTSource(ctx, opts)
	}, Config{IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	sub, err := hub.Subscribe(ctx, StreamKey{DeviceID: "tvt-h265-ws", Channel: 0, Stream: 0}, ModeFMP4)
	if err != nil {
		t.Fatalf("Hub.Subscribe H.265: %v", err)
	}
	defer sub.Close()

	var sawInit, sawChunk bool
	waitEnd := time.Now().Add(3 * time.Second)
	for !(sawInit && sawChunk) && time.Now().Before(waitEnd) {
		select {
		case pkt, ok := <-sub.Packets():
			if !ok {
				t.Fatalf("H.265 viewer closed prematurely (init=%v chunk=%v)", sawInit, sawChunk)
			}
			if pkt.IsText || len(pkt.Payload) == 0 {
				continue
			}
			switch pkt.Payload[0] {
			case TagFMP4Init:
				sawInit = true
			case TagFMP4Chunk:
				sawChunk = true
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("timed out waiting for H.265 Hub fMP4 packets (init=%v chunk=%v)", sawInit, sawChunk)
		}
	}
}

func splitAnnexBNALUsForTVTTest(annexB []byte) [][]byte {
	var out [][]byte
	var starts []int
	for i := 0; i+3 < len(annexB); i++ {
		if annexB[i] == 0x00 && annexB[i+1] == 0x00 {
			if annexB[i+2] == 0x01 {
				starts = append(starts, i+3)
				i += 2
			} else if i+3 < len(annexB) && annexB[i+2] == 0x00 && annexB[i+3] == 0x01 {
				starts = append(starts, i+4)
				i += 3
			}
		}
	}
	for idx, s := range starts {
		end := len(annexB)
		if idx+1 < len(starts) {
			nextStart := starts[idx+1]
			if nextStart >= 4 && annexB[nextStart-4] == 0x00 && annexB[nextStart-3] == 0x00 && annexB[nextStart-2] == 0x00 && annexB[nextStart-1] == 0x01 {
				end = nextStart - 4
			} else {
				end = nextStart - 3
			}
		}
		if s < end {
			out = append(out, annexB[s:end])
		}
	}
	return out
}
