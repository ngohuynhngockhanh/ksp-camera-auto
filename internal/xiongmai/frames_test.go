package xiongmai

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

func makeTestXMIFrame(tm time.Time, fps byte, nal []byte) []byte {
	hdr := make([]byte, 16)
	copy(hdr[:4], []byte{0x00, 0x00, 0x01, 0xFC})
	hdr[4] = 0x02
	hdr[5] = fps
	binary.LittleEndian.PutUint32(hdr[8:12], EncodeXMTimestamp(tm))
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(len(nal)))
	return append(hdr, nal...)
}

func makeTestXMPFrame(nal []byte) []byte {
	hdr := make([]byte, 8)
	copy(hdr[:4], []byte{0x00, 0x00, 0x01, 0xFD})
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(len(nal)))
	return append(hdr, nal...)
}

func makeTestXMAudio(aud []byte) []byte {
	hdr := make([]byte, 8)
	copy(hdr[:4], []byte{0x00, 0x00, 0x01, 0xFA})
	binary.LittleEndian.PutUint16(hdr[6:8], uint16(len(aud)))
	return append(hdr, aud...)
}

func TestXMFrameDemuxerWallClockFPSAndWindowTrim(t *testing.T) {
	loc := time.Local
	tPre := time.Date(2026, 12, 5, 11, 29, 58, 0, loc)
	tIn := time.Date(2026, 12, 5, 11, 30, 2, 0, loc)
	tPost := time.Date(2026, 12, 5, 11, 30, 7, 0, loc)

	// Valid H.265 keyframe containing VPS (32), SPS (33), PPS (34), IDR_N_LP (20 -> 0x28 which collides with H.264 PPS&0x1F==8).
	h265Key := []byte{
		0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0xC1, 0x73,
		0x00, 0x00, 0x00, 0x01, 0x28, 0x01, 0xAF, 0x08,
	}
	h265P := []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0xCC, 0xDD}

	// Simulate 6fps camera claiming 25fps in header byte [5]:
	// GOP 0 (pre-roll): 24 frames over 4s [11:29:58..11:30:02]
	// GOP 1 (in-window): 30 frames over 5s [11:30:02..11:30:07]
	// GOP 2 (past end): triggers ErrXMStopTimeReached!
	var wire bytes.Buffer
	wire.Write(makeTestXMIFrame(tPre, 25, h265Key))
	for range 23 {
		wire.Write(makeTestXMPFrame(h265P))
	}
	wire.Write(makeTestXMAudio([]byte{1, 2, 3, 4, 5, 6}))
	wire.Write(makeTestXMIFrame(tIn, 25, h265Key))
	for range 29 {
		wire.Write(makeTestXMPFrame(h265P))
	}
	wire.Write(makeTestXMIFrame(tPost, 25, h265Key))

	reqStart := time.Date(2026, 12, 5, 11, 30, 0, 0, loc)
	reqEnd := time.Date(2026, 12, 5, 11, 30, 6, 0, loc)

	d := NewXMFrameDemuxer(reqStart, reqEnd)
	raw := wire.Bytes()
	var got []dahua.MediaFrame
	stoppedEarly := false
	for off := 0; off < len(raw); off += 13 {
		endOff := off + 13
		if endOff > len(raw) {
			endOff = len(raw)
		}
		frames, err := d.Feed(raw[off:endOff])
		got = append(got, frames...)
		if errors.Is(err, ErrXMStopTimeReached) {
			stoppedEarly = true
			break
		}
		if err != nil {
			t.Fatalf("Feed err: %v", err)
		}
	}
	if !stoppedEarly {
		t.Fatal("expected ErrXMStopTimeReached on post-end keyframe")
	}
	got = append(got, d.Finish()...)

	// Expect 24 (pre-roll GOP) + 30 (in-window GOP) = 54 frames, all H.265, strictly monotonic timestamps spanning ~9000ms.
	if len(got) != 54 {
		t.Fatalf("got %d frames, want 54", len(got))
	}
	for i, f := range got {
		if f.Kind != dahua.FrameVideo || f.Codec != dahua.CodecH265 {
			t.Fatalf("frame %d: kind=%v codec=%v, want video H.265", i, f.Kind, f.Codec)
		}
		wantKey := i == 0 || i == 24
		if f.IsKeyframe != wantKey {
			t.Fatalf("frame %d: IsKeyframe=%v, want %v", i, f.IsKeyframe, wantKey)
		}
		if f.FPS != 6 {
			t.Fatalf("frame %d: FPS=%d, want 6 (wall-clock interpolated, not bogus header 25)", i, f.FPS)
		}
		if i > 0 && f.TimestampMs <= got[i-1].TimestampMs {
			t.Fatalf("frame %d non-monotonic ts: prev=%d cur=%d", i, got[i-1].TimestampMs, f.TimestampMs)
		}
	}
	if got[24].TimestampMs != 4000 {
		t.Fatalf("GOP #1 start ts = %d ms, want 4000 ms", got[24].TimestampMs)
	}
	lastSpan := got[len(got)-1].TimestampMs - got[0].TimestampMs
	if lastSpan < 8700 || lastSpan > 9000 {
		t.Fatalf("unexpected total span %d ms (want ~8833ms for 54 frames @ 6fps)", lastSpan)
	}
}

func TestXMFrameDemuxerMultiFileBoundaryReset(t *testing.T) {
	loc := time.Local
	t0 := time.Date(2026, 12, 5, 10, 59, 58, 0, loc)
	t1 := time.Date(2026, 12, 5, 11, 0, 0, 0, loc)
	t2 := time.Date(2026, 12, 5, 11, 0, 2, 0, loc)

	h264Key := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x4D, 0x00, 0x2A,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x00,
	}
	h264P := []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x9A, 0x11}

	d := NewXMFrameDemuxer(t0, t2)
	var file1 bytes.Buffer
	file1.Write(makeTestXMIFrame(t0, 10, h264Key))
	for range 9 {
		file1.Write(makeTestXMPFrame(h264P))
	}
	// Append truncated junk bytes at end of file 1 to verify BoundaryReset clears them safely.
	file1.Write([]byte{0x00, 0x00, 0x01})

	var got []dahua.MediaFrame
	f1, err := d.Feed(file1.Bytes())
	if err != nil {
		t.Fatalf("file1 Feed: %v", err)
	}
	got = append(got, f1...)

	d.BoundaryReset()

	var file2 bytes.Buffer
	file2.Write(makeTestXMIFrame(t1, 10, h264Key))
	for range 9 {
		file2.Write(makeTestXMPFrame(h264P))
	}
	file2.Write(makeTestXMIFrame(t2.Add(time.Second), 10, h264Key))

	f2, err := d.Feed(file2.Bytes())
	if !errors.Is(err, ErrXMStopTimeReached) {
		t.Fatalf("file2 Feed expected ErrXMStopTimeReached, got %v", err)
	}
	got = append(got, f2...)
	got = append(got, d.Finish()...)

	if len(got) != 20 {
		t.Fatalf("got %d frames across 2 files, want 20", len(got))
	}
	for i, f := range got {
		if f.Codec != dahua.CodecH264 {
			t.Fatalf("frame %d codec=%v, want H.264", i, f.Codec)
		}
		if i > 0 && f.TimestampMs <= got[i-1].TimestampMs {
			t.Fatalf("non-monotonic across file seam at frame %d: %d <= %d", i, f.TimestampMs, got[i-1].TimestampMs)
		}
	}
	if got[10].TimestampMs != 2000 {
		t.Fatalf("file2 first keyframe ts=%d ms, want 2000 ms", got[10].TimestampMs)
	}
}

func TestXiongmaiClientStreamFramesSofia(t *testing.T) {
	loc := time.Local
	t0 := time.Date(2026, 12, 5, 14, 0, 0, 0, loc)
	t1 := t0.Add(2 * time.Second)
	t2 := t0.Add(4 * time.Second)

	h265Key := []byte{
		0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0xC1, 0x73,
		0x00, 0x00, 0x00, 0x01, 0x26, 0x01, 0xAF, 0x08,
	}
	h265P := []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0xAA, 0xBB}

	var mediaWire bytes.Buffer
	mediaWire.Write(makeTestXMIFrame(t0, 25, h265Key))
	mediaWire.Write(makeTestXMPFrame(h265P))
	mediaWire.Write(makeTestXMIFrame(t1, 25, h265Key))
	mediaWire.Write(makeTestXMPFrame(h265P))
	mediaWire.Write(makeTestXMIFrame(t2.Add(time.Second), 25, h265Key))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	dataConnCh := make(chan net.Conn, 1)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				for {
					hdr, err := readSofiaHeader(c)
					if err != nil {
						return
					}
					body := make([]byte, hdr.DataLength)
					if hdr.DataLength > 0 {
						if _, err := io.ReadFull(c, body); err != nil {
							return
						}
					}
					switch hdr.MessageID {
					case MsgLoginReq:
						rsp, _ := json.Marshal(map[string]any{
							"Ret":        RetOK,
							"SessionID":  "0x00000011",
							"ChannelNum": 8,
						})
						_, _ = c.Write(encodeSofiaPacket(0x11, hdr.SequenceNumber, MsgLoginRsp, append(rsp, '\n', 0)))
					case MsgFileQueryReq:
						rsp, _ := json.Marshal(map[string]any{
							"Ret": RetOK,
							"OPFileQuery": []map[string]any{{
								"FileName":   "/idea0/2026-12-05/001/14.00.00-15.00.00[R][@0][0].h264",
								"BeginTime":  t0.Format(xmTimeLayout),
								"EndTime":    t0.Add(time.Hour).Format(xmTimeLayout),
								"FileLength": "0x00000100",
							}},
						})
						_, _ = c.Write(encodeSofiaPacket(0x11, hdr.SequenceNumber, MsgFileQueryRsp, append(rsp, '\n', 0)))
					case MsgPlayBackClaim:
						rsp, _ := json.Marshal(map[string]any{"Ret": RetOK})
						_, _ = c.Write(encodeSofiaPacket(0x11, hdr.SequenceNumber, MsgPlayBackClaimRsp, append(rsp, '\n', 0)))
						dataConnCh <- c
						// Keep conn open until DownloadStart streams and client closes.
						buf := make([]byte, 1)
						_, _ = c.Read(buf)
						return
					case MsgPlayBackReq:
						rsp, _ := json.Marshal(map[string]any{"Ret": RetOK})
						_, _ = c.Write(encodeSofiaPacket(0x11, hdr.SequenceNumber, MsgPlayBackRsp, append(rsp, '\n', 0)))
						dc := <-dataConnCh
						raw := mediaWire.Bytes()
						_, _ = dc.Write(encodeSofiaPacket(0x11, 1, MsgPlayBackData, raw[:len(raw)/2]))
						_, _ = dc.Write(encodeSofiaPacket(0x11, 2, MsgPlayBackData, raw[len(raw)/2:]))
						_, _ = dc.Write(encodeSofiaPacket(0x11, 3, MsgPlayBackEOF, nil))
					case MsgLogoutReq:
						return
					}
				}
			}(conn)
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	tr := NewSofiaTCPTransport(addr.IP.String(), addr.Port, "admin", "pw", 5*time.Second)
	cli := NewWithTransport(addr.IP.String(), addr.Port, "admin", "pw", 5*time.Second, tr)
	defer cli.Close()

	var got []dahua.MediaFrame
	if err := cli.StreamFrames(context.Background(), 0, t0, t2, func(f dahua.MediaFrame) error {
		got = append(got, f)
		return nil
	}); err != nil {
		t.Fatalf("StreamFrames failed: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("StreamFrames emitted %d frames, want 4", len(got))
	}
	if !got[0].IsKeyframe || got[1].IsKeyframe || !got[2].IsKeyframe || got[3].IsKeyframe {
		t.Fatalf("unexpected keyframe pattern: %v %v %v %v", got[0].IsKeyframe, got[1].IsKeyframe, got[2].IsKeyframe, got[3].IsKeyframe)
	}
}
