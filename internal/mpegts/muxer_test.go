package mpegts

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func decodePTS33(b []byte) uint64 {
	return (uint64(b[0]&0x0E) << 29) |
		(uint64(b[1]) << 22) |
		(uint64(b[2]&0xFE) << 14) |
		(uint64(b[3]) << 7) |
		(uint64(b[4]&0xFE) >> 1)
}

func decodePCRBase(b []byte) uint64 {
	return (uint64(b[0]) << 25) |
		(uint64(b[1]) << 17) |
		(uint64(b[2]) << 9) |
		(uint64(b[3]) << 1) |
		(uint64(b[4]>>7) & 0x01)
}

func TestPTSAndPCR33BitWrap(t *testing.T) {
	vals := []uint64{
		0,
		1,
		90000,
		0x1FFFFFFF0,
		MaskPTS33,
		MaskPTS33 + 1,
		MaskPTS33 + 90000,
		(1 << 35) + 123456,
	}
	for _, v := range vals {
		want := v & MaskPTS33
		var ptsBuf [5]byte
		encodePTS33(ptsBuf[:], v)
		if ptsBuf[0]&0xF1 != 0x21 || ptsBuf[2]&0x01 != 0x01 || ptsBuf[4]&0x01 != 0x01 {
			t.Fatalf("invalid PTS marker bits for %d: %x", v, ptsBuf)
		}
		if got := decodePTS33(ptsBuf[:]); got != want {
			t.Fatalf("PTS roundtrip(%d): got %d want %d", v, got, want)
		}

		var pcrBuf [6]byte
		encodePCR(pcrBuf[:], v, 0)
		if pcrBuf[4]&0x7E != 0x7E {
			t.Fatalf("invalid PCR reserved bits for %d: %x", v, pcrBuf)
		}
		if got := decodePCRBase(pcrBuf[:]); got != want {
			t.Fatalf("PCR roundtrip(%d): got %d want %d", v, got, want)
		}
	}
}

func TestTSPacketStructureCRCAndCC(t *testing.T) {
	var out bytes.Buffer
	m := NewMuxer(&out, Config{AudioEnabled: true, PSIInterval90k: 22500, DefaultFPS: 25})

	// Synthetic Annex-B H.264 IDR + P frames spanning >250ms to trigger periodic PSI/PCR.
	sps := []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x1E, 0x95, 0xA8, 0x28, 0x28}
	pps := []byte{0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80}
	idr := append(append([]byte{}, sps...), pps...)
	idr = append(idr, 0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x21, 0xA0)
	pFrame := append([]byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x9A}, bytes.Repeat([]byte{0x55}, 500)...)
	rawAAC := bytes.Repeat([]byte{0x11}, 32)

	for i := 0; i < 12; i++ {
		tsMs := int64(i * 40)
		if i == 0 || i == 10 {
			if err := m.WriteVideo(VideoH264, idr, tsMs, true); err != nil {
				t.Fatalf("WriteVideo key %d: %v", i, err)
			}
		} else {
			if err := m.WriteVideo(VideoH264, pFrame, tsMs, false); err != nil {
				t.Fatalf("WriteVideo P %d: %v", i, err)
			}
		}
		if err := m.WriteAudioAAC(rawAAC, tsMs, 16000, 1); err != nil {
			t.Fatalf("WriteAudioAAC %d: %v", i, err)
		}
	}

	ts := out.Bytes()
	if len(ts) == 0 || len(ts)%PacketSize != 0 {
		t.Fatalf("TS size %d not a positive multiple of %d", len(ts), PacketSize)
	}

	lastCC := make(map[uint16]uint8)
	var patCount, pmtCount, pcrCount, raiCount, audioCount int

	for off := 0; off < len(ts); off += PacketSize {
		pkt := ts[off : off+PacketSize]
		if pkt[0] != SyncByte {
			t.Fatalf("packet %d: bad sync byte 0x%02x", off/PacketSize, pkt[0])
		}
		pid := (uint16(pkt[1]&0x1F) << 8) | uint16(pkt[2])
		afc := (pkt[3] >> 4) & 0x03
		cc := pkt[3] & 0x0F

		if afc == 1 || afc == 3 {
			if prev, seen := lastCC[pid]; seen {
				want := (prev + 1) & 0x0F
				if cc != want {
					t.Fatalf("PID 0x%04x CC discontinuity at pkt %d: got %d want %d", pid, off/PacketSize, cc, want)
				}
			}
			lastCC[pid] = cc
		}

		if afc == 3 {
			afLen := int(pkt[4])
			if afLen > 183 {
				t.Fatalf("PID 0x%04x invalid afLen=%d", pid, afLen)
			}
			if afLen >= 1 {
				flags := pkt[5]
				if flags&0x10 != 0 {
					pcrCount++
				}
				if flags&0x40 != 0 {
					raiCount++
				}
			}
		}

		switch pid {
		case PIDPAT:
			patCount++
			sec := pkt[5:]
			secLen := int(sec[1]&0x0F)<<8 | int(sec[2])
			full := sec[:3+secLen]
			if crc := CRC32MPEG2(full); crc != 0 {
				t.Fatalf("PAT CRC check failed: residue 0x%08x", crc)
			}
		case PIDPMT:
			pmtCount++
			sec := pkt[5:]
			secLen := int(sec[1]&0x0F)<<8 | int(sec[2])
			full := sec[:3+secLen]
			if crc := CRC32MPEG2(full); crc != 0 {
				t.Fatalf("PMT CRC check failed: residue 0x%08x", crc)
			}
		case PIDAudio:
			audioCount++
		}
	}

	if patCount < 3 || pmtCount < 3 {
		t.Fatalf("expected periodic + keyframe PAT/PMT (>=3), got PAT=%d PMT=%d", patCount, pmtCount)
	}
	if pcrCount < 3 {
		t.Fatalf("expected periodic + keyframe PCR (>=3), got %d", pcrCount)
	}
	if raiCount != 2 {
		t.Fatalf("expected 2 random_access_indicator keyframes, got %d", raiCount)
	}
	if audioCount == 0 {
		t.Fatalf("expected non-zero audio packets")
	}
}

func TestAudioDisabledOmitsAudioPIDFromPMT(t *testing.T) {
	var out bytes.Buffer
	m := NewMuxer(&out, Config{AudioEnabled: false})
	m.EnableAudioAAC() // must remain no-op when AudioEnabled == false

	idr := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x1E, 0x95, 0xA8, 0x28, 0x28,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x21, 0xA0,
	}
	if err := m.WriteVideo(VideoH264, idr, 0, true); err != nil {
		t.Fatalf("WriteVideo: %v", err)
	}
	if err := m.WriteAudioAAC(bytes.Repeat([]byte{0x22}, 24), 0, 16000, 1); err != nil {
		t.Fatalf("WriteAudioAAC: %v", err)
	}

	ts := out.Bytes()
	sawPMT := false
	for off := 0; off < len(ts); off += PacketSize {
		pkt := ts[off : off+PacketSize]
		pid := (uint16(pkt[1]&0x1F) << 8) | uint16(pkt[2])
		if pid == PIDAudio {
			t.Fatalf("found audio packet when AudioEnabled=false")
		}
		if pid == PIDPMT {
			sawPMT = true
			sec := pkt[5:]
			secLen := int(sec[1]&0x0F)<<8 | int(sec[2])
			// 9 header bytes + 5 video entry + 4 CRC = 18 (no 5-byte audio entry!)
			if secLen != 18 {
				t.Fatalf("expected video-only PMT section_length=18, got %d", secLen)
			}
		}
	}
	if !sawPMT {
		t.Fatalf("no PMT emitted")
	}
}

// --- Real FFmpeg + FFprobe Verification Tests ---

type ffprobeResult struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	} `json:"streams"`
}

func generateAnnexBFrames(t *testing.T, codec string) [][]byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}

	var vCodec, outFmt string
	var extra []string
	switch codec {
	case "h264":
		vCodec = "libx264"
		outFmt = "h264"
		extra = []string{"-preset", "ultrafast", "-tune", "zerolatency", "-bf", "0", "-g", "15"}
	case "h265":
		vCodec = "libx265"
		outFmt = "hevc"
		extra = []string{"-preset", "ultrafast", "-x265-params", "log-level=error:bframes=0:keyint=15:min-keyint=15:repeat-headers=1"}
	default:
		t.Fatalf("unknown codec %q", codec)
	}

	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=15:duration=2",
		"-pix_fmt", "yuv420p",
		"-c:v", vCodec,
	}
	args = append(args, extra...)
	args = append(args, "-f", outFmt, "pipe:1")

	cmd := exec.Command("ffmpeg", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("ffmpeg generate %s failed: %v (%s)", codec, err, stderr.String())
	}

	return groupAnnexBIntoAccessUnits(stdout.Bytes(), codec == "h265")
}

func groupAnnexBIntoAccessUnits(bitstream []byte, isHEVC bool) [][]byte {
	nalus := SplitAnnexB(bitstream)
	var aus [][]byte
	var cur []byte
	curHasVCL := false

	flush := func() {
		if len(cur) > 0 && curHasVCL {
			cp := make([]byte, len(cur))
			copy(cp, cur)
			aus = append(aus, cp)
		}
		cur = cur[:0]
		curHasVCL = false
	}

	for _, nalu := range nalus {
		if len(nalu) == 0 {
			continue
		}
		isParamOrAUD := false
		isVCL := false
		if isHEVC {
			nt := (nalu[0] >> 1) & 0x3F
			if nt == 32 || nt == 33 || nt == 34 || nt == 35 || nt == 39 {
				isParamOrAUD = true
			} else if nt <= 31 {
				isVCL = true
			}
		} else {
			nt := nalu[0] & 0x1F
			if nt == 6 || nt == 7 || nt == 8 || nt == 9 {
				isParamOrAUD = true
			} else if nt >= 1 && nt <= 5 {
				isVCL = true
			}
		}
		if curHasVCL && (isParamOrAUD || isVCL) {
			flush()
		}
		cur = append(cur, 0x00, 0x00, 0x00, 0x01)
		cur = append(cur, nalu...)
		if isVCL {
			curHasVCL = true
		}
	}
	flush()
	return aus
}

func generateADTSFrames(t *testing.T, sampleRate int) [][]byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	cmd := exec.Command("ffmpeg",
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000:duration=2",
		"-ac", "1", "-ar", "16000",
		"-c:a", "aac", "-b:a", "32k",
		"-f", "adts", "pipe:1",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("ffmpeg generate ADTS failed: %v (%s)", err, stderr.String())
	}

	data := stdout.Bytes()
	var frames [][]byte
	off := 0
	for off+7 <= len(data) {
		if data[off] != 0xFF || (data[off+1]&0xF6) != 0xF0 {
			break
		}
		frameLen := (int(data[off+3]&0x03) << 11) | (int(data[off+4]) << 3) | (int(data[off+5]) >> 5)
		if frameLen < 7 || off+frameLen > len(data) {
			break
		}
		cp := make([]byte, frameLen)
		copy(cp, data[off:off+frameLen])
		frames = append(frames, cp)
		off += frameLen
	}
	if len(frames) == 0 {
		t.Fatalf("no ADTS frames generated")
	}
	return frames
}

func verifyMPEGTSWithFFmpegAndFFprobe(t *testing.T, tsBytes []byte, wantVideoCodec string, wantAudio bool) {
	t.Helper()
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if len(tsBytes) == 0 || len(tsBytes)%PacketSize != 0 {
		t.Fatalf("invalid TS length %d", len(tsBytes))
	}

	// 1. ffprobe stream inspection.
	probeCmd := exec.Command("ffprobe",
		"-v", "error",
		"-f", "mpegts",
		"-show_entries", "stream=codec_type,codec_name,width,height",
		"-of", "json",
		"pipe:0",
	)
	probeCmd.Stdin = bytes.NewReader(tsBytes)
	var probeOut, probeErr bytes.Buffer
	probeCmd.Stdout = &probeOut
	probeCmd.Stderr = &probeErr
	if err := probeCmd.Run(); err != nil {
		t.Fatalf("ffprobe failed: %v (stderr=%s)", err, probeErr.String())
	}
	if strings.TrimSpace(probeErr.String()) != "" {
		t.Fatalf("ffprobe stderr not empty: %s", probeErr.String())
	}

	var parsed ffprobeResult
	if err := json.Unmarshal(probeOut.Bytes(), &parsed); err != nil {
		t.Fatalf("ffprobe JSON decode failed: %v (%s)", err, probeOut.String())
	}

	foundVideo := false
	foundAudio := false
	for _, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			foundVideo = true
			if st.CodecName != wantVideoCodec {
				t.Fatalf("video codec = %q, want %q", st.CodecName, wantVideoCodec)
			}
			if st.Width != 320 || st.Height != 180 {
				t.Fatalf("video dimensions = %dx%d, want 320x180", st.Width, st.Height)
			}
		case "audio":
			foundAudio = true
			if st.CodecName != "aac" {
				t.Fatalf("audio codec = %q, want aac", st.CodecName)
			}
		}
	}
	if !foundVideo {
		t.Fatalf("ffprobe found no video stream: %s", probeOut.String())
	}
	if wantAudio && !foundAudio {
		t.Fatalf("ffprobe expected audio stream, got: %s", probeOut.String())
	}
	if !wantAudio && foundAudio {
		t.Fatalf("ffprobe expected NO audio stream, got: %s", probeOut.String())
	}

	// 2. Full decode verification via `ffmpeg -v error -f mpegts -i - -f null -`.
	decCmd := exec.Command("ffmpeg",
		"-v", "error",
		"-f", "mpegts",
		"-i", "-",
		"-f", "null", "-",
	)
	decCmd.Stdin = bytes.NewReader(tsBytes)
	var decErr bytes.Buffer
	decCmd.Stderr = &decErr
	if err := decCmd.Run(); err != nil {
		t.Fatalf("ffmpeg decode check failed: %v (stderr=%s)", err, decErr.String())
	}
	if strings.TrimSpace(decErr.String()) != "" {
		t.Fatalf("ffmpeg decode stderr not empty: %s", decErr.String())
	}
}

func TestMuxerRealFFmpegAllFourProfiles(t *testing.T) {
	h264AUs := generateAnnexBFrames(t, "h264")
	h265AUs := generateAnnexBFrames(t, "h265")
	adtsFrames := generateADTSFrames(t, 16000)

	if len(h264AUs) < 20 || len(h265AUs) < 20 {
		t.Fatalf("expected >=20 access units, got h264=%d h265=%d", len(h264AUs), len(h265AUs))
	}

	cases := []struct {
		name      string
		codec     VideoCodec
		ffCodec   string
		aus       [][]byte
		withAudio bool
		stripADTS bool
		stripSPS2 bool // strip SPS/PPS from 2nd IDR to test automatic prepending
	}{
		{name: "H264_AAC", codec: VideoH264, ffCodec: "h264", aus: h264AUs, withAudio: true},
		{name: "H264_VideoOnly", codec: VideoH264, ffCodec: "h264", aus: h264AUs, withAudio: false},
		{name: "H265_AAC", codec: VideoH265, ffCodec: "hevc", aus: h265AUs, withAudio: true},
		{name: "H265_VideoOnly", codec: VideoH265, ffCodec: "hevc", aus: h265AUs, withAudio: false},
		{name: "H264_RawAAC_AutoADTS_And_CachedSPSPPS", codec: VideoH264, ffCodec: "h264", aus: h264AUs, withAudio: true, stripADTS: true, stripSPS2: true},
		{name: "H265_RawAAC_AutoADTS_And_CachedParamSets", codec: VideoH265, ffCodec: "hevc", aus: h265AUs, withAudio: true, stripADTS: true, stripSPS2: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tsBuf bytes.Buffer
			m := NewMuxer(&tsBuf, Config{AudioEnabled: tc.withAudio, DefaultFPS: 15})

			aIdx := 0
			for i, au := range tc.aus {
				vPtsMs := int64(i * 1000 / 15)
				frameBytes := au
				if tc.stripSPS2 && i > 0 {
					frameBytes = stripParamSetsAnnexB(au, tc.codec == VideoH265)
				}
				if err := m.WriteVideo(tc.codec, frameBytes, vPtsMs, i%15 == 0); err != nil {
					t.Fatalf("WriteVideo frame %d: %v", i, err)
				}
				if tc.withAudio {
					for aIdx < len(adtsFrames) && int64(aIdx*64) <= vPtsMs {
						ap := adtsFrames[aIdx]
						if tc.stripADTS && len(ap) > 7 {
							ap = ap[7:] // raw AAC (no ADTS header) -> muxer must synthesize ADTS!
						}
						if err := m.WriteAudioAAC(ap, int64(aIdx*64), 16000, 1); err != nil {
							t.Fatalf("WriteAudioAAC frame %d: %v", aIdx, err)
						}
						aIdx++
					}
				}
			}

			verifyMPEGTSWithFFmpegAndFFprobe(t, tsBuf.Bytes(), tc.ffCodec, tc.withAudio)
		})
	}
}

func stripParamSetsAnnexB(au []byte, isHEVC bool) []byte {
	var out []byte
	for _, nalu := range SplitAnnexB(au) {
		if len(nalu) == 0 {
			continue
		}
		if isHEVC {
			nt := (nalu[0] >> 1) & 0x3F
			if nt == 32 || nt == 33 || nt == 34 {
				continue
			}
		} else {
			nt := nalu[0] & 0x1F
			if nt == 7 || nt == 8 {
				continue
			}
		}
		out = append(out, 0x00, 0x00, 0x00, 0x01)
		out = append(out, nalu...)
	}
	return out
}

func TestPTSWrap33BitContinuousStream(t *testing.T) {
	h264AUs := generateAnnexBFrames(t, "h264")
	var tsBuf bytes.Buffer
	m := NewMuxer(&tsBuf, Config{AudioEnabled: false, DefaultFPS: 15})
	// Prime internal clock right near the 33-bit wrap boundary (2^33 - 45000 ticks = 0.5s before wrap).
	m.baseSet = true
	m.baseMs = 0
	m.videoInit = true
	m.lastInVideoMs = int64((MaskPTS33 - 45000) / 90)
	m.lastVideoPTS90k = MaskPTS33 - 45000
	m.lastPSIPTS90k = m.lastVideoPTS90k

	startMs := m.lastInVideoMs + 67
	for i, au := range h264AUs {
		if err := m.WriteVideo(VideoH264, au, startMs+int64(i*67), i%15 == 0); err != nil {
			t.Fatalf("WriteVideo %d: %v", i, err)
		}
	}

	// Verify timestamps crossed 2^33 cleanly and FFmpeg decodes with 0 errors.
	if m.lastVideoPTS90k <= MaskPTS33 {
		t.Fatalf("expected 64-bit PTS to exceed 33-bit boundary, got %d", m.lastVideoPTS90k)
	}
	// Verify every PCR/PTS written on wire stays valid 33-bit and FFmpeg accepts wrap!
	verifyMPEGTSWithFFmpegAndFFprobe(t, tsBuf.Bytes(), "h264", false)
}

func TestCRC32MPEG2KnownVector(t *testing.T) {
	// Standard MPEG-2 CRC-32 check value for ASCII "123456789" is 0x0376E6E7.
	got := CRC32MPEG2([]byte("123456789"))
	const want uint32 = 0x0376E6E7
	if got != want {
		t.Fatalf("CRC32MPEG2(123456789) = 0x%08X, want 0x%08X", got, want)
	}
	// Appending big-endian CRC yields zero residue.
	var withCRC [13]byte
	copy(withCRC[:9], "123456789")
	binary.BigEndian.PutUint32(withCRC[9:], got)
	if res := CRC32MPEG2(withCRC[:]); res != 0 {
		t.Fatalf("expected zero residue, got 0x%08X", res)
	}
}
