package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mpegts"
)

// --- Real FFmpeg Media Fixtures & DHAV Packetizer for Integration Tests ---

type testMediaFixture struct {
	h264AUs    [][]byte
	h265AUs    [][]byte
	adtsFrames [][]byte
}

var (
	testFixtureOnce sync.Once
	testFixtureData testMediaFixture
	testFixtureErr  error
)

func getTestMediaFixture(t *testing.T) testMediaFixture {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	testFixtureOnce.Do(func() {
		var err error
		testFixtureData.h264AUs, err = genTestAnnexB("h264")
		if err != nil {
			testFixtureErr = err
			return
		}
		testFixtureData.h265AUs, err = genTestAnnexB("h265")
		if err != nil {
			testFixtureErr = err
			return
		}
		testFixtureData.adtsFrames, err = genTestADTS()
		if err != nil {
			testFixtureErr = err
			return
		}
	})
	if testFixtureErr != nil {
		t.Fatalf("generate media fixture: %v", testFixtureErr)
	}
	return testFixtureData
}

func genTestAnnexB(codec string) ([][]byte, error) {
	var vCodec, outFmt string
	var extra []string
	if codec == "h264" {
		vCodec, outFmt = "libx264", "h264"
		extra = []string{"-preset", "ultrafast", "-tune", "zerolatency", "-bf", "0", "-g", "15"}
	} else {
		vCodec, outFmt = "libx265", "hevc"
		extra = []string{"-preset", "ultrafast", "-x265-params", "log-level=error:bframes=0:keyint=15:min-keyint=15:repeat-headers=1"}
	}
	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=15:duration=2",
		"-pix_fmt", "yuv420p",
		"-c:v", vCodec,
	}
	args = append(args, extra...)
	args = append(args, "-f", outFmt, "pipe:1")
	cmd := exec.Command("ffmpeg", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg %s: %v (%s)", codec, err, stderr.String())
	}

	isHEVC := codec == "h265"
	nalus := mpegts.SplitAnnexB(stdout.Bytes())
	var aus [][]byte
	var cur []byte
	curHasVCL := false
	flush := func() {
		if len(cur) > 0 && curHasVCL {
			aus = append(aus, append([]byte(nil), cur...))
		}
		cur = cur[:0]
		curHasVCL = false
	}
	for _, nalu := range nalus {
		if len(nalu) == 0 {
			continue
		}
		isParam, isVCL := false, false
		if isHEVC {
			nt := (nalu[0] >> 1) & 0x3F
			if nt == 32 || nt == 33 || nt == 34 || nt == 35 || nt == 39 {
				isParam = true
			} else if nt <= 31 {
				isVCL = true
			}
		} else {
			nt := nalu[0] & 0x1F
			if nt == 6 || nt == 7 || nt == 8 || nt == 9 {
				isParam = true
			} else if nt >= 1 && nt <= 5 {
				isVCL = true
			}
		}
		if curHasVCL && (isParam || isVCL) {
			flush()
		}
		cur = append(cur, 0x00, 0x00, 0x00, 0x01)
		cur = append(cur, nalu...)
		if isVCL {
			curHasVCL = true
		}
	}
	flush()
	return aus, nil
}

func genTestADTS() ([][]byte, error) {
	cmd := exec.Command("ffmpeg",
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000:duration=2",
		"-ac", "1", "-ar", "16000",
		"-c:a", "aac", "-b:a", "32k",
		"-f", "adts", "pipe:1",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg adts: %v (%s)", err, stderr.String())
	}
	data := stdout.Bytes()
	var frames [][]byte
	for off := 0; off+7 <= len(data); {
		if data[off] != 0xFF || (data[off+1]&0xF6) != 0xF0 {
			break
		}
		fl := (int(data[off+3]&0x03) << 11) | (int(data[off+4]) << 3) | (int(data[off+5]) >> 5)
		if fl < 7 || off+fl > len(data) {
			break
		}
		frames = append(frames, append([]byte(nil), data[off:off+fl]...))
		off += fl
	}
	return frames, nil
}

func buildDHAVVideoPacket(ch byte, seq uint32, ptsMs uint16, isKey bool, isHEVC bool, width, height, fps int, payload []byte) []byte {
	codecByte := byte(0x02) // H.264
	if isHEVC {
		codecByte = 0x0C // H.265
	}
	ext := make([]byte, 12)
	ext[0] = 0x81
	ext[2] = codecByte
	ext[3] = byte(fps)
	ext[4] = 0x82
	binary.LittleEndian.PutUint16(ext[8:10], uint16(width))
	binary.LittleEndian.PutUint16(ext[10:12], uint16(height))

	frameType := byte(0xFC)
	if isKey {
		frameType = 0xFD
	}
	return wrapDHAVPacket(frameType, ch, seq, ptsMs, ext, payload)
}

func buildDHAVAudioPacket(ch byte, seq uint32, ptsMs uint16, codecByte byte, srIdx byte, payload []byte) []byte {
	ext := []byte{0x83, 1, codecByte, srIdx}
	return wrapDHAVPacket(0xF0, ch, seq, ptsMs, ext, payload)
}

func wrapDHAVPacket(frameType, ch byte, seq uint32, ptsMs uint16, ext, payload []byte) []byte {
	const stdHdrLen = 24
	const footLen = 8
	frameLen := uint32(stdHdrLen + len(ext) + len(payload) + footLen)
	pkt := make([]byte, frameLen)
	copy(pkt[0:4], []byte("DHAV"))
	pkt[4] = frameType
	pkt[6] = ch
	binary.LittleEndian.PutUint32(pkt[8:12], seq)
	binary.LittleEndian.PutUint32(pkt[12:16], frameLen)
	binary.LittleEndian.PutUint16(pkt[20:22], ptsMs)
	pkt[22] = byte(len(ext))
	var sum byte
	for i := 0; i < stdHdrLen-1; i++ {
		sum += pkt[i]
	}
	pkt[stdHdrLen-1] = sum
	copy(pkt[stdHdrLen:], ext)
	copy(pkt[stdHdrLen+len(ext):], payload)
	foot := pkt[frameLen-footLen:]
	copy(foot[0:4], []byte("dhav"))
	binary.LittleEndian.PutUint32(foot[4:8], frameLen)
	return pkt
}

// --- Fake Multi-Channel Dahua DVRIP NVR Server ---

type fakeDahuaChannelSpec struct {
	title        string
	remoteIP     string
	remoteEnable bool
	videoCodec   string // "h264" or "h265"
	audioMode    string // "aac", "g711a", or "none"
	statusCode   byte   // non-zero => send 0xbc hdr[16]=statusCode immediately
	silent       bool   // true => accept Monitor.General but send zero frames (timeout test)
	maxFrames    int    // >0 => close media socket after sending maxFrames video frames (EOF test)
	loop         bool   // keep streaming until client closes
	frameDelay   time.Duration
}

type fakeDahuaNVRServer struct {
	t         *testing.T
	ln        net.Listener
	fixture       testMediaFixture
	channels      map[int]fakeDahuaChannelSpec
	maxLogins     int
	addObjectIP   string
	addObjectPort int

	mu             sync.Mutex
	loginCount     int
	activeLogins   int
	realPlayOpens  int
	activeStreams  int
	nextConnID     atomic.Uint32
	pendingChannel map[uint32]chan int
	stopCh         chan struct{}
	wg             sync.WaitGroup
}

func newFakeDahuaNVRServer(t *testing.T, fixture testMediaFixture, channels map[int]fakeDahuaChannelSpec) *fakeDahuaNVRServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake NVR: %v", err)
	}
	s := &fakeDahuaNVRServer{
		t:              t,
		ln:             ln,
		fixture:        fixture,
		channels:       channels,
		pendingChannel: make(map[uint32]chan int),
		stopCh:         make(chan struct{}),
	}
	s.nextConnID.Store(1000)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func(conn net.Conn) {
				defer s.wg.Done()
				defer conn.Close()
				s.handleConn(conn)
			}(c)
		}
	}()
	t.Cleanup(func() {
		close(s.stopCh)
		_ = ln.Close()
		s.wg.Wait()
	})
	return s
}

func (s *fakeDahuaNVRServer) hostPort() (string, int) {
	h, ps, _ := net.SplitHostPort(s.ln.Addr().String())
	p, _ := strconv.Atoi(ps)
	return h, p
}

func (s *fakeDahuaNVRServer) stats() (logins, realPlayOpens, activeStreams int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loginCount, s.realPlayOpens, s.activeStreams
}

func readTestDVRIP(conn net.Conn, timeout time.Duration) ([32]byte, []byte, error) {
	var hdr [32]byte
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return hdr, nil, err
	}
	n := binary.LittleEndian.Uint32(hdr[4:8])
	if n == 0 {
		return hdr, nil, nil
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(conn, body); err != nil {
		return hdr, nil, err
	}
	return hdr, body, nil
}

func writeTestF4(conn net.Conn, text string) error {
	b := []byte(text)
	pkt := make([]byte, 32+len(b))
	pkt[0] = 0xf4
	binary.LittleEndian.PutUint32(pkt[4:8], uint32(len(b)))
	copy(pkt[32:], b)
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_, err := conn.Write(pkt)
	return err
}

func parseF4Key(body []byte, key string) string {
	for _, line := range strings.Split(string(body), "\r\n") {
		if v, ok := strings.CutPrefix(line, key+":"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (s *fakeDahuaNVRServer) handleConn(conn net.Conn) {
	hdr, body, err := readTestDVRIP(conn, 5*time.Second)
	if err != nil {
		return
	}
	switch hdr[0] {
	case 0xa0:
		s.handleControl(conn, hdr)
	case 0xf4:
		s.handleMediaSub(conn, body)
	}
}

func (s *fakeDahuaNVRServer) handleControl(conn net.Conn, first [32]byte) {
	if first[1] != 0x01 {
		return
	}
	realm := []byte("Realm:Login to FAKENVR\r\nRandom:424242\r\n\r\n")
	resp := make([]byte, 32+len(realm))
	resp[0] = 0xb0
	binary.LittleEndian.PutUint32(resp[4:8], uint32(len(realm)))
	copy(resp[32:], realm)
	if _, err := conn.Write(resp); err != nil {
		return
	}
	if _, _, err := readTestDVRIP(conn, 5*time.Second); err != nil {
		return
	}

	s.mu.Lock()
	if s.maxLogins > 0 && s.activeLogins >= s.maxLogins {
		s.mu.Unlock()
		fail := make([]byte, 32)
		fail[0] = 0xb0
		fail[8], fail[9] = 0x03, 0x03
		_, _ = conn.Write(fail)
		return
	}
	s.loginCount++
	s.activeLogins++
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.activeLogins--
		s.mu.Unlock()
	}()

	loginOK := make([]byte, 32)
	loginOK[0] = 0xb0
	loginOK[8], loginOK[9], loginOK[10] = 0x00, 0x08, 0x08
	binary.LittleEndian.PutUint32(loginOK[16:20], 0x11223344)
	if _, err := conn.Write(loginOK); err != nil {
		return
	}

	for {
		hdr, body, err := readTestDVRIP(conn, 15*time.Second)
		if err != nil {
			return
		}
		switch hdr[0] {
		case 0xa1:
			echo := make([]byte, 32)
			echo[0] = 0xb1
			_, _ = conn.Write(echo)

		case 0x80:
			// MakeKeyFrame ack ignored gracefully.

		case 0xf6:
			s.handleJSONRPC(conn, body)

		case 0xf4:
			text := string(body)
			tx := parseF4Key(body, "TransactionID")
			switch {
			case strings.Contains(text, "Method:AddObject"):
				cid := s.nextConnID.Add(1)
				s.mu.Lock()
				s.pendingChannel[cid] = make(chan int, 1)
				ip := s.addObjectIP
				port := s.addObjectPort
				s.mu.Unlock()
				if ip == "" {
					ip = "0.0.0.0"
				}
				_ = writeTestF4(conn, fmt.Sprintf("TransactionID:%s\r\nIP:%s\r\nPort:%d\r\nConnectionID:%d\r\n\r\n", tx, ip, port, cid))

			case strings.Contains(text, "Monitor.General"):
				ch, _ := strconv.Atoi(parseF4Key(body, "channel"))
				cid64, _ := strconv.ParseUint(parseF4Key(body, "ConnectionID"), 10, 32)
				cid := uint32(cid64)
				state := parseF4Key(body, "state")
				_ = writeTestF4(conn, fmt.Sprintf("TransactionID:%s\r\nResult:true\r\n\r\n", tx))
				if state == "1" {
					s.mu.Lock()
					s.realPlayOpens++
					chSig := s.pendingChannel[cid]
					s.mu.Unlock()
					if chSig != nil {
						select {
						case chSig <- ch:
						default:
						}
					}
				}

			case strings.Contains(text, "Method:DeleteObject"):
				_ = writeTestF4(conn, fmt.Sprintf("TransactionID:%s\r\nResult:true\r\n\r\n", tx))
			}
		}
	}
}

func (s *fakeDahuaNVRServer) handleJSONRPC(conn net.Conn, body []byte) {
	var req struct {
		ID      int    `json:"id"`
		Session int64  `json:"session"`
		Method  string `json:"method"`
		Params  struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return
	}

	maxCh := 0
	for ch := range s.channels {
		if ch+1 > maxCh {
			maxCh = ch + 1
		}
	}

	resp := map[string]any{
		"id":      req.ID,
		"session": req.Session,
		"result":  true,
	}

	switch req.Params.Name {
	case "ChannelTitle":
		table := make([]map[string]any, maxCh)
		for i := 0; i < maxCh; i++ {
			title := fmt.Sprintf("CAM %d", i+1)
			if spec, ok := s.channels[i]; ok && spec.title != "" {
				title = spec.title
			}
			table[i] = map[string]any{"Name": title}
		}
		resp["params"] = map[string]any{"table": table}

	case "RemoteDevice":
		table := make(map[string]any)
		for ch, spec := range s.channels {
			if spec.remoteIP != "" {
				table[fmt.Sprintf("uuid:System_CONFIG_NETCAMERA_INFO_%d", ch)] = map[string]any{
					"Address": spec.remoteIP,
					"Port":    37777,
					"Name":    strings.TrimSpace(spec.title),
					"Enable":  spec.remoteEnable,
				}
			}
		}
		resp["params"] = map[string]any{"table": table}

	default:
		resp["result"] = false
		resp["error"] = map[string]any{"code": 268632079, "message": "not implemented in mock"}
	}

	payload, _ := json.Marshal(resp)
	hdr := make([]byte, 32+len(payload))
	hdr[0] = 0xf6
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(len(payload)))
	binary.LittleEndian.PutUint32(hdr[16:20], uint32(len(payload)))
	copy(hdr[32:], payload)
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_, _ = conn.Write(hdr)
}

func (s *fakeDahuaNVRServer) handleMediaSub(conn net.Conn, ackBody []byte) {
	cid64, _ := strconv.ParseUint(parseF4Key(ackBody, "ConnectionID"), 10, 32)
	cid := uint32(cid64)
	_ = writeTestF4(conn, "TransactionID:0\r\nResult:true\r\n\r\n")

	s.mu.Lock()
	chSig := s.pendingChannel[cid]
	s.mu.Unlock()
	if chSig == nil {
		return
	}

	var ch int
	select {
	case ch = <-chSig:
	case <-s.stopCh:
		return
	case <-time.After(5 * time.Second):
		return
	}

	s.mu.Lock()
	s.activeStreams++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.activeStreams--
		s.mu.Unlock()
	}()

	spec, ok := s.channels[ch]
	if !ok {
		spec = fakeDahuaChannelSpec{statusCode: 0x10}
	}

	if spec.statusCode != 0 {
		hdr := make([]byte, 32)
		hdr[0] = 0xbc
		hdr[16] = spec.statusCode
		_, _ = conn.Write(hdr)
		return
	}

	// Drain client keepalives in background so TCP window stays open and we notice close promptly.
	clientClosed := make(chan struct{})
	go func() {
		defer close(clientClosed)
		buf := make([]byte, 1024)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			if _, err := conn.Read(buf); err != nil {
				return
			}
		}
	}()

	if spec.silent {
		select {
		case <-clientClosed:
		case <-s.stopCh:
		}
		return
	}

	isHEVC := spec.videoCodec == "h265"
	aus := s.fixture.h264AUs
	if isHEVC {
		aus = s.fixture.h265AUs
	}
	delay := spec.frameDelay
	if delay <= 0 {
		delay = 10 * time.Millisecond
	}

	write0xBC := func(dhav []byte) bool {
		pkt := make([]byte, 32+len(dhav))
		pkt[0] = 0xbc
		binary.LittleEndian.PutUint32(pkt[4:8], uint32(len(dhav)))
		copy(pkt[32:], dhav)
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		_, err := conn.Write(pkt)
		return err == nil
	}

	var seq uint32
	sentVideo := 0
	aIdx := 0
	for {
		for i, au := range aus {
			select {
			case <-clientClosed:
				return
			case <-s.stopCh:
				return
			default:
			}

			seq++
			ptsMs := uint16((sentVideo * 67) & 0xFFFF)
			isKey := i%15 == 0
			dhavV := buildDHAVVideoPacket(byte(ch), seq, ptsMs, isKey, isHEVC, 320, 180, 15, au)
			if !write0xBC(dhavV) {
				return
			}

			switch spec.audioMode {
			case "aac":
				if len(s.fixture.adtsFrames) > 0 {
					for aIdx*64 <= sentVideo*67 {
						af := s.fixture.adtsFrames[aIdx%len(s.fixture.adtsFrames)]
						dhavA := buildDHAVAudioPacket(byte(ch), seq, uint16((aIdx*64)&0xFFFF), 0x1A, 4, af)
						if !write0xBC(dhavA) {
							return
						}
						aIdx++
					}
				}
			case "g711a":
				// 160 bytes of G.711A 8kHz silence (must be cleanly dropped by bridge!)
				dhavG := buildDHAVAudioPacket(byte(ch), seq, ptsMs, 0x0E, 2, bytes.Repeat([]byte{0xD5}, 160))
				if !write0xBC(dhavG) {
					return
				}
			}

			sentVideo++
			if spec.maxFrames > 0 && sentVideo >= spec.maxFrames {
				return
			}

			select {
			case <-clientClosed:
				return
			case <-s.stopCh:
				return
			case <-time.After(delay):
			}
		}
		if !spec.loop {
			return
		}
	}
}

func setupBridgeStreamTestServer(t *testing.T, nvrHost string, nvrPort int, apiKey string) (*Server, *httptest.Server) {
	t.Helper()
	t.Setenv("KSPCAM_KEY", "bridge-stream-test-crypto-key")
	tmp := t.TempDir()
	inv, err := config.LoadInventory(filepath.Join(tmp, "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	testNVRPass := strings.Repeat("p9", 8)
	_ = inv.Upsert(config.Device{
		ID:       "nvr-dahua-1",
		Name:     "Dahua NVR 1",
		Host:     nvrHost,
		Port:     nvrPort,
		Vendor:   config.VendorDahua,
		Username: "liveuser",
		Password: testNVRPass,
		IsNVR:    true,
	})
	_ = inv.Upsert(config.Device{
		ID:         "cam-linked-1",
		Name:       "Camera01",
		Host:       "192.0.2.101",
		Port:       37777,
		Vendor:     config.VendorDahua,
		Username:   "admin",
		Password:   strings.Repeat("c7", 6),
		NVRID:      "nvr-dahua-1",
		NVRChannel: 4, // 1-based -> 0-based ch 3 (H.265)
		NoStorage:  true,
	})

	cfg := config.Default()
	cfg.Bridge.Enabled = true
	cfg.Bridge.APIKey = apiKey
	cfg.Bridge.SpoolDir = filepath.Join(tmp, "spool")
	cfg.Bridge.MaxSpoolMB = 25
	cfg.Bridge.MaxLiveStreams = 64
	cfg.Events.Enabled = false
	cfg.Scheduler.Enabled = false

	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
	})
	return srv, ts
}

func verifyStreamBytesFFprobeAndFFmpeg(t *testing.T, data []byte, inputFmt, wantVideoCodec string, wantAudio bool) {
	t.Helper()
	if len(data) < 1024 {
		t.Fatalf("captured stream too small (%d bytes)", len(data))
	}
	if inputFmt == "mpegts" && len(data)%mpegts.PacketSize != 0 {
		// Truncate trailing partial packet if HTTP client cancelled mid-write.
		data = data[:len(data)-(len(data)%mpegts.PacketSize)]
	}

	probeArgs := []string{"-v", "error"}
	if inputFmt != "" {
		probeArgs = append(probeArgs, "-f", inputFmt)
	}
	probeArgs = append(probeArgs, "-show_entries", "stream=codec_type,codec_name,width,height", "-of", "json", "pipe:0")
	pcmd := exec.Command("ffprobe", probeArgs...)
	pcmd.Stdin = bytes.NewReader(data)
	var pout, perr bytes.Buffer
	pcmd.Stdout = &pout
	pcmd.Stderr = &perr
	if err := pcmd.Run(); err != nil {
		t.Fatalf("ffprobe (%s) failed: %v (stderr=%s)", inputFmt, err, perr.String())
	}

	var parsed struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			CodecName string `json:"codec_name"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(pout.Bytes(), &parsed); err != nil {
		t.Fatalf("ffprobe JSON parse: %v (%s)", err, pout.String())
	}

	gotV, gotA := false, false
	for _, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			gotV = true
			if st.CodecName != wantVideoCodec {
				t.Fatalf("video codec=%q want %q", st.CodecName, wantVideoCodec)
			}
			if st.Width != 320 || st.Height != 180 {
				t.Fatalf("video dims=%dx%d want 320x180", st.Width, st.Height)
			}
		case "audio":
			gotA = true
			if st.CodecName != "aac" {
				t.Fatalf("audio codec=%q want aac", st.CodecName)
			}
		}
	}
	if !gotV {
		t.Fatalf("ffprobe found no video stream: %s", pout.String())
	}
	if wantAudio && !gotA {
		t.Fatalf("ffprobe expected AAC audio stream, got: %s", pout.String())
	}
	if !wantAudio && gotA {
		t.Fatalf("ffprobe expected NO audio stream, got: %s", pout.String())
	}

	decArgs := []string{"-v", "error"}
	if inputFmt != "" {
		decArgs = append(decArgs, "-f", inputFmt)
	}
	decArgs = append(decArgs, "-i", "-", "-f", "null", "-")
	dcmd := exec.Command("ffmpeg", decArgs...)
	dcmd.Stdin = bytes.NewReader(data)
	var derr bytes.Buffer
	dcmd.Stderr = &derr
	if err := dcmd.Run(); err != nil {
		t.Fatalf("ffmpeg decode (%s) failed: %v (stderr=%s)", inputFmt, err, derr.String())
	}
	if strings.TrimSpace(derr.String()) != "" {
		t.Fatalf("ffmpeg decode (%s) emitted stderr errors: %s", inputFmt, derr.String())
	}
}

func TestBridgeStreamDahuaDVRIPH264AndH265EndToEnd(t *testing.T) {
	fix := getTestMediaFixture(t)
	nvr := newFakeDahuaNVRServer(t, fix, map[int]fakeDahuaChannelSpec{
		0: {title: "Ban 1", videoCodec: "h264", audioMode: "aac", maxFrames: 25, frameDelay: 8 * time.Millisecond},
		1: {title: "Ban 2", videoCodec: "h264", audioMode: "g711a", maxFrames: 25, frameDelay: 8 * time.Millisecond},
		2: {title: "Ban 3", videoCodec: "h265", audioMode: "aac", maxFrames: 25, frameDelay: 8 * time.Millisecond},
		3: {title: "Ban 4", videoCodec: "h265", audioMode: "none", maxFrames: 25, frameDelay: 8 * time.Millisecond},
	})
	host, port := nvr.hostPort()
	apiKey := "test-bridge-secret-key-01"
	_, ts := setupBridgeStreamTestServer(t, host, port, apiKey)

	cases := []struct {
		name           string
		query          string
		wantCT         string
		wantCodecHdr   string
		ffInputFmt     string
		wantFFCodec    string
		wantAudioTrack bool
	}{
		{
			name:           "H264_AAC_MPEGTS",
			query:          "id=nvr-dahua-1&channel=0&stream=0&format=mpegts&audio=1",
			wantCT:         "video/mp2t",
			wantCodecHdr:   "h264",
			ffInputFmt:     "mpegts",
			wantFFCodec:    "h264",
			wantAudioTrack: true,
		},
		{
			name:           "H264_AudioDisabled_MPEGTS",
			query:          "id=nvr-dahua-1&channel=0&stream=0&format=mpegts&audio=0",
			wantCT:         "video/mp2t",
			wantCodecHdr:   "h264",
			ffInputFmt:     "mpegts",
			wantFFCodec:    "h264",
			wantAudioTrack: false,
		},
		{
			name:           "H264_G711ADropped_MPEGTS",
			query:          "id=nvr-dahua-1&ch=1&stream=0&format=mpegts&audio=1",
			wantCT:         "video/mp2t",
			wantCodecHdr:   "h264",
			ffInputFmt:     "mpegts",
			wantFFCodec:    "h264",
			wantAudioTrack: false,
		},
		{
			name:           "H265_AAC_ChAlias_MPEGTS",
			query:          "id=nvr-dahua-1&ch=2&stream=0&audio=1",
			wantCT:         "video/mp2t",
			wantCodecHdr:   "h265",
			ffInputFmt:     "mpegts",
			wantFFCodec:    "hevc",
			wantAudioTrack: true,
		},
		{
			name:           "H265_VideoOnly_MidResolution_MPEGTS",
			query:          "mid=camera01&stream=0&format=mpegts&audio=0",
			wantCT:         "video/mp2t",
			wantCodecHdr:   "h265",
			ffInputFmt:     "mpegts",
			wantFFCodec:    "hevc",
			wantAudioTrack: false,
		},
		{
			name:           "H264_AAC_FMP4",
			query:          "id=nvr-dahua-1&channel=0&stream=0&format=fmp4&audio=1",
			wantCT:         "video/mp4",
			wantCodecHdr:   "h264",
			ffInputFmt:     "mp4",
			wantFFCodec:    "h264",
			wantAudioTrack: true,
		},
		{
			name:           "H265_VideoOnly_FMP4",
			query:          "id=nvr-dahua-1&channel=3&stream=0&format=fmp4&audio=0",
			wantCT:         "video/mp4",
			wantCodecHdr:   "h265",
			ffInputFmt:     "mp4",
			wantFFCodec:    "hevc",
			wantAudioTrack: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/bridge/stream?"+tc.query, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-Kspcam-Key", apiKey)

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("GET bridge/stream: %v", err)
			}
			body, rerr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if rerr != nil {
				t.Fatalf("read body: %v", rerr)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, string(body))
			}
			if ct := resp.Header.Get("Content-Type"); ct != tc.wantCT {
				t.Fatalf("Content-Type = %q, want %q", ct, tc.wantCT)
			}
			if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", cc)
			}
			if nosniff := resp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
				t.Fatalf("X-Content-Type-Options = %q, want nosniff", nosniff)
			}
			if vc := resp.Header.Get("X-Kspcam-Video-Codec"); vc != tc.wantCodecHdr {
				t.Fatalf("X-Kspcam-Video-Codec = %q, want %q", vc, tc.wantCodecHdr)
			}

			verifyStreamBytesFFprobeAndFFmpeg(t, body, tc.ffInputFmt, tc.wantFFCodec, tc.wantAudioTrack)
		})
	}
}

func TestBridgeStreamPre200ErrorCodes(t *testing.T) {
	fix := getTestMediaFixture(t)
	nvr := newFakeDahuaNVRServer(t, fix, map[int]fakeDahuaChannelSpec{
		0: {title: "Forbidden", statusCode: 0x01},
		1: {title: "NetForbidden", statusCode: 0x0c},
		2: {title: "Offline", statusCode: 0x10},
		3: {title: "SilentTimeout", silent: true},
	})
	host, port := nvr.hostPort()
	apiKey := "test-bridge-err-key"
	srv, ts := setupBridgeStreamTestServer(t, host, port, apiKey)
	srv.bridgeStream.firstIDRTimeout = 500 * time.Millisecond

	// 1. Unauthorized without key
	resp, err := http.Get(ts.URL + "/api/v1/bridge/stream?id=nvr-dahua-1&ch=0")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing key: got %d want 401", resp.StatusCode)
	}

	// 2. Device not found -> 404
	doReq := func(query string) int {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/bridge/stream?"+query, nil)
		req.Header.Set("X-Kspcam-Key", apiKey)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("req %s: %v", query, err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		return r.StatusCode
	}

	if got := doReq("id=nonexistent-dev&ch=0"); got != http.StatusNotFound {
		t.Fatalf("unknown device: got %d want 404", got)
	}
	if got := doReq("id=nvr-dahua-1&ch=0"); got != http.StatusForbidden {
		t.Fatalf("ErrNoPermission: got %d want 403", got)
	}
	if got := doReq("id=nvr-dahua-1&ch=1"); got != http.StatusForbidden {
		t.Fatalf("ErrNetForbidden: got %d want 403", got)
	}
	if got := doReq("id=nvr-dahua-1&ch=2"); got != http.StatusServiceUnavailable {
		t.Fatalf("ErrChannelOffline: got %d want 503", got)
	}
	if got := doReq("id=nvr-dahua-1&ch=3"); got != http.StatusGatewayTimeout {
		t.Fatalf("First IDR timeout: got %d want 504", got)
	}
}

func TestBridgeStreamFanOutDisconnectCleanupAndGoroutineLeak(t *testing.T) {
	fix := getTestMediaFixture(t)
	nvr := newFakeDahuaNVRServer(t, fix, map[int]fakeDahuaChannelSpec{
		0: {title: "Ban 1", videoCodec: "h264", audioMode: "aac", loop: true, frameDelay: 15 * time.Millisecond},
	})
	host, port := nvr.hostPort()
	apiKey := "fanout-key"
	srv, ts := setupBridgeStreamTestServer(t, host, port, apiKey)

	// Allow server startup goroutines to settle before recording baseline.
	time.Sleep(50 * time.Millisecond)
	runtime.GC()
	baseGoroutines := runtime.NumGoroutine()

	openClient := func(ctx context.Context, audio string) *http.Response {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet,
			ts.URL+"/api/v1/bridge/stream?id=nvr-dahua-1&ch=0&stream=0&format=mpegts&audio="+audio, nil)
		req.Header.Set("X-Kspcam-Key", apiKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("open client: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			t.Fatalf("client status=%d body=%s", resp.StatusCode, string(b))
		}
		return resp
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	resp1 := openClient(ctx1, "1")
	buf1 := make([]byte, 188*20)
	if _, err := io.ReadFull(resp1.Body, buf1); err != nil {
		t.Fatalf("client 1 read: %v", err)
	}

	// Open second subscriber on the SAME channel (with audio=0!) while subscriber 1 is active.
	ctx2, cancel2 := context.WithCancel(context.Background())
	resp2 := openClient(ctx2, "0")
	buf2 := make([]byte, 188*20)
	if _, err := io.ReadFull(resp2.Body, buf2); err != nil {
		t.Fatalf("client 2 read: %v", err)
	}

	// Verify 1 shared upstream RealPlay session!
	_, opens, activeNVR := nvr.stats()
	activeHub, _ := srv.bridgeStream.Stats()
	if opens != 1 || activeNVR != 1 || activeHub != 1 {
		t.Fatalf("expected fan-out sharing 1 upstream session: opens=%d activeNVR=%d activeHub=%d", opens, activeNVR, activeHub)
	}

	// Disconnect client 1 -> upstream stays alive for client 2.
	cancel1()
	_ = resp1.Body.Close()
	if _, err := io.ReadFull(resp2.Body, buf2); err != nil {
		t.Fatalf("client 2 should keep streaming after client 1 leaves: %v", err)
	}
	if activeHub, _ = srv.bridgeStream.Stats(); activeHub != 1 {
		t.Fatalf("expected hub stream still active with 1 remaining client, got %d", activeHub)
	}

	// Disconnect last client -> upstream MUST close immediately!
	cancel2()
	_ = resp2.Body.Close()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		activeHub, _ = srv.bridgeStream.Stats()
		_, _, activeNVR = nvr.stats()
		ctrlConns := srv.bridgeStream.dahuaPool.ActiveControlConns()
		if activeHub == 0 && activeNVR == 0 && ctrlConns == 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if activeHub, _ = srv.bridgeStream.Stats(); activeHub != 0 {
		t.Fatalf("expected 0 active hub streams after last disconnect, got %d", activeHub)
	}
	if _, _, activeNVR = nvr.stats(); activeNVR != 0 {
		t.Fatalf("expected 0 active NVR streams after last disconnect, got %d", activeNVR)
	}
	if ctrlConns := srv.bridgeStream.dahuaPool.ActiveControlConns(); ctrlConns != 0 {
		t.Fatalf("expected 0 active Dahua control conns after last disconnect, got %d", ctrlConns)
	}

	// Verify no goroutine leak after cleanup settles.
	time.Sleep(100 * time.Millisecond)
	runtime.GC()
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+4 {
		t.Fatalf("potential goroutine leak: before=%d after=%d", baseGoroutines, afterGoroutines)
	}
}

func TestBridgeStreamExceedsLegacyFourStreamCapAndSharesSingleNVRLogin(t *testing.T) {
	fix := getTestMediaFixture(t)
	chSpecs := make(map[int]fakeDahuaChannelSpec)
	const numStreams = 6 // Exceeds livehub's legacy 4-stream low-RAM cap!
	for i := 0; i < numStreams; i++ {
		chSpecs[i] = fakeDahuaChannelSpec{
			title:      fmt.Sprintf("Ban %d", i+1),
			videoCodec: "h264",
			audioMode:  "none",
			loop:       true,
			frameDelay: 20 * time.Millisecond,
		}
	}
	nvr := newFakeDahuaNVRServer(t, fix, chSpecs)
	nvr.maxLogins = 1 // Prove 6 concurrent channels share 1 single NVR login!
	host, port := nvr.hostPort()
	apiKey := "multi-ch-key"
	srv, ts := setupBridgeStreamTestServer(t, host, port, apiKey)

	cancels := make([]context.CancelFunc, numStreams)
	resps := make([]*http.Response, numStreams)
	var wg sync.WaitGroup
	errs := make([]error, numStreams)

	for i := 0; i < numStreams; i++ {
		wg.Add(1)
		go func(ch int) {
			defer wg.Done()
			ctx, cancel := context.WithCancel(context.Background())
			cancels[ch] = cancel
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet,
				fmt.Sprintf("%s/api/v1/bridge/stream?id=nvr-dahua-1&ch=%d&stream=0&format=mpegts&audio=0", ts.URL, ch), nil)
			req.Header.Set("X-Kspcam-Key", apiKey)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				errs[ch] = err
				return
			}
			resps[ch] = resp
			if resp.StatusCode != http.StatusOK {
				errs[ch] = fmt.Errorf("ch %d status %d", ch, resp.StatusCode)
				return
			}
			buf := make([]byte, 188*10)
			if _, err := io.ReadFull(resp.Body, buf); err != nil {
				errs[ch] = fmt.Errorf("ch %d read: %w", ch, err)
			}
		}(i)
	}
	wg.Wait()
	for ch, err := range errs {
		if err != nil {
			t.Fatalf("channel %d failed: %v", ch, err)
		}
	}

	activeHub, maxHub := srv.bridgeStream.Stats()
	logins, _, activeNVR := nvr.stats()
	if activeHub != numStreams || activeNVR != numStreams {
		t.Fatalf("expected %d concurrent streams, got hub=%d nvr=%d (max=%d)", numStreams, activeHub, activeNVR, maxHub)
	}
	if logins != 1 {
		t.Fatalf("expected 1 shared NVR login across %d concurrent channels, got %d", numStreams, logins)
	}

	for i := 0; i < numStreams; i++ {
		if cancels[i] != nil {
			cancels[i]()
		}
		if resps[i] != nil {
			_ = resps[i].Body.Close()
		}
	}
}

func TestBridgeChannelsDiscoveryAndLivePermissionProbe(t *testing.T) {
	fix := getTestMediaFixture(t)
	nvr := newFakeDahuaNVRServer(t, fix, map[int]fakeDahuaChannelSpec{
		0: {title: "  Ban 1  ", remoteIP: "192.168.1.101", remoteEnable: true, videoCodec: "h264", audioMode: "aac", loop: true, frameDelay: 5 * time.Millisecond},
		1: {title: "Quay Thu Ngan ", remoteIP: "192.168.1.102", remoteEnable: true, statusCode: 0x01},
		2: {title: "Ban 3", remoteIP: "192.168.1.103", remoteEnable: false, statusCode: 0x10},
		3: {title: "Ban 4", remoteIP: "192.168.1.104", remoteEnable: true, videoCodec: "h265", audioMode: "none", loop: true, frameDelay: 5 * time.Millisecond},
	})
	host, port := nvr.hostPort()
	apiKey := "channels-probe-key"
	srv, ts := setupBridgeStreamTestServer(t, host, port, apiKey)
	srv.bridgeChannelProbeTimeout = 2 * time.Second

	// 1. Live probe (probe_live=1 default).
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/bridge/channels?id=nvr-dahua-1&probe_live=1&stream=0", nil)
	req.Header.Set("X-Kspcam-Key", apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET bridge/channels: %v", err)
	}
	rawBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, string(rawBody))
	}

	// Ensure ZERO credentials leaked in JSON!
	bodyText := string(rawBody)
	for _, secret := range []string{strings.Repeat("p9", 8), "liveuser", apiKey} {
		if strings.Contains(bodyText, secret) {
			t.Fatalf("credential %q leaked in /api/v1/bridge/channels response: %s", secret, bodyText)
		}
	}

	var parsed struct {
		OK        bool                `json:"ok"`
		DeviceID  string              `json:"deviceId"`
		ProbeLive bool                `json:"probeLive"`
		Channels  []bridgeChannelInfo `json:"channels"`
	}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, bodyText)
	}
	if !parsed.OK || !parsed.ProbeLive || len(parsed.Channels) != 4 {
		t.Fatalf("unexpected channels payload: %+v", parsed)
	}

	// Ch 0: H.264 + AAC permitted & online, trimmed name "Ban 1"
	ch0 := parsed.Channels[0]
	if ch0.Name != "Ban 1" || !ch0.Permitted || !ch0.Online || ch0.VideoCodec != "h264" || ch0.Width != 320 || ch0.Height != 180 || ch0.AudioCodec != "aac" {
		t.Fatalf("ch0 mismatch: %+v", ch0)
	}
	// Ch 1: NoPermission -> permitted=false, online=false
	ch1 := parsed.Channels[1]
	if ch1.Name != "Quay Thu Ngan" || ch1.Permitted || ch1.Online {
		t.Fatalf("ch1 mismatch: %+v", ch1)
	}
	// Ch 2: ChannelOffline -> permitted=true, online=false
	ch2 := parsed.Channels[2]
	if ch2.Name != "Ban 3" || !ch2.Permitted || ch2.Online {
		t.Fatalf("ch2 mismatch: %+v", ch2)
	}
	// Ch 3: H.265 video-only permitted & online
	ch3 := parsed.Channels[3]
	if ch3.Name != "Ban 4" || !ch3.Permitted || !ch3.Online || ch3.VideoCodec != "h265" || ch3.Width != 320 || ch3.Height != 180 {
		t.Fatalf("ch3 mismatch: %+v", ch3)
	}

	// 2. probe_live=0 skips RealPlay probes and still returns trimmed titles.
	_, opensBefore, _ := nvr.stats()
	req2, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/bridge/channels?id=nvr-dahua-1&probe_live=0", nil)
	req2.Header.Set("X-Kspcam-Key", apiKey)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("GET bridge/channels probe_live=0: %v", err)
	}
	raw2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("probe_live=0 status=%d body=%s", resp2.StatusCode, string(raw2))
	}
	_, opensAfter, _ := nvr.stats()
	if opensAfter != opensBefore {
		t.Fatalf("probe_live=0 should not open RealPlay streams (before=%d after=%d)", opensBefore, opensAfter)
	}
}

func TestBridgeStreamUpstreamDisconnectMidStreamCleanEOF(t *testing.T) {
	fix := getTestMediaFixture(t)
	nvr := newFakeDahuaNVRServer(t, fix, map[int]fakeDahuaChannelSpec{
		0: {title: "DropMidStream", videoCodec: "h264", audioMode: "aac", maxFrames: 16, loop: false, frameDelay: 5 * time.Millisecond},
	})
	host, port := nvr.hostPort()
	apiKey := "eof-test-key"
	srv, ts := setupBridgeStreamTestServer(t, host, port, apiKey)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/bridge/stream?id=nvr-dahua-1&ch=0&format=mpegts", nil)
	req.Header.Set("X-Kspcam-Key", apiKey)

	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET bridge/stream: %v", err)
	}
	body, rerr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	elapsed := time.Since(start)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}
	if rerr != nil {
		t.Fatalf("expected clean HTTP EOF on upstream drop, got error: %v", rerr)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("stream hung on upstream disconnect (%s)", elapsed)
	}
	verifyStreamBytesFFprobeAndFFmpeg(t, body, "mpegts", "h264", true)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if active, _ := srv.bridgeStream.Stats(); active == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if active, _ := srv.bridgeStream.Stats(); active != 0 {
		t.Fatalf("expected 0 active streams after upstream EOF, got %d", active)
	}
}

func TestBridgeStatusReportsLiveStreamCapacity(t *testing.T) {
	fix := getTestMediaFixture(t)
	nvr := newFakeDahuaNVRServer(t, fix, map[int]fakeDahuaChannelSpec{
		0: {title: "Ban 1", videoCodec: "h264", audioMode: "none", loop: true, frameDelay: 20 * time.Millisecond},
	})
	host, port := nvr.hostPort()
	apiKey := "status-live-key"
	_, ts := setupBridgeStreamTestServer(t, host, port, apiKey)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/bridge/stream?id=nvr-dahua-1&ch=0", nil)
	sreq.Header.Set("X-Kspcam-Key", apiKey)
	sresp, err := http.DefaultClient.Do(sreq)
	if err != nil || sresp.StatusCode != http.StatusOK {
		t.Fatalf("open stream failed: resp=%v err=%v", sresp, err)
	}
	defer sresp.Body.Close()

	// Read first few packets so stream is confirmed running.
	if _, err := io.ReadFull(sresp.Body, make([]byte, 188*5)); err != nil {
		t.Fatalf("read initial packets: %v", err)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/bridge/status", nil)
	req.Header.Set("X-Kspcam-Key", apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET status: %v", err)
	}
	defer resp.Body.Close()
	var st struct {
		OK                bool `json:"ok"`
		ActiveLiveStreams int  `json:"activeLiveStreams"`
		MaxLiveStreams    int  `json:"maxLiveStreams"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !st.OK || st.ActiveLiveStreams != 1 || st.MaxLiveStreams != 64 {
		t.Fatalf("unexpected bridge status live fields: %+v", st)
	}
}

type chanMockStreamSource struct {
	ch        chan dahua.MediaFrame
	closeOnce sync.Once
	closed    chan struct{}
}

func (c *chanMockStreamSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	select {
	case <-ctx.Done():
		return dahua.MediaFrame{}, ctx.Err()
	case <-c.closed:
		return dahua.MediaFrame{}, io.EOF
	case f, ok := <-c.ch:
		if !ok {
			return dahua.MediaFrame{}, io.EOF
		}
		return f, nil
	}
}

func (c *chanMockStreamSource) MakeKeyFrame() error { return nil }
func (c *chanMockStreamSource) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

func TestBridgeStreamMidStreamCodecChangeConcurrentAttachRace(t *testing.T) {
	fix := getTestMediaFixture(t)
	srv, _ := setupBridgeStreamTestServer(t, "127.0.0.1", 1, "codec-race-key")

	src := &chanMockStreamSource{
		ch:     make(chan dahua.MediaFrame, 64),
		closed: make(chan struct{}),
	}
	srv.bridgeStream.openSource = func(ctx context.Context, dev config.Device, ch, stream int) (livehub.StreamSource, error) {
		return src, nil
	}

	dev, _ := srv.inv.Get("nvr-dahua-1")
	sub0, err := srv.bridgeStream.Subscribe(context.Background(), dev, 0, 3, false)
	if err != nil {
		t.Fatalf("Subscribe stream=3: %v", err)
	}
	defer sub0.Close()

	// Concurrently feed alternating H.264 and H.265 keyframes while attaching/detaching
	// subscribers to verify zero data races on s.gop / s.gopValid.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if i%2 == 0 {
				src.ch <- dahua.MediaFrame{
					Kind:        dahua.FrameVideo,
					Codec:       dahua.CodecH264,
					IsKeyframe:  true,
					TimestampMs: int64(i * 40),
					Payload:     fix.h264AUs[0],
				}
			} else {
				src.ch <- dahua.MediaFrame{
					Kind:        dahua.FrameVideo,
					Codec:       dahua.CodecH265,
					IsKeyframe:  true,
					TimestampMs: int64(i * 40),
					Payload:     fix.h265AUs[0],
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			s, serr := srv.bridgeStream.Subscribe(context.Background(), dev, 0, 3, false)
			if serr == nil {
				time.Sleep(time.Millisecond)
				s.Close()
			}
		}
	}()
	wg.Wait()
}

func TestBridgeStreamSanitizesUpstreamErrorCredentialsAndAcceptsStream3(t *testing.T) {
	fix := getTestMediaFixture(t)
	nvr := newFakeDahuaNVRServer(t, fix, map[int]fakeDahuaChannelSpec{
		0: {title: "Ban 1", videoCodec: "h264", audioMode: "none", maxFrames: 5, frameDelay: 5 * time.Millisecond},
	})
	host, port := nvr.hostPort()
	apiKey := "sanitize-err-key"
	srv, ts := setupBridgeStreamTestServer(t, host, port, apiKey)

	// 1. Verify stream=3 is accepted (contract parity with go-shinobi-ksp).
	req3, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/bridge/stream?id=nvr-dahua-1&ch=0&stream=3&audio=0", nil)
	req3.Header.Set("X-Kspcam-Key", apiKey)
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatalf("stream=3 request: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp3.Body)
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("stream=3 status=%d, want 200", resp3.StatusCode)
	}

	reqCh3, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/bridge/channels?id=nvr-dahua-1&probe_live=0&stream=3", nil)
	reqCh3.Header.Set("X-Kspcam-Key", apiKey)
	respCh3, err := http.DefaultClient.Do(reqCh3)
	if err != nil {
		t.Fatalf("channels stream=3 request: %v", err)
	}
	_, _ = io.Copy(io.Discard, respCh3.Body)
	_ = respCh3.Body.Close()
	if respCh3.StatusCode != http.StatusOK {
		t.Fatalf("channels stream=3 status=%d, want 200", respCh3.StatusCode)
	}

	// 2. Verify upstream error embedding credentials is sanitized in HTTP 502 response!
	srv.bridgeStream.openSource = func(ctx context.Context, dev config.Device, ch, stream int) (livehub.StreamSource, error) {
		return nil, fmt.Errorf("rtsp dial failed for rtsp://%s:%s@%s:554/cam/realmonitor", dev.Username, dev.Password, dev.Host)
	}
	reqErr, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/bridge/stream?id=nvr-dahua-1&ch=0&stream=1", nil)
	reqErr.Header.Set("X-Kspcam-Key", apiKey)
	respErr, err := http.DefaultClient.Do(reqErr)
	if err != nil {
		t.Fatalf("sanitized error request: %v", err)
	}
	bodyErr, _ := io.ReadAll(respErr.Body)
	_ = respErr.Body.Close()
	if respErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("status=%d want 502 (body=%s)", respErr.StatusCode, string(bodyErr))
	}
	txt := string(bodyErr)
	if strings.Contains(txt, strings.Repeat("p9", 8)) || strings.Contains(txt, "liveuser:") {
		t.Fatalf("credentials leaked in HTTP 502 error body: %s", txt)
	}
	if !strings.Contains(txt, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] placeholder in sanitized error body, got: %s", txt)
	}
}

func TestBridgeChannelsAndStreamSingleLoginAttemptOnAuthAndLockout(t *testing.T) {
	cases := []struct {
		name        string
		errHi       byte
		errLo       byte
		errBody     []byte
		wantContain string
	}{
		{
			name:        "wrong_password",
			errHi:       0x01,
			errLo:       0x00,
			wantContain: "wrong password",
		},
		{
			name:        "account_locked_with_lock_left_time",
			errHi:       0x01,
			errLo:       0x04,
			errBody:     []byte("LockLeftTime:1474\r\n"),
			wantContain: "LockLeftTime: 1474s",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			defer ln.Close()

			var loginAttempts atomic.Int32
			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					go func(c net.Conn) {
						defer c.Close()
						hdr1 := make([]byte, 32)
						if _, err := io.ReadFull(c, hdr1); err != nil {
							return
						}
						realmBody := []byte("Realm:Login to 0123456789abcdef0123456789abcdef\r\nRandom:1234567890\r\n\r\n")
						chal := make([]byte, 32+len(realmBody))
						chal[0] = 0xb0
						binary.LittleEndian.PutUint32(chal[4:8], uint32(len(realmBody)))
						copy(chal[32:], realmBody)
						if _, err := c.Write(chal); err != nil {
							return
						}
						hdr2 := make([]byte, 32)
						if _, err := io.ReadFull(c, hdr2); err != nil {
							return
						}
						if hdr2[0] == 0xa0 && hdr2[1] == 0x05 {
							loginAttempts.Add(1)
						}
						if n := binary.LittleEndian.Uint32(hdr2[4:8]); n > 0 {
							_, _ = io.CopyN(io.Discard, c, int64(n))
						}
						resp := make([]byte, 32+len(tc.errBody))
						resp[0] = 0xb0
						binary.LittleEndian.PutUint32(resp[4:8], uint32(len(tc.errBody)))
						resp[8], resp[9] = tc.errHi, tc.errLo
						copy(resp[32:], tc.errBody)
						_, _ = c.Write(resp)
					}(conn)
				}
			}()

			host, portStr, _ := net.SplitHostPort(ln.Addr().String())
			port, _ := strconv.Atoi(portStr)
			apiKey := "lockout-guard-key"
			_, ts := setupBridgeStreamTestServer(t, host, port, apiKey)

			// 1. /api/v1/bridge/channels?probe_live=1 -> HTTP 403, strictly 1 login attempt.
			loginAttempts.Store(0)
			reqCh, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/bridge/channels?id=nvr-dahua-1&probe_live=1&stream=0", nil)
			reqCh.Header.Set("X-Kspcam-Key", apiKey)
			respCh, err := http.DefaultClient.Do(reqCh)
			if err != nil {
				t.Fatalf("GET bridge/channels: %v", err)
			}
			bodyCh, _ := io.ReadAll(respCh.Body)
			_ = respCh.Body.Close()
			if respCh.StatusCode != http.StatusForbidden {
				t.Fatalf("bridge/channels status=%d want 403 (body=%s)", respCh.StatusCode, string(bodyCh))
			}
			if !strings.Contains(string(bodyCh), tc.wantContain) {
				t.Fatalf("bridge/channels body=%q missing %q", string(bodyCh), tc.wantContain)
			}
			if got := loginAttempts.Load(); got != 1 {
				t.Fatalf("bridge/channels loginAttempts=%d, want 1", got)
			}

			// 2. /api/v1/bridge/stream -> HTTP 403, strictly 1 login attempt.
			loginAttempts.Store(0)
			reqSt, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/bridge/stream?id=nvr-dahua-1&ch=0&stream=0", nil)
			reqSt.Header.Set("X-Kspcam-Key", apiKey)
			respSt, err := http.DefaultClient.Do(reqSt)
			if err != nil {
				t.Fatalf("GET bridge/stream: %v", err)
			}
			bodySt, _ := io.ReadAll(respSt.Body)
			_ = respSt.Body.Close()
			if respSt.StatusCode != http.StatusForbidden {
				t.Fatalf("bridge/stream status=%d want 403 (body=%s)", respSt.StatusCode, string(bodySt))
			}
			if !strings.Contains(string(bodySt), tc.wantContain) {
				t.Fatalf("bridge/stream body=%q missing %q", string(bodySt), tc.wantContain)
			}
			if got := loginAttempts.Load(); got != 1 {
				t.Fatalf("bridge/stream loginAttempts=%d, want 1", got)
			}
		})
	}
}

