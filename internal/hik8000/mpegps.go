package hik8000

import (
	"encoding/binary"
	"fmt"
	"sync/atomic"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
)

const (
	imkhHeaderSize  = 40
	psMaxBufferSize = 8 << 20
	psMaxVideoAUSz  = 4 << 20
)

// IMKHHeader holds the parsed 40-byte Hikvision system header (HIKVISION_MEDIA_INFO)
// returned inside the 52-byte RealPlay setup reply.
type IMKHHeader struct {
	Magic              [4]byte
	Version            uint32
	SysFormat          uint16 // 2 = MPEG-PS, 1 = Hik private
	VideoFormat        uint16 // 1 = H.264, 5 = H.265/HEVC, 2 = MPEG2, 3 = MPEG4
	AudioFormat        uint16 // 0x7111 = G.711u, 0x7110 = G.711a, 0x7221 = G.722, 0x2001 = AAC
	AudioChannels      uint8
	AudioBitsPerSample uint8
	AudioSampleRate    uint32
	AudioBitrate       uint32
	Raw                [imkhHeaderSize]byte
}

// ParseIMKHHeader parses a 40-byte Hikvision "IMKH" system header.
func ParseIMKHHeader(b []byte) (IMKHHeader, error) {
	if len(b) < imkhHeaderSize {
		return IMKHHeader{}, fmt.Errorf("hik8000: IMKH header too short (%dB < %dB)", len(b), imkhHeaderSize)
	}
	if b[0] != 'I' || b[1] != 'M' || b[2] != 'K' || b[3] != 'H' {
		return IMKHHeader{}, fmt.Errorf("hik8000: invalid IMKH magic %x", b[:4])
	}
	var h IMKHHeader
	copy(h.Magic[:], b[0:4])
	h.Version = binary.LittleEndian.Uint32(b[0x04:0x08])
	h.SysFormat = binary.LittleEndian.Uint16(b[0x08:0x0A])
	h.VideoFormat = binary.LittleEndian.Uint16(b[0x0A:0x0C])
	h.AudioFormat = binary.LittleEndian.Uint16(b[0x0C:0x0E])
	h.AudioChannels = b[0x0E]
	h.AudioBitsPerSample = b[0x0F]
	h.AudioSampleRate = binary.LittleEndian.Uint32(b[0x10:0x14])
	h.AudioBitrate = binary.LittleEndian.Uint32(b[0x14:0x18])
	copy(h.Raw[:], b[:imkhHeaderSize])
	return h, nil
}

// VideoCodec maps IMKH videoFormat to dahua.CodecType.
func (h IMKHHeader) VideoCodec() dahua.CodecType {
	switch h.VideoFormat {
	case 1:
		return dahua.CodecH264
	case 5:
		return dahua.CodecH265
	case 3:
		return dahua.CodecMPEG4
	default:
		return dahua.CodecUnknown
	}
}

// AudioCodec maps IMKH audioFormat to dahua.CodecType.
func (h IMKHHeader) AudioCodec() dahua.CodecType {
	switch h.AudioFormat {
	case 0x2001:
		return dahua.CodecAAC
	case 0x7110:
		return dahua.CodecG711A
	case 0x7111:
		return dahua.CodecG711U
	case 0x7221:
		return dahua.CodecG726
	default:
		return dahua.CodecUnknown
	}
}

// MPEGPSDemuxer incrementally demuxes a Hikvision/EZVIZ MPEG-PS byte stream
// into elementary video (Annex-B H.264/H.265) and audio (AAC/G.711) MediaFrames,
// detecting PES encryption bits ((pes[6]>>4)&3) and optionally decrypting
// 3-round or 10-round AES-128-ECB encrypted frames in-place.
//
// Not safe for concurrent Feed calls without external synchronization.
type MPEGPSDemuxer struct {
	buf     []byte
	channel uint8

	// Remembered stream metadata seeded from IMKH and refined by PSM/SPS/ADTS.
	videoCodec    dahua.CodecType
	width         int
	height        int
	audioCodec    dahua.CodecType
	imkhAudioFmt  uint16
	sampleRate    int
	audioChannels int
	bitsPerSample int

	// Optional AES-128 stream decryption state.
	hasKey            bool
	streamKey         [16]byte
	allowEncryptedRaw bool

	// Pending video access unit accumulated across consecutive 0xE0 PES packets.
	videoAU      []byte
	videoHasPTS  bool
	videoPTS90k  uint64
	videoPTSMs   int64
	videoEncMode uint8
	videoSeq     uint32
	audioSeq     uint32

	// 33-bit 90 kHz PTS unwrap state (accumulated in raw ticks to avoid drift).
	ptsInit       bool
	lastPTS33     uint64
	ptsTotalTicks int64

	resyncBytes atomic.Uint64
	encryptMode atomic.Uint32
}

// NewMPEGPSDemuxer creates a new streaming MPEG-PS demuxer optionally seeded
// with an IMKH system header and 1-based channel number.
func NewMPEGPSDemuxer(hdr *IMKHHeader, channel uint8) *MPEGPSDemuxer {
	d := &MPEGPSDemuxer{channel: channel}
	if hdr != nil {
		d.ApplyIMKH(*hdr)
	}
	return d
}

// ApplyIMKH seeds initial video/audio codec and audio parameters from an IMKH header.
func (d *MPEGPSDemuxer) ApplyIMKH(h IMKHHeader) {
	if vc := h.VideoCodec(); vc != dahua.CodecUnknown {
		d.videoCodec = vc
	}
	if ac := h.AudioCodec(); ac != dahua.CodecUnknown {
		d.audioCodec = ac
	}
	d.imkhAudioFmt = h.AudioFormat
	if h.AudioSampleRate > 0 {
		d.sampleRate = int(h.AudioSampleRate)
	}
	if h.AudioChannels > 0 {
		d.audioChannels = int(h.AudioChannels)
	}
	if h.AudioBitsPerSample > 0 {
		d.bitsPerSample = int(h.AudioBitsPerSample)
	}
}

// SetStreamKey configures a 16-byte AES-128 key for decrypting encrypted PES frames.
func (d *MPEGPSDemuxer) SetStreamKey(key [16]byte) {
	d.streamKey = key
	d.hasKey = true
}

// ClearStreamKey removes any configured AES decryption key.
func (d *MPEGPSDemuxer) ClearStreamKey() {
	d.streamKey = [16]byte{}
	d.hasKey = false
}

// SetAllowEncryptedRaw controls whether encrypted frames without a key are
// emitted raw (for diagnostic key-probing) instead of returning ErrEncryptedStream.
func (d *MPEGPSDemuxer) SetAllowEncryptedRaw(allow bool) {
	d.allowEncryptedRaw = allow
}

// ResyncBytes returns the count of non-PS bytes skipped while resynchronizing.
func (d *MPEGPSDemuxer) ResyncBytes() uint64 { return d.resyncBytes.Load() }

// LastEncryptMode returns the last non-zero PES encryption mode observed
// (0 = clear, 1 = AES-128 3-round, 2 = AES-128 10-round).
func (d *MPEGPSDemuxer) LastEncryptMode() uint8 { return uint8(d.encryptMode.Load()) }

// Reset clears internal buffers and pending access unit state.
func (d *MPEGPSDemuxer) Reset() {
	d.buf = d.buf[:0]
	d.videoAU = d.videoAU[:0]
	d.videoHasPTS = false
	d.videoPTS90k = 0
	d.videoPTSMs = 0
	d.videoEncMode = 0
	d.ptsInit = false
	d.lastPTS33 = 0
	d.ptsTotalTicks = 0
}

// Feed appends raw MPEG-PS bytes and returns all complete video and audio frames
// demuxed so far. If an encrypted frame is encountered with no decryption key
// configured (and AllowEncryptedRaw == false), returns prior frames plus ErrEncryptedStream.
func (d *MPEGPSDemuxer) Feed(data []byte) ([]dahua.MediaFrame, error) {
	if len(data) > 0 {
		d.buf = append(d.buf, data...)
	}

	var frames []dahua.MediaFrame
	pos := 0
	buf := d.buf

	for pos < len(buf) {
		idx := findPSStartCode(buf[pos:])
		if idx < 0 {
			// Retain at most 3 trailing bytes in case 00 00 01 XX spans calls.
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
		if len(rem) < 4 {
			break
		}
		code := rem[3]

		switch {
		case code == 0xBA: // Pack Header
			if len(rem) < 14 {
				// Wait for full MPEG-2 pack header.
				goto doneLoop
			}
			var packLen int
			if (rem[4] & 0xC0) == 0x40 {
				// MPEG-2 PS pack header: 14 bytes + pack_stuffing_length.
				packLen = 14 + int(rem[13]&0x07)
			} else if (rem[4] & 0xF0) == 0x20 {
				// MPEG-1 PS pack header: 12 bytes.
				packLen = 12
			} else {
				pos++
				d.resyncBytes.Add(1)
				continue
			}
			if len(rem) < packLen {
				goto doneLoop
			}
			// Pack header marks a video access unit boundary.
			if frame, ok, err := d.flushVideoAU(); err != nil {
				d.compact(pos)
				return frames, err
			} else if ok {
				frames = append(frames, frame)
			}
			pos += packLen

		case code == 0xB9: // MPEG Program End
			if frame, ok, err := d.flushVideoAU(); err != nil {
				d.compact(pos + 4)
				return frames, err
			} else if ok {
				frames = append(frames, frame)
			}
			pos += 4

		case code == 0xBB: // System Header
			if len(rem) < 6 {
				goto doneLoop
			}
			total := 6 + int(binary.BigEndian.Uint16(rem[4:6]))
			if len(rem) < total {
				goto doneLoop
			}
			pos += total

		case code == 0xBC: // Program Stream Map (PSM)
			if len(rem) < 6 {
				goto doneLoop
			}
			total := 6 + int(binary.BigEndian.Uint16(rem[4:6]))
			if len(rem) < total {
				goto doneLoop
			}
			d.parsePSM(rem[:total])
			pos += total

		case code >= 0xE0 && code <= 0xEF: // Video PES
			total, complete := pesPacketLength(rem)
			if !complete {
				if len(rem) > psMaxBufferSize {
					pos++
					d.resyncBytes.Add(1)
					continue
				}
				goto doneLoop
			}
			pkt := rem[:total]
			pos += total

			encMode, hasPTS, pts90k, payload, ok := parsePES(pkt)
			if !ok || len(payload) == 0 {
				continue
			}
			if encMode != 0 {
				d.encryptMode.Store(uint32(encMode))
			}

			// If a new video PES carries a distinct PTS, flush the previous AU first.
			if len(d.videoAU) > 0 && hasPTS && d.videoHasPTS && pts90k != d.videoPTS90k {
				if frame, okF, err := d.flushVideoAU(); err != nil {
					d.compact(pos)
					return frames, err
				} else if okF {
					frames = append(frames, frame)
				}
			}

			if len(d.videoAU) == 0 {
				d.videoHasPTS = hasPTS
				if hasPTS {
					d.videoPTS90k = pts90k
					d.videoPTSMs = d.unwrapPTS(pts90k)
				}
				d.videoEncMode = encMode
			} else if encMode != 0 {
				d.videoEncMode = encMode
			}

			if len(d.videoAU)+len(payload) <= psMaxVideoAUSz {
				d.videoAU = append(d.videoAU, payload...)
			}

		case code >= 0xC0 && code <= 0xDF: // Audio PES
			total, complete := pesPacketLength(rem)
			if !complete {
				if len(rem) > psMaxBufferSize {
					pos++
					d.resyncBytes.Add(1)
					continue
				}
				goto doneLoop
			}
			pkt := rem[:total]
			pos += total

			encMode, hasPTS, pts90k, payload, ok := parsePES(pkt)
			if !ok || len(payload) == 0 {
				continue
			}
			if encMode != 0 {
				d.encryptMode.Store(uint32(encMode))
			}
			frame, err := d.buildAudioFrame(encMode, hasPTS, pts90k, payload)
			if err != nil {
				d.compact(pos)
				return frames, err
			}
			frames = append(frames, frame)

		case code == 0xBD || code == 0xBE || code == 0xBF || code >= 0xF0:
			// Private stream 1/2, padding stream, ECM/EMM, etc.
			if len(rem) < 6 {
				goto doneLoop
			}
			total := 6 + int(binary.BigEndian.Uint16(rem[4:6]))
			if len(rem) < total {
				goto doneLoop
			}
			pos += total

		default:
			pos++
			d.resyncBytes.Add(1)
		}
	}

doneLoop:
	d.compact(pos)
	return frames, nil
}

// Flush finalizes any buffered video access unit (e.g. at EOF).
func (d *MPEGPSDemuxer) Flush() ([]dahua.MediaFrame, error) {
	frame, ok, err := d.flushVideoAU()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return []dahua.MediaFrame{frame}, nil
}

func (d *MPEGPSDemuxer) compact(pos int) {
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

// findPSStartCode returns the offset of the next MPEG-PS packet start code
// (00 00 01 XX where XX >= 0xB9), or -1 if none is present.
func findPSStartCode(b []byte) int {
	n := len(b)
	for i := 0; i+3 < n; i++ {
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 && b[i+3] >= 0xB9 {
			return i
		}
	}
	return -1
}

// pesPacketLength computes the total length of a PES packet starting at rem[0:4].
// Handles standard bounded PES (pesLen > 0) and unbounded video PES (pesLen == 0)
// by scanning for the next PS start code.
func pesPacketLength(rem []byte) (int, bool) {
	if len(rem) < 9 {
		return 0, false
	}
	pesLen := int(binary.BigEndian.Uint16(rem[4:6]))
	if pesLen > 0 {
		total := 6 + pesLen
		if len(rem) < total {
			return 0, false
		}
		return total, true
	}
	// Unbounded PES packet (length == 0): ends at the next PS start code.
	hdrEnd := 9 + int(rem[8])
	if hdrEnd > len(rem) {
		return 0, false
	}
	next := findPSStartCode(rem[hdrEnd:])
	if next < 0 {
		return 0, false
	}
	return hdrEnd + next, true
}

func parsePES(pkt []byte) (encMode uint8, hasPTS bool, pts90k uint64, payload []byte, ok bool) {
	if len(pkt) < 9 {
		return 0, false, 0, nil, false
	}
	// MPEG-2 PES header marker bits: (pkt[6] & 0xC0) == 0x80.
	// Hikvision places stream encryption mode in bits 5..4 of pkt[6] (PES_scrambling_control).
	encMode = (pkt[6] >> 4) & 0x03
	ptsFlags := pkt[7] & 0xC0
	hdrDataLen := int(pkt[8])
	payloadOff := 9 + hdrDataLen
	if payloadOff > len(pkt) {
		return 0, false, 0, nil, false
	}
	if (ptsFlags&0x80) != 0 && hdrDataLen >= 5 && 14 <= len(pkt) {
		p := pkt[9:14]
		pts90k = (uint64(p[0]&0x0E) << 29) |
			(uint64(p[1]) << 22) |
			(uint64(p[2]&0xFE) << 14) |
			(uint64(p[3]) << 7) |
			(uint64(p[4]) >> 1)
		hasPTS = true
	}
	return encMode, hasPTS, pts90k, pkt[payloadOff:], true
}

func (d *MPEGPSDemuxer) parsePSM(pkt []byte) {
	if len(pkt) < 12 {
		return
	}
	psInfoLen := int(binary.BigEndian.Uint16(pkt[8:10]))
	esMapOff := 10 + psInfoLen
	if esMapOff+2 > len(pkt) {
		return
	}
	esMapLen := int(binary.BigEndian.Uint16(pkt[esMapOff : esMapOff+2]))
	end := esMapOff + 2 + esMapLen
	if end > len(pkt) {
		end = len(pkt)
	}
	for p := esMapOff + 2; p+4 <= end; {
		streamType := pkt[p]
		esID := pkt[p+1]
		esInfoLen := int(binary.BigEndian.Uint16(pkt[p+2 : p+4]))
		p += 4 + esInfoLen

		if esID >= 0xE0 && esID <= 0xEF {
			switch streamType {
			case 0x1B:
				d.videoCodec = dahua.CodecH264
			case 0x24:
				d.videoCodec = dahua.CodecH265
			case 0x10:
				d.videoCodec = dahua.CodecMPEG4
			}
		} else if esID >= 0xC0 && esID <= 0xDF {
			switch streamType {
			case 0x0F, 0x11:
				d.audioCodec = dahua.CodecAAC
			case 0x90:
				if d.imkhAudioFmt == 0x7111 {
					d.audioCodec = dahua.CodecG711U
				} else {
					d.audioCodec = dahua.CodecG711A
				}
			case 0x91:
				d.audioCodec = dahua.CodecG711U
			case 0x92:
				d.audioCodec = dahua.CodecG726
			case 0x80:
				d.audioCodec = dahua.CodecPCM
			}
		}
	}
}

func (d *MPEGPSDemuxer) unwrapPTS(pts33 uint64) int64 {
	const wrapMask = (uint64(1) << 33) - 1
	pts33 &= wrapMask
	if !d.ptsInit {
		d.ptsInit = true
		d.lastPTS33 = pts33
		d.ptsTotalTicks = int64(pts33)
		return d.ptsTotalTicks / 90
	}
	// Signed 33-bit delta in 90 kHz ticks.
	delta := (int64(pts33) - int64(d.lastPTS33)) << 31 >> 31
	d.lastPTS33 = pts33
	d.ptsTotalTicks += delta
	return d.ptsTotalTicks / 90
}

func encModeToRounds(mode uint8) int {
	switch mode {
	case 1:
		return 3
	case 2:
		return 10
	default:
		return 0
	}
}

func (d *MPEGPSDemuxer) flushVideoAU() (dahua.MediaFrame, bool, error) {
	if len(d.videoAU) == 0 {
		return dahua.MediaFrame{}, false, nil
	}
	payload := make([]byte, len(d.videoAU))
	copy(payload, d.videoAU)
	encMode := d.videoEncMode
	tsMs := d.videoPTSMs

	d.videoAU = d.videoAU[:0]
	d.videoHasPTS = false
	d.videoPTS90k = 0
	d.videoEncMode = 0

	rounds := encModeToRounds(encMode)
	if rounds > 0 {
		if !d.hasKey {
			if !d.allowEncryptedRaw {
				return dahua.MediaFrame{}, false, ErrEncryptedStream
			}
		} else {
			codec := d.videoCodec
			if codec == dahua.CodecUnknown && looksLikeEncryptedHEVC(payload) {
				codec = dahua.CodecH265
			}
			if codec == dahua.CodecH265 {
				DecryptH265Frame(payload, d.streamKey, rounds)
			} else {
				DecryptH264Frame(payload, d.streamKey, rounds)
			}
		}
	}

	if d.videoCodec == dahua.CodecUnknown {
		d.videoCodec = inferVideoCodec(payload)
	}
	isKey := isAnnexBKeyframe(payload, d.videoCodec)

	// Extract dimensions from SPS when present (and payload is decrypted/clear).
	if rounds == 0 || d.hasKey {
		switch d.videoCodec {
		case dahua.CodecH264:
			if sps, _ := dahua.ExtractH264Params(payload); len(sps) > 0 {
				if info, err := fmp4.ParseH264SPS(sps); err == nil && info.Width > 0 && info.Height > 0 {
					d.width = info.Width
					d.height = info.Height
				}
			}
		case dahua.CodecH265:
			if _, sps, _ := dahua.ExtractH265Params(payload); len(sps) > 0 {
				if info, err := fmp4.ParseH265SPS(sps); err == nil && info.Width > 0 && info.Height > 0 {
					d.width = info.Width
					d.height = info.Height
				}
			}
		}
	}

	d.videoSeq++
	return dahua.MediaFrame{
		Kind:        dahua.FrameVideo,
		Codec:       d.videoCodec,
		IsKeyframe:  isKey,
		Channel:     d.channel,
		Sequence:    d.videoSeq,
		TimestampMs: tsMs,
		Width:       d.width,
		Height:      d.height,
		Payload:     payload,
	}, true, nil
}

func (d *MPEGPSDemuxer) buildAudioFrame(encMode uint8, hasPTS bool, pts90k uint64, raw []byte) (dahua.MediaFrame, error) {
	payload := make([]byte, len(raw))
	copy(payload, raw)

	rounds := encModeToRounds(encMode)
	if rounds > 0 {
		if !d.hasKey {
			if !d.allowEncryptedRaw {
				return dahua.MediaFrame{}, ErrEncryptedStream
			}
		} else {
			isAAC := d.audioCodec == dahua.CodecAAC || looksLikeADTS(payload)
			DecryptAudioFrame(payload, isAAC, d.streamKey, rounds)
		}
	}

	if d.audioCodec == dahua.CodecUnknown && looksLikeADTS(payload) {
		d.audioCodec = dahua.CodecAAC
	}
	if d.audioCodec == dahua.CodecAAC && len(payload) >= 7 {
		if _, info, ok := fmp4.StripADTS(payload); ok {
			if info.SampleRate > 0 {
				d.sampleRate = info.SampleRate
			}
			if info.Channels > 0 {
				d.audioChannels = info.Channels
			}
		}
	}
	if d.audioChannels == 0 {
		d.audioChannels = 1
	}
	if d.bitsPerSample == 0 {
		d.bitsPerSample = 16
	}

	var tsMs int64
	if hasPTS {
		tsMs = d.unwrapPTS(pts90k)
	} else {
		tsMs = d.ptsTotalTicks / 90
	}

	d.audioSeq++
	return dahua.MediaFrame{
		Kind:          dahua.FrameAudio,
		Codec:         d.audioCodec,
		Channel:       d.channel,
		Sequence:      d.audioSeq,
		TimestampMs:   tsMs,
		SampleRate:    d.sampleRate,
		Channels:      d.audioChannels,
		BitsPerSample: d.bitsPerSample,
		Payload:       payload,
	}, nil
}

func looksLikeADTS(b []byte) bool {
	return len(b) >= 7 && b[0] == 0xFF && (b[1]&0xF0) == 0xF0
}

// looksLikeEncryptedHEVC checks the clear 2-byte HEVC NALU header bytes after
// Annex-B start codes (since Hikvision keeps HEVC NALU headers unencrypted).
func looksLikeEncryptedHEVC(annexB []byte) bool {
	var sawVPS, sawSPS bool
	for _, nalu := range dahua.SplitAnnexBNALUs(annexB) {
		if len(nalu) < 2 {
			continue
		}
		if (nalu[0] & 0x80) != 0 { // forbidden_zero_bit must be 0
			continue
		}
		nt := (nalu[0] >> 1) & 0x3F
		if nt == 32 {
			sawVPS = true
		} else if nt == 33 {
			sawSPS = true
		}
	}
	return sawVPS && sawSPS
}

func inferVideoCodec(annexB []byte) dahua.CodecType {
	if vps, sps, _ := dahua.ExtractH265Params(annexB); vps != nil && sps != nil {
		return dahua.CodecH265
	}
	if sps, pps := dahua.ExtractH264Params(annexB); sps != nil && pps != nil {
		return dahua.CodecH264
	}
	return dahua.CodecUnknown
}

func isAnnexBKeyframe(annexB []byte, codec dahua.CodecType) bool {
	for _, nalu := range dahua.SplitAnnexBNALUs(annexB) {
		if len(nalu) == 0 {
			continue
		}
		switch codec {
		case dahua.CodecH265:
			if len(nalu) < 2 {
				continue
			}
			nt := (nalu[0] >> 1) & 0x3F
			// HEVC IRAP: BLA (16..18), IDR (19..20), CRA (21), or VPS/SPS (32..33)
			if (nt >= 16 && nt <= 21) || nt == 32 || nt == 33 {
				return true
			}
		default:
			nt := nalu[0] & 0x1F
			if nt == 5 || nt == 7 {
				return true
			}
		}
	}
	return false
}
