package livehub

import (
	"encoding/binary"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

const (
	maxDepacketNALUSize = 4 << 20 // 4 MiB safety ceiling per reassembled NALU
	maxDepacketAUSize   = 8 << 20 // 8 MiB safety ceiling per video access unit
)

var annexBStartCode = []byte{0x00, 0x00, 0x00, 0x01}

var aacSamplingFreqTable = [13]int{
	96000, 88200, 64000, 48000, 44100, 32000,
	24000, 22050, 16000, 12000, 11025, 8000, 7350,
}

// rtpPacket holds a parsed RFC 3550 RTP packet header and payload slice.
type rtpPacket struct {
	Version     uint8
	Padding     bool
	Extension   bool
	Marker      bool
	PayloadType uint8
	Seq         uint16
	Timestamp   uint32
	SSRC        uint32
	Payload     []byte
}

// parseRTPPacket parses an RFC 3550 RTP packet including CSRC list, optional
// header extension (X), and trailing padding (P). Returns ok=false on malformed
// or truncated packets without panicking.
func parseRTPPacket(data []byte) (rtpPacket, bool) {
	if len(data) < 12 {
		return rtpPacket{}, false
	}
	version := data[0] >> 6
	if version != 2 {
		return rtpPacket{}, false
	}
	padding := (data[0] & 0x20) != 0
	extension := (data[0] & 0x10) != 0
	csrcCount := int(data[0] & 0x0F)

	off := 12 + csrcCount*4
	if off > len(data) {
		return rtpPacket{}, false
	}
	if extension {
		if off+4 > len(data) {
			return rtpPacket{}, false
		}
		extWords := int(binary.BigEndian.Uint16(data[off+2 : off+4]))
		off += 4 + extWords*4
		if off > len(data) {
			return rtpPacket{}, false
		}
	}

	end := len(data)
	if padding {
		if end <= off {
			return rtpPacket{}, false
		}
		padLen := int(data[end-1])
		if padLen == 0 || end-padLen < off {
			return rtpPacket{}, false
		}
		end -= padLen
	}

	return rtpPacket{
		Version:     version,
		Padding:     padding,
		Extension:   extension,
		Marker:      (data[1] & 0x80) != 0,
		PayloadType: data[1] & 0x7F,
		Seq:         binary.BigEndian.Uint16(data[2:4]),
		Timestamp:   binary.BigEndian.Uint32(data[4:8]),
		SSRC:        binary.BigEndian.Uint32(data[8:12]),
		Payload:     data[off:end],
	}, true
}

// rtpTimestampUnwrapper unwraps unsigned 32-bit RTP timestamps (handling wrap
// around 2^32 via signed int32 differences) into monotonic milliseconds anchored
// to 0 at the track's first RTP packet.
type rtpTimestampUnwrapper struct {
	clockRate   int64
	initialized bool
	lastRTP     uint32
	accumTicks  int64
	lastMs      int64
}

func newRTPTimestampUnwrapper(clockRate int) rtpTimestampUnwrapper {
	if clockRate <= 0 {
		clockRate = 90000
	}
	return rtpTimestampUnwrapper{clockRate: int64(clockRate)}
}

func (u *rtpTimestampUnwrapper) Update(rtpTS uint32) int64 {
	if u.clockRate <= 0 {
		u.clockRate = 90000
	}
	if !u.initialized {
		u.initialized = true
		u.lastRTP = rtpTS
		u.accumTicks = 0
		u.lastMs = 0
		return 0
	}
	delta := int64(int32(rtpTS - u.lastRTP))
	u.lastRTP = rtpTS
	// Guard against RTP timestamp discontinuities at SD-card segment seams
	// (e.g. Imou/Dahua resetting RTP TS to 0 or a new base across 1-3 min files)
	// without interfering with normal 32-bit wraparound or 2s trick-play GOPs.
	if delta < -3*u.clockRate || delta > 10*u.clockRate {
		step := u.clockRate / 25
		if step < 1 {
			step = 1
		}
		delta = step
	}
	u.accumTicks += delta
	if u.accumTicks < 0 {
		u.accumTicks = 0
	}
	sec := u.accumTicks / u.clockRate
	rem := u.accumTicks % u.clockRate
	ms := sec*1000 + (rem*1000)/u.clockRate
	if ms < u.lastMs {
		ms = u.lastMs
	} else {
		u.lastMs = ms
	}
	return ms
}

// rtpVideoDepacketizer reassembles H.264 (RFC 6184) and H.265/HEVC (RFC 7798)
// RTP packets into Annex-B Access Units emitted as dahua.MediaFrame.
type rtpVideoDepacketizer struct {
	codec dahua.CodecType
	fps   int
	ts    rtpTimestampUnwrapper

	// Cached parameter sets (seeded from SDP and updated when inline sets arrive).
	vps []byte
	sps []byte
	pps []byte

	// Current Access Unit accumulator.
	auActive   bool
	auTS       uint32
	auBuf      []byte
	auKeyframe bool
	auHasVCL   bool
	auHasVPS   bool
	auHasSPS   bool
	auHasPPS   bool

	// Fragmentation Unit (FU-A / HEVC FU) reassembly state.
	fuActive bool
	fuTS     uint32
	fuSeq    uint16
	fuBuf    []byte
}

func newRTPVideoDepacketizer(codec dahua.CodecType, clockRate, fps int, vps, sps, pps []byte) *rtpVideoDepacketizer {
	if clockRate <= 0 {
		clockRate = 90000
	}
	d := &rtpVideoDepacketizer{
		codec: codec,
		fps:   fps,
		ts:    newRTPTimestampUnwrapper(clockRate),
	}
	if len(vps) > 0 {
		d.vps = append([]byte(nil), vps...)
	}
	if len(sps) > 0 {
		d.sps = append([]byte(nil), sps...)
	}
	if len(pps) > 0 {
		d.pps = append([]byte(nil), pps...)
	}
	return d
}

// Feed processes one parsed RTP packet and returns 0 or more completed video Access Units.
func (d *rtpVideoDepacketizer) Feed(pkt rtpPacket) []dahua.MediaFrame {
	if len(pkt.Payload) == 0 {
		return nil
	}
	var out []dahua.MediaFrame

	// RTP timestamp change closes the previous Access Unit.
	if d.auActive && pkt.Timestamp != d.auTS {
		d.resetFU()
		if frame, ok := d.flushAU(); ok {
			out = append(out, frame)
		}
	}
	if !d.auActive {
		d.auActive = true
		d.auTS = pkt.Timestamp
	}

	switch d.codec {
	case dahua.CodecH264:
		d.feedH264(pkt)
	case dahua.CodecH265:
		d.feedH265(pkt)
	default:
		return out
	}

	if pkt.Marker {
		// Any still-open FU when Marker arrives is incomplete; drop it safely.
		d.resetFU()
		if frame, ok := d.flushAU(); ok {
			out = append(out, frame)
		}
	}
	return out
}

// Flush emits any pending complete Access Unit held in the accumulator.
func (d *rtpVideoDepacketizer) Flush() (dahua.MediaFrame, bool) {
	d.resetFU()
	return d.flushAU()
}

func (d *rtpVideoDepacketizer) resetFU() {
	d.fuActive = false
	d.fuBuf = d.fuBuf[:0]
}

func (d *rtpVideoDepacketizer) feedH264(pkt rtpPacket) {
	payload := pkt.Payload
	nalHeader := payload[0]
	nalType := nalHeader & 0x1F

	switch {
	case nalType >= 1 && nalType <= 23:
		// Single NALU packet (RFC 6184 §5.6).
		d.resetFU()
		d.appendH264NALU(payload)

	case nalType == 24:
		// STAP-A aggregation packet (RFC 6184 §5.7.1).
		d.resetFU()
		off := 1
		for off+2 <= len(payload) {
			nLen := int(binary.BigEndian.Uint16(payload[off : off+2]))
			off += 2
			if nLen <= 0 || off+nLen > len(payload) {
				break
			}
			d.appendH264NALU(payload[off : off+nLen])
			off += nLen
		}

	case nalType == 28:
		// FU-A fragmentation unit (RFC 6184 §5.8).
		if len(payload) < 2 {
			d.resetFU()
			return
		}
		fuHeader := payload[1]
		startBit := (fuHeader & 0x80) != 0
		endBit := (fuHeader & 0x40) != 0
		origType := fuHeader & 0x1F
		frag := payload[2:]

		if startBit && endBit {
			// RFC 6184 forbids both S and E bits set in the same FU-A header.
			d.resetFU()
			return
		}
		if startBit {
			d.resetFU()
			if 1+len(frag) > maxDepacketNALUSize {
				return
			}
			origHdr := (nalHeader & 0xE0) | origType
			d.fuBuf = append(d.fuBuf[:0], origHdr)
			d.fuBuf = append(d.fuBuf, frag...)
			d.fuActive = true
			d.fuTS = pkt.Timestamp
			d.fuSeq = pkt.Seq
			return
		}
		if !d.fuActive || pkt.Timestamp != d.fuTS || pkt.Seq != uint16(d.fuSeq+1) {
			// Packet loss, out-of-order fragment, or missing start fragment -> drop safely.
			d.resetFU()
			return
		}
		if len(d.fuBuf)+len(frag) > maxDepacketNALUSize {
			d.resetFU()
			return
		}
		d.fuBuf = append(d.fuBuf, frag...)
		d.fuSeq = pkt.Seq
		if endBit {
			d.appendH264NALU(d.fuBuf)
			d.resetFU()
		}
	}
}

func (d *rtpVideoDepacketizer) appendH264NALU(nalu []byte) {
	if len(nalu) == 0 {
		return
	}
	nt := nalu[0] & 0x1F
	switch nt {
	case 5: // IDR slice
		d.auKeyframe = true
		d.auHasVCL = true
	case 1, 2, 3, 4: // Non-IDR VCL slices
		d.auHasVCL = true
	case 7: // SPS
		d.auHasSPS = true
		d.sps = append(d.sps[:0], nalu...)
	case 8: // PPS
		d.auHasPPS = true
		d.pps = append(d.pps[:0], nalu...)
	}
	if len(d.auBuf)+len(annexBStartCode)+len(nalu) > maxDepacketAUSize {
		return
	}
	d.auBuf = append(d.auBuf, annexBStartCode...)
	d.auBuf = append(d.auBuf, nalu...)
}

func (d *rtpVideoDepacketizer) feedH265(pkt rtpPacket) {
	payload := pkt.Payload
	if len(payload) < 2 {
		d.resetFU()
		return
	}
	hdr0, hdr1 := payload[0], payload[1]
	nalType := (hdr0 >> 1) & 0x3F

	switch {
	case nalType <= 47:
		// Single NALU packet (RFC 7798 §4.4.1).
		d.resetFU()
		d.appendH265NALU(payload)

	case nalType == 48:
		// Aggregation Packet AP (RFC 7798 §4.4.2).
		d.resetFU()
		off := 2
		for off+2 <= len(payload) {
			nLen := int(binary.BigEndian.Uint16(payload[off : off+2]))
			off += 2
			if nLen < 2 || off+nLen > len(payload) {
				break
			}
			d.appendH265NALU(payload[off : off+nLen])
			off += nLen
		}

	case nalType == 49:
		// Fragmentation Unit FU (RFC 7798 §4.4.3).
		if len(payload) < 3 {
			d.resetFU()
			return
		}
		fuHeader := payload[2]
		startBit := (fuHeader & 0x80) != 0
		endBit := (fuHeader & 0x40) != 0
		origType := fuHeader & 0x3F
		frag := payload[3:]

		if startBit && endBit {
			d.resetFU()
			return
		}
		if startBit {
			d.resetFU()
			if 2+len(frag) > maxDepacketNALUSize {
				return
			}
			orig0 := (hdr0 & 0x81) | (origType << 1)
			d.fuBuf = append(d.fuBuf[:0], orig0, hdr1)
			d.fuBuf = append(d.fuBuf, frag...)
			d.fuActive = true
			d.fuTS = pkt.Timestamp
			d.fuSeq = pkt.Seq
			return
		}
		if !d.fuActive || pkt.Timestamp != d.fuTS || pkt.Seq != uint16(d.fuSeq+1) {
			d.resetFU()
			return
		}
		if len(d.fuBuf)+len(frag) > maxDepacketNALUSize {
			d.resetFU()
			return
		}
		d.fuBuf = append(d.fuBuf, frag...)
		d.fuSeq = pkt.Seq
		if endBit {
			d.appendH265NALU(d.fuBuf)
			d.resetFU()
		}
	}
}

func (d *rtpVideoDepacketizer) appendH265NALU(nalu []byte) {
	if len(nalu) < 2 {
		return
	}
	nt := (nalu[0] >> 1) & 0x3F
	if nt <= 31 {
		d.auHasVCL = true
	}
	if nt >= 16 && nt <= 21 {
		// IRAP pictures (BLA_W_LP..CRA_NUT)
		d.auKeyframe = true
	}
	switch nt {
	case 32: // VPS
		d.auHasVPS = true
		d.vps = append(d.vps[:0], nalu...)
	case 33: // SPS
		d.auHasSPS = true
		d.sps = append(d.sps[:0], nalu...)
	case 34: // PPS
		d.auHasPPS = true
		d.pps = append(d.pps[:0], nalu...)
	}
	if len(d.auBuf)+len(annexBStartCode)+len(nalu) > maxDepacketAUSize {
		return
	}
	d.auBuf = append(d.auBuf, annexBStartCode...)
	d.auBuf = append(d.auBuf, nalu...)
}

func (d *rtpVideoDepacketizer) flushAU() (dahua.MediaFrame, bool) {
	if !d.auActive {
		return dahua.MediaFrame{}, false
	}
	auTS := d.auTS
	isKey := d.auKeyframe
	hasVCL := d.auHasVCL
	hasVPS := d.auHasVPS
	hasSPS := d.auHasSPS
	hasPPS := d.auHasPPS

	d.auActive = false
	d.auKeyframe = false
	d.auHasVCL = false
	d.auHasVPS = false
	d.auHasSPS = false
	d.auHasPPS = false

	if !hasVCL || len(d.auBuf) == 0 {
		d.auBuf = d.auBuf[:0]
		return dahua.MediaFrame{}, false
	}

	extra := 0
	prependVPS := false
	prependSPS := false
	prependPPS := false
	if isKey {
		if d.codec == dahua.CodecH265 && !hasVPS && len(d.vps) > 0 {
			prependVPS = true
			extra += len(annexBStartCode) + len(d.vps)
		}
		if !hasSPS && len(d.sps) > 0 {
			prependSPS = true
			extra += len(annexBStartCode) + len(d.sps)
		}
		if !hasPPS && len(d.pps) > 0 {
			prependPPS = true
			extra += len(annexBStartCode) + len(d.pps)
		}
	}

	payload := make([]byte, 0, extra+len(d.auBuf))
	if prependVPS {
		payload = append(payload, annexBStartCode...)
		payload = append(payload, d.vps...)
	}
	if prependSPS {
		payload = append(payload, annexBStartCode...)
		payload = append(payload, d.sps...)
	}
	if prependPPS {
		payload = append(payload, annexBStartCode...)
		payload = append(payload, d.pps...)
	}
	payload = append(payload, d.auBuf...)
	d.auBuf = d.auBuf[:0]

	tsMs := d.ts.Update(auTS)
	return dahua.MediaFrame{
		Kind:        dahua.FrameVideo,
		Codec:       d.codec,
		IsKeyframe:  isKey,
		TimestampMs: tsMs,
		FPS:         d.fps,
		Payload:     payload,
	}, true
}

// rtpAudioDepacketizer extracts AAC-hbr (RFC 3640), G.711A (PCMA), and G.711U (PCMU)
// frames from RTP packets into dahua.MediaFrame aligned with fmp4.Muxer / livehub.
type rtpAudioDepacketizer struct {
	codec            dahua.CodecType
	sampleRate       int
	channels         int
	sizeLength       int
	indexLength      int
	indexDeltaLength int
	ts               rtpTimestampUnwrapper
}

func newRTPAudioDepacketizer(codec dahua.CodecType, clockRate, sampleRate, channels, sizeLen, idxLen, idxDeltaLen int) *rtpAudioDepacketizer {
	if sampleRate <= 0 {
		sampleRate = clockRate
	}
	if sampleRate <= 0 {
		if codec == dahua.CodecAAC {
			sampleRate = 16000
		} else {
			sampleRate = 8000
		}
	}
	if clockRate <= 0 {
		clockRate = sampleRate
	}
	if channels <= 0 {
		channels = 1
	}
	if codec == dahua.CodecAAC {
		if sizeLen <= 0 {
			sizeLen = 13
		}
		if idxLen < 0 {
			idxLen = 0
		}
		if idxDeltaLen < 0 {
			idxDeltaLen = idxLen
		}
	}
	return &rtpAudioDepacketizer{
		codec:            codec,
		sampleRate:       sampleRate,
		channels:         channels,
		sizeLength:       sizeLen,
		indexLength:      idxLen,
		indexDeltaLength: idxDeltaLen,
		ts:               newRTPTimestampUnwrapper(clockRate),
	}
}

func (d *rtpAudioDepacketizer) Feed(pkt rtpPacket) []dahua.MediaFrame {
	if len(pkt.Payload) == 0 {
		return nil
	}
	switch d.codec {
	case dahua.CodecG711A, dahua.CodecG711U:
		tsMs := d.ts.Update(pkt.Timestamp)
		cp := append([]byte(nil), pkt.Payload...)
		return []dahua.MediaFrame{{
			Kind:        dahua.FrameAudio,
			Codec:       d.codec,
			TimestampMs: tsMs,
			SampleRate:  d.sampleRate,
			Channels:    d.channels,
			Payload:     cp,
		}}

	case dahua.CodecAAC:
		return d.feedAACHBR(pkt)

	default:
		return nil
	}
}

func (d *rtpAudioDepacketizer) feedAACHBR(pkt rtpPacket) []dahua.MediaFrame {
	payload := pkt.Payload
	if len(payload) < 2 {
		return nil
	}
	auHdrBits := int(binary.BigEndian.Uint16(payload[0:2]))
	auHdrBytes := (auHdrBits + 7) / 8
	if auHdrBits <= 0 || 2+auHdrBytes > len(payload) {
		return nil
	}
	sizeLen := d.sizeLength
	if sizeLen <= 0 || sizeLen > 31 {
		return nil
	}
	idxLen := d.indexLength
	idxDeltaLen := d.indexDeltaLength

	hdrData := payload[2 : 2+auHdrBytes]
	bitPos := 0
	var auSizes []int

	for i := 0; ; i++ {
		curIdxLen := idxDeltaLen
		if i == 0 {
			curIdxLen = idxLen
		}
		if bitPos+sizeLen+curIdxLen > auHdrBits {
			break
		}
		sz, ok := readRTPBits(hdrData, bitPos, sizeLen)
		if !ok {
			break
		}
		bitPos += sizeLen + curIdxLen
		auSizes = append(auSizes, int(sz))
	}
	if len(auSizes) == 0 {
		return nil
	}

	dataOff := 2 + auHdrBytes
	var frames []dahua.MediaFrame
	var baseMs int64
	baseSet := false

	for i, sz := range auSizes {
		if sz <= 0 || dataOff+sz > len(payload) {
			break
		}
		if !baseSet {
			baseMs = d.ts.Update(pkt.Timestamp)
			baseSet = true
		}
		auCopy := append([]byte(nil), payload[dataOff:dataOff+sz]...)
		dataOff += sz
		auMs := baseMs + (int64(i)*1024*1000)/int64(d.sampleRate)
		frames = append(frames, dahua.MediaFrame{
			Kind:        dahua.FrameAudio,
			Codec:       dahua.CodecAAC,
			TimestampMs: auMs,
			SampleRate:  d.sampleRate,
			Channels:    d.channels,
			Payload:     auCopy,
		})
	}
	return frames
}

// readRTPBits reads n (1..31) big-endian bits starting at bitPos from data.
func readRTPBits(data []byte, bitPos, n int) (uint32, bool) {
	if n <= 0 || n > 31 || bitPos < 0 || bitPos+n > len(data)*8 {
		return 0, false
	}
	var val uint32
	for i := 0; i < n; i++ {
		p := bitPos + i
		bit := (data[p>>3] >> (7 - uint(p&7))) & 1
		val = (val << 1) | uint32(bit)
	}
	return val, true
}

// parseAudioSpecificConfig parses ISO/IEC 14496-3 AudioSpecificConfig hex bytes
// (from SDP a=fmtp config=...) to extract objectType, sampleRate, and channels.
func parseAudioSpecificConfig(asc []byte) (objType, sampleRate, channels int, ok bool) {
	if len(asc) < 2 {
		return 0, 0, 0, false
	}
	pos := 0
	ot, good := readRTPBits(asc, pos, 5)
	if !good {
		return 0, 0, 0, false
	}
	pos += 5
	objType = int(ot)
	if objType == 31 {
		ext, good := readRTPBits(asc, pos, 6)
		if !good {
			return 0, 0, 0, false
		}
		pos += 6
		objType = 32 + int(ext)
	}
	srIdx, good := readRTPBits(asc, pos, 4)
	if !good {
		return 0, 0, 0, false
	}
	pos += 4
	if srIdx == 15 {
		sr, good := readRTPBits(asc, pos, 24)
		if !good {
			return 0, 0, 0, false
		}
		pos += 24
		sampleRate = int(sr)
	} else if int(srIdx) < len(aacSamplingFreqTable) {
		sampleRate = aacSamplingFreqTable[srIdx]
	} else {
		return 0, 0, 0, false
	}
	chCfg, good := readRTPBits(asc, pos, 4)
	if !good {
		return 0, 0, 0, false
	}
	switch {
	case chCfg >= 1 && chCfg <= 6:
		channels = int(chCfg)
	case chCfg == 7:
		channels = 8
	}
	return objType, sampleRate, channels, sampleRate > 0
}
