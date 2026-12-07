package scheduler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

func TestPictureDayNightAction_EZVIZPort8000CCD(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	var ccdBuf [hik8000.CCDParamCfgSize]byte
	binary.BigEndian.PutUint32(ccdBuf[0x00:0x04], hik8000.CCDParamCfgSize)
	ccdBuf[0x04] = 50
	ccdBuf[0x05] = 50
	ccdBuf[0x06] = 50
	ccdBuf[0x07] = 50
	ccdBuf[0x08] = 50
	ccdBuf[0x48] = hik8000.CCDDayNightAuto // initial: Auto (2)
	ccdBuf[0x76] = hik8000.CCDMirrorCenter // ceiling flip preserved

	const testFixtureCred = "test-fixture-cred"
	writeResp := func(conn net.Conn, checkSum, status, flags uint32, payload []byte) {
		hdr := make([]byte, 16)
		binary.BigEndian.PutUint32(hdr[0:4], uint32(16+len(payload)))
		binary.BigEndian.PutUint32(hdr[4:8], checkSum)
		binary.BigEndian.PutUint32(hdr[8:12], status)
		binary.BigEndian.PutUint32(hdr[12:16], flags)
		_, _ = conn.Write(append(hdr, payload...))
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				var peek [16]byte
				if _, err := io.ReadFull(c, peek[:]); err != nil {
					return
				}
				totalLen := binary.BigEndian.Uint32(peek[0:4])
				cmd := binary.BigEndian.Uint32(peek[0x0C:0x10])
				rest := make([]byte, int(totalLen)-16)
				if _, err := io.ReadFull(c, rest); err != nil {
					return
				}
				frame := append(peek[:], rest...)
				if cmd == hik8000.CmdLogin {
					const chal = "SchedChalKey1234567890abcdef"
					const salt = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
					blob := append([]byte(base64.StdEncoding.EncodeToString([]byte(chal))), []byte(salt)...)
					writeResp(c, 0x100, 0x01000064, 0, blob)
					var p2 [16]byte
					if _, err := io.ReadFull(c, p2[:]); err != nil {
						return
					}
					r2 := make([]byte, int(binary.BigEndian.Uint32(p2[0:4]))-16)
					if _, err := io.ReadFull(c, r2); err != nil {
						return
					}
					f2 := append(p2[:], r2...)
					hdrLen := 36
					if f2[5] == 1 {
						hdrLen = 52
					}
					h := sha256.Sum256([]byte("admin" + salt + testFixtureCred))
					want := make([]byte, 48)
					hu := hmac.New(md5.New, []byte(chal))
					hu.Write([]byte("admin"))
					copy(want[0:16], hu.Sum(nil))
					hp := hmac.New(md5.New, []byte(chal))
					hp.Write([]byte(hex.EncodeToString(h[:])))
					copy(want[32:48], hp.Sum(nil))
					if !bytes.Equal(f2[hdrLen:], want) {
						writeResp(c, 0, 3, 0, nil)
						return
					}
					devInfo := make([]byte, 0x64)
					binary.BigEndian.PutUint32(devInfo[0x00:0x04], 0x4001)
					copy(devInfo[0x04:0x34], "CS-H6c-SCHED-001")
					devInfo[0x35] = 1
					devInfo[0x36] = 1
					devInfo[0x41] = 0x02 // Support2 bit3==0 (EZVIZ)
					writeResp(c, 0, 1, 0x05003d16, devInfo)
					return
				}
				hdrLen := 32
				if frame[5] == 1 {
					hdrLen = 48
				}
				payload := frame[hdrLen:]
				switch cmd {
				case hik8000.CmdLogout:
					writeResp(c, 0, 1, 0, nil)
				case hik8000.CmdGetCCDParamCfg:
					if len(payload) != 0 {
						writeResp(c, 0, 14, 0, nil)
						return
					}
					mu.Lock()
					out := append([]byte(nil), ccdBuf[:]...)
					mu.Unlock()
					writeResp(c, 0, 1, 0, out)
				case hik8000.CmdSetCCDParamCfg:
					if len(payload) != hik8000.CCDParamCfgSize {
						writeResp(c, 0, 14, 0, nil)
						return
					}
					mu.Lock()
					copy(ccdBuf[:], payload)
					mu.Unlock()
					writeResp(c, 0, 1, 0, nil)
				default:
					writeResp(c, 0, 13, 0, nil)
				}
			}(conn)
		}
	}()

	restoreDial := camera.SetHik8000DialFuncForTest(func(ctx context.Context, _ string, _ bool) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
	})
	defer restoreDial()

	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	if err := inv.Upsert(config.Device{
		ID:       "ezviz-sched-1",
		Name:     "Bàn 01 EZVIZ",
		Host:     "127.0.0.1",
		Port:     8000,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: testFixtureCred,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	cases := []struct {
		mode       int
		wantWireFT uint8
	}{
		{DayNightFullColor, hik8000.CCDDayNightDay},
		{DayNightBlackWhite, hik8000.CCDDayNightNight},
		{DayNightAuto, hik8000.CCDDayNightAuto},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	for _, tc := range cases {
		act := &PictureDayNightAction{
			DeviceIDs:       []string{"ezviz-sched-1"},
			Channel:         0,
			DayNightColor:   tc.mode,
			SupplementLight: "auto",
		}
		summary, err := act.Execute(ctx, inv, 5*time.Second)
		if err != nil {
			t.Fatalf("Execute(mode=%d) failed: summary=%q err=%v", tc.mode, summary, err)
		}
		mu.Lock()
		gotFT := ccdBuf[0x48]
		gotMirror := ccdBuf[0x76]
		mu.Unlock()
		if gotFT != tc.wantWireFT {
			t.Fatalf("mode=%d: wire DayNightFilterType=%d, want %d", tc.mode, gotFT, tc.wantWireFT)
		}
		if gotMirror != hik8000.CCDMirrorCenter {
			t.Fatalf("mode=%d: ceiling flip clobbered: got %d, want 3", tc.mode, gotMirror)
		}
	}
}
