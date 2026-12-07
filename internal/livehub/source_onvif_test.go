package livehub

import (
	"bytes"
	"context"
	"encoding/base64"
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
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/onvif"
)

const (
	onvifLiveTestUser = "admin"
	onvifLiveTestCred = "onvif-livehub-fixture-cred"
)

func setONVIFSourceCred(o *ONVIFSourceOptions, cred string) {
	o.Password = cred
}

func buildTestH265G711USDPAndFrames(t *testing.T) (sdp string, idr []byte, pSlice []byte, pcmU []byte) {
	t.Helper()
	h265Key := mustDecodeB64(t, rtspTestH265KeyB64)
	h265P := mustDecodeB64(t, rtspTestH265PB64)
	vps, sps, pps := fmp4.ExtractH265ParamSets(h265Key)
	keyNALUs := fmp4.SplitAnnexB(h265Key)
	pNALUs := fmp4.SplitAnnexB(h265P)
	idr = keyNALUs[len(keyNALUs)-1]
	pSlice = pNALUs[len(pNALUs)-1]
	pcmU = bytes.Repeat([]byte{0x7F}, 160)
	sdp = strings.Join([]string{
		"v=0",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H265/90000",
		fmt.Sprintf("a=fmtp:96 sprop-vps=%s; sprop-sps=%s; sprop-pps=%s",
			base64.StdEncoding.EncodeToString(vps),
			base64.StdEncoding.EncodeToString(sps),
			base64.StdEncoding.EncodeToString(pps)),
		"a=control:track1",
		"m=audio 0 RTP/AVP 0",
		"a=rtpmap:0 PCMU/8000",
		"a=control:track2",
		"",
	}, "\r\n")
	return sdp, idr, pSlice, pcmU
}

func onvifTestSOAPOK(inner string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>` + inner + `</s:Body></s:Envelope>`
}

func onvifTestSOAPFault(subcode, reason string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>%s</s:Value></s:Subcode></s:Code><s:Reason><s:Text xml:lang="en">%s</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`, subcode, reason)
}

func TestNewONVIFSourceHeroSpeedDualPort80SyncPtAndHubFanOut(t *testing.T) {
	sdp, idr, pSlice, pcmU := buildTestH265G711USDPAndFrames(t)

	rtspCfg := mockRTSPConfig{
		sdp: sdp,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			writeMu.Lock()
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, 1, 90000, idr)))
			_, _ = conn.Write(wrapInterleaved(2, buildTestRTP(0, true, 1, 8000, pcmU)))
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, 2, 93600, pSlice)))
			writeMu.Unlock()
			time.Sleep(40 * time.Millisecond)
			writeMu.Lock()
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, 3, 97200, pSlice)))
			writeMu.Unlock()
		},
	}
	setMockRTSPServerCred(&rtspCfg, "digest_qop", onvifLiveTestUser, onvifLiveTestCred)
	rtspSrv := startMockRTSPServer(t, rtspCfg)

	var syncHits atomic.Int32
	var syncTokensMu sync.Mutex
	var syncTokens []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		txt := string(raw)
		switch {
		case strings.Contains(txt, "GetSystemDateAndTime"):
			w.WriteHeader(http.StatusNotFound)
		case strings.Contains(txt, "GetServices"):
			fmt.Fprintf(w, onvifTestSOAPOK(`<tds:GetServicesResponse>`+
				`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s/onvif/Media2</tds:XAddr></tds:Service>`+
				`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s/onvif/media_service</tds:XAddr></tds:Service>`+
				`</tds:GetServicesResponse>`), onvif.NSMedia2, srv.URL, onvif.NSMedia1, srv.URL)
		case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "GetProfiles"):
			fmt.Fprintf(w, onvifTestSOAPOK(
				`<tr2:GetProfilesResponse>`+
					`<tr2:Profiles %s="p0"><tr2:Name>Main</tr2:Name><tr2:Configurations>`+
					`<tr2:VideoSource %s="vsc0"><tt:SourceToken>vs0</tt:SourceToken></tr2:VideoSource>`+
					`<tr2:VideoEncoder %s="ve0"><tt:Name>V0</tt:Name><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution></tr2:VideoEncoder>`+
					`</tr2:Configurations></tr2:Profiles>`+
					`<tr2:Profiles %s="p1"><tr2:Name>Sub</tr2:Name><tr2:Configurations>`+
					`<tr2:VideoSource %s="vsc0"><tt:SourceToken>vs0</tt:SourceToken></tr2:VideoSource>`+
					`<tr2:VideoEncoder %s="ve1"><tt:Name>V1</tt:Name><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>704</tt:Width><tt:Height>576</tt:Height></tt:Resolution></tr2:VideoEncoder>`+
					`</tr2:Configurations></tr2:Profiles>`+
					`</tr2:GetProfilesResponse>`),
				"token", "token", "token", "token", "token", "token")
		case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "GetStreamUri"):
			// HeroSpeed dual-protocol RTSP over port :80 with camera LAN IP.
			if strings.Contains(txt, "<tr2:ProfileToken>p1</tr2:ProfileToken>") {
				_, _ = w.Write([]byte(onvifTestSOAPOK(`<tr2:GetStreamUriResponse><tr2:Uri>rtsp://192.168.77.71:80/1</tr2:Uri></tr2:GetStreamUriResponse>`)))
			} else {
				_, _ = w.Write([]byte(onvifTestSOAPOK(`<tr2:GetStreamUriResponse><tr2:Uri>rtsp://192.168.77.71:80/0</tr2:Uri></tr2:GetStreamUriResponse>`)))
			}
		case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "SetSynchronizationPoint"):
			syncHits.Add(1)
			syncTokensMu.Lock()
			syncTokens = append(syncTokens, txt)
			syncTokensMu.Unlock()
			_, _ = w.Write([]byte(onvifTestSOAPOK(`<tr2:SetSynchronizationPointResponse/>`)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	su, _ := url.Parse(srv.URL)
	onvifPort, _ := strconv.Atoi(su.Port())

	// Custom DialContext records every dialed host:port and redirects 127.0.0.1:80 -> mockRTSP
	// so we prove :80 from GetStreamUri is preserved (NEVER overwritten with :554!).
	var dialedMu sync.Mutex
	var dialedAddrs []string
	customDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialedMu.Lock()
		dialedAddrs = append(dialedAddrs, addr)
		dialedMu.Unlock()
		target := addr
		if addr == net.JoinHostPort(su.Hostname(), "80") {
			target = rtspSrv.addr()
		}
		var d net.Dialer
		return d.DialContext(ctx, network, target)
	}

	opts := ONVIFSourceOptions{
		Host:        su.Hostname(),
		Port:        onvifPort,
		RTSPPort:    554, // Explicitly 554 to verify it does NOT clobber :80 from GetStreamUri!
		User:        onvifLiveTestUser,
		Channel:     0,
		Stream:      1, // Sub-stream -> rtsp://...:80/1
		Timeout:     4 * time.Second,
		DialContext: customDial,
	}
	setONVIFSourceCred(&opts, onvifLiveTestCred)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Direct StreamSource test.
	src, err := NewONVIFSource(ctx, opts)
	if err != nil {
		t.Fatalf("NewONVIFSource: %v", err)
	}
	type transporter interface{ Transport() string }
	tr, ok := src.(transporter)
	if !ok || tr.Transport() != ONVIFTransportRTSPSyncPt {
		t.Fatalf("expected Transport()=%q, got ok=%v val=%q", ONVIFTransportRTSPSyncPt, ok, tr.Transport())
	}

	// Verify dialed RTSP address preserved :80 (never overwritten with :554).
	dialedMu.Lock()
	sawPort80, sawPort554 := false, false
	for _, a := range dialedAddrs {
		if a == net.JoinHostPort(su.Hostname(), "80") {
			sawPort80 = true
		}
		if a == net.JoinHostPort(su.Hostname(), "554") {
			sawPort554 = true
		}
	}
	dialedMu.Unlock()
	if !sawPort80 || sawPort554 {
		t.Fatalf("expected RTSP dial to preserve :80 (never :554), got addrs=%v", dialedAddrs)
	}

	// Verify RTSP DESCRIBE requested /1 on port :80.
	rtspSrv.mu.Lock()
	uris := append([]string(nil), rtspSrv.uris...)
	rtspSrv.mu.Unlock()
	sawSubURI := false
	for _, uri := range uris {
		if strings.HasSuffix(uri, ":80/1") {
			sawSubURI = true
			break
		}
	}
	if !sawSubURI {
		t.Fatalf("expected RTSP URI ending in :80/1, got %v", uris)
	}

	// Read H.265 keyframe + G.711U audio + P-frame.
	f0, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame keyframe: %v", err)
	}
	if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH265 || !f0.IsKeyframe {
		t.Fatalf("unexpected H.265 keyframe: %+v", f0)
	}
	f1, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame G.711U audio: %v", err)
	}
	if f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711U || !bytes.Equal(f1.Payload, pcmU) {
		t.Fatalf("unexpected audio frame: kind=%v codec=%v len=%d", f1.Kind, f1.Codec, len(f1.Payload))
	}
	f2, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame P-frame: %v", err)
	}
	if f2.Kind != dahua.FrameVideo || f2.IsKeyframe {
		t.Fatalf("unexpected P-frame: kind=%v key=%v", f2.Kind, f2.IsKeyframe)
	}

	// MakeKeyFrame -> SetSynchronizationPoint with sub-stream profile token p1.
	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}
	if syncHits.Load() != 1 {
		t.Fatalf("expected 1 SetSynchronizationPoint call, got %d", syncHits.Load())
	}
	syncTokensMu.Lock()
	tokBody := syncTokens[0]
	syncTokensMu.Unlock()
	if !strings.Contains(tokBody, "<tr2:ProfileToken>p1</tr2:ProfileToken>") {
		t.Fatalf("expected SetSynchronizationPoint for p1, got: %s", tokBody)
	}

	// Idempotent Close.
	if err := src.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("Close 2: %v", err)
	}

	// 2. End-to-end Hub fMP4 fan-out (H.265 fMP4 init + moof/mdat chunk + G.711U sidecar).
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		o := opts
		o.Channel = key.Channel
		o.Stream = key.Stream
		return NewONVIFSource(ctx, o)
	}, Config{IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	sub, err := hub.Subscribe(ctx, StreamKey{DeviceID: "herospeed-71", Channel: 0, Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("Hub.Subscribe: %v", err)
	}
	defer sub.Close()

	var sawInit, sawChunk, sawG711U bool
	end := time.Now().Add(3 * time.Second)
	for !(sawInit && sawChunk && sawG711U) && time.Now().Before(end) {
		select {
		case pkt, ok := <-sub.Packets():
			if !ok {
				t.Fatalf("viewer closed prematurely (init=%v chunk=%v g711u=%v)", sawInit, sawChunk, sawG711U)
			}
			if pkt.IsText || len(pkt.Payload) == 0 {
				continue
			}
			switch pkt.Payload[0] {
			case TagFMP4Init:
				sawInit = true
			case TagFMP4Chunk:
				sawChunk = true
			case TagG711U:
				sawG711U = true
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("timeout waiting for ONVIF Hub fMP4 fan-out (init=%v chunk=%v g711u=%v)", sawInit, sawChunk, sawG711U)
		}
	}
}

func TestNewONVIFSourceSyncUnsupportedCacheAndFallbackRTSP(t *testing.T) {
	sdp, idr, _, _ := buildTestH264G711ASDPAndFrames(t)

	rtspSrv := startMockRTSPServer(t, mockRTSPConfig{
		sdp: sdp,
		onPlay: func(conn net.Conn, writeMu *sync.Mutex) {
			writeMu.Lock()
			_, _ = conn.Write(wrapInterleaved(0, buildTestRTP(96, true, 1, 90000, idr)))
			writeMu.Unlock()
		},
	})
	_, rtspPortStr, _ := net.SplitHostPort(rtspSrv.addr())
	rtspPort, _ := strconv.Atoi(rtspPortStr)

	t.Run("SyncUnsupportedCached", func(t *testing.T) {
		var syncHits atomic.Int32
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			txt := string(raw)
			switch {
			case strings.Contains(txt, "GetSystemDateAndTime"):
				w.WriteHeader(http.StatusNotFound)
			case strings.Contains(txt, "GetServices"):
				fmt.Fprintf(w, onvifTestSOAPOK(`<tds:GetServicesResponse>`+
					`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s/onvif/Media2</tds:XAddr></tds:Service>`+
					`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s/onvif/media_service</tds:XAddr></tds:Service>`+
					`</tds:GetServicesResponse>`), onvif.NSMedia2, srv.URL, onvif.NSMedia1, srv.URL)
			case strings.Contains(txt, "GetProfiles"):
				fmt.Fprintf(w, onvifTestSOAPOK(
					`<tr2:GetProfilesResponse><tr2:Profiles %s="p0"><tr2:Name>Main</tr2:Name><tr2:Configurations>`+
						`<tr2:VideoSource %s="vsc0"><tt:SourceToken>vs0</tt:SourceToken></tr2:VideoSource>`+
						`<tr2:VideoEncoder %s="ve0"><tt:Name>V0</tt:Name><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>1280</tt:Width><tt:Height>720</tt:Height></tt:Resolution></tr2:VideoEncoder>`+
						`</tr2:Configurations></tr2:Profiles></tr2:GetProfilesResponse>`),
					"token", "token", "token")
			case strings.Contains(txt, "GetStreamUri"):
				fmt.Fprintf(w, onvifTestSOAPOK(`<tr2:GetStreamUriResponse><tr2:Uri>rtsp://127.0.0.1:%d/live0</tr2:Uri></tr2:GetStreamUriResponse>`), rtspPort)
			case strings.Contains(txt, "SetSynchronizationPoint"):
				syncHits.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(onvifTestSOAPFault("ter:MethodNotSupported", "sync point unsupported")))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		su, _ := url.Parse(srv.URL)
		onvifPort, _ := strconv.Atoi(su.Port())
		opts := ONVIFSourceOptions{
			Host:    su.Hostname(),
			Port:    onvifPort,
			User:    onvifLiveTestUser,
			Channel: 0,
			Stream:  0,
			Timeout: 3 * time.Second,
		}
		setONVIFSourceCred(&opts, onvifLiveTestCred)

		src, err := NewONVIFSource(context.Background(), opts)
		if err != nil {
			t.Fatalf("NewONVIFSource: %v", err)
		}
		defer src.Close()

		if err := src.MakeKeyFrame(); err != nil {
			t.Fatalf("first MakeKeyFrame must be non-fatal, got %v", err)
		}
		hitsAfterFirst := syncHits.Load()
		if hitsAfterFirst == 0 {
			t.Fatalf("expected initial SetSynchronizationPoint probe")
		}
		for i := 0; i < 5; i++ {
			if err := src.MakeKeyFrame(); err != nil {
				t.Fatalf("cached MakeKeyFrame %d: %v", i, err)
			}
		}
		if got := syncHits.Load(); got != hitsAfterFirst {
			t.Fatalf("syncUnsupported cache did not suppress repeat SOAP calls (before=%d after=%d)", hitsAfterFirst, got)
		}
	})

	t.Run("ONVIFFailureFallsBackToStaticRTSP", func(t *testing.T) {
		deadONVIF := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer deadONVIF.Close()

		du, _ := url.Parse(deadONVIF.URL)
		onvifPort, _ := strconv.Atoi(du.Port())

		opts := ONVIFSourceOptions{
			Host:             du.Hostname(),
			Port:             onvifPort,
			RTSPPort:         rtspPort,
			User:             onvifLiveTestUser,
			Channel:          0,
			Stream:           1,
			FallbackRTSPPath: "/custom/sub?fmt=1",
			Timeout:          3 * time.Second,
		}
		setONVIFSourceCred(&opts, onvifLiveTestCred)

		src, err := NewONVIFSource(context.Background(), opts)
		if err != nil {
			t.Fatalf("NewONVIFSource fallback: %v", err)
		}
		defer src.Close()

		rtspSrv.mu.Lock()
		uris := append([]string(nil), rtspSrv.uris...)
		rtspSrv.mu.Unlock()
		matched := false
		for _, uri := range uris {
			if strings.HasSuffix(uri, "/custom/sub?fmt=1") {
				matched = true
				break
			}
		}
		if !matched {
			t.Fatalf("expected fallback RTSP path /custom/sub?fmt=1, got %v", uris)
		}
	})

	t.Run("DefaultFallbackPathByStream", func(t *testing.T) {
		got0 := buildONVIFFallbackRTSPURL("192.168.1.50", 554, "admin", onvifLiveTestCred, 0, "")
		if !strings.HasSuffix(got0, "@192.168.1.50:554/0") {
			t.Fatalf("unexpected stream 0 fallback URL: %s", got0)
		}
		got1 := buildONVIFFallbackRTSPURL("192.168.1.50", 8554, "admin", onvifLiveTestCred, 1, "")
		if !strings.HasSuffix(got1, "@192.168.1.50:8554/1") {
			t.Fatalf("unexpected stream 1 fallback URL: %s", got1)
		}
	})
}
