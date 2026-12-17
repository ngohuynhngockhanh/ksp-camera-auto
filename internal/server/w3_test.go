package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/talk"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/vmsuplink"
)

func newW3TestServer(t *testing.T, devices []config.Device, liveFactory livehub.SourceFactory) (*Server, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(dir, "config.yaml")
	cfg.CamerasFile = filepath.Join(dir, "cameras.yaml")
	cfg.Server.Username = "admin"
	cfg.Server.Password = "adminpass"
	cfg.Server.ViewerUsername = "viewer"
	cfg.Server.ViewerPassword = "viewerpass"
	cfg.Events.Enabled = false
	cfg.Events.CaptureSnapshots = false
	cfg.EventStore.Enabled = true
	cfg.EventStore.DBPath = filepath.Join(dir, "kspcam.sqlite")
	cfg.VMSUplink.Enabled = true
	cfg.VMSUplink.BoxID = "inut-w3-test-box"
	cfg.VMSUplink.BoxName = "W3 Test Box"
	cfg.Talk.Enabled = true
	cfg.Talk.MaxBroadcastTargets = 3

	inv, err := config.LoadInventory(cfg.CamerasFile)
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	for _, d := range devices {
		if err := inv.Upsert(d); err != nil {
			t.Fatalf("inv.Upsert(%s): %v", d.ID, err)
		}
	}

	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	if liveFactory != nil {
		srv.liveHub.Close()
		srv.liveHub = livehub.New(liveFactory, livehub.Config{
			MaxStreams: 4,
			IdleGrace:  50 * time.Millisecond,
		})
	}
	srv.registerW3Routes(srv.mux)
	srv.mcp.RegisterW3Tools()

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
	})
	return srv, ts
}

type w3MockTalkSession struct {
	transport talk.TransportKind
	codec     talk.Codec
	mu        sync.Mutex
	buf       []byte
	closed    bool
}

func (m *w3MockTalkSession) Transport() talk.TransportKind { return m.transport }
func (m *w3MockTalkSession) Codec() talk.Codec             { return m.codec }
func (m *w3MockTalkSession) SampleRate() int               { return talk.DefaultSampleRate }
func (m *w3MockTalkSession) WriteAudio(_ context.Context, g711 []byte) error {
	m.mu.Lock()
	m.buf = append(m.buf, g711...)
	m.mu.Unlock()
	return nil
}
func (m *w3MockTalkSession) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	return nil
}

// Synthetic H.264 Annex-B SPS + PPS + IDR + P-frame for livehub fMP4 testing.
var (
	w3TestSPS = []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1E, 0xDA, 0x02, 0x80, 0xB4, 0x88}
	w3TestPPS = []byte{0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80}
	w3TestIDR = []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x00, 0x11, 0x22, 0x33, 0x44}
	w3TestP   = []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x9A, 0x22, 0x33, 0x44, 0x55}
)

type w3MockLiveSource struct {
	frames []dahua.MediaFrame
	idx    int
}

func (s *w3MockLiveSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if s.idx >= len(s.frames) {
		<-ctx.Done()
		return dahua.MediaFrame{}, ctx.Err()
	}
	f := s.frames[s.idx]
	s.idx++
	return f, nil
}
func (s *w3MockLiveSource) MakeKeyFrame() error { return nil }
func (s *w3MockLiveSource) Close() error        { return nil }
func (s *w3MockLiveSource) Transport() string   { return "dvrip" }

func parseW3MP4Boxes(data []byte) ([]string, error) {
	var out []string
	off := 0
	for off < len(data) {
		if len(data)-off < 8 {
			return nil, errors.New("truncated mp4 box header")
		}
		sz := int(binary.BigEndian.Uint32(data[off : off+4]))
		typ := string(data[off+4 : off+8])
		if sz < 8 || off+sz > len(data) {
			return nil, errors.New("invalid mp4 box size for " + typ)
		}
		out = append(out, typ)
		off += sz
	}
	return out, nil
}

func TestW3VMSHandshakeCatalogFeedDeterrenceAndSecurity(t *testing.T) {
	idr := append(append(append([]byte(nil), w3TestSPS...), w3TestPPS...), w3TestIDR...)
	liveFactory := func(_ context.Context, _ livehub.StreamKey) (livehub.StreamSource, error) {
		return &w3MockLiveSource{
			frames: []dahua.MediaFrame{
				{Kind: dahua.FrameVideo, Codec: dahua.CodecH264, IsKeyframe: true, FPS: 25, TimestampMs: 1000, Payload: idr},
				{Kind: dahua.FrameAudio, Codec: dahua.CodecG711A, SampleRate: 8000, Channels: 1, TimestampMs: 1020, Payload: []byte{0xD5, 0xD5, 0xD5, 0xD5}},
				{Kind: dahua.FrameVideo, Codec: dahua.CodecH264, IsKeyframe: false, FPS: 25, TimestampMs: 1040, Payload: w3TestP},
			},
		}, nil
	}

	secretPass := "UltraSecretCamPass!987"
	devices := []config.Device{
		{
			ID:       "cam-front",
			Name:     "Cổng Trước",
			Host:     "192.168.10.50",
			Port:     37777,
			Vendor:   config.VendorDahua,
			Username: "admin",
			Password: secretPass,
		},
		{
			ID:       "cam-rtsp-label",
			Name:     "rtsp://admin:leaked@192.168.10.51:554/stream1",
			Host:     "192.168.10.51",
			Port:     80,
			Vendor:   config.VendorHikvision,
			Username: "admin",
			Password: secretPass,
		},
	}

	srv, ts := newW3TestServer(t, devices, liveFactory)
	client := ts.Client()

	// 1. Pair-token route strictly Admin-only (anonymous -> 401, viewer -> 403, admin -> 200).
	reqAnon, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/vms/pair-token", bytes.NewReader([]byte(`{}`)))
	reqAnon.Header.Set("Accept", "application/json")
	respAnon, err := client.Do(reqAnon)
	if err != nil {
		t.Fatalf("anon pair-token: %v", err)
	}
	respAnon.Body.Close()
	if respAnon.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous POST /api/vms/pair-token = %d, want 401", respAnon.StatusCode)
	}

	reqViewer, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/vms/pair-token", bytes.NewReader([]byte(`{}`)))
	reqViewer.SetBasicAuth("viewer", "viewerpass")
	respViewer, err := client.Do(reqViewer)
	if err != nil {
		t.Fatalf("viewer pair-token: %v", err)
	}
	respViewer.Body.Close()
	if respViewer.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer POST /api/vms/pair-token = %d, want 403", respViewer.StatusCode)
	}

	reqAdmin, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/vms/pair-token", bytes.NewReader([]byte(`{"ttlMinutes":60,"label":"ControlRoom"}`)))
	reqAdmin.SetBasicAuth("admin", "adminpass")
	respAdmin, err := client.Do(reqAdmin)
	if err != nil {
		t.Fatalf("admin pair-token: %v", err)
	}
	var pairInfo vmsuplink.PairTokenInfo
	if err := json.NewDecoder(respAdmin.Body).Decode(&pairInfo); err != nil {
		t.Fatalf("decode pairInfo: %v", err)
	}
	respAdmin.Body.Close()
	if respAdmin.StatusCode != http.StatusOK || !strings.HasPrefix(pairInfo.PairingToken, "kspvms_") {
		t.Fatalf("admin POST /api/vms/pair-token = %d %+v", respAdmin.StatusCode, pairInfo)
	}

	// GET /api/vms/pair-token must NEVER echo pairing_token.
	reqGetPair, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/vms/pair-token", nil)
	reqGetPair.SetBasicAuth("admin", "adminpass")
	respGetPair, _ := client.Do(reqGetPair)
	getBody, _ := io.ReadAll(respGetPair.Body)
	respGetPair.Body.Close()
	if strings.Contains(string(getBody), pairInfo.PairingToken) {
		t.Fatalf("GET /api/vms/pair-token leaked pairing token!")
	}

	// 2. POST /api/vms/handshake -> verify Ed25519 signature over canonical kspvms-v1|...
	nonce := "aabbccdd11223344aabbccdd11223344"
	hsPayload, _ := json.Marshal(vmsuplink.HandshakeRequest{
		ClientID:     "ksp-vms-win-01",
		ClientName:   "KSP VMS Control Room",
		Nonce:        nonce,
		PairingToken: pairInfo.PairingToken,
	})
	respHS, err := client.Post(ts.URL+"/api/vms/handshake", "application/json", bytes.NewReader(hsPayload))
	if err != nil {
		t.Fatalf("POST /api/vms/handshake: %v", err)
	}
	var hs vmsuplink.HandshakeResponse
	if err := json.NewDecoder(respHS.Body).Decode(&hs); err != nil {
		t.Fatalf("decode handshake: %v", err)
	}
	respHS.Body.Close()
	if respHS.StatusCode != http.StatusOK {
		t.Fatalf("handshake HTTP %d", respHS.StatusCode)
	}
	pubBytes, _ := base64.StdEncoding.DecodeString(hs.BoxPubKeyEd25519)
	sigBytes, _ := base64.StdEncoding.DecodeString(hs.SigEd25519)
	canonical := "kspvms-v1|" + hs.BoxID + "|" + hs.MachineID + "|" + hs.Nonce + "|" + strconv.FormatInt(hs.TS, 10)
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(canonical), sigBytes) {
		t.Fatalf("handshake Ed25519 signature invalid for canonical %q", canonical)
	}

	// 3. Strictly reject ?token= query parameter (401) across /api/vms/*
	respQ, err := client.Get(ts.URL + "/api/vms/catalog?token=" + hs.SessionToken)
	if err != nil {
		t.Fatalf("catalog query token: %v", err)
	}
	respQ.Body.Close()
	if respQ.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/vms/catalog?token=... = %d, want 401", respQ.StatusCode)
	}

	// 4. GET /api/vms/catalog with Bearer header -> ZERO passwords, ZERO rtsp:// URLs, ZERO hosts!
	reqCat, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/vms/catalog", nil)
	reqCat.Header.Set("Authorization", "Bearer "+hs.SessionToken)
	respCat, err := client.Do(reqCat)
	if err != nil {
		t.Fatalf("GET /api/vms/catalog: %v", err)
	}
	catRaw, _ := io.ReadAll(respCat.Body)
	respCat.Body.Close()
	if respCat.StatusCode != http.StatusOK {
		t.Fatalf("catalog HTTP %d: %s", respCat.StatusCode, string(catRaw))
	}
	catStr := string(catRaw)
	for _, forbidden := range []string{secretPass, "rtsp://", "192.168.10.50", "192.168.10.51", pairInfo.PairingToken} {
		if strings.Contains(catStr, forbidden) {
			t.Fatalf("/api/vms/catalog leaked forbidden string %q in %s", forbidden, catStr)
		}
	}
	var cat vmsCatalogResponse
	if err := json.Unmarshal(catRaw, &cat); err != nil || len(cat.Cameras) != 2 || cat.BoxID != "inut-w3-test-box" {
		t.Fatalf("unexpected catalog: %+v err=%v", cat, err)
	}

	// 5. GET /api/vms/feed/cam-front?ch=0&stream=0&format=fmp4 -> stripped 1-byte tags, dropped IsText/G.711, valid ISO-BMFF!
	feedCtx, feedCancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer feedCancel()
	reqFeed, _ := http.NewRequestWithContext(feedCtx, http.MethodGet, ts.URL+"/api/vms/feed/cam-front?ch=0&stream=0&format=fmp4", nil)
	reqFeed.Header.Set("Authorization", "Bearer "+hs.SessionToken)
	respFeed, err := client.Do(reqFeed)
	if err != nil {
		t.Fatalf("GET /api/vms/feed fmp4: %v", err)
	}
	feedBytes, _ := io.ReadAll(respFeed.Body)
	respFeed.Body.Close()
	if respFeed.StatusCode != http.StatusOK || respFeed.Header.Get("Content-Type") != "video/mp4" {
		t.Fatalf("feed status=%d ct=%q", respFeed.StatusCode, respFeed.Header.Get("Content-Type"))
	}
	if respFeed.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("feed Cache-Control=%q, want no-store", respFeed.Header.Get("Cache-Control"))
	}
	boxes, err := parseW3MP4Boxes(feedBytes)
	if err != nil {
		t.Fatalf("invalid ISO-BMFF output from /api/vms/feed?format=fmp4: %v (len=%d)", err, len(feedBytes))
	}
	if joined := strings.Join(boxes, ","); !strings.HasPrefix(joined, "ftyp,moov,moof,mdat") {
		t.Fatalf("expected ftyp,moov,moof,mdat prefix, got %s", joined)
	}

	// 6. GET /api/vms/feed/cam-front?format=ws -> forwards raw livehub binary+JSON frames over WS!
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/vms/feed/cam-front?ch=0&stream=0&format=ws"
	wsCtx, wsCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer wsCancel()
	wsConn, _, err := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + hs.SessionToken}},
	})
	if err != nil {
		t.Fatalf("WS /api/vms/feed?format=ws dial: %v", err)
	}
	sawInitTag := false
	sawChunkTag := false
	for i := 0; i < 6 && !(sawInitTag && sawChunkTag); i++ {
		mt, data, rerr := wsConn.Read(wsCtx)
		if rerr != nil {
			break
		}
		if mt == websocket.MessageBinary && len(data) > 1 {
			if data[0] == livehub.TagFMP4Init {
				sawInitTag = true
			} else if data[0] == livehub.TagFMP4Chunk {
				sawChunkTag = true
			}
		}
	}
	_ = wsConn.Close(websocket.StatusNormalClosure, "done")
	if !sawInitTag || !sawChunkTag {
		t.Fatalf("WS feed did not deliver tagged livehub frames: init=%v chunk=%v", sawInitTag, sawChunkTag)
	}

	// 7. POST /api/vms/deterrence delegates to W0 triggerDeterrence (alarm_out + pulseMs clamp).
	mockAO := &fakeAlarmOutCamera{}
	origOpen := openCamera
	openCamera = func(_ context.Context, _ config.Device, _ time.Duration) (camera.Camera, error) {
		return mockAO, nil
	}

	detBody := `{"deviceId":"cam-front","channel":1,"target":"alarm_out","enable":true,"pulseMs":99999}`
	reqDet, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/vms/deterrence", strings.NewReader(detBody))
	reqDet.Header.Set("Authorization", "Bearer "+hs.SessionToken)
	reqDet.Header.Set("Content-Type", "application/json")
	respDet, err := client.Do(reqDet)
	if err != nil {
		openCamera = origOpen
		t.Fatalf("POST /api/vms/deterrence: %v", err)
	}
	detRaw, _ := io.ReadAll(respDet.Body)
	respDet.Body.Close()
	openCamera = origOpen
	if respDet.StatusCode != http.StatusOK || mockAO.gotChannel != 1 || !mockAO.gotEnable || mockAO.gotPulseMs != 10000 {
		t.Fatalf("VMS deterrence failed: status=%d body=%s mock=(ch=%d en=%v pulse=%d)",
			respDet.StatusCode, string(detRaw), mockAO.gotChannel, mockAO.gotEnable, mockAO.gotPulseMs)
	}

	// 8. GET /api/vms/events/stream with Last-Event-ID replays missed SQLite event + live event.
	srv.events.Publish(eventbus.Event{
		ID:         "ev-cursor-1",
		DeviceID:   "cam-front",
		DeviceName: "Cổng Trước",
		EventType:  eventbus.EventHuman,
		State:      eventbus.StatePulse,
		Summary:    "Anchor event",
	})
	srv.events.Publish(eventbus.Event{
		ID:         "ev-cursor-2",
		DeviceID:   "cam-front",
		DeviceName: "Cổng Trước",
		EventType:  eventbus.EventFire,
		State:      eventbus.StatePulse,
		Summary:    "Replayed missed fire event",
	})

	sseCtx, sseCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer sseCancel()
	reqSSE, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/vms/events/stream", nil)
	reqSSE.Header.Set("Authorization", "Bearer "+hs.SessionToken)
	reqSSE.Header.Set("Last-Event-ID", "ev-cursor-1")
	respSSE, err := client.Do(reqSSE)
	if err != nil {
		t.Fatalf("GET /api/vms/events/stream: %v", err)
	}
	sc := bufio.NewScanner(respSSE.Body)
	sawReplayed := false
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, "ev-cursor-2") {
			sawReplayed = true
			sseCancel()
			break
		}
	}
	respSSE.Body.Close()
	if !sawReplayed {
		t.Fatalf("expected Last-Event-ID cursor replay of ev-cursor-2 on /api/vms/events/stream")
	}

	// 9. MCP safe tool kspcam_vms_uplink_status: reports box_id, fingerprint, active_sessions==1, NEVER echoes pairing token!
	res, err := srv.mcp.Registry().Call(context.Background(), "kspcam_vms_uplink_status", nil)
	if err != nil || res.IsError || len(res.Content) == 0 {
		t.Fatalf("kspcam_vms_uplink_status failed: err=%v res=%+v", err, res)
	}
	mcpText := res.Content[0].Text
	if strings.Contains(mcpText, pairInfo.PairingToken) || strings.Contains(mcpText, hs.SessionToken) {
		t.Fatalf("MCP kspcam_vms_uplink_status leaked secret token: %s", mcpText)
	}
	var snap vmsuplink.StatusSnapshot
	if err := json.Unmarshal([]byte(mcpText), &snap); err != nil {
		t.Fatalf("unmarshal MCP status: %v", err)
	}
	if snap.BoxID != "inut-w3-test-box" || snap.PubKeyFingerprint == "" || snap.ActiveSessions != 1 || !snap.HasPairingToken {
		t.Fatalf("unexpected MCP uplink status snapshot: %+v", snap)
	}

	// 10. DELETE /api/vms/pair-token revokes token and invalidates active VMS Bearer sessions!
	reqDel, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/vms/pair-token", nil)
	reqDel.SetBasicAuth("admin", "adminpass")
	respDel, err := client.Do(reqDel)
	if err != nil {
		t.Fatalf("DELETE /api/vms/pair-token: %v", err)
	}
	respDel.Body.Close()
	if respDel.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/vms/pair-token = %d, want 200", respDel.StatusCode)
	}
	reqCatRevoked, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/vms/catalog", nil)
	reqCatRevoked.Header.Set("Authorization", "Bearer "+hs.SessionToken)
	respCatRevoked, _ := client.Do(reqCatRevoked)
	respCatRevoked.Body.Close()
	if respCatRevoked.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected revoked VMS session to return 401, got %d", respCatRevoked.StatusCode)
	}
}

type w3MockPTZRecorderCam struct {
	camera.Camera
	mu       sync.Mutex
	ptzCode  string
	ptzSpeed int
	ptzStart bool
}

func (c *w3MockPTZRecorderCam) Close() error { return nil }
func (c *w3MockPTZRecorderCam) PTZMove(_ context.Context, _ int, code string, speed int, start bool) error {
	c.mu.Lock()
	c.ptzCode = code
	c.ptzSpeed = speed
	c.ptzStart = start
	c.mu.Unlock()
	return nil
}
func (c *w3MockPTZRecorderCam) FindRecordings(_ context.Context, ch int, _, _ time.Time) ([]dahua.Recording, error) {
	return []dahua.Recording{
		{
			Channel:   ch,
			StartTime: "2026-12-17 10:00:00",
			EndTime:   "2026-12-17 10:15:00",
			Length:    12345678,
			Type:      "dav",
		},
	}, nil
}
func (c *w3MockPTZRecorderCam) StreamPlayback(_ context.Context, _ io.Writer, _ int, _, _ time.Time) error {
	return nil
}
func (c *w3MockPTZRecorderCam) StreamNative(_ context.Context, _ io.Writer, _ int, _, _ time.Time) error {
	return nil
}
func (c *w3MockPTZRecorderCam) StreamPlaybackFast(_ context.Context, _ io.Writer, _ int, _, _ time.Time) error {
	return nil
}

var _ camera.Recorder = (*w3MockPTZRecorderCam)(nil)

func TestW3VMSPTZRecordingsAndTalkWS(t *testing.T) {
	mockCam := &w3MockPTZRecorderCam{}
	origOpen := openCamera
	openCamera = func(_ context.Context, _ config.Device, _ time.Duration) (camera.Camera, error) {
		return mockCam, nil
	}
	t.Cleanup(func() { openCamera = origOpen })

	mockTalk := &w3MockTalkSession{transport: talk.TransportRTSPBackchannel, codec: talk.CodecPCMA}
	origTalkOpener := talkOpener
	talkOpener = func(_ context.Context, _ config.Device, _ talk.OpenOptions) (talk.Session, error) {
		return mockTalk, nil
	}
	t.Cleanup(func() { talkOpener = origTalkOpener })

	_, ts := newW3TestServer(t, []config.Device{
		{ID: "cam-ptz-1", Name: "PTZ 1", Host: "10.0.2.1", Port: 37777, Vendor: config.VendorDahua},
	}, nil)
	client := ts.Client()

	// Mint pairing token + handshake to obtain Bearer session token.
	reqMint, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/vms/pair-token", strings.NewReader(`{}`))
	reqMint.SetBasicAuth("admin", "adminpass")
	respMint, _ := client.Do(reqMint)
	var pairInfo vmsuplink.PairTokenInfo
	_ = json.NewDecoder(respMint.Body).Decode(&pairInfo)
	respMint.Body.Close()

	hsBody, _ := json.Marshal(vmsuplink.HandshakeRequest{
		ClientID:     "vms-2",
		Nonce:        "1234567890abcdef1234567890abcdef",
		PairingToken: pairInfo.PairingToken,
	})
	respHS, _ := client.Post(ts.URL+"/api/vms/handshake", "application/json", bytes.NewReader(hsBody))
	var hs vmsuplink.HandshakeResponse
	_ = json.NewDecoder(respHS.Body).Decode(&hs)
	respHS.Body.Close()

	// 1. POST /api/vms/ptz
	reqPTZ, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/vms/ptz", strings.NewReader(`{"deviceId":"cam-ptz-1","channel":0,"code":"Left","speed":5,"start":true}`))
	reqPTZ.Header.Set("Authorization", "Bearer "+hs.SessionToken)
	respPTZ, err := client.Do(reqPTZ)
	if err != nil {
		t.Fatalf("POST /api/vms/ptz: %v", err)
	}
	respPTZ.Body.Close()
	if respPTZ.StatusCode != http.StatusOK || mockCam.ptzCode != "Left" || mockCam.ptzSpeed != 5 || !mockCam.ptzStart {
		t.Fatalf("VMS PTZ failed: status=%d got=(%q,%d,%v)", respPTZ.StatusCode, mockCam.ptzCode, mockCam.ptzSpeed, mockCam.ptzStart)
	}

	// 2. GET /api/vms/recordings/cam-ptz-1 -> boxclient-aligned {"segments":[{startTime,endTime,size,type,channel}]}
	reqRec, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/vms/recordings/cam-ptz-1?ch=0&start=2026-12-17T09:00:00Z&end=2026-12-17T11:00:00Z", nil)
	reqRec.Header.Set("Authorization", "Bearer "+hs.SessionToken)
	respRec, err := client.Do(reqRec)
	if err != nil {
		t.Fatalf("GET /api/vms/recordings: %v", err)
	}
	var recOut struct {
		Segments []vmsRecordingSegment `json:"segments"`
	}
	_ = json.NewDecoder(respRec.Body).Decode(&recOut)
	respRec.Body.Close()
	if respRec.StatusCode != http.StatusOK || len(recOut.Segments) != 1 || recOut.Segments[0].Size != 12345678 {
		t.Fatalf("VMS recordings failed: status=%d out=%+v", respRec.StatusCode, recOut)
	}

	// 3. WS /api/vms/talk/cam-ptz-1?codec=pcma&rate=8000 with Bearer header (and ?token= rejected!)
	wsBadURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/vms/talk/cam-ptz-1?token=" + hs.SessionToken
	ctxBad, cancelBad := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelBad()
	if cBad, respBad, err := websocket.Dial(ctxBad, wsBadURL, nil); err == nil {
		_ = cBad.Close(websocket.StatusNormalClosure, "")
		t.Fatalf("expected ?token= WS dial to fail with 401")
	} else if respBad != nil && respBad.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for ?token= WS dial, got %d", respBad.StatusCode)
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/vms/talk/cam-ptz-1?ch=0&codec=pcma&rate=8000"
	ctxTalk, cancelTalk := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelTalk()
	conn, _, err := websocket.Dial(ctxTalk, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + hs.SessionToken}},
	})
	if err != nil {
		t.Fatalf("WS /api/vms/talk dial: %v", err)
	}
	_, _, err = conn.Read(ctxTalk) // ready frame
	if err != nil {
		t.Fatalf("WS /api/vms/talk read ready: %v", err)
	}
	wantALaw := talk.EncodeALaw(talk.GenerateTonePCM16(587, 40, talk.DefaultSampleRate, 0.7))
	if err := conn.Write(ctxTalk, websocket.MessageBinary, wantALaw); err != nil {
		t.Fatalf("WS /api/vms/talk write: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mockTalk.mu.Lock()
		n := len(mockTalk.buf)
		mockTalk.mu.Unlock()
		if n == len(wantALaw) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "done")
	if len(mockTalk.buf) != len(wantALaw) {
		t.Fatalf("VMS talk audio len = %d, want %d", len(mockTalk.buf), len(wantALaw))
	}
}

func TestW3TalkWSAndToneBroadcast(t *testing.T) {
	devices := []config.Device{
		{ID: "cam-1", Host: "10.0.1.1", Port: 37777, Vendor: config.VendorDahua},
		{ID: "cam-2", Host: "10.0.1.2", Port: 80, Vendor: config.VendorHikvision},
		{ID: "cam-3", Host: "10.0.1.3", Port: 80, Vendor: config.VendorONVIF},
		{ID: "cam-4", Host: "10.0.1.4", Port: 37777, Vendor: config.VendorDahua},
	}

	s1 := &w3MockTalkSession{transport: talk.TransportRTSPBackchannel, codec: talk.CodecPCMA}
	s2 := &w3MockTalkSession{transport: talk.TransportHikISAPI, codec: talk.CodecPCMU}

	origOpener := talkOpener
	origInterval := talkToneFrameInterval
	talkOpener = func(_ context.Context, dev config.Device, _ talk.OpenOptions) (talk.Session, error) {
		switch dev.ID {
		case "cam-1":
			return s1, nil
		case "cam-2":
			return s2, nil
		default:
			return nil, errors.New("camera offline")
		}
	}
	talkToneFrameInterval = 0
	t.Cleanup(func() {
		talkOpener = origOpener
		talkToneFrameInterval = origInterval
	})

	_, ts := newW3TestServer(t, devices, nil)
	client := ts.Client()

	// 1. Capabilities endpoint: viewer forbidden (403), admin allowed (200).
	reqCapV, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/talk/capabilities?id=cam-2", nil)
	reqCapV.SetBasicAuth("viewer", "viewerpass")
	respCapV, _ := client.Do(reqCapV)
	respCapV.Body.Close()
	if respCapV.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer GET /api/talk/capabilities = %d, want 403", respCapV.StatusCode)
	}

	reqCapA, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/talk/capabilities?id=cam-2", nil)
	reqCapA.SetBasicAuth("admin", "adminpass")
	respCapA, err := client.Do(reqCapA)
	if err != nil {
		t.Fatalf("GET /api/talk/capabilities: %v", err)
	}
	var caps talk.Capabilities
	_ = json.NewDecoder(respCapA.Body).Decode(&caps)
	respCapA.Body.Close()
	if respCapA.StatusCode != http.StatusOK || !caps.Supported || len(caps.Transports) < 2 {
		t.Fatalf("unexpected capabilities: %d %+v", respCapA.StatusCode, caps)
	}

	// 2. POST /api/talk/tone enforces MaxBroadcastTargets (configured to 3; 4 targets -> 400).
	reqOver, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/talk/tone", strings.NewReader(`{"ids":["cam-1","cam-2","cam-3","cam-4"]}`))
	reqOver.SetBasicAuth("admin", "adminpass")
	respOver, _ := client.Do(reqOver)
	respOver.Body.Close()
	if respOver.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when exceeding max_broadcast_targets=3, got %d", respOver.StatusCode)
	}

	// 3. POST /api/talk/tone across 2 healthy + 1 offline target -> 200 OK with per-target isolation.
	reqTone, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/talk/tone", strings.NewReader(`{"ids":["cam-1","cam-2","cam-3"],"freqHz":587,"durationMs":120}`))
	reqTone.SetBasicAuth("admin", "adminpass")
	respTone, err := client.Do(reqTone)
	if err != nil {
		t.Fatalf("POST /api/talk/tone: %v", err)
	}
	var toneOut struct {
		OK      bool                `json:"ok"`
		FreqHz  float64             `json:"freqHz"`
		Results []talk.TargetStatus `json:"results"`
	}
	_ = json.NewDecoder(respTone.Body).Decode(&toneOut)
	respTone.Body.Close()
	if respTone.StatusCode != http.StatusOK || !toneOut.OK || len(toneOut.Results) != 3 {
		t.Fatalf("unexpected tone result: status=%d %+v", respTone.StatusCode, toneOut)
	}
	if !toneOut.Results[0].OK || !toneOut.Results[1].OK || toneOut.Results[2].OK {
		t.Fatalf("expected per-target isolation [ok,ok,err], got %+v", toneOut.Results)
	}

	// 4. WS /api/talk/ws?ids=cam-1,cam-2 streams PCM16LE -> transcoded G.711A/U concurrently!
	s1.mu.Lock()
	s1.buf = nil
	s1.mu.Unlock()
	s2.mu.Lock()
	s2.buf = nil
	s2.mu.Unlock()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/talk/ws?ids=cam-1,cam-2&codec=pcm16&rate=8000"
	wsCtx, wsCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer wsCancel()
	wsConn, _, err := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization": []string{"Basic " + base64.StdEncoding.EncodeToString([]byte("admin:adminpass"))},
		},
	})
	if err != nil {
		t.Fatalf("WS /api/talk/ws dial: %v", err)
	}
	mt, readyRaw, err := wsConn.Read(wsCtx)
	if err != nil || mt != websocket.MessageText || !strings.Contains(string(readyRaw), `"type":"ready"`) {
		t.Fatalf("expected ready message, got mt=%v raw=%q err=%v", mt, string(readyRaw), err)
	}

	pcm := talk.GenerateTonePCM16(587, 40, talk.DefaultSampleRate, 0.7)
	if err := wsConn.Write(wsCtx, websocket.MessageBinary, talk.SamplesToPCM16LE(pcm)); err != nil {
		t.Fatalf("WS write PCM16: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s1.mu.Lock()
		n1 := len(s1.buf)
		s1.mu.Unlock()
		s2.mu.Lock()
		n2 := len(s2.buf)
		s2.mu.Unlock()
		if n1 == len(pcm) && n2 == len(pcm) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = wsConn.Close(websocket.StatusNormalClosure, "done")

	if !bytes.Equal(s1.buf, talk.EncodeALaw(pcm)) {
		t.Fatalf("cam-1 WS PCM16->PCMA mismatch (len=%d want=%d)", len(s1.buf), len(pcm))
	}
	if !bytes.Equal(s2.buf, talk.EncodeMuLaw(pcm)) {
		t.Fatalf("cam-2 WS PCM16->PCMU mismatch (len=%d want=%d)", len(s2.buf), len(pcm))
	}
}

func TestW3MCPTalkBroadcastToneLoopbackHikISAPI(t *testing.T) {
	// Exercise the real MCP tool kspcam_talk_broadcast_tone over loopback Hikvision ISAPI Digest HTTP!
	var (
		mu       sync.Mutex
		gotAudio int
	)
	hikMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			w.Header().Set("WWW-Authenticate", `Digest realm="hik-mcp", nonce="nonce99", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/ISAPI/System/TwoWayAudio/channels/1":
			_, _ = io.WriteString(w, `<TwoWayAudioChannel><id>1</id><enabled>true</enabled><audioCompressionType>G.711ulaw</audioCompressionType></TwoWayAudioChannel>`)
		case r.Method == http.MethodPut && r.URL.Path == "/ISAPI/System/TwoWayAudio/channels/1/open":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && r.URL.Path == "/ISAPI/System/TwoWayAudio/channels/1/audioData":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			gotAudio += len(b)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && r.URL.Path == "/ISAPI/System/TwoWayAudio/channels/1/close":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer hikMock.Close()

	u, _ := url.Parse(hikMock.URL)
	host, portStr, _ := net.SplitHostPort(u.Host)
	port, _ := strconv.Atoi(portStr)

	srv, _ := newW3TestServer(t, []config.Device{
		{ID: "hik-mcp-1", Host: host, Port: port, Vendor: config.VendorHikvision, Username: "admin", Password: "pw"},
	}, nil)

	args, _ := json.Marshal(map[string]any{
		"device_ids":  []string{"hik-mcp-1"},
		"freq_hz":     587,
		"duration_ms": 120,
		"transport":   "hik_isapi",
	})
	res, err := srv.mcp.Registry().Call(context.Background(), "kspcam_talk_broadcast_tone", args)
	if err != nil || res.IsError {
		t.Fatalf("MCP kspcam_talk_broadcast_tone failed: err=%v res=%+v", err, res)
	}
	var mcpToneOut struct {
		OK      bool                `json:"ok"`
		FreqHz  float64             `json:"freq_hz"`
		Results []talk.TargetStatus `json:"results"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].Text), &mcpToneOut); err != nil || !mcpToneOut.OK || len(mcpToneOut.Results) != 1 || !mcpToneOut.Results[0].OK {
		t.Fatalf("unexpected MCP tone response: %s (err=%v)", res.Content[0].Text, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotAudio < 800 {
		t.Fatalf("expected >=800 bytes of G.711 audio on mock Hikvision speaker, got %d", gotAudio)
	}
}
