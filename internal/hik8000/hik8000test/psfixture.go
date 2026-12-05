package hik8000test

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
)

// ErrNoFFmpeg is returned when ffmpeg (with libx265/libx264 + aac) is missing.
var ErrNoFFmpeg = errors.New("hik8000test: ffmpeg with libx265/libx264 not available")

// Video codecs for fixture generation.
const (
	VideoH265 = "hevc"
	VideoH264 = "h264"
)

// IMKH builds a 40-byte IMKH header (sysFormat 2 = MPEG-PS).
// videoFmt: 1 = H.264, 5 = H.265; audioFmt: 0x2001 = AAC.
func IMKH(sysFormat, videoFmt, audioFmt uint16, sampleRate uint32) []byte {
	h := make([]byte, 40)
	copy(h[0:4], "IMKH")
	binary.LittleEndian.PutUint32(h[4:8], 0x0101)
	binary.LittleEndian.PutUint16(h[8:10], sysFormat)
	binary.LittleEndian.PutUint16(h[10:12], videoFmt)
	binary.LittleEndian.PutUint16(h[12:14], audioFmt)
	h[14] = 1
	h[15] = 16
	binary.LittleEndian.PutUint32(h[16:20], sampleRate)
	binary.LittleEndian.PutUint32(h[20:24], 32000)
	return h
}

// Fixture is a generated MPEG-PS recording plus its IMKH header.
type Fixture struct {
	IMKH        []byte
	PS          []byte
	VideoFrames int
	AudioFrames int
	FPS         int
	Seconds     int
	Codec       string
}

// GeneratePS encodes `seconds` of a synthetic test pattern + 440 Hz tone with
// ffmpeg (no B-frames, keyframe every second) and wraps the elementary streams
// in a Hikvision-style MPEG-PS (pack header + PSM + PES with 90 kHz PTS).
func GeneratePS(dir, codec string, seconds, fps int) (*Fixture, error) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return nil, ErrNoFFmpeg
	}
	if seconds <= 0 {
		seconds = 3
	}
	if fps <= 0 {
		fps = 20
	}
	vPath := filepath.Join(dir, "fixture."+codec)
	aPath := filepath.Join(dir, "fixture.aac")
	gop := strconv.Itoa(fps)
	var vArgs []string
	switch codec {
	case VideoH265:
		vArgs = []string{"-c:v", "libx265", "-x265-params", "log-level=none:bframes=0:keyint=" + gop + ":min-keyint=" + gop + ":scenecut=0:repeat-headers=1", "-f", "hevc"}
	case VideoH264:
		vArgs = []string{"-c:v", "libx264", "-bf", "0", "-g", gop, "-keyint_min", gop, "-sc_threshold", "0", "-x264-params", "repeat-headers=1", "-f", "h264"}
	default:
		return nil, fmt.Errorf("hik8000test: unsupported codec %q", codec)
	}
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", fmt.Sprintf("testsrc=size=320x240:rate=%d", fps),
		"-t", strconv.Itoa(seconds), "-pix_fmt", "yuv420p"}
	args = append(args, vArgs...)
	args = append(args, vPath)
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%w: video: %v: %s", ErrNoFFmpeg, err, out)
	}
	aArgs := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000",
		"-t", strconv.Itoa(seconds), "-c:a", "aac", "-ac", "1", "-b:a", "32k", "-f", "adts", aPath}
	if out, err := exec.Command("ffmpeg", aArgs...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%w: audio: %v: %s", ErrNoFFmpeg, err, out)
	}
	vES, err := os.ReadFile(vPath)
	if err != nil {
		return nil, err
	}
	aES, err := os.ReadFile(aPath)
	if err != nil {
		return nil, err
	}
	var aus [][]byte
	var streamType byte
	var videoFmt uint16
	if codec == VideoH265 {
		aus = SplitHEVCAccessUnits(vES)
		streamType, videoFmt = 0x24, 5
	} else {
		aus = SplitH264AccessUnits(vES)
		streamType, videoFmt = 0x1B, 1
	}
	adts := SplitADTS(aES)
	if len(aus) == 0 || len(adts) == 0 {
		return nil, fmt.Errorf("hik8000test: empty elementary streams (video=%d audio=%d)", len(aus), len(adts))
	}
	return &Fixture{
		IMKH:        IMKH(2, videoFmt, 0x2001, 16000),
		PS:          MuxPS(aus, streamType, fps, adts, 16000),
		VideoFrames: len(aus),
		AudioFrames: len(adts),
		FPS:         fps,
		Seconds:     seconds,
		Codec:       codec,
	}, nil
}

func splitNALs(es []byte) [][]byte {
	var nals [][]byte
	n := len(es)
	start := -1
	for i := 0; i+3 <= n; {
		if es[i] == 0 && es[i+1] == 0 && es[i+2] == 1 {
			if start >= 0 {
				end := i
				if end > start && es[end-1] == 0 {
					end--
				}
				nals = append(nals, es[start:end])
			}
			i += 3
			start = i
			continue
		}
		i++
	}
	if start >= 0 && start < n {
		nals = append(nals, es[start:])
	}
	return nals
}

// SplitHEVCAccessUnits groups Annex-B HEVC NAL units into access units
// (Annex-B framed with 4-byte start codes).
func SplitHEVCAccessUnits(es []byte) [][]byte {
	var aus [][]byte
	var cur []byte
	curHasVCL := false
	for _, nal := range splitNALs(es) {
		if len(nal) < 3 {
			continue
		}
		t := (nal[0] >> 1) & 0x3F
		isVCL := t < 32
		firstSlice := isVCL && nal[2]&0x80 != 0
		startsAU := (firstSlice && curHasVCL) || (!isVCL && (t == 32 || t == 33 || t == 34 || t == 35 || t == 39) && curHasVCL)
		if startsAU && len(cur) > 0 {
			aus = append(aus, cur)
			cur = nil
			curHasVCL = false
		}
		cur = append(cur, 0, 0, 0, 1)
		cur = append(cur, nal...)
		if isVCL {
			curHasVCL = true
		}
	}
	if len(cur) > 0 && curHasVCL {
		aus = append(aus, cur)
	}
	return aus
}

// SplitH264AccessUnits groups Annex-B H.264 NAL units into access units.
func SplitH264AccessUnits(es []byte) [][]byte {
	var aus [][]byte
	var cur []byte
	curHasVCL := false
	for _, nal := range splitNALs(es) {
		if len(nal) < 2 {
			continue
		}
		t := nal[0] & 0x1F
		isVCL := t >= 1 && t <= 5
		firstSlice := isVCL && nal[1]&0x80 != 0 // first_mb_in_slice == 0
		startsAU := (firstSlice && curHasVCL) || (!isVCL && (t == 6 || t == 7 || t == 8 || t == 9) && curHasVCL)
		if startsAU && len(cur) > 0 {
			aus = append(aus, cur)
			cur = nil
			curHasVCL = false
		}
		cur = append(cur, 0, 0, 0, 1)
		cur = append(cur, nal...)
		if isVCL {
			curHasVCL = true
		}
	}
	if len(cur) > 0 && curHasVCL {
		aus = append(aus, cur)
	}
	return aus
}

// SplitADTS splits an ADTS AAC elementary stream into frames (headers kept).
func SplitADTS(es []byte) [][]byte {
	var out [][]byte
	for len(es) >= 7 && es[0] == 0xFF && es[1]&0xF0 == 0xF0 {
		n := int(es[3]&0x03)<<11 | int(es[4])<<3 | int(es[5]>>5)
		if n < 7 || n > len(es) {
			break
		}
		out = append(out, es[:n])
		es = es[n:]
	}
	return out
}

// PackHeader returns a 14-byte MPEG-2 PS pack header.
func PackHeader() []byte {
	return []byte{0x00, 0x00, 0x01, 0xBA, 0x44, 0x00, 0x04, 0x00, 0x04, 0x01, 0x01, 0x89, 0xC3, 0xF8}
}

// PSM returns a Program Stream Map with one video (0xE0) + one audio (0xC0) ES.
func PSM(videoStreamType, audioStreamType byte) []byte {
	esMap := []byte{videoStreamType, 0xE0, 0x00, 0x00, audioStreamType, 0xC0, 0x00, 0x00}
	bodyLen := 2 + 2 + 2 + len(esMap) + 4
	out := make([]byte, 6+bodyLen)
	copy(out[0:4], []byte{0x00, 0x00, 0x01, 0xBC})
	binary.BigEndian.PutUint16(out[4:6], uint16(bodyLen))
	out[6] = 0xE1
	out[7] = 0xFF
	binary.BigEndian.PutUint16(out[10:12], uint16(len(esMap)))
	copy(out[12:], esMap)
	return out
}

func encodePTS(pts uint64) [5]byte {
	var p [5]byte
	p[0] = byte(0x21 | (((pts >> 30) & 0x07) << 1))
	p[1] = byte((pts >> 22) & 0xFF)
	p[2] = byte(0x01 | (((pts >> 15) & 0x7F) << 1))
	p[3] = byte((pts >> 7) & 0xFF)
	p[4] = byte(0x01 | ((pts & 0x7F) << 1))
	return p
}

// PES builds one PES packet (optionally with a 90 kHz PTS).
func PES(streamID byte, hasPTS bool, pts90k uint64, payload []byte) []byte {
	var opt []byte
	var flags byte
	if hasPTS {
		flags = 0x80
		p := encodePTS(pts90k)
		opt = p[:]
	}
	pesLen := 3 + len(opt) + len(payload)
	out := make([]byte, 6+pesLen)
	copy(out[0:4], []byte{0x00, 0x00, 0x01, streamID})
	binary.BigEndian.PutUint16(out[4:6], uint16(pesLen))
	out[6] = 0x80
	out[7] = flags
	out[8] = byte(len(opt))
	copy(out[9:], opt)
	copy(out[9+len(opt):], payload)
	return out
}

const maxPESPayload = 60000

// MuxPS interleaves video access units (fps) and ADTS frames (1024 samples
// each) by PTS into an MPEG-PS byte stream. Each video AU opens a new pack;
// AUs larger than one PES are split across consecutive PES packets with the
// PTS only on the first (as Hikvision firmware does). A PSM follows every
// keyframe pack.
func MuxPS(aus [][]byte, videoStreamType byte, fps int, adts [][]byte, sampleRate int) []byte {
	type item struct {
		pts   uint64
		video bool
		data  []byte
	}
	const basePTS = 90000
	items := make([]item, 0, len(aus)+len(adts))
	for i, au := range aus {
		items = append(items, item{pts: basePTS + uint64(i)*90000/uint64(fps), video: true, data: au})
	}
	for j, a := range adts {
		items = append(items, item{pts: basePTS + uint64(j)*1024*90000/uint64(sampleRate), data: a})
	}
	sort.SliceStable(items, func(a, b int) bool {
		if items[a].pts == items[b].pts {
			return items[a].video && !items[b].video
		}
		return items[a].pts < items[b].pts
	})
	var out []byte
	first := true
	for _, it := range items {
		if it.video {
			out = append(out, PackHeader()...)
			if first || isKeyAU(it.data, videoStreamType) {
				out = append(out, PSM(videoStreamType, 0x0F)...)
				first = false
			}
			for off := 0; off < len(it.data); off += maxPESPayload {
				end := off + maxPESPayload
				if end > len(it.data) {
					end = len(it.data)
				}
				out = append(out, PES(0xE0, off == 0, it.pts, it.data[off:end])...)
			}
			continue
		}
		out = append(out, PES(0xC0, true, it.pts, it.data)...)
	}
	out = append(out, PackHeader()...)
	return out
}

func isKeyAU(au []byte, streamType byte) bool {
	for _, nal := range splitNALs(au) {
		if len(nal) == 0 {
			continue
		}
		if streamType == 0x24 {
			t := (nal[0] >> 1) & 0x3F
			if t == 32 || (t >= 16 && t <= 21) {
				return true
			}
		} else {
			t := nal[0] & 0x1F
			if t == 7 || t == 5 {
				return true
			}
		}
	}
	return false
}
