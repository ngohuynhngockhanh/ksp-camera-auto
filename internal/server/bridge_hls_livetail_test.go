package server

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
)

type testTimeoutNetErr struct{}

func (testTimeoutNetErr) Error() string   { return "net/http: timeout awaiting response headers" }
func (testTimeoutNetErr) Timeout() bool   { return true }
func (testTimeoutNetErr) Temporary() bool { return true }

func buildTestIMKHHeader(videoFmt, audioFmt uint16, sampleRate uint32) []byte {
	h := make([]byte, 40)
	copy(h[0:4], "IMKH")
	binary.LittleEndian.PutUint32(h[4:8], 0x01010000)
	binary.LittleEndian.PutUint16(h[8:10], 2) // MPEG-PS
	binary.LittleEndian.PutUint16(h[10:12], videoFmt)
	binary.LittleEndian.PutUint16(h[12:14], audioFmt)
	h[14] = 1
	h[15] = 16
	binary.LittleEndian.PutUint32(h[16:20], sampleRate)
	return h
}

func buildTestPSPackHeader() []byte {
	return []byte{0x00, 0x00, 0x01, 0xBA, 0x44, 0x00, 0x04, 0x00, 0x04, 0x01, 0x01, 0x89, 0xC3, 0xF8}
}

func buildTestPSPSM(videoStreamType, audioStreamType byte) []byte {
	esMap := []byte{
		videoStreamType, 0xE0, 0x00, 0x00,
		audioStreamType, 0xC0, 0x00, 0x00,
	}
	bodyLen := 2 + 2 + 2 + len(esMap) + 4
	out := make([]byte, 6+bodyLen)
	copy(out[0:4], []byte{0x00, 0x00, 0x01, 0xBC})
	binary.BigEndian.PutUint16(out[4:6], uint16(bodyLen))
	out[6] = 0xE1
	out[7] = 0xFF
	binary.BigEndian.PutUint16(out[8:10], 0)
	binary.BigEndian.PutUint16(out[10:12], uint16(len(esMap)))
	copy(out[12:], esMap)
	return out
}

func encodeTestPTS90k(pts uint64) [5]byte {
	var p [5]byte
	p[0] = byte(0x21 | (((pts >> 30) & 0x07) << 1))
	p[1] = byte((pts >> 22) & 0xFF)
	p[2] = byte(0x01 | (((pts >> 15) & 0x7F) << 1))
	p[3] = byte((pts >> 7) & 0xFF)
	p[4] = byte(0x01 | ((pts & 0x7F) << 1))
	return p
}

func buildTestPSPES(streamID byte, pts90k uint64, payload []byte) []byte {
	p := encodeTestPTS90k(pts90k)
	opt := p[:]
	pesLen := 3 + len(opt) + len(payload)
	out := make([]byte, 6+pesLen)
	copy(out[0:4], []byte{0x00, 0x00, 0x01, streamID})
	binary.BigEndian.PutUint16(out[4:6], uint16(pesLen))
	out[6] = 0x80
	out[7] = 0x80 // PTS present
	out[8] = byte(len(opt))
	copy(out[9:], opt)
	copy(out[9+len(opt):], payload)
	return out
}

func TestPostFirstFrameReadIdleThresholds(t *testing.T) {
	now := time.Now()
	if got := postFirstFrameReadIdle(now.Add(5 * time.Second)); got != liveTailReadIdle {
		t.Fatalf("future end idle = %v, want %v", got, liveTailReadIdle)
	}
	if got := postFirstFrameReadIdle(now.Add(-15 * time.Second)); got != liveTailReadIdle {
		t.Fatalf("live-tail (-15s) idle = %v, want %v", got, liveTailReadIdle)
	}
	if got := postFirstFrameReadIdle(now.Add(-110 * time.Second)); got != liveTailReadIdle {
		t.Fatalf("live-tail (-110s) idle = %v, want %v", got, liveTailReadIdle)
	}
	if got := postFirstFrameReadIdle(now.Add(-3 * time.Minute)); got != historicalReadIdle {
		t.Fatalf("historical (-3m) idle = %v, want %v", got, historicalReadIdle)
	}
	if got := postFirstFrameReadIdle(time.Time{}); got != historicalReadIdle {
		t.Fatalf("zero end idle = %v, want %v", got, historicalReadIdle)
	}
}

// TestDHAVFrameReaderLiveTailReadIdleEOFAndClose verifies Fix K-1 on real
// net/http streaming bodies (OpenDavCGIWithTimeouts -> dhavFrameReader):
//  1. Cold seek delay BEFORE the first video frame (> readIdle) MUST NOT fire
//     a premature idle EOF.
//  2. Once valid frames arrive and the NVR stalls indefinitely at the open
//     .dav write head, ReadFrame cleanly returns io.EOF within readIdle,
//     closes the underlying HTTP connection (unblocking server r.Context()),
//     invokes cancelFn, and releases playbackSem.
//  3. Caller ctx cancellation during a stall returns ctx.Err(), NOT io.EOF.
func TestDHAVFrameReaderLiveTailReadIdleEOFAndClose(t *testing.T) {
	extH265 := []byte{0x80, 0x00, 240, 135, 0x81, 0x00, 0x0C, 25}
	h265Key := hlsMustB64(t, hlsTestH265KeyB64)
	h265P := hlsMustB64(t, hlsTestH265PB64)

	now := time.Now()
	start := now.Add(-60 * time.Second)
	end := now.Add(-5 * time.Second)

	buildSampleDHAV := func() []byte {
		var out []byte
		for i := 0; i < 6; i++ {
			ft := byte(0xFC)
			var ext []byte
			payload := h265P
			if i == 0 {
				ft = 0xFD
				ext = extH265
				payload = h265Key
			}
			ts := start.Add(time.Duration(i*40) * time.Millisecond)
			pt := packTestDHAVTime(ts.Year(), int(ts.Month()), ts.Day(), ts.Hour(), ts.Minute(), ts.Second())
			out = append(out, buildBridgeTestDHAVPacket(ft, uint32(i+1), pt, uint16(1000+i*40), ext, payload)...)
		}
		return out
	}
	sampleBytes := buildSampleDHAV()

	serverDisconnected := make(chan struct{}, 2)
	testDone := make(chan struct{})
	defer close(testDone)
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cgi-bin/loadfile.cgi" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		if fl != nil {
			fl.Flush()
		}
		// Simulate cold NVR HDD seek longer than readIdle (150ms) BEFORE first frame.
		select {
		case <-time.After(260 * time.Millisecond):
		case <-r.Context().Done():
			return
		case <-testDone:
			return
		}
		_, _ = w.Write(sampleBytes)
		if fl != nil {
			fl.Flush()
		}
		// Stall indefinitely at the open .dav write head until client closes!
		select {
		case <-r.Context().Done():
			select {
			case serverDisconnected <- struct{}{}:
			default:
			}
		case <-testDone:
		}
	}))
	defer httpSrv.Close()

	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(httpSrv.URL, "http://"))
	port, _ := strconv.Atoi(portStr)

	// Subtest 1: Cold-seek immunity + post-first-frame idle EOF + clean HTTP close.
	reqCtx, reqCancel := context.WithCancel(context.Background())
	var cancelCalled atomic.Bool
	wrappedCancel := func() {
		cancelCalled.Store(true)
		reqCancel()
	}
	rc, err := dahua.OpenDavCGIWithTimeouts(reqCtx, host, port, "admin", "pw", 0, start, end, 3*time.Second, 3*time.Second)
	if err != nil {
		wrappedCancel()
		t.Fatalf("OpenDavCGIWithTimeouts: %v", err)
	}
	reader := newDHAVFrameReader(rc, wrappedCancel, start, end, 60_000, "dahua-cgi")
	if reader.readIdle != liveTailReadIdle {
		_ = reader.Close()
		t.Fatalf("live-tail dhavFrameReader readIdle = %v, want %v", reader.readIdle, liveTailReadIdle)
	}
	reader.readIdle = 150 * time.Millisecond

	var frames []dahua.MediaFrame
	tReadStart := time.Now()
	var stallStart time.Time
	for {
		f, rerr := reader.ReadFrame(context.Background())
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			t.Fatalf("unexpected ReadFrame error: %v", rerr)
		}
		frames = append(frames, f)
		if len(frames) == 6 {
			stallStart = time.Now()
		}
	}
	totalElapsed := time.Since(tReadStart)
	stallElapsed := time.Since(stallStart)

	if len(frames) != 6 {
		t.Fatalf("got %d DHAV frames before idle EOF, want 6 (cold seek must not trigger premature EOF)", len(frames))
	}
	if stallElapsed < 120*time.Millisecond || stallElapsed > 2*time.Second {
		t.Fatalf("post-first-frame stall EOF took %v (total %v), want ~150ms", stallElapsed, totalElapsed)
	}
	if !cancelCalled.Load() {
		t.Fatal("expected cancelFn to be called on idle EOF close")
	}
	select {
	case <-serverDisconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("underlying HTTP connection was NOT closed on idle EOF (server handler still blocked)")
	}

	// Subtest 2: Context cancellation during stall must return ctx.Err(), NOT io.EOF.
	reqCtx2, reqCancel2 := context.WithCancel(context.Background())
	rc2, err := dahua.OpenDavCGIWithTimeouts(reqCtx2, host, port, "admin", "pw", 0, start, end, 3*time.Second, 3*time.Second)
	if err != nil {
		reqCancel2()
		t.Fatalf("OpenDavCGIWithTimeouts #2: %v", err)
	}
	reader2 := newDHAVFrameReader(rc2, reqCancel2, start, end, 60_000, "dahua-cgi")
	reader2.readIdle = 2 * time.Second
	for i := 0; i < 6; i++ {
		if _, rerr := reader2.ReadFrame(context.Background()); rerr != nil {
			t.Fatalf("reader2 frame %d: %v", i, rerr)
		}
	}
	cancelCtx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	_, cerr := reader2.ReadFrame(cancelCtx)
	if !errors.Is(cerr, context.DeadlineExceeded) {
		t.Fatalf("canceled ReadFrame err = %v, want context.DeadlineExceeded (not io.EOF)", cerr)
	}
	_ = reader2.Close()
}

// TestMPEGPSFrameReaderLiveTailReadIdleEOFAndClose verifies Fix K-1 on Hikvision
// ISAPI streaming bodies (OpenDownloadTimeRange -> mpegPSFrameReader):
//  1. Cold seek delay (> readIdle) before the first video frame does NOT cause
//     premature EOF.
//  2. After valid MPEG-PS video frames arrive and the server stalls at the write
//     head, ReadFrame flushes the final buffered PES frame, cleanly returns
//     io.EOF within readIdle, invokes cancelFn, and closes the HTTP socket.
func TestMPEGPSFrameReaderLiveTailReadIdleEOFAndClose(t *testing.T) {
	h265Key := hlsMustB64(t, hlsTestH265KeyB64)
	h265P := hlsMustB64(t, hlsTestH265PB64)

	var psStream []byte
	psStream = append(psStream, buildTestIMKHHeader(5, 0x2001, 16000)...)
	for i := 0; i < 4; i++ {
		psStream = append(psStream, buildTestPSPackHeader()...)
		if i == 0 {
			psStream = append(psStream, buildTestPSPSM(0x24, 0x0F)...) // H.265 + AAC
		}
		nal := h265P
		if i == 0 {
			nal = h265Key
		}
		pts90k := uint64(90000 + i*3600) // 40ms step @ 90kHz
		psStream = append(psStream, buildTestPSPES(0xE0, pts90k, nal)...)
	}

	serverDisconnected := make(chan struct{}, 1)
	testDone := make(chan struct{})
	defer close(testDone)
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ISAPI/ContentMgmt/download" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Drain POST body so net/http server starts background read to observe
		// client TCP close via r.Context().Done().
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "Opaque/data")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		if fl != nil {
			fl.Flush()
		}
		// Cold seek longer than readIdle (150ms) before first frame.
		select {
		case <-time.After(260 * time.Millisecond):
		case <-r.Context().Done():
			return
		case <-testDone:
			return
		}
		_, _ = w.Write(psStream)
		if fl != nil {
			fl.Flush()
		}
		// Block forever at open-file write head until client closes connection.
		select {
		case <-r.Context().Done():
			select {
			case serverDisconnected <- struct{}{}:
			default:
			}
		case <-testDone:
		}
	}))
	defer httpSrv.Close()

	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(httpSrv.URL, "http://"))
	port, _ := strconv.Atoi(portStr)

	now := time.Now()
	start := now.Add(-60 * time.Second)
	end := now.Add(-5 * time.Second)

	reqCtx, reqCancel := context.WithCancel(context.Background())
	var cancelCalled atomic.Bool
	wrappedCancel := func() {
		cancelCalled.Store(true)
		reqCancel()
	}

	cl := isapi.New(host, port, false, "admin", "pw", 5*time.Second)
	rc, err := cl.OpenDownloadTimeRange(reqCtx, host, port, 101, start, end)
	if err != nil {
		wrappedCancel()
		t.Fatalf("OpenDownloadTimeRange: %v", err)
	}
	reader := newMPEGPSFrameReader(rc, wrappedCancel, 1, end, 60_000, "isapi-download")
	if reader.readIdle != liveTailReadIdle {
		_ = reader.Close()
		t.Fatalf("live-tail mpegPSFrameReader readIdle = %v, want %v", reader.readIdle, liveTailReadIdle)
	}
	reader.readIdle = 150 * time.Millisecond

	var frames []dahua.MediaFrame
	var stallStart time.Time
	for {
		f, rerr := reader.ReadFrame(context.Background())
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			t.Fatalf("unexpected mpegPS ReadFrame error: %v", rerr)
		}
		frames = append(frames, f)
		// MPEG-PS emits frames 0..2 on pack boundaries and flushes frame 3 on idle EOF.
		if len(frames) == 3 {
			stallStart = time.Now()
		}
	}
	stallElapsed := time.Since(stallStart)

	if len(frames) != 4 {
		t.Fatalf("got %d MPEG-PS frames (including final flushed PES on idle EOF), want 4", len(frames))
	}
	if stallElapsed < 120*time.Millisecond || stallElapsed > 2*time.Second {
		t.Fatalf("post-first-frame MPEG-PS stall EOF took %v, want ~150ms", stallElapsed)
	}
	if !cancelCalled.Load() {
		t.Fatal("expected cancelFn to be called on MPEG-PS idle EOF close")
	}
	select {
	case <-serverDisconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("underlying ISAPI HTTP connection was NOT closed on idle EOF")
	}
}

// TestDahuaCGILiveTailDoesNotBlacklistHost verifies Fix K-2:
//  - Live-tail clips (time.Since(end) < 90s): transient HTTP 400/404 and
//    net.Error / DeadlineExceeded timeouts MUST NOT call markDahuaCGIFailed,
//    so dahua-cgi stays enabled for the NVR while falling through to
//    dahua-dvrip for that clip only.
//  - Clear permanent errors (ECONNREFUSED, EHOSTUNREACH, HTTP 401/403/405/501)
//    STILL blacklist the host even on live-tail clips.
//  - Historical clips (time.Since(end) >= 90s): HTTP 400/404 and timeouts
//    STILL blacklist the host as before.
func TestDahuaCGILiveTailDoesNotBlacklistHost(t *testing.T) {
	now := time.Now()
	liveEnd := now.Add(-15 * time.Second)
	histEnd := now.Add(-3 * time.Minute)

	cases := []struct {
		name     string
		err      error
		wantLive bool
		wantHist bool
	}{
		{"HTTP 400", errors.New("dahua cgi loadfile 10.0.0.1: HTTP 400: Bad Request"), false, true},
		{"HTTP 404", errors.New("dahua cgi loadfile 10.0.0.1: HTTP 404: Not Found"), false, true},
		{"net.Error timeout", fmt.Errorf("dahua cgi loadfile 10.0.0.1: %w", testTimeoutNetErr{}), false, true},
		{"context.DeadlineExceeded", fmt.Errorf("dahua cgi loadfile 10.0.0.1: %w", context.DeadlineExceeded), false, true},
		{"ECONNREFUSED", fmt.Errorf("dahua cgi loadfile 10.0.0.1: %w", syscall.ECONNREFUSED), true, true},
		{"EHOSTUNREACH", fmt.Errorf("dahua cgi loadfile 10.0.0.1: %w", syscall.EHOSTUNREACH), true, true},
		{"HTTP 401", errors.New("dahua cgi loadfile 10.0.0.1: HTTP 401: Unauthorized"), true, true},
		{"HTTP 403", errors.New("dahua cgi loadfile 10.0.0.1: HTTP 403: Forbidden"), true, true},
		{"HTTP 405", errors.New("dahua cgi loadfile 10.0.0.1: HTTP 405: Method Not Allowed"), true, true},
		{"HTTP 501", errors.New("dahua cgi loadfile 10.0.0.1: HTTP 501: Not Implemented"), true, true},
		{"HTTP 500", errors.New("dahua cgi loadfile 10.0.0.1: HTTP 500: Internal Server Error"), false, false},
	}
	for _, tc := range cases {
		if got := shouldMarkDahuaCGIFailed(tc.err, liveEnd); got != tc.wantLive {
			t.Errorf("shouldMarkDahuaCGIFailed(%s, liveEnd) = %v, want %v", tc.name, got, tc.wantLive)
		}
		if got := shouldMarkDahuaCGIFailed(tc.err, histEnd); got != tc.wantHist {
			t.Errorf("shouldMarkDahuaCGIFailed(%s, histEnd) = %v, want %v", tc.name, got, tc.wantHist)
		}
	}

	// End-to-end through openDahuaCGILane + buildIngestLanes against real HTTP status responses.
	var statusCode atomic.Int32
	statusCode.Store(http.StatusNotFound)
	cgiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(statusCode.Load()))
		_, _ = io.WriteString(w, "status")
	}))
	defer cgiSrv.Close()

	cgiHost, cgiPortStr, _ := net.SplitHostPort(strings.TrimPrefix(cgiSrv.URL, "http://"))
	cgiPort, _ := strconv.Atoi(cgiPortStr)

	nvr := config.Device{
		ID: "dahua-nvr-livetail", Name: "Dahua-NVR", Host: cgiHost, Port: cgiPort,
		Vendor: config.VendorDahua, Username: "admin", Password: "pw", IsNVR: true,
	}
	srv, _, _ := newTestBridgeServer(t, nvr, config.Device{}, 2)
	tgt := resolvedBridgeTarget{Mid: "camera01", Source: nvr, Channel: 0, IsCamSD: false}

	// 1. Live-tail HTTP 404 MUST NOT blacklist host; next clip still sees dahua-cgi -> dahua-dvrip -> dahua-rtsp.
	liveStart := liveEnd.Add(-60 * time.Second)
	if _, err := srv.bridge.openDahuaCGILane(context.Background(), nvr, 0, liveStart, liveEnd, 60_000, false); err == nil {
		t.Fatal("expected HTTP 404 from openDahuaCGILane")
	}
	if srv.bridge.hostCaps.isDahuaCGIFailed(nvr.Host) {
		t.Fatal("live-tail HTTP 404 MUST NOT set dahuaCGIFailed in hostCaps")
	}
	lanes := srv.bridge.buildIngestLanes(tgt, liveStart, liveEnd)
	if got := strings.Join(laneNames(lanes), ","); got != "dahua-cgi,dahua-dvrip,dahua-rtsp" {
		t.Fatalf("lanes after live-tail 404 = %q, want dahua-cgi,dahua-dvrip,dahua-rtsp", got)
	}

	// 2. Live-tail HTTP 400 MUST NOT blacklist host either.
	statusCode.Store(http.StatusBadRequest)
	if _, err := srv.bridge.openDahuaCGILane(context.Background(), nvr, 0, liveStart, liveEnd, 60_000, false); err == nil {
		t.Fatal("expected HTTP 400 from openDahuaCGILane")
	}
	if srv.bridge.hostCaps.isDahuaCGIFailed(nvr.Host) {
		t.Fatal("live-tail HTTP 400 MUST NOT set dahuaCGIFailed in hostCaps")
	}

	// 3. Live-tail ResponseHeaderTimeout (blackhole TCP socket) MUST NOT blacklist host.
	bhLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen blackhole: %v", err)
	}
	defer bhLn.Close()
	go func() {
		for {
			c, err := bhLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(io.Discard, conn)
			}(c)
		}
	}()
	bhDev := nvr
	bhDev.Port = bhLn.Addr().(*net.TCPAddr).Port
	// Use isCamSD=true purely for the shorter 3s headerTimeout so the test runs fast.
	if _, err := srv.bridge.openDahuaCGILane(context.Background(), bhDev, 0, liveStart, liveEnd, 60_000, true); err == nil {
		t.Fatal("expected ResponseHeaderTimeout from blackhole TCP listener")
	}
	if srv.bridge.hostCaps.isDahuaCGIFailed(bhDev.Host) {
		t.Fatal("live-tail ResponseHeaderTimeout MUST NOT set dahuaCGIFailed in hostCaps")
	}

	// 4. Historical (>=90s) HTTP 404 MUST set dahuaCGIFailed in hostCaps as before.
	statusCode.Store(http.StatusNotFound)
	histStart := histEnd.Add(-5 * time.Minute)
	if _, err := srv.bridge.openDahuaCGILane(context.Background(), nvr, 0, histStart, histEnd, 300_000, false); err == nil {
		t.Fatal("expected historical HTTP 404 from openDahuaCGILane")
	}
	if !srv.bridge.hostCaps.isDahuaCGIFailed(nvr.Host) {
		t.Fatal("historical HTTP 404 MUST set dahuaCGIFailed in hostCaps")
	}
	lanesAfterHist := srv.bridge.buildIngestLanes(tgt, histStart, histEnd)
	if got := strings.Join(laneNames(lanesAfterHist), ","); got != "dahua-dvrip,dahua-rtsp" {
		t.Fatalf("lanes after historical 404 blacklist = %q, want dahua-dvrip,dahua-rtsp", got)
	}

	// 5. Clear non-live-tail permanent errors (HTTP 501, HTTP 403, ECONNREFUSED)
	//    MUST still blacklist even on a live-tail clip.
	srv2, _, _ := newTestBridgeServer(t, nvr, config.Device{}, 2)
	statusCode.Store(http.StatusNotImplemented)
	if _, err := srv2.bridge.openDahuaCGILane(context.Background(), nvr, 0, liveStart, liveEnd, 60_000, false); err == nil {
		t.Fatal("expected HTTP 501 from openDahuaCGILane")
	}
	if !srv2.bridge.hostCaps.isDahuaCGIFailed(nvr.Host) {
		t.Fatal("live-tail HTTP 501 MUST still set dahuaCGIFailed in hostCaps")
	}

	// Closed port -> ECONNREFUSED on live-tail clip MUST blacklist host.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen temp: %v", err)
	}
	closedPort := closedLn.Addr().(*net.TCPAddr).Port
	_ = closedLn.Close()

	srv3, _, _ := newTestBridgeServer(t, nvr, config.Device{}, 2)
	closedDev := nvr
	closedDev.Port = closedPort
	if _, err := srv3.bridge.openDahuaCGILane(context.Background(), closedDev, 0, liveStart, liveEnd, 60_000, false); err == nil {
		t.Fatal("expected ECONNREFUSED from closed port")
	}
	if !srv3.bridge.hostCaps.isDahuaCGIFailed(closedDev.Host) {
		t.Fatal("live-tail ECONNREFUSED MUST still set dahuaCGIFailed in hostCaps")
	}
}
