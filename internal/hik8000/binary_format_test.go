package hik8000

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000/hik8000test"
)

func writeFormatChunk(conn net.Conn, status uint32, body []byte) error {
	hdr := make([]byte, 8+len(body))
	binary.BigEndian.PutUint32(hdr[0:4], uint32(8+len(body)))
	binary.BigEndian.PutUint32(hdr[4:8], status)
	copy(hdr[8:], body)
	_, err := conn.Write(hdr)
	return err
}

func formatProgressBody(disk, pct uint32) []byte {
	var b [8]byte
	binary.BigEndian.PutUint32(b[0:4], disk)
	binary.BigEndian.PutUint32(b[4:8], pct)
	return b[:]
}

func TestFormatDiskLegacyWireAndProgress(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{
		salted:      true,
		sha256Mode:  true,
		support4:    0x40,
		support7:    0x80, // msgEncrypt active: verify FormatDisk still sends forceEncrypt=false
		supportExt0: 0x01,
		supportExt8: 0x00, // V50 NOT advertised -> must send 0x00030C00
	})

	var (
		gotCmd     uint32
		gotEnc     bool
		gotPayload []byte
		connClosed atomic.Bool
	)
	srv.cmdHandler = func(conn net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		if cmd != CmdFormatDisk {
			return false, 0, nil
		}
		gotCmd = cmd
		gotEnc = encrypted
		gotPayload = append([]byte(nil), payload...)

		// 1. Standard 16-byte setup ACK (dwStatus == 1)
		_ = writeMockResp(conn, 0, 1, 0, nil, nil)
		// 2. Progress stream chunks: 0x1C (0% -> 50% -> 100%) -> 0x1D success
		_ = writeFormatChunk(conn, ChunkFormatInProgress, formatProgressBody(0, 0))
		_ = writeFormatChunk(conn, ChunkFormatInProgress, formatProgressBody(0, 50))
		_ = writeFormatChunk(conn, ChunkFormatInProgress, formatProgressBody(0, 100))
		_ = writeFormatChunk(conn, ChunkFormatSuccess, nil)

		// Verify client closes the long-link socket cleanly after 0x1D.
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var b [1]byte
		if _, err := conn.Read(b[:]); err != nil {
			connClosed.Store(true)
		}
		return true, 0, nil
	}

	cli, err := Dial(context.Background(), Options{
		Host:     "127.0.0.1",
		Port:     srv.port,
		Username: "admin",
		Password: "ABCDEF",
		Timeout:  3 * time.Second,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	type evt struct{ disk, pct uint32 }
	var progress []evt
	if err := cli.FormatDisk(context.Background(), 0, func(disk, pct uint32) {
		progress = append(progress, evt{disk, pct})
	}); err != nil {
		t.Fatalf("FormatDisk: %v", err)
	}

	if gotCmd != CmdFormatDisk {
		t.Fatalf("cmd = 0x%x, want 0x%x", gotCmd, CmdFormatDisk)
	}
	if gotEnc {
		t.Fatalf("FormatDisk request must not set msgEncrypt flag")
	}
	wantPayload := []byte{0x00, 0x00, 0x00, 0x00}
	if !bytes.Equal(gotPayload, wantPayload) {
		t.Fatalf("payload = %x, want %x", gotPayload, wantPayload)
	}
	wantProg := []evt{{0, 0}, {0, 50}, {0, 100}}
	if len(progress) != len(wantProg) {
		t.Fatalf("progress = %+v, want %+v", progress, wantProg)
	}
	for i := range wantProg {
		if progress[i] != wantProg[i] {
			t.Fatalf("progress[%d] = %+v, want %+v", i, progress[i], wantProg[i])
		}
	}
	// Give mock goroutine a moment to observe client Close.
	deadline := time.Now().Add(time.Second)
	for !connClosed.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !connClosed.Load() {
		t.Fatalf("expected dedicated format long-link socket to be closed after completion")
	}
}

func TestFormatDiskV50WireLayoutAndFallback(t *testing.T) {
	t.Run("V50_Exact48BytePayload", func(t *testing.T) {
		srv := startMockHikServer(t, mockHikConfig{
			salted:      true,
			supportExt8: 0x80, // wire 0x64 bit 7 set -> FormatDisk_V50 (0x00030C01)
		})

		var (
			gotCmd     uint32
			gotPayload []byte
		)
		srv.cmdHandler = func(conn net.Conn, cmd uint32, _ bool, payload []byte) (bool, uint32, []byte) {
			if cmd != CmdFormatDiskV50 {
				return false, 0, nil
			}
			gotCmd = cmd
			gotPayload = append([]byte(nil), payload...)
			_ = writeMockResp(conn, 0, 1, 0, nil, nil)
			_ = writeFormatChunk(conn, ChunkFormatInProgress, formatProgressBody(2, 40))
			_ = writeFormatChunk(conn, ChunkFormatSuccess, nil)
			return true, 0, nil
		}

		cli, err := Dial(context.Background(), Options{
			Host:     "127.0.0.1",
			Port:     srv.port,
			Username: "admin",
			Password: "ABCDEF",
			Timeout:  3 * time.Second,
		})
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer cli.Close()

		if (cli.DeviceInfo().SupportExt[8] & 0x80) == 0 {
			t.Fatalf("expected DeviceInfo.SupportExt[8]&0x80 to be set")
		}

		if err := cli.FormatDisk(context.Background(), 2, nil); err != nil {
			t.Fatalf("FormatDisk V50: %v", err)
		}
		if gotCmd != CmdFormatDiskV50 {
			t.Fatalf("cmd = 0x%x, want 0x%x", gotCmd, CmdFormatDiskV50)
		}
		if len(gotPayload) != 0x30 {
			t.Fatalf("V50 payload len = %d, want 48 (0x30)", len(gotPayload))
		}
		// Exact ConvertFormatHddCond layout:
		// [0x00:0x02] BE16(0x0030), [0x02:0x04] 0, [0x04:0x08] BE32(2),
		// [0x08:0x0C] IPv4 127.0.0.1 ([127,0,0,1]), [0x0C:0x30] all zero.
		want := make([]byte, 0x30)
		binary.BigEndian.PutUint16(want[0x00:0x02], 0x0030)
		binary.BigEndian.PutUint32(want[0x04:0x08], 2)
		copy(want[0x08:0x0C], []byte{127, 0, 0, 1})
		if !bytes.Equal(gotPayload, want) {
			t.Fatalf("V50 payload mismatch:\ngot:  %x\nwant: %x", gotPayload, want)
		}
	})

	t.Run("V50_NOSUPPORT_FallbackToLegacy", func(t *testing.T) {
		srv := startMockHikServer(t, mockHikConfig{
			salted:      true,
			supportExt8: 0x80,
		})

		var (
			mu   sync.Mutex
			cmds []uint32
		)
		srv.cmdHandler = func(conn net.Conn, cmd uint32, _ bool, payload []byte) (bool, uint32, []byte) {
			mu.Lock()
			cmds = append(cmds, cmd)
			mu.Unlock()
			switch cmd {
			case CmdFormatDiskV50:
				return true, 13, nil // NET_DVR_NOSUPPORT
			case CmdFormatDisk:
				if len(payload) != 4 || binary.BigEndian.Uint32(payload) != 1 {
					return true, 14, nil
				}
				_ = writeMockResp(conn, 0, 1, 0, nil, nil)
				_ = writeFormatChunk(conn, ChunkFormatSuccess, nil)
				return true, 0, nil
			default:
				return false, 0, nil
			}
		}

		cli, err := Dial(context.Background(), Options{
			Host:     "127.0.0.1",
			Port:     srv.port,
			Username: "admin",
			Password: "ABCDEF",
			Timeout:  3 * time.Second,
		})
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer cli.Close()

		if err := cli.FormatDisk(context.Background(), 1, nil); err != nil {
			t.Fatalf("FormatDisk fallback: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(cmds) != 2 || cmds[0] != CmdFormatDiskV50 || cmds[1] != CmdFormatDisk {
			t.Fatalf("cmd sequence = %x, want [30c01 30c00]", cmds)
		}
	})
}

func TestFormatDiskErrorsAndContextCancel(t *testing.T) {
	t.Run("DiskError_0x10", func(t *testing.T) {
		srv := startMockHikServer(t, mockHikConfig{salted: true})
		srv.cmdHandler = func(conn net.Conn, cmd uint32, _ bool, _ []byte) (bool, uint32, []byte) {
			if cmd != CmdFormatDisk {
				return false, 0, nil
			}
			_ = writeMockResp(conn, 0, 1, 0, nil, nil)
			_ = writeFormatChunk(conn, ChunkFormatInProgress, formatProgressBody(0, 15))
			_ = writeFormatChunk(conn, ChunkFormatDiskError, nil)
			return true, 0, nil
		}
		cli, err := Dial(context.Background(), Options{
			Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: "ABCDEF", Timeout: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer cli.Close()

		err = cli.FormatDisk(context.Background(), 0, nil)
		if !errors.Is(err, ErrFormatFailed) {
			t.Fatalf("FormatDisk(0x10) err = %v, want ErrFormatFailed", err)
		}
	})

	t.Run("NoDisk_0x0C", func(t *testing.T) {
		srv := startMockHikServer(t, mockHikConfig{salted: true})
		srv.cmdHandler = func(conn net.Conn, cmd uint32, _ bool, _ []byte) (bool, uint32, []byte) {
			if cmd != CmdFormatDisk {
				return false, 0, nil
			}
			_ = writeMockResp(conn, 0, 1, 0, nil, nil)
			_ = writeFormatChunk(conn, ChunkFormatNoDisk, nil)
			return true, 0, nil
		}
		cli, err := Dial(context.Background(), Options{
			Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: "ABCDEF", Timeout: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer cli.Close()

		err = cli.FormatDisk(context.Background(), 0, nil)
		if !errors.Is(err, ErrFormatFailed) || !errors.Is(err, ErrNoDisk) {
			t.Fatalf("FormatDisk(0x0C) err = %v, want ErrFormatFailed+ErrNoDisk", err)
		}
	})

	t.Run("UnexpectedEOFBefore0x1D", func(t *testing.T) {
		srv := startMockHikServer(t, mockHikConfig{salted: true})
		srv.cmdHandler = func(conn net.Conn, cmd uint32, _ bool, _ []byte) (bool, uint32, []byte) {
			if cmd != CmdFormatDisk {
				return false, 0, nil
			}
			_ = writeMockResp(conn, 0, 1, 0, nil, nil)
			_ = writeFormatChunk(conn, ChunkFormatInProgress, formatProgressBody(0, 90))
			return true, 0, nil // closes conn without 0x1D
		}
		cli, err := Dial(context.Background(), Options{
			Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: "ABCDEF", Timeout: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer cli.Close()

		err = cli.FormatDisk(context.Background(), 0, nil)
		if err == nil || !errors.Is(err, io.EOF) {
			t.Fatalf("FormatDisk EOF err = %v, want EOF error", err)
		}
	})

	t.Run("ContextCancelMidFormat", func(t *testing.T) {
		srv := startMockHikServer(t, mockHikConfig{salted: true})
		unblock := make(chan struct{})
		defer close(unblock)
		srv.cmdHandler = func(conn net.Conn, cmd uint32, _ bool, _ []byte) (bool, uint32, []byte) {
			if cmd != CmdFormatDisk {
				return false, 0, nil
			}
			_ = writeMockResp(conn, 0, 1, 0, nil, nil)
			_ = writeFormatChunk(conn, ChunkFormatInProgress, formatProgressBody(0, 25))
			<-unblock
			return true, 0, nil
		}
		cli, err := Dial(context.Background(), Options{
			Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: "ABCDEF", Timeout: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer cli.Close()

		ctx, cancel := context.WithCancel(context.Background())
		got25 := make(chan struct{}, 1)
		errCh := make(chan error, 1)
		go func() {
			errCh <- cli.FormatDisk(ctx, 0, func(_, pct uint32) {
				if pct == 25 {
					select {
					case got25 <- struct{}{}:
					default:
					}
				}
			})
		}()

		select {
		case <-got25:
			cancel()
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatal("timed out waiting for 25% progress chunk")
		}

		select {
		case err := <-errCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("FormatDisk cancel err = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("FormatDisk did not return promptly after context cancel")
		}
	})
}

func TestFindFilesFiltersPre2000Stubs(t *testing.T) {
	loc := time.FixedZone("ICT", 7*3600)
	// Build a single 0x1B batch containing:
	//  1. Bogus TOP ONE HP camera06 1970-01-01 00:00:26 stub (duration ~57y, 276995B)
	//  2. Bogus 1999-12-31 23:59:59 stub
	//  3. Valid 2026-12-06 10:00:00 .. 10:30:00 segment
	makeEntry := func(name string, start, end time.Time, size uint32) []byte {
		e := make([]byte, fileInfoV30Size)
		copy(e[0x00:0x20], name)
		binary.BigEndian.PutUint32(e[0x20:0x24], PseudoUnixFromWallClock(start))
		binary.BigEndian.PutUint32(e[0x24:0x28], PseudoUnixFromWallClock(end))
		binary.BigEndian.PutUint32(e[0x28:0x2C], size)
		return e
	}
	batch := make([]byte, 4)
	binary.BigEndian.PutUint32(batch[0:4], 3)
	batch = append(batch, makeEntry("ch0001_0000000000100",
		time.Date(1970, 1, 1, 0, 0, 26, 0, loc),
		time.Date(2026, 12, 6, 0, 0, 5, 0, loc), 276995)...)
	batch = append(batch, makeEntry("ch0001_0000000000200",
		time.Date(1999, 12, 31, 23, 59, 59, 0, loc),
		time.Date(2000, 1, 1, 0, 1, 0, 0, loc), 4096)...)
	batch = append(batch, makeEntry("ch0001_0000000000313",
		time.Date(2026, 12, 6, 10, 0, 0, 0, loc),
		time.Date(2026, 12, 6, 10, 30, 0, 0, loc), 10485760)...)

	srv, err := hik8000test.NewServer()
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.Username = "admin"
	srv.Password = "secret"
	srv.FindScript = []hik8000test.Chunk{
		{Status: hik8000test.ChunkSearching},
		{Status: hik8000test.ChunkFileData, Body: batch},
		{Status: hik8000test.ChunkSearchFinished},
	}
	cli, err := Dial(context.Background(), Options{
		Host:     "127.0.0.1",
		Port:     srv.Port(),
		Username: "admin",
		Password: "secret",
		Timeout:  3 * time.Second,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	files, err := cli.FindFiles(context.Background(), 1,
		time.Date(2026, 12, 6, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 6, 23, 59, 59, 0, loc),
		FindFilesOptions{Location: loc})
	if err != nil {
		t.Fatalf("FindFiles: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("got %d files, want 1 (pre-2000 stubs must be filtered): %+v", len(files), files)
	}
	if files[0].FileName != "ch0001_0000000000313" || files[0].Start.Year() != 2026 {
		t.Fatalf("unexpected remaining file: %+v", files[0])
	}
}
