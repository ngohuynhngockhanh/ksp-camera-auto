package hik8000

import (
	"encoding/binary"
	"sync/atomic"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
)

// streamDemuxer is the common internal interface implemented by MPEGPSDemuxer
// (IMKH SysFormat == 2) and HikRTPDemuxer (IMKH SysFormat == 4).
type streamDemuxer interface {
	Feed(data []byte) ([]dahua.MediaFrame, error)
	Flush() ([]dahua.MediaFrame, error)
	SetStreamKey(key [16]byte)
	SetAllowEncryptedRaw(allow bool)
	ResyncBytes() uint64
	LastEncryptMode() uint8
}

var (
	_ streamDemuxer = (*MPEGPSDemuxer)(nil)
	_ streamDemuxer = (*HikRTPDemuxer)(nil)
)

const (
	hikRTPMaxBufferSize = 4 << 20
	hikRTPMaxVideoAUSz  = 4 << 20
)

// adtsSampleRates matches ISO/IEC 14496-3 sampling_frequency_index (0..12).
var adtsSampleRates = [13]int{
	96000, 88200, 64000, 48000, 44100, 32000,
	24000, 22050, 16000, 12000, 11025, 8000, 7350,
}

// HikRTPDemuxer incrementally demuxes Hikvision's native RTP-over-TCP framing
// (IMKH SysFormat == 4, used by modern EZVIZ/Hikvision cameras such as CS-H6c):
//
//	4-byte framing header: '$', chan, uint16 LE totalPackLen (includes 4B header)
//	Followed by a standard RTP packet (PT 0x60=Video H.265/H.264, PT 0x68=AAC,
//	PT 0x08/0x00=G.711A/U, PT 0x70=Hikvision private metadata extension).
//
// Supports RFC 7798 H.265 (including Hikvision's middle-FU header quirk),
// RFC 6184 H.264, RFC 3640 AAC-HBR, and Hikvision RTP extension 0x4000
// AES-128-ECB (3R/10R) stream decryption.
type HikRTPDemuxer struct {
	buf     []byte
	channel uint8

	videoCodec    dahua.CodecType
	width         int
	height        int
	audioCodec    dahua.CodecType
	sampleRate    int
	audioChannels int
	bitsPerSample int

	hasKey            bool
	streamKey         [16]byte
	allowEncryptedRaw bool

	// Pending video access unit accumulated across RTP packets sharing one timestamp.
	videoAU      []byte
	videoHasTS   bool
	videoRTPTS   uint32
	videoEncMode uint8
	inVideoFU    bool
	videoSeq     uint32
	audioSeq     uint32

	// 32-bit 90 kHz video RTP timestamp unwrapper (accumulated in raw ticks).
	vTSInit     bool
	vLastTS     uint32
	vTotalTicks int64

	// 32-bit audio RTP timestamp unwrapper (accumulated in raw ticks).
	aTSInit     bool
	aLastTS     uint32
	aTotalTicks int64

	resyncBytes atomic.Uint64
	encryptMode atomic.Uint32
}

// NewHikRTPDemuxer creates a Hikvision RTP-over-TCP demuxer seeded from IMKH.
func NewHikRTPDemuxer(hdr *IMKHHeader, channel uint8) *HikRTPDemuxer {
	d := &HikRTPDemuxer{channel: channel}
	if hdr != nil {
		if vc := hdr.VideoCodec(); vc != dahua.CodecUnknown {
			d.videoCodec = vc
		}
		if ac := hdr.AudioCodec(); ac != dahua.CodecUnknown {
			d.audioCodec = ac
		}
		if hdr.AudioSampleRate > 0 {
			d.sampleRate = int(hdr.AudioSampleRate)
		}
		if hdr.AudioChannels > 0 {
			d.audioChannels = int(hdr.AudioChannels)
		}
		if hdr.AudioBitsPerSample > 0 {
			d.bitsPerSample = int(hdr.AudioBitsPerSample)
		}
	}
	return d
}

// SetStreamKey configures a 16-byte AES-128 decryption key.
func (d *HikRTPDemuxer) SetStreamKey(key [16]byte) {
	d.streamKey = key
	d.hasKey = true
}

// SetAllowEncryptedRaw allows returning raw encrypted frames when no key is set.
func (d *HikRTPDemuxer) SetAllowEncryptedRaw(allow bool) { d.allowEncryptedRaw = allow }

// ResyncBytes returns the number of non-framing bytes skipped while syncing.
func (d *HikRTPDemuxer) ResyncBytes() uint64 { return d.resyncBytes.Load() }

// LastEncryptMode returns the last non-zero RTP extension 0x4000 encryption mode.
func (d *HikRTPDemuxer) LastEncryptMode() uint8 { return uint8(d.encryptMode.Load()) }

// Feed appends raw Hik-RTP-over-TCP stream bytes and returns complete frames.
func (d *HikRTPDemuxer) Feed(data []byte) ([]dahua.MediaFrame, error) {
	if len(data) > 0 {
		d.buf = append(d.buf, data...)
	}

	var frames []dahua.MediaFrame
	pos := 0
	buf := d.buf

	for pos < len(buf) {
		// Find '$' (0x24) framing magic.
		if buf[pos] != '$' {
			start := pos
			for pos < len(buf) && buf[pos] != '$' {
				pos++
			}
			d.resyncBytes.Add(uint64(pos - start))
			if pos >= len(buf) {
				break
			}
		}

		rem := buf[pos:]
		if len(rem) < 4 {
			break
		}
		// Per libHCPreview.so CGetStreamBase::ProcTcpData line 86:
		// bytes 2..3 are uint16 LE total packet length INCLUDING the 4-byte header.
		packLen := int(binary.LittleEndian.Uint16(rem[2:4]))
		if packLen < 16 {
			// Invalid framing length (needs at least 4B framing + 12B RTP header).
			pos++
			d.resyncBytes.Add(1)
			continue
		}
		if len(rem) < packLen {
			if len(rem) > hikRTPMaxBufferSize {
				pos++
				d.resyncBytes.Add(1)
				continue
			}
			break
		}

		rtp := rem[4:packLen]
		// Validate RTP version == 2 before accepting packet.
		if (rtp[0] & 0xC0) != 0x80 {
			pos++
			d.resyncBytes.Add(1)
			continue
		}

		pos += packLen

		emitted, err := d.handleRTPPacket(rtp)
		if len(emitted) > 0 {
			frames = append(frames, emitted...)
		}
		if err != nil {
			d.compact(pos)
			return frames, err
		}
	}

	d.compact(pos)
	return frames, nil
}

// Flush emits any buffered video access unit.
func (d *HikRTPDemuxer) Flush() ([]dahua.MediaFrame, error) {
	f, ok, err := d.flushVideoAU()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return []dahua.MediaFrame{f}, nil
}

func (d *HikRTPDemuxer) compact(pos int) {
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

func (d *HikRTPDemuxer) handleRTPPacket(rtp []byte) ([]dahua.MediaFrame, error) {
	if len(rtp) < 12 {
		return nil, nil
	}
	b0 := rtp[0]
	b1 := rtp[1]
	hasPad := (b0 & 0x20) != 0
	hasExt := (b0 & 0x10) != 0
	cc := int(b0 & 0x0F)
	marker := (b1 & 0x80) != 0
	pt := b1 & 0x7F
	rtpTS := binary.BigEndian.Uint32(rtp[4:8])

	end := len(rtp)
	if hasPad {
		padLen := int(rtp[end-1])
		if padLen == 0 || 12+cc*4+padLen > end {
			return nil, nil
		}
		end -= padLen
	}

	off := 12 + cc*4
	if off > end {
		return nil, nil
	}

	var encMode uint8
	if hasExt {
		if off+4 > end {
			return nil, nil
		}
		extProfile := binary.BigEndian.Uint16(rtp[off : off+2])
		extWords := int(binary.BigEndian.Uint16(rtp[off+2 : off+4]))
		extBytes := extWords * 4
		if off+4+extBytes > end {
			return nil, nil
		}
		extData := rtp[off+4 : off+4+extBytes]
		// Per libPlayCtrl.so hik_rtp_parse_packet + hik_rtp_parse_extend_encrypt:
		if pt != 0x70 && extProfile == 0x4000 && len(extData) >= 6 && extData[0] == 0x80 {
			encMode = (extData[5] & 0xF0) >> 4
			if encMode != 0 {
				d.encryptMode.Store(uint32(encMode))
			}
		}
		off += 4 + extBytes
	}

	// PT 0x70 is Hikvision private metadata/timing/descriptor packet.
	if pt == 0x70 || off >= end {
		return nil, nil
	}
	pl := rtp[off:end]

	switch pt {
	case 0x60, 0x63: // Video (H.265 / H.264)
		return d.handleVideoRTP(pl, rtpTS, marker, encMode)
	case 0x68, 0x66, 0x67, 0x62, 0x08, 0x00, 0x09: // Audio
		f, ok, err := d.handleAudioRTP(pt, pl, rtpTS, encMode)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, nil
		}
		return []dahua.MediaFrame{f}, nil
	default:
		return nil, nil
	}
}

func (d *HikRTPDemuxer) handleVideoRTP(pl []byte, rtpTS uint32, marker bool, encMode uint8) ([]dahua.MediaFrame, error) {
	var out []dahua.MediaFrame

	// Timestamp change flushes any prior access unit.
	if len(d.videoAU) > 0 && d.videoHasTS && rtpTS != d.videoRTPTS {
		f, ok, err := d.flushVideoAU()
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, f)
		}
	}

	if !d.videoHasTS {
		d.videoHasTS = true
		d.videoRTPTS = rtpTS
	}
	if encMode != 0 {
		d.videoEncMode = encMode
	}

	codec := d.videoCodec
	if codec == dahua.CodecUnknown {
		codec = dahua.CodecH264
	}
	if codec == dahua.CodecH265 {
		d.appendHEVCRTPPayload(pl)
	} else {
		d.appendH264RTPPayload(pl)
	}

	if marker && len(d.videoAU) > 0 {
		f, ok, err := d.flushVideoAU()
		if err != nil {
			return out, err
		}
		if ok {
			out = append(out, f)
		}
	}
	return out, nil
}

// appendHEVCRTPPayload depacketizes RFC 7798 HEVC RTP payloads into Annex-B,
// matching libPlayCtrl.so hik_rtp_process_payload_h265 (0x2f8c6c).
func (d *HikRTPDemuxer) appendHEVCRTPPayload(pl []byte) {
	if len(pl) < 2 || len(d.videoAU) >= hikRTPMaxVideoAUSz {
		return
	}
	nalType := (pl[0] >> 1) & 0x3F
	switch nalType {
	case 49: // FU (Fragmentation Unit)
		if len(pl) < 3 {
			return
		}
		fuHdr := pl[2]
		startBit := (fuHdr & 0x80) != 0
		endBit := (fuHdr & 0x40) != 0
		if startBit {
			// Reconstruct 2-byte HEVC NALU header:
			// byte0 = (pl[0] & 0x81) | ((fuHdr & 0x3F) << 1), byte1 = pl[1]
			hdr0 := (pl[0] & 0x81) | ((fuHdr & 0x3F) << 1)
			hdr1 := pl[1]
			d.videoAU = append(d.videoAU, 0, 0, 0, 1, hdr0, hdr1)
			d.videoAU = append(d.videoAU, pl[3:]...)
			d.inVideoFU = !endBit
		} else if d.inVideoFU {
			// Per hik_rtp_process_payload_h265: middle/end fragments ignore low 6 bits
			// of fuHdr (which EZVIZ H6c sets to raw nalHdr0 e.g. 0x26) and append pl[3:].
			d.videoAU = append(d.videoAU, pl[3:]...)
			if endBit {
				d.inVideoFU = false
			}
		}

	case 48: // AP (Aggregation Packet)
		d.inVideoFU = false
		off := 2
		for off+2 <= len(pl) {
			sz := int(binary.BigEndian.Uint16(pl[off : off+2]))
			off += 2
			if sz <= 0 || off+sz > len(pl) {
				break
			}
			d.videoAU = append(d.videoAU, 0, 0, 0, 1)
			d.videoAU = append(d.videoAU, pl[off:off+sz]...)
			off += sz
		}

	default: // Single NALU (VPS=32, SPS=33, PPS=34, IDR=19/20, TRAIL=1, etc.)
		d.inVideoFU = false
		d.videoAU = append(d.videoAU, 0, 0, 0, 1)
		d.videoAU = append(d.videoAU, pl...)
	}
}

// appendH264RTPPayload depacketizes RFC 6184 H.264 RTP payloads into Annex-B.
func (d *HikRTPDemuxer) appendH264RTPPayload(pl []byte) {
	if len(pl) < 1 || len(d.videoAU) >= hikRTPMaxVideoAUSz {
		return
	}
	nalType := pl[0] & 0x1F
	switch {
	case nalType >= 1 && nalType <= 23: // Single NALU
		d.inVideoFU = false
		d.videoAU = append(d.videoAU, 0, 0, 0, 1)
		d.videoAU = append(d.videoAU, pl...)

	case nalType == 24: // STAP-A
		d.inVideoFU = false
		off := 1
		for off+2 <= len(pl) {
			sz := int(binary.BigEndian.Uint16(pl[off : off+2]))
			off += 2
			if sz <= 0 || off+sz > len(pl) {
				break
			}
			d.videoAU = append(d.videoAU, 0, 0, 0, 1)
			d.videoAU = append(d.videoAU, pl[off:off+sz]...)
			off += sz
		}

	case nalType == 28: // FU-A
		if len(pl) < 2 {
			return
		}
		fuHdr := pl[1]
		startBit := (fuHdr & 0x80) != 0
		endBit := (fuHdr & 0x40) != 0
		if startBit {
			nalHdr := (pl[0] & 0xE0) | (fuHdr & 0x1F)
			d.videoAU = append(d.videoAU, 0, 0, 0, 1, nalHdr)
			d.videoAU = append(d.videoAU, pl[2:]...)
			d.inVideoFU = !endBit
		} else if d.inVideoFU {
			d.videoAU = append(d.videoAU, pl[2:]...)
			if endBit {
				d.inVideoFU = false
			}
		}
	}
}

func (d *HikRTPDemuxer) flushVideoAU() (dahua.MediaFrame, bool, error) {
	if len(d.videoAU) == 0 {
		return dahua.MediaFrame{}, false, nil
	}
	payload := make([]byte, len(d.videoAU))
	copy(payload, d.videoAU)
	rtpTS := d.videoRTPTS
	encMode := d.videoEncMode

	d.videoAU = d.videoAU[:0]
	d.videoHasTS = false
	d.videoEncMode = 0
	d.inVideoFU = false

	rounds := encModeToRounds(encMode)
	if rounds > 0 {
		if !d.hasKey {
			if !d.allowEncryptedRaw {
				return dahua.MediaFrame{}, false, ErrEncryptedStream
			}
		} else {
			if d.videoCodec == dahua.CodecH265 {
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

	tsMs := d.unwrapVideoTS(rtpTS)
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

func (d *HikRTPDemuxer) handleAudioRTP(pt byte, pl []byte, rtpTS uint32, encMode uint8) (dahua.MediaFrame, bool, error) {
	codec := d.audioCodec
	switch pt {
	case 0x68:
		codec = dahua.CodecAAC
	case 0x08:
		codec = dahua.CodecG711A
	case 0x00:
		codec = dahua.CodecG711U
	}
	if codec == dahua.CodecUnknown {
		codec = dahua.CodecAAC
	}
	d.audioCodec = codec

	raw := pl
	isAAC := codec == dahua.CodecAAC
	alreadyADTS := isAAC && looksLikeADTS(raw)

	// Per libPlayCtrl.so hik_rtp_output_payload_aac (0x2f86c2):
	// RFC 3640 AAC-HBR: 2-byte AU-headers-length (in bits) + 2-byte AU-header (13-bit size).
	if isAAC && !alreadyADTS && len(raw) >= 4 {
		auHdrBits := int(binary.BigEndian.Uint16(raw[0:2]))
		auHdrBytes := auHdrBits >> 3
		if auHdrBytes >= 2 && 2+auHdrBytes <= len(raw) {
			auSize := int((uint16(raw[2]) << 5) | (uint16(raw[3]) >> 3))
			dataStart := 2 + auHdrBytes
			if auSize > 0 && dataStart+auSize <= len(raw) {
				raw = raw[dataStart : dataStart+auSize]
			}
		}
	}
	if len(raw) == 0 {
		return dahua.MediaFrame{}, false, nil
	}

	payload := make([]byte, len(raw))
	copy(payload, raw)

	rounds := encModeToRounds(encMode)
	if rounds > 0 {
		if !d.hasKey {
			if !d.allowEncryptedRaw {
				return dahua.MediaFrame{}, false, ErrEncryptedStream
			}
		} else if alreadyADTS {
			DecryptAudioFrame(payload, true, d.streamKey, rounds)
		} else {
			// Per CIDMXRTPSplitter::DecryptAudioFrame (0x261350): raw RTP audio decrypts from 0.
			if rounds == 3 {
				if len(payload) >= 16 {
					hikAESDecryptInPlace(payload[:16], d.streamKey, 3)
				}
			} else {
				hikAESDecryptInPlace(payload, d.streamKey, rounds)
			}
		}
	}

	sr := d.sampleRate
	if sr <= 0 {
		if isAAC {
			sr = 16000
		} else {
			sr = 8000
		}
	}
	ch := d.audioChannels
	if ch <= 0 {
		ch = 1
	}
	bps := d.bitsPerSample
	if bps <= 0 {
		bps = 16
	}

	// Wrap raw AAC frame with a 7-byte ADTS header for downstream fmp4/livehub consumers.
	if isAAC && !alreadyADTS {
		adts := buildADTSHeader(len(payload), sr, ch)
		wrapped := make([]byte, 7+len(payload))
		copy(wrapped[:7], adts[:])
		copy(wrapped[7:], payload)
		payload = wrapped
	} else if isAAC && alreadyADTS {
		if _, info, ok := fmp4.StripADTS(payload); ok {
			if info.SampleRate > 0 {
				sr = info.SampleRate
				d.sampleRate = sr
			}
			if info.Channels > 0 {
				ch = info.Channels
				d.audioChannels = ch
			}
		}
	}

	tsMs := d.unwrapAudioTS(rtpTS, sr)
	d.audioSeq++
	return dahua.MediaFrame{
		Kind:          dahua.FrameAudio,
		Codec:         codec,
		Channel:       d.channel,
		Sequence:      d.audioSeq,
		TimestampMs:   tsMs,
		SampleRate:    sr,
		Channels:      ch,
		BitsPerSample: bps,
		Payload:       payload,
	}, true, nil
}

func (d *HikRTPDemuxer) unwrapVideoTS(ts uint32) int64 {
	if !d.vTSInit {
		d.vTSInit = true
		d.vLastTS = ts
		d.vTotalTicks = 0
		return 0
	}
	delta := int64(int32(ts - d.vLastTS))
	d.vLastTS = ts
	d.vTotalTicks += delta
	return d.vTotalTicks / 90
}

func (d *HikRTPDemuxer) unwrapAudioTS(ts uint32, sampleRate int) int64 {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	if !d.aTSInit {
		d.aTSInit = true
		d.aLastTS = ts
		d.aTotalTicks = 0
		return 0
	}
	delta := int64(int32(ts - d.aLastTS))
	d.aLastTS = ts
	d.aTotalTicks += delta
	return (d.aTotalTicks * 1000) / int64(sampleRate)
}

func buildADTSHeader(rawAACLen, sampleRate, channels int) [7]byte {
	freqIdx := 8 // 16000 Hz default
	for i, r := range adtsSampleRates {
		if r == sampleRate {
			freqIdx = i
			break
		}
	}
	if channels < 1 || channels > 7 {
		channels = 1
	}
	frameLen := rawAACLen + 7
	// MPEG-4 (ID=0), Layer=0, protection_absent=1, profile=AAC-LC (1 = objectType 2 - 1).
	var h [7]byte
	h[0] = 0xFF
	h[1] = 0xF1
	h[2] = byte((1 << 6) | ((freqIdx & 0x0F) << 2) | ((channels >> 2) & 0x01))
	h[3] = byte(((channels & 0x03) << 6) | ((frameLen >> 11) & 0x03))
	h[4] = byte((frameLen >> 3) & 0xFF)
	h[5] = byte(((frameLen & 0x07) << 5) | 0x1F)
	h[6] = 0xFC
	return h
}
