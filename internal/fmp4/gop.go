package fmp4

import (
	"encoding/binary"
	"errors"
	"sort"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

const (
	aacFrameSamples   uint32 = 1024
	minFrameDeltaMs   int64  = 15
	maxNominalDeltaMs int64  = 250
	maxFrameDeltaMs   int64  = 2000
)

// IndexedSample records the exact byte location and timing metadata of a single
// video or audio sample stored inside a CMAF .m4s media segment. A slice of
// IndexedSample forms the compact SampleIndex consumed by FaststartMP4Reader
// to synthesize a non-fragmented +faststart MP4 directly from cached .m4s files.
type IndexedSample struct {
	SegIdx          int    // 0-based CMAF segment index
	DataOffsetInSeg int64  // exact byte offset of sample data inside seg_<SegIdx>.m4s
	Size            uint32 // sample payload length in bytes
	DurTicks        uint32 // sample duration in track timescale (90000 video / SampleRate audio)
	IsSync          bool   // true for IDR/IRAP video keyframes and all AAC audio frames
	IsAudio         bool   // false = video (track 1), true = audio (track 2)
}

// GOPSegment holds a complete multi-sample CMAF .m4s segment (moof + mdat)
// along with its sample index entries and continuous decode-time progression.
type GOPSegment struct {
	Bytes         []byte
	Samples       []IndexedSample
	BaseVideoDT   uint64
	NextVideoDT   uint64
	BaseAudioDT   uint64
	NextAudioDT   uint64
	VideoDurTicks uint64
	VideoFrames   int
	AudioFrames   int
}

type preparedVideoSample struct {
	data   []byte
	ptsMs  int64
	dur    uint32
	isSync bool
}

type preparedAudioSample struct {
	data []byte
	dur  uint32
}

// BuildGOPSegment emits a valid multi-sample CMAF .m4s segment (moof + mdat)
// with tfhd default-base-is-moof, tfdt v1 (64-bit), and trun data_offset +
// per-sample duration, size, and sync/non-sync flags for a full GOP of
// dahua.MediaFrame.
//
// In-band parameter sets (VPS/SPS/PPS) and AUDs are stripped from H.265/H.264
// access units for strict hvc1/avc1 compliance. Optional AAC frames (raw or
// ADTS-wrapped) are muxed into Track 2 when cfg.HasAudio is true; G.711 and
// any other non-AAC audio frames are safely ignored/dropped.
//
// nextVideoPTSMs, if > 0, specifies the timestamp (ms) of the first video frame
// of the FOLLOWING GOP so the last frame of this GOP receives its exact
// duration without cumulative drift across segments.
func BuildGOPSegment(
	cfg InitConfig,
	seqNum uint32,
	segIdx int,
	baseVideoDT uint64,
	baseAudioDT uint64,
	defaultVideoDurTicks uint32,
	nextVideoPTSMs int64,
	frames []dahua.MediaFrame,
) (GOPSegment, error) {
	if cfg.VideoFourCC != "avc1" && cfg.VideoFourCC != "hvc1" {
		return GOPSegment{}, errors.New("fmp4: BuildGOPSegment requires avc1 or hvc1 InitConfig")
	}
	isHEVC := cfg.VideoFourCC == "hvc1"
	if defaultVideoDurTicks == 0 {
		defaultVideoDurTicks = VideoTimescale / 25
	}

	vSamples := make([]preparedVideoSample, 0, len(frames))
	var aSamples []preparedAudioSample
	var totalVideoBytes int
	var totalAudioBytes int

	for _, f := range frames {
		switch f.Kind {
		case dahua.FrameVideo:
			if len(f.Payload) == 0 {
				continue
			}
			sample, detectedKey := AnnexBToAVCC(f.Payload, isHEVC, true)
			if len(sample) == 0 {
				continue
			}
			vSamples = append(vSamples, preparedVideoSample{
				data:   sample,
				ptsMs:  f.TimestampMs,
				isSync: f.IsKeyframe || detectedKey,
			})
			totalVideoBytes += len(sample)

		case dahua.FrameAudio:
			// Safely ignore/drop G.711 (PCMU/PCMA), PCM, G.726, and any non-AAC audio.
			if !cfg.HasAudio || f.Codec != dahua.CodecAAC || len(f.Payload) == 0 {
				continue
			}
			for _, part := range splitADTSFrames(f.Payload) {
				raw, _, _ := StripADTS(part)
				if len(raw) == 0 {
					continue
				}
				aSamples = append(aSamples, preparedAudioSample{
					data: raw,
					dur:  aacFrameSamples,
				})
				totalAudioBytes += len(raw)
			}
		}
	}

	if len(vSamples) == 0 {
		return GOPSegment{}, errors.New("fmp4: BuildGOPSegment: GOP contains no decodable video samples")
	}

	// Compute per-sample video durations in 90 kHz ticks. Seed nominalDur from
	// the median healthy in-range delta (15..250ms, i.e. 4..66fps) across the
	// GOP so neither omitted SPS FPS, nor burst/duplicate frames (+0/+1ms), nor
	// occasional dropped-frame gaps (e.g. 200ms) can distort frame cadence or
	// emit sub-frame micro-durations ("non monotonically increasing dts").
	minAbsTicks := uint32(minFrameDeltaMs * 90)
	maxNominalTicks := uint32(maxNominalDeltaMs * 90)
	nominalDur := defaultVideoDurTicks
	if nominalDur < minAbsTicks {
		nominalDur = VideoTimescale / 25
	}
	if nominalDur > maxNominalTicks {
		nominalDur = maxNominalTicks
	}
	healthyDeltas := make([]int, 0, len(vSamples))
	for i := 0; i+1 < len(vSamples); i++ {
		d := vSamples[i+1].ptsMs - vSamples[i].ptsMs
		if d >= minFrameDeltaMs && d <= maxNominalDeltaMs {
			healthyDeltas = append(healthyDeltas, int(d))
		}
	}
	if len(healthyDeltas) > 0 {
		sort.Ints(healthyDeltas)
		nominalDur = uint32(healthyDeltas[len(healthyDeltas)/2] * 90)
	}

	minFloorTicks := nominalDur / 2
	if minFloorTicks < minAbsTicks {
		minFloorTicks = minAbsTicks
	}

	var videoDurSum uint64
	for i := range vSamples {
		var deltaMs int64
		if i+1 < len(vSamples) {
			deltaMs = vSamples[i+1].ptsMs - vSamples[i].ptsMs
		} else if nextVideoPTSMs > 0 {
			deltaMs = nextVideoPTSMs - vSamples[i].ptsMs
		}
		dur := nominalDur
		if deltaMs >= minFrameDeltaMs && deltaMs <= maxFrameDeltaMs {
			cand := uint32(deltaMs * 90)
			if cand >= minFloorTicks {
				dur = cand
			}
		}
		if dur == 0 {
			dur = defaultVideoDurTicks
		}
		vSamples[i].dur = dur
		videoDurSum += uint64(dur)
	}

	hasAudioTrack := cfg.HasAudio && len(aSamples) > 0

	// Pre-size buffer: moof (~128B + 12B/sample) + 8B mdat header + payloads.
	estSize := 160 + (len(vSamples)+len(aSamples))*12 + totalVideoBytes + totalAudioBytes
	var w boxWriter
	w.buf = make([]byte, 0, estSize)

	moof := w.start("moof")

	// mfhd (version=0, flags=0)
	mfhd := w.startFull("mfhd", 0, 0)
	w.u32(seqNum)
	w.end(mfhd)

	// Video traf (Track 1)
	vTraf := w.start("traf")
	vTFHD := w.startFull("tfhd", 0, 0x020000) // default-base-is-moof
	w.u32(VideoTrackID)
	w.end(vTFHD)

	vTFDT := w.startFull("tfdt", 1, 0) // v1 64-bit baseMediaDecodeTime
	w.u64(baseVideoDT)
	w.end(vTFDT)

	// trun flags=0x000701: data-offset | sample-duration | sample-size | sample-flags
	vTRUN := w.startFull("trun", 0, 0x000701)
	w.u32(uint32(len(vSamples)))
	vDataOffsetPos := len(w.buf)
	w.u32(0) // patched once moof ends
	for _, s := range vSamples {
		w.u32(s.dur)
		w.u32(uint32(len(s.data)))
		if s.isSync {
			w.u32(0x02000000) // independent / sync sample
		} else {
			w.u32(0x01010000) // depends on other frames / non-sync
		}
	}
	w.end(vTRUN)
	w.end(vTraf)

	// Optional Audio traf (Track 2)
	aDataOffsetPos := -1
	var audioDurSum uint64
	if hasAudioTrack {
		aTraf := w.start("traf")
		aTFHD := w.startFull("tfhd", 0, 0x020000) // default-base-is-moof
		w.u32(AudioTrackID)
		w.end(aTFHD)

		aTFDT := w.startFull("tfdt", 1, 0) // v1 64-bit baseMediaDecodeTime
		w.u64(baseAudioDT)
		w.end(aTFDT)

		aTRUN := w.startFull("trun", 0, 0x000701)
		w.u32(uint32(len(aSamples)))
		aDataOffsetPos = len(w.buf)
		w.u32(0) // patched once moof ends
		for _, s := range aSamples {
			w.u32(s.dur)
			w.u32(uint32(len(s.data)))
			w.u32(0x02000000) // AAC frames are independent sync samples
			audioDurSum += uint64(s.dur)
		}
		w.end(aTRUN)
		w.end(aTraf)
	}

	w.end(moof)

	moofSize := uint32(len(w.buf) - moof)
	vDataStart := moofSize + 8
	binary.BigEndian.PutUint32(w.buf[vDataOffsetPos:vDataOffsetPos+4], vDataStart)
	if aDataOffsetPos >= 0 {
		binary.BigEndian.PutUint32(w.buf[aDataOffsetPos:aDataOffsetPos+4], vDataStart+uint32(totalVideoBytes))
	}

	// mdat: all video samples followed by all audio samples.
	mdat := w.start("mdat")
	indexed := make([]IndexedSample, 0, len(vSamples)+len(aSamples))
	for _, s := range vSamples {
		off := int64(len(w.buf))
		w.bytes(s.data)
		indexed = append(indexed, IndexedSample{
			SegIdx:          segIdx,
			DataOffsetInSeg: off,
			Size:            uint32(len(s.data)),
			DurTicks:        s.dur,
			IsSync:          s.isSync,
			IsAudio:         false,
		})
	}
	if hasAudioTrack {
		for _, s := range aSamples {
			off := int64(len(w.buf))
			w.bytes(s.data)
			indexed = append(indexed, IndexedSample{
				SegIdx:          segIdx,
				DataOffsetInSeg: off,
				Size:            uint32(len(s.data)),
				DurTicks:        s.dur,
				IsSync:          true,
				IsAudio:         true,
			})
		}
	}
	w.end(mdat)

	return GOPSegment{
		Bytes:         w.buf,
		Samples:       indexed,
		BaseVideoDT:   baseVideoDT,
		NextVideoDT:   baseVideoDT + videoDurSum,
		BaseAudioDT:   baseAudioDT,
		NextAudioDT:   baseAudioDT + audioDurSum,
		VideoDurTicks: videoDurSum,
		VideoFrames:   len(vSamples),
		AudioFrames:   len(aSamples),
	}, nil
}

// BuildGOPSegment is a stateful convenience wrapper around package-level
// BuildGOPSegment that automatically tracks mfhd sequence numbers and
// continuous video/audio decode timestamps across consecutive CMAF segments.
func (m *Muxer) BuildGOPSegment(segIdx int, frames []dahua.MediaFrame, nextVideoPTSMs int64) (GOPSegment, error) {
	if !m.Ready() {
		return GOPSegment{}, errors.New("fmp4: video track not configured")
	}
	nextSeq := m.seqNum + 1
	seg, err := BuildGOPSegment(
		m.initCfg,
		nextSeq,
		segIdx,
		m.gopVideoDT,
		m.gopAudioDT,
		m.defaultVideoDurationTicks(),
		nextVideoPTSMs,
		frames,
	)
	if err != nil {
		return GOPSegment{}, err
	}
	m.seqNum = nextSeq
	m.gopVideoDT = seg.NextVideoDT
	m.gopAudioDT = seg.NextAudioDT
	return seg, nil
}

// splitADTSFrames splits a payload holding one or more concatenated ADTS
// frames; non-ADTS payloads are returned unchanged as a single frame.
func splitADTSFrames(p []byte) [][]byte {
	if len(p) < 7 || p[0] != 0xFF || (p[1]&0xF0) != 0xF0 || (p[1]&0x06) != 0 {
		return [][]byte{p}
	}
	var out [][]byte
	rem := p
	for len(rem) >= 7 && rem[0] == 0xFF && (rem[1]&0xF0) == 0xF0 && (rem[1]&0x06) == 0 {
		n := int(rem[3]&0x03)<<11 | int(rem[4])<<3 | int(rem[5]>>5)
		if n < 7 || n > len(rem) {
			break
		}
		out = append(out, rem[:n])
		rem = rem[n:]
	}
	if len(out) == 0 {
		return [][]byte{p}
	}
	return out
}
