package hik8000

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000/hik8000test"
)

func vnLocation(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Ho_Chi_Minh")
	if err != nil {
		return time.FixedZone("ICT", 7*3600)
	}
	return loc
}

func TestPseudoUnixWallClockNoTimezoneShiftUTCPlus7(t *testing.T) {
	loc := vnLocation(t)

	// Live-verified sample (PLAYBACK_SPEC §3.5): raw 1796463181 == device-local 2026-12-05 09:33:01.
	got := WallClockFromPseudoUnix(1796463181, loc)
	want := time.Date(2026, 12, 5, 9, 33, 1, 0, loc)
	if !got.Equal(want) || got.Hour() != 9 || got.Location() != loc {
		t.Fatalf("decode: got %s, want %s (no 7h shift)", got, want)
	}
	// The forbidden .In(loc) conversion would yield 16:33:01 — prove we differ.
	if wrong := time.Unix(1796463181, 0).In(loc); wrong.Hour() == got.Hour() {
		t.Fatalf("decode must not equal .In(loc) conversion (%s)", wrong)
	}
	if enc := PseudoUnixFromWallClock(want); enc != 1796463181 {
		t.Fatalf("encode: got %d, want 1796463181", enc)
	}
	// Same instant expressed in UTC has different wall-clock fields -> different raw value.
	if enc := PseudoUnixFromWallClock(want.UTC()); enc == 1796463181 {
		t.Fatalf("encode must use wall-clock fields, not the absolute instant")
	}
	// Spec sample entry: 0x6b12884d -> 2026-12-04 09:30:53, 0x6b128d2b -> 09:51:39.
	if s := WallClockFromPseudoUnix(0x6b12884d, loc); s.Format(time.DateTime) != "2026-12-04 09:30:53" {
		t.Fatalf("sample start decode = %s", s.Format(time.DateTime))
	}
	if e := WallClockFromPseudoUnix(0x6b128d2b, loc); e.Format(time.DateTime) != "2026-12-04 09:51:39" {
		t.Fatalf("sample stop decode = %s", e.Format(time.DateTime))
	}
	// nil location defaults to time.Local.
	if WallClockFromPseudoUnix(0x6b12884d, nil).Location() != time.Local {
		t.Fatal("nil loc must default to time.Local")
	}
	// Round trip across many instants in UTC+7.
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)
	for i := 0; i < 500; i++ {
		ts := base.Add(time.Duration(i) * 7919 * time.Second)
		if rt := WallClockFromPseudoUnix(PseudoUnixFromWallClock(ts), loc); !rt.Equal(ts) {
			t.Fatalf("round trip %s -> %s", ts, rt)
		}
	}
}

func TestRecordTypeFromFileName(t *testing.T) {
	cases := map[string]int{
		"ch01_00000000145000013": 13, // len 22 -> offset 20
		"ch01_00000000189000613": 13,
		"ch01_0000000014500001":  1,  // len 21 -> len-2
		"ch01_0000000014500":     0,  // len 18 -> "00"
		"ch01_000000001450001":   1,  // len 20 -> "01"
		"ch01_0000000014500006":  6,  // len 21
		"ch01_000000000000002xy": -1, // non-digits
		"a":                      -1,
	}
	for name, want := range cases {
		if got := recordTypeFromFileName(name); got != want {
			t.Errorf("recordTypeFromFileName(%q) = %d, want %d", name, got, want)
		}
	}
	// len 19 -> offset 17 (last two chars of a 19-char name).
	if got := recordTypeFromFileName("ch01_00000000001102"); got != 2 {
		t.Errorf("len19 parse = %d, want 2", got)
	}
}

func TestReadLongLinkChunkClampsHostileLengths(t *testing.T) {
	mk := func(l, st uint32, body []byte) []byte {
		b := make([]byte, 8+len(body))
		binary.BigEndian.PutUint32(b[0:4], l)
		binary.BigEndian.PutUint32(b[4:8], st)
		copy(b[8:], body)
		return b
	}
	// Valid chunk.
	st, body, _, err := readLongLinkChunk(bytes.NewReader(mk(12, 0x14, []byte{1, 2, 3, 4})), nil)
	if err != nil || st != 0x14 || !bytes.Equal(body, []byte{1, 2, 3, 4}) {
		t.Fatalf("valid chunk = (%x, %v, %v)", st, body, err)
	}
	// Zero-body chunk.
	if st, body, _, err := readLongLinkChunk(bytes.NewReader(mk(8, 0x15, nil)), nil); err != nil || st != 0x15 || len(body) != 0 {
		t.Fatalf("EOF chunk = (%x, %v, %v)", st, body, err)
	}
	for _, l := range []uint32{0xFFFFFFFF, 0x80000000, maxLongLinkChunk + 1, 7, 0} {
		if _, _, _, err := readLongLinkChunk(bytes.NewReader(mk(l, 0x14, nil)), nil); !errors.Is(err, ErrChunkTooLarge) {
			t.Fatalf("len=0x%x: expected ErrChunkTooLarge, got %v", l, err)
		}
	}
	// Truncated body.
	if _, _, _, err := readLongLinkChunk(bytes.NewReader(mk(100, 0x14, []byte{1, 2})), nil); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated body: expected ErrUnexpectedEOF, got %v", err)
	}
	// Buffer reuse.
	buf := make([]byte, 64)
	_, body, nb, err := readLongLinkChunk(bytes.NewReader(mk(16, 0x14, bytes.Repeat([]byte{9}, 8))), buf)
	if err != nil || &nb[0] != &buf[0] || len(body) != 8 {
		t.Fatalf("expected buffer reuse, err=%v", err)
	}
}

func newFakeEZVIZ(t *testing.T) *hik8000test.Server {
	t.Helper()
	srv, err := hik8000test.NewServer()
	if err != nil {
		t.Fatalf("fake EZVIZ server: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func dialFake(t *testing.T, srv *hik8000test.Server) *Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.Port(), Username: srv.Username, Password: srv.Password, Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("Dial fake EZVIZ: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestFindFilesMultiBatchWallClock(t *testing.T) {
	loc := vnLocation(t)
	srv := newFakeEZVIZ(t)
	day := time.Date(2026, 12, 4, 0, 0, 0, 0, loc)
	for i := 0; i < 23; i++ {
		st := day.Add(time.Duration(i) * 25 * time.Minute)
		suffix := "13"
		if i%5 == 0 {
			suffix = "00"
		}
		srv.Files = append(srv.Files, hik8000test.FileEntry{
			Name:  "ch01_0000000014500" + string(rune('0'+i%10)) + "0" + suffix,
			Start: st,
			End:   st.Add(20*time.Minute + 46*time.Second),
			Size:  uint32(1000 + i),
		})
	}
	// One file outside the requested window must be filtered out.
	srv.Files = append(srv.Files, hik8000test.FileEntry{Name: "ch01_00000000999000013", Start: day.Add(-48 * time.Hour), End: day.Add(-47 * time.Hour)})
	srv.FindBatch = 10

	c := dialFake(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := day
	end := day.Add(24 * time.Hour)
	files, err := c.FindFiles(ctx, 1, start, end, FindFilesOptions{Location: loc})
	if err != nil {
		t.Fatalf("FindFiles: %v", err)
	}
	if len(files) != 23 {
		t.Fatalf("expected 23 files across 3 batches, got %d", len(files))
	}
	f0 := files[0]
	if !f0.Start.Equal(day) || f0.Start.Location() != loc || f0.Start.Hour() != 0 {
		t.Fatalf("first start = %s, want %s", f0.Start, day)
	}
	if f0.Duration() != 20*time.Minute+46*time.Second || f0.Size != 1000 || f0.FileType != 0 {
		t.Fatalf("unexpected first entry: %+v", f0)
	}
	if files[1].FileType != RecordTypeEvent {
		t.Fatalf("expected EZVIZ event type 13, got %d", files[1].FileType)
	}
	reqs := srv.TimeRequests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 FindFile request, got %d", len(reqs))
	}
	r := reqs[0]
	if r.Cmd != CmdFindFileV30 || r.Channel != 1 || r.FileType != 0xFF || r.Stream != 0 {
		t.Fatalf("unexpected FindFile request: %+v", r)
	}
	if r.Start != [6]uint32{2026, 12, 4, 0, 0, 0} || r.End != [6]uint32{2026, 12, 5, 0, 0, 0} {
		t.Fatalf("request wall-clock times shifted: start=%v end=%v", r.Start, r.End)
	}
	// MaxFiles cap.
	capped, err := c.FindFiles(ctx, 1, start, end, FindFilesOptions{Location: loc, MaxFiles: 7})
	if err != nil || len(capped) != 7 {
		t.Fatalf("MaxFiles cap = (%d, %v), want 7", len(capped), err)
	}
	// Invalid args.
	if _, err := c.FindFiles(ctx, 0, start, end, FindFilesOptions{}); err == nil {
		t.Fatal("expected channel validation error")
	}
	if _, err := c.FindFiles(ctx, 1, end, start, FindFilesOptions{}); err == nil {
		t.Fatal("expected time range validation error")
	}
}

func TestFindFilesErrorChunkClampAndCancel(t *testing.T) {
	srv := newFakeEZVIZ(t)
	c := dialFake(t, srv)
	start := time.Date(2026, 12, 4, 0, 0, 0, 0, time.Local)
	end := start.Add(time.Hour)

	// 0x19 then 0x0E -> ErrSearchFailed.
	srv.FindScript = []hik8000test.Chunk{{Status: hik8000test.ChunkSearching}, {Status: hik8000test.ChunkSearchError}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.FindFiles(ctx, 1, start, end, FindFilesOptions{}); !errors.Is(err, ErrSearchFailed) {
		t.Fatalf("expected ErrSearchFailed, got %v", err)
	}

	// Hostile 0xFFFFFFFF chunk length -> clamped error, never a huge allocation.
	huge := uint32(0xFFFFFFFF)
	srv.FindScript = []hik8000test.Chunk{{Status: hik8000test.ChunkFileData, RawLen: &huge}}
	if _, err := c.FindFiles(ctx, 1, start, end, FindFilesOptions{}); !errors.Is(err, ErrChunkTooLarge) {
		t.Fatalf("expected ErrChunkTooLarge, got %v", err)
	}

	// Batch whose entryCount exceeds the body is clamped; short final entry is zero-padded.
	entry := hik8000test.EncodeFileInfoV30(hik8000test.FileEntry{Name: "ch01_00000000145000013", Start: start, End: start.Add(time.Minute), Size: 42})
	body := hik8000test.FileBatchBody(entry, entry[:0x30])
	binary.BigEndian.PutUint32(body[0:4], 99)
	srv.FindScript = []hik8000test.Chunk{{Status: hik8000test.ChunkFileData, Body: body}, {Status: hik8000test.ChunkSearchFinished}}
	files, err := c.FindFiles(ctx, 1, start, end, FindFilesOptions{})
	if err != nil || len(files) != 2 || files[0].Size != 42 || files[1].Locked {
		t.Fatalf("clamped batch = (%+v, %v)", files, err)
	}

	// Device keeps "searching" forever -> ctx deadline cancels promptly.
	srv.FindScript = []hik8000test.Chunk{{Status: hik8000test.ChunkSearching}}
	cctx, ccancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer ccancel()
	t0 := time.Now()
	if _, err := c.FindFiles(cctx, 1, start, end, FindFilesOptions{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if el := time.Since(t0); el > 2*time.Second {
		t.Fatalf("cancellation too slow: %s", el)
	}

	// V30 + legacy both NOSUPPORT -> ErrUnsupported.
	srv.FindScript = nil
	srv.FindV30Status = 13
	if _, err := c.FindFiles(ctx, 1, start, end, FindFilesOptions{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
}

func TestFindFilesNoRequestEncryptionButDecryptsReply(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{salted: true, sha256Mode: true, support7: 0x80, encryptReply: true})
	var reqEncrypted atomic.Bool
	var gotChannel atomic.Uint32
	srv.cmdHandler = func(conn net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		if cmd != CmdFindFileV30 {
			return false, 0, nil
		}
		reqEncrypted.Store(encrypted)
		if len(payload) >= 4 {
			gotChannel.Store(binary.BigEndian.Uint32(payload[0:4]))
		}
		// Encrypted setup reply (flag bit 24) followed by streamed chunks.
		enc := encryptMessageECB(make([]byte, 16), srv.sessionK)
		_ = writeMockResp(conn, 0, 1, 0x01000000, nil, enc)
		st := time.Date(2026, 12, 5, 9, 33, 1, 0, time.UTC)
		entry := hik8000test.EncodeFileInfoV30(hik8000test.FileEntry{Name: "ch01_00000000189000613", Start: st, End: st.Add(4*time.Minute + 9*time.Second), Size: 50331648})
		_ = hik8000test.WriteChunk(conn, hik8000test.Chunk{Status: hik8000test.ChunkFileData, Body: hik8000test.FileBatchBody(entry)})
		_ = hik8000test.WriteChunk(conn, hik8000test.Chunk{Status: hik8000test.ChunkSearchFinished})
		return true, 0, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: "ABCDEF"})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	if !c.LoginInfo().MsgEncrypt {
		t.Fatal("expected msgEncrypt session")
	}
	loc := vnLocation(t)
	files, err := c.FindFiles(ctx, 1, time.Date(2026, 12, 5, 9, 0, 0, 0, loc), time.Date(2026, 12, 5, 10, 0, 0, 0, loc), FindFilesOptions{Location: loc})
	if err != nil {
		t.Fatalf("FindFiles: %v", err)
	}
	if reqEncrypted.Load() {
		t.Fatal("FindFile_V30 request must NOT be msgEncrypt-encrypted")
	}
	if gotChannel.Load() != 1 || len(files) != 1 || files[0].Start.Format(time.DateTime) != "2026-12-05 09:33:01" || files[0].Size != 50331648 {
		t.Fatalf("unexpected files: %+v", files)
	}
}

func generateFixture(t *testing.T, codec string) *hik8000test.Fixture {
	t.Helper()
	fx, err := hik8000test.GeneratePS(t.TempDir(), codec, 3, 20)
	if err != nil {
		if errors.Is(err, hik8000test.ErrNoFFmpeg) {
			t.Skipf("ffmpeg unavailable: %v", err)
		}
		t.Fatalf("GeneratePS: %v", err)
	}
	return fx
}

type ffprobeOut struct {
	Streams []struct {
		CodecName string `json:"codec_name"`
		CodecType string `json:"codec_type"`
		CodecTag  string `json:"codec_tag_string"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	} `json:"streams"`
	Format struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
	} `json:"format"`
}

func ffprobeFile(t *testing.T, path string) ffprobeOut {
	t.Helper()
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,codec_type,codec_tag_string,width,height:format=format_name,duration", "-of", "json", path).Output()
	if err != nil {
		t.Fatalf("ffprobe %s: %v", path, err)
	}
	var p ffprobeOut
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatalf("ffprobe json: %v", err)
	}
	return p
}

func ffmpegDecodeErrors(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-i", path, "-f", "null", "-").CombinedOutput()
	if err != nil {
		return err.Error() + ": " + string(out)
	}
	return strings.TrimSpace(string(out))
}

func TestDownloadByTimeNativeAndPlaybackFMP4E2E(t *testing.T) {
	for _, codec := range []string{hik8000test.VideoH265, hik8000test.VideoH264} {
		t.Run(codec, func(t *testing.T) {
			fx := generateFixture(t, codec)
			srv := newFakeEZVIZ(t)
			srv.IMKH = fx.IMKH
			srv.Clip = fx.PS
			srv.ChunkSize = 7001
			srv.AltMediaStatus = true // 0x14 + 0x5A media chunks
			c := dialFake(t, srv)

			loc := vnLocation(t)
			start := time.Date(2026, 12, 5, 9, 33, 11, 0, loc)
			end := start.Add(15 * time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			// 1. Native download: IMKH + raw MPEG-PS bytes, byte exact.
			var native bytes.Buffer
			hdr, err := c.DownloadByTime(ctx, &native, 1, start, end, PlaybackOptions{HeartbeatInterval: time.Hour})
			if err != nil {
				t.Fatalf("DownloadByTime: %v", err)
			}
			if hdr == nil || hdr.SysFormat != 2 || hdr.AudioCodec() != dahua.CodecAAC {
				t.Fatalf("unexpected IMKH header: %+v", hdr)
			}
			want := append(append([]byte(nil), fx.IMKH...), fx.PS...)
			if !bytes.Equal(native.Bytes(), want) {
				t.Fatalf("native output mismatch: got %d bytes, want %d", native.Len(), len(want))
			}
			reqs := srv.TimeRequests()
			if len(reqs) != 1 || reqs[0].Cmd != CmdGetFileByTime || reqs[0].Download != 1 || reqs[0].Channel != 1 ||
				reqs[0].Start != [6]uint32{2026, 12, 5, 9, 33, 11} || reqs[0].End != [6]uint32{2026, 12, 5, 9, 33, 26} {
				t.Fatalf("unexpected GetFileByTime request: %+v", reqs)
			}
			waitCount(t, &srv.PlayStops, 1)
			if srv.PlayStarts.Load() != 1 {
				t.Fatalf("expected exactly 1 PLAYSTART, got %d", srv.PlayStarts.Load())
			}
			if log := srv.ControlLog(); len(log) < 2 || log[0] != CmdPlayStart || log[len(log)-1] != CmdPlayStop {
				t.Fatalf("unexpected control order: %x", log)
			}

			// 2. ReadFrame: every video + audio frame, then clean io.EOF.
			sess, err := c.OpenPlaybackByTime(ctx, 1, start, end, PlaybackOptions{Download: true, StreamSecret: "unused-for-clear-stream"})
			if err != nil {
				t.Fatalf("OpenPlaybackByTime: %v", err)
			}
			var nv, na, nk int
			for {
				f, err := sess.ReadFrame(ctx)
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatalf("ReadFrame: %v", err)
				}
				switch f.Kind {
				case dahua.FrameVideo:
					nv++
					if f.IsKeyframe {
						nk++
					}
				case dahua.FrameAudio:
					na++
				}
			}
			if _, err := sess.ReadFrame(ctx); !errors.Is(err, io.EOF) {
				t.Fatalf("ReadFrame after EOF = %v, want io.EOF", err)
			}
			if nv != fx.VideoFrames || na != fx.AudioFrames || nk != fx.Seconds {
				t.Fatalf("frames: video=%d/%d audio=%d/%d key=%d/%d", nv, fx.VideoFrames, na, fx.AudioFrames, nk, fx.Seconds)
			}
			if !sess.HasHeader() || sess.SysInfo().TotalBytes != uint32(len(fx.PS)) || sess.MediaBytes() != uint64(len(fx.PS)) {
				t.Fatalf("session metadata: header=%v sys=%+v media=%d", sess.HasHeader(), sess.SysInfo(), sess.MediaBytes())
			}
			_ = sess.Close()
			_ = sess.Close() // idempotent

			// 3. E2E: OpenPlaybackByTime -> WriteFMP4 -> ffprobe + ffmpeg decode.
			sess2, err := c.OpenPlaybackByTime(ctx, 1, start, end, PlaybackOptions{Download: true})
			if err != nil {
				t.Fatalf("OpenPlaybackByTime #2: %v", err)
			}
			mp4Path := filepath.Join(t.TempDir(), "clip.mp4")
			f, err := os.Create(mp4Path)
			if err != nil {
				t.Fatal(err)
			}
			werr := WriteFMP4(ctx, f, sess2)
			_ = f.Close()
			_ = sess2.Close()
			if werr != nil {
				t.Fatalf("WriteFMP4: %v", werr)
			}
			p := ffprobeFile(t, mp4Path)
			wantCodec, wantTag := "hevc", "hvc1"
			if codec == hik8000test.VideoH264 {
				wantCodec, wantTag = "h264", "avc1"
			}
			var gotV, gotA bool
			for _, st := range p.Streams {
				switch st.CodecType {
				case "video":
					gotV = st.CodecName == wantCodec && st.CodecTag == wantTag && st.Width == 320 && st.Height == 240
				case "audio":
					gotA = st.CodecName == "aac" && st.CodecTag == "mp4a"
				}
			}
			if !gotV || !gotA || !strings.Contains(p.Format.FormatName, "mp4") {
				t.Fatalf("ffprobe mismatch: %+v", p)
			}
			if msg := ffmpegDecodeErrors(t, mp4Path); msg != "" {
				t.Fatalf("ffmpeg decode errors: %s", msg)
			}
		})
	}
}

func waitCount(t *testing.T, c *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for c.Load() < want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if c.Load() < want {
		t.Fatalf("counter = %d, want >= %d", c.Load(), want)
	}
}

func TestPlaybackHeartbeatEarlyCancelPlayStopNoLeak(t *testing.T) {
	fx := generateFixture(t, hik8000test.VideoH265)
	srv := newFakeEZVIZ(t)
	srv.IMKH = fx.IMKH
	srv.Clip = fx.PS[:len(fx.PS)/2]
	srv.ChunkSize = 2048
	srv.ChunkDelay = 15 * time.Millisecond
	srv.HoldAfterMedia = true
	c := dialFake(t, srv)

	baseGoroutines := runtime.NumGoroutine()
	start := time.Date(2026, 12, 5, 9, 0, 0, 0, time.Local)
	ctx, cancel := context.WithCancel(context.Background())
	sess, err := c.OpenPlaybackByTime(ctx, 1, start, start.Add(time.Minute), PlaybackOptions{HeartbeatInterval: 20 * time.Millisecond, ReadIdleTimeout: 5 * time.Second})
	if err != nil {
		cancel()
		t.Fatalf("OpenPlaybackByTime: %v", err)
	}
	got := 0
	for got < 5 {
		if _, err := sess.ReadFrame(ctx); err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		got++
	}
	waitCount(t, &srv.Heartbeats, 2)

	// Cancel while ReadFrame is blocked mid-stream.
	errCh := make(chan error, 1)
	go func() {
		for {
			if _, err := sess.ReadFrame(ctx); err != nil {
				errCh <- err
				return
			}
		}
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ReadFrame did not unblock on cancel")
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	waitCount(t, &srv.PlayStops, 1)
	if _, err := sess.ReadFrame(context.Background()); !errors.Is(err, ErrClientClosed) {
		t.Fatalf("ReadFrame after Close = %v, want ErrClientClosed", err)
	}

	time.Sleep(100 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > baseGoroutines+3 {
		t.Fatalf("possible goroutine leak: before=%d after=%d", baseGoroutines, after)
	}
}

func TestPlaybackConcurrentCloseUnblocksReader(t *testing.T) {
	srv := newFakeEZVIZ(t)
	srv.IMKH = hik8000test.IMKH(2, 5, 0x2001, 16000)
	srv.Clip = nil
	srv.HoldAfterMedia = true
	c := dialFake(t, srv)
	start := time.Date(2026, 12, 5, 9, 0, 0, 0, time.Local)
	sess, err := c.OpenPlaybackByTime(context.Background(), 1, start, start.Add(time.Minute), PlaybackOptions{ReadIdleTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("OpenPlaybackByTime: %v", err)
	}
	errCh := make(chan error, 1)
	go func() {
		_, err := sess.ReadFrame(context.Background())
		errCh <- err
	}()
	time.Sleep(50 * time.Millisecond)
	_ = sess.Close()
	select {
	case err := <-errCh:
		if !errors.Is(err, ErrClientClosed) {
			t.Fatalf("expected ErrClientClosed, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not unblock ReadFrame")
	}
	waitCount(t, &srv.PlayStops, 1)
}

func TestPlaybackSetupErrorsAndNoResource(t *testing.T) {
	srv := newFakeEZVIZ(t)
	c := dialFake(t, srv)
	start := time.Date(2026, 12, 5, 9, 0, 0, 0, time.Local)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	srv.PlaybackStatus = 13
	if _, err := c.DownloadByTime(ctx, io.Discard, 1, start, start.Add(time.Minute), PlaybackOptions{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
	srv.PlaybackStatus = 0

	srv.PlaybackScript = []hik8000test.Chunk{{Status: 0x5F, Body: make([]byte, 4)}, {Status: 0x20}}
	if _, err := c.DownloadByTime(ctx, io.Discard, 1, start, start.Add(time.Minute), PlaybackOptions{}); !errors.Is(err, ErrPlaybackNoRes) {
		t.Fatalf("expected ErrPlaybackNoRes, got %v", err)
	}
	huge := uint32(0xFFFFFFFF)
	srv.PlaybackScript = []hik8000test.Chunk{{Status: 0x14, RawLen: &huge}}
	if _, err := c.DownloadByTime(ctx, io.Discard, 1, start, start.Add(time.Minute), PlaybackOptions{}); !errors.Is(err, ErrChunkTooLarge) {
		t.Fatalf("expected ErrChunkTooLarge, got %v", err)
	}
	if _, err := c.OpenPlaybackByTime(ctx, 0, start, start.Add(time.Minute), PlaybackOptions{}); err == nil {
		t.Fatal("expected channel validation error")
	}
	if _, err := c.OpenPlaybackByTime(ctx, 1, start, start, PlaybackOptions{}); err == nil {
		t.Fatal("expected time range validation error")
	}
}

func TestDownloadByNameStreamsMediaWithoutHeader(t *testing.T) {
	srv := newFakeEZVIZ(t)
	clip := bytes.Repeat([]byte{0x00, 0x00, 0x01, 0xBA, 0x44, 0x55}, 5000)
	srv.Clip = clip
	srv.ChunkSize = 4096
	c := dialFake(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var out bytes.Buffer
	if err := c.DownloadByName(ctx, &out, "ch01_00000000189000613", PlaybackOptions{}); err != nil {
		t.Fatalf("DownloadByName: %v", err)
	}
	if !bytes.Equal(out.Bytes(), clip) {
		t.Fatalf("DownloadByName output mismatch: %d vs %d", out.Len(), len(clip))
	}
	if names := srv.NameRequests(); len(names) != 1 || names[0] != "ch01_00000000189000613" {
		t.Fatalf("unexpected name requests: %q", names)
	}
	out.Reset()
	if err := c.DownloadByName(ctx, &out, "ch01_00000000189000613", PlaybackOptions{MaxBytes: 10000}); err != nil {
		t.Fatalf("DownloadByName capped: %v", err)
	}
	if out.Len() != 10000 {
		t.Fatalf("expected 10000 capped bytes, got %d", out.Len())
	}
	if err := c.DownloadByName(ctx, &out, "", PlaybackOptions{}); err == nil {
		t.Fatal("expected empty file name error")
	}
}

func TestSplitADTSFrames(t *testing.T) {
	a := []byte{0xFF, 0xF1, 0x60, 0x40, 0x01, 0x1F, 0xFC, 1} // frameLen 8
	b := append(append([]byte(nil), a...), a...)
	if got := splitADTSFrames(b); len(got) != 2 || len(got[0]) != 8 {
		t.Fatalf("split = %d frames", len(got))
	}
	if got := splitADTSFrames([]byte{1, 2, 3}); len(got) != 1 {
		t.Fatalf("non-ADTS split = %d", len(got))
	}
}
