// Package fmp4 implements a zero-dependency pure-Go ISO-BMFF per-frame
// fragmented MP4 (fMP4) muxer for low-latency MSE / iOS ManagedMediaSource
// streaming of H.264 (avc1), H.265/HEVC (hvc1), and AAC (mp4a) bitstreams.
package fmp4

import (
	"errors"
	"fmt"
)

// VideoCodec identifies the configured video elementary stream codec.
type VideoCodec uint8

const (
	VideoNone VideoCodec = iota
	VideoH264
	VideoH265
)

func (c VideoCodec) String() string {
	switch c {
	case VideoH264:
		return "H.264"
	case VideoH265:
		return "H.265"
	default:
		return "unknown"
	}
}

// AudioConfig configures the optional AAC audio track inside the fMP4 container.
type AudioConfig struct {
	SampleRate int
	Channels   int
	ObjectType int // 0 or 2 => AAC-LC
}

// TrackInfo summarizes the parsed video/audio track metadata and raw decoder
// configuration records (avcC / hvcC / AudioSpecificConfig) for MSE and WebCodecs.
type TrackInfo struct {
	VideoCodec  VideoCodec
	Width       int
	Height      int
	FPS         int
	CodecString string // RFC 6381 video codec string (e.g. "hvc1.1.6.L120.90")
	VideoConfig []byte // raw avcC or hvcC bytes
	HasAudio    bool
	AudioCodec  string // RFC 6381 audio codec string (e.g. "mp4a.40.2")
	SampleRate  int
	Channels    int
	AudioASC    []byte // raw AudioSpecificConfig bytes
}

// MIMEType returns the MSE/ManagedMediaSource MIME string for the configured tracks.
func (t TrackInfo) MIMEType() string {
	if t.CodecString == "" {
		return ""
	}
	if t.HasAudio && t.AudioCodec != "" {
		return fmt.Sprintf(`video/mp4; codecs="%s, %s"`, t.CodecString, t.AudioCodec)
	}
	return fmt.Sprintf(`video/mp4; codecs="%s"`, t.CodecString)
}

// Muxer produces an fMP4 initialization segment (ftyp+moov) and per-frame
// media segments (moof+mdat) for one live stream. Not safe for concurrent use
// without external synchronization.
type Muxer struct {
	info        TrackInfo
	initCfg     InitConfig
	initSeg     []byte
	initDirty   bool
	vpss        [][]byte
	spss        [][]byte
	ppss        [][]byte
	seqNum         uint32
	baseSet        bool
	basePTSMs      int64
	videoInit      bool
	videoBasePTSMs int64
	videoFrames    uint64
	lastVideoDT    uint64
	nextVideoDT    uint64
	lastVideoMs    int64
	nomVideoDur    uint32
	audioInit      bool
	nextAudioDT    uint64
	gopVideoDT     uint64
	gopAudioDT     uint64
}

const (
	minVideoDurTicks      uint32 = 900   // 10 ms @ 90 kHz
	maxVideoDurTicks      uint32 = 45000 // 500 ms @ 90 kHz
	maxVideoClockJumpTick uint64 = 45000 // 500 ms forward snap threshold
)

// NewMuxer creates an unconfigured per-frame fMP4 muxer.
func NewMuxer() *Muxer {
	return &Muxer{}
}

// ConfigureVideoH264 parses the H.264 SPS/PPS NALUs and configures Track 1 as avc1.
func (m *Muxer) ConfigureVideoH264(sps, pps []byte, fps int) error {
	return m.ConfigureVideoH264Multi([][]byte{sps}, [][]byte{pps}, fps)
}

// ConfigureVideoH264Multi parses one or more H.264 SPS/PPS NALUs and configures
// Track 1 as avc1 with all unique parameter sets encoded into avcC.
func (m *Muxer) ConfigureVideoH264Multi(spss, ppss [][]byte, fps int) error {
	avcc, spsInfo, err := BuildAVCCMulti(spss, ppss)
	if err != nil {
		return err
	}
	m.vpss = nil
	m.spss = nil
	m.ppss = nil
	for _, s := range spss {
		if len(s) >= 4 {
			m.spss, _ = appendUniqueNALU(m.spss, s, 31)
		}
	}
	for _, p := range ppss {
		if len(p) > 0 {
			m.ppss, _ = appendUniqueNALU(m.ppss, p, 64)
		}
	}
	if fps <= 0 && len(m.spss) > 0 {
		fps = ParseH264SPSFPS(m.spss[0])
	}
	if fps <= 0 {
		fps = 25
	}
	m.info.VideoCodec = VideoH264
	m.info.Width = spsInfo.Width
	m.info.Height = spsInfo.Height
	m.info.FPS = fps
	m.info.CodecString = spsInfo.CodecString()
	m.info.VideoConfig = avcc

	m.initCfg.VideoFourCC = "avc1"
	m.initCfg.VideoConfigTag = "avcC"
	m.initCfg.VideoConfigData = avcc
	m.initCfg.Width = spsInfo.Width
	m.initCfg.Height = spsInfo.Height
	m.initDirty = true
	return nil
}

// ConfigureVideoH265 parses the H.265 VPS/SPS/PPS NALUs and configures Track 1 as hvc1.
func (m *Muxer) ConfigureVideoH265(vps, sps, pps []byte, fps int) error {
	return m.ConfigureVideoH265Multi([][]byte{vps}, [][]byte{sps}, [][]byte{pps}, fps)
}

// ConfigureVideoH265Multi parses one or more H.265 VPS/SPS/PPS NALUs and
// configures Track 1 as hvc1 with all unique parameter sets encoded into hvcC.
func (m *Muxer) ConfigureVideoH265Multi(vpss, spss, ppss [][]byte, fps int) error {
	hvcc, spsInfo, err := BuildHVCCMulti(vpss, spss, ppss)
	if err != nil {
		return err
	}
	m.vpss = nil
	m.spss = nil
	m.ppss = nil
	for _, v := range vpss {
		if len(v) >= 2 {
			m.vpss, _ = appendUniqueNALU(m.vpss, v, 16)
		}
	}
	for _, s := range spss {
		if len(s) >= 16 {
			m.spss, _ = appendUniqueNALU(m.spss, s, 16)
		}
	}
	for _, p := range ppss {
		if len(p) >= 2 {
			m.ppss, _ = appendUniqueNALU(m.ppss, p, 64)
		}
	}
	if fps <= 0 && len(m.spss) > 0 {
		fps = ParseH265SPSFPS(m.spss[0])
	}
	if fps <= 0 {
		fps = 25
	}
	m.info.VideoCodec = VideoH265
	m.info.Width = spsInfo.Width
	m.info.Height = spsInfo.Height
	m.info.FPS = fps
	m.info.CodecString = spsInfo.CodecString()
	m.info.VideoConfig = hvcc

	m.initCfg.VideoFourCC = "hvc1"
	m.initCfg.VideoConfigTag = "hvcC"
	m.initCfg.VideoConfigData = hvcc
	m.initCfg.Width = spsInfo.Width
	m.initCfg.Height = spsInfo.Height
	m.initDirty = true
	return nil
}

// UpdateVideoParamSets inspects an Annex-B video access unit for any VPS/SPS/PPS
// NALUs not yet present in the muxer's avcC/hvcC decoder configuration (for
// example, HEVC cameras alternating between pps_id=0 and pps_id=1 across GOPs).
// When new unique parameter sets are found, avcC/hvcC is rebuilt in place and
// (true, nil) is returned so the caller can emit a refreshed init segment.
func (m *Muxer) UpdateVideoParamSets(annexB []byte) (bool, error) {
	if !m.Ready() || len(annexB) == 0 {
		return false, nil
	}
	switch m.info.VideoCodec {
	case VideoH265:
		vpss, spss, ppss := ExtractAllH265ParamSets(annexB)
		if len(vpss) == 0 && len(spss) == 0 && len(ppss) == 0 {
			return false, nil
		}
		changed := false
		for _, v := range vpss {
			if len(v) >= 2 {
				var added bool
				m.vpss, added = appendUniqueNALU(m.vpss, v, 16)
				if added {
					changed = true
				}
			}
		}
		for _, s := range spss {
			if len(s) >= 16 {
				var added bool
				m.spss, added = appendUniqueNALU(m.spss, s, 16)
				if added {
					changed = true
				}
			}
		}
		for _, p := range ppss {
			if len(p) >= 2 {
				var added bool
				m.ppss, added = appendUniqueNALU(m.ppss, p, 64)
				if added {
					changed = true
				}
			}
		}
		if !changed {
			return false, nil
		}
		hvcc, spsInfo, err := BuildHVCCMulti(m.vpss, m.spss, m.ppss)
		if err != nil {
			return false, err
		}
		m.info.VideoConfig = hvcc
		m.info.CodecString = spsInfo.CodecString()
		m.initCfg.VideoConfigData = hvcc
		m.initDirty = true
		return true, nil

	case VideoH264:
		spss, ppss := ExtractAllH264ParamSets(annexB)
		if len(spss) == 0 && len(ppss) == 0 {
			return false, nil
		}
		changed := false
		for _, s := range spss {
			if len(s) >= 4 {
				var added bool
				m.spss, added = appendUniqueNALU(m.spss, s, 31)
				if added {
					changed = true
				}
			}
		}
		for _, p := range ppss {
			if len(p) > 0 {
				var added bool
				m.ppss, added = appendUniqueNALU(m.ppss, p, 64)
				if added {
					changed = true
				}
			}
		}
		if !changed {
			return false, nil
		}
		avcc, spsInfo, err := BuildAVCCMulti(m.spss, m.ppss)
		if err != nil {
			return false, err
		}
		m.info.VideoConfig = avcc
		m.info.CodecString = spsInfo.CodecString()
		m.initCfg.VideoConfigData = avcc
		m.initDirty = true
		return true, nil
	}
	return false, nil
}

// ConfigureAudioAAC configures optional Track 2 as MPEG-4 AAC (mp4a + esds).
func (m *Muxer) ConfigureAudioAAC(cfg AudioConfig) error {
	objType := cfg.ObjectType
	if objType <= 0 {
		objType = 2 // AAC-LC
	}
	ch := cfg.Channels
	if ch <= 0 {
		ch = 1
	}
	asc, err := BuildAudioSpecificConfig(objType, cfg.SampleRate, ch)
	if err != nil {
		return err
	}
	m.info.HasAudio = true
	m.info.AudioCodec = fmt.Sprintf("mp4a.40.%d", objType)
	m.info.SampleRate = cfg.SampleRate
	m.info.Channels = ch
	m.info.AudioASC = asc

	m.initCfg.HasAudio = true
	m.initCfg.AudioSampleRate = cfg.SampleRate
	m.initCfg.AudioChannels = ch
	m.initCfg.AudioASC = asc
	m.initDirty = true
	return nil
}

// Ready reports whether at least the video track has been configured.
func (m *Muxer) Ready() bool {
	return m.info.VideoCodec != VideoNone
}

// TrackInfo returns a snapshot of the configured video/audio track metadata.
func (m *Muxer) TrackInfo() TrackInfo {
	cp := m.info
	if len(m.info.VideoConfig) > 0 {
		cp.VideoConfig = append([]byte(nil), m.info.VideoConfig...)
	}
	if len(m.info.AudioASC) > 0 {
		cp.AudioASC = append([]byte(nil), m.info.AudioASC...)
	}
	return cp
}

// InitConfig returns a deep-copied snapshot of the ISO-BMFF init configuration
// used for Building CMAF init segments, GOP segments, and FaststartMP4Reader.
func (m *Muxer) InitConfig() InitConfig {
	cp := m.initCfg
	if len(m.initCfg.VideoConfigData) > 0 {
		cp.VideoConfigData = append([]byte(nil), m.initCfg.VideoConfigData...)
	}
	if len(m.initCfg.AudioASC) > 0 {
		cp.AudioASC = append([]byte(nil), m.initCfg.AudioASC...)
	}
	return cp
}

// InitSegment returns the cached (or freshly built) ftyp+moov initialization segment.
func (m *Muxer) InitSegment() ([]byte, error) {
	if !m.Ready() {
		return nil, errors.New("fmp4: video track not configured")
	}
	if m.initDirty || len(m.initSeg) == 0 {
		seg, err := BuildInitSegment(m.initCfg)
		if err != nil {
			return nil, err
		}
		m.initSeg = seg
		m.initDirty = false
	}
	return m.initSeg, nil
}

// VideoSegment converts an Annex-B H.264/H.265 video access unit into both a
// length-prefixed AVCC/HVCC sample and a per-frame fMP4 media segment (moof+mdat).
// Parameter sets (VPS/SPS/PPS) are stripped from the sample payload for strict
// avc1/hvc1 compliance.
func (m *Muxer) VideoSegment(annexB []byte, ptsMs int64, durationMs int64, isKeyframe bool) (fmp4Chunk []byte, sample []byte, keyframe bool, err error) {
	if !m.Ready() {
		return nil, nil, false, errors.New("fmp4: video track not configured")
	}
	isHEVC := m.info.VideoCodec == VideoH265
	sample, detectedKey := AnnexBToAVCC(annexB, isHEVC, true)
	if len(sample) == 0 {
		return nil, nil, false, errors.New("fmp4: empty video access unit after stripping parameter sets")
	}
	keyframe = isKeyframe || detectedKey

	defaultDur := m.defaultVideoDurationTicks()
	if !m.baseSet {
		m.baseSet = true
		m.basePTSMs = ptsMs
	}

	var (
		dts      uint64
		durTicks uint32
	)
	if !m.videoInit {
		m.videoInit = true
		m.videoBasePTSMs = m.basePTSMs
		if relMs := ptsMs - m.videoBasePTSMs; relMs > 0 {
			dts = uint64(relMs) * 90
		}
		durTicks = defaultDur
		if durationMs >= 10 && durationMs <= 500 {
			durTicks = uint32(durationMs * 90)
		}
		if durTicks < minVideoDurTicks {
			durTicks = defaultDur
		}
		m.nomVideoDur = durTicks
	} else {
		// Track smoothed nominal frame duration from healthy inter-frame intervals.
		stepMs := durationMs
		if stepMs <= 0 && ptsMs > m.lastVideoMs {
			stepMs = ptsMs - m.lastVideoMs
		}
		if stepMs >= 10 && stepMs <= 500 {
			stepTicks := uint32(stepMs * 90)
			if m.videoFrames == 1 && (stepTicks+450 < m.nomVideoDur || stepTicks > m.nomVideoDur+450) {
				m.nomVideoDur = stepTicks
			} else {
				m.nomVideoDur = (7*m.nomVideoDur + stepTicks + 4) / 8
			}
		}
		if m.nomVideoDur < minVideoDurTicks {
			m.nomVideoDur = defaultDur
		}

		// Keep tfdt strictly contiguous with the previous sample's end
		// (nextVideoDT = prev_dts + prev_dur) so MSE SourceBuffers never see
		// inter-frame gaps or negative overlaps from 1ms camera clock jitter.
		// Gently discipline durTicks via a bounded PLL toward camera wallclock,
		// snapping forward only on genuine stream pauses (>500ms).
		dts = m.nextVideoDT
		durTicks = m.nomVideoDur
		if ptsMs <= m.lastVideoMs {
			// Duplicate or backwards clock glitch: advance monotonically by
			// nomVideoDur and re-anchor videoBasePTSMs so subsequent frames
			// do not compress below nominal frame cadence.
			m.videoBasePTSMs = ptsMs - int64(dts/90)
		} else if relMs := ptsMs - m.videoBasePTSMs; relMs > 0 {
			cand := uint64(relMs) * 90
			if cand > m.nextVideoDT+maxVideoClockJumpTick {
				dts = cand
			} else {
				drift := int64(cand) - int64(m.nextVideoDT)
				adj := int64(m.nomVideoDur) + drift
				minAdj := (int64(m.nomVideoDur) * 3) / 4
				if minAdj < int64(minVideoDurTicks) {
					minAdj = int64(minVideoDurTicks)
				}
				maxAdj := int64(m.nomVideoDur) * 2
				if maxAdj > int64(maxVideoDurTicks) {
					maxAdj = int64(maxVideoDurTicks)
				}
				if adj < minAdj {
					adj = minAdj
				} else if adj > maxAdj {
					adj = maxAdj
				}
				durTicks = uint32(adj)
			}
		}
	}
	m.lastVideoDT = dts
	m.nextVideoDT = dts + uint64(durTicks)
	m.lastVideoMs = ptsMs
	m.videoFrames++

	m.seqNum++
	fmp4Chunk = BuildMediaSegment(m.seqNum, VideoTrackID, dts, durTicks, sample, keyframe)
	return fmp4Chunk, sample, keyframe, nil
}

// AudioSegment strips any ADTS header from payload and muxes the raw AAC frame
// into a Track 2 fMP4 media segment (moof+mdat). It returns both the fMP4 chunk
// and the raw ADTS-free AAC bytes (suitable for WebCodecs).
func (m *Muxer) AudioSegment(payload []byte, ptsMs int64) (fmp4Chunk []byte, rawAAC []byte, err error) {
	if !m.info.HasAudio || m.info.SampleRate <= 0 {
		return nil, nil, errors.New("fmp4: audio track not configured")
	}
	raw, _, _ := StripADTS(payload)
	if len(raw) == 0 {
		return nil, nil, errors.New("fmp4: empty AAC payload")
	}
	// Make an owned copy so callers/caches do not alias caller-provided slices.
	rawAAC = append([]byte(nil), raw...)

	const aacFrameSamples uint32 = 1024
	if !m.baseSet {
		m.baseSet = true
		m.basePTSMs = ptsMs
	}

	sr := uint64(m.info.SampleRate)
	var targetDT uint64
	if relMs := ptsMs - m.basePTSMs; relMs > 0 {
		targetDT = uint64(relMs) * sr / 1000
	}

	var dts uint64
	if !m.audioInit {
		m.audioInit = true
		dts = targetDT
	} else {
		dts = m.nextAudioDT
		// Re-sync gently only if camera audio clock jumps forward > 250ms.
		maxDrift := sr / 4
		if targetDT > dts+maxDrift {
			dts = targetDT
		}
	}
	m.nextAudioDT = dts + uint64(aacFrameSamples)

	m.seqNum++
	fmp4Chunk = BuildMediaSegment(m.seqNum, AudioTrackID, dts, aacFrameSamples, rawAAC, true)
	return fmp4Chunk, rawAAC, nil
}

func (m *Muxer) defaultVideoDurationTicks() uint32 {
	fps := m.info.FPS
	if fps <= 0 {
		fps = 25
	}
	return VideoTimescale / uint32(fps)
}
