package dahua

import (
	"bytes"
	"encoding/binary"
	"errors"
	"sync/atomic"
	"time"
)

// ErrEncryptedStream is returned by DHAVDemuxer when a frame carries Dahua's
// GDPR/AES stream encryption extension tag (0xB5), rather than emitting
// unreadable ciphertext into downstream video/audio decoders.
var ErrEncryptedStream = errors.New("dahua: DHAV stream is GDPR/AES encrypted; disable stream encryption on camera")

const (
	dhavStdHeaderLen = 24
	dhavFooterLen    = 8
	dhavMinFrameLen  = dhavStdHeaderLen + dhavFooterLen // 32 bytes
	dhavMaxFrameLen  = 0x13FFFFF                        // 20 MiB - 1 (StreamParsermd.dll ParseStdFrameHead)
	dhavMaxBufferLen = 24 << 20                         // safety cap against unbounded junk accumulation
)

var (
	dhavHeadMagic = []byte{'D', 'H', 'A', 'V'}
	dhavTailMagic = []byte{'d', 'h', 'a', 'v'}
)

// dhavSampleRates matches StreamParsermd.dll DAT_1800a61e0 (14 entries).
// Always bounds-checked before indexing; out-of-range indices default to 8000 Hz.
var dhavSampleRates = [14]int{
	8000,   // 0
	4000,   // 1
	8000,   // 2
	11025,  // 3
	16000,  // 4
	20000,  // 5
	22050,  // 6
	32000,  // 7
	44100,  // 8
	48000,  // 9
	96000,  // 10
	128000, // 11
	192000, // 12
	64000,  // 13
}

// FrameKind classifies a demuxed DHAV frame.
type FrameKind uint8

const (
	FrameUnknown FrameKind = iota
	FrameVideo
	FrameAudio
	FrameData
)

func (k FrameKind) String() string {
	switch k {
	case FrameVideo:
		return "video"
	case FrameAudio:
		return "audio"
	case FrameData:
		return "data"
	default:
		return "unknown"
	}
}

// CodecType identifies the elementary video or audio codec inside a DHAV payload.
type CodecType uint8

const (
	CodecUnknown CodecType = iota
	CodecH264
	CodecH265
	CodecMPEG4
	CodecMJPEG
	CodecAAC
	CodecG711A
	CodecG711U
	CodecPCM
	CodecG726
)

func (c CodecType) String() string {
	switch c {
	case CodecH264:
		return "H.264"
	case CodecH265:
		return "H.265"
	case CodecMPEG4:
		return "MPEG4"
	case CodecMJPEG:
		return "MJPEG"
	case CodecAAC:
		return "AAC"
	case CodecG711A:
		return "G.711A"
	case CodecG711U:
		return "G.711U"
	case CodecPCM:
		return "PCM"
	case CodecG726:
		return "G.726"
	default:
		return "unknown"
	}
}

// MediaFrame is a single demuxed video or audio unit from a DHAV stream.
// Video payloads are unmodified Annex-B NALUs; audio payloads are raw frames
// (ADTS AAC, G.711A/U, or PCM). Payload is owned by the caller.
type MediaFrame struct {
	Kind          FrameKind
	Codec         CodecType
	IsKeyframe    bool
	Channel       uint8
	Sequence      uint32
	EpochSec      uint32
	PTSMs         uint16
	TimestampMs   int64
	Width         int
	Height        int
	FPS           int
	SampleRate    int
	Channels      int
	BitsPerSample int
	Payload       []byte
}

// DHAVDemuxer incrementally reassembles and demuxes a streaming Dahua DHAV
// byte stream (as delivered inside DVRIP 0xbc live or 0xbb playback frames).
// Not safe for concurrent use without external synchronization.
type DHAVDemuxer struct {
	buf []byte

	// Remembered stream parameters (Dahua typically emits 0x80/0x81/0x82 on
	// I-frames and omits them on subsequent P/B frames).
	videoCodec    CodecType
	width         int
	height        int
	fps           int
	audioCodec    CodecType
	sampleRate    int
	audioChannels int
	bitsPerSample int

	// Continuous timestamp unwrapping state.
	ptsInit         bool
	sawPTS16Over999 bool
	lastPTS16       uint16
	lastEpoch       uint32
	unwrappedMs     int64

	// Optional naive wall-clock epoch filter (matching decodeDHAVPackedTime).
	// When maxEpochSec > 0, frames with non-zero EpochSec outside
	// [minEpochSec, maxEpochSec] (e.g. Dahua DHFS recycled ring-buffer clusters
	// from days/weeks earlier emitted at hourly .dav boundaries) are dropped
	// before touching timestamp unwrapping or stream metadata.
	minEpochSec uint32
	maxEpochSec uint32

	resyncBytes        atomic.Uint64
	skippedDataFrames  atomic.Uint64
	skippedStaleFrames atomic.Uint64
}

// NewDHAVDemuxer returns a fresh streaming DHAV demuxer.
func NewDHAVDemuxer() *DHAVDemuxer {
	return &DHAVDemuxer{}
}

// WallClockEpochSec converts a local/zoned time.Time into the naive wall-clock
// UTC epoch seconds used by DHAV packed timestamps (decodeDHAVPackedTime).
func WallClockEpochSec(t time.Time) uint32 {
	if t.IsZero() {
		return 0
	}
	wt := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
	if wt.Unix() <= 0 {
		return 0
	}
	return uint32(wt.Unix())
}

// SetEpochWindow restricts emitted frames (when EpochSec > 0) to
// [minEpochSec, maxEpochSec] in naive wall-clock UTC seconds. Pass (0, 0) to
// disable epoch filtering.
func (d *DHAVDemuxer) SetEpochWindow(minEpochSec, maxEpochSec uint32) {
	d.minEpochSec = minEpochSec
	d.maxEpochSec = maxEpochSec
}

// Reset clears any buffered bytes and remembered stream metadata.
func (d *DHAVDemuxer) Reset() {
	d.buf = d.buf[:0]
	d.videoCodec = CodecUnknown
	d.width = 0
	d.height = 0
	d.fps = 0
	d.audioCodec = CodecUnknown
	d.sampleRate = 0
	d.audioChannels = 0
	d.bitsPerSample = 0
	d.ptsInit = false
	d.sawPTS16Over999 = false
	d.lastPTS16 = 0
	d.lastEpoch = 0
	d.unwrappedMs = 0
}

// ResyncBytes returns the number of non-DHAV / corrupt bytes skipped while
// syncing onto valid DHAV frames. Safe to call concurrently with Feed.
func (d *DHAVDemuxer) ResyncBytes() uint64 { return d.resyncBytes.Load() }

// SkippedDataFrames returns the number of valid non-media (0xF1/0xF2/0x55)
// DHAV frames skipped gracefully. Safe to call concurrently with Feed.
func (d *DHAVDemuxer) SkippedDataFrames() uint64 { return d.skippedDataFrames.Load() }

// SkippedStaleFrames returns the number of DHAV frames dropped because their
// packed wall-clock epoch fell outside the configured SetEpochWindow range.
// Safe to call concurrently with Feed.
func (d *DHAVDemuxer) SkippedStaleFrames() uint64 { return d.skippedStaleFrames.Load() }

// Feed appends raw DHAV bytes (potentially split arbitrarily across TCP reads
// or prefixed with junk) and returns all complete video and audio frames parsed
// so far. Non-media data/aux frames (0xF1, 0xF2, 0x55, etc.) are skipped.
// If a frame carries GDPR/AES encryption tag 0xB5, Feed returns any frames
// parsed before it together with ErrEncryptedStream.
func (d *DHAVDemuxer) Feed(data []byte) ([]MediaFrame, error) {
	if len(data) > 0 {
		d.buf = append(d.buf, data...)
	}

	var frames []MediaFrame
	pos := 0
	buf := d.buf

	for pos < len(buf) {
		idx := bytes.Index(buf[pos:], dhavHeadMagic)
		if idx < 0 {
			// Retain at most 3 trailing bytes in case "DHAV" spans the next Feed call.
			keep := len(buf) - pos
			if keep > 3 {
				d.resyncBytes.Add(uint64(keep - 3))
				pos = len(buf) - 3
			}
			break
		}
		if idx > 0 {
			d.resyncBytes.Add(uint64(idx))
			pos += idx
		}

		rem := buf[pos:]
		if len(rem) < dhavStdHeaderLen {
			break // need more bytes for 24-byte standard header
		}

		if !dhavChecksumOK(rem[:dhavStdHeaderLen]) {
			pos++
			d.resyncBytes.Add(1)
			continue
		}

		frameLen := binary.LittleEndian.Uint32(rem[12:16])
		extLen := uint32(rem[22])
		if frameLen < dhavMinFrameLen+extLen || frameLen > dhavMaxFrameLen {
			pos++
			d.resyncBytes.Add(1)
			continue
		}

		if uint32(len(rem)) < frameLen {
			// Guard against pathological junk that accidentally matched header + checksum
			// with a multi-megabyte frameLen: cap total buffered bytes.
			if len(rem) > dhavMaxBufferLen {
				pos++
				d.resyncBytes.Add(1)
				continue
			}
			break // wait for the rest of this DHAV frame
		}

		pkt := rem[:frameLen]
		foot := pkt[frameLen-dhavFooterLen:]
		if !bytes.Equal(foot[:4], dhavTailMagic) || binary.LittleEndian.Uint32(foot[4:8]) != frameLen {
			pos++
			d.resyncBytes.Add(1)
			continue
		}

		// Valid complete DHAV packet. Advance past it before handling.
		pos += int(frameLen)

		frameType := pkt[4]
		channel := pkt[6]
		seq := binary.LittleEndian.Uint32(pkt[8:12])
		packedTime := binary.LittleEndian.Uint32(pkt[16:20])
		ptsMs := binary.LittleEndian.Uint16(pkt[20:22])
		ext := pkt[dhavStdHeaderLen : dhavStdHeaderLen+extLen]
		payloadSlice := pkt[dhavStdHeaderLen+extLen : frameLen-dhavFooterLen]

		var kind FrameKind
		var isKeyframe bool
		var frameVideoCodec CodecType
		switch frameType {
		case 0xFD:
			kind = FrameVideo
			isKeyframe = true
		case 0xFC, 0xFE:
			kind = FrameVideo
		case 0xFB:
			kind = FrameVideo
			isKeyframe = true
			frameVideoCodec = CodecMJPEG
		case 0xF0:
			kind = FrameAudio
		default:
			// 0xF1, 0xF2, 0x55, or other data/metadata/IVS frame — skip gracefully.
			d.skippedDataFrames.Add(1)
			continue
		}

		epochSec := decodeDHAVPackedTime(packedTime)
		if epochSec > 0 && d.maxEpochSec > 0 && (epochSec < d.minEpochSec || epochSec > d.maxEpochSec) {
			d.skippedStaleFrames.Add(1)
			continue
		}

		meta := parseDHAVExt(ext)
		if meta.encrypted {
			d.compact(pos)
			return frames, ErrEncryptedStream
		}

		tsMs := d.unwrapTimestamp(epochSec, ptsMs)

		payload := make([]byte, len(payloadSlice))
		copy(payload, payloadSlice)

		mf := MediaFrame{
			Kind:        kind,
			IsKeyframe:  isKeyframe,
			Channel:     channel,
			Sequence:    seq,
			EpochSec:    epochSec,
			PTSMs:       ptsMs,
			TimestampMs: tsMs,
			Payload:     payload,
		}

		switch kind {
		case FrameVideo:
			if meta.videoCodec != CodecUnknown {
				d.videoCodec = meta.videoCodec
			} else if frameVideoCodec != CodecUnknown {
				d.videoCodec = frameVideoCodec
			} else if d.videoCodec == CodecUnknown && isKeyframe {
				d.videoCodec = inferVideoCodecFromAnnexB(payload)
			}
			if meta.width > 0 {
				d.width = meta.width
			}
			if meta.height > 0 {
				d.height = meta.height
			}
			if meta.fps > 0 {
				d.fps = meta.fps
			}
			mf.Codec = d.videoCodec
			mf.Width = d.width
			mf.Height = d.height
			mf.FPS = d.fps

		case FrameAudio:
			if meta.audioCodec != CodecUnknown {
				d.audioCodec = meta.audioCodec
			}
			if meta.sampleRate > 0 {
				d.sampleRate = meta.sampleRate
			}
			if meta.channels > 0 {
				d.audioChannels = meta.channels
			}
			if meta.bitsPerSample > 0 {
				d.bitsPerSample = meta.bitsPerSample
			}
			mf.Codec = d.audioCodec
			mf.SampleRate = d.sampleRate
			mf.Channels = d.audioChannels
			mf.BitsPerSample = d.bitsPerSample
		}

		frames = append(frames, mf)
	}

	d.compact(pos)
	return frames, nil
}

func (d *DHAVDemuxer) compact(pos int) {
	if pos <= 0 {
		return
	}
	if pos >= len(d.buf) {
		if cap(d.buf) > 1<<20 {
			d.buf = nil
		} else {
			d.buf = d.buf[:0]
		}
		return
	}
	n := copy(d.buf, d.buf[pos:])
	d.buf = d.buf[:n]
}

func dhavChecksumOK(hdr []byte) bool {
	var sum byte
	for i := 0; i < dhavStdHeaderLen-1; i++ {
		sum += hdr[i]
	}
	return sum == hdr[dhavStdHeaderLen-1]
}

func decodeDHAVPackedTime(u uint32) uint32 {
	if u == 0 {
		return 0
	}
	year := int((u>>26)&0x3F) + 2000
	month := int((u >> 22) & 0x0F)
	day := int((u >> 17) & 0x1F)
	hour := int((u >> 12) & 0x1F)
	min := int((u >> 6) & 0x3F)
	sec := int(u & 0x3F)
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 23 || min > 59 || sec > 59 {
		return 0
	}
	t := time.Date(year, time.Month(month), day, hour, min, sec, 0, time.UTC)
	if t.Unix() < 0 {
		return 0
	}
	return uint32(t.Unix())
}

func (d *DHAVDemuxer) unwrapTimestamp(epochSec uint32, ptsMs uint16) int64 {
	if ptsMs >= 1000 {
		d.sawPTS16Over999 = true
	}
	if !d.ptsInit {
		d.ptsInit = true
		d.lastPTS16 = ptsMs
		d.lastEpoch = epochSec
		d.unwrappedMs = int64(ptsMs)
		return d.unwrappedMs
	}

	var epDelta int64
	hasEpoch := epochSec > 0 && d.lastEpoch > 0
	if hasEpoch {
		epDelta = int64(epochSec) - int64(d.lastEpoch)
	}

	frameStepMs := int64(40)
	if d.fps >= 1 && d.fps <= 120 {
		frameStepMs = int64(1000 / d.fps)
		if frameStepMs < 1 {
			frameStepMs = 1
		}
	}

	switch {
	case epDelta > 300:
		// Absurd forward epoch jump (>5 min, e.g. recycled DHFS cluster or sudden
		// NTP step when no epoch window is active): keep PTS continuous instead of
		// exploding unwrappedMs by hours/days and triggering premature clip EOF.
		d.unwrappedMs += frameStepMs
	case epDelta > 30:
		// Real motion/recording gap (31..300s) exceeding signed 16-bit ms range.
		d.unwrappedMs += epDelta * 1000
	case epDelta < -30:
		// Backward clock jump across file/cluster boundary: never step unwrappedMs backward.
		d.unwrappedMs += frameStepMs
	case !d.sawPTS16Over999 && epDelta > 0 && int(d.lastPTS16)-int(ptsMs) > 500:
		// Firmware emitting 0..999 ms-within-second wrapping forward on second tick.
		d.unwrappedMs += epDelta*1000 + int64(ptsMs) - int64(d.lastPTS16)
	case !d.sawPTS16Over999 && epDelta < 0 && int(ptsMs)-int(d.lastPTS16) > 500:
		// Symmetric reverse A/V interleave jitter across a second tick in 0..999 ms mode.
		d.unwrappedMs += epDelta*1000 + int64(ptsMs) - int64(d.lastPTS16)
	default:
		// Standard Dahua 16-bit wrapping millisecond counter (0..65535) or
		// small A/V interleave jitter without wrapping. Detect .dav file-boundary
		// PTS counter resets (e.g. Imou/Dahua SD segments resetting ptsMs to 0
		// while epochSec only advanced 0..30s) so multi-file clips stay strictly
		// monotonic without -20s backward or +20s forward jumps.
		ptsDelta := int64(int16(ptsMs - d.lastPTS16))
		if hasEpoch && (ptsDelta-epDelta*1000 > 2500 || epDelta*1000-ptsDelta > 2500) {
			step := epDelta * 1000
			if step <= 0 {
				step = frameStepMs
			}
			d.unwrappedMs += step
		} else if !hasEpoch && (ptsDelta < -2500 || ptsDelta > 10000) {
			d.unwrappedMs += frameStepMs
		} else {
			d.unwrappedMs += ptsDelta
		}
	}

	d.lastPTS16 = ptsMs
	if epochSec > 0 {
		d.lastEpoch = epochSec
	}
	return d.unwrappedMs
}

type dhavExtMeta struct {
	videoCodec    CodecType
	width         int
	height        int
	exactDims     bool
	fps           int
	audioCodec    CodecType
	sampleRate    int
	channels      int
	bitsPerSample int
	encrypted     bool
}

// parseDHAVExt parses Dahua's DHAV extended header tags per StreamParsermd.dll
// ParseExtHead (0x180044650), SetFrameEncodeType (0x180043620), and
// SetAudioAttr (0x180043710 / 0x180043800).
func parseDHAVExt(ext []byte) dhavExtMeta {
	var m dhavExtMeta
	for i := 0; i < len(ext); {
		tag := ext[i]
		var step int
		switch tag {
		case 0x80:
			step = 4
			if i+4 <= len(ext) && !m.exactDims {
				if w := int(ext[i+2]) * 8; w > 0 {
					m.width = w
				}
				if h := int(ext[i+3]) * 8; h > 0 {
					m.height = h
				}
			}

		case 0x81:
			step = 4
			if i+4 <= len(ext) {
				if c := mapDHAVVideoCodec(ext[i+2]); c != CodecUnknown {
					m.videoCodec = c
				}
				if ext[i+3] > 0 {
					m.fps = int(ext[i+3])
				}
			}

		case 0x82:
			step = 8
			if i+8 <= len(ext) {
				w := int(binary.LittleEndian.Uint16(ext[i+4 : i+6]))
				h := int(binary.LittleEndian.Uint16(ext[i+6 : i+8]))
				if w > 0 && h > 0 {
					m.width = w
					m.height = h
					m.exactDims = true
				}
			}

		case 0x83:
			step = 4
			if i+4 <= len(ext) {
				ch := int(ext[i+1])
				if ch == 0 {
					ch = 1
				}
				m.channels = ch
				if ac, bps := mapDHAVAudioCodec(ext[i+2]); ac != CodecUnknown {
					m.audioCodec = ac
					m.bitsPerSample = bps
				}
				m.sampleRate = lookupDHAVSampleRate(ext[i+3])
			}

		case 0x8A:
			step = 8
			if i+8 <= len(ext) {
				if c := mapDHAVVideoCodec(ext[i+2]); c != CodecUnknown {
					m.videoCodec = c
				}
				w := int(binary.LittleEndian.Uint16(ext[i+4 : i+6]))
				h := int(binary.LittleEndian.Uint16(ext[i+6 : i+8]))
				if w > 0 && h > 0 {
					m.width = w
					m.height = h
					m.exactDims = true
				}
			}

		case 0x8C:
			step = 8
			if i+8 <= len(ext) {
				ch := int(ext[i+2])
				if ch == 0 {
					ch = 1
				}
				m.channels = ch
				if ac, bps := mapDHAVAudioCodec(ext[i+3]); ac != CodecUnknown {
					m.audioCodec = ac
					m.bitsPerSample = bps
				}
				m.sampleRate = lookupDHAVSampleRate(ext[i+4])
			}

		case 0x88, 0x91, 0x92, 0x93, 0x95, 0x9A, 0x9B:
			step = 8

		case 0x84, 0x85, 0x89, 0x8B, 0x94, 0x96, 0xA0, 0xA1:
			step = 4

		case 0x99:
			if i+8 <= len(ext) {
				step = 8 + int(ext[i+2])*int(ext[i+3])*16
			} else {
				step = len(ext) - i
			}

		case 0x9C:
			if i+8 <= len(ext) {
				step = 8 + int(binary.LittleEndian.Uint16(ext[i+4:i+6]))
			} else {
				step = len(ext) - i
			}

		case 0xB0, 0xB1, 0xB2, 0xB3, 0xB4:
			if i+1 < len(ext) && ext[i+1] > 2 {
				step = int(ext[i+1])
			} else {
				step = 4
			}

		case 0xB5:
			// GDPR / AES-256 encrypted stream metadata.
			m.encrypted = true
			if i+1 < len(ext) && ext[i+1] > 2 {
				step = int(ext[i+1])
			} else {
				step = 4
			}

		default:
			if tag > 0xB5 {
				if i+1 < len(ext) && ext[i+1] > 0 {
					step = int(ext[i+1])
				} else {
					step = 4
				}
			} else {
				step = 4
			}
		}

		if step <= 0 {
			break
		}
		i += step
	}
	return m
}

func mapDHAVVideoCodec(id byte) CodecType {
	switch id {
	case 1, 3:
		return CodecMPEG4
	case 2, 8:
		return CodecH264
	case 4, 5:
		return CodecMJPEG
	case 0x0C:
		return CodecH265
	default:
		return CodecUnknown
	}
}

func mapDHAVAudioCodec(id byte) (CodecType, int) {
	switch id {
	case 0x0A, 0x16:
		return CodecG711U, 16
	case 0x0E:
		return CodecG711A, 16
	case 0x1A:
		return CodecAAC, 16
	case 0x07, 0x30:
		return CodecPCM, 8
	case 0x10, 0x15:
		return CodecPCM, 16
	default:
		if id >= 0x1B && id <= 0x2C {
			return CodecG726, 16
		}
		return CodecUnknown, 0
	}
}

func lookupDHAVSampleRate(idx byte) int {
	if int(idx) < len(dhavSampleRates) {
		return dhavSampleRates[idx]
	}
	return 8000
}

// SplitAnnexBNALUs splits an Annex-B H.264/H.265 bitstream on 3-byte (00 00 01)
// and 4-byte (00 00 00 01) start codes and returns views of the raw NALU bytes
// without start codes. Empty NALUs are omitted.
func SplitAnnexBNALUs(data []byte) [][]byte {
	var nalus [][]byte
	n := len(data)
	i := 0

	// Find first start code.
	start := -1
	for i+2 < n {
		if data[i] == 0 && data[i+1] == 0 {
			if data[i+2] == 1 {
				start = i + 3
				i = start
				break
			}
			if i+3 < n && data[i+2] == 0 && data[i+3] == 1 {
				start = i + 4
				i = start
				break
			}
		}
		i++
	}
	if start < 0 {
		return nil
	}

	for i+2 < n {
		if data[i] == 0 && data[i+1] == 0 {
			if data[i+2] == 1 {
				end := i
				for end > start && data[end-1] == 0 {
					end--
				}
				if end > start {
					nalus = append(nalus, data[start:end])
				}
				start = i + 3
				i = start
				continue
			}
			if i+3 < n && data[i+2] == 0 && data[i+3] == 1 {
				end := i
				for end > start && data[end-1] == 0 {
					end--
				}
				if end > start {
					nalus = append(nalus, data[start:end])
				}
				start = i + 4
				i = start
				continue
			}
		}
		i++
	}

	if start < n {
		nalus = append(nalus, data[start:n])
	}
	return nalus
}

// ExtractH264Params extracts copies of the first H.264 SPS (NALU type 7) and
// PPS (NALU type 8) found in an Annex-B bitstream. Returning copies avoids
// pinning the full keyframe buffer when parameter sets are cached.
func ExtractH264Params(annexB []byte) (sps, pps []byte) {
	for _, nalu := range SplitAnnexBNALUs(annexB) {
		if len(nalu) == 0 {
			continue
		}
		switch nalu[0] & 0x1F {
		case 7:
			if sps == nil {
				sps = append([]byte(nil), nalu...)
			}
		case 8:
			if pps == nil {
				pps = append([]byte(nil), nalu...)
			}
		}
		if sps != nil && pps != nil {
			break
		}
	}
	return sps, pps
}

// ExtractH265Params extracts copies of the first H.265/HEVC VPS (NALU type 32),
// SPS (33), and PPS (34) found in an Annex-B bitstream. Returning copies avoids
// pinning the full keyframe buffer when parameter sets are cached.
func ExtractH265Params(annexB []byte) (vps, sps, pps []byte) {
	for _, nalu := range SplitAnnexBNALUs(annexB) {
		if len(nalu) < 2 {
			continue
		}
		switch (nalu[0] >> 1) & 0x3F {
		case 32:
			if vps == nil {
				vps = append([]byte(nil), nalu...)
			}
		case 33:
			if sps == nil {
				sps = append([]byte(nil), nalu...)
			}
		case 34:
			if pps == nil {
				pps = append([]byte(nil), nalu...)
			}
		}
		if vps != nil && sps != nil && pps != nil {
			break
		}
	}
	return vps, sps, pps
}

func inferVideoCodecFromAnnexB(annexB []byte) CodecType {
	if vps, sps, _ := ExtractH265Params(annexB); vps != nil && sps != nil {
		return CodecH265
	}
	if sps, pps := ExtractH264Params(annexB); sps != nil && pps != nil {
		return CodecH264
	}
	return CodecUnknown
}
