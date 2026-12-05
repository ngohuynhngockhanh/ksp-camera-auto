package fmp4

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
)

// SegmentReadAtFunc reads len(p) bytes (or up to segment EOF) starting at byte
// offset off inside CMAF segment segIdx. It mirrors io.ReaderAt semantics per
// segment and may be backed by in-memory byte slices or cached .m4s files.
type SegmentReadAtFunc func(segIdx int, p []byte, off int64) (int, error)

type mdatSpan struct {
	mp4Offset int64 // start offset in virtual MP4 file (>= len(header))
	segIdx    int   // source segment index
	segOffset int64 // start offset within source segment
	length    int64 // contiguous byte length
}

type trackChunk struct {
	relOffset   int64
	sampleCount uint32
}

type trackPlan struct {
	samples    []IndexedSample
	chunks     []trackChunk
	totalTicks uint64
}

// FaststartMP4Reader synthesizes a standard non-fragmented +faststart ISO-BMFF
// MP4 (ftyp + moov + mdat, with mvhd duration > 0, stsd+colr, stts, stss, stsc,
// stsz, stco/co64) directly over cached CMAF .m4s segment bytes.
//
// It implements io.ReadSeeker and io.ReaderAt with exact Size() so net/http's
// http.ServeContent handles Content-Length and HTTP 206 Range requests with
// zero ffmpeg processes, zero extra /dev/shm copies, and zero NVR re-downloads.
type FaststartMP4Reader struct {
	header         []byte
	spans          []mdatSpan
	readAt         SegmentReadAtFunc
	totalSize      int64
	pos            int64
	actualStartSec float64
	durationSec    float64
}

// NewFaststartMP4Reader builds a full-clip non-fragmented +faststart MP4 reader
// over all indexed samples.
func NewFaststartMP4Reader(cfg InitConfig, samples []IndexedSample, readAt SegmentReadAtFunc) (*FaststartMP4Reader, error) {
	return NewFaststartMP4RangeReader(cfg, samples, 0, 0, readAt)
}

// NewFaststartMP4RangeReader builds a non-fragmented +faststart MP4 reader for
// the sub-range [startSec, endSec]. When startSec > 0, the start snaps cleanly
// to the nearest prior video sync sample (IDR/IRAP). When endSec <= 0, the
// range extends to the end of the clip.
func NewFaststartMP4RangeReader(cfg InitConfig, samples []IndexedSample, startSec, endSec float64, readAt SegmentReadAtFunc) (*FaststartMP4Reader, error) {
	if cfg.VideoFourCC != "avc1" && cfg.VideoFourCC != "hvc1" {
		return nil, errors.New("fmp4: faststart requires avc1 or hvc1 InitConfig")
	}
	if len(cfg.VideoConfigData) == 0 || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, errors.New("fmp4: faststart requires valid video dimensions and decoder config")
	}
	if readAt == nil {
		return nil, errors.New("fmp4: faststart requires non-nil SegmentReadAtFunc")
	}

	type timedSample struct {
		sample    IndexedSample
		startTick uint64
		endTick   uint64
	}

	var allVideo []timedSample
	var allAudio []timedSample
	var vCum, aCum uint64

	for _, s := range samples {
		if s.Size == 0 {
			continue
		}
		dur := uint64(s.DurTicks)
		if dur == 0 {
			if s.IsAudio {
				dur = uint64(aacFrameSamples)
			} else {
				dur = uint64(VideoTimescale / 25)
			}
		}
		if s.IsAudio {
			if cfg.HasAudio && cfg.AudioSampleRate > 0 && len(cfg.AudioASC) > 0 {
				allAudio = append(allAudio, timedSample{sample: s, startTick: aCum, endTick: aCum + dur})
				aCum += dur
			}
		} else {
			allVideo = append(allVideo, timedSample{sample: s, startTick: vCum, endTick: vCum + dur})
			vCum += dur
		}
	}

	if len(allVideo) == 0 {
		return nil, errors.New("fmp4: faststart requires at least one video sample")
	}

	// Slice video samples to [nearestPriorSync(startSec), endSec).
	vStartIdx := 0
	if startSec > 0 {
		targetTick := uint64(startSec * float64(VideoTimescale))
		snapIdx := -1
		for i, vs := range allVideo {
			if vs.startTick > targetTick {
				break
			}
			if vs.sample.IsSync {
				snapIdx = i
			}
		}
		if snapIdx >= 0 {
			vStartIdx = snapIdx
		}
	}

	vEndIdx := len(allVideo)
	if endSec > 0 {
		endTick := uint64(endSec * float64(VideoTimescale))
		if endTick <= allVideo[vStartIdx].startTick {
			// Ensure at least one frame when requested end is at/before snapped start.
			vEndIdx = vStartIdx + 1
		} else {
			vEndIdx = vStartIdx + 1
			for i := vStartIdx + 1; i < len(allVideo); i++ {
				if allVideo[i].startTick >= endTick {
					break
				}
				vEndIdx = i + 1
			}
		}
	}
	if vEndIdx > len(allVideo) {
		vEndIdx = len(allVideo)
	}

	selVideo := allVideo[vStartIdx:vEndIdx]
	actualStartSec := float64(selVideo[0].startTick) / float64(VideoTimescale)
	actualEndSec := float64(selVideo[len(selVideo)-1].endTick) / float64(VideoTimescale)

	var selAudio []timedSample
	if len(allAudio) > 0 {
		if startSec <= 0 && endSec <= 0 {
			selAudio = allAudio
		} else {
			sr := float64(cfg.AudioSampleRate)
			lo := actualStartSec - 0.02
			if lo < 0 {
				lo = 0
			}
			for _, as := range allAudio {
				tSec := float64(as.startTick) / sr
				if tSec < lo {
					continue
				}
				if tSec >= actualEndSec+0.02 {
					break
				}
				selAudio = append(selAudio, as)
			}
		}
	}

	effCfg := cfg
	if len(selAudio) == 0 {
		effCfg.HasAudio = false
	}

	// Group selected samples by SegIdx (preserving chronological order) so video
	// and audio samples for the same GOP stay interleaved in mdat and adjacent
	// samples from the same .m4s coalesce into a single mdatSpan.
	type segGroup struct {
		segIdx int
		video  []IndexedSample
		audio  []IndexedSample
	}
	groupPos := make(map[int]int)
	var groups []segGroup
	getGroup := func(segIdx int) *segGroup {
		if idx, ok := groupPos[segIdx]; ok {
			return &groups[idx]
		}
		groupPos[segIdx] = len(groups)
		groups = append(groups, segGroup{segIdx: segIdx})
		return &groups[len(groups)-1]
	}

	for _, vs := range selVideo {
		g := getGroup(vs.sample.SegIdx)
		g.video = append(g.video, vs.sample)
	}
	for _, as := range selAudio {
		g := getGroup(as.sample.SegIdx)
		g.audio = append(g.audio, as.sample)
	}
	sort.Slice(groups, func(i, j int) bool {
		return groups[i].segIdx < groups[j].segIdx
	})

	var vPlan, aPlan trackPlan
	var rawSpans []mdatSpan
	var mdatRelOff int64
	appendSampleSpan := func(s IndexedSample) {
		sz := int64(s.Size)
		if n := len(rawSpans); n > 0 {
			prev := &rawSpans[n-1]
			if prev.segIdx == s.SegIdx && prev.segOffset+prev.length == s.DataOffsetInSeg {
				prev.length += sz
				mdatRelOff += sz
				return
			}
		}
		rawSpans = append(rawSpans, mdatSpan{
			mp4Offset: mdatRelOff, // shifted by mdatDataStart once header is built
			segIdx:    s.SegIdx,
			segOffset: s.DataOffsetInSeg,
			length:    sz,
		})
		mdatRelOff += sz
	}

	for i := range groups {
		g := &groups[i]
		if len(g.video) > 0 {
			vPlan.chunks = append(vPlan.chunks, trackChunk{
				relOffset:   mdatRelOff,
				sampleCount: uint32(len(g.video)),
			})
			for _, s := range g.video {
				vPlan.samples = append(vPlan.samples, s)
				vPlan.totalTicks += uint64(s.DurTicks)
				appendSampleSpan(s)
			}
		}
		if len(g.audio) > 0 {
			aPlan.chunks = append(aPlan.chunks, trackChunk{
				relOffset:   mdatRelOff,
				sampleCount: uint32(len(g.audio)),
			})
			for _, s := range g.audio {
				aPlan.samples = append(aPlan.samples, s)
				aPlan.totalTicks += uint64(s.DurTicks)
				appendSampleSpan(s)
			}
		}
	}

	totalPayload := mdatRelOff
	if totalPayload <= 0 {
		return nil, errors.New("fmp4: faststart produced empty mdat payload")
	}

	// Build ftyp + moov + mdat header (auto-upgrading to co64 if any chunk offset > 4 GiB).
	use64 := totalPayload+8 > 0xFFFFFFFF
	header, err := buildFaststartHeader(effCfg, &vPlan, &aPlan, totalPayload, use64)
	if err != nil {
		return nil, err
	}
	if !use64 {
		maxOff := int64(len(header)) + totalPayload
		if maxOff > 0xFFFFFFFF {
			header, err = buildFaststartHeader(effCfg, &vPlan, &aPlan, totalPayload, true)
			if err != nil {
				return nil, err
			}
		}
	}

	mdatDataStart := int64(len(header))
	for i := range rawSpans {
		rawSpans[i].mp4Offset += mdatDataStart
	}

	durSec := float64(vPlan.totalTicks) / float64(VideoTimescale)
	return &FaststartMP4Reader{
		header:         header,
		spans:          rawSpans,
		readAt:         readAt,
		totalSize:      mdatDataStart + totalPayload,
		actualStartSec: actualStartSec,
		durationSec:    durSec,
	}, nil
}

// Size returns the exact total byte length of the synthesized MP4 file.
func (r *FaststartMP4Reader) Size() int64 { return r.totalSize }

// DurationSec returns the video track duration in seconds.
func (r *FaststartMP4Reader) DurationSec() float64 { return r.durationSec }

// ActualStartSec returns the actual snapped start offset within the source clip.
func (r *FaststartMP4Reader) ActualStartSec() float64 { return r.actualStartSec }

// Seek implements io.Seeker.
func (r *FaststartMP4Reader) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = r.pos + offset
	case io.SeekEnd:
		next = r.totalSize + offset
	default:
		return 0, errors.New("fmp4: invalid seek whence")
	}
	if next < 0 {
		return 0, errors.New("fmp4: negative seek position")
	}
	r.pos = next
	return next, nil
}

// Read implements io.Reader.
func (r *FaststartMP4Reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.pos >= r.totalSize {
		return 0, io.EOF
	}
	n, err := r.readSliceAt(p, r.pos)
	r.pos += int64(n)
	if n > 0 && err == io.EOF {
		return n, nil
	}
	return n, err
}

// ReadAt implements io.ReaderAt.
func (r *FaststartMP4Reader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("fmp4: negative ReadAt offset")
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= r.totalSize {
		return 0, io.EOF
	}
	total := 0
	for total < len(p) && off < r.totalSize {
		n, err := r.readSliceAt(p[total:], off)
		total += n
		off += int64(n)
		if err != nil {
			if errors.Is(err, io.EOF) && off >= r.totalSize {
				if total < len(p) {
					return total, io.EOF
				}
				return total, nil
			}
			return total, err
		}
		if n == 0 {
			return total, io.ErrUnexpectedEOF
		}
	}
	if total < len(p) {
		return total, io.EOF
	}
	return total, nil
}

func (r *FaststartMP4Reader) readSliceAt(p []byte, off int64) (int, error) {
	headerLen := int64(len(r.header))
	if off < headerLen {
		n := copy(p, r.header[off:])
		return n, nil
	}
	if off >= r.totalSize {
		return 0, io.EOF
	}

	// Binary search for the mdatSpan containing off.
	idx := sort.Search(len(r.spans), func(i int) bool {
		return r.spans[i].mp4Offset+r.spans[i].length > off
	})
	if idx >= len(r.spans) {
		return 0, io.EOF
	}
	sp := r.spans[idx]
	inSpan := off - sp.mp4Offset
	if inSpan < 0 || inSpan >= sp.length {
		return 0, io.ErrUnexpectedEOF
	}
	avail := sp.length - inSpan
	dst := p
	if int64(len(dst)) > avail {
		dst = dst[:avail]
	}

	n, err := r.readAt(sp.segIdx, dst, sp.segOffset+inSpan)
	if n > 0 {
		if err == io.EOF {
			return n, nil
		}
		return n, err
	}
	if err == io.EOF {
		return 0, io.ErrUnexpectedEOF
	}
	return 0, err
}

func buildFaststartHeader(cfg InitConfig, vPlan, aPlan *trackPlan, totalPayload int64, use64 bool) ([]byte, error) {
	videoDurMs := (vPlan.totalTicks * 1000) / uint64(VideoTimescale)
	if videoDurMs == 0 && vPlan.totalTicks > 0 {
		videoDurMs = 1
	}
	var audioDurMs uint64
	if cfg.HasAudio && len(aPlan.samples) > 0 && cfg.AudioSampleRate > 0 {
		audioDurMs = (aPlan.totalTicks * 1000) / uint64(cfg.AudioSampleRate)
		if audioDurMs == 0 && aPlan.totalTicks > 0 {
			audioDurMs = 1
		}
	}
	movieDurMs := videoDurMs
	if audioDurMs > movieDurMs {
		movieDurMs = audioDurMs
	}
	if movieDurMs == 0 {
		movieDurMs = 1
	}

	var w boxWriter
	est := 1024 + (len(vPlan.samples)+len(aPlan.samples))*4 + (len(vPlan.chunks)+len(aPlan.chunks))*16
	w.buf = make([]byte, 0, est)

	// 1. ftyp (standard non-fragmented progressive MP4)
	ftyp := w.start("ftyp")
	w.str("isom")
	w.u32(0x00000200)
	w.str("isom")
	w.str("iso2")
	w.str("mp41")
	w.end(ftyp)

	// 2. moov (NO mvex!)
	moov := w.start("moov")
	nextTrackID := uint32(2)
	if cfg.HasAudio && len(aPlan.samples) > 0 {
		nextTrackID = 3
	}
	writeMVHDDuration(&w, movieDurMs, nextTrackID)

	vOffPos := writeFaststartVideoTrak(&w, cfg, vPlan, videoDurMs, use64)
	aOffPos := -1
	if cfg.HasAudio && len(aPlan.samples) > 0 {
		aOffPos = writeFaststartAudioTrak(&w, cfg, aPlan, audioDurMs, use64)
	}
	w.end(moov)

	// 3. mdat header
	if totalPayload+8 <= 0xFFFFFFFF {
		w.u32(uint32(totalPayload + 8))
		w.str("mdat")
	} else {
		w.u32(1)
		w.str("mdat")
		w.u64(uint64(totalPayload + 16))
	}

	mdatDataStart := int64(len(w.buf))

	// Patch video chunk offsets (stco or co64).
	if err := patchChunkOffsets(w.buf, vOffPos, vPlan.chunks, mdatDataStart, use64); err != nil {
		return nil, err
	}
	// Patch audio chunk offsets (stco or co64).
	if aOffPos >= 0 {
		if err := patchChunkOffsets(w.buf, aOffPos, aPlan.chunks, mdatDataStart, use64); err != nil {
			return nil, err
		}
	}

	return w.buf, nil
}

func patchChunkOffsets(buf []byte, pos int, chunks []trackChunk, mdatDataStart int64, use64 bool) error {
	if pos < 0 {
		return errors.New("fmp4: missing chunk offset table position")
	}
	for i, c := range chunks {
		absOff := mdatDataStart + c.relOffset
		if use64 {
			p := pos + i*8
			binary.BigEndian.PutUint64(buf[p:p+8], uint64(absOff))
		} else {
			if absOff > 0xFFFFFFFF {
				return fmt.Errorf("fmp4: chunk offset %d overflows stco", absOff)
			}
			p := pos + i*4
			binary.BigEndian.PutUint32(buf[p:p+4], uint32(absOff))
		}
	}
	return nil
}

func writeMVHDDuration(w *boxWriter, durMs uint64, nextTrackID uint32) {
	if durMs > 0xFFFFFFFF {
		b := w.startFull("mvhd", 1, 0)
		w.u64(0)     // creation_time
		w.u64(0)     // modification_time
		w.u32(1000)  // timescale
		w.u64(durMs) // duration
		w.u32(0x00010000)
		w.u16(0x0100)
		w.zeros(10)
		for _, v := range unityMatrix {
			w.u32(v)
		}
		w.zeros(24)
		w.u32(nextTrackID)
		w.end(b)
		return
	}
	b := w.startFull("mvhd", 0, 0)
	w.u32(0)             // creation_time
	w.u32(0)             // modification_time
	w.u32(1000)          // timescale
	w.u32(uint32(durMs)) // duration
	w.u32(0x00010000)
	w.u16(0x0100)
	w.zeros(10)
	for _, v := range unityMatrix {
		w.u32(v)
	}
	w.zeros(24)
	w.u32(nextTrackID)
	w.end(b)
}

func writeTKHD(w *boxWriter, trackID uint32, durMs uint64, volume uint16, altGroup uint16, width, height int) {
	if durMs > 0xFFFFFFFF {
		tkhd := w.startFull("tkhd", 1, 0x000003)
		w.u64(0)
		w.u64(0)
		w.u32(trackID)
		w.u32(0)
		w.u64(durMs)
		w.zeros(8)
		w.u16(0)
		w.u16(altGroup)
		w.u16(volume)
		w.u16(0)
		for _, v := range unityMatrix {
			w.u32(v)
		}
		w.u32(uint32(width) << 16)
		w.u32(uint32(height) << 16)
		w.end(tkhd)
		return
	}
	tkhd := w.startFull("tkhd", 0, 0x000003)
	w.u32(0)
	w.u32(0)
	w.u32(trackID)
	w.u32(0)
	w.u32(uint32(durMs))
	w.zeros(8)
	w.u16(0)
	w.u16(altGroup)
	w.u16(volume)
	w.u16(0)
	for _, v := range unityMatrix {
		w.u32(v)
	}
	w.u32(uint32(width) << 16)
	w.u32(uint32(height) << 16)
	w.end(tkhd)
}

func writeMDHD(w *boxWriter, timescale uint32, duration uint64) {
	if duration > 0xFFFFFFFF {
		mdhd := w.startFull("mdhd", 1, 0)
		w.u64(0)
		w.u64(0)
		w.u32(timescale)
		w.u64(duration)
		w.u16(0x55C4) // "und"
		w.u16(0)
		w.end(mdhd)
		return
	}
	mdhd := w.startFull("mdhd", 0, 0)
	w.u32(0)
	w.u32(0)
	w.u32(timescale)
	w.u32(uint32(duration))
	w.u16(0x55C4) // "und"
	w.u16(0)
	w.end(mdhd)
}

func writeFaststartVideoTrak(w *boxWriter, cfg InitConfig, plan *trackPlan, durMs uint64, use64 bool) int {
	trak := w.start("trak")
	writeTKHD(w, VideoTrackID, durMs, 0, 0, cfg.Width, cfg.Height)

	mdia := w.start("mdia")
	writeMDHD(w, VideoTimescale, plan.totalTicks)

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
	w.u32(1)
	writeVideoSampleEntry(w, cfg)
	w.end(stsd)

	writeSTTS(w, plan.samples)
	writeSTSS(w, plan.samples)
	writeSTSC(w, plan.chunks)
	writeSTSZ(w, plan.samples)
	offPos := writeChunkOffsetTable(w, len(plan.chunks), use64)

	w.end(stbl)
	w.end(minf)
	w.end(mdia)
	w.end(trak)
	return offPos
}

func writeFaststartAudioTrak(w *boxWriter, cfg InitConfig, plan *trackPlan, durMs uint64, use64 bool) int {
	trak := w.start("trak")
	writeTKHD(w, AudioTrackID, durMs, 0x0100, 1, 0, 0)

	mdia := w.start("mdia")
	writeMDHD(w, uint32(cfg.AudioSampleRate), plan.totalTicks)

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
	w.u32(1)
	writeAudioSampleEntry(w, cfg)
	w.end(stsd)

	writeSTTS(w, plan.samples)
	writeSTSC(w, plan.chunks)
	writeSTSZ(w, plan.samples)
	offPos := writeChunkOffsetTable(w, len(plan.chunks), use64)

	w.end(stbl)
	w.end(minf)
	w.end(mdia)
	w.end(trak)
	return offPos
}

func writeSTTS(w *boxWriter, samples []IndexedSample) {
	type rle struct {
		count uint32
		delta uint32
	}
	var entries []rle
	for _, s := range samples {
		d := s.DurTicks
		if len(entries) > 0 && entries[len(entries)-1].delta == d {
			entries[len(entries)-1].count++
		} else {
			entries = append(entries, rle{count: 1, delta: d})
		}
	}
	stts := w.startFull("stts", 0, 0)
	w.u32(uint32(len(entries)))
	for _, e := range entries {
		w.u32(e.count)
		w.u32(e.delta)
	}
	w.end(stts)
}

func writeSTSS(w *boxWriter, samples []IndexedSample) {
	var syncs []uint32
	for i, s := range samples {
		if s.IsSync {
			syncs = append(syncs, uint32(i+1)) // 1-based sample number
		}
	}
	if len(syncs) == 0 {
		return
	}
	stss := w.startFull("stss", 0, 0)
	w.u32(uint32(len(syncs)))
	for _, idx := range syncs {
		w.u32(idx)
	}
	w.end(stss)
}

func writeSTSC(w *boxWriter, chunks []trackChunk) {
	type stscEntry struct {
		firstChunk      uint32
		samplesPerChunk uint32
	}
	var entries []stscEntry
	for i, c := range chunks {
		if len(entries) == 0 || entries[len(entries)-1].samplesPerChunk != c.sampleCount {
			entries = append(entries, stscEntry{
				firstChunk:      uint32(i + 1), // 1-based chunk index
				samplesPerChunk: c.sampleCount,
			})
		}
	}
	stsc := w.startFull("stsc", 0, 0)
	w.u32(uint32(len(entries)))
	for _, e := range entries {
		w.u32(e.firstChunk)
		w.u32(e.samplesPerChunk)
		w.u32(1) // sample_description_index
	}
	w.end(stsc)
}

func writeSTSZ(w *boxWriter, samples []IndexedSample) {
	stsz := w.startFull("stsz", 0, 0)
	w.u32(0) // sample_size = 0 (variable)
	w.u32(uint32(len(samples)))
	for _, s := range samples {
		w.u32(s.Size)
	}
	w.end(stsz)
}

func writeChunkOffsetTable(w *boxWriter, count int, use64 bool) int {
	if use64 {
		co64 := w.startFull("co64", 0, 0)
		w.u32(uint32(count))
		pos := len(w.buf)
		w.zeros(count * 8)
		w.end(co64)
		return pos
	}
	stco := w.startFull("stco", 0, 0)
	w.u32(uint32(count))
	pos := len(w.buf)
	w.zeros(count * 4)
	w.end(stco)
	return pos
}
