package livehub

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
)

const (
	tiandyLiveTestUser = "admin"
	tiandyLiveTestCred = "tiandy-livehub-fixture-cred"
)

func setTiandyRealPlayTestCred(o *tiandy.RealPlayOptions, cred string) {
	o.Password = cred
}

func startMockTiandyNVSSServer(t *testing.T, streamBytes []byte) (string, int, *atomic.Int32, *atomic.Int32, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	rawKey := []byte{0x0E, 0x95, 0x16, 0x6B, 0x17, 0x0F, 0x0F, 0x0F}
	b64Key := base64.StdEncoding.EncodeToString(rawKey)
	uSum := md5.Sum(append([]byte(strings.ToLower(tiandyLiveTestUser)), rawKey...))
	pSum := md5.Sum(append([]byte(tiandyLiveTestCred), rawKey...))
	wantHU := base64.StdEncoding.EncodeToString(uSum[:])
	wantHP := base64.StdEncoding.EncodeToString(pSum[:])

	var forceIFrames atomic.Int32
	var connectedRealChan atomic.Int32
	connectedRealChan.Store(-1)

	encodeCmd := func(seq uint16, fields []string) []byte {
		var payload []byte
		if len(fields) > 0 {
			payload = []byte(strings.Join(fields, "\t") + "\n\n\n")
		}
		pkt := make([]byte, 20+len(payload))
		binary.LittleEndian.PutUint32(pkt[0:4], 0xF5EAF5F1)
		binary.LittleEndian.PutUint16(pkt[4:6], seq)
		binary.LittleEndian.PutUint16(pkt[6:8], uint16(len(pkt)))
		binary.LittleEndian.PutUint32(pkt[16:20], uint32(len(payload)))
		copy(pkt[20:], payload)
		return pkt
	}
	encodeData := func(raw []byte) []byte {
		body := make([]byte, 8+len(raw))
		copy(body[0:4], []byte{'N', 'V', 'S', 0x00})
		copy(body[4:8], []byte{1, 0, 0, 127})
		copy(body[8:], raw)
		pkt := make([]byte, 20+len(body))
		binary.LittleEndian.PutUint32(pkt[0:4], 0xF9EAF5F1)
		binary.LittleEndian.PutUint32(pkt[4:8], 1)
		binary.LittleEndian.PutUint16(pkt[14:16], uint16(len(pkt)))
		binary.LittleEndian.PutUint32(pkt[16:20], 1)
		copy(pkt[20:], body)
		return pkt
	}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				var hdr [20]byte
				for {
					if _, err := io.ReadFull(br, hdr[:]); err != nil {
						return
					}
					if binary.LittleEndian.Uint32(hdr[0:4]) != 0xF5EAF5F1 {
						return
					}
					totalLen := int(binary.LittleEndian.Uint16(hdr[6:8]))
					if totalLen < 20 {
						return
					}
					plen := totalLen - 20
					if plen == 0 {
						_, _ = conn.Write(encodeCmd(0, nil))
						continue
					}
					body := make([]byte, plen)
					if _, err := io.ReadFull(br, body); err != nil {
						return
					}
					for _, seg := range strings.Split(string(body), "\n\n\n") {
						seg = strings.TrimSpace(seg)
						if seg == "" {
							continue
						}
						parts := strings.Split(seg, "\t")
						switch {
						case len(parts) >= 11 && parts[2] == "USER" && parts[3] == "LOGON" && parts[9] == "805306367":
							_, _ = conn.Write(encodeCmd(1, []string{host, "IP", "INNER", "USER", "LOGONFAILED", "3", "1", "1", b64Key, "0", "0"}))
							return
						case len(parts) >= 11 && parts[2] == "USER" && parts[3] == "LOGON" && parts[9] == "1":
							if parts[4] != wantHU || parts[5] != wantHP {
								_, _ = conn.Write(encodeCmd(1, []string{host, "IP", "INNER", "USER", "LOGONFAILED", "1", "1", "1", b64Key, "0", "0"}))
								return
							}
							_, _ = conn.Write(encodeCmd(2, []string{"INNER", "PARAGET", "NVSTYPE", "1"}))
							_, _ = conn.Write(encodeCmd(3, []string{"INNER", "PARAGET", "AUDIOCODER", "1"}))
							_, _ = conn.Write(encodeCmd(4, []string{host, "IP", "INNER", "PARAGET", "VENCTYPE", "1", "1"}))
							_, _ = conn.Write(encodeCmd(5, []string{"INNER", "CMDID", "77"}))
							_, _ = conn.Write(encodeCmd(6, []string{"INNER", "LOGON", "FINISHED"}))
						case len(parts) >= 7 && parts[2] == "INNER" && parts[3] == "CONNECT":
							rc, _ := strconv.Atoi(parts[4])
							connectedRealChan.Store(int32(rc))
							if _, err := conn.Write(encodeData(streamBytes)); err != nil {
								return
							}
							// Continue streaming periodic frames (like a real 25fps camera) until
							// client disconnects so Hub subscribers attaching after dial still
							// receive live G.711A sidecar frames deterministically under CPU load.
							done := make(chan struct{})
							defer close(done)
							go func() {
								tkr := time.NewTicker(40 * time.Millisecond)
								defer tkr.Stop()
								for {
									select {
									case <-done:
										return
									case <-tkr.C:
										if _, err := conn.Write(encodeData(streamBytes)); err != nil {
											return
										}
									}
								}
							}()
							_, _ = io.Copy(io.Discard, br)
							return
						case len(parts) >= 7 && parts[1] == "PROXY" && parts[2] == "CMD" && parts[3] == "FORCE_IFRAME":
							forceIFrames.Add(1)
						}
					}
				}
			}(c)
		}
	}()

	return host, port, &forceIFrames, &connectedRealChan, func() { _ = ln.Close() }
}

func buildTiandyTestFrameBytes(frameType byte, frameNo, tsMs uint32, video, hisiAudio []byte) []byte {
	var acnt, afsz uint16
	if len(hisiAudio) > 0 {
		acnt = 1
		afsz = uint16(len(hisiAudio))
	}
	fsize := uint32(32 + len(video) + len(hisiAudio))
	out := make([]byte, fsize)
	copy(out[0:4], []byte{0x00, 0x00, 0x00, 0x02})
	binary.LittleEndian.PutUint32(out[4:8], fsize)
	out[8] = frameType
	binary.LittleEndian.PutUint32(out[12:16], frameNo)
	binary.LittleEndian.PutUint32(out[16:20], tsMs)
	binary.LittleEndian.PutUint32(out[20:24], uint32(len(video)))
	binary.LittleEndian.PutUint16(out[24:26], acnt)
	binary.LittleEndian.PutUint16(out[26:28], afsz)
	binary.LittleEndian.PutUint16(out[28:30], 1)
	copy(out[32:], video)
	copy(out[32+len(video):], hisiAudio)
	return out
}

func TestNewTiandySourceStreamsFramesForwardsKeyFrameAndHubIntegration(t *testing.T) {
	// Valid minimal H.264 Annex-B SPS + PPS + IDR + P-frame + 320B G.711A with Hisilicon 4B header.
	sps := []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x00, 0xA0, 0x47, 0xFE, 0x6A, 0x02, 0x02, 0x02, 0x80, 0x00, 0x00, 0x03, 0x00, 0x80, 0x00}
	pps := []byte{0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80}
	idr := append([]byte{0x00, 0x00, 0x00, 0x01, 0x65}, bytes.Repeat([]byte{0x33}, 32)...)
	pframe := append([]byte{0x00, 0x00, 0x00, 0x01, 0x41}, bytes.Repeat([]byte{0x44}, 16)...)
	keyPayload := append(append(append([]byte(nil), sps...), pps...), idr...)

	pcm := bytes.Repeat([]byte{0xD5}, 320)
	hisiAudio := make([]byte, 4+len(pcm))
	hisiAudio[0] = 0x00
	hisiAudio[1] = 0x01
	binary.LittleEndian.PutUint16(hisiAudio[2:4], uint16(len(pcm)/2))
	copy(hisiAudio[4:], pcm)

	streamBytes := append(
		buildTiandyTestFrameBytes(0, 1, 1000, keyPayload, hisiAudio),
		buildTiandyTestFrameBytes(1, 2, 1040, pframe, nil)...,
	)

	host, port, forceIFrames, realChan, stopSrv := startMockTiandyNVSSServer(t, streamBytes)
	defer stopSrv()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := tiandy.RealPlayOptions{
		Host:     host,
		Port:     port,
		Username: tiandyLiveTestUser,
		Timeout:  3 * time.Second,
	}
	setTiandyRealPlayTestCred(&opts, tiandyLiveTestCred)

	// 1. Direct StreamSource unit check.
	src, err := NewTiandySource(ctx, opts, 0, 1)
	if err != nil {
		t.Fatalf("NewTiandySource: %v", err)
	}
	if got := realChan.Load(); got != 1 {
		t.Fatalf("expected wire realChan=1 (ch=0, sub=1), got %d", got)
	}

	f0, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame video keyframe: %v", err)
	}
	if f0.Kind != dahua.FrameVideo || f0.Codec != dahua.CodecH264 || !f0.IsKeyframe {
		t.Fatalf("unexpected video frame: kind=%v codec=%v key=%v", f0.Kind, f0.Codec, f0.IsKeyframe)
	}
	f1, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame audio: %v", err)
	}
	if f1.Kind != dahua.FrameAudio || f1.Codec != dahua.CodecG711A || !bytes.Equal(f1.Payload, pcm) {
		t.Fatalf("unexpected audio frame: kind=%v codec=%v len=%d", f1.Kind, f1.Codec, len(f1.Payload))
	}
	f2, err := src.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame P-frame: %v", err)
	}
	if f2.Kind != dahua.FrameVideo || f2.IsKeyframe {
		t.Fatalf("unexpected P-frame: kind=%v key=%v", f2.Kind, f2.IsKeyframe)
	}

	if err := src.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && forceIFrames.Load() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if got := forceIFrames.Load(); got < 2 {
		t.Fatalf("expected >= 2 FORCE_IFRAME calls (connect + MakeKeyFrame), got %d", got)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 2. End-to-end Hub fan-out test (fMP4 init + moof/mdat chunk + G.711A sidecar).
	hub := New(func(ctx context.Context, key StreamKey) (StreamSource, error) {
		return NewTiandySource(ctx, opts, key.Channel, key.Stream)
	}, Config{IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	sub, err := hub.Subscribe(ctx, StreamKey{DeviceID: "tiandy-219", Channel: 0, Stream: 1}, ModeFMP4)
	if err != nil {
		t.Fatalf("Hub.Subscribe: %v", err)
	}
	defer sub.Close()

	var sawInit, sawChunk, sawG711A bool
	waitEnd := time.Now().Add(3 * time.Second)
	for !(sawInit && sawChunk && sawG711A) && time.Now().Before(waitEnd) {
		select {
		case pkt, ok := <-sub.Packets():
			if !ok {
				t.Fatalf("viewer channel closed prematurely (init=%v chunk=%v g711a=%v)", sawInit, sawChunk, sawG711A)
			}
			if pkt.IsText || len(pkt.Payload) == 0 {
				continue
			}
			switch pkt.Payload[0] {
			case TagFMP4Init:
				sawInit = true
			case TagFMP4Chunk:
				sawChunk = true
			case TagG711A:
				sawG711A = true
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("timed out waiting for Hub packets (init=%v chunk=%v g711a=%v)", sawInit, sawChunk, sawG711A)
		}
	}
}
