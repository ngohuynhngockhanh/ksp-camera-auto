package hik8000

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

func buildIMKH(videoFmt, audioFmt uint16, sampleRate uint32) []byte {
	h := make([]byte, imkhHeaderSize)
	copy(h[0:4], "IMKH")
	binary.LittleEndian.PutUint32(h[4:8], 0x01010000)
	binary.LittleEndian.PutUint16(h[8:10], 2) // MPEG-PS
	binary.LittleEndian.PutUint16(h[10:12], videoFmt)
	binary.LittleEndian.PutUint16(h[12:14], audioFmt)
	h[14] = 1  // mono
	h[15] = 16 // 16-bit
	binary.LittleEndian.PutUint32(h[16:20], sampleRate)
	return h
}

func buildPSPackHeader() []byte {
	// Minimal 14-byte MPEG-2 PS pack header (0 stuffing bytes).
	return []byte{0x00, 0x00, 0x01, 0xBA, 0x44, 0x00, 0x04, 0x00, 0x04, 0x01, 0x01, 0x89, 0xC3, 0xF8}
}

func buildPSPSM(videoStreamType, audioStreamType byte) []byte {
	// 00 00 01 BC + len + 2B flags + 2B psInfoLen(0) + 2B esMapLen(8) + 2 entries(4B each) + 4B CRC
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

func encodePTS90k(pts uint64) [5]byte {
	var p [5]byte
	p[0] = byte(0x21 | (((pts >> 30) & 0x07) << 1))
	p[1] = byte((pts >> 22) & 0xFF)
	p[2] = byte(0x01 | (((pts >> 15) & 0x7F) << 1))
	p[3] = byte((pts >> 7) & 0xFF)
	p[4] = byte(0x01 | ((pts & 0x7F) << 1))
	return p
}

func buildPSPES(streamID byte, encMode uint8, hasPTS bool, pts90k uint64, payload []byte) []byte {
	var opt []byte
	var flags byte
	if hasPTS {
		flags = 0x80
		p := encodePTS90k(pts90k)
		opt = p[:]
	}
	pesLen := 3 + len(opt) + len(payload)
	out := make([]byte, 6+pesLen)
	copy(out[0:4], []byte{0x00, 0x00, 0x01, streamID})
	binary.BigEndian.PutUint16(out[4:6], uint16(pesLen))
	out[6] = 0x80 | ((encMode & 0x03) << 4)
	out[7] = flags
	out[8] = byte(len(opt))
	copy(out[9:], opt)
	copy(out[9+len(opt):], payload)
	return out
}

func TestParseIMKHHeader(t *testing.T) {
	raw := buildIMKH(5, 0x2001, 16000)
	h, err := ParseIMKHHeader(raw)
	if err != nil {
		t.Fatalf("ParseIMKHHeader: %v", err)
	}
	if h.VideoCodec() != dahua.CodecH265 || h.AudioCodec() != dahua.CodecAAC || h.AudioSampleRate != 16000 {
		t.Fatalf("unexpected IMKH header: %+v", h)
	}
	if _, err := ParseIMKHHeader([]byte("BAD!")); err == nil {
		t.Fatal("expected error for invalid IMKH magic")
	}
}

func TestMPEGPSDemuxerMultiPESAndEncrypted3R10R(t *testing.T) {
	key := DeriveStreamKey("EZVIZ1", StreamKeyRawZeroPad)

	// Build a valid H.264 keyframe (SPS + PPS + IDR) and a P-frame + ADTS AAC audio frame.
	// Use a real minimal H.264 640x480 baseline SPS so ParseH264SPS extracts dimensions too.
	sps := []byte{0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x47, 0xFE, 0x6A, 0x02, 0x02, 0x02, 0x80, 0x00, 0x00, 0x03, 0x00, 0x80, 0x00}
	pps := []byte{0x68, 0xCE, 0x3C, 0x80}
	idr := make([]byte, 48)
	idr[0] = 0x65
	for i := 1; i < len(idr); i++ {
		idr[i] = byte(0x30 + i)
	}
	var keyAU []byte
	keyAU = append(keyAU, 0, 0, 0, 1)
	keyAU = append(keyAU, sps...)
	keyAU = append(keyAU, 0, 0, 0, 1)
	keyAU = append(keyAU, pps...)
	keyAU = append(keyAU, 0, 0, 0, 1)
	keyAU = append(keyAU, idr...)

	aacFrame := make([]byte, 7+32)
	// Valid ADTS header: MPEG-4, AAC-LC, 16000 Hz (freqIdx=8), 1 channel.
	copy(aacFrame[:7], []byte{0xFF, 0xF1, 0x60, 0x40, 0x04, 0xFF, 0xFC})
	for i := 7; i < len(aacFrame); i++ {
		aacFrame[i] = byte(i * 3)
	}

	// Encrypt keyAU (10R) and aacFrame (10R).
	encKeyAU := append([]byte(nil), keyAU...)
	hikAESEncryptInPlace(encKeyAU[4:4+len(sps)], key, 10)
	// PPS is 4 bytes (< 16B) so 10R leaves it untouched.
	idrOff := 4 + len(sps) + 4 + len(pps) + 4
	hikAESEncryptInPlace(encKeyAU[idrOff:idrOff+len(idr)], key, 10)

	encAAC := append([]byte(nil), aacFrame...)
	hikAESEncryptInPlace(encAAC[7:], key, 10)

	// Build MPEG-PS stream with leading junk, PSM, split multi-PES video AU, audio PES, and trailing pack header.
	var ps []byte
	ps = append(ps, 0xDE, 0xAD, 0xBE, 0xEF, 0x99) // resync junk
	ps = append(ps, buildPSPackHeader()...)
	ps = append(ps, buildPSPSM(0x1B, 0x0F)...)
	// Split keyframe across 2 consecutive 0xE0 PES packets with encMode=2 (10R).
	split := len(encKeyAU) / 2
	ps = append(ps, buildPSPES(0xE0, 2, true, 90000, encKeyAU[:split])...)
	ps = append(ps, buildPSPES(0xE0, 2, false, 0, encKeyAU[split:])...)
	ps = append(ps, buildPSPES(0xC0, 2, true, 90000, encAAC)...)
	ps = append(ps, buildPSPackHeader()...) // flushes video AU

	// 1. Without decryption key, Feed must return ErrEncryptedStream and record mode=2.
	dNoKey := NewMPEGPSDemuxer(nil, 1)
	_, err := dNoKey.Feed(ps)
	if !errors.Is(err, ErrEncryptedStream) {
		t.Fatalf("expected ErrEncryptedStream without key, got %v", err)
	}
	if dNoKey.LastEncryptMode() != 2 {
		t.Fatalf("expected encryptMode=2, got %d", dNoKey.LastEncryptMode())
	}

	// 2. With decryption key, feed 7 bytes at a time to exercise streaming reassembly!
	d := NewMPEGPSDemuxer(nil, 1)
	d.SetStreamKey(key)
	var got []dahua.MediaFrame
	for off := 0; off < len(ps); off += 7 {
		end := off + 7
		if end > len(ps) {
			end = len(ps)
		}
		f, ferr := d.Feed(ps[off:end])
		if ferr != nil {
			t.Fatalf("Feed chunk %d: %v", off, ferr)
		}
		got = append(got, f...)
	}
	if d.ResyncBytes() != 5 {
		t.Fatalf("expected 5 resync bytes, got %d", d.ResyncBytes())
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 frames (audio + video), got %d", len(got))
	}

	var gotVideo, gotAudio *dahua.MediaFrame
	for i := range got {
		switch got[i].Kind {
		case dahua.FrameVideo:
			gotVideo = &got[i]
		case dahua.FrameAudio:
			gotAudio = &got[i]
		}
	}
	if gotVideo == nil || !gotVideo.IsKeyframe || gotVideo.Codec != dahua.CodecH264 || !bytes.Equal(gotVideo.Payload, keyAU) {
		t.Fatalf("decrypted H.264 video frame mismatch: %+v", gotVideo)
	}
	if gotVideo.TimestampMs != 1000 {
		t.Fatalf("expected video TimestampMs=1000, got %d", gotVideo.TimestampMs)
	}
	if gotAudio == nil || gotAudio.Codec != dahua.CodecAAC || gotAudio.SampleRate != 16000 || !bytes.Equal(gotAudio.Payload, aacFrame) {
		t.Fatalf("decrypted AAC audio frame mismatch: %+v", gotAudio)
	}
}

func TestRealPlaySessionHeartbeatAndNoGoroutineLeaks(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()

	var hbSeen atomic.Int32
	srv := startMockHikServer(t, mockHikConfig{salted: true, sha256Mode: true})
	srv.realPlayFn = func(conn net.Conn, cmd uint32, ch int) {
		// Build 52-byte RealPlay reply (4B len=40 + 40B IMKH + 8B tail).
		reply := make([]byte, 52)
		binary.BigEndian.PutUint32(reply[0:4], imkhHeaderSize)
		copy(reply[4:44], buildIMKH(5, 0x2001, 16000)) // H.265 + AAC
		binary.BigEndian.PutUint16(reply[46:48], uint16(srv.port))
		if err := writeMockResp(conn, 0, 1, 0, nil, reply); err != nil {
			return
		}

		// Read incoming 0x30006 heartbeats from the stream socket in background.
		go func() {
			var hdr [32]byte
			for {
				if _, err := io.ReadFull(conn, hdr[:]); err != nil {
					return
				}
				if binary.BigEndian.Uint32(hdr[0x0C:0x10]) == CmdRealPlayHeartbeat {
					hbSeen.Add(1)
				}
			}
		}()

		// Stream 4 H.265 video frames over MPEG-PS.
		vps := []byte{0x40, 0x01, 0x0C, 0x01, 0xFF, 0xFF}
		idr := []byte{0x26, 0x01, 0xAF, 0x01, 0x02, 0x03, 0x04, 0x05}
		var au []byte
		au = append(au, 0, 0, 0, 1)
		au = append(au, vps...)
		au = append(au, 0, 0, 0, 1)
		au = append(au, idr...)

		for i := 0; i < 4; i++ {
			var chunk []byte
			chunk = append(chunk, buildPSPackHeader()...)
			if i == 0 {
				chunk = append(chunk, buildPSPSM(0x24, 0x0F)...)
			}
			chunk = append(chunk, buildPSPES(0xE0, 0, true, uint64(i+1)*3600, au)...)
			if _, err := conn.Write(chunk); err != nil {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		// Keep connection open briefly so heartbeat ticks at least once.
		time.Sleep(150 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := OpenRealPlay(ctx, Options{
		Host:     "127.0.0.1",
		Port:     srv.port,
		Username: "admin",
		Password: "ABCDEF",
	}, 1, 0, RealPlayOptions{
		HeartbeatInterval: 35 * time.Millisecond,
		ReadIdleTimeout:   2 * time.Second,
	})
	if err != nil {
		t.Fatalf("OpenRealPlay failed: %v", err)
	}
	if sess.Header().VideoCodec() != dahua.CodecH265 {
		t.Fatalf("expected H.265 IMKH header, got %v", sess.Header().VideoCodec())
	}

	var gotFrames int
	for gotFrames < 3 {
		f, err := sess.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("ReadFrame %d failed: %v", gotFrames, err)
		}
		if f.Kind != dahua.FrameVideo || f.Codec != dahua.CodecH265 || !f.IsKeyframe {
			t.Fatalf("unexpected frame %d: %+v", gotFrames, f)
		}
		gotFrames++
	}

	// Wait briefly to confirm at least 1 heartbeat arrived on the stream socket.
	deadline := time.Now().Add(300 * time.Millisecond)
	for hbSeen.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if hbSeen.Load() == 0 {
		t.Fatal("expected at least one 0x30006 RealPlay heartbeat on stream socket")
	}

	if err := sess.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}

	// Verify Close unblocks and terminates cleanly with zero goroutine leak.
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	// Allow mock server goroutines to finish after socket close.
	time.Sleep(80 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+4 {
		t.Fatalf("possible goroutine leak: before=%d after=%d", baseGoroutines, afterGoroutines)
	}
}

func TestMPEGPSUnwrapPTSZeroCumulativeDrift(t *testing.T) {
	d := NewMPEGPSDemuxer(nil, 1)
	// Start near the 33-bit wrap boundary so we test both exact tick accumulation
	// AND 33-bit wraparound with interleaved video (30fps = 3000 ticks) and 48kHz AAC
	// (1024 samples = 1920 ticks @ 90kHz) packets.
	const wrapMask = (uint64(1) << 33) - 1
	startPTS := uint64(wrapMask - 90000) // ~1 second before 33-bit wrap
	baseMs := d.unwrapPTS(startPTS)

	const videoFrames = 3600 // 120 seconds @ 30fps (3000 ticks/frame)
	var lastVideoMs int64
	for i := 1; i <= videoFrames; i++ {
		vPTS := (startPTS + uint64(i)*3000) & wrapMask
		// Interleave an audio packet 1920 ticks (21.333ms) earlier to verify
		// alternating audio/video deltas do not introduce truncation drift.
		aPTS := (vPTS - 1920) & wrapMask
		_ = d.unwrapPTS(aPTS)
		lastVideoMs = d.unwrapPTS(vPTS)
	}
	gotDeltaMs := lastVideoMs - baseMs
	const wantDeltaMs = 120000 // exact 120,000 ms (old delta/90 drifted to 118,800 ms or worse!)
	if gotDeltaMs != wantDeltaMs {
		t.Fatalf("MPEGPS unwrapPTS drifted: got %dms, want exact %dms", gotDeltaMs, wantDeltaMs)
	}
}

func TestRealPlayNoRetryOnDialUnreachable(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{salted: true, sha256Mode: true})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var streamDials atomic.Int32
	var loggedIn atomic.Bool
	dialFn := func(ctx context.Context, addr string, useTLS bool) (net.Conn, error) {
		if loggedIn.Load() {
			streamDials.Add(1)
			return nil, errors.New("connection refused")
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}

	c, err := Dial(ctx, Options{
		Host:     "127.0.0.1",
		Port:     srv.port,
		Username: "admin",
		Password: "ABCDEF",
		DialFunc: dialFn,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	loggedIn.Store(true)

	_, err = c.OpenRealPlay(ctx, 1, 1)
	if !errors.Is(err, ErrDialUnreachable) {
		t.Fatalf("expected ErrDialUnreachable, got %v", err)
	}
	if n := streamDials.Load(); n != 1 {
		t.Fatalf("expected exactly 1 dial attempt on ErrDialUnreachable, got %d", n)
	}
}
