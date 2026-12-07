package tplink

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestUDP20002PacketBuildAndParse(t *testing.T) {
	payload := []byte(`{"result":{"device_model":"Tapo C210","device_type":"SMART.IPCAMERA","ip":"192.168.1.45","mac":"AA:BB:CC:DD:EE:01","sw_version":"1.3.10","hw_version":"2.0","device_id":"DEV123"}}`)
	pkt, err := BuildUDP20002Packet(0x11223344, payload)
	if err != nil {
		t.Fatalf("BuildUDP20002Packet: %v", err)
	}
	if len(pkt) != UDP20002HeaderSize+len(payload) {
		t.Fatalf("unexpected packet len %d", len(pkt))
	}

	hdr, gotPayload, err := ParseUDP20002Packet(pkt)
	if err != nil {
		t.Fatalf("ParseUDP20002Packet: %v", err)
	}
	if hdr.Magic != UDP20002Magic || hdr.TxID != 0x11223344 || int(hdr.Length) != len(payload) {
		t.Fatalf("unexpected header: %+v", hdr)
	}
	dev, err := ParseUDP20002DiscoveryJSON(gotPayload)
	if err != nil {
		t.Fatalf("ParseUDP20002DiscoveryJSON: %v", err)
	}
	if dev.Model != "Tapo C210" || dev.IP != "192.168.1.45" || dev.MAC != "AA:BB:CC:DD:EE:01" || dev.IsNVR {
		t.Fatalf("unexpected discovered device: %+v", dev)
	}

	// Zero-filled CRC32 variant compatibility.
	zeroPkt := append([]byte(nil), pkt...)
	binary.BigEndian.PutUint32(zeroPkt[12:16], 0)
	zsum := crc32.ChecksumIEEE(zeroPkt)
	binary.BigEndian.PutUint32(zeroPkt[12:16], zsum)
	if _, _, err := ParseUDP20002Packet(zeroPkt); err != nil {
		t.Fatalf("expected zero-CRC variant to parse, got %v", err)
	}

	// Corrupted CRC must fail.
	badCRC := append([]byte(nil), pkt...)
	badCRC[len(badCRC)-1] ^= 0xFF
	if _, _, err := ParseUDP20002Packet(badCRC); !errors.Is(err, ErrInvalidDiscoveryPacket) {
		t.Fatalf("expected ErrInvalidDiscoveryPacket for bad CRC, got %v", err)
	}

	// Truncated packet must fail.
	if _, _, err := ParseUDP20002Packet(pkt[:10]); !errors.Is(err, ErrInvalidDiscoveryPacket) {
		t.Fatalf("expected ErrInvalidDiscoveryPacket for short packet, got %v", err)
	}

	// Bad magic must fail.
	badMagic := append([]byte(nil), pkt...)
	badMagic[0] = 0x99
	if _, _, err := ParseUDP20002Packet(badMagic); !errors.Is(err, ErrInvalidDiscoveryPacket) {
		t.Fatalf("expected ErrInvalidDiscoveryPacket for bad magic, got %v", err)
	}
}

func TestDiscoverUDP20002LoopbackResponder(t *testing.T) {
	srvConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	t.Cleanup(func() { _ = srvConn.Close() })

	go func() {
		buf := make([]byte, 2048)
		_ = srvConn.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, src, err := srvConn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		hdr, _, perr := ParseUDP20002Packet(buf[:n])
		if perr != nil {
			return
		}
		replyJSON := []byte(`{"result":{"device_model":"VIGI NVR1008H","device_type":"NVR","ip":"192.168.1.200","mac":"B0:BE:76:11:22:33","sw_version":"2.1.0"}}`)
		replyPkt, _ := BuildUDP20002Packet(hdr.TxID, replyJSON)
		_, _ = srvConn.WriteToUDP(replyPkt, src)
	}()

	devs, err := DiscoverUDP20002OnAddr(context.Background(), srvConn.LocalAddr().String(), 300*time.Millisecond)
	if err != nil {
		t.Fatalf("DiscoverUDP20002OnAddr: %v", err)
	}
	if len(devs) != 1 {
		t.Fatalf("expected 1 discovered device, got %d", len(devs))
	}
	if devs[0].Model != "VIGI NVR1008H" || !devs[0].IsNVR || devs[0].MAC != "B0:BE:76:11:22:33" {
		t.Fatalf("unexpected discovered NVR: %+v", devs[0])
	}
}

func TestProbeStokHTTPS(t *testing.T) {
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error_code": -40413,
			"result": map[string]any{
				"data": map[string]any{
					"nonce":        "N123456789ABCDEF",
					"encrypt_type": []string{"3"},
				},
			},
		})
	}))
	t.Cleanup(tlsSrv.Close)

	host, port := parseServerHostPort(t, tlsSrv)
	res, err := ProbeStokHTTPS(context.Background(), host, port, 3*time.Second)
	if err != nil {
		t.Fatalf("ProbeStokHTTPS: %v", err)
	}
	if !res.IsTPLink || !res.HasNonce || res.ErrorCode != -40413 || res.Scheme != "https" {
		t.Fatalf("unexpected ProbeStokHTTPS result: %+v", res)
	}

	// Non-TP-Link HTML server must fail cleanly.
	htmlSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not tplink</html>"))
	}))
	t.Cleanup(htmlSrv.Close)
	h2, p2 := parseServerHostPort(t, htmlSrv)
	if _, err := ProbeStokHTTPS(context.Background(), h2, p2, 3*time.Second); err == nil {
		t.Fatal("expected error probing non-TP-Link HTML server")
	}
}

func TestRTSPHelpers(t *testing.T) {
	positive := []string{
		"/stream1",
		"/stream2",
		"rtsp://user:key@192.168.1.20:554/stream1",
		"/live/1/1/avm",
		"/live/8/2/avm",
		"rtsp://192.168.1.20:554/live/4/1/avm",
		"/replay/2/1/avm?starttime=20260601t000000z&endtime=20260601t000500z",
		"/ch3/stream1",
		"/ch12/stream2",
	}
	for _, s := range positive {
		if !IsTPLinkRTSPPath(s) {
			t.Errorf("IsTPLinkRTSPPath(%q) = false, want true", s)
		}
	}

	negative := []string{
		"/cam/realmonitor?channel=1&subtype=0",
		"/Streaming/Channels/101",
		"/chID=1&streamType=main&linkType=tcp",
		"/media/video1",
		"/unicast/c1/s0/live",
		"/stream3",
		"",
	}
	for _, s := range negative {
		if IsTPLinkRTSPPath(s) {
			t.Errorf("IsTPLinkRTSPPath(%q) = true, want false", s)
		}
	}

	if ch, ok := ParseChannelFromRTSP("rtsp://192.168.1.20:554/live/7/1/avm", "/live/7/1/avm"); !ok || ch != 7 {
		t.Fatalf("ParseChannelFromRTSP VIGI NVR = (%d, %v), want (7, true)", ch, ok)
	}
	if ch, ok := ParseChannelFromRTSP("", "/ch5/stream2"); !ok || ch != 5 {
		t.Fatalf("ParseChannelFromRTSP legacy = (%d, %v), want (5, true)", ch, ok)
	}
	if ch, ok := ParseChannelFromRTSP("rtsp://192.168.1.20:554/stream1", "/stream1"); ok || ch != 0 {
		t.Fatalf("standalone /stream1 must not claim NVRChannel, got (%d, %v)", ch, ok)
	}

	if got := BuildRTSPLivePath(false, 1, 0); got != "/stream1" {
		t.Fatalf("IPC main path = %q, want /stream1", got)
	}
	if got := BuildRTSPLivePath(false, 1, 1); got != "/stream2" {
		t.Fatalf("IPC sub path = %q, want /stream2", got)
	}
	if got := BuildRTSPLivePath(true, 4, 0); got != "/live/4/1/avm" {
		t.Fatalf("NVR main path = %q, want /live/4/1/avm", got)
	}
	if got := BuildRTSPLivePath(true, 4, 1); got != "/live/4/2/avm" {
		t.Fatalf("NVR sub path = %q, want /live/4/2/avm", got)
	}

	st := time.Date(2026, 6, 1, 8, 30, 0, 0, time.UTC)
	et := time.Date(2026, 6, 1, 8, 35, 0, 0, time.UTC)
	gotPlay := BuildRTSPPlaybackURL("192.168.1.200", 554, "admin", "sample", 2, 0, st, et)
	wantPlay := "rtsp://admin:sample@192.168.1.200:554/replay/3/1/avm?starttime=20260601t083000z&endtime=20260601t083500z"
	if gotPlay != wantPlay {
		t.Fatalf("BuildRTSPPlaybackURL = %q, want %q", gotPlay, wantPlay)
	}
}
