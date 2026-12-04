package hik8000

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

func wrapHikRTPPacket(pt byte, marker bool, seq uint16, ts uint32, extProfile uint16, extData []byte, payload []byte, padBytes byte) []byte {
	var b0 byte = 0x80 // V=2
	if padBytes > 0 {
		b0 |= 0x20
	}
	if len(extData) > 0 {
		b0 |= 0x10
	}
	b1 := pt & 0x7F
	if marker {
		b1 |= 0x80
	}

	rtpLen := 12 + len(payload) + int(padBytes)
	if len(extData) > 0 {
		rtpLen += 4 + len(extData)
	}
	totalLen := 4 + rtpLen
	out := make([]byte, totalLen)
	out[0] = '$'
	out[1] = 0x00
	binary.LittleEndian.PutUint16(out[2:4], uint16(totalLen))

	rtp := out[4:]
	rtp[0] = b0
	rtp[1] = b1
	binary.BigEndian.PutUint16(rtp[2:4], seq)
	binary.BigEndian.PutUint32(rtp[4:8], ts)
	binary.BigEndian.PutUint32(rtp[8:12], 0x55667788)

	off := 12
	if len(extData) > 0 {
		binary.BigEndian.PutUint16(rtp[off:off+2], extProfile)
		binary.BigEndian.PutUint16(rtp[off+2:off+4], uint16(len(extData)/4))
		off += 4
		copy(rtp[off:], extData)
		off += len(extData)
	}
	copy(rtp[off:], payload)
	if padBytes > 0 {
		rtp[len(rtp)-1] = padBytes
	}
	return out
}

func TestHikRTPDemuxerH265EZVIZQuirkAndAAC(t *testing.T) {
	// Real libx265 VPS, SPS (320x180 conformance-cropped Main profile), and PPS.
	vps, _ := hex.DecodeString("40010c01ffff01600000030090000003000003003c959809")
	sps, _ := hex.DecodeString("42010101600000030090000003000003003ca00a080b9f7964a924caf0168080000003008000000c84")
	pps, _ := hex.DecodeString("4401c172b46240")

	// IDR payload (type 19 -> hdr0=0x26, hdr1=0x01) split across 3 RFC 7798 FU packets,
	// reproducing EZVIZ CS-H6c's live firmware quirk where middle/end FU packets place
	// raw 0x26 (nalHdr0) instead of 0x13 (nalType) in the FU header byte!
	idrBody := make([]byte, 90)
	for i := range idrBody {
		idrBody[i] = byte(0xA0 + i)
	}
	fu1 := append([]byte{0x62, 0x01, 0x93}, idrBody[:30]...)   // S=1, E=0, type=19
	fu2 := append([]byte{0x62, 0x01, 0x26}, idrBody[30:60]...) // EZVIZ quirk middle byte 0x26
	fu3 := append([]byte{0x62, 0x01, 0x66}, idrBody[60:]...)   // E=1 (0x40 | 0x26)

	// RFC 3640 AAC-HBR audio packet: AU-headers-length=16 bits (0x0010), 1 AU of 24 bytes (24<<3 = 0x00C0).
	rawAAC := make([]byte, 24)
	for i := range rawAAC {
		rawAAC[i] = byte(0x50 + i)
	}
	aacRTP := append([]byte{0x00, 0x10, 0x00, 0xC0}, rawAAC...)

	hdr, err := ParseIMKHHeader(buildIMKH(5, 0x2001, 16000))
	if err != nil {
		t.Fatal(err)
	}
	hdr.SysFormat = 4
	d := NewHikRTPDemuxer(&hdr, 1)

	var stream []byte
	stream = append(stream, 0xAA, 0xBB, 0xCC) // resync junk
	// PT 0x70 private metadata packet (must be skipped cleanly).
	stream = append(stream, wrapHikRTPPacket(0x70, true, 1, 90000, 0x1005, make([]byte, 12), nil, 0)...)
	// VPS, SPS, PPS (with 1-byte RTP padding like live EZVIZ H6c!), and 3-part FU IDR.
	stream = append(stream, wrapHikRTPPacket(0x60, false, 2, 90000, 0, nil, vps, 0)...)
	stream = append(stream, wrapHikRTPPacket(0x60, false, 3, 90000, 0, nil, sps, 0)...)
	stream = append(stream, wrapHikRTPPacket(0x60, false, 4, 90000, 0, nil, pps, 1)...)
	stream = append(stream, wrapHikRTPPacket(0x60, false, 5, 90000, 0, nil, fu1, 0)...)
	stream = append(stream, wrapHikRTPPacket(0x60, false, 6, 90000, 0, nil, fu2, 0)...)
	stream = append(stream, wrapHikRTPPacket(0x60, true, 7, 90000, 0, nil, fu3, 0)...)
	// AAC audio packet.
	stream = append(stream, wrapHikRTPPacket(0x68, true, 8, 16000, 0, nil, aacRTP, 0)...)

	// Feed 13 bytes at a time to stress streaming framing reassembly.
	var got []dahua.MediaFrame
	for off := 0; off < len(stream); off += 13 {
		end := off + 13
		if end > len(stream) {
			end = len(stream)
		}
		frames, ferr := d.Feed(stream[off:end])
		if ferr != nil {
			t.Fatalf("Feed at %d: %v", off, ferr)
		}
		got = append(got, frames...)
	}

	if d.ResyncBytes() != 3 {
		t.Fatalf("expected 3 resync bytes, got %d", d.ResyncBytes())
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 frames (video + audio), got %d", len(got))
	}

	vf := got[0]
	if vf.Kind != dahua.FrameVideo || vf.Codec != dahua.CodecH265 || !vf.IsKeyframe {
		t.Fatalf("unexpected video frame: %+v", vf)
	}
	if vf.Width != 320 || vf.Height != 180 {
		t.Fatalf("expected 320x180 from H.265 SPS, got %dx%d", vf.Width, vf.Height)
	}
	gotVPS, gotSPS, gotPPS := dahua.ExtractH265Params(vf.Payload)
	if !bytes.Equal(gotVPS, vps) || !bytes.Equal(gotSPS, sps) || !bytes.Equal(gotPPS, pps) {
		t.Fatalf("VPS/SPS/PPS mismatch: vps=%d sps=%d pps=%d", len(gotVPS), len(gotSPS), len(gotPPS))
	}
	// Verify reconstructed IDR NALU inside Annex-B payload.
	wantIDR := append([]byte{0x26, 0x01}, idrBody...)
	foundIDR := false
	for _, nalu := range dahua.SplitAnnexBNALUs(vf.Payload) {
		if bytes.Equal(nalu, wantIDR) {
			foundIDR = true
		}
	}
	if !foundIDR {
		t.Fatal("reconstructed HEVC IDR NALU mismatch (EZVIZ middle-FU quirk)")
	}

	af := got[1]
	if af.Kind != dahua.FrameAudio || af.Codec != dahua.CodecAAC || af.SampleRate != 16000 || af.Channels != 1 {
		t.Fatalf("unexpected audio frame: %+v", af)
	}
	if len(af.Payload) != 7+len(rawAAC) || af.Payload[0] != 0xFF || (af.Payload[1]&0xF0) != 0xF0 || !bytes.Equal(af.Payload[7:], rawAAC) {
		t.Fatalf("ADTS-wrapped AAC mismatch: len=%d head=%x", len(af.Payload), af.Payload[:min(10, len(af.Payload))])
	}
}

func TestHikRTPDemuxerEncryptedExtension0x4000(t *testing.T) {
	key := DeriveStreamKey("ABCDEF", StreamKeyRawZeroPad)
	hdr, _ := ParseIMKHHeader(buildIMKH(5, 0x2001, 16000))
	hdr.SysFormat = 4

	// Build a clear H.265 IDR NALU, then encrypt nal[2:] with 10-round AES.
	clearIDR := make([]byte, 2+32)
	clearIDR[0], clearIDR[1] = 0x26, 0x01
	for i := 2; i < len(clearIDR); i++ {
		clearIDR[i] = byte(0x11 + i)
	}
	encIDR := append([]byte(nil), clearIDR...)
	hikAESEncryptInPlace(encIDR[2:], key, 10)

	// Hikvision RTP extension 0x4000: ext[0]=0x80, ext[5]=0x20 -> encMode=2 (10R AES).
	ext := []byte{0x80, 0x00, 0x00, 0x00, 0x00, 0x20, 0x00, 0x00}
	pkt := wrapHikRTPPacket(0x60, true, 1, 90000, 0x4000, ext, encIDR, 0)

	dNoKey := NewHikRTPDemuxer(&hdr, 1)
	if _, err := dNoKey.Feed(pkt); !errors.Is(err, ErrEncryptedStream) {
		t.Fatalf("expected ErrEncryptedStream without key, got %v", err)
	}
	if dNoKey.LastEncryptMode() != 2 {
		t.Fatalf("expected encryptMode=2, got %d", dNoKey.LastEncryptMode())
	}

	dKey := NewHikRTPDemuxer(&hdr, 1)
	dKey.SetStreamKey(key)
	frames, err := dKey.Feed(pkt)
	if err != nil || len(frames) != 1 {
		t.Fatalf("expected 1 decrypted frame, got len=%d err=%v", len(frames), err)
	}
	wantAnnexB := append([]byte{0, 0, 0, 1}, clearIDR...)
	if !bytes.Equal(frames[0].Payload, wantAnnexB) {
		t.Fatalf("decrypted Hik-RTP H.265 frame mismatch")
	}
}

func TestRealPlaySubStreamFallbackTo0x130000And16Byte(t *testing.T) {
	// Simulate an older Hikvision NVR that rejects 0x30000(stream=1) with status=13
	// AND rejects 12-byte 0x130000 with EOF, accepting only 16-byte 0x130000!
	var sawAttempts atomic.Int32
	srv := startMockHikServer(t, mockHikConfig{salted: true, sha256Mode: true})
	srv.realPlayFn = func(conn net.Conn, cmd uint32, ch int) {
		n := sawAttempts.Add(1)
		srv.mu.Lock()
		pLen := len(srv.lastPayload)
		srv.mu.Unlock()

		if cmd == CmdRealPlayMain {
			_ = writeMockResp(conn, 0, 13, 0, nil, nil) // NOSUPPORT
			return
		}
		if cmd == CmdRealPlaySub && pLen == 12 {
			// Simulate legacy NVR closing on 12B payload.
			return
		}
		if cmd == CmdRealPlaySub && pLen == 16 && n >= 3 {
			reply := make([]byte, 48)
			binary.BigEndian.PutUint32(reply[0:4], imkhHeaderSize)
			copy(reply[4:44], buildIMKH(1, 0x7110, 8000)) // MPEG-PS H.264 + G.711A
			_ = writeMockResp(conn, 0, 1, 0, nil, reply)
			// Emit 1 PS H.264 keyframe + trailing pack.
			sps := []byte{0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x47, 0xFE, 0x6A, 0x02, 0x02, 0x02, 0x80, 0x00, 0x00, 0x03, 0x00, 0x80, 0x00}
			au := append([]byte{0, 0, 0, 1}, sps...)
			au = append(au, 0, 0, 0, 1, 0x68, 0xCE, 0x3C, 0x80, 0, 0, 0, 1, 0x65, 0x88, 0x84)
			var ps []byte
			ps = append(ps, buildPSPackHeader()...)
			ps = append(ps, buildPSPSM(0x1B, 0x90)...)
			ps = append(ps, buildPSPES(0xE0, 0, true, 90000, au)...)
			ps = append(ps, buildPSPackHeader()...)
			_, _ = conn.Write(ps)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := OpenRealPlay(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: "ABCDEF"}, 1, 1)
	if err != nil {
		t.Fatalf("OpenRealPlay fallback failed: %v", err)
	}
	defer func() { _ = sess.Close() }()

	f, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if f.Kind != dahua.FrameVideo || f.Codec != dahua.CodecH264 || !f.IsKeyframe {
		t.Fatalf("unexpected fallback frame: %+v", f)
	}
	if sawAttempts.Load() != 3 {
		t.Fatalf("expected 3 negotiation attempts (0x30000 -> 0x130000/12B -> 0x130000/16B), got %d", sawAttempts.Load())
	}
}

func TestHikRTPUnwrapTimestampZeroCumulativeDrift(t *testing.T) {
	d := NewHikRTPDemuxer(nil, 1)

	// 1. Video: 3,600 frames @ 30fps (3000 ticks @ 90kHz) crossing 32-bit wrap -> exact 120,000ms.
	vStart := uint32(0xFFFF0000)
	if ms := d.unwrapVideoTS(vStart); ms != 0 {
		t.Fatalf("initial video ts=%d, want 0", ms)
	}
	var vEnd int64
	for i := 1; i <= 3600; i++ {
		vEnd = d.unwrapVideoTS(vStart + uint32(i)*3000)
	}
	if vEnd != 120000 {
		t.Fatalf("video RTP unwrap drifted: got %dms, want exact 120000ms", vEnd)
	}

	// 2. Audio @ 48 kHz: 4,000 AAC-LC frames (1024 samples each) crossing 32-bit wrap -> 85,333ms.
	aStart := uint32(0xFFFFF000)
	if ms := d.unwrapAudioTS(aStart, 48000); ms != 0 {
		t.Fatalf("initial audio ts=%d, want 0", ms)
	}
	var aEnd int64
	for i := 1; i <= 4000; i++ {
		aEnd = d.unwrapAudioTS(aStart+uint32(i)*1024, 48000)
	}
	want48k := int64(4000*1024*1000) / 48000 // 85333 ms (old per-packet truncation lost >1333ms!)
	if aEnd != want48k {
		t.Fatalf("audio 48kHz RTP unwrap drifted: got %dms, want exact %dms", aEnd, want48k)
	}

	// 3. Audio @ 44.1 kHz: 4,000 AAC-LC frames (1024 samples each) -> 92,879ms.
	d44 := NewHikRTPDemuxer(nil, 1)
	_ = d44.unwrapAudioTS(100, 44100)
	var a44End int64
	for i := 1; i <= 4000; i++ {
		a44End = d44.unwrapAudioTS(100+uint32(i)*1024, 44100)
	}
	want44k := int64(4000*1024*1000) / 44100 // 92879 ms
	if a44End != want44k {
		t.Fatalf("audio 44.1kHz RTP unwrap drifted: got %dms, want exact %dms", a44End, want44k)
	}
}
