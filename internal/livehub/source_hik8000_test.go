package livehub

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
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

func TestNewHik8000SourceStreamsFramesForwardsKeyFrameAndClosesCleanly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	const (
		user = "admin"
		pass = "TestPass99"
		chal = "LiveHubTestChallengeKey12345678"
		salt = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	)

	var makeKeyFrameCalls atomic.Int32
	var logoutCalls atomic.Int32
	var realPlayChannel atomic.Int32

	// Build a valid minimal MPEG-PS stream with one H.264 IDR keyframe + one P-frame.
	sps := []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x47, 0xFE, 0x6A, 0x02, 0x02, 0x02, 0x80, 0x00, 0x00, 0x03, 0x00, 0x80, 0x00}
	pps := []byte{0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80}
	idr := append([]byte{0x00, 0x00, 0x00, 0x01, 0x65}, bytes.Repeat([]byte{0x33}, 32)...)
	pframe := append([]byte{0x00, 0x00, 0x00, 0x01, 0x41}, bytes.Repeat([]byte{0x44}, 16)...)

	buildPES := func(pts90k uint64, payload []byte) []byte {
		var pts [5]byte
		pts[0] = byte(0x21 | (((pts90k >> 30) & 0x07) << 1))
		pts[1] = byte((pts90k >> 22) & 0xFF)
		pts[2] = byte(0x01 | (((pts90k >> 15) & 0x7F) << 1))
		pts[3] = byte((pts90k >> 7) & 0xFF)
		pts[4] = byte(0x01 | ((pts90k & 0x7F) << 1))
		pesLen := 3 + 5 + len(payload)
		out := make([]byte, 6+pesLen)
		copy(out[0:4], []byte{0x00, 0x00, 0x01, 0xE0})
		binary.BigEndian.PutUint16(out[4:6], uint16(pesLen))
		out[6] = 0x80
		out[7] = 0x80
		out[8] = 5
		copy(out[9:14], pts[:])
		copy(out[14:], payload)
		return out
	}

	var psStream bytes.Buffer
	packHdr := []byte{0x00, 0x00, 0x01, 0xBA, 0x44, 0x00, 0x04, 0x00, 0x04, 0x01, 0x01, 0x89, 0xC3, 0xF8}
	// PSM declaring 0x1B (H.264) on stream 0xE0
	psm := []byte{0x00, 0x00, 0x01, 0xBC, 0x00, 0x0E, 0xE1, 0xFF, 0x00, 0x00, 0x00, 0x04, 0x1B, 0xE0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	keyPayload := append(append(append([]byte(nil), sps...), pps...), idr...)
	psStream.Write(packHdr)
	psStream.Write(psm)
	psStream.Write(buildPES(90000, keyPayload))
	psStream.Write(packHdr)
	psStream.Write(buildPES(93600, pframe))

	writeResp := func(conn net.Conn, status, flags uint32, payload []byte) {
		hdr := make([]byte, 16)
		binary.BigEndian.PutUint32(hdr[0:4], uint32(16+len(payload)))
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
				defer c.Close()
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

				switch cmd {
				case hik8000.CmdLogin:
					chalBlob := append([]byte(base64.StdEncoding.EncodeToString([]byte(chal))), []byte(salt)...)
					writeResp(c, 0x01000064, 0, chalBlob)
					var p2 [16]byte
					if _, err := io.ReadFull(c, p2[:]); err != nil {
						return
					}
					l2 := binary.BigEndian.Uint32(p2[0:4])
					r2 := make([]byte, int(l2)-16)
					if _, err := io.ReadFull(c, r2); err != nil {
						return
					}
					f2 := append(p2[:], r2...)
					h := sha256.Sum256([]byte(user + salt + pass))
					pwHex := hex.EncodeToString(h[:])
					want := make([]byte, 48)
					hu := hmac.New(md5.New, []byte(chal))
					hu.Write([]byte(user))
					copy(want[0:16], hu.Sum(nil))
					hp := hmac.New(md5.New, []byte(chal))
					hp.Write([]byte(pwHex))
					copy(want[32:48], hp.Sum(nil))
					hdrLen := 36
					if f2[5] == 1 {
						hdrLen = 52
					}
					if !bytes.Equal(f2[hdrLen:], want) {
						writeResp(c, 3, 0, nil)
						return
					}
					devInfo := make([]byte, 0x64)
					binary.BigEndian.PutUint32(devInfo[0:4], 0x3333)
					copy(devInfo[4:0x34], "CS-H6c-LIVEHUB-TEST")
					devInfo[0x35] = 1
					devInfo[0x36] = 1
					writeResp(c, 1, 0x05003d16, devInfo)

				case hik8000.CmdRealPlayMain, hik8000.CmdRealPlaySub:
					hdrLen := 32
					if frame[5] == 1 {
						hdrLen = 48
					}
					ch := int32(binary.BigEndian.Uint32(frame[hdrLen : hdrLen+4]))
					realPlayChannel.Store(ch)
					// 52B RealPlay reply: headLen=40 + 40B IMKH (SysFormat=2 MPEG-PS, VideoFmt=1 H.264)
					reply := make([]byte, 52)
					binary.BigEndian.PutUint32(reply[0:4], 40)
					imkh := reply[4:44]
					copy(imkh[0:4], "IMKH")
					binary.LittleEndian.PutUint16(imkh[8:10], 2)  // MPEG-PS
					binary.LittleEndian.PutUint16(imkh[10:12], 1) // H.264
					writeResp(c, 1, 0, reply)
					_, _ = c.Write(psStream.Bytes())
					// Hold open until client closes.
					_, _ = io.Copy(io.Discard, c)

				case hik8000.CmdMakeKeyFrameMain, hik8000.CmdMakeKeyFrameSub:
					makeKeyFrameCalls.Add(1)
					writeResp(c, 1, 0, nil)

				case hik8000.CmdLogout:
					logoutCalls.Add(1)
					writeResp(c, 1, 0, nil)
				}
			}(conn)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	src, err := NewHik8000Source(ctx, hik8000.Options{
		Host:     "127.0.0.1",
		Port:     port,
		AutoTLS:  false,
		Username: user,
		Password: pass,
		Timeout:  3 * time.Second,
	}, 0, 1) // channel=0 (0-based -> Hikvision ch=1), stream=1 (Sub)
	if err != nil {
		t.Fatalf("NewHik8000Source: %v", err)
	}

	if gotCh := realPlayChannel.Load(); gotCh != 1 {
		t.Fatalf("expected 1-based Hikvision channel 1 on wire, got %d", gotCh)
	}

	f, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if f.Kind != dahua.FrameVideo || f.Codec != dahua.CodecH264 || !f.IsKeyframe {
		t.Fatalf("unexpected first frame: kind=%v codec=%v key=%v len=%d", f.Kind, f.Codec, f.IsKeyframe, len(f.Payload))
	}

	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}
	if got := makeKeyFrameCalls.Load(); got != 1 {
		t.Fatalf("expected MakeKeyFrame called once, got %d", got)
	}

	if err := src.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := logoutCalls.Load(); got != 1 {
		t.Fatalf("expected Logout called cleanly on Close(), got %d", got)
	}
}
