package dahua

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

func packDHAVTime(year, month, day, hour, min, sec int) uint32 {
	return uint32((year-2000)&0x3F)<<26 |
		uint32(month&0x0F)<<22 |
		uint32(day&0x1F)<<17 |
		uint32(hour&0x1F)<<12 |
		uint32(min&0x3F)<<6 |
		uint32(sec&0x3F)
}

func buildTestDHAVPacket(frameType, channel byte, seq uint32, packedTime uint32, ptsMs uint16, ext, payload []byte) []byte {
	frameLen := uint32(dhavStdHeaderLen + len(ext) + len(payload) + dhavFooterLen)
	pkt := make([]byte, frameLen)
	copy(pkt[0:4], dhavHeadMagic)
	pkt[4] = frameType
	pkt[5] = 0
	pkt[6] = channel
	pkt[7] = 0
	binary.LittleEndian.PutUint32(pkt[8:12], seq)
	binary.LittleEndian.PutUint32(pkt[12:16], frameLen)
	binary.LittleEndian.PutUint32(pkt[16:20], packedTime)
	binary.LittleEndian.PutUint16(pkt[20:22], ptsMs)
	pkt[22] = byte(len(ext))
	var sum byte
	for i := 0; i < 23; i++ {
		sum += pkt[i]
	}
	pkt[23] = sum
	copy(pkt[dhavStdHeaderLen:], ext)
	copy(pkt[dhavStdHeaderLen+len(ext):], payload)
	foot := pkt[frameLen-dhavFooterLen:]
	copy(foot[0:4], dhavTailMagic)
	binary.LittleEndian.PutUint32(foot[4:8], frameLen)
	return pkt
}

func TestDHAVDemuxerH264AndH265(t *testing.T) {
	t.Run("H264_I_and_P_sticky_meta", func(t *testing.T) {
		d := NewDHAVDemuxer()
		pt := packDHAVTime(2026, 12, 4, 15, 30, 45)
		wantEpoch := uint32(time.Date(2026, 12, 4, 15, 30, 45, 0, time.UTC).Unix())

		sps := []byte{0x67, 0x64, 0x00, 0x28, 0xAC, 0xD9}
		pps := []byte{0x68, 0xEE, 0x3C, 0x80}
		idr := []byte{0x65, 0x88, 0x84, 0x00, 0x11, 0x22}
		annexB := bytes.Join([][]byte{
			{0, 0, 0, 1}, sps,
			{0, 0, 0, 1}, pps,
			{0, 0, 1}, idr,
		}, nil)

		// 0x80 (1920x1080 -> 240*8, 135*8), 0x81 (H264=2, 25fps), 0x88 (8B watermark/ts)
		ext := []byte{
			0x80, 0x00, 240, 135,
			0x81, 0x00, 0x02, 25,
			0x88, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07,
		}
		iFrame := buildTestDHAVPacket(0xFD, 0, 100, pt, 1000, ext, annexB)
		pPayload := []byte{0, 0, 0, 1, 0x41, 0x9A, 0x01, 0x02}
		pFrame := buildTestDHAVPacket(0xFC, 0, 101, pt, 1040, nil, pPayload)

		frames, err := d.Feed(append(iFrame, pFrame...))
		if err != nil {
			t.Fatalf("Feed error: %v", err)
		}
		if len(frames) != 2 {
			t.Fatalf("got %d frames, want 2", len(frames))
		}

		f0 := frames[0]
		if f0.Kind != FrameVideo || f0.Codec != CodecH264 || !f0.IsKeyframe {
			t.Errorf("I-frame mismatch: kind=%v codec=%v key=%v", f0.Kind, f0.Codec, f0.IsKeyframe)
		}
		if f0.Width != 1920 || f0.Height != 1080 || f0.FPS != 25 {
			t.Errorf("dims/fps mismatch: %dx%d@%d", f0.Width, f0.Height, f0.FPS)
		}
		if f0.EpochSec != wantEpoch || f0.PTSMs != 1000 || f0.Sequence != 100 {
			t.Errorf("time/seq mismatch: epoch=%d (want %d) pts=%d seq=%d", f0.EpochSec, wantEpoch, f0.PTSMs, f0.Sequence)
		}
		if !bytes.Equal(f0.Payload, annexB) {
			t.Errorf("I-frame payload mutated")
		}
		gotSPS, gotPPS := ExtractH264Params(f0.Payload)
		if !bytes.Equal(gotSPS, sps) || !bytes.Equal(gotPPS, pps) {
			t.Errorf("ExtractH264Params mismatch: sps=%x pps=%x", gotSPS, gotPPS)
		}

		f1 := frames[1]
		if f1.Kind != FrameVideo || f1.Codec != CodecH264 || f1.IsKeyframe {
			t.Errorf("P-frame mismatch: kind=%v codec=%v key=%v", f1.Kind, f1.Codec, f1.IsKeyframe)
		}
		if f1.Width != 1920 || f1.Height != 1080 || f1.FPS != 25 {
			t.Errorf("P-frame did not inherit dims/fps: %dx%d@%d", f1.Width, f1.Height, f1.FPS)
		}
		if f1.TimestampMs-f0.TimestampMs != 40 {
			t.Errorf("timestamp delta = %d, want 40", f1.TimestampMs-f0.TimestampMs)
		}
		if !bytes.Equal(f1.Payload, pPayload) {
			t.Errorf("P-frame payload mismatch")
		}
	})

	t.Run("H265_4MP_0x82_overrides_0x80_and_B_frame", func(t *testing.T) {
		d := NewDHAVDemuxer()
		pt := packDHAVTime(2026, 12, 4, 16, 0, 0)

		vps := []byte{0x40, 0x01, 0x0C, 0x01, 0xFF, 0xFF} // (0x40>>1)&0x3F = 32
		sps := []byte{0x42, 0x01, 0x01, 0x01, 0x60, 0x80} // (0x42>>1)&0x3F = 33
		pps := []byte{0x44, 0x01, 0xC1, 0x73, 0xD1}       // (0x44>>1)&0x3F = 34
		idr := []byte{0x26, 0x01, 0xAF, 0x08, 0x11}       // (0x26>>1)&0x3F = 19 (IDR_W_RADL)
		annexB := bytes.Join([][]byte{
			{0, 0, 0, 1}, vps,
			{0, 0, 0, 1}, sps,
			{0, 0, 0, 1}, pps,
			{0, 0, 0, 1}, idr,
		}, nil)

		// Put 0x82 (2560x1440 exact) BEFORE 0x80 (capped 8-bit) to confirm 0x82 wins.
		ext := make([]byte, 0, 16)
		ext82 := make([]byte, 8)
		ext82[0] = 0x82
		binary.LittleEndian.PutUint16(ext82[4:6], 2560)
		binary.LittleEndian.PutUint16(ext82[6:8], 1440)
		ext = append(ext, ext82...)
		ext = append(ext, 0x80, 0x00, 64, 180)  // 512x1440 wrapped 8-bit must NOT override 0x82
		ext = append(ext, 0x81, 0x00, 0x0C, 20) // H.265 = 0x0C, 20 fps

		iFrame := buildTestDHAVPacket(0xFD, 3, 50, pt, 500, ext, annexB)
		bFrame := buildTestDHAVPacket(0xFE, 3, 51, pt, 550, nil, []byte{0, 0, 0, 1, 0x02, 0x01, 0xAA})

		frames, err := d.Feed(append(iFrame, bFrame...))
		if err != nil {
			t.Fatalf("Feed error: %v", err)
		}
		if len(frames) != 2 {
			t.Fatalf("got %d frames, want 2", len(frames))
		}
		if frames[0].Codec != CodecH265 || frames[0].Width != 2560 || frames[0].Height != 1440 || frames[0].FPS != 20 || frames[0].Channel != 3 {
			t.Errorf("H265 frame mismatch: %+v", frames[0])
		}
		gotVPS, gotSPS, gotPPS := ExtractH265Params(frames[0].Payload)
		if !bytes.Equal(gotVPS, vps) || !bytes.Equal(gotSPS, sps) || !bytes.Equal(gotPPS, pps) {
			t.Errorf("ExtractH265Params mismatch: vps=%x sps=%x pps=%x", gotVPS, gotSPS, gotPPS)
		}
		if frames[1].Kind != FrameVideo || frames[1].Codec != CodecH265 || frames[1].IsKeyframe {
			t.Errorf("B-frame mismatch: %+v", frames[1])
		}
	})
}

func TestDHAVDemuxerAudioCodecsAndSRBounds(t *testing.T) {
	cases := []struct {
		name  string
		ext   []byte
		codec CodecType
		sr    int
		ch    int
		bps   int
	}{
		{"G711U_0x0A", []byte{0x83, 1, 0x0A, 2}, CodecG711U, 8000, 1, 16},
		{"G711U_0x16", []byte{0x83, 1, 0x16, 4}, CodecG711U, 16000, 1, 16},
		{"G711A_0x0E", []byte{0x83, 1, 0x0E, 2}, CodecG711A, 8000, 1, 16},
		{"AAC_0x1A_48k_stereo", []byte{0x83, 2, 0x1A, 9}, CodecAAC, 48000, 2, 16},
		{"PCM8_0x07", []byte{0x83, 1, 0x07, 2}, CodecPCM, 8000, 1, 8},
		{"PCM16_0x15", []byte{0x83, 1, 0x15, 4}, CodecPCM, 16000, 1, 16},
		{"ExtAudio_0x8C_AAC_16k", []byte{0x8C, 0, 1, 0x1A, 4, 0, 0, 0}, CodecAAC, 16000, 1, 16},
		{"OutOfBounds_SR_14", []byte{0x83, 1, 0x0E, 14}, CodecG711A, 8000, 1, 16},
		{"OutOfBounds_SR_255", []byte{0x83, 0, 0x1A, 255}, CodecAAC, 8000, 1, 16},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDHAVDemuxer()
			raw := []byte{0xFF, 0xF1, 0x50, 0x40, 0x01, 0x7F, 0xFC, 0xDE, 0xAD}
			pkt := buildTestDHAVPacket(0xF0, 0, 1, packDHAVTime(2026, 12, 4, 12, 0, 0), 120, tc.ext, raw)
			frames, err := d.Feed(pkt)
			if err != nil {
				t.Fatalf("Feed error: %v", err)
			}
			if len(frames) != 1 {
				t.Fatalf("got %d frames, want 1", len(frames))
			}
			f := frames[0]
			if f.Kind != FrameAudio || f.IsKeyframe || f.Codec != tc.codec || f.SampleRate != tc.sr || f.Channels != tc.ch || f.BitsPerSample != tc.bps {
				t.Errorf("got kind=%v key=%v codec=%v sr=%d ch=%d bps=%d; want audio false %v %d %d %d",
					f.Kind, f.IsKeyframe, f.Codec, f.SampleRate, f.Channels, f.BitsPerSample, tc.codec, tc.sr, tc.ch, tc.bps)
			}
			if !bytes.Equal(f.Payload, raw) {
				t.Errorf("audio payload mismatch")
			}
		})
	}
}

func TestDHAVDemuxerJunkResyncAndUnknownExtTags(t *testing.T) {
	d := NewDHAVDemuxer()
	pt := packDHAVTime(2026, 12, 4, 12, 0, 0)

	// 1. Random junk prefix + fake "DHAV" with invalid checksum.
	var stream []byte
	stream = append(stream, 0xAA, 0xBB, 0xCC, 'D', 'H', 'A', 'V', 0xFF, 0x00, 0x01, 0x02)

	// 2. Fake DHAV with valid header checksum but corrupted footer.
	badFooter := buildTestDHAVPacket(0xFD, 0, 1, pt, 10, nil, []byte{1, 2, 3, 4})
	badFooter[len(badFooter)-5] = 'X' // break "dhav"
	stream = append(stream, badFooter...)

	// 3. Valid video frame with unknown ext tags (< 0xB5 4B, 0xB0 variable 6B, >= 0xB6 variable 5B)
	// placed BEFORE 0x80 and 0x81 to verify ext walker stays aligned.
	ext := []byte{
		0x86, 0x11, 0x22, 0x33, // unknown < 0xB5 -> 4 bytes
		0xB0, 0x06, 0xAA, 0xBB, 0xCC, 0xDD, // variable 0xB0 -> 6 bytes
		0xC1, 0x05, 0x01, 0x02, 0x03, // unknown >= 0xB6 -> 5 bytes
		0x80, 0x00, 80, 45, // 640x360
		0x81, 0x00, 0x02, 15, // H.264, 15fps
	}
	vPayload := []byte{0, 0, 0, 1, 0x65, 0x01, 0x02}
	stream = append(stream, buildTestDHAVPacket(0xFD, 1, 10, pt, 200, ext, vPayload)...)

	// 4. Data/aux frame 0xF1 (must be skipped gracefully).
	stream = append(stream, buildTestDHAVPacket(0xF1, 1, 11, pt, 220, nil, []byte("smart-ivs-meta"))...)

	// 5. Valid audio frame.
	aPayload := []byte{0xD5, 0xD5, 0xD5, 0xD5}
	stream = append(stream, buildTestDHAVPacket(0xF0, 1, 12, pt, 240, []byte{0x83, 1, 0x0E, 2}, aPayload)...)

	frames, err := d.Feed(stream)
	if err != nil {
		t.Fatalf("Feed error: %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("got %d frames, want 2", len(frames))
	}
	if frames[0].Kind != FrameVideo || frames[0].Codec != CodecH264 || frames[0].Width != 640 || frames[0].Height != 360 || frames[0].FPS != 15 {
		t.Errorf("video frame after unknown ext tags mismatch: %+v", frames[0])
	}
	if frames[1].Kind != FrameAudio || frames[1].Codec != CodecG711A || !bytes.Equal(frames[1].Payload, aPayload) {
		t.Errorf("audio frame mismatch: %+v", frames[1])
	}
	if d.ResyncBytes() == 0 {
		t.Errorf("expected ResyncBytes > 0")
	}
	if d.SkippedDataFrames() != 1 {
		t.Errorf("got SkippedDataFrames=%d, want 1", d.SkippedDataFrames())
	}
}

func TestDHAVDemuxerSplitTCPChunks(t *testing.T) {
	pt := packDHAVTime(2026, 12, 4, 18, 0, 0)
	p1 := buildTestDHAVPacket(0xFD, 0, 1, pt, 100, []byte{0x80, 0, 160, 90, 0x81, 0, 0x0C, 25}, []byte{0, 0, 0, 1, 0x26, 0x01, 0xAA, 0xBB})
	p2 := buildTestDHAVPacket(0xF0, 0, 2, pt, 120, []byte{0x83, 1, 0x1A, 4}, []byte{0xFF, 0xF1, 0x50, 0x40, 0x00, 0x1F, 0xFC})
	p3 := buildTestDHAVPacket(0xFC, 0, 3, pt, 140, nil, []byte{0, 0, 0, 1, 0x02, 0x01, 0xCC})
	all := append(append(p1, p2...), p3...)

	for _, chunkSize := range []int{1, 3, 7, 19, 64} {
		d := NewDHAVDemuxer()
		var got []MediaFrame
		for off := 0; off < len(all); off += chunkSize {
			end := off + chunkSize
			if end > len(all) {
				end = len(all)
			}
			f, err := d.Feed(all[off:end])
			if err != nil {
				t.Fatalf("chunkSize=%d off=%d err=%v", chunkSize, off, err)
			}
			got = append(got, f...)
		}
		if len(got) != 3 {
			t.Fatalf("chunkSize=%d got %d frames, want 3", chunkSize, len(got))
		}
		if got[0].Codec != CodecH265 || got[1].Codec != CodecAAC || got[2].Codec != CodecH265 {
			t.Errorf("chunkSize=%d codecs=%v/%v/%v", chunkSize, got[0].Codec, got[1].Codec, got[2].Codec)
		}
		if got[2].Width != 1280 || got[2].Height != 720 {
			t.Errorf("chunkSize=%d P-frame dims=%dx%d", chunkSize, got[2].Width, got[2].Height)
		}
	}
}

func TestDHAVDemuxerEncrypted0xB5(t *testing.T) {
	d := NewDHAVDemuxer()
	pt := packDHAVTime(2026, 12, 4, 18, 0, 0)

	// GDPR 0xB5 tag (length 8, mode 1) before video tags.
	ext := []byte{
		0xB5, 0x08, 0x01, 0x00, 0x11, 0x22, 0x33, 0x44,
		0x81, 0x00, 0x0C, 25,
	}
	pkt := buildTestDHAVPacket(0xFD, 0, 1, pt, 100, ext, []byte{0xDE, 0xAD, 0xBE, 0xEF})
	frames, err := d.Feed(pkt)
	if !errors.Is(err, ErrEncryptedStream) {
		t.Fatalf("got err=%v, want ErrEncryptedStream", err)
	}
	if len(frames) != 0 {
		t.Errorf("encrypted frame must not be emitted; got %d frames", len(frames))
	}
}

func TestDHAVTimestampUnwrap(t *testing.T) {
	t.Run("uint16_wraparound", func(t *testing.T) {
		d := NewDHAVDemuxer()
		pt := packDHAVTime(2026, 12, 4, 18, 0, 10)
		ptsList := []uint16{65500, 65530, 24, 64}
		var out []int64
		for i, ms := range ptsList {
			pkt := buildTestDHAVPacket(0xFC, 0, uint32(i+1), pt, ms, nil, []byte{0, 0, 0, 1, 0x41})
			frames, err := d.Feed(pkt)
			if err != nil || len(frames) != 1 {
				t.Fatalf("step %d: len=%d err=%v", i, len(frames), err)
			}
			out = append(out, frames[0].TimestampMs)
		}
		if out[1]-out[0] != 30 || out[2]-out[1] != 30 || out[3]-out[2] != 40 {
			t.Errorf("unexpected unwrapped deltas: %v", out)
		}
	})

	t.Run("ms_within_second_wrap", func(t *testing.T) {
		d := NewDHAVDemuxer()
		pt1 := packDHAVTime(2026, 12, 4, 18, 0, 10)
		pt2 := packDHAVTime(2026, 12, 4, 18, 0, 11)
		f1, _ := d.Feed(buildTestDHAVPacket(0xFC, 0, 1, pt1, 960, nil, []byte{0, 0, 0, 1, 0x41}))
		f2, _ := d.Feed(buildTestDHAVPacket(0xFC, 0, 2, pt2, 0, nil, []byte{0, 0, 0, 1, 0x41}))
		if f2[0].TimestampMs-f1[0].TimestampMs != 40 {
			t.Errorf("ms-within-second wrap delta = %d, want 40", f2[0].TimestampMs-f1[0].TimestampMs)
		}
		// Symmetric reverse A/V jitter across a second tick in 0..999 ms mode.
		f3, _ := d.Feed(buildTestDHAVPacket(0xF0, 0, 3, pt1, 980, nil, []byte{0xD5, 0xD5}))
		if f3[0].TimestampMs-f2[0].TimestampMs != -20 {
			t.Errorf("ms-within-second reverse jitter delta = %d, want -20", f3[0].TimestampMs-f2[0].TimestampMs)
		}
	})

	t.Run("interleaved_av_jitter_under_1000_no_phantom_jump", func(t *testing.T) {
		// Case 1: 16-bit counter wrapped through 0..999 after previously seeing >= 1000.
		d := NewDHAVDemuxer()
		pt0 := packDHAVTime(2026, 12, 4, 18, 0, 9)
		pt1 := packDHAVTime(2026, 12, 4, 18, 0, 10)
		pt2 := packDHAVTime(2026, 12, 4, 18, 0, 11)
		_, _ = d.Feed(buildTestDHAVPacket(0xFC, 0, 1, pt0, 65400, nil, []byte{0, 0, 0, 1, 0x41}))
		v1, _ := d.Feed(buildTestDHAVPacket(0xFC, 0, 2, pt1, 200, nil, []byte{0, 0, 0, 1, 0x41}))
		a1, _ := d.Feed(buildTestDHAVPacket(0xF0, 0, 3, pt2, 180, nil, []byte{0xD5, 0xD5}))
		if delta := a1[0].TimestampMs - v1[0].TimestampMs; delta != -20 {
			t.Errorf("wrapped 16-bit counter A/V jitter delta = %d, want -20 (phantom +1000ms jump!)", delta)
		}

		// Case 2: Cold start under 1000 before >= 1000 has ever been observed.
		d2 := NewDHAVDemuxer()
		v2, _ := d2.Feed(buildTestDHAVPacket(0xFC, 0, 1, pt1, 200, nil, []byte{0, 0, 0, 1, 0x41}))
		a2, _ := d2.Feed(buildTestDHAVPacket(0xF0, 0, 2, pt2, 180, nil, []byte{0xD5, 0xD5}))
		if delta := a2[0].TimestampMs - v2[0].TimestampMs; delta != -20 {
			t.Errorf("cold-start low-pts A/V jitter delta = %d, want -20", delta)
		}
	})

	t.Run("multi_file_sd_pts_reset_monotonic", func(t *testing.T) {
		// Simulate Imou/Dahua SD-card file boundary where file #1 ends at ptsMs=20000
		// and file #2 resets ptsMs back to 0 at same second (epDelta=0) or +1s, and
		// another boundary resets from ptsMs=45000 -> 0 (which raw int16 would misread as +20536ms!).
		d := NewDHAVDemuxer()
		pt1 := packDHAVTime(2026, 12, 5, 18, 2, 0)
		pt2 := packDHAVTime(2026, 12, 5, 18, 2, 1)
		pt3 := packDHAVTime(2026, 12, 5, 18, 4, 0)
		pt4 := packDHAVTime(2026, 12, 5, 18, 4, 1)

		ext25 := []byte{0x81, 0x00, 0x0C, 25}
		f0, _ := d.Feed(buildTestDHAVPacket(0xFD, 0, 1, pt1, 20000, ext25, []byte{0, 0, 0, 1, 0x26, 0x01}))
		// File #2 resets ptsMs to 0 at same epoch second -> must step +40ms, NOT -20000ms!
		f1, _ := d.Feed(buildTestDHAVPacket(0xFD, 0, 2, pt1, 0, ext25, []byte{0, 0, 0, 1, 0x26, 0x01}))
		if delta := f1[0].TimestampMs - f0[0].TimestampMs; delta != 40 {
			t.Fatalf("same-second PTS reset delta = %d, want 40", delta)
		}
		// Normal continuation inside file #2.
		f2, _ := d.Feed(buildTestDHAVPacket(0xFC, 0, 3, pt1, 40, nil, []byte{0, 0, 0, 1, 0x02, 0x01}))
		if delta := f2[0].TimestampMs - f1[0].TimestampMs; delta != 40 {
			t.Fatalf("post-reset normal delta = %d, want 40", delta)
		}
		// Advance to ptsMs=45000, then file #3 resets ptsMs to 0 at +1s -> must step +1000ms, NOT +20536ms!
		d2 := NewDHAVDemuxer()
		g0, _ := d2.Feed(buildTestDHAVPacket(0xFD, 0, 1, pt3, 45000, ext25, []byte{0, 0, 0, 1, 0x26, 0x01}))
		g1, _ := d2.Feed(buildTestDHAVPacket(0xFD, 0, 2, pt4, 0, ext25, []byte{0, 0, 0, 1, 0x26, 0x01}))
		if delta := g1[0].TimestampMs - g0[0].TimestampMs; delta != 1000 {
			t.Fatalf("45000->0 +1s reset delta = %d, want 1000 (not +20536!)", delta)
		}
		// Backward clock jump across file boundary -> monotonic +40ms, never negative.
		g2, _ := d2.Feed(buildTestDHAVPacket(0xFD, 0, 3, pt2, 100, ext25, []byte{0, 0, 0, 1, 0x26, 0x01}))
		if delta := g2[0].TimestampMs - g1[0].TimestampMs; delta != 40 {
			t.Fatalf("backward clock jump delta = %d, want 40", delta)
		}
	})
}

func TestSplitAnnexBNALUsCopiesParamSets(t *testing.T) {
	src := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xE0, 0x1F, 0x00, // trailing Annex-B zero padding before 4B SC
		0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80,
		0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	}
	nalus := SplitAnnexBNALUs(src)
	if len(nalus) != 3 {
		t.Fatalf("got %d nalus, want 3", len(nalus))
	}
	if !bytes.Equal(nalus[0], []byte{0x67, 0x42, 0xE0, 0x1F}) {
		t.Errorf("trailing Annex-B zero padding before 4B start code not stripped: %x", nalus[0])
	}
	sps, pps := ExtractH264Params(src)
	// Mutate src to prove extracted param sets do not alias src.
	for i := range src {
		src[i] = 0xFF
	}
	if !bytes.Equal(sps, []byte{0x67, 0x42, 0xE0, 0x1F}) {
		t.Errorf("SPS aliased source buffer: %x", sps)
	}
	if !bytes.Equal(pps, []byte{0x68, 0xCE, 0x3C, 0x80}) {
		t.Errorf("PPS aliased source buffer: %x", pps)
	}
}

// TestDHAVDemuxerRecycledClusterStaleEpochFilter reproduces the Wave 4B Node #1
// (77.88.200.14 Dahua NVR) DHFS recycled-cluster bug where hourly .dav boundaries
// emit ~5s of overwritten 18-day-old frames (2026-11-18) before the real hour's
// frames (2026-12-06), previously exploding unwrapTimestamp by +1.56 billion ms.
func TestDHAVDemuxerRecycledClusterStaleEpochFilter(t *testing.T) {
	extH264Bad := []byte{0x80, 0x00, 80, 60, 0x81, 0x00, 0x02, 25} // 640x480 H.264
	extH265Good := []byte{0x80, 0x00, 240, 135, 0x81, 0x00, 0x0C, 25}
	h264IDR := []byte{0, 0, 0, 1, 0x65, 0x88}
	h265IDR := []byte{0, 0, 0, 1, 0x26, 0x01}
	h265P := []byte{0, 0, 0, 1, 0x02, 0x01}

	t.Run("wall_clock_epoch_ignores_local_tz_offset", func(t *testing.T) {
		want := decodeDHAVPackedTime(packDHAVTime(2026, 12, 6, 7, 0, 0))
		vn := time.Date(2026, 12, 6, 7, 0, 0, 0, time.FixedZone("ICT", 7*3600))
		au := time.Date(2026, 12, 6, 7, 0, 0, 0, time.FixedZone("AEDT", 11*3600))
		if got := WallClockEpochSec(vn); got != want {
			t.Fatalf("VN WallClockEpochSec = %d, want %d", got, want)
		}
		if got := WallClockEpochSec(au); got != want {
			t.Fatalf("AU WallClockEpochSec = %d, want %d", got, want)
		}
	})

	t.Run("leading_stale_cluster_07_00_00", func(t *testing.T) {
		d := NewDHAVDemuxer()
		start := time.Date(2026, 12, 6, 7, 0, 0, 0, time.FixedZone("ICT", 7*3600))
		end := start.Add(5 * time.Minute)
		d.SetEpochWindow(WallClockEpochSec(start)-12*3600, WallClockEpochSec(end)+12*3600)

		var raw bytes.Buffer
		// 50 stale recycled DHFS frames from 18 days ago (wrong codec/res!).
		for i := 0; i < 50; i++ {
			ft := byte(0xFC)
			var ext []byte
			if i%25 == 0 {
				ft = 0xFD
				ext = extH264Bad
			}
			pt := packDHAVTime(2026, 11, 18, 5, 19, 18+i/25)
			raw.Write(buildTestDHAVPacket(ft, 0, uint32(i), pt, uint16(20410+i*40), ext, h264IDR))
		}
		// 50 real frames starting at 2026-12-06 06:59:58 (ms16=65242 wrapping cleanly).
		for i := 0; i < 50; i++ {
			ft := byte(0xFC)
			var ext []byte
			payload := h265P
			if i%25 == 0 {
				ft = 0xFD
				ext = extH265Good
				payload = h265IDR
			}
			sec := 58 + i/25
			min, hr := 59, 6
			if sec >= 60 {
				sec -= 60
				min = 0
				hr = 7
			}
			pt := packDHAVTime(2026, 12, 6, hr, min, sec)
			raw.Write(buildTestDHAVPacket(ft, 0, uint32(100+i), pt, uint16(65242+i*40), ext, payload))
		}

		frames, err := d.Feed(raw.Bytes())
		if err != nil {
			t.Fatalf("Feed error: %v", err)
		}
		if d.SkippedStaleFrames() != 50 {
			t.Fatalf("SkippedStaleFrames = %d, want 50", d.SkippedStaleFrames())
		}
		if len(frames) != 50 {
			t.Fatalf("emitted %d frames, want 50 real frames only", len(frames))
		}
		if frames[0].Codec != CodecH265 || frames[0].Width != 1920 || frames[0].Height != 1080 {
			t.Fatalf("stale cluster polluted metadata: codec=%v %dx%d", frames[0].Codec, frames[0].Width, frames[0].Height)
		}
		span := frames[len(frames)-1].TimestampMs - frames[0].TimestampMs
		if span != 49*40 {
			t.Fatalf("real frames timestamp span = %dms, want %dms", span, 49*40)
		}
	})

	t.Run("mid_clip_hour_boundary_06_59_50", func(t *testing.T) {
		d := NewDHAVDemuxer()
		start := time.Date(2026, 12, 6, 6, 59, 50, 0, time.FixedZone("ICT", 7*3600))
		end := start.Add(5 * time.Minute)
		d.SetEpochWindow(WallClockEpochSec(start)-12*3600, WallClockEpochSec(end)+12*3600)

		var raw bytes.Buffer
		// 25 real frames at 06:59:57..58.
		for i := 0; i < 25; i++ {
			ft := byte(0xFC)
			var ext []byte
			payload := h265P
			if i == 0 {
				ft = 0xFD
				ext = extH265Good
				payload = h265IDR
			}
			pt := packDHAVTime(2026, 12, 6, 6, 59, 57+i/25)
			raw.Write(buildTestDHAVPacket(ft, 0, uint32(i), pt, uint16(64242+i*40), ext, payload))
		}
		// 50 mid-clip recycled DHFS frames from 2026-11-18 (incl. one with 0xB5 encrypted tag).
		for i := 0; i < 50; i++ {
			var ext []byte
			if i == 0 {
				ext = []byte{0xB5, 0x08, 0x01, 0x00, 1, 2, 3, 4}
			}
			pt := packDHAVTime(2026, 11, 18, 5, 19, 18+i/25)
			raw.Write(buildTestDHAVPacket(0xFD, 0, uint32(100+i), pt, uint16(20410+i*40), ext, h264IDR))
		}
		// 25 real frames resuming at 06:59:58..59.
		for i := 0; i < 25; i++ {
			ft := byte(0xFC)
			var ext []byte
			payload := h265P
			if i == 0 {
				ft = 0xFD
				ext = extH265Good
				payload = h265IDR
			}
			pt := packDHAVTime(2026, 12, 6, 6, 59, 58+i/25)
			raw.Write(buildTestDHAVPacket(ft, 0, uint32(200+i), pt, uint16(65242+i*40), ext, payload))
		}

		frames, err := d.Feed(raw.Bytes())
		if err != nil {
			t.Fatalf("Feed error (stale 0xB5 must be ignored): %v", err)
		}
		if d.SkippedStaleFrames() != 50 {
			t.Fatalf("SkippedStaleFrames = %d, want 50", d.SkippedStaleFrames())
		}
		if len(frames) != 50 {
			t.Fatalf("emitted %d frames, want 50 real frames", len(frames))
		}
		for i := 1; i < len(frames); i++ {
			delta := frames[i].TimestampMs - frames[i-1].TimestampMs
			if delta < 0 || delta > 1000 {
				t.Fatalf("frame %d discontinuous delta=%dms (prev=%d cur=%d)", i, delta, frames[i-1].TimestampMs, frames[i].TimestampMs)
			}
		}
	})

	t.Run("unwindowed_absurd_forward_jump_clamped", func(t *testing.T) {
		d := NewDHAVDemuxer()
		ptOld := packDHAVTime(2026, 11, 18, 5, 19, 23)
		ptNew := packDHAVTime(2026, 12, 6, 6, 59, 58)
		f1, _ := d.Feed(buildTestDHAVPacket(0xFD, 0, 1, ptOld, 24890, extH265Good, h265IDR))
		f2, _ := d.Feed(buildTestDHAVPacket(0xFD, 0, 2, ptNew, 65242, extH265Good, h265IDR))
		if delta := f2[0].TimestampMs - f1[0].TimestampMs; delta != 40 {
			t.Fatalf("unwindowed +18d jump delta = %dms, want 40ms (not +1.56B ms!)", delta)
		}
	})
}
