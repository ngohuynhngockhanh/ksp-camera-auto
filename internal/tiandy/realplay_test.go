package tiandy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

func setRealPlayTestCred(opts *RealPlayOptions, cred string) {
	opts.Password = cred
}

// buildTestSFrame builds one Tiandy S_FrameHeader (32B) + video + audio blocks + optional trailer.
func buildTestSFrame(frameType byte, frameNo, tsMs uint32, video []byte, audioBlocks [][]byte, audioCh uint16, trailer []byte) []byte {
	var afsz uint16
	if len(audioBlocks) > 0 {
		afsz = uint16(len(audioBlocks[0]))
	}
	fsize := uint32(sFrameHeaderLen + len(video))
	for _, ab := range audioBlocks {
		fsize += uint32(len(ab))
	}
	buf := make([]byte, int(fsize)+len(trailer))
	copy(buf[0:4], nvssFrameMagic)
	binary.LittleEndian.PutUint32(buf[4:8], fsize)
	buf[8] = frameType
	binary.LittleEndian.PutUint32(buf[12:16], frameNo)
	binary.LittleEndian.PutUint32(buf[16:20], tsMs)
	binary.LittleEndian.PutUint32(buf[20:24], uint32(len(video)))
	binary.LittleEndian.PutUint16(buf[24:26], uint16(len(audioBlocks)))
	binary.LittleEndian.PutUint16(buf[26:28], afsz)
	binary.LittleEndian.PutUint16(buf[28:30], audioCh)
	off := sFrameHeaderLen
	copy(buf[off:], video)
	off += len(video)
	for _, ab := range audioBlocks {
		copy(buf[off:], ab)
		off += len(ab)
	}
	copy(buf[off:], trailer)
	return buf
}

// encodeTestNVSSData wraps raw stream bytes into 0xF9EAF5F1 data packet(s) with
// the live "NVS\x00" + 4B reversed IP prefix, chunked to chunkSize bytes.
func encodeTestNVSSData(stream []byte, chunkSize int) []byte {
	if chunkSize <= 0 {
		chunkSize = 1024
	}
	var out []byte
	var seq uint32 = 1
	for len(stream) > 0 {
		n := len(stream)
		if n > chunkSize {
			n = chunkSize
		}
		chunk := stream[:n]
		stream = stream[n:]

		body := make([]byte, 8+len(chunk))
		copy(body[0:4], []byte{'N', 'V', 'S', 0x00})
		copy(body[4:8], []byte{1, 0, 0, 127}) // reversed 127.0.0.1
		copy(body[8:], chunk)

		hdr := make([]byte, nvssHeaderLen)
		binary.LittleEndian.PutUint32(hdr[0:4], nvssMagicData)
		binary.LittleEndian.PutUint32(hdr[4:8], seq)
		copy(hdr[8:12], []byte{127, 0, 0, 1})
		binary.LittleEndian.PutUint16(hdr[14:16], uint16(nvssHeaderLen+len(body)))
		binary.LittleEndian.PutUint32(hdr[16:20], 1)
		seq++

		out = append(out, hdr...)
		out = append(out, body...)
	}
	return out
}

func makeHisiliconAudioBlock(pcm []byte) []byte {
	out := make([]byte, 4+len(pcm))
	out[0] = 0x00
	out[1] = 0x01
	binary.LittleEndian.PutUint16(out[2:4], uint16(len(pcm)/2))
	copy(out[4:], pcm)
	return out
}

func TestOpenRealPlayH265TwoStepLoginAudioAndForceIFrame(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	// Non-UTF-8 raw binary 8-byte challenge salt matching live 10.1.1.219 capture!
	rawCryptKey := []byte{0x0E, 0x95, 0x16, 0x6B, 0x17, 0x0F, 0x0F, 0x0F}
	b64CryptKey := base64.StdEncoding.EncodeToString(rawCryptKey)

	uSum := md5.Sum(append([]byte(strings.ToLower(testFixtureUser)), rawCryptKey...))
	pSum := md5.Sum(append([]byte(testFixtureCred), rawCryptKey...))
	wantHU := base64.StdEncoding.EncodeToString(uSum[:])
	wantHP := base64.StdEncoding.EncodeToString(pSum[:])

	// Build realistic live Tiandy H.265 stream:
	//  - Frame 1 (P-frame): HEVC Prefix SEI 0x4E 0x01 "TDST" + TRAIL_R 0x02 0x01 + 2x 324B Hisi G.711A + live 4B trailer
	//  - Frame 2 (I-frame): HEVC Prefix SEI "TDST" + VPS (0x40) + SPS (0x42) + PPS (0x44) + IDR_W_RADL (0x26) + 1x 324B Hisi G.711A + 8B FEOF trailer
	tdstSEI := []byte{0x00, 0x00, 0x00, 0x01, 0x4E, 0x01, 0xF0, 0x10, 'T', 'D', 'S', 'T', 0x01, 0x00, 0x08, 0x00}
	hevcP := append(append([]byte(nil), tdstSEI...), []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0xD0, 0x00, 0xAA, 0xBB}...)
	hevcI := append(append([]byte(nil), tdstSEI...),
		0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0xC1, 0x72,
		0x00, 0x00, 0x00, 0x01, 0x26, 0x01, 0xAF, 0x11, 0x22, 0x33,
	)

	audioPCM1 := bytes.Repeat([]byte{0xD5}, 320)
	audioPCM2 := bytes.Repeat([]byte{0x55}, 320)
	audioPCM3 := bytes.Repeat([]byte{0xAA}, 320)

	f1Trailer := []byte{0x00, 0x00, 0x92, 0x02}
	f2Trailer := []byte{'F', 'E', 'O', 'F', 0x00, 0x00, 0x44, 0x01}

	rawStream := append(
		buildTestSFrame(1, 100, 5000, hevcP, [][]byte{makeHisiliconAudioBlock(audioPCM1), makeHisiliconAudioBlock(audioPCM2)}, 1, f1Trailer),
		buildTestSFrame(0, 101, 5040, hevcI, [][]byte{makeHisiliconAudioBlock(audioPCM3)}, 1, f2Trailer)...,
	)
	// Fragment across small 117-byte data packets to stress cross-packet S_FrameHeader + trailer assembly!
	wireData := encodeTestNVSSData(rawStream, 117)

	var (
		mu              sync.Mutex
		step1Count      atomic.Int32
		step2Count      atomic.Int32
		connectChan     string
		connectCmdID    string
		forceIFrameCmds [][]string
		heartbeatCount  atomic.Int32
	)

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				for {
					magic, body, err := readNVSSPacket(br)
					if err != nil {
						return
					}
					if magic != nvssMagicCmd {
						continue
					}
					if len(body) == 0 {
						heartbeatCount.Add(1)
						// Echo heartbeat + unsolicited alarm to verify drain loop never deadlocks.
						_, _ = conn.Write(encodeNVSSCmd(0, nil))
						_, _ = conn.Write(encodeNVSSCmd(1, []string{host, "PROXY", "INNER", "ALARM", "VIDEOLOST", "0", "0"}))
						continue
					}
					for _, parts := range parseNVSSCommands(body) {
						switch {
						case len(parts) >= 11 && parts[2] == "USER" && parts[3] == "LOGON" && parts[9] == "805306367":
							step1Count.Add(1)
							reply := []string{host, "IP", "INNER", "USER", "LOGONFAILED", "3", "1", "1", b64CryptKey, "0", "0"}
							_, _ = conn.Write(encodeNVSSCmd(1, reply))
							return

						case len(parts) >= 11 && parts[2] == "USER" && parts[3] == "LOGON" && parts[9] == "1":
							if parts[4] != wantHU || parts[5] != wantHP {
								reply := []string{host, "IP", "INNER", "USER", "LOGONFAILED", "1", "1", "1", b64CryptKey, "0", "0"}
								_, _ = conn.Write(encodeNVSSCmd(1, reply))
								return
							}
							step2Count.Add(1)
							// Mix unprefixed ("INNER ...") and prefixed ("<ip> IP INNER ...") commands like live 10.1.1.219!
							multi := strings.Join([]string{
								strings.Join([]string{"INNER", "PARAGET", "NVSTYPE", "1"}, "\t"),
								strings.Join([]string{"INNER", "PARAGET", "AUDIOCODER", "1"}, "\t"),
								strings.Join([]string{host, "IP", "INNER", "PARAGET", "VENCTYPE", "3", "3"}, "\t"),
								strings.Join([]string{"INNER", "CMDID", "54"}, "\t"),
								strings.Join([]string{"INNER", "LOGON", "CHANNELDATA", "FINISHED"}, "\t"),
								strings.Join([]string{"INNER", "LOGON", "FINISHED"}, "\t"),
							}, "\n\n\n") + "\n\n\n"
							pkt := make([]byte, nvssHeaderLen+len(multi))
							binary.LittleEndian.PutUint32(pkt[0:4], nvssMagicCmd)
							binary.LittleEndian.PutUint16(pkt[4:6], 2)
							binary.LittleEndian.PutUint16(pkt[6:8], uint16(len(pkt)))
							binary.LittleEndian.PutUint32(pkt[16:20], uint32(len(multi)))
							copy(pkt[nvssHeaderLen:], multi)
							_, _ = conn.Write(pkt)

						case len(parts) >= 7 && parts[2] == "INNER" && parts[3] == "CONNECT":
							mu.Lock()
							connectChan = parts[4]
							connectCmdID = parts[6]
							mu.Unlock()
							_, _ = conn.Write(wireData)
							// Keep data connection open until client closes.
							_, _ = io.Copy(io.Discard, br)
							return

						case len(parts) >= 7 && parts[1] == "PROXY" && parts[2] == "CMD" && parts[3] == "FORCE_IFRAME":
							mu.Lock()
							cp := append([]string(nil), parts...)
							forceIFrameCmds = append(forceIFrameCmds, cp)
							mu.Unlock()
						}
					}
				}
			}(c)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := RealPlayOptions{
		Host:              host,
		Port:              port,
		Username:          testFixtureUser,
		Timeout:           3 * time.Second,
		HeartbeatInterval: 35 * time.Millisecond,
		ReadIdleTimeout:   3 * time.Second,
	}
	setRealPlayTestCred(&opts, testFixtureCred)

	// Open channel0=0, stream=1 (Sub stream -> realChan = 1*1 + 0 = 1).
	sess, err := OpenRealPlay(ctx, opts, 0, 1)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}
	defer sess.Close()

	if sess.Port() != port || sess.CmdID() != "54" || sess.ChannelCount() != 1 || sess.RealChannel() != 1 {
		t.Fatalf("unexpected session metadata: port=%d cmdID=%q chanNum=%d realChan=%d",
			sess.Port(), sess.CmdID(), sess.ChannelCount(), sess.RealChannel())
	}

	// Expect 5 frames in exact order:
	//  0: Video P-frame (H.265, NOT misclassified despite "TDST" SEI)
	//  1: Audio G.711A block 1 (320B stripped Hisilicon header, ts=5000)
	//  2: Audio G.711A block 2 (320B stripped Hisilicon header, ts=5040)
	//  3: Video I-frame (H.265, IsKeyframe=true, ts=5040)
	//  4: Audio G.711A block 3 (320B stripped Hisilicon header, ts=5040)
	frames := make([]dahua.MediaFrame, 0, 5)
	for i := 0; i < 5; i++ {
		f, err := sess.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("ReadFrame[%d]: %v", i, err)
		}
		frames = append(frames, f)
	}

	if frames[0].Kind != dahua.FrameVideo || frames[0].Codec != dahua.CodecH265 || frames[0].IsKeyframe || !bytes.Equal(frames[0].Payload, hevcP) {
		t.Fatalf("frame[0] mismatch: kind=%v codec=%v key=%v len=%d", frames[0].Kind, frames[0].Codec, frames[0].IsKeyframe, len(frames[0].Payload))
	}
	if frames[1].Kind != dahua.FrameAudio || frames[1].Codec != dahua.CodecG711A || frames[1].TimestampMs != 5000 || !bytes.Equal(frames[1].Payload, audioPCM1) {
		t.Fatalf("frame[1] mismatch: kind=%v codec=%v ts=%d len=%d", frames[1].Kind, frames[1].Codec, frames[1].TimestampMs, len(frames[1].Payload))
	}
	if frames[2].Kind != dahua.FrameAudio || frames[2].Codec != dahua.CodecG711A || frames[2].TimestampMs != 5040 || !bytes.Equal(frames[2].Payload, audioPCM2) {
		t.Fatalf("frame[2] mismatch: kind=%v codec=%v ts=%d len=%d", frames[2].Kind, frames[2].Codec, frames[2].TimestampMs, len(frames[2].Payload))
	}
	if frames[3].Kind != dahua.FrameVideo || frames[3].Codec != dahua.CodecH265 || !frames[3].IsKeyframe || !bytes.Equal(frames[3].Payload, hevcI) {
		t.Fatalf("frame[3] mismatch: kind=%v codec=%v key=%v len=%d", frames[3].Kind, frames[3].Codec, frames[3].IsKeyframe, len(frames[3].Payload))
	}
	if frames[4].Kind != dahua.FrameAudio || frames[4].Codec != dahua.CodecG711A || !bytes.Equal(frames[4].Payload, audioPCM3) {
		t.Fatalf("frame[4] mismatch: kind=%v codec=%v len=%d", frames[4].Kind, frames[4].Codec, len(frames[4].Payload))
	}
	if sess.DemuxerStats() != 0 {
		t.Fatalf("expected 0 spurious resync bytes on clean 4B/FEOF trailers, got %d", sess.DemuxerStats())
	}

	// Explicit MakeKeyFrame + allow heartbeat ticker to fire at least once.
	if err := sess.MakeKeyFrame(); err != nil {
		t.Fatalf("MakeKeyFrame: %v", err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		fc := len(forceIFrameCmds)
		mu.Unlock()
		if fc >= 2 && heartbeatCount.Load() >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Idempotent second Close().
	if err := sess.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := sess.MakeKeyFrame(); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("MakeKeyFrame after Close = %v, want ErrSessionClosed", err)
	}

	if step1Count.Load() != 1 || step2Count.Load() != 1 {
		t.Fatalf("expected 2-step login (1+1), got step1=%d step2=%d", step1Count.Load(), step2Count.Load())
	}
	if heartbeatCount.Load() < 1 {
		t.Fatalf("expected >= 1 background heartbeat packet, got %d", heartbeatCount.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if connectChan != "1" || connectCmdID != "54" {
		t.Fatalf("CONNECT = (chan=%q cmdID=%q), want (1, 54)", connectChan, connectCmdID)
	}
	if len(forceIFrameCmds) < 2 {
		t.Fatalf("expected >= 2 FORCE_IFRAME commands (auto on CONNECT + explicit MakeKeyFrame), got %d", len(forceIFrameCmds))
	}
	for i, cmd := range forceIFrameCmds {
		if len(cmd) != 7 || cmd[1] != "PROXY" || cmd[2] != "CMD" || cmd[3] != "FORCE_IFRAME" || cmd[4] != "1" || cmd[6] != "\x08" {
			t.Fatalf("forceIFrameCmds[%d] = %q, unexpected format", i, cmd)
		}
	}
}

func TestOpenRealPlayDirectLoginNVRChannelAndPortFallback(t *testing.T) {
	// Emulates an older 16-ch Tiandy NVR listening ONLY on port 3000 (3001 refused)
	// that skips Step 1 challenge and returns direct INNER LOGON FINISHED with H.264 + G.711U.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	mockAddr := ln.Addr().String()

	h264IDR := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1E,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x21,
	}
	g711u := bytes.Repeat([]byte{0x7F}, 160)
	wireData := encodeTestNVSSData(
		buildTestSFrame(0, 1, 1000, h264IDR, [][]byte{makeHisiliconAudioBlock(g711u)}, 1, nil),
		256,
	)

	var (
		mu          sync.Mutex
		dialedPorts []string
		gotRealChan string
	)

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				for {
					magic, body, err := readNVSSPacket(br)
					if err != nil {
						return
					}
					if magic != nvssMagicCmd || len(body) == 0 {
						continue
					}
					for _, parts := range parseNVSSCommands(body) {
						if len(parts) >= 4 && parts[2] == "USER" && parts[3] == "LOGON" {
							_, _ = conn.Write(encodeNVSSCmd(1, []string{"INNER", "PARAGET", "NVSTYPE", "16"}))
							_, _ = conn.Write(encodeNVSSCmd(2, []string{"INNER", "PARAGET", "AUDIOCODER", "2"}))
							_, _ = conn.Write(encodeNVSSCmd(3, []string{"INNER", "PARAGET", "VENCTYPE", "1"}))
							_, _ = conn.Write(encodeNVSSCmd(4, []string{"INNER", "CMDID", "9"}))
							_, _ = conn.Write(encodeNVSSCmd(5, []string{"INNER", "LOGON", "FINISHED"}))
						} else if len(parts) >= 7 && parts[2] == "INNER" && parts[3] == "CONNECT" {
							mu.Lock()
							gotRealChan = parts[4]
							mu.Unlock()
							_, _ = conn.Write(wireData)
							_, _ = io.Copy(io.Discard, br)
							return
						}
					}
				}
			}(c)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	opts := RealPlayOptions{
		Host:     "10.20.30.40",
		Port:     0, // triggers 3001 -> 3000 fallback
		Username: testFixtureUser,
		Timeout:  3 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, p, _ := net.SplitHostPort(addr)
			mu.Lock()
			dialedPorts = append(dialedPorts, p)
			mu.Unlock()
			if p == "3001" {
				return nil, errors.New("connection refused on :3001")
			}
			var d net.Dialer
			return d.DialContext(ctx, network, mockAddr)
		},
	}
	setRealPlayTestCred(&opts, testFixtureCred)

	// NVR 16ch: channel0=3 (Ch4), stream=1 (Sub1) -> realChan = 1*16 + 3 = 19.
	sess, err := OpenRealPlay(ctx, opts, 3, 1)
	if err != nil {
		t.Fatalf("OpenRealPlay fallback: %v", err)
	}
	defer sess.Close()

	if sess.Port() != FallbackSDKPort || sess.ChannelCount() != 16 || sess.RealChannel() != 19 {
		t.Fatalf("unexpected session: port=%d chanNum=%d realChan=%d", sess.Port(), sess.ChannelCount(), sess.RealChannel())
	}

	vf, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame video: %v", err)
	}
	if vf.Kind != dahua.FrameVideo || vf.Codec != dahua.CodecH264 || !vf.IsKeyframe || vf.Channel != 3 {
		t.Fatalf("unexpected H.264 frame: %+v", vf)
	}
	af, err := sess.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame audio: %v", err)
	}
	if af.Kind != dahua.FrameAudio || af.Codec != dahua.CodecG711U || !bytes.Equal(af.Payload, g711u) {
		t.Fatalf("unexpected G.711U audio frame: kind=%v codec=%v len=%d", af.Kind, af.Codec, len(af.Payload))
	}

	mu.Lock()
	defer mu.Unlock()
	if gotRealChan != "19" {
		t.Fatalf("wire realChan = %q, want 19", gotRealChan)
	}
	if len(dialedPorts) < 3 || dialedPorts[0] != "3001" || dialedPorts[1] != "3000" || dialedPorts[2] != "3000" {
		t.Fatalf("expected dial sequence [3001, 3000, 3000], got %v", dialedPorts)
	}
}

func TestOpenRealPlayAuthFailureAndLockDoNotFallbackPort(t *testing.T) {
	cases := []struct {
		name     string
		failCode string
		wantErr  error
	}{
		{"bad_creds", "1", ErrAuthFailed},
		{"account_locked", "4", ErrAccountLocked},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			defer ln.Close()
			mockAddr := ln.Addr().String()

			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					go func(conn net.Conn) {
						defer conn.Close()
						br := bufio.NewReader(conn)
						_, body, err := readNVSSPacket(br)
						if err != nil || len(body) == 0 {
							return
						}
						reply := []string{"10.0.0.1", "IP", "INNER", "USER", "LOGONFAILED", tc.failCode, "1", "1", "", "0", "0"}
						_, _ = conn.Write(encodeNVSSCmd(1, reply))
					}(c)
				}
			}()

			var dialCount atomic.Int32
			opts := RealPlayOptions{
				Host:     "10.0.0.1",
				Port:     0,
				Username: testFixtureUser,
				Timeout:  3 * time.Second,
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					dialCount.Add(1)
					var d net.Dialer
					return d.DialContext(ctx, network, mockAddr)
				},
			}
			setRealPlayTestCred(&opts, testFixtureCred)

			_, err = OpenRealPlay(context.Background(), opts, 0, 0)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("OpenRealPlay err = %v, want %v", err, tc.wantErr)
			}
			if dialCount.Load() != 1 {
				t.Fatalf("expected 1 dial (no fallback on auth/lock error), got %d", dialCount.Load())
			}
		})
	}
}

func TestNVSSDemuxerADTSAACResyncAndTimestampRollover(t *testing.T) {
	d := NewNVSSDemuxer(0, dahua.CodecUnknown, dahua.CodecUnknown)

	// 1. Prepend junk containing a false-positive 00 00 00 02 magic with invalid size.
	junk := []byte{0xDE, 0xAD, 0x00, 0x00, 0x00, 0x02, 0xFF, 0xFF, 0xFF, 0xFF, 0xBE, 0xEF}

	// 2. HEVC IDR_N_LP (0x28 0x01, whose low 5 bits == 8 = H.264 PPS!) must NOT be misclassified as H.264!
	hevcIDRNLP := []byte{
		0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x28, 0x01, 0xAF, 0x99,
	}
	// Valid 11-byte ADTS AAC frame (16 kHz index=8, mono ch=1, frameLen=11).
	adtsAAC := []byte{0xFF, 0xF1, 0x60, 0x40, 0x01, 0x7F, 0xFC, 0x21, 0x10, 0x04, 0x60}

	f1 := buildTestSFrame(0, 1, 0xFFFFFFF0, hevcIDRNLP, [][]byte{adtsAAC}, 1, []byte{'F', 'E', 'O', 'F', 0, 0, 0, 0})
	// Next frame wraps 32-bit ms timestamp across 0 (+40ms -> 0x00000018).
	hevcP := []byte{0x00, 0x00, 0x00, 0x01, 0x4E, 0x01, 0x05, 0x04, 'T', 'D', 'S', 'T', 0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0x55}
	f2 := buildTestSFrame(1, 2, 0x00000018, hevcP, nil, 1, nil)

	stream := append(append(junk, f1...), f2...)
	var all []dahua.MediaFrame
	// Feed 7 bytes at a time to verify incremental reassembly across every boundary.
	for i := 0; i < len(stream); i += 7 {
		end := i + 7
		if end > len(stream) {
			end = len(stream)
		}
		all = append(all, d.Feed(stream[i:end])...)
	}

	if len(all) != 3 {
		t.Fatalf("got %d frames, want 3 (video1, aac1, video2)", len(all))
	}
	if all[0].Kind != dahua.FrameVideo || all[0].Codec != dahua.CodecH265 || !all[0].IsKeyframe {
		t.Fatalf("frame[0] = %+v, want H.265 keyframe", all[0])
	}
	if all[1].Kind != dahua.FrameAudio || all[1].Codec != dahua.CodecAAC || all[1].SampleRate != 16000 || all[1].Channels != 1 || !bytes.Equal(all[1].Payload, adtsAAC) {
		t.Fatalf("frame[1] = kind=%v codec=%v sr=%d ch=%d len=%d, want ADTS AAC 16kHz mono", all[1].Kind, all[1].Codec, all[1].SampleRate, all[1].Channels, len(all[1].Payload))
	}
	if all[2].Kind != dahua.FrameVideo || all[2].Codec != dahua.CodecH265 || all[2].IsKeyframe {
		t.Fatalf("frame[2] = %+v, want H.265 P-frame", all[2])
	}
	if delta := all[2].TimestampMs - all[0].TimestampMs; delta != 40 {
		t.Fatalf("32-bit rollover timestamp delta = %dms, want 40ms (t0=%d t2=%d)", delta, all[0].TimestampMs, all[2].TimestampMs)
	}
	if d.ResyncBytes() == 0 {
		t.Fatalf("expected non-zero ResyncBytes after leading junk")
	}
}

func TestOpenRealPlayContextCancelAndConcurrentClose(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				for {
					magic, body, err := readNVSSPacket(br)
					if err != nil {
						return
					}
					if magic != nvssMagicCmd || len(body) == 0 {
						continue
					}
					for _, parts := range parseNVSSCommands(body) {
						if len(parts) >= 4 && parts[2] == "USER" && parts[3] == "LOGON" {
							_, _ = conn.Write(encodeNVSSCmd(1, []string{"INNER", "CMDID", "7"}))
							_, _ = conn.Write(encodeNVSSCmd(2, []string{"INNER", "LOGON", "FINISHED"}))
						} else if len(parts) >= 4 && parts[2] == "INNER" && parts[3] == "CONNECT" {
							// Hold data socket silent to test ReadFrame(ctx) cancellation.
							_, _ = io.Copy(io.Discard, br)
							return
						}
					}
				}
			}(c)
		}
	}()

	opts := RealPlayOptions{
		Host:              host,
		Port:              port,
		Username:          testFixtureUser,
		Timeout:           3 * time.Second,
		HeartbeatInterval: 20 * time.Millisecond,
		ReadIdleTimeout:   5 * time.Second,
	}
	setRealPlayTestCred(&opts, testFixtureCred)

	sess, err := OpenRealPlay(context.Background(), opts, 0, 0)
	if err != nil {
		t.Fatalf("OpenRealPlay: %v", err)
	}

	readCtx, readCancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer readCancel()
	if _, err := sess.ReadFrame(readCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on silent stream, got %v", err)
	}

	// Stress concurrent MakeKeyFrame + Close under -race.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = sess.MakeKeyFrame()
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = sess.Close()
	}()
	wg.Wait()
}

func TestNVSSDemuxerBackwardsTimestampAndIRAPKeyframes(t *testing.T) {
	d := NewNVSSDemuxer(0, dahua.CodecH265, dahua.CodecG711A)

	hevcCRA := []byte{0x00, 0x00, 0x00, 0x01, 0x2A, 0x01, 0xAF, 0x11} // HEVC CRA_NUT (type 21)
	hevcP := []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0xD0, 0x22}

	// Sequence at 20fps (50ms): 1000, 1050, 1050 (dup), 500 (-550ms NTP step back), 200000 (huge jump), 200050.
	// Note frameType=1 on CRA frame proves classifyAnnexB detects HEVC CRA_NUT (type 21) as IsKeyframe!
	stream := bytes.Join([][]byte{
		buildTestSFrame(1, 1, 1000, hevcCRA, nil, 1, nil),
		buildTestSFrame(1, 2, 1050, hevcP, nil, 1, nil),
		buildTestSFrame(1, 3, 1050, hevcP, nil, 1, nil),
		buildTestSFrame(1, 4, 500, hevcP, nil, 1, nil),
		buildTestSFrame(1, 5, 200000, hevcP, nil, 1, nil),
		buildTestSFrame(1, 6, 200050, hevcP, nil, 1, nil),
	}, nil)

	frames := d.Feed(stream)
	if len(frames) != 6 {
		t.Fatalf("got %d frames, want 6", len(frames))
	}
	if !frames[0].IsKeyframe {
		t.Fatal("expected HEVC CRA_NUT (type 21) to be classified as IsKeyframe=true")
	}
	if frames[1].IsKeyframe {
		t.Fatal("expected HEVC TRAIL_R (type 1) to be classified as IsKeyframe=false")
	}
	// Verify strict monotonic increasing timestamps with 50ms fallback step on dup/backwards/jump.
	wantTS := []int64{1000, 1050, 1100, 1150, 1200, 1250}
	for i, want := range wantTS {
		if frames[i].TimestampMs != want {
			t.Fatalf("frame[%d].TimestampMs = %d, want %d (all=%v)",
				i, frames[i].TimestampMs, want,
				[]int64{frames[0].TimestampMs, frames[1].TimestampMs, frames[2].TimestampMs, frames[3].TimestampMs, frames[4].TimestampMs, frames[5].TimestampMs})
		}
	}
}
