package fmp4

import (
	"encoding/binary"
	"errors"
)

const (
	// VideoTrackID is track 1 in the generated fMP4 init and media segments.
	VideoTrackID uint32 = 1
	// AudioTrackID is track 2 (optional AAC) in the generated fMP4 segments.
	AudioTrackID uint32 = 2
	// VideoTimescale is the standard 90 kHz MPEG video clock.
	VideoTimescale uint32 = 90000
)

var unityMatrix = [9]uint32{
	0x00010000, 0, 0,
	0, 0x00010000, 0,
	0, 0, 0x40000000,
}

// InitConfig describes the tracks encoded into an fMP4 init segment (ftyp + moov).
type InitConfig struct {
	VideoFourCC     string // "avc1" or "hvc1"
	VideoConfigTag  string // "avcC" or "hvcC"
	VideoConfigData []byte
	Width           int
	Height          int

	HasAudio        bool
	AudioSampleRate int
	AudioChannels   int
	AudioASC        []byte
}

// BuildInitSegment constructs a complete ISO-BMFF fMP4 initialization segment
// (ftyp + moov) suitable for MSE, iOS ManagedMediaSource, and ffprobe.
func BuildInitSegment(cfg InitConfig) ([]byte, error) {
	if cfg.VideoFourCC != "avc1" && cfg.VideoFourCC != "hvc1" {
		return nil, errors.New("fmp4: unsupported video FourCC")
	}
	if len(cfg.VideoConfigData) == 0 || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, errors.New("fmp4: incomplete video init configuration")
	}
	if cfg.HasAudio && (cfg.AudioSampleRate <= 0 || len(cfg.AudioASC) == 0) {
		return nil, errors.New("fmp4: incomplete audio init configuration")
	}

	var w boxWriter
	w.buf = make([]byte, 0, 1024)

	// ftyp: major=isom, minor=0x200, compatible=[isom, iso5, iso6, mp41]
	ftyp := w.start("ftyp")
	w.str("isom")
	w.u32(0x00000200)
	w.str("isom")
	w.str("iso5")
	w.str("iso6")
	w.str("mp41")
	w.end(ftyp)

	// moov
	moov := w.start("moov")
	nextTrackID := uint32(2)
	if cfg.HasAudio {
		nextTrackID = 3
	}
	writeMVHD(&w, nextTrackID)
	writeVideoTrak(&w, cfg)
	if cfg.HasAudio {
		writeAudioTrak(&w, cfg)
	}
	writeMVEX(&w, cfg.HasAudio)
	w.end(moov)

	return w.buf, nil
}

// BuildMediaSegment constructs a single-sample fragmented MP4 media segment
// (moof + mdat) using tfhd default-base-is-moof and tfdt v1 (64-bit).
func BuildMediaSegment(seqNum uint32, trackID uint32, baseDecodeTime uint64, duration uint32, sample []byte, isSync bool) []byte {
	var w boxWriter
	w.buf = make([]byte, 0, 128+len(sample))

	moof := w.start("moof")

	// mfhd (version=0, flags=0)
	mfhd := w.startFull("mfhd", 0, 0)
	w.u32(seqNum)
	w.end(mfhd)

	// traf
	traf := w.start("traf")

	// tfhd (version=0, flags=0x020000 default-base-is-moof)
	tfhd := w.startFull("tfhd", 0, 0x020000)
	w.u32(trackID)
	w.end(tfhd)

	// tfdt (version=1, 64-bit baseMediaDecodeTime)
	tfdt := w.startFull("tfdt", 1, 0)
	w.u64(baseDecodeTime)
	w.end(tfdt)

	// trun (version=0, flags=0x000701: data-offset | sample-duration | sample-size | sample-flags)
	trun := w.startFull("trun", 0, 0x000701)
	w.u32(1) // sample_count
	dataOffsetPos := len(w.buf)
	w.u32(0) // placeholder for data_offset, patched once moof ends
	w.u32(duration)
	w.u32(uint32(len(sample)))
	if isSync {
		// sample_depends_on=2 (independent / IDR / audio), sample_is_non_sync_sample=0
		w.u32(0x02000000)
	} else {
		// sample_depends_on=1 (depends on other frames), sample_is_non_sync_sample=1
		w.u32(0x01010000)
	}
	w.end(trun)

	w.end(traf)
	w.end(moof)

	// Patch trun data_offset: bytes from start of moof to first sample byte in mdat.
	moofSize := uint32(len(w.buf) - moof)
	binary.BigEndian.PutUint32(w.buf[dataOffsetPos:dataOffsetPos+4], moofSize+8)

	// mdat
	mdat := w.start("mdat")
	w.bytes(sample)
	w.end(mdat)

	return w.buf
}

func writeMVHD(w *boxWriter, nextTrackID uint32) {
	b := w.startFull("mvhd", 0, 0)
	w.u32(0)          // creation_time
	w.u32(0)          // modification_time
	w.u32(1000)       // timescale
	w.u32(0)          // duration (0 for fragmented live stream)
	w.u32(0x00010000) // rate 1.0
	w.u16(0x0100)     // volume 1.0
	w.zeros(10)       // reserved
	for _, v := range unityMatrix {
		w.u32(v)
	}
	w.zeros(24) // pre_defined
	w.u32(nextTrackID)
	w.end(b)
}

func writeVideoTrak(w *boxWriter, cfg InitConfig) {
	trak := w.start("trak")

	// tkhd (flags=0x000003: track_enabled | track_in_movie)
	tkhd := w.startFull("tkhd", 0, 0x000003)
	w.u32(0) // creation_time
	w.u32(0) // modification_time
	w.u32(VideoTrackID)
	w.u32(0) // reserved
	w.u32(0) // duration
	w.zeros(8)
	w.u16(0) // layer
	w.u16(0) // alternate_group
	w.u16(0) // volume (0 for video)
	w.u16(0) // reserved
	for _, v := range unityMatrix {
		w.u32(v)
	}
	w.u32(uint32(cfg.Width) << 16)
	w.u32(uint32(cfg.Height) << 16)
	w.end(tkhd)

	mdia := w.start("mdia")

	mdhd := w.startFull("mdhd", 0, 0)
	w.u32(0)
	w.u32(0)
	w.u32(VideoTimescale)
	w.u32(0)
	w.u16(0x55C4) // "und"
	w.u16(0)
	w.end(mdhd)

	hdlr := w.startFull("hdlr", 0, 0)
	w.u32(0)
	w.str("vide")
	w.zeros(12)
	w.str("VideoHandler\x00")
	w.end(hdlr)

	minf := w.start("minf")

	vmhd := w.startFull("vmhd", 0, 0x000001)
	w.u16(0)
	w.zeros(6)
	w.end(vmhd)

	writeDINF(w)

	stbl := w.start("stbl")
	stsd := w.startFull("stsd", 0, 0)
	w.u32(1) // entry_count

	// VisualSampleEntry: avc1 or hvc1
	writeVideoSampleEntry(w, cfg)
	w.end(stsd)

	writeEmptySampleTables(w)
	w.end(stbl)
	w.end(minf)
	w.end(mdia)
	w.end(trak)
}

func writeAudioTrak(w *boxWriter, cfg InitConfig) {
	trak := w.start("trak")

	tkhd := w.startFull("tkhd", 0, 0x000003)
	w.u32(0)
	w.u32(0)
	w.u32(AudioTrackID)
	w.u32(0)
	w.u32(0)
	w.zeros(8)
	w.u16(0)
	w.u16(1)      // alternate_group
	w.u16(0x0100) // volume 1.0
	w.u16(0)
	for _, v := range unityMatrix {
		w.u32(v)
	}
	w.u32(0)
	w.u32(0)
	w.end(tkhd)

	mdia := w.start("mdia")

	mdhd := w.startFull("mdhd", 0, 0)
	w.u32(0)
	w.u32(0)
	w.u32(uint32(cfg.AudioSampleRate))
	w.u32(0)
	w.u16(0x55C4) // "und"
	w.u16(0)
	w.end(mdhd)

	hdlr := w.startFull("hdlr", 0, 0)
	w.u32(0)
	w.str("soun")
	w.zeros(12)
	w.str("SoundHandler\x00")
	w.end(hdlr)

	minf := w.start("minf")

	smhd := w.startFull("smhd", 0, 0)
	w.u16(0)
	w.u16(0)
	w.end(smhd)

	writeDINF(w)

	stbl := w.start("stbl")
	stsd := w.startFull("stsd", 0, 0)
	w.u32(1) // entry_count

	// AudioSampleEntry: mp4a
	writeAudioSampleEntry(w, cfg)
	w.end(stsd)

	writeEmptySampleTables(w)
	w.end(stbl)
	w.end(minf)
	w.end(mdia)
	w.end(trak)
}

// writeVideoSampleEntry writes the avc1/hvc1 VisualSampleEntry box including
// its avcC/hvcC decoder configuration box and a 19-byte ISO-BMFF colr (nclx)
// BT.709 TV-range box so iOS/OLED displays render Hikvision/Dahua yuvj420p
// streams accurately without requiring an ffprobe/ffmpeg bitstream rewrite.
func writeVideoSampleEntry(w *boxWriter, cfg InitConfig) {
	vse := w.start(cfg.VideoFourCC)
	w.zeros(6)  // reserved
	w.u16(1)    // data_reference_index
	w.zeros(16) // pre_defined + reserved + pre_defined[3]
	w.u16(uint16(cfg.Width))
	w.u16(uint16(cfg.Height))
	w.u32(0x00480000) // horizresolution 72 dpi
	w.u32(0x00480000) // vertresolution 72 dpi
	w.u32(0)          // reserved
	w.u16(1)          // frame_count
	w.zeros(32)       // compressorname
	w.u16(0x0018)     // depth
	w.u16(0xFFFF)     // pre_defined (-1)

	cfgBox := w.start(cfg.VideoConfigTag)
	w.bytes(cfg.VideoConfigData)
	w.end(cfgBox)

	// 19-byte ISO/IEC 14496-12 colr box: nclx, BT.709 (1/1/1), TV/limited range (0).
	colr := w.start("colr")
	w.str("nclx")
	w.u16(1) // colour_primaries = BT.709
	w.u16(1) // transfer_characteristics = BT.709
	w.u16(1) // matrix_coefficients = BT.709
	w.u8(0)  // full_range_flag = 0 (TV/limited range) | 7 reserved 0 bits
	w.end(colr)

	w.end(vse)
}

func writeAudioSampleEntry(w *boxWriter, cfg InitConfig) {
	ase := w.start("mp4a")
	w.zeros(6)
	w.u16(1) // data_reference_index
	w.zeros(8)
	ch := cfg.AudioChannels
	if ch <= 0 {
		ch = 1
	}
	w.u16(uint16(ch))
	w.u16(16) // samplesize
	w.u16(0)
	w.u16(0)
	w.u32(uint32(cfg.AudioSampleRate) << 16)

	writeESDS(w, cfg.AudioASC)

	w.end(ase)
}

func writeESDS(w *boxWriter, asc []byte) {
	esds := w.startFull("esds", 0, 0)

	// Build descriptors bottom-up to compute exact VLQ sizes.
	decSpecLen := len(asc)
	decSpecSizeBytes := vlqLen(decSpecLen)
	decSpecTotal := 1 + decSpecSizeBytes + decSpecLen

	decCfgLen := 13 + decSpecTotal
	decCfgTotal := 1 + vlqLen(decCfgLen) + decCfgLen

	slCfgTotal := 3 // tag 0x06, len 1, predefined 0x02
	esDescrLen := 3 + decCfgTotal + slCfgTotal

	// ES_DescrTag (0x03)
	w.u8(0x03)
	w.vlq(esDescrLen)
	w.u16(uint16(AudioTrackID)) // ES_ID
	w.u8(0x00)                  // streamDependenceFlag/URL/OCR=0

	// DecoderConfigDescrTag (0x04)
	w.u8(0x04)
	w.vlq(decCfgLen)
	w.u8(0x40)    // objectTypeIndication: Audio ISO/IEC 14496-3 (MPEG-4 Audio)
	w.u8(0x15)    // streamType=5 (audio) << 2 | reserved(1)
	w.zeros(3)    // bufferSizeDB
	w.u32(128000) // maxBitrate
	w.u32(64000)  // avgBitrate

	// DecSpecificInfoTag (0x05)
	w.u8(0x05)
	w.vlq(decSpecLen)
	w.bytes(asc)

	// SLConfigDescrTag (0x06)
	w.u8(0x06)
	w.u8(0x01)
	w.u8(0x02) // predefined MP4

	w.end(esds)
}

func writeDINF(w *boxWriter) {
	dinf := w.start("dinf")
	dref := w.startFull("dref", 0, 0)
	w.u32(1)
	urlBox := w.startFull("url ", 0, 0x000001)
	w.end(urlBox)
	w.end(dref)
	w.end(dinf)
}

func writeEmptySampleTables(w *boxWriter) {
	stts := w.startFull("stts", 0, 0)
	w.u32(0)
	w.end(stts)

	stsc := w.startFull("stsc", 0, 0)
	w.u32(0)
	w.end(stsc)

	stsz := w.startFull("stsz", 0, 0)
	w.u32(0)
	w.u32(0)
	w.end(stsz)

	stco := w.startFull("stco", 0, 0)
	w.u32(0)
	w.end(stco)
}

func writeMVEX(w *boxWriter, hasAudio bool) {
	mvex := w.start("mvex")
	writeTREX(w, VideoTrackID)
	if hasAudio {
		writeTREX(w, AudioTrackID)
	}
	w.end(mvex)
}

func writeTREX(w *boxWriter, trackID uint32) {
	trex := w.startFull("trex", 0, 0)
	w.u32(trackID)
	w.u32(1) // default_sample_description_index
	w.u32(0) // default_sample_duration
	w.u32(0) // default_sample_size
	w.u32(0) // default_sample_flags
	w.end(trex)
}

type boxWriter struct {
	buf []byte
}

func (w *boxWriter) start(boxType string) int {
	pos := len(w.buf)
	w.buf = append(w.buf, 0, 0, 0, 0)
	w.buf = append(w.buf, boxType[0], boxType[1], boxType[2], boxType[3])
	return pos
}

func (w *boxWriter) startFull(boxType string, version uint8, flags uint32) int {
	pos := w.start(boxType)
	w.buf = append(w.buf, version, byte(flags>>16), byte(flags>>8), byte(flags))
	return pos
}

func (w *boxWriter) end(pos int) {
	size := uint32(len(w.buf) - pos)
	binary.BigEndian.PutUint32(w.buf[pos:pos+4], size)
}

func (w *boxWriter) u8(v uint8) { w.buf = append(w.buf, v) }

func (w *boxWriter) u16(v uint16) {
	w.buf = append(w.buf, byte(v>>8), byte(v))
}

func (w *boxWriter) u32(v uint32) {
	w.buf = append(w.buf, byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

func (w *boxWriter) u64(v uint64) {
	w.buf = append(w.buf,
		byte(v>>56), byte(v>>48), byte(v>>40), byte(v>>32),
		byte(v>>24), byte(v>>16), byte(v>>8), byte(v),
	)
}

func (w *boxWriter) str(s string) { w.buf = append(w.buf, s...) }

func (w *boxWriter) bytes(b []byte) { w.buf = append(w.buf, b...) }

func (w *boxWriter) zeros(n int) {
	for i := 0; i < n; i++ {
		w.buf = append(w.buf, 0)
	}
}

func vlqLen(n int) int {
	if n < 0x80 {
		return 1
	}
	if n < 0x4000 {
		return 2
	}
	if n < 0x200000 {
		return 3
	}
	return 4
}

func (w *boxWriter) vlq(n int) {
	switch vlqLen(n) {
	case 1:
		w.u8(byte(n & 0x7F))
	case 2:
		w.u8(byte(0x80 | ((n >> 7) & 0x7F)))
		w.u8(byte(n & 0x7F))
	case 3:
		w.u8(byte(0x80 | ((n >> 14) & 0x7F)))
		w.u8(byte(0x80 | ((n >> 7) & 0x7F)))
		w.u8(byte(n & 0x7F))
	default:
		w.u8(byte(0x80 | ((n >> 21) & 0x7F)))
		w.u8(byte(0x80 | ((n >> 14) & 0x7F)))
		w.u8(byte(0x80 | ((n >> 7) & 0x7F)))
		w.u8(byte(n & 0x7F))
	}
}
