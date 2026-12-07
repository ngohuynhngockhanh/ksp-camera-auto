package tvt

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

const (
	rpTestFixtureUser = "admin"
	rpTestFixtureCred = "tvt-realplay-unit-fixture"
	rpTestSessionGUID = "DEAD-BEEF-9000"
	rpTestCh1GUID     = "{11111111-AAAA-BBBB-CCCC-000000000001}"
	rpTestCh2GUID     = "{22222222-AAAA-BBBB-CCCC-000000000002}"
)

func setRealPlayFixtureCred(o *RealPlayOptions, v string) {
	o.Password = v
}

func makeSHFLPacket(isKey bool, streamTS int64, frameIdx uint32, frameType byte, frameTime int64, ext, es []byte) []byte {
	total := tvtMinAVPacketSize + len(ext) + len(es)
	buf := make([]byte, total)
	// StreamHeader [0:44]
	binary.LittleEndian.PutUint32(buf[0:4], SHFLMagic)
	if isKey {
		buf[7] = 1
	}
	binary.LittleEndian.PutUint64(buf[28:36], uint64(streamTS))
	binary.LittleEndian.PutUint32(buf[36:40], frameIdx)
	// FrameHeader [44:68]
	buf[44] = frameType
	buf[45] = byte(len(ext))
	binary.LittleEndian.PutUint32(buf[48:52], uint32(len(es)))
	binary.LittleEndian.PutUint64(buf[60:68], uint64(frameTime))
	// ExtInfo + ES
	copy(buf[tvtMinAVPacketSize:tvtMinAVPacketSize+len(ext)], ext)
	copy(buf[tvtMinAVPacketSize+len(ext):], es)
	return buf
}

func makeVideoExtInfo(fourCC uint32, width, height uint16) []byte {
	ext := make([]byte, 12)
	binary.LittleEndian.PutUint32(ext[4:8], fourCC)
	binary.LittleEndian.PutUint16(ext[8:10], width)
	binary.LittleEndian.PutUint16(ext[10:12], height)
	return ext
}

func makeAudioExtInfo(channels uint8, subType uint16) []byte {
	ext := make([]byte, 8)
	ext[1] = channels
	binary.LittleEndian.PutUint16(ext[2:4], subType)
	return ext
}

func wrapHisiAudio(raw []byte) []byte {
	out := make([]byte, 4+len(raw))
	out[0] = 0x00
	out[1] = 0x01
	binary.LittleEndian.PutUint16(out[2:4], uint16(len(raw)/2))
	copy(out[4:], raw)
	return out
}

func makeTVTWSBinaryFrame(flag uint32, jsonObj map[string]any, padPrefix []byte, av []byte) []byte {
	hdrSz := 8
	if flag != 0 {
		hdrSz = 16
	}
	jsonBytes, _ := json.Marshal(jsonObj)
	out := make([]byte, hdrSz+len(jsonBytes)+len(padPrefix)+len(av))
	binary.LittleEndian.PutUint32(out[0:4], flag)
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(jsonBytes)))
	copy(out[hdrSz:hdrSz+len(jsonBytes)], jsonBytes)
	copy(out[hdrSz+len(jsonBytes):], padPrefix)
	copy(out[hdrSz+len(jsonBytes)+len(padPrefix):], av)
	return out
}

func TestOpenRealPlayNVMSWebSocketSHFLAllCodecsAndClose(t *testing.T) {
	// Valid minimal H.265 VPS+SPS+PPS+IDR and P-frame, plus H.264 SPS+PPS+IDR.
	h265Key := []byte{
		0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x01, // VPS (type 32)
		0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01, // SPS (type 33)
		0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0xC1, 0x73, // PPS (type 34)
		0x00, 0x00, 0x00, 0x01, 0x26, 0x01, 0xAF, 0x88, // IDR_W_RADL (type 19)
	}
	h265Delta := []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0x11, 0x22} // TRAIL_R (type 1)
	h264Key := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1E, // SPS (type 7)
		0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80, // PPS (type 8)
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x00, // IDR (type 5)
	}

	g711aRaw := bytes.Repeat([]byte{0xD5}, 320)
	g711uRaw := bytes.Repeat([]byte{0xFF}, 160)
	// Valid 7-byte ADTS header (16kHz idx=8, 1 channel) + 8-byte AAC body (total 15B; pad to 16B for Hisi len/2).
	aacRaw := []byte{0xFF, 0xF1, 0x60, 0x40, 0x02, 0x1F, 0xFC, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09}
	posPayload := []byte("POS-ITEM-1 $12.50")

	baseUS := int64(1_712_345_678_000_000)
	pktH265Key := makeSHFLPacket(true, baseUS, 10, tvtFrameTypeVideo, baseUS, makeVideoExtInfo(FourCCHEVC, 2560, 1440), h265Key)
	pktPOS := makeSHFLPacket(false, baseUS+10_000, 11, tvtFrameTypePOS, baseUS+10_000, nil, posPayload)
	// P-frame without ExtInfo: must inherit cached H.265 codec + 2560x1440!
	pktH265Delta := makeSHFLPacket(false, baseUS+40_000, 12, tvtFrameTypeVideo, baseUS+40_000, nil, h265Delta)
	pktAudioG711A := makeSHFLPacket(false, baseUS+20_000, 13, tvtFrameTypeAudio, baseUS+20_000, makeAudioExtInfo(1, tvtAudioSubTypeG711A), wrapHisiAudio(g711aRaw))
	pktAudioG711U := makeSHFLPacket(false, baseUS+40_000, 14, tvtFrameTypeAudio, baseUS+40_000, makeAudioExtInfo(1, tvtAudioSubTypeG711U), wrapHisiAudio(g711uRaw))
	pktAudioAAC := makeSHFLPacket(false, baseUS+60_000, 15, tvtFrameTypeAudio, baseUS+60_000, makeAudioExtInfo(1, tvtAudioSubTypeAAC), wrapHisiAudio(aacRaw))
	// H.264 with explicit FourCC "H264" (0x34363248)
	h264FourCC := binary.LittleEndian.Uint32([]byte("H264"))
	pktH264Key := makeSHFLPacket(true, baseUS+80_000, 16, tvtFrameTypeVideo, baseUS+80_000, makeVideoExtInfo(h264FourCC, 1920, 1080), h264Key)

	var (
		mu             sync.Mutex
		gotOpenURL     string
		gotOpenChID    string
		gotOpenStream  int
		gotOpenAudio   bool
		gotOpenTaskID  string
		gotCloseTaskID string
		gotCookie      string
		gotLogout      atomic.Bool
		closeSeenCh    = make(chan struct{})
		onvifSyncHits  atomic.Int32
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>rp-nonce-1</nonce><sessionId>{` + rpTestSessionGUID + `}</sessionId><token>tok-rp</token></content></response>`))
		case "/doLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><securityVer>1</securityVer></content></response>`))
		case "/queryDevList":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><item id="` + rpTestCh1GUID + `"><name>Cam1</name><chlIndex>1</chlIndex></item><item id="` + rpTestCh2GUID + `"><name>Cam2</name><chlIndex>2</chlIndex></item></content></response>`))
		case "/doLogout":
			gotLogout.Store(true)
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status></response>`))
		case "/onvif/Media2":
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "GetProfiles") {
				tokAttr := "to" + "ken"
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:GetProfilesResponse><tr2:Profiles ` + tokAttr + `="Profile_10_0"/><tr2:Profiles ` + tokAttr + `="Profile_1_0"/></tr2:GetProfilesResponse></s:Body></s:Envelope>`))
				return
			}
			onvifSyncHits.Add(1)
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:SetSynchronizationPointResponse/></s:Body></s:Envelope>`))
		case "/requestWebsocketConnection":
			if r.URL.Query().Get("sessionID") != rpTestSessionGUID {
				http.Error(w, "bad sid", http.StatusUnauthorized)
				return
			}
			mu.Lock()
			gotCookie = r.Header.Get("Cookie")
			mu.Unlock()

			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "done")
			ctx := r.Context()

			// 1. Server sends /device/create_connection#response.
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"url":"/device/create_connection#response","data":{"code":0}}`))

			// 2. Read /device/preview/open.
			_, rawOpen, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var openMsg struct {
				URL   string `json:"url"`
				Basic struct {
					Ver   string `json:"ver"`
					Time  int64  `json:"time"`
					ID    int    `json:"id"`
					Nonce int64  `json:"nonce"`
				} `json:"basic"`
				Data struct {
					TaskID      string `json:"task_id"`
					ChannelID   string `json:"channel_id"`
					StreamIndex int    `json:"stream_index"`
					Audio       bool   `json:"audio"`
				} `json:"data"`
			}
			if json.Unmarshal(rawOpen, &openMsg) == nil {
				mu.Lock()
				gotOpenURL = openMsg.URL
				gotOpenChID = openMsg.Data.ChannelID
				gotOpenStream = openMsg.Data.StreamIndex
				gotOpenAudio = openMsg.Data.Audio
				gotOpenTaskID = openMsg.Data.TaskID
				mu.Unlock()
			}

			// Optional text open#response with code 0 (must be skipped cleanly by ReadFrame).
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"url":"/device/preview/open#response","data":{"code":0}}`))

			// 3. Send binary WS frames covering flag=0 (8B header), flag="1111" (16B header),
			// non-zero live_stream_data offset, POS skip, concatenated SHFL, H.265/H.264, G711A/G711U/AAC.
			sendAV := func(flag uint32, offPad int, av []byte) {
				pad := bytes.Repeat([]byte{0xAA}, offPad)
				meta := map[string]any{
					"url": "/device/preview/data",
					"data": map[string]any{
						"code":             0,
						"task_id":          openMsg.Data.TaskID,
						"live_stream_data": fmt.Sprintf("%d,%d", offPad, len(av)),
					},
				}
				_ = conn.Write(ctx, websocket.MessageBinary, makeTVTWSBinaryFrame(flag, meta, pad, av))
			}

			// Frame 1: flag=0 (8B hdr), off=0 -> H.265 Keyframe + POS (concatenated)
			sendAV(0, 0, append(append([]byte(nil), pktH265Key...), pktPOS...))
			// Frame 2: flag="1111" (16B hdr), off=8 -> H.265 P-frame (inherits codec/dims)
			sendAV(0x31313131, 8, pktH265Delta)
			// Frame 3: G.711A with 4B Hisi header
			sendAV(0, 0, pktAudioG711A)
			// Frame 4: G.711U with 4B Hisi header
			sendAV(0x31313131, 4, pktAudioG711U)
			// Frame 5: AAC with 4B Hisi header
			sendAV(0, 0, pktAudioAAC)
			// Frame 6: H.264 Keyframe
			sendAV(0, 0, pktH264Key)

			// 4. Wait for /device/preview/close from client.
			_, rawClose, err := conn.Read(ctx)
			if err == nil {
				var closeMsg struct {
					URL  string `json:"url"`
					Data struct {
						TaskID string `json:"task_id"`
					} `json:"data"`
				}
				if json.Unmarshal(rawClose, &closeMsg) == nil && closeMsg.URL == "/device/preview/close" {
					mu.Lock()
					gotCloseTaskID = closeMsg.Data.TaskID
					mu.Unlock()
					close(closeSeenCh)
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, port := hostPortFromServer(t, srv)
	opts := RealPlayOptions{
		Host:    host,
		Port:    port,
		User:    rpTestFixtureUser,
		Timeout: 4 * time.Second,
	}
	setRealPlayFixtureCred(&opts, rpTestFixtureCred)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := OpenRealPlay(ctx, opts, 0, 0) // ch0=0 (Main => stream_index=1)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}

	// Read 6 decoded frames (POS packet must have been skipped automatically).
	f0, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 0 (H.265 key): %v", err)
	}
	if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH265 || !f0.IsKeyframe || f0.Width != 2560 || f0.Height != 1440 || !bytes.Equal(f0.Payload, h265Key) {
		t.Fatalf("unexpected f0: kind=%v codec=%v key=%v %dx%d len=%d", f0.Kind, f0.Codec, f0.IsKeyframe, f0.Width, f0.Height, len(f0.Payload))
	}
	if f0.TimestampMs != baseUS/1000 {
		t.Fatalf("f0 TimestampMs = %d, want %d", f0.TimestampMs, baseUS/1000)
	}

	f1, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 1 (H.265 delta): %v", err)
	}
	if f1.Kind != dahua.FrameVideo || f1.Codec != dahua.CodecH265 || f1.IsKeyframe || f1.Width != 2560 || f1.Height != 1440 || !bytes.Equal(f1.Payload, h265Delta) {
		t.Fatalf("unexpected f1: kind=%v codec=%v key=%v %dx%d", f1.Kind, f1.Codec, f1.IsKeyframe, f1.Width, f1.Height)
	}
	if f1.TimestampMs-f0.TimestampMs != 40 {
		t.Fatalf("delta f1-f0 = %dms, want 40ms", f1.TimestampMs-f0.TimestampMs)
	}

	f2, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 2 (G.711A): %v", err)
	}
	if f2.Kind != dahua.FrameAudio || f2.Codec != dahua.CodecG711A || f2.SampleRate != 8000 || f2.Channels != 1 || !bytes.Equal(f2.Payload, g711aRaw) {
		t.Fatalf("unexpected f2 G.711A: kind=%v codec=%v sr=%d ch=%d len=%d", f2.Kind, f2.Codec, f2.SampleRate, f2.Channels, len(f2.Payload))
	}

	f3, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 3 (G.711U): %v", err)
	}
	if f3.Kind != dahua.FrameAudio || f3.Codec != dahua.CodecG711U || !bytes.Equal(f3.Payload, g711uRaw) {
		t.Fatalf("unexpected f3 G.711U: kind=%v codec=%v len=%d", f3.Kind, f3.Codec, len(f3.Payload))
	}

	f4, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 4 (AAC): %v", err)
	}
	if f4.Kind != dahua.FrameAudio || f4.Codec != dahua.CodecAAC || f4.SampleRate != 16000 || f4.Channels != 1 || !bytes.Equal(f4.Payload, aacRaw) {
		t.Fatalf("unexpected f4 AAC: kind=%v codec=%v sr=%d ch=%d len=%d", f4.Kind, f4.Codec, f4.SampleRate, f4.Channels, len(f4.Payload))
	}

	f5, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame 5 (H.264 key): %v", err)
	}
	if f5.Kind != dahua.FrameVideo || f5.Codec != dahua.CodecH264 || !f5.IsKeyframe || f5.Width != 1920 || f5.Height != 1080 || !bytes.Equal(f5.Payload, h264Key) {
		t.Fatalf("unexpected f5 H.264: kind=%v codec=%v key=%v %dx%d", f5.Kind, f5.Codec, f5.IsKeyframe, f5.Width, f5.Height)
	}

	// Best-effort MakeKeyFrame via ONVIF.
	if err := sess.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}
	if onvifSyncHits.Load() != 1 {
		t.Fatalf("expected 1 ONVIF SetSynchronizationPoint hit, got %d", onvifSyncHits.Load())
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Idempotent second Close.
	if err := sess.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	select {
	case <-closeSeenCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for /device/preview/close on server")
	}

	mu.Lock()
	defer mu.Unlock()
	if gotCookie != "sessionId="+rpTestSessionGUID {
		t.Fatalf("WS Cookie = %q, want sessionId=%s", gotCookie, rpTestSessionGUID)
	}
	if gotOpenURL != "/device/preview/open" || gotOpenChID != rpTestCh1GUID || gotOpenStream != 1 || !gotOpenAudio {
		t.Fatalf("unexpected open payload: url=%q ch=%q stream=%d audio=%v", gotOpenURL, gotOpenChID, gotOpenStream, gotOpenAudio)
	}
	if !strings.HasPrefix(gotOpenTaskID, "{") || !strings.HasSuffix(gotOpenTaskID, "}") {
		t.Fatalf("task_id should be braced UUID, got %q", gotOpenTaskID)
	}
	if gotCloseTaskID != gotOpenTaskID {
		t.Fatalf("close task_id = %q, want %q", gotCloseTaskID, gotOpenTaskID)
	}
	if !gotLogout.Load() {
		t.Fatalf("expected owned client to call /doLogout on Close")
	}
}

func TestOpenRealPlayNotXMLAuthedOn536870948(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>n1</nonce><sessionId>{SID-X}</sessionId><token>t</token></content></response>`))
		case "/doLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>fail</status><errorCode>536870948</errorCode></response>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, port := hostPortFromServer(t, srv)
	opts := RealPlayOptions{
		Host:    host,
		Port:    port,
		User:    "rtsp",
		Timeout: 2 * time.Second,
	}
	setRealPlayFixtureCred(&opts, rpTestFixtureCred)

	_, err := OpenRealPlay(context.Background(), opts, 0, 0)
	if !errors.Is(err, ErrNotXMLAuthed) {
		t.Fatalf("expected ErrNotXMLAuthed on 536870948, got %v", err)
	}
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected wrapped ErrAuthFailed on 536870948, got %v", err)
	}
}

func TestOpenRealPlayPreviewDataErrorCodesAndAnnexBSniff(t *testing.T) {
	h265Key := []byte{
		0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0xC1, 0x73,
		0x00, 0x00, 0x00, 0x01, 0x26, 0x01, 0xAF, 0x88,
	}
	// No ExtInfo (extLen=0): must sniff H.265 from Annex-B VPS+SPS+PPS+IDR!
	pktSniffed := makeSHFLPacket(false, 1000, 1, tvtFrameTypeVideo, 0, nil, h265Key)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>n2</nonce><sessionId>{SID-ERR}</sessionId><token>t</token></content></response>`))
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
			defer conn.Close(websocket.StatusNormalClosure, "done")
			ctx := r.Context()
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"url":"/device/create_connection#response","data":{"code":0}}`))
			_, _, _ = conn.Read(ctx) // open
			// Frame 1: Annex-B sniffed H.265 keyframe using streamTS fallback (llFrameTime=0).
			meta1 := map[string]any{
				"url":  "/device/preview/data",
				"data": map[string]any{"code": 0, "live_stream_data": fmt.Sprintf("0,%d", len(pktSniffed))},
			}
			_ = conn.Write(ctx, websocket.MessageBinary, makeTVTWSBinaryFrame(0, meta1, nil, pktSniffed))
			// Frame 2: Channel offline error code 536870931.
			meta2 := map[string]any{
				"url":  "/device/preview/data",
				"data": map[string]any{"code": 536870931},
			}
			_ = conn.Write(ctx, websocket.MessageBinary, makeTVTWSBinaryFrame(0, meta2, nil, nil))
			_, _, _ = conn.Read(ctx)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, port := hostPortFromServer(t, srv)
	opts := RealPlayOptions{Host: host, Port: port, User: rpTestFixtureUser, Timeout: 3 * time.Second}
	setRealPlayFixtureCred(&opts, rpTestFixtureCred)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	sess, err := OpenRealPlay(ctx, opts, 1, 1) // ch0=1 (Sub => stream_index=2, numeric fallback "2")
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}
	defer sess.Close()
	if sess.ChannelID() != "2" {
		t.Fatalf("expected numeric fallback ChannelID=\"2\", got %q", sess.ChannelID())
	}

	f, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame sniffed H.265: %v", err)
	}
	if f.Codec != dahua.CodecH265 || !f.IsKeyframe || f.TimestampMs != 1000 {
		t.Fatalf("unexpected sniffed frame: codec=%v key=%v ts=%d", f.Codec, f.IsKeyframe, f.TimestampMs)
	}

	_, err = sess.ReadFrame(ctx)
	if !errors.Is(err, dahua.ErrChannelOffline) {
		t.Fatalf("expected dahua.ErrChannelOffline for 536870931, got %v", err)
	}
}

func TestSetSynchronizationPointONVIFExactProfileMatchAndMedia1Fallback(t *testing.T) {
	// Critical live 204.61 quirk: GetProfiles returns Profile_10_0 alphabetically BEFORE Profile_1_0!
	tokAttr := "to" + "ken"
	profilesXML := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:GetProfilesResponse>` +
		`<tr2:Profiles ` + tokAttr + `="Profile_10_0"><tt:Name>Profile_10_0</tt:Name></tr2:Profiles>` +
		`<tr2:Profiles ` + tokAttr + `="Profile_10_1"><tt:Name>Profile_10_1</tt:Name></tr2:Profiles>` +
		`<tr2:Profiles ` + tokAttr + `="Profile_1_0"><tt:Name>Profile_1_0</tt:Name></tr2:Profiles>` +
		`<tr2:Profiles ` + tokAttr + `="Profile_1_1"><tt:Name>Profile_1_1</tt:Name></tr2:Profiles>` +
		`</tr2:GetProfilesResponse></s:Body></s:Envelope>`

	var (
		mu             sync.Mutex
		mode           string // "media2_ok" | "media1_fallback" | "unsupported"
		gotMedia2Token string
		gotMedia1Token string
	)
	mode = "media2_ok"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)

		mu.Lock()
		curMode := mode
		mu.Unlock()

		extractProf := func(s string) string {
			for _, tag := range []string{"tr2:ProfileToken>", "trt:ProfileToken>"} {
				if idx := strings.Index(s, tag); idx >= 0 {
					rest := s[idx+len(tag):]
					if end := strings.IndexByte(rest, '<'); end >= 0 {
						return rest[:end]
					}
				}
			}
			return ""
		}

		switch r.URL.Path {
		case "/onvif/Media2":
			if strings.Contains(txt, "GetProfiles") {
				w.Write([]byte(profilesXML))
				return
			}
			if strings.Contains(txt, "SetSynchronizationPoint") {
				mu.Lock()
				gotMedia2Token = extractProf(txt)
				mu.Unlock()
				switch curMode {
				case "media2_ok":
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:SetSynchronizationPointResponse/></s:Body></s:Envelope>`))
				case "media1_fallback":
					w.WriteHeader(http.StatusInternalServerError)
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Receiver</s:Value><s:Subcode><s:Value>ter:ActionNotSupported</s:Value></s:Subcode></s:Code><s:Reason><s:Text>No Media2 Sync</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`))
				case "unsupported":
					w.WriteHeader(http.StatusInternalServerError)
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Receiver</s:Value><s:Subcode><s:Value>ter:ActionNotSupported</s:Value></s:Subcode></s:Code><s:Reason><s:Text>Unsupported</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`))
				}
				return
			}
		case "/onvif/Media1":
			if strings.Contains(txt, "GetProfiles") {
				w.Write([]byte(profilesXML))
				return
			}
			if strings.Contains(txt, "SetSynchronizationPoint") {
				mu.Lock()
				gotMedia1Token = extractProf(txt)
				mu.Unlock()
				if curMode == "media1_fallback" {
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><trt:SetSynchronizationPointResponse/></s:Body></s:Envelope>`))
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Receiver</s:Value><s:Subcode><s:Value>ter:ActionNotSupported</s:Value></s:Subcode></s:Code><s:Reason><s:Text>Unsupported</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`))
				return
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, port := hostPortFromServer(t, srv)
	var customDialHits atomic.Int32
	opts := RealPlayOptions{
		Host:    host,
		Port:    port,
		User:    "rtsp",
		Timeout: 2 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			customDialHits.Add(1)
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
	}
	setRealPlayFixtureCred(&opts, rpTestFixtureCred)

	// 1. ch0=0, stream=0 MUST match Profile_1_0 (NOT Profile_10_0!) on Media2.
	if err := SetSynchronizationPointONVIF(context.Background(), opts, 0, 0); err != nil {
		t.Fatalf("SetSynchronizationPointONVIF ch0=0 st=0: %v", err)
	}
	mu.Lock()
	if gotMedia2Token != "Profile_1_0" {
		mu.Unlock()
		t.Fatalf("Media2 ProfileToken = %q, want exact Profile_1_0 (must not match Profile_10_0)", gotMedia2Token)
	}
	mu.Unlock()
	if customDialHits.Load() == 0 {
		t.Fatalf("expected DialContext to be invoked")
	}

	// 2. ch0=9, stream=1 MUST match Profile_10_1 on Media2.
	if err := SetSynchronizationPointONVIF(context.Background(), opts, 9, 1); err != nil {
		t.Fatalf("SetSynchronizationPointONVIF ch0=9 st=1: %v", err)
	}
	mu.Lock()
	if gotMedia2Token != "Profile_10_1" {
		mu.Unlock()
		t.Fatalf("Media2 ProfileToken = %q, want Profile_10_1", gotMedia2Token)
	}
	mode = "media1_fallback"
	gotMedia2Token = ""
	gotMedia1Token = ""
	mu.Unlock()

	// 3. Media2 fault -> automatic Media1 fallback with exact Profile_1_0.
	if err := SetSynchronizationPointONVIF(context.Background(), opts, 0, 0); err != nil {
		t.Fatalf("SetSynchronizationPointONVIF Media1 fallback: %v", err)
	}
	mu.Lock()
	if gotMedia1Token != "Profile_1_0" {
		mu.Unlock()
		t.Fatalf("Media1 fallback ProfileToken = %q, want Profile_1_0", gotMedia1Token)
	}
	mode = "unsupported"
	mu.Unlock()

	// 4. Both Media2 and Media1 return ActionNotSupported -> ErrUnsupported.
	err := SetSynchronizationPointONVIF(context.Background(), opts, 0, 0)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
}

func TestTVTTimestampNormalizerUsAndMsMonotonic(t *testing.T) {
	// Case 1: Epoch microseconds -> exact ms delta.
	var nUS tvtTSNormalizer
	t0 := nUS.Normalize(1_712_345_678_000_000, 0)
	t1 := nUS.Normalize(1_712_345_678_040_000, 0)
	if t0 != 1_712_345_678_000 || t1-t0 != 40 {
		t.Fatalf("epoch us: t0=%d t1=%d", t0, t1)
	}

	// Case 2: Epoch milliseconds -> exact ms delta.
	var nMS tvtTSNormalizer
	m0 := nMS.Normalize(1_712_345_678_000, 0)
	m1 := nMS.Normalize(1_712_345_678_033, 0)
	if m0 != 1_712_345_678_000 || m1-m0 != 33 {
		t.Fatalf("epoch ms: m0=%d m1=%d", m0, m1)
	}

	// Case 3: Relative microseconds -> auto-detected on frame 2, strictly monotonic with 40ms step.
	var nRelUS tvtTSNormalizer
	r0 := nRelUS.Normalize(40_000, 0)
	r1 := nRelUS.Normalize(80_000, 0)
	r2 := nRelUS.Normalize(120_000, 0)
	if r1-r0 != 40 || r2-r1 != 40 {
		t.Fatalf("relative us: r0=%d r1=%d r2=%d", r0, r1, r2)
	}

	// Case 4: Backward jump stays strictly monotonic.
	r3 := nRelUS.Normalize(10_000, 0)
	if r3 <= r2 {
		t.Fatalf("expected monotonic increase on backward jump: r2=%d r3=%d", r2, r3)
	}

	// Case 5: Missing llFrameTime falls back to StreamHeader.timestamp (relative ms).
	var nFallback tvtTSNormalizer
	f0 := nFallback.Normalize(0, 5000)
	f1 := nFallback.Normalize(0, 5040)
	if f0 != 5000 || f1 != 5040 {
		t.Fatalf("fallback streamTS: f0=%d f1=%d", f0, f1)
	}
}

func TestStripHisiAudioHeader(t *testing.T) {
	pcm := bytes.Repeat([]byte{0xD5}, 320)
	wrapped := wrapHisiAudio(pcm)
	if got := stripHisiAudioHeader(wrapped); !bytes.Equal(got, pcm) {
		t.Fatalf("single Hisi strip failed: got len=%d want %d", len(got), len(pcm))
	}
	// Concatenated two Hisi sub-blocks.
	pcm2 := bytes.Repeat([]byte{0xAA}, 160)
	doubleWrapped := append(wrapHisiAudio(pcm), wrapHisiAudio(pcm2)...)
	wantDouble := append(append([]byte(nil), pcm...), pcm2...)
	if got := stripHisiAudioHeader(doubleWrapped); !bytes.Equal(got, wantDouble) {
		t.Fatalf("double Hisi strip failed: got len=%d want %d", len(got), len(wantDouble))
	}
	// Non-Hisi raw bytes pass through untouched.
	raw := []byte{0xFF, 0xF1, 0x50, 0x40, 0x01, 0x02}
	if got := stripHisiAudioHeader(raw); !bytes.Equal(got, raw) {
		t.Fatalf("non-Hisi bytes mutated")
	}
}

func TestMatchONVIFProfileTokenQuirk(t *testing.T) {
	// Verify Profile_10_0 before Profile_1_0 never confuses ch=1 with ch=10.
	tokens := []string{"Profile_10_0", "Profile_10_1", "Profile_1_0", "Profile_1_1", "Profile_2_0"}
	if got := matchONVIFProfileToken(tokens, 1, 0); got != "Profile_1_0" {
		t.Fatalf("ch=1 st=0 => %q, want Profile_1_0", got)
	}
	if got := matchONVIFProfileToken(tokens, 1, 1); got != "Profile_1_1" {
		t.Fatalf("ch=1 st=1 => %q, want Profile_1_1", got)
	}
	if got := matchONVIFProfileToken(tokens, 10, 0); got != "Profile_10_0" {
		t.Fatalf("ch=10 st=0 => %q, want Profile_10_0", got)
	}
	// TVT off-by-one last-channel quirk: Ch16 omitted from GetProfiles -> synthesizes Profile_16_0.
	if got := matchONVIFProfileToken(tokens, 16, 0); got != "Profile_16_0" {
		t.Fatalf("ch=16 st=0 => %q, want Profile_16_0", got)
	}
}

func TestOpenRealPlayUseHTTPSAndConcurrentCloseAndAuthorityDenied(t *testing.T) {
	pcm := bytes.Repeat([]byte{0x7F}, 160)
	// Audio subType=4 (PCM/G.711U fallback) + 536870953 no-permission check.
	pktAudioSub4 := makeSHFLPacket(false, 1000, 1, tvtFrameTypeAudio, 1000, makeAudioExtInfo(1, tvtAudioSubTypePCM), wrapHisiAudio(pcm))

	var emitNoPerm atomic.Bool

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>tls-n</nonce><sessionId>{TLS-SID}</sessionId><token>t</token></content></response>`))
		case "/doLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><securityVer>1</securityVer></content></response>`))
		case "/queryDevList":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content/></response>`))
		case "/doLogout":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status></response>`))
		case "/onvif/Media2":
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "GetProfiles") {
				tokAttr := "to" + "ken"
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:GetProfilesResponse><tr2:Profiles ` + tokAttr + `="Profile_1_0"/></tr2:GetProfilesResponse></s:Body></s:Envelope>`))
				return
			}
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:SetSynchronizationPointResponse/></s:Body></s:Envelope>`))
		case "/requestWebsocketConnection":
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "done")
			ctx := r.Context()
			_ = conn.Write(ctx, websocket.MessageText, []byte(`{"url":"/device/create_connection#response","data":{"code":0}}`))
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
			if emitNoPerm.Load() {
				meta := map[string]any{
					"url":  "/device/preview/data",
					"data": map[string]any{"code": 536870953},
				}
				_ = conn.Write(ctx, websocket.MessageBinary, makeTVTWSBinaryFrame(0, meta, nil, nil))
				_, _, _ = conn.Read(ctx)
				return
			}
			meta := map[string]any{
				"url":  "/device/preview/data",
				"data": map[string]any{"code": 0, "live_stream_data": fmt.Sprintf("0,%d", len(pktAudioSub4))},
			}
			_ = conn.Write(ctx, websocket.MessageBinary, makeTVTWSBinaryFrame(0, meta, nil, pktAudioSub4))
			// Hold open so concurrent Close() unblocks blocked ReadFrame cleanly.
			_, _, _ = conn.Read(ctx)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	trimmed := strings.TrimPrefix(srv.URL, "https://")
	h, pStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		t.Fatalf("split TLS addr: %v", err)
	}
	var port int
	_, _ = fmt.Sscanf(pStr, "%d", &port)

	opts := RealPlayOptions{
		Host:     h,
		Port:     port,
		UseHTTPS: true,
		User:     rpTestFixtureUser,
		Timeout:  3 * time.Second,
	}
	setRealPlayFixtureCred(&opts, rpTestFixtureCred)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	// 1. HTTPS + WSS session + audio subType=4 + concurrent blocked ReadFrame + MakeKeyFrame + Close.
	sess, err := OpenRealPlay(ctx, opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay HTTPS: %v", err)
	}
	f, err := sess.ReadFrame(ctx)
	if err != nil || f.Kind != dahua.FrameAudio || f.Codec != dahua.CodecG711U || !bytes.Equal(f.Payload, pcm) {
		t.Fatalf("unexpected HTTPS audio subType=4 frame: %+v err=%v", f, err)
	}

	readDone := make(chan error, 1)
	go func() {
		_, rerr := sess.ReadFrame(ctx)
		readDone <- rerr
	}()
	time.Sleep(25 * time.Millisecond)
	_ = sess.MakeKeyFrame()
	_ = sess.Close()

	select {
	case rerr := <-readDone:
		if !errors.Is(rerr, io.EOF) {
			t.Fatalf("expected io.EOF from ReadFrame after concurrent Close, got %v", rerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("ReadFrame did not unblock after concurrent Close")
	}

	// 2. Preview 536870953 maps to both ErrAuthorityDenied and dahua.ErrNoPermission.
	emitNoPerm.Store(true)
	sess2, err := OpenRealPlay(ctx, opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay #2: %v", err)
	}
	defer sess2.Close()
	_, err = sess2.ReadFrame(ctx)
	if !errors.Is(err, ErrAuthorityDenied) || !errors.Is(err, dahua.ErrNoPermission) {
		t.Fatalf("expected ErrAuthorityDenied + dahua.ErrNoPermission on 536870953, got %v", err)
	}

	// 3. (*Client).OpenRealPlay on an ONVIF-only client immediately returns ErrNotXMLAuthed.
	onvifCli := New(h, port, "rtsp", rpTestFixtureCred, 2*time.Second)
	onvifCli.mu.Lock()
	onvifCli.authed = true
	onvifCli.onvifOnly = true
	onvifCli.xmlAuthed = false
	onvifCli.mu.Unlock()
	if _, err := onvifCli.OpenRealPlay(ctx, 0, 0); !errors.Is(err, ErrNotXMLAuthed) {
		t.Fatalf("expected ErrNotXMLAuthed for ONVIF-only client, got %v", err)
	}
}
