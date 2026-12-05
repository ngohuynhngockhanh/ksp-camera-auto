package hik8000

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
)

// FrameReader is the minimal source interface consumed by WriteFMP4
// (implemented by *PlaybackSession and *RealPlaySession).
type FrameReader interface {
	ReadFrame(ctx context.Context) (dahua.MediaFrame, error)
}

const (
	fmp4ProbeVideoFrames = 12  // frames buffered after the first keyframe to learn fps/audio
	fmp4MaxLeadFrames    = 600 // give up when no decodable keyframe shows up
	fmp4MaxFrameDeltaMs  = 1000
)

// WriteFMP4 remuxes frames from src into a browser-playable fragmented MP4
// (ftyp+moov init segment, then one moof+mdat per frame) written to w: hvc1
// (H.265) or avc1 (H.264) video plus optional mp4a (AAC) audio. Output starts
// at the first keyframe carrying parameter sets; frames before it are dropped.
// It returns nil once src reports io.EOF and every buffered frame has been
// flushed. Pure Go, zero transcoding.
func WriteFMP4(ctx context.Context, w io.Writer, src FrameReader) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fw := &fmp4FrameWriter{w: w, mux: fmp4.NewMuxer()}
	return fw.run(ctx, src)
}

type fmp4FrameWriter struct {
	w   io.Writer
	mux *fmp4.Muxer

	started    bool
	baseMs     int64
	hasAudio   bool
	videoCodec dahua.CodecType
	prevVideo  *dahua.MediaFrame
	lastDurMs  int64
	written    int
	// audio frames held until the first video sample anchors the timeline
	audioHold []dahua.MediaFrame
}

func (fw *fmp4FrameWriter) run(ctx context.Context, src FrameReader) error {
	var buffered []dahua.MediaFrame
	lead := 0
	srcEOF := false

	// Phase 1: find the first decodable keyframe and buffer a short probe window.
	for !fw.started {
		f, err := src.ReadFrame(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) {
				srcEOF = true
				if len(buffered) == 0 {
					return errors.New("hik8000: fmp4: no decodable video keyframe in recording")
				}
				break
			}
			return err
		}
		if len(buffered) == 0 {
			if f.Kind != dahua.FrameVideo || !f.IsKeyframe || !hasParamSets(f) {
				lead++
				if lead > fmp4MaxLeadFrames {
					return errors.New("hik8000: fmp4: no decodable video keyframe within lead-in window")
				}
				continue
			}
		}
		buffered = append(buffered, f)
		if countVideo(buffered) >= fmp4ProbeVideoFrames && hasAudioFrame(buffered) {
			break
		}
		if countVideo(buffered) >= fmp4ProbeVideoFrames*3 {
			break // audio-less recording
		}
	}

	if err := fw.configure(buffered); err != nil {
		return err
	}
	for i := range buffered {
		if err := fw.push(buffered[i]); err != nil {
			return err
		}
	}
	if srcEOF {
		return fw.finish()
	}

	// Phase 2: stream the rest.
	for {
		f, err := src.ReadFrame(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return fw.finish()
			}
			return err
		}
		if err := fw.push(f); err != nil {
			return err
		}
	}
}

func hasParamSets(f dahua.MediaFrame) bool {
	switch f.Codec {
	case dahua.CodecH265:
		vps, sps, pps := dahua.ExtractH265Params(f.Payload)
		return vps != nil && sps != nil && pps != nil
	case dahua.CodecH264:
		sps, pps := dahua.ExtractH264Params(f.Payload)
		return sps != nil && pps != nil
	default:
		return false
	}
}

func countVideo(fs []dahua.MediaFrame) int {
	n := 0
	for _, f := range fs {
		if f.Kind == dahua.FrameVideo {
			n++
		}
	}
	return n
}

func hasAudioFrame(fs []dahua.MediaFrame) bool {
	for _, f := range fs {
		if f.Kind == dahua.FrameAudio {
			return true
		}
	}
	return false
}

// estimateFPS returns the median-delta frame rate of the buffered video frames.
func estimateFPS(fs []dahua.MediaFrame) int {
	var ts []int64
	for _, f := range fs {
		if f.Kind == dahua.FrameVideo {
			ts = append(ts, f.TimestampMs)
		}
	}
	var deltas []int64
	for i := 1; i < len(ts); i++ {
		if d := ts[i] - ts[i-1]; d > 0 && d <= fmp4MaxFrameDeltaMs {
			deltas = append(deltas, d)
		}
	}
	if len(deltas) == 0 {
		return 25
	}
	sort.Slice(deltas, func(i, j int) bool { return deltas[i] < deltas[j] })
	med := deltas[len(deltas)/2]
	fps := int((1000 + med/2) / med)
	if fps < 1 {
		fps = 1
	}
	if fps > 120 {
		fps = 120
	}
	return fps
}

func (fw *fmp4FrameWriter) configure(buffered []dahua.MediaFrame) error {
	key := buffered[0]
	fps := estimateFPS(buffered)
	fw.videoCodec = key.Codec
	switch key.Codec {
	case dahua.CodecH265:
		vps, sps, pps := dahua.ExtractH265Params(key.Payload)
		if err := fw.mux.ConfigureVideoH265(vps, sps, pps, fps); err != nil {
			return fmt.Errorf("hik8000: fmp4: configure hvc1: %w", err)
		}
	case dahua.CodecH264:
		sps, pps := dahua.ExtractH264Params(key.Payload)
		if err := fw.mux.ConfigureVideoH264(sps, pps, fps); err != nil {
			return fmt.Errorf("hik8000: fmp4: configure avc1: %w", err)
		}
	default:
		return fmt.Errorf("hik8000: fmp4: unsupported video codec %v", key.Codec)
	}
	for _, f := range buffered {
		if f.Kind != dahua.FrameAudio || f.Codec != dahua.CodecAAC {
			continue
		}
		sr, ch := f.SampleRate, f.Channels
		if _, info, ok := fmp4.StripADTS(f.Payload); ok {
			if info.SampleRate > 0 {
				sr = info.SampleRate
			}
			if info.Channels > 0 {
				ch = info.Channels
			}
		}
		if sr <= 0 {
			continue
		}
		if err := fw.mux.ConfigureAudioAAC(fmp4.AudioConfig{SampleRate: sr, Channels: ch}); err == nil {
			fw.hasAudio = true
		}
		break
	}
	init, err := fw.mux.InitSegment()
	if err != nil {
		return fmt.Errorf("hik8000: fmp4: init segment: %w", err)
	}
	if _, err := fw.w.Write(init); err != nil {
		return err
	}
	fw.started = true
	fw.baseMs = key.TimestampMs
	return nil
}

func (fw *fmp4FrameWriter) push(f dahua.MediaFrame) error {
	switch f.Kind {
	case dahua.FrameVideo:
		if f.Codec != fw.videoCodec || len(f.Payload) == 0 {
			return nil
		}
		if fw.prevVideo != nil {
			dur := f.TimestampMs - fw.prevVideo.TimestampMs
			if dur <= 0 || dur > fmp4MaxFrameDeltaMs {
				dur = fw.lastDurMs
			}
			if err := fw.writeVideo(*fw.prevVideo, dur); err != nil {
				return err
			}
			if dur > 0 {
				fw.lastDurMs = dur
			}
		}
		cp := f
		fw.prevVideo = &cp
	case dahua.FrameAudio:
		if !fw.hasAudio || f.Codec != dahua.CodecAAC || f.TimestampMs < fw.baseMs {
			return nil
		}
		if fw.written == 0 {
			if len(fw.audioHold) < 256 {
				fw.audioHold = append(fw.audioHold, f)
			}
			return nil
		}
		return fw.writeAudio(f)
	}
	return nil
}

func (fw *fmp4FrameWriter) writeVideo(f dahua.MediaFrame, durMs int64) error {
	chunk, _, _, err := fw.mux.VideoSegment(f.Payload, f.TimestampMs, durMs, f.IsKeyframe)
	if err != nil {
		// Parameter-set-only or empty access units carry no sample; skip them.
		return nil
	}
	if _, err := fw.w.Write(chunk); err != nil {
		return err
	}
	fw.written++
	if fw.written == 1 && len(fw.audioHold) > 0 {
		hold := fw.audioHold
		fw.audioHold = nil
		for _, a := range hold {
			if err := fw.writeAudio(a); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeAudio muxes each ADTS frame inside the PES payload as its own sample.
func (fw *fmp4FrameWriter) writeAudio(f dahua.MediaFrame) error {
	sr := int64(fw.mux.TrackInfo().SampleRate)
	if sr <= 0 {
		return nil
	}
	frames := splitADTSFrames(f.Payload)
	for i, a := range frames {
		ts := f.TimestampMs + int64(i)*1024*1000/sr
		chunk, _, err := fw.mux.AudioSegment(a, ts)
		if err != nil {
			continue
		}
		if _, err := fw.w.Write(chunk); err != nil {
			return err
		}
	}
	return nil
}

func (fw *fmp4FrameWriter) finish() error {
	if fw.prevVideo != nil {
		if err := fw.writeVideo(*fw.prevVideo, fw.lastDurMs); err != nil {
			return err
		}
		fw.prevVideo = nil
	}
	if fw.written == 0 {
		return errors.New("hik8000: fmp4: recording produced no video samples")
	}
	return nil
}

// splitADTSFrames splits a payload holding one or more concatenated ADTS
// frames; non-ADTS payloads are returned unchanged as a single frame.
func splitADTSFrames(p []byte) [][]byte {
	if !looksLikeADTS(p) {
		return [][]byte{p}
	}
	var out [][]byte
	for len(p) >= 7 && looksLikeADTS(p) {
		n := int(p[3]&0x03)<<11 | int(p[4])<<3 | int(p[5]>>5)
		if n < 7 || n > len(p) {
			break
		}
		out = append(out, p[:n])
		p = p[n:]
	}
	if len(out) == 0 {
		return [][]byte{p}
	}
	return out
}
