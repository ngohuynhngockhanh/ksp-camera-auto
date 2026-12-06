package fmp4

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

func TestInitSegmentIncludesCOLRBox(t *testing.T) {
	h265Key := mustB64(t, testH265KeyB64)
	vps, sps, pps := ExtractH265ParamSets(h265Key)
	m := NewMuxer()
	if err := m.ConfigureVideoH265(vps, sps, pps, 25); err != nil {
		t.Fatalf("ConfigureVideoH265: %v", err)
	}
	initSeg, err := m.InitSegment()
	if err != nil {
		t.Fatalf("InitSegment: %v", err)
	}

	// Verify exact 19-byte ISO-BMFF colr box: size=19, "colr", "nclx", 1, 1, 1, 0.
	wantColr := []byte{
		0x00, 0x00, 0x00, 0x13, // size = 19
		'c', 'o', 'l', 'r',
		'n', 'c', 'l', 'x',
		0x00, 0x01, // colour_primaries = BT.709
		0x00, 0x01, // transfer_characteristics = BT.709
		0x00, 0x01, // matrix_coefficients = BT.709
		0x00, // full_range_flag = 0 (TV/limited)
	}
	if !bytes.Contains(initSeg, wantColr) {
		t.Fatalf("init segment missing exact 19-byte nclx BT.709 TV-range colr box")
	}
}

func TestBuildGOPSegmentAndFaststartMP4(t *testing.T) {
	h264Key := mustB64(t, testH264KeyB64)
	h264P := mustB64(t, testH264PB64)
	h265Key := mustB64(t, testH265KeyB64)
	h265P := mustB64(t, testH265PExact)
	adts0 := mustB64(t, testADTS0B64)
	adts1 := mustB64(t, testADTS1B64)
	fakeG711 := []byte{0xD5, 0xD5, 0xAA, 0xAA, 0x55, 0x55, 0x01, 0x02}

	ffprobePath, _ := exec.LookPath("ffprobe")
	ffmpegPath, _ := exec.LookPath("ffmpeg")

	type probeStream struct {
		CodecType      string `json:"codec_type"`
		CodecName      string `json:"codec_name"`
		CodecTag       string `json:"codec_tag_string"`
		Width          int    `json:"width"`
		Height         int    `json:"height"`
		ColorRange     string `json:"color_range"`
		ColorPrimaries string `json:"color_primaries"`
		ColorTransfer  string `json:"color_transfer"`
		ColorSpace     string `json:"color_space"`
		SampleRate     string `json:"sample_rate"`
		Channels       int    `json:"channels"`
	}
	type probeFormat struct {
		Duration string `json:"duration"`
	}
	type probeResult struct {
		Streams []probeStream `json:"streams"`
		Format  probeFormat   `json:"format"`
	}

	validateWithFFmpeg := func(t *testing.T, name string, data []byte, wantVCodec, wantVTag string, wantAudio bool, expectNonFrag bool) {
		t.Helper()
		if ffprobePath == "" {
			return
		}
		p := filepath.Join(t.TempDir(), name+".mp4")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		cmd := exec.Command(ffprobePath, "-v", "error", "-show_streams", "-show_format", "-of", "json", p)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil || stderr.Len() > 0 {
			t.Fatalf("ffprobe %s failed: err=%v stderr=%s", name, err, stderr.String())
		}
		var res probeResult
		if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
			t.Fatalf("unmarshal ffprobe %s: %v", name, err)
		}
		wantStreams := 1
		if wantAudio {
			wantStreams = 2
		}
		if len(res.Streams) != wantStreams {
			t.Fatalf("%s: expected %d streams, got %d: %+v", name, wantStreams, len(res.Streams), res.Streams)
		}
		vs := res.Streams[0]
		if vs.CodecType != "video" || vs.CodecName != wantVCodec || vs.CodecTag != wantVTag {
			t.Fatalf("%s: unexpected video stream: %+v", name, vs)
		}
		if vs.Width != 320 || vs.Height != 180 {
			t.Fatalf("%s: unexpected dimensions %dx%d", name, vs.Width, vs.Height)
		}
		if vs.ColorRange != "tv" {
			t.Fatalf("%s: expected color_range=tv from colr box, got %q", name, vs.ColorRange)
		}
		if wantAudio {
			as := res.Streams[1]
			if as.CodecType != "audio" || as.CodecName != "aac" || as.SampleRate != "16000" || as.Channels != 1 {
				t.Fatalf("%s: unexpected audio stream: %+v", name, as)
			}
		}
		if expectNonFrag {
			boxes := parseBoxes(t, data)
			if len(boxes) != 3 || boxes[0].Type != "ftyp" || boxes[1].Type != "moov" || boxes[2].Type != "mdat" {
				t.Fatalf("%s: expected [ftyp moov mdat], got %+v", name, boxes)
			}
			mvhd := findBox(boxes, "mvhd")
			if mvhd == nil || len(mvhd.Payload) < 20 {
				t.Fatalf("%s: missing mvhd", name)
			}
			mvhdDur := binary.BigEndian.Uint32(mvhd.Payload[16:20])
			if mvhdDur == 0 {
				t.Fatalf("%s: expected mvhd duration > 0", name)
			}
			if findBox(boxes, "mvex") != nil {
				t.Fatalf("%s: non-fragmented MP4 must not contain mvex", name)
			}
			if findBox(boxes, "stss") == nil {
				t.Fatalf("%s: non-fragmented MP4 missing stss", name)
			}
		}
		if ffmpegPath != "" {
			dec := exec.Command(ffmpegPath, "-v", "error", "-i", p, "-f", "null", "-")
			var decErr bytes.Buffer
			dec.Stderr = &decErr
			if err := dec.Run(); err != nil || decErr.Len() > 0 {
				t.Fatalf("ffmpeg decode %s failed: err=%v stderr=%s", name, err, decErr.String())
			}
		}
	}

	makeGOPs := func(codec dahua.CodecType, key, p []byte, withAAC bool) [][]dahua.MediaFrame {
		// 3 GOPs of 2 frames each (IDR POC=0 + P POC=1 @ 40ms/frame => 80ms/GOP, 240ms total),
		// plus G.711 noise which must be safely ignored/dropped.
		gops := make([][]dahua.MediaFrame, 3)
		for g := 0; g < 3; g++ {
			baseMs := int64(g * 80)
			fs := []dahua.MediaFrame{
				{Kind: dahua.FrameVideo, Codec: codec, IsKeyframe: true, TimestampMs: baseMs, Payload: key},
				{Kind: dahua.FrameAudio, Codec: dahua.CodecG711U, TimestampMs: baseMs, Payload: fakeG711},
				{Kind: dahua.FrameVideo, Codec: codec, IsKeyframe: false, TimestampMs: baseMs + 40, Payload: p},
			}
			if withAAC {
				fs = append(fs,
					dahua.MediaFrame{Kind: dahua.FrameAudio, Codec: dahua.CodecAAC, TimestampMs: baseMs, SampleRate: 16000, Channels: 1, Payload: adts0},
					dahua.MediaFrame{Kind: dahua.FrameAudio, Codec: dahua.CodecAAC, TimestampMs: baseMs + 64, SampleRate: 16000, Channels: 1, Payload: adts1},
				)
			}
			gops[g] = fs
		}
		return gops
	}

	cases := []struct {
		name      string
		codec     dahua.CodecType
		key, p    []byte
		withAAC   bool
		wantCodec string
		wantTag   string
	}{
		{"H264_video_only", dahua.CodecH264, h264Key, h264P, false, "h264", "avc1"},
		{"H265_video_only", dahua.CodecH265, h265Key, h265P, false, "hevc", "hvc1"},
		{"H265_plus_AAC", dahua.CodecH265, h265Key, h265P, true, "hevc", "hvc1"},
		{"H264_plus_AAC", dahua.CodecH264, h264Key, h264P, true, "h264", "avc1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewMuxer()
			if tc.codec == dahua.CodecH265 {
				vps, sps, pps := ExtractH265ParamSets(tc.key)
				if err := m.ConfigureVideoH265(vps, sps, pps, 25); err != nil {
					t.Fatal(err)
				}
			} else {
				sps, pps := ExtractH264ParamSets(tc.key)
				if err := m.ConfigureVideoH264(sps, pps, 25); err != nil {
					t.Fatal(err)
				}
			}
			if tc.withAAC {
				if err := m.ConfigureAudioAAC(AudioConfig{SampleRate: 16000, Channels: 1}); err != nil {
					t.Fatal(err)
				}
			}
			initSeg, err := m.InitSegment()
			if err != nil {
				t.Fatal(err)
			}

			gops := makeGOPs(tc.codec, tc.key, tc.p, tc.withAAC)
			segs := make([][]byte, 0, len(gops))
			var allSamples []IndexedSample
			cmafStream := append([]byte(nil), initSeg...)

			for i, g := range gops {
				nextPTS := int64(0)
				if i+1 < len(gops) {
					nextPTS = gops[i+1][0].TimestampMs
				}
				gs, err := m.BuildGOPSegment(i, g, nextPTS)
				if err != nil {
					t.Fatalf("BuildGOPSegment %d: %v", i, err)
				}
				if gs.VideoFrames != 2 {
					t.Fatalf("GOP %d: expected 2 video frames, got %d", i, gs.VideoFrames)
				}
				if tc.withAAC && gs.AudioFrames != 2 {
					t.Fatalf("GOP %d: expected 2 AAC frames, got %d", i, gs.AudioFrames)
				}
				if !tc.withAAC && gs.AudioFrames != 0 {
					t.Fatalf("GOP %d: expected 0 audio frames (G.711 dropped), got %d", i, gs.AudioFrames)
				}
				segs = append(segs, gs.Bytes)
				allSamples = append(allSamples, gs.Samples...)
				cmafStream = append(cmafStream, gs.Bytes...)
			}

			// 1. Validate concatenated CMAF (init.mp4 + seg_0..2.m4s)
			validateWithFFmpeg(t, tc.name+"_cmaf", cmafStream, tc.wantCodec, tc.wantTag, tc.withAAC, false)

			// 2. Validate full FaststartMP4Reader
			readAt := func(segIdx int, p []byte, off int64) (int, error) {
				b := segs[segIdx]
				if off >= int64(len(b)) {
					return 0, io.EOF
				}
				n := copy(p, b[off:])
				return n, nil
			}
			fsr, err := NewFaststartMP4Reader(m.InitConfig(), allSamples, readAt)
			if err != nil {
				t.Fatalf("NewFaststartMP4Reader: %v", err)
			}
			fullBytes, err := io.ReadAll(fsr)
			if err != nil {
				t.Fatalf("ReadAll FaststartMP4Reader: %v", err)
			}
			if int64(len(fullBytes)) != fsr.Size() {
				t.Fatalf("ReadAll len=%d != Size()=%d", len(fullBytes), fsr.Size())
			}
			validateWithFFmpeg(t, tc.name+"_faststart", fullBytes, tc.wantCodec, tc.wantTag, tc.withAAC, true)

			// 3. Validate HTTP 206 Range via http.ServeContent
			if _, err := fsr.Seek(0, io.SeekStart); err != nil {
				t.Fatalf("Seek(0): %v", err)
			}
			req := httptest.NewRequest(http.MethodGet, "/clip.mp4", nil)
			req.Header.Set("Range", "bytes=16-143")
			rec := httptest.NewRecorder()
			http.ServeContent(rec, req, "clip.mp4", time.Now(), fsr)
			if rec.Code != http.StatusPartialContent {
				t.Fatalf("ServeContent Range status=%d, want 206", rec.Code)
			}
			if !bytes.Equal(rec.Body.Bytes(), fullBytes[16:144]) {
				t.Fatalf("ServeContent Range bytes mismatch")
			}

			// 4. Validate sub-range slicing [0.10, 0.20] snaps start back to GOP #1 (0.08s).
			sub, err := NewFaststartMP4RangeReader(m.InitConfig(), allSamples, 0.10, 0.20, readAt)
			if err != nil {
				t.Fatalf("NewFaststartMP4RangeReader: %v", err)
			}
			if sub.ActualStartSec() < 0.07 || sub.ActualStartSec() > 0.09 {
				t.Fatalf("expected snapped start ~0.08s, got %.3fs", sub.ActualStartSec())
			}
			subBytes, err := io.ReadAll(sub)
			if err != nil {
				t.Fatalf("ReadAll sub-range: %v", err)
			}
			if int64(len(subBytes)) != sub.Size() {
				t.Fatalf("sub-range len=%d != Size()=%d", len(subBytes), sub.Size())
			}
			validateWithFFmpeg(t, tc.name+"_subrange", subBytes, tc.wantCodec, tc.wantTag, tc.withAAC, true)
		})
	}
}

// TestNormalizeSPSFullRangeToTVRange generates REAL full-range (yuvj420p /
// color_range=pc, video_full_range_flag=1) H.264 and H.265 bitstreams with
// ffmpeg, runs them through BuildGOPSegment + FaststartMP4Reader, and verifies
// ffprobe reports pix_fmt=yuv420p + color_range=tv AND ffmpeg decodes with 0
// errors — directly regressing Hikvision/Dahua yuvj420p VUI override!
func TestNormalizeSPSFullRangeToTVRange(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	ffprobePath, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe unavailable")
	}

	probePixFmtAndRange := func(t *testing.T, p string) (pixFmt, colorRange string) {
		t.Helper()
		out, err := exec.Command(ffprobePath, "-v", "error", "-select_streams", "v:0",
			"-show_entries", "stream=pix_fmt,color_range", "-of", "json", p).Output()
		if err != nil {
			t.Fatalf("ffprobe %s: %v", p, err)
		}
		var res struct {
			Streams []struct {
				PixFmt     string `json:"pix_fmt"`
				ColorRange string `json:"color_range"`
			} `json:"streams"`
		}
		if err := json.Unmarshal(out, &res); err != nil || len(res.Streams) == 0 {
			t.Fatalf("parse ffprobe %s: %v (%s)", p, err, out)
		}
		return res.Streams[0].PixFmt, res.Streams[0].ColorRange
	}

	cases := []struct {
		name     string
		codec    dahua.CodecType
		enc      string
		ext      string
		extraArg []string
	}{
		{"H265_full_range_pc", dahua.CodecH265, "libx265", ".h265", []string{"-x265-params", "log-level=error:keyint=25:min-keyint=25:bframes=0:range=full"}},
		{"H264_full_range_pc", dahua.CodecH264, "libx264", ".h264", []string{"-x264-params", "keyint=25:min-keyint=25:bframes=0:fullrange=on"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			rawPath := filepath.Join(dir, "in"+tc.ext)
			args := []string{
				"-nostdin", "-hide_banner", "-loglevel", "error",
				"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=25:duration=1",
				"-pix_fmt", "yuvj420p", "-color_range", "pc",
				"-c:v", tc.enc,
			}
			args = append(args, tc.extraArg...)
			args = append(args, "-y", rawPath)
			if out, err := exec.Command(ffmpegPath, args...).CombinedOutput(); err != nil {
				t.Skipf("encoder %s unavailable: %v %s", tc.enc, err, out)
			}

			// Confirm raw encoder output genuinely has color_range=pc before our normalization.
			rawPix, rawRange := probePixFmtAndRange(t, rawPath)
			if rawRange != "pc" {
				t.Fatalf("expected raw fixture color_range=pc, got pix_fmt=%q color_range=%q", rawPix, rawRange)
			}

			rawBytes, err := os.ReadFile(rawPath)
			if err != nil {
				t.Fatal(err)
			}

			// Extract SPS and verify Normalize*SPSTVRange flips video_full_range_flag 1 -> 0!
			m := NewMuxer()
			if tc.codec == dahua.CodecH265 {
				vps, sps, pps := ExtractH265ParamSets(rawBytes)
				normSPS, changed := NormalizeH265SPSTVRange(sps)
				if !changed {
					t.Fatalf("expected NormalizeH265SPSTVRange to clear video_full_range_flag=1")
				}
				if _, changed2 := NormalizeH265SPSTVRange(normSPS); changed2 {
					t.Fatalf("expected second NormalizeH265SPSTVRange to be idempotent (changed=false)")
				}
				if err := m.ConfigureVideoH265(vps, sps, pps, 25); err != nil {
					t.Fatalf("ConfigureVideoH265: %v", err)
				}
			} else {
				sps, pps := ExtractH264ParamSets(rawBytes)
				normSPS, changed := NormalizeH264SPSTVRange(sps)
				if !changed {
					t.Fatalf("expected NormalizeH264SPSTVRange to clear video_full_range_flag=1")
				}
				if _, changed2 := NormalizeH264SPSTVRange(normSPS); changed2 {
					t.Fatalf("expected second NormalizeH264SPSTVRange to be idempotent (changed=false)")
				}
				if err := m.ConfigureVideoH264(sps, pps, 25); err != nil {
					t.Fatalf("ConfigureVideoH264: %v", err)
				}
			}

			// Split raw Annex-B into individual frames (1 VCL NALU per frame since bframes=0).
			var frames []dahua.MediaFrame
			var curAU []byte
			var curHasVCL bool
			var curKey bool
			var frameIdx int64
			flushAU := func() {
				if !curHasVCL || len(curAU) == 0 {
					return
				}
				frames = append(frames, dahua.MediaFrame{
					Kind:        dahua.FrameVideo,
					Codec:       tc.codec,
					IsKeyframe:  curKey,
					TimestampMs: frameIdx * 40,
					Payload:     append([]byte(nil), curAU...),
				})
				frameIdx++
				curAU = curAU[:0]
				curHasVCL = false
				curKey = false
			}
			for _, nalu := range SplitAnnexB(rawBytes) {
				if len(nalu) == 0 {
					continue
				}
				isVCL := false
				isKey := false
				if tc.codec == dahua.CodecH265 && len(nalu) >= 2 {
					nt := (nalu[0] >> 1) & 0x3F
					isVCL = nt <= 31
					isKey = nt >= 16 && nt <= 21
				} else if tc.codec == dahua.CodecH264 {
					nt := nalu[0] & 0x1F
					isVCL = nt >= 1 && nt <= 5
					isKey = nt == 5
				}
				if isVCL && curHasVCL {
					flushAU()
				}
				curAU = append(curAU, 0, 0, 0, 1)
				curAU = append(curAU, nalu...)
				if isVCL {
					curHasVCL = true
				}
				if isKey {
					curKey = true
				}
			}
			flushAU()
			if len(frames) == 0 {
				t.Fatal("expected decoded frames from raw fixture")
			}

			initSeg, err := m.InitSegment()
			if err != nil {
				t.Fatal(err)
			}
			gs, err := m.BuildGOPSegment(0, frames, 0)
			if err != nil {
				t.Fatalf("BuildGOPSegment: %v", err)
			}

			// 1. Check CMAF (init.mp4 + seg_000.m4s) -> color_range=tv, pix_fmt=yuv420p, 0 ffmpeg errors!
			cmafPath := filepath.Join(dir, "out_cmaf.mp4")
			if err := os.WriteFile(cmafPath, append(append([]byte(nil), initSeg...), gs.Bytes...), 0o600); err != nil {
				t.Fatal(err)
			}
			gotPix, gotRange := probePixFmtAndRange(t, cmafPath)
			if gotRange != "tv" || gotPix != "yuv420p" {
				t.Fatalf("CMAF expected pix_fmt=yuv420p color_range=tv, got pix_fmt=%q color_range=%q", gotPix, gotRange)
			}
			if dec, err := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-i", cmafPath, "-f", "null", "-").CombinedOutput(); err != nil || len(dec) > 0 {
				t.Fatalf("ffmpeg decode CMAF failed: err=%v stderr=%s", err, dec)
			}

			// 2. Check FaststartMP4Reader -> color_range=tv, pix_fmt=yuv420p, 0 ffmpeg errors!
			fsr, err := NewFaststartMP4Reader(m.InitConfig(), gs.Samples, func(_ int, p []byte, off int64) (int, error) {
				if off >= int64(len(gs.Bytes)) {
					return 0, io.EOF
				}
				return copy(p, gs.Bytes[off:]), nil
			})
			if err != nil {
				t.Fatalf("NewFaststartMP4Reader: %v", err)
			}
			mp4Bytes, err := io.ReadAll(fsr)
			if err != nil {
				t.Fatal(err)
			}
			fsPath := filepath.Join(dir, "out_faststart.mp4")
			if err := os.WriteFile(fsPath, mp4Bytes, 0o600); err != nil {
				t.Fatal(err)
			}
			gotPix2, gotRange2 := probePixFmtAndRange(t, fsPath)
			if gotRange2 != "tv" || gotPix2 != "yuv420p" {
				t.Fatalf("Faststart expected pix_fmt=yuv420p color_range=tv, got pix_fmt=%q color_range=%q", gotPix2, gotRange2)
			}
			if dec, err := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-i", fsPath, "-f", "null", "-").CombinedOutput(); err != nil || len(dec) > 0 {
				t.Fatalf("ffmpeg decode Faststart failed: err=%v stderr=%s", err, dec)
			}
		})
	}
}

// TestBuildGOPSegmentBurstDuplicateTimestampsNoMicroDurations reproduces the
// exact Imou 15fps burst pattern (298200, 298267, 298268, 298269, 298335) where
// +1ms deltas previously triggered `non monotonically increasing dts to muxer
// in stream 0: 21 >= 21` in ffmpeg -f null -.
func TestBuildGOPSegmentBurstDuplicateTimestampsNoMicroDurations(t *testing.T) {
	key, p := mustB64(t, testH265KeyB64), mustB64(t, testH265PExact)
	vps, sps, pps := ExtractH265ParamSets(key)
	m := NewMuxer()
	if err := m.ConfigureVideoH265(vps, sps, pps, 15); err != nil {
		t.Fatalf("ConfigureVideoH265: %v", err)
	}

	// Simulate 15fps stream with duplicate +1ms burst in the middle and an outlier 200ms drop.
	ptsList := []int64{
		0, 67, 134, 200,
		267, 268, 269, // duplicate burst (+1ms, +1ms)
		335, 402, 468,
		668,      // outlier 200ms gap
		735, 801, // normal 15fps resumes (must NOT be stretched to 200ms!)
	}
	frames := make([]dahua.MediaFrame, 0, len(ptsList))
	for i, ts := range ptsList {
		// Alternate IDR (POC=0) and P (POC=1) so the synthetic HEVC stream has
		// strictly valid POC ordering while testing real 15fps burst timestamps.
		isKey := i%2 == 0
		payload := p
		if isKey {
			payload = key
		}
		frames = append(frames, dahua.MediaFrame{
			Kind:        dahua.FrameVideo,
			Codec:       dahua.CodecH265,
			IsKeyframe:  isKey,
			TimestampMs: ts,
			Payload:     payload,
		})
	}

	gs, err := m.BuildGOPSegment(0, frames, 868)
	if err != nil {
		t.Fatalf("BuildGOPSegment: %v", err)
	}
	if len(gs.Samples) != len(ptsList) {
		t.Fatalf("expected %d samples, got %d", len(ptsList), len(gs.Samples))
	}
	for i, s := range gs.Samples {
		// No micro-durations (< 3000 ticks = 33.3ms for 15fps)!
		if s.DurTicks < 3000 {
			t.Fatalf("sample[%d] has micro-duration %d ticks (%.1fms), want >=3000 ticks", i, s.DurTicks, float64(s.DurTicks)/90.0)
		}
	}
	// Verify post-outlier frame (idx 11: 735->801 = 66ms = 5940 ticks) was NOT stretched to 200ms!
	if got := gs.Samples[11].DurTicks; got > 6500 {
		t.Fatalf("sample[11] after 200ms gap stretched to %d ticks, want ~5940", got)
	}

	// Verify FaststartMP4Reader output passes `ffmpeg -v error -f null -` with ZERO DTS errors!
	if ffmpegPath, err := exec.LookPath("ffmpeg"); err == nil {
		fsr, err := NewFaststartMP4Reader(m.InitConfig(), gs.Samples, func(_ int, dst []byte, off int64) (int, error) {
			if off >= int64(len(gs.Bytes)) {
				return 0, io.EOF
			}
			return copy(dst, gs.Bytes[off:]), nil
		})
		if err != nil {
			t.Fatalf("NewFaststartMP4Reader: %v", err)
		}
		mp4Bytes, err := io.ReadAll(fsr)
		if err != nil {
			t.Fatal(err)
		}
		fsPath := filepath.Join(t.TempDir(), "burst_15fps.mp4")
		if err := os.WriteFile(fsPath, mp4Bytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if dec, err := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-i", fsPath, "-f", "null", "-").CombinedOutput(); err != nil || len(dec) > 0 {
			t.Fatalf("ffmpeg decode burst MP4 failed: err=%v stderr=%s", err, dec)
		}
	}
}

// TestDualPPSAlternatingGOPsH265AndH264 reproduces the Wave 4B Node #22
// (77.88.205.82 KBVision 30ch NVR, camera05) alternating dual-PPS bug where
// even GOPs use pps_id=0 and odd GOPs use pps_id=1. Verifies both H.265 (hvcC)
// and H.264 (avcC) accumulate the second PPS on GOP #1 without ping-ponging,
// preserve hvc1/avc1 + colr TV-range, and decode 100% cleanly via ffmpeg.
func TestDualPPSAlternatingGOPsH265AndH264(t *testing.T) {
	const (
		testH265KeyPPS1B64 = "AAAAAUABDAH//wFgAAADAJAAAAMAAAMAPJKAkAAAAAFCAQEBYAAAAwCQAAADAAADADygCggLn3lkqSTK8BaAgAAAAwCAAAAMhAAAAAFEAVBcrRiQAAAAASgBk8dZQKog98+A//HMH8mEffi2uvrNYbXjwQIt4KgXlgNMThqe0JMAAAMAJMAAFMAAAAMAAAMACgg="
		testH264KeyPPS1B64 = "AAAAAWdkAAyssgKDPz4CIAAAAwAgAAAGQeKFSQAAAAFoWvDyyLAAAAABZYhBAv//ttb8yyqUoqtDkb6MJL9cOrL3cKlA0ZQztPJepmAAEkzYFfwjSJ0aVgCaAAAO4LyBFcFlIIDswA=="
	)

	wantColr := []byte{
		0x00, 0x00, 0x00, 0x13,
		'c', 'o', 'l', 'r', 'n', 'c', 'l', 'x',
		0x00, 0x01, 0x00, 0x01, 0x00, 0x01, 0x00,
	}

	cases := []struct {
		name     string
		codec    dahua.CodecType
		key0     []byte
		key1     []byte
		wantTag  string
		wantFour string
	}{
		{
			name:     "H265_hvc1_dual_pps",
			codec:    dahua.CodecH265,
			key0:     mustB64(t, testH265KeyB64),
			key1:     mustB64(t, testH265KeyPPS1B64),
			wantTag:  "hvcC",
			wantFour: "hvc1",
		},
		{
			name:     "H264_avc1_dual_pps",
			codec:    dahua.CodecH264,
			key0:     mustB64(t, testH264KeyB64),
			key1:     mustB64(t, testH264KeyPPS1B64),
			wantTag:  "avcC",
			wantFour: "avc1",
		},
	}

	ffmpegPath, _ := exec.LookPath("ffmpeg")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewMuxer()
			if tc.codec == dahua.CodecH265 {
				vs, ss, ps := ExtractAllH265ParamSets(tc.key0)
				if err := m.ConfigureVideoH265Multi(vs, ss, ps, 25); err != nil {
					t.Fatalf("ConfigureVideoH265Multi: %v", err)
				}
			} else {
				ss, ps := ExtractAllH264ParamSets(tc.key0)
				if err := m.ConfigureVideoH264Multi(ss, ps, 25); err != nil {
					t.Fatalf("ConfigureVideoH264Multi: %v", err)
				}
			}
			init0, err := m.InitSegment()
			if err != nil {
				t.Fatalf("InitSegment v0: %v", err)
			}

			keys := [][]byte{tc.key0, tc.key1, tc.key0, tc.key1}
			var segBytes [][]byte
			var allSamples []IndexedSample
			var init1 []byte

			for g, kp := range keys {
				changed, err := m.UpdateVideoParamSets(kp)
				if err != nil {
					t.Fatalf("GOP %d UpdateVideoParamSets: %v", g, err)
				}
				wantChanged := g == 1
				if changed != wantChanged {
					t.Fatalf("GOP %d UpdateVideoParamSets changed=%v, want %v", g, changed, wantChanged)
				}
				if changed {
					init1, err = m.InitSegment()
					if err != nil {
						t.Fatalf("InitSegment v1: %v", err)
					}
					if len(init1) <= len(init0) {
						t.Fatalf("expected init v1 (%dB) > init v0 (%dB) after adding PPS1", len(init1), len(init0))
					}
					if !bytes.Contains(init1, wantColr) {
						t.Fatal("init v1 missing BT.709 TV-range colr box")
					}
					if cfg := m.InitConfig(); cfg.VideoFourCC != tc.wantFour || cfg.VideoConfigTag != tc.wantTag {
						t.Fatalf("init v1 changed codec tag: got %s/%s want %s/%s", cfg.VideoFourCC, cfg.VideoConfigTag, tc.wantFour, tc.wantTag)
					}
				}
				baseMs := int64(g * 1000)
				frames := []dahua.MediaFrame{
					{Kind: dahua.FrameVideo, Codec: tc.codec, IsKeyframe: true, TimestampMs: baseMs, Payload: kp},
				}
				gs, err := m.BuildGOPSegment(g, frames, baseMs+1000)
				if err != nil {
					t.Fatalf("BuildGOPSegment %d: %v", g, err)
				}
				segBytes = append(segBytes, gs.Bytes)
				allSamples = append(allSamples, gs.Samples...)
			}

			fsr, err := NewFaststartMP4Reader(m.InitConfig(), allSamples, func(segIdx int, dst []byte, off int64) (int, error) {
				b := segBytes[segIdx]
				if off >= int64(len(b)) {
					return 0, io.EOF
				}
				return copy(dst, b[off:]), nil
			})
			if err != nil {
				t.Fatalf("NewFaststartMP4Reader: %v", err)
			}
			mp4Data, err := io.ReadAll(fsr)
			if err != nil {
				t.Fatalf("read faststart MP4: %v", err)
			}
			if ffmpegPath != "" {
				p := filepath.Join(t.TempDir(), tc.name+".mp4")
				if err := os.WriteFile(p, mp4Data, 0o600); err != nil {
					t.Fatal(err)
				}
				if dec, err := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-i", p, "-f", "null", "-").CombinedOutput(); err != nil || len(dec) > 0 {
					t.Fatalf("ffmpeg decode %s faststart MP4 failed: err=%v stderr=%s", tc.name, err, dec)
				}
			}
		})
	}
}
