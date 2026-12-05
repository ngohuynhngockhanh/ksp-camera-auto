package tiandy

import (
	"bytes"
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPlaybackRTSPURL(t *testing.T) {
	start := time.Date(2026, 7, 20, 16, 0, 0, 0, time.UTC)
	end := time.Date(2026, 7, 20, 16, 5, 30, 0, time.UTC)
	// tiandyChannel(0) == 1 (neutral 0-based -> native 1-based).
	got := playbackRTSPURL("nvr.example", "admin", "p@ss/w", tiandyChannel(0), start, end)
	for _, want := range []string{
		"rtsp://",
		"@nvr.example:554/cam/playback",
		"channel=1",
		"starttime=2026_07_20_16_00_00",
		"endtime=2026_07_20_16_05_30",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("url %q missing %q", got, want)
		}
	}
	// Password special chars must be percent-encoded in the userinfo.
	if strings.Contains(got, "p@ss/w@") {
		t.Errorf("password not encoded in %q", got)
	}
}

func TestSessionDigest(t *testing.T) {
	// Deterministic vector: pw = UPPER(sha256(user+pass)); iterations× UPPER(sha256(pw+key)).
	// 0 iterations returns just the base hash (uppercase hex, 64 chars).
	got := sessionDigest("admin", "pw", "salt", 0)
	if len(got) != 64 || got != strings.ToUpper(got) {
		t.Errorf("base digest malformed: %q", got)
	}
	// Iterating must change the value and stay 64-char uppercase hex.
	one := sessionDigest("admin", "pw", "salt", 1)
	if one == got || len(one) != 64 || one != strings.ToUpper(one) {
		t.Errorf("iterated digest wrong: base=%q one=%q", got, one)
	}
	// Same inputs are stable.
	if sessionDigest("admin", "pw", "salt", 3) != sessionDigest("admin", "pw", "salt", 3) {
		t.Error("digest not deterministic")
	}
}

func TestXMLField(t *testing.T) {
	b := []byte(`<UserLogon><statusString>OK</statusString><session> abc123 </session></UserLogon>`)
	if got := xmlField(b, "session"); got != "abc123" {
		t.Errorf("xmlField session = %q, want abc123", got)
	}
	if got := xmlField(b, "statusString"); got != "OK" {
		t.Errorf("xmlField statusString = %q, want OK", got)
	}
	if got := xmlField(b, "missing"); got != "" {
		t.Errorf("xmlField missing = %q, want empty", got)
	}
}

func TestFindRecordingsSynthetic(t *testing.T) {
	// 1. Reachable RTSP port (:554) returns synthetic recording span.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	c := New("192.168.1.222", "u", "p", time.Second)
	var dialedAddr string
	c.SetDialContext(func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialedAddr = addr
		var d net.Dialer
		return d.DialContext(ctx, network, ln.Addr().String())
	})

	// A fully-past window yields exactly one segment spanning it.
	start := time.Now().Add(-2 * time.Hour)
	end := time.Now().Add(-1 * time.Hour)
	recs, err := c.FindRecordingsContext(context.Background(), 3, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if dialedAddr != "192.168.1.222:554" {
		t.Fatalf("expected reachability probe to 192.168.1.222:554, got %q", dialedAddr)
	}
	if len(recs) != 1 {
		t.Fatalf("want 1 recording, got %d", len(recs))
	}
	if recs[0].Channel != 3 || recs[0].Type != "mp4" {
		t.Errorf("unexpected recording: %+v", recs[0])
	}
	if recs[0].Duration != 3600 {
		t.Errorf("duration = %d, want 3600", recs[0].Duration)
	}

	// The window is echoed verbatim (no now-clamp — see FindRecordingsContext): a
	// 70-minute span yields a single 70-minute segment.
	recs, err = c.FindRecordings(0, time.Now().Add(-10*time.Minute), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Duration != 70*60 {
		t.Errorf("window not echoed verbatim: %+v", recs)
	}

	// An empty/inverted window yields no segments (without touching network).
	recs, err = c.FindRecordings(0, time.Now(), time.Now().Add(-time.Hour))
	if err != nil || len(recs) != 0 {
		t.Errorf("want 0 recordings & nil err for inverted window, got %d err=%v", len(recs), err)
	}

	// 2. Unreachable/offline camera MUST return an error promptly (<2.5s)
	//    instead of fabricating 288 ghost virtual clips!
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := closedLn.Addr().String()
	_ = closedLn.Close()

	cOff := New("192.168.1.222", "u", "p", 5*time.Second)
	cOff.SetDialContext(func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, closedAddr)
	})
	t0 := time.Now()
	recs, err = cOff.FindRecordingsContext(context.Background(), 0, start, end)
	if err == nil {
		t.Fatalf("expected error for offline Tiandy camera, got %d ghost recordings", len(recs))
	}
	if elapsed := time.Since(t0); elapsed > 2500*time.Millisecond {
		t.Fatalf("offline Tiandy probe took %v, expected < 2.5s", elapsed)
	}

	// 3. Hanging/blackholed dial must respect the 2s rtspProbeTimeout cap.
	cHang := New("192.168.1.222", "u", "p", 30*time.Second)
	cHang.SetDialContext(func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	t1 := time.Now()
	_, err = cHang.FindRecordingsContext(context.Background(), 0, start, end)
	elapsedHang := time.Since(t1)
	if err == nil {
		t.Fatal("expected timeout error for hanging Tiandy dial")
	}
	if elapsedHang > 2500*time.Millisecond {
		t.Fatalf("hanging Tiandy probe took %v, expected <= 2.5s", elapsedHang)
	}
}

// TestLiveStreamPlayback exercises the real RTSP->MP4 remux against a physical
// Tiandy NVR. It is skipped unless KSPCAM_TIANDY_HOST is set (host without
// port), with KSPCAM_TIANDY_USER/PASS creds; it plays back a recent 8-second
// window and asserts a non-empty, MP4-signatured stream.
func TestLiveStreamPlayback(t *testing.T) {
	host := os.Getenv("KSPCAM_TIANDY_HOST")
	if host == "" {
		t.Skip("set KSPCAM_TIANDY_HOST to run the live Tiandy playback test")
	}
	user := envOr("KSPCAM_TIANDY_USER", "admin")
	pass := os.Getenv("KSPCAM_TIANDY_PASS")
	c := New(host, user, pass, 30*time.Second)

	end := time.Now().Add(-2 * time.Minute)
	start := end.Add(-8 * time.Second)
	var buf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := c.StreamPlayback(ctx, &buf, 0, start, end); err != nil {
		t.Fatalf("StreamPlayback: %v", err)
	}
	if buf.Len() < 1024 {
		t.Fatalf("playback too small: %d bytes", buf.Len())
	}
	// Fragmented MP4 begins with an ftyp box: bytes 4..8 == "ftyp".
	if b := buf.Bytes(); len(b) < 8 || string(b[4:8]) != "ftyp" {
		t.Errorf("output is not MP4 (no ftyp box); first bytes: % x", b[:min(16, len(b))])
	}
}

// TestLiveStreamNative exercises the parallel stream-copy MKV export against a
// physical Tiandy NVR: a 90-second window (2 chunks) must come back as an EBML
// (Matroska) file of plausible size. Codec/duration inspection is left to
// ffprobe by the operator — this asserts the container and that both chunks
// concatenated. Skipped unless KSPCAM_TIANDY_HOST is set.
func TestLiveStreamNative(t *testing.T) {
	host := os.Getenv("KSPCAM_TIANDY_HOST")
	if host == "" {
		t.Skip("set KSPCAM_TIANDY_HOST to run the live Tiandy native-export test")
	}
	c := New(host, envOr("KSPCAM_TIANDY_USER", "admin"), os.Getenv("KSPCAM_TIANDY_PASS"), 30*time.Second)

	end := time.Now().Add(-2 * time.Minute)
	start := end.Add(-90 * time.Second)
	var buf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if err := c.StreamNative(ctx, &buf, 0, start, end); err != nil {
		t.Fatalf("StreamNative: %v", err)
	}
	if buf.Len() < 100*1024 {
		t.Fatalf("native export too small: %d bytes", buf.Len())
	}
	// Matroska begins with the EBML magic 1A 45 DF A3.
	if b := buf.Bytes(); len(b) < 4 || b[0] != 0x1A || b[1] != 0x45 || b[2] != 0xDF || b[3] != 0xA3 {
		t.Errorf("output is not Matroska (no EBML magic); first bytes: % x", buf.Bytes()[:16])
	}
	if out := os.Getenv("KSPCAM_TIANDY_NATIVE_OUT"); out != "" {
		if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
			t.Logf("write %s: %v", out, err)
		} else {
			t.Logf("wrote %s (%d bytes)", out, buf.Len())
		}
	}
}

// TestLiveISAPINetwork verifies the ISAPI-over-session config chain against a
// real Tiandy device: it logs in with the CGI digest and reads the network
// interfaces (the synthesized-collection path). Skipped unless
// KSPCAM_TIANDY_HOST is set (host without port); creds via
// KSPCAM_TIANDY_USER/PASS.
func TestLiveISAPINetwork(t *testing.T) {
	host := os.Getenv("KSPCAM_TIANDY_HOST")
	if host == "" {
		t.Skip("set KSPCAM_TIANDY_HOST to run the live Tiandy ISAPI test")
	}
	c := NewISAPIClient(host, envOr("KSPCAM_TIANDY_USER", "admin"), os.Getenv("KSPCAM_TIANDY_PASS"), 20*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	nis, err := c.GetNetworkInterfaces(ctx)
	if err != nil {
		t.Fatalf("GetNetworkInterfaces: %v", err)
	}
	if len(nis) == 0 {
		t.Fatal("no network interfaces returned")
	}
	for _, ni := range nis {
		if ni.IPAddress == "" || ni.MAC == "" {
			t.Errorf("interface %s missing ip/mac: %+v", ni.ID, ni)
		}
		t.Logf("iface %s: ip=%s mask=%s gw=%s", ni.ID, ni.IPAddress, ni.SubnetMask, ni.DefaultGateway)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
