// Package mpegts implements a zero-dependency pure-Go ISO/IEC 13818-1 MPEG-TS
// live stream muxer for Annex-B H.264/H.265 video and ADTS AAC audio.
//
// Design goals:
//   - Standard 188-byte TS packets (0x47 sync byte), PID 0x0000 PAT, PID 0x1000 PMT,
//     PID 0x0100 Video (0x1B H.264 / 0x24 H.265), PID 0x0101 Audio (0x0F ADTS AAC).
//   - Zero external dependencies and CGO_ENABLED=0 compatible.
//   - Negligible CPU overhead for 24/7 multi-channel streaming on ARM boxes:
//     no NALU length-prefix rewrites, precomputed MPEG-2 CRC-32 table, reusable
//     188-byte packet scratch buffer.
//   - Clean 33-bit 90kHz PTS/PCR wrapping for unbounded 24/7 operation (>26.5h).
package mpegts

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

const (
	// PacketSize is the fixed ISO/IEC 13818-1 transport packet size in bytes.
	PacketSize = 188
	// SyncByte is the leading byte of every MPEG-TS packet.
	SyncByte byte = 0x47

	// Standard fixed PIDs used by the kspcam MPEG-TS bridge contract.
	PIDPAT   uint16 = 0x0000
	PIDPMT   uint16 = 0x1000
	PIDVideo uint16 = 0x0100
	PIDAudio uint16 = 0x0101

	// ISO/IEC 13818-1 elementary stream types.
	StreamTypeAAC  byte = 0x0F // ISO/IEC 13818-7 ADTS AAC
	StreamTypeH264 byte = 0x1B // ITU-T H.264 / AVC
	StreamTypeH265 byte = 0x24 // ITU-T H.265 / HEVC

	// PES stream_id assignments.
	StreamIDVideo byte = 0xE0
	StreamIDAudio byte = 0xC0

	programNumber     uint16 = 0x0001
	transportStreamID uint16 = 0x0001

	// MaskPTS33 masks 90kHz PTS/PCR values to 33 bits (wraps every ~26.5 hours).
	MaskPTS33 uint64 = (1 << 33) - 1

	// DefaultPSIInterval90k is ~250ms in 90kHz clock ticks.
	DefaultPSIInterval90k uint64 = 22500
)

// VideoCodec identifies the video elementary stream codec carried in PIDVideo.
type VideoCodec uint8

const (
	VideoNone VideoCodec = iota
	VideoH264
	VideoH265
)

// String returns the lowercase normalized codec identifier ("h264", "h265").
func (c VideoCodec) String() string {
	switch c {
	case VideoH264:
		return "h264"
	case VideoH265:
		return "h265"
	default:
		return ""
	}
}

func (c VideoCodec) streamType() byte {
	switch c {
	case VideoH264:
		return StreamTypeH264
	case VideoH265:
		return StreamTypeH265
	default:
		return 0
	}
}

// Config configures a Muxer instance.
type Config struct {
	// AudioEnabled controls whether ADTS AAC frames are muxed on PIDAudio (0x0101).
	// When false, PIDAudio is omitted from the PMT and all audio frames are dropped.
	AudioEnabled bool
	// PSIInterval90k sets the periodic PAT/PMT/PCR cadence in 90kHz ticks.
	// Defaults to DefaultPSIInterval90k (22500 = 250ms) when <= 0.
	PSIInterval90k uint64
	// DefaultFPS is used as a fallback frame duration when consecutive timestamps
	// are equal or step backwards. Defaults to 25 when <= 0.
	DefaultFPS int
}

var (
	// Standard Annex-B Access Unit Delimiters (AUD) for clean frame delimiting
	// in MPEG-TS demuxers (FFmpeg mpegts/h264/hevc).
	h264AUD = []byte{0x00, 0x00, 0x00, 0x01, 0x09, 0xF0}
	h265AUD = []byte{0x00, 0x00, 0x00, 0x01, 0x46, 0x01, 0x50}

	aacSampleRates = [13]int{
		96000, 88200, 64000, 48000, 44100, 32000,
		24000, 22050, 16000, 12000, 11025, 8000, 7350,
	}

	crc32MPEG2Table [256]uint32
)

func init() {
	const poly uint32 = 0x04C11DB7
	for i := 0; i < 256; i++ {
		crc := uint32(i) << 24
		for b := 0; b < 8; b++ {
			if (crc & 0x80000000) != 0 {
				crc = (crc << 1) ^ poly
			} else {
				crc <<= 1
			}
		}
		crc32MPEG2Table[i] = crc
	}
}

// CRC32MPEG2 computes the ISO/IEC 13818-1 MPEG-2 CRC-32 (polynomial 0x04C11DB7,
// initial 0xFFFFFFFF, MSB-first, no final XOR) used in PAT and PMT sections.
func CRC32MPEG2(data []byte) uint32 {
	crc := uint32(0xFFFFFFFF)
	for _, b := range data {
		crc = (crc << 8) ^ crc32MPEG2Table[byte(crc>>24)^b]
	}
	return crc
}

// Muxer writes a continuous ISO/IEC 13818-1 MPEG-TS stream to an io.Writer.
// Not safe for concurrent use without external synchronization.
type Muxer struct {
	w              io.Writer
	audioEnabled   bool
	psiInterval90k uint64
	defaultFPS     int

	videoCodec VideoCodec
	audioInPMT bool
	pmtVersion uint8
	psiEmitted bool

	// Cached raw video parameter sets (without start codes).
	vps []byte
	sps []byte
	pps []byte

	// Per-PID 4-bit continuity counters.
	ccPAT   uint8
	ccPMT   uint8
	ccVideo uint8
	ccAudio uint8

	// Monotonic 64-bit 90kHz clock state (masked to 33 bits on wire).
	baseSet         bool
	baseMs          int64
	videoInit       bool
	lastInVideoMs   int64
	lastVideoPTS90k uint64
	lastPSIPTS90k   uint64

	audioInit       bool
	lastAudioPTS90k uint64
	nextAudioPTS90k uint64

	// Reusable scratch buffers to keep per-frame allocations minimal.
	pktBuf [PacketSize]byte
	pesBuf []byte
	auBuf  []byte
}

// NewMuxer creates a new MPEG-TS muxer writing 188-byte packets to w.
func NewMuxer(w io.Writer, cfg Config) *Muxer {
	psiInterval := cfg.PSIInterval90k
	if psiInterval == 0 {
		psiInterval = DefaultPSIInterval90k
	}
	fps := cfg.DefaultFPS
	if fps <= 0 {
		fps = 25
	}
	return &Muxer{
		w:              w,
		audioEnabled:   cfg.AudioEnabled,
		psiInterval90k: psiInterval,
		defaultFPS:     fps,
	}
}

// SetVideoParams pre-seeds cached video parameter sets (raw NALUs without
// Annex-B start codes) so keyframes that omit in-band parameter sets still get
// VPS/SPS/PPS prepended automatically.
func (m *Muxer) SetVideoParams(codec VideoCodec, vps, sps, pps []byte) {
	if codec != VideoNone {
		if m.videoCodec != VideoNone && m.videoCodec != codec {
			m.pmtVersion = (m.pmtVersion + 1) & 0x1F
			m.psiEmitted = false
		}
		m.videoCodec = codec
	}
	if len(vps) > 0 {
		m.vps = append(m.vps[:0], vps...)
	}
	if len(sps) > 0 {
		m.sps = append(m.sps[:0], sps...)
	}
	if len(pps) > 0 {
		m.pps = append(m.pps[:0], pps...)
	}
}

// EnableAudioAAC pre-declares PIDAudio (0x0101, 0x0F ADTS AAC) in the PMT
// before the first audio frame arrives (only when AudioEnabled is true).
func (m *Muxer) EnableAudioAAC() {
	if !m.audioEnabled || m.audioInPMT {
		return
	}
	m.audioInPMT = true
	if m.psiEmitted {
		m.pmtVersion = (m.pmtVersion + 1) & 0x1F
	}
}

// HasAudio reports whether PIDAudio is currently declared in the PMT.
func (m *Muxer) HasAudio() bool {
	return m.audioInPMT
}

// VideoCodec returns the active video codec configured in the muxer.
func (m *Muxer) VideoCodec() VideoCodec {
	return m.videoCodec
}

// WritePATPMT emits one 188-byte PAT packet (PID 0x0000) followed by one
// 188-byte PMT packet (PID 0x1000) with valid MPEG-2 CRC-32.
func (m *Muxer) WritePATPMT() error {
	if m.w == nil {
		return errors.New("mpegts: nil writer")
	}
	if m.videoCodec == VideoNone {
		return errors.New("mpegts: video codec not configured")
	}
	if err := m.writePAT(); err != nil {
		return err
	}
	if err := m.writePMT(); err != nil {
		return err
	}
	m.psiEmitted = true
	return nil
}

// WriteVideo muxes an Annex-B H.264 or H.265 video access unit into MPEG-TS.
//
// Parameter sets (SPS/PPS for H.264; VPS/SPS/PPS for H.265) are extracted and
// cached automatically, and prepended to keyframes if missing in-band. Frames
// containing only parameter sets (no VCL slices) update the cache without
// emitting an empty PES packet.
func (m *Muxer) WriteVideo(codec VideoCodec, annexB []byte, ptsMs int64, isKeyframe bool) error {
	if m.w == nil {
		return errors.New("mpegts: nil writer")
	}
	if len(annexB) == 0 {
		return nil
	}

	nalus := SplitAnnexB(annexB)
	if len(nalus) == 0 {
		return nil
	}

	if codec == VideoNone {
		codec = InferVideoCodec(nalus)
		if codec == VideoNone {
			return nil
		}
	}

	codecChanged := m.videoCodec != VideoNone && m.videoCodec != codec
	if codecChanged {
		m.pmtVersion = (m.pmtVersion + 1) & 0x1F
		m.vps = nil
		m.sps = nil
		m.pps = nil
		m.psiEmitted = false
	}
	m.videoCodec = codec

	var (
		hasAUD  bool
		hasVPS  bool
		hasSPS  bool
		hasPPS  bool
		hasVCL  bool
		isIRAP  bool
		isHEVC  = codec == VideoH265
	)

	for i, nalu := range nalus {
		if len(nalu) == 0 {
			continue
		}
		if isHEVC {
			if len(nalu) < 2 {
				continue
			}
			nt := (nalu[0] >> 1) & 0x3F
			switch nt {
			case 32:
				hasVPS = true
				if !bytes.Equal(m.vps, nalu) {
					m.vps = append(m.vps[:0], nalu...)
				}
			case 33:
				hasSPS = true
				if !bytes.Equal(m.sps, nalu) {
					m.sps = append(m.sps[:0], nalu...)
				}
			case 34:
				hasPPS = true
				if !bytes.Equal(m.pps, nalu) {
					m.pps = append(m.pps[:0], nalu...)
				}
			case 35:
				if i == 0 {
					hasAUD = true
				}
			default:
				if nt <= 31 {
					hasVCL = true
					if nt >= 16 && nt <= 21 {
						isIRAP = true
					}
				}
			}
		} else {
			nt := nalu[0] & 0x1F
			switch nt {
			case 7:
				hasSPS = true
				if !bytes.Equal(m.sps, nalu) {
					m.sps = append(m.sps[:0], nalu...)
				}
			case 8:
				hasPPS = true
				if !bytes.Equal(m.pps, nalu) {
					m.pps = append(m.pps[:0], nalu...)
				}
			case 9:
				if i == 0 {
					hasAUD = true
				}
			default:
				if nt >= 1 && nt <= 5 {
					hasVCL = true
					if nt == 5 {
						isIRAP = true
					}
				}
			}
		}
	}

	// Parameter-set-only packet (no VCL slice): cache updated, wait for slice.
	if !hasVCL {
		return nil
	}

	key := isKeyframe || isIRAP

	// Assemble normalized Annex-B access unit in strict ITU-T order:
	//   [AUD] -> [missing VPS/SPS/PPS on keyframes] -> remaining NALUs.
	m.auBuf = m.auBuf[:0]
	startIdx := 0
	if hasAUD {
		m.auBuf = append(m.auBuf, 0x00, 0x00, 0x00, 0x01)
		m.auBuf = append(m.auBuf, nalus[0]...)
		startIdx = 1
	} else {
		if isHEVC {
			m.auBuf = append(m.auBuf, h265AUD...)
		} else {
			m.auBuf = append(m.auBuf, h264AUD...)
		}
	}
	if key {
		if isHEVC {
			if !hasVPS && len(m.vps) > 0 {
				m.auBuf = append(m.auBuf, 0x00, 0x00, 0x00, 0x01)
				m.auBuf = append(m.auBuf, m.vps...)
			}
			if !hasSPS && len(m.sps) > 0 {
				m.auBuf = append(m.auBuf, 0x00, 0x00, 0x00, 0x01)
				m.auBuf = append(m.auBuf, m.sps...)
			}
			if !hasPPS && len(m.pps) > 0 {
				m.auBuf = append(m.auBuf, 0x00, 0x00, 0x00, 0x01)
				m.auBuf = append(m.auBuf, m.pps...)
			}
		} else {
			if !hasSPS && len(m.sps) > 0 {
				m.auBuf = append(m.auBuf, 0x00, 0x00, 0x00, 0x01)
				m.auBuf = append(m.auBuf, m.sps...)
			}
			if !hasPPS && len(m.pps) > 0 {
				m.auBuf = append(m.auBuf, 0x00, 0x00, 0x00, 0x01)
				m.auBuf = append(m.auBuf, m.pps...)
			}
		}
	}
	for _, nalu := range nalus[startIdx:] {
		if len(nalu) == 0 {
			continue
		}
		m.auBuf = append(m.auBuf, 0x00, 0x00, 0x00, 0x01)
		m.auBuf = append(m.auBuf, nalu...)
	}

	pts90k := m.nextVideoPTS(ptsMs)

	emitPSI := !m.psiEmitted || key || (pts90k-m.lastPSIPTS90k >= m.psiInterval90k)
	if emitPSI {
		if err := m.WritePATPMT(); err != nil {
			return err
		}
		m.lastPSIPTS90k = pts90k
	}

	return m.writePES(PIDVideo, StreamIDVideo, pts90k, m.auBuf, true, key, emitPSI)
}

// WriteAudioAAC muxes an AAC audio frame onto PIDAudio (0x0101, 0x0F ADTS AAC).
// If payload is raw AAC (e.g. from RTP aac-hbr without an ADTS header), a valid
// 7-byte ADTS header is synthesized from sampleRate and channels.
// When Config.AudioEnabled is false, WriteAudioAAC is a silent no-op.
func (m *Muxer) WriteAudioAAC(payload []byte, ptsMs int64, sampleRate, channels int) error {
	if !m.audioEnabled || len(payload) == 0 {
		return nil
	}
	if m.w == nil {
		return errors.New("mpegts: nil writer")
	}

	adts, sr := ensureADTS(payload, sampleRate, channels)
	if len(adts) == 0 {
		return nil
	}

	pmtChanged := false
	if !m.audioInPMT {
		m.audioInPMT = true
		if m.psiEmitted {
			m.pmtVersion = (m.pmtVersion + 1) & 0x1F
			pmtChanged = true
		}
	}

	// Do not emit audio before the first video frame configures the video codec
	// and base clock; keeping audioInPMT=true ensures the very first PAT/PMT
	// already advertises PIDAudio.
	if m.videoCodec == VideoNone || !m.psiEmitted {
		return nil
	}

	if pmtChanged {
		if err := m.WritePATPMT(); err != nil {
			return err
		}
		m.lastPSIPTS90k = m.lastVideoPTS90k
	}

	pts90k := m.nextAudioPTS(ptsMs, sr)
	return m.writePES(PIDAudio, StreamIDAudio, pts90k, adts, false, false, false)
}

func (m *Muxer) nextVideoPTS(ptsMs int64) uint64 {
	defaultStep := uint64(90000 / m.defaultFPS)
	if defaultStep == 0 {
		defaultStep = 3600
	}

	if !m.baseSet {
		m.baseSet = true
		m.baseMs = ptsMs
	}

	if !m.videoInit {
		m.videoInit = true
		m.lastInVideoMs = ptsMs
		relMs := ptsMs - m.baseMs
		if relMs > 0 && relMs < 10000 {
			m.lastVideoPTS90k = uint64(relMs) * 90
		} else {
			m.baseMs = ptsMs
			m.lastVideoPTS90k = 0
		}
		return m.lastVideoPTS90k
	}

	deltaMs := ptsMs - m.lastInVideoMs
	m.lastInVideoMs = ptsMs

	if deltaMs > 10000 || deltaMs < -10000 {
		// Guard against sudden NTP/RTC wall-clock jumps on the camera: keep TS
		// timeline smooth and re-anchor baseMs so subsequent frames stay in sync.
		m.lastVideoPTS90k += defaultStep
		m.baseMs = ptsMs - int64(m.lastVideoPTS90k/90)
		return m.lastVideoPTS90k
	}

	relMs := ptsMs - m.baseMs
	if relMs > 0 {
		cand := uint64(relMs) * 90
		if cand > m.lastVideoPTS90k {
			m.lastVideoPTS90k = cand
			return m.lastVideoPTS90k
		}
	}

	m.lastVideoPTS90k += defaultStep
	return m.lastVideoPTS90k
}

func (m *Muxer) nextAudioPTS(ptsMs int64, sampleRate int) uint64 {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	if !m.baseSet {
		m.baseSet = true
		m.baseMs = ptsMs
	}

	// 1024 PCM samples per AAC-LC frame converted to 90kHz ticks.
	frameStep := uint64(1024) * 90000 / uint64(sampleRate)
	if frameStep == 0 {
		frameStep = 1920
	}

	var target uint64
	if relMs := ptsMs - m.baseMs; relMs > 0 {
		target = uint64(relMs) * 90
	}

	var pts uint64
	if !m.audioInit {
		m.audioInit = true
		if target > 0 && absDiffU64(target, m.lastVideoPTS90k) <= 90000*5 {
			pts = target
		} else {
			pts = m.lastVideoPTS90k
		}
	} else {
		pts = m.nextAudioPTS90k
		// Gently re-sync if camera audio clock drifts forward >250ms (22500 ticks)
		// without exceeding 5 seconds (ignore wild clock jumps).
		if target > pts+22500 && target < pts+90000*5 {
			pts = target
		}
	}
	if pts < m.lastAudioPTS90k {
		pts = m.lastAudioPTS90k
	}
	m.lastAudioPTS90k = pts
	m.nextAudioPTS90k = pts + frameStep
	return pts
}

func absDiffU64(a, b uint64) uint64 {
	if a >= b {
		return a - b
	}
	return b - a
}

func (m *Muxer) writePAT() error {
	pkt := &m.pktBuf
	for i := range pkt {
		pkt[i] = 0xFF
	}
	// TS Header (4 bytes): PUSI=1, PID=0x0000, payload-only (AFC=1)
	pkt[0] = SyncByte
	pkt[1] = 0x40
	pkt[2] = 0x00
	pkt[3] = 0x10 | (m.ccPAT & 0x0F)
	m.ccPAT = (m.ccPAT + 1) & 0x0F

	// Pointer field = 0
	pkt[4] = 0x00

	// PAT section starts at offset 5.
	sec := pkt[5:]
	sec[0] = 0x00 // table_id = PAT
	// section_length = 5 (header) + 4 (1 program) + 4 (CRC) = 13
	const secLen = 13
	sec[1] = 0xB0 | byte((secLen>>8)&0x0F)
	sec[2] = byte(secLen & 0xFF)
	binary.BigEndian.PutUint16(sec[3:5], transportStreamID)
	sec[5] = 0xC1 // reserved=11, version=0, current_next=1
	sec[6] = 0x00 // section_number
	sec[7] = 0x00 // last_section_number
	binary.BigEndian.PutUint16(sec[8:10], programNumber)
	sec[10] = 0xE0 | byte((PIDPMT>>8)&0x1F)
	sec[11] = byte(PIDPMT & 0xFF)

	crc := CRC32MPEG2(sec[:12])
	binary.BigEndian.PutUint32(sec[12:16], crc)

	_, err := m.w.Write(pkt[:])
	return err
}

func (m *Muxer) writePMT() error {
	pkt := &m.pktBuf
	for i := range pkt {
		pkt[i] = 0xFF
	}
	// TS Header (4 bytes): PUSI=1, PID=PIDPMT (0x1000), payload-only (AFC=1)
	pkt[0] = SyncByte
	pkt[1] = 0x40 | byte((PIDPMT>>8)&0x1F)
	pkt[2] = byte(PIDPMT & 0xFF)
	pkt[3] = 0x10 | (m.ccPMT & 0x0F)
	m.ccPMT = (m.ccPMT + 1) & 0x0F

	// Pointer field = 0
	pkt[4] = 0x00

	sec := pkt[5:]
	pos := 0
	sec[pos] = 0x02 // table_id = PMT
	pos += 3        // reserve bytes 1..2 for section_length

	binary.BigEndian.PutUint16(sec[pos:pos+2], programNumber)
	pos += 2
	sec[pos] = 0xC1 | ((m.pmtVersion & 0x1F) << 1)
	pos++
	sec[pos] = 0x00 // section_number
	pos++
	sec[pos] = 0x00 // last_section_number
	pos++
	// PCR_PID = PIDVideo (0x0100)
	sec[pos] = 0xE0 | byte((PIDVideo>>8)&0x1F)
	sec[pos+1] = byte(PIDVideo & 0xFF)
	pos += 2
	// program_info_length = 0
	sec[pos] = 0xF0
	sec[pos+1] = 0x00
	pos += 2

	// Video elementary stream entry
	sec[pos] = m.videoCodec.streamType()
	sec[pos+1] = 0xE0 | byte((PIDVideo>>8)&0x1F)
	sec[pos+2] = byte(PIDVideo & 0xFF)
	sec[pos+3] = 0xF0
	sec[pos+4] = 0x00
	pos += 5

	// Optional ADTS AAC elementary stream entry
	if m.audioInPMT {
		sec[pos] = StreamTypeAAC
		sec[pos+1] = 0xE0 | byte((PIDAudio>>8)&0x1F)
		sec[pos+2] = byte(PIDAudio & 0xFF)
		sec[pos+3] = 0xF0
		sec[pos+4] = 0x00
		pos += 5
	}

	secLen := (pos - 3) + 4 // bytes after section_length + 4-byte CRC
	sec[1] = 0xB0 | byte((secLen>>8)&0x0F)
	sec[2] = byte(secLen & 0xFF)

	crc := CRC32MPEG2(sec[:pos])
	binary.BigEndian.PutUint32(sec[pos:pos+4], crc)

	_, err := m.w.Write(pkt[:])
	return err
}

func (m *Muxer) writePES(pid uint16, streamID byte, pts90k uint64, payload []byte, isVideo, randomAccess, withPCR bool) error {
	// Build PES header (14 bytes: 6-byte prefix/length + 3-byte flags + 5-byte PTS).
	const pesHdrLen = 14
	need := pesHdrLen + len(payload)
	if cap(m.pesBuf) < need {
		m.pesBuf = make([]byte, need)
	}
	pes := m.pesBuf[:need]

	pes[0] = 0x00
	pes[1] = 0x00
	pes[2] = 0x01
	pes[3] = streamID

	// Video PES uses unbounded length (0x0000); audio uses exact length when it fits uint16.
	if isVideo || len(payload)+8 > 0xFFFF {
		pes[4] = 0x00
		pes[5] = 0x00
	} else {
		binary.BigEndian.PutUint16(pes[4:6], uint16(len(payload)+8))
	}

	pes[6] = 0x84 // '10' marker + data_alignment_indicator=1
	pes[7] = 0x80 // PTS only (PTS_DTS_flags = 10)
	pes[8] = 0x05 // PES_header_data_length = 5 bytes
	encodePTS33(pes[9:14], pts90k)
	copy(pes[pesHdrLen:], payload)

	var cc *uint8
	if pid == PIDVideo {
		cc = &m.ccVideo
	} else {
		cc = &m.ccAudio
	}

	off := 0
	first := true
	for off < len(pes) {
		pkt := &m.pktBuf
		remaining := len(pes) - off

		pkt[0] = SyncByte
		if first {
			pkt[1] = 0x40 | byte((pid>>8)&0x1F)
		} else {
			pkt[1] = byte((pid >> 8) & 0x1F)
		}
		pkt[2] = byte(pid & 0xFF)

		needAF := first && (withPCR || randomAccess)
		var afPayloadMin int
		if needAF {
			if withPCR {
				afPayloadMin = 8 // 1 len + 1 flags + 6 PCR
			} else {
				afPayloadMin = 2 // 1 len + 1 flags
			}
		}

		maxPayload := 184 - afPayloadMin
		if !needAF && remaining < 184 {
			needAF = true
			maxPayload = remaining
		}

		if !needAF {
			// Payload-only packet (AFC = 1).
			pkt[3] = 0x10 | (*cc & 0x0F)
			*cc = (*cc + 1) & 0x0F
			copy(pkt[4:], pes[off:off+184])
			off += 184
		} else {
			// Adaptation field + payload (AFC = 3).
			pkt[3] = 0x30 | (*cc & 0x0F)
			*cc = (*cc + 1) & 0x0F

			chunk := remaining
			if chunk > maxPayload {
				chunk = maxPayload
			}
			afTotal := 184 - chunk // total adaptation bytes including length byte

			if afTotal == 1 {
				// 1-byte adaptation field: length=0, no flags byte (valid stuffing).
				pkt[4] = 0x00
			} else {
				pkt[4] = byte(afTotal - 1)
				var flags byte
				if first && randomAccess {
					flags |= 0x40
				}
				if first && withPCR {
					flags |= 0x10
				}
				pkt[5] = flags
				pos := 6
				if first && withPCR {
					encodePCR(pkt[pos:pos+6], pts90k, 0)
					pos += 6
				}
				for pos < 4+afTotal {
					pkt[pos] = 0xFF
					pos++
				}
			}

			copy(pkt[4+afTotal:], pes[off:off+chunk])
			off += chunk
		}

		if _, err := m.w.Write(pkt[:]); err != nil {
			return err
		}
		first = false
	}
	return nil
}

// encodePTS33 writes a 33-bit 90kHz PTS value into a 5-byte PES PTS field
// (prefix 0010 for PTS-only).
func encodePTS33(dst []byte, pts uint64) {
	pts &= MaskPTS33
	dst[0] = 0x21 | byte((pts>>29)&0x0E)
	dst[1] = byte(pts >> 22)
	dst[2] = 0x01 | byte((pts>>14)&0xFE)
	dst[3] = byte(pts >> 7)
	dst[4] = 0x01 | byte((pts<<1)&0xFE)
}

// encodePCR writes a 33-bit PCR_base + 6 reserved '1' bits + 9-bit PCR_ext
// into a 6-byte TS adaptation field PCR slot.
func encodePCR(dst []byte, base uint64, ext uint16) {
	base &= MaskPTS33
	ext &= 0x01FF
	dst[0] = byte(base >> 25)
	dst[1] = byte(base >> 17)
	dst[2] = byte(base >> 9)
	dst[3] = byte(base >> 1)
	dst[4] = byte((base&1)<<7) | 0x7E | byte((ext>>8)&0x01)
	dst[5] = byte(ext)
}

// SplitAnnexB splits an Annex-B H.264/H.265 bitstream on 3-byte (00 00 01) and
// 4-byte (00 00 00 01) start codes and returns views of the raw NALUs without
// start codes. Empty NALUs are omitted.
func SplitAnnexB(data []byte) [][]byte {
	var nalus [][]byte
	n := len(data)
	i := 0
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
		end := n
		for end > start && data[end-1] == 0 {
			end--
		}
		if end > start {
			nalus = append(nalus, data[start:end])
		}
	}
	return nalus
}

// InferVideoCodec inspects split Annex-B NALUs for H.265 VPS/SPS or H.264 SPS/PPS.
func InferVideoCodec(nalus [][]byte) VideoCodec {
	var hasH265VPS, hasH265SPS, hasH264SPS, hasH264PPS bool
	for _, nalu := range nalus {
		if len(nalu) == 0 {
			continue
		}
		if len(nalu) >= 2 {
			h265Type := (nalu[0] >> 1) & 0x3F
			if h265Type == 32 {
				hasH265VPS = true
			} else if h265Type == 33 {
				hasH265SPS = true
			}
		}
		h264Type := nalu[0] & 0x1F
		if h264Type == 7 {
			hasH264SPS = true
		} else if h264Type == 8 {
			hasH264PPS = true
		}
	}
	if hasH265VPS && hasH265SPS {
		return VideoH265
	}
	if hasH264SPS && hasH264PPS {
		return VideoH264
	}
	return VideoNone
}

// ensureADTS returns payload verbatim when it already carries valid ADTS framing
// (supporting single or concatenated ADTS frames), or wraps raw AAC payload in
// a 7-byte ADTS header.
func ensureADTS(payload []byte, sampleRate, channels int) ([]byte, int) {
	if validLen, sr, ok := parseADTSChain(payload); ok {
		if sr <= 0 {
			sr = sampleRate
		}
		if sr <= 0 {
			sr = 16000
		}
		return payload[:validLen], sr
	}

	// Synthesize a 7-byte ADTS header (protection_absent=1, profile=AAC-LC).
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	srIdx := findAACSampleRateIndex(sampleRate)
	if srIdx < 0 {
		return nil, 0
	}
	if channels <= 0 || channels > 7 {
		channels = 1
	}
	frameLen := 7 + len(payload)
	if frameLen > 0x1FFF {
		return nil, 0
	}

	const profileMinus1 = 1 // AAC-LC (objectType 2 - 1)
	out := make([]byte, frameLen)
	out[0] = 0xFF
	out[1] = 0xF1 // syncword 0xFFF, ID=0 (MPEG-4), layer=00, protection_absent=1
	out[2] = byte((profileMinus1 << 6) | ((srIdx & 0x0F) << 2) | ((channels >> 2) & 0x01))
	out[3] = byte(((channels & 0x03) << 6) | ((frameLen >> 11) & 0x03))
	out[4] = byte((frameLen >> 3) & 0xFF)
	out[5] = byte(((frameLen & 0x07) << 5) | 0x1F)
	out[6] = 0xFC // buffer fullness 0x7FF low bits + 0 raw blocks minus 1
	copy(out[7:], payload)
	return out, aacSampleRates[srIdx]
}

func parseADTSChain(data []byte) (totalLen int, sampleRate int, ok bool) {
	off := 0
	for off+7 <= len(data) {
		if data[off] != 0xFF || (data[off+1]&0xF6) != 0xF0 {
			break
		}
		hdrLen := 7
		if (data[off+1] & 0x01) == 0 {
			hdrLen = 9
		}
		frameLen := (int(data[off+3]&0x03) << 11) | (int(data[off+4]) << 3) | (int(data[off+5]) >> 5)
		if frameLen < hdrLen || off+frameLen > len(data) {
			break
		}
		if sampleRate == 0 {
			srIdx := int((data[off+2] >> 2) & 0x0F)
			if srIdx < len(aacSampleRates) {
				sampleRate = aacSampleRates[srIdx]
			}
		}
		off += frameLen
	}
	if off == 0 {
		return 0, 0, false
	}
	return off, sampleRate, true
}

func findAACSampleRateIndex(sr int) int {
	for i, r := range aacSampleRates {
		if r == sr {
			return i
		}
	}
	return -1
}
