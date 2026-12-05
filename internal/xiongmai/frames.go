package xiongmai

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// ChunkStreamTransport is optionally implemented by Xiongmai transports
// (CGITransport and SofiaTCPTransport) that can stream raw XMHead playback
// chunks directly to a caller callback without an intermediate Annex-B buffer.
type ChunkStreamTransport interface {
	StreamRecordFileChunks(ctx context.Context, channel int, file RecordFile, start, end time.Time, onChunk func([]byte) error) error
}

type xmBufferedFrame struct {
	isKey   bool
	payload []byte
}

// XMFrameDemuxer incrementally parses Xiongmai XMHead media streams
// (00 00 01 FC/FE I-frames, 00 00 01 FB/FD P-frames, skipping 00 00 01 FA/F9
// audio/info packets) across arbitrary WebSocket / Sofia TCP chunk boundaries
// and emits normalized dahua.MediaFrame units with exact wall-clock-interpolated
// monotonic TimestampMs.
type XMFrameDemuxer struct {
	start time.Time
	end   time.Time
	loc   *time.Location

	buf []byte

	inFrame      bool
	inFrameIsKey bool
	inFrameTS    time.Time
	inFrameRem   int
	inFrameBuf   []byte
	skipRem      int

	startedWriting bool
	curGOP         []xmBufferedFrame
	curGOPTime     time.Time
	preGOP         []xmBufferedFrame
	preGOPTime     time.Time
	preGOPBytes    int

	codec          dahua.CodecType
	headerFPS      int
	lastFrameDurMs float64
	nextBaseMs     int64
	emittedFrames  int
}

// NewXMFrameDemuxer constructs a stateful XMHead -> dahua.MediaFrame demuxer
// trimmed to [start, end]. Zero start/end disables window trimming.
func NewXMFrameDemuxer(start, end time.Time) *XMFrameDemuxer {
	loc := time.Local
	if !start.IsZero() {
		loc = start.Location()
	} else if !end.IsZero() {
		loc = end.Location()
	}
	return &XMFrameDemuxer{
		start:          start,
		end:            end,
		loc:            loc,
		startedWriting: start.IsZero(),
	}
}

// EmittedFrames returns the total number of video frames emitted so far.
func (d *XMFrameDemuxer) EmittedFrames() int { return d.emittedFrames }

// BoundaryReset clears partial packet framing state between back-to-back
// RecordFile downloads while preserving continuous timeline & GOP state.
func (d *XMFrameDemuxer) BoundaryReset() {
	d.buf = d.buf[:0]
	d.inFrame = false
	d.inFrameRem = 0
	d.inFrameBuf = nil
	d.skipRem = 0
}

// Feed consumes the next raw XMHead media chunk and returns any completed GOP
// frames ready for downstream CMAF/fMP4 muxing. Returns ErrXMStopTimeReached
// (along with any final flushed in-window frames) once an I-frame past end is seen.
func (d *XMFrameDemuxer) Feed(chunk []byte) ([]dahua.MediaFrame, error) {
	if len(chunk) == 0 {
		return nil, nil
	}
	var out []dahua.MediaFrame
	pos := 0

	consumeInFlight := func(src []byte, p int) (int, error) {
		for p < len(src) && (d.inFrameRem > 0 || d.skipRem > 0) {
			if d.inFrameRem > 0 {
				take := d.inFrameRem
				if take > len(src)-p {
					take = len(src) - p
				}
				d.inFrameBuf = append(d.inFrameBuf, src[p:p+take]...)
				p += take
				d.inFrameRem -= take
				if d.inFrameRem == 0 {
					frames, err := d.onVideoFrame(d.inFrameIsKey, d.inFrameTS, d.inFrameBuf)
					d.inFrame = false
					d.inFrameBuf = nil
					if len(frames) > 0 {
						out = append(out, frames...)
					}
					if err != nil {
						return p, err
					}
				}
			}
			if p < len(src) && d.skipRem > 0 {
				take := d.skipRem
				if take > len(src)-p {
					take = len(src) - p
				}
				p += take
				d.skipRem -= take
			}
		}
		return p, nil
	}

	var err error
	pos, err = consumeInFlight(chunk, pos)
	if err != nil {
		return out, err
	}
	if pos >= len(chunk) {
		return out, nil
	}

	d.buf = append(d.buf, chunk[pos:]...)
	data := d.buf
	cur := 0

	for cur < len(data) {
		if d.inFrameRem > 0 || d.skipRem > 0 {
			var cerr error
			cur, cerr = consumeInFlight(data, cur)
			if cerr != nil {
				d.compactBuf(cur)
				return out, cerr
			}
			continue
		}

		if len(data)-cur < 8 {
			break
		}
		if !(data[cur] == 0x00 && data[cur+1] == 0x00 && data[cur+2] == 0x01 && data[cur+3] >= 0xF9 && data[cur+3] <= 0xFE) {
			idx := findXMFrameMarker(data[cur+1:])
			if idx < 0 {
				keepTail := 3
				if len(data)-cur < keepTail {
					keepTail = len(data) - cur
				}
				cur = len(data) - keepTail
				break
			}
			cur += 1 + idx
			continue
		}

		marker := data[cur+3]
		switch marker {
		case 0xFC, 0xFE: // 16-byte I-frame header
			if len(data)-cur < 16 {
				goto done
			}
			fps := int(data[cur+5])
			if fps >= 1 && fps <= 65 {
				d.headerFPS = fps
			}
			ts := DecodeXMTimestamp(binary.LittleEndian.Uint32(data[cur+8:cur+12]), d.loc)
			frameLen := int(binary.LittleEndian.Uint32(data[cur+12 : cur+16]))
			if frameLen <= 0 || frameLen > maxSofiaPayloadBytes {
				cur += 4
				continue
			}
			cur += 16
			d.inFrame = true
			d.inFrameIsKey = true
			d.inFrameTS = ts
			d.inFrameRem = frameLen
			d.inFrameBuf = make([]byte, 0, frameLen)

		case 0xFB: // 16-byte extended P-frame header
			if len(data)-cur < 16 {
				goto done
			}
			frameLen := int(binary.LittleEndian.Uint32(data[cur+12 : cur+16]))
			if frameLen <= 0 || frameLen > maxSofiaPayloadBytes {
				cur += 4
				continue
			}
			cur += 16
			d.inFrame = true
			d.inFrameIsKey = false
			d.inFrameTS = time.Time{}
			d.inFrameRem = frameLen
			d.inFrameBuf = make([]byte, 0, frameLen)

		case 0xFD: // 8-byte P-frame header
			frameLen := int(binary.LittleEndian.Uint32(data[cur+4 : cur+8]))
			if frameLen <= 0 || frameLen > maxSofiaPayloadBytes {
				cur += 4
				continue
			}
			cur += 8
			d.inFrame = true
			d.inFrameIsKey = false
			d.inFrameTS = time.Time{}
			d.inFrameRem = frameLen
			d.inFrameBuf = make([]byte, 0, frameLen)

		case 0xFA, 0xF9: // 8-byte Audio / Info header (G.711/PCM/info -> skip)
			frameLen := int(binary.LittleEndian.Uint16(data[cur+6 : cur+8]))
			cur += 8
			d.skipRem = frameLen

		default:
			cur += 4
		}
	}

done:
	d.compactBuf(cur)
	return out, nil
}

// Finish flushes any buffered GOP at end-of-stream.
func (d *XMFrameDemuxer) Finish() []dahua.MediaFrame {
	if !d.startedWriting && len(d.preGOP) > 0 {
		d.startedWriting = true
		frames := d.flushGOP(d.preGOP, d.preGOPTime, time.Time{})
		d.preGOP = nil
		d.preGOPBytes = 0
		return frames
	}
	if len(d.curGOP) > 0 {
		frames := d.flushGOP(d.curGOP, d.curGOPTime, time.Time{})
		d.curGOP = nil
		return frames
	}
	return nil
}

func (d *XMFrameDemuxer) compactBuf(cur int) {
	if cur <= 0 {
		return
	}
	if cur >= len(d.buf) {
		if cap(d.buf) > 1<<20 {
			d.buf = nil
		} else {
			d.buf = d.buf[:0]
		}
		return
	}
	n := copy(d.buf, d.buf[cur:])
	d.buf = d.buf[:n]
}

func (d *XMFrameDemuxer) onVideoFrame(isKey bool, ts time.Time, payload []byte) ([]dahua.MediaFrame, error) {
	if len(payload) == 0 {
		return nil, nil
	}
	const (
		maxGOPFrames   = 600
		maxPreGOPBytes = 4 << 20
	)
	if isKey {
		// End-of-window stop on keyframe boundary.
		if !d.end.IsZero() && !ts.IsZero() && ts.After(d.end) {
			var out []dahua.MediaFrame
			if !d.startedWriting && len(d.preGOP) > 0 {
				d.startedWriting = true
				out = d.flushGOP(d.preGOP, d.preGOPTime, ts)
				d.preGOP = nil
				d.preGOPBytes = 0
			} else if len(d.curGOP) > 0 {
				out = d.flushGOP(d.curGOP, d.curGOPTime, ts)
				d.curGOP = nil
			}
			d.buf = d.buf[:0]
			return out, ErrXMStopTimeReached
		}

		if !d.startedWriting {
			if d.start.IsZero() || ts.IsZero() || !ts.Before(d.start) {
				var out []dahua.MediaFrame
				if !ts.IsZero() && len(d.preGOP) > 0 && ts.After(d.start) && d.start.Sub(d.preGOPTime) <= 12*time.Second {
					out = d.flushGOP(d.preGOP, d.preGOPTime, ts)
				}
				d.preGOP = nil
				d.preGOPBytes = 0
				d.startedWriting = true
				d.curGOP = []xmBufferedFrame{{isKey: true, payload: payload}}
				d.curGOPTime = ts
				return out, nil
			}
			// Before requested window: keep latest pre-start GOP only.
			d.preGOP = []xmBufferedFrame{{isKey: true, payload: payload}}
			d.preGOPTime = ts
			d.preGOPBytes = len(payload)
			return nil, nil
		}

		// Already writing: flush previous GOP using this keyframe's exact wall-clock timestamp.
		out := d.flushGOP(d.curGOP, d.curGOPTime, ts)
		d.curGOP = []xmBufferedFrame{{isKey: true, payload: payload}}
		d.curGOPTime = ts
		return out, nil
	}

	// Non-keyframe (P-frame).
	if d.startedWriting {
		if len(d.curGOP) > 0 {
			if len(d.curGOP) >= maxGOPFrames {
				out := d.flushGOP(d.curGOP, d.curGOPTime, time.Time{})
				d.curGOP = []xmBufferedFrame{{isKey: false, payload: payload}}
				d.curGOPTime = time.Time{}
				return out, nil
			}
			d.curGOP = append(d.curGOP, xmBufferedFrame{isKey: false, payload: payload})
		}
		return nil, nil
	}
	if len(d.preGOP) > 0 && len(d.preGOP) < maxGOPFrames && d.preGOPBytes+len(payload) <= maxPreGOPBytes {
		d.preGOP = append(d.preGOP, xmBufferedFrame{isKey: false, payload: payload})
		d.preGOPBytes += len(payload)
	}
	return nil, nil
}

func (d *XMFrameDemuxer) flushGOP(gop []xmBufferedFrame, gopStart, nextTime time.Time) []dahua.MediaFrame {
	n := len(gop)
	if n == 0 {
		return nil
	}
	if d.codec == dahua.CodecUnknown {
		for _, f := range gop {
			if c := detectXMAnnexBCodecType(f.payload); c != dahua.CodecUnknown {
				d.codec = c
				break
			}
		}
		if d.codec == dahua.CodecUnknown {
			d.codec = dahua.CodecH265
		}
	}

	var gopDurMs int64
	if !gopStart.IsZero() && !nextTime.IsZero() && nextTime.After(gopStart) {
		wallMs := nextTime.Sub(gopStart).Milliseconds()
		if wallMs >= int64(n)*8 && wallMs <= int64(n)*1000 && wallMs <= 15000 {
			gopDurMs = wallMs
			d.lastFrameDurMs = float64(wallMs) / float64(n)
		}
	}
	if gopDurMs <= 0 {
		frameDur := d.lastFrameDurMs
		if frameDur <= 0 {
			if d.headerFPS >= 1 && d.headerFPS <= 65 {
				frameDur = 1000.0 / float64(d.headerFPS)
			} else {
				frameDur = 40.0
			}
		}
		gopDurMs = int64(math.Round(frameDur * float64(n)))
		if gopDurMs < int64(n) {
			gopDurMs = int64(n)
		}
	}

	fps := int(math.Round(float64(n) * 1000.0 / float64(gopDurMs)))
	if fps < 1 {
		fps = 1
	}
	if fps > 120 {
		fps = 120
	}

	out := make([]dahua.MediaFrame, 0, n)
	var prevTS int64
	for i, f := range gop {
		tsMs := d.nextBaseMs + (int64(i)*gopDurMs)/int64(n)
		if i > 0 && tsMs <= prevTS {
			tsMs = prevTS + 1
		}
		prevTS = tsMs
		out = append(out, dahua.MediaFrame{
			Kind:        dahua.FrameVideo,
			Codec:       d.codec,
			IsKeyframe:  f.isKey,
			TimestampMs: tsMs,
			FPS:         fps,
			Payload:     f.payload,
		})
	}
	d.nextBaseMs += gopDurMs
	d.emittedFrames += len(out)
	return out
}

func detectXMAnnexBCodecType(annexB []byte) dahua.CodecType {
	if vps, sps, pps := dahua.ExtractH265Params(annexB); vps != nil && sps != nil && pps != nil {
		return dahua.CodecH265
	}
	if sps, pps := dahua.ExtractH264Params(annexB); sps != nil && pps != nil {
		return dahua.CodecH264
	}
	for _, nalu := range dahua.SplitAnnexBNALUs(annexB) {
		if len(nalu) < 2 {
			continue
		}
		h265Type := (nalu[0] >> 1) & 0x3F
		if h265Type == 32 || h265Type == 33 || h265Type == 34 {
			return dahua.CodecH265
		}
		h264Type := nalu[0] & 0x1F
		if h264Type == 7 || h264Type == 8 || h264Type == 5 {
			return dahua.CodecH264
		}
		if h265Type == 19 || h265Type == 20 {
			return dahua.CodecH265
		}
	}
	return dahua.CodecUnknown
}

// StreamFrames queries overlapping recordings for [start, end] on 0-based channel
// and streams demuxed Annex-B video MediaFrames directly to emit in pure Go
// (zero ffmpeg, zero temp disk files, continuous monotonic timestamps across
// multi-file ranges).
func (c *Client) StreamFrames(ctx context.Context, channel int, start, end time.Time, emit func(dahua.MediaFrame) error) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	cs, ok := tr.(ChunkStreamTransport)
	if !ok {
		return fmt.Errorf("xiongmai: transport %s does not support streaming frame playback", tr.Name())
	}
	files, err := c.QueryRecordFiles(ctx, channel, start, end)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return ErrNoRecordings
	}

	demux := NewXMFrameDemuxer(start, end)
	stopReached := false

	for _, f := range files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		demux.BoundaryReset()
		err := cs.StreamRecordFileChunks(ctx, channel, f, start, end, func(chunk []byte) error {
			frames, ferr := demux.Feed(chunk)
			for _, mf := range frames {
				if eerr := emit(mf); eerr != nil {
					return eerr
				}
			}
			if errors.Is(ferr, ErrXMStopTimeReached) {
				stopReached = true
				return ErrXMStopTimeReached
			}
			return ferr
		})
		if err != nil {
			if errors.Is(err, ErrXMStopTimeReached) {
				stopReached = true
				break
			}
			if demux.EmittedFrames() > 0 && ctx.Err() == nil {
				// Partial multi-file read after emitting valid GOPs -> flush and finish cleanly.
				break
			}
			return err
		}
		if stopReached {
			break
		}
	}

	for _, mf := range demux.Finish() {
		if err := emit(mf); err != nil {
			return err
		}
	}
	if demux.EmittedFrames() == 0 {
		return fmt.Errorf("xiongmai: playback stream returned 0 decodable video frames")
	}
	return nil
}
