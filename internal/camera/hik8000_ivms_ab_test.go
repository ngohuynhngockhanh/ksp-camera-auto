package camera

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

const testIVMSFixtureCred = "UnitTestCred#AB1"

type fakeIVMSABHikServer struct {
	ln   net.Listener
	port int
	cred string

	rejectQuota      bool
	rejectWorkState  bool
	rejectLogo       bool
	rejectAlarmSound bool
	rejectAudioOut   bool
	stdxmlHandler    func(method, path string, body []byte) (status uint32, resp []byte)

	mu          sync.Mutex
	lastChannel map[uint32]uint32

	recordBuf     [hik8000.RecordCfgV30Size]byte
	devCfgBuf     [hik8000.DeviceCfgV40Size]byte
	hdCfgBuf      [hik8000.HDCfgSize]byte
	quotaBuf      [hik8000.DiskQuotaCfgSize]byte
	workStateBuf  [hik8000.WorkStateV30Size]byte
	compressBuf   [0x74]byte
	audioInBuf    [hik8000.AudioInputCfgSize]byte
	audioOutBuf   [hik8000.AudioOutVolumeCfgSize]byte
	talkCodecBuf  [hik8000.AudioTalkCodecCfgSize]byte
	alarmSoundBuf [hik8000.AlarmSoundModeCfgSize]byte
	picBuf        [hik8000.PicCfgV30Size]byte
	logoBuf       [hik8000.LogoOverlayCfgSize]byte
}

func startFakeIVMSABHikServer(t *testing.T) *fakeIVMSABHikServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake ivms server: %v", err)
	}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	s := &fakeIVMSABHikServer{
		ln:          ln,
		port:        port,
		cred:        testIVMSFixtureCred,
		lastChannel: map[uint32]uint32{},
	}

	// 1. Seed RecordCfgV30 (508B): EZVIZ event mode, AudioRec=true, PreRecord=2 (10s), Delay=1 (10s), sentinel bytes.
	binary.BigEndian.PutUint32(s.recordBuf[0x00:0x04], hik8000.RecordCfgV30Size)
	binary.BigEndian.PutUint32(s.recordBuf[0x04:0x08], 1) // RecordEnabled=true
	for d := 0; d < 7; d++ {
		allOff := 0x08 + d*4
		binary.BigEndian.PutUint16(s.recordBuf[allOff:allOff+2], 0)
		s.recordBuf[allOff+2] = hik8000.RecordSchedTypeEZVIZEvent
		s.recordBuf[allOff+3] = byte(0xA0 + d) // reserved sentinel
		segOff := 0x24 + (d*8)*8
		s.recordBuf[segOff+0] = 0
		s.recordBuf[segOff+1] = 0
		s.recordBuf[segOff+2] = 24
		s.recordBuf[segOff+3] = 0
		s.recordBuf[segOff+4] = hik8000.RecordSchedTypeEZVIZEvent
		s.recordBuf[segOff+5] = 0x5A // reserved sentinel
	}
	binary.BigEndian.PutUint32(s.recordBuf[0x1E4:0x1E8], hik8000.RecordDelay10s)
	binary.BigEndian.PutUint32(s.recordBuf[0x1E8:0x1EC], hik8000.PreRecord10s)
	binary.BigEndian.PutUint32(s.recordBuf[0x1EC:0x1F0], 30)
	s.recordBuf[0x1F0] = 0 // RedundancyRec
	s.recordBuf[0x1F1] = 1 // AudioRec
	s.recordBuf[0x1F2] = hik8000.RecordStreamMain
	s.recordBuf[0x1FB] = 0xEE // reserved sentinel

	// 2. Seed DeviceCfgV40 (180B): DeviceName="EZVIZ-LAB", RecycleRecord=1, untouched serial/tail sentinels.
	binary.BigEndian.PutUint32(s.devCfgBuf[0x00:0x04], hik8000.DeviceCfgV40Size)
	copy(s.devCfgBuf[0x04:0x24], "EZVIZ-LAB")
	binary.BigEndian.PutUint32(s.devCfgBuf[0x24:0x28], 88) // DVRID sentinel
	binary.BigEndian.PutUint32(s.devCfgBuf[0x28:0x2C], 1)  // RecycleRecord=true
	copy(s.devCfgBuf[0x2C:0x5C], "CS-H6c-R105-TEST00001")
	for i := 0x84; i < hik8000.DeviceCfgV40Size; i++ {
		s.devCfgBuf[i] = byte(0x30 + (i & 0x1F))
	}

	// 3. Seed HDCfg (4760B): 1 SD card (HDNo=0, Capacity=60906MB, Free=1536MB, Attr=0 RW, Recycling=1).
	binary.BigEndian.PutUint32(s.hdCfgBuf[0x00:0x04], hik8000.HDCfgSize)
	binary.BigEndian.PutUint32(s.hdCfgBuf[0x04:0x08], 1)
	e0 := s.hdCfgBuf[0x08 : 0x08+0x90]
	binary.BigEndian.PutUint32(e0[0x00:0x04], 0)     // HDNo=0
	binary.BigEndian.PutUint32(e0[0x04:0x08], 60906) // Capacity
	binary.BigEndian.PutUint32(e0[0x08:0x0C], 1536)  // FreeSpace
	binary.BigEndian.PutUint32(e0[0x0C:0x10], 0)     // Status=OK
	e0[0x10] = hik8000.HDAttrReadWrite
	binary.BigEndian.PutUint32(e0[0x14:0x18], 1) // HDGroup sentinel
	e0[0x18] = 1                                 // Recycling=true
	e0[0x20] = 0xAB                              // untouched sentinel

	// 4. Seed DiskQuotaCfg (160B): Ratio 2% pic / 98% rec.
	binary.BigEndian.PutUint32(s.quotaBuf[0x00:0x04], hik8000.DiskQuotaCfgSize)
	s.quotaBuf[0x04+0x00] = hik8000.DiskQuotaByRatio
	s.quotaBuf[0x04+0x18] = 2
	s.quotaBuf[0x34+0x00] = hik8000.DiskQuotaByRatio
	s.quotaBuf[0x34+0x18] = 98
	s.quotaBuf[0x9F] = 0xCD // reserved sentinel

	// 5. Seed WorkStateV30 (11704B): Disk0 60906/1536 status 0, Ch1 recording=1, signal=0, bitrate=1850000bps, links=2.
	binary.BigEndian.PutUint32(s.workStateBuf[0x00:0x04], 0)
	binary.BigEndian.PutUint32(s.workStateBuf[0x04:0x08], 60906)
	binary.BigEndian.PutUint32(s.workStateBuf[0x08:0x0C], 1536)
	binary.BigEndian.PutUint32(s.workStateBuf[0x0C:0x10], 0)
	ch0 := s.workStateBuf[0x190 : 0x190+0xAC]
	ch0[0x00] = 1                                       // recording
	ch0[0x01] = 0                                       // signal OK
	binary.BigEndian.PutUint32(ch0[0x04:0x08], 1850000) // 1850 kbps
	binary.BigEndian.PutUint32(ch0[0x08:0x0C], 2)       // 2 client links
	binary.BigEndian.PutUint32(ch0[0xA8:0xAC], 1)       // ch 1

	// 6. Seed CompressCfgV30 (116B): Main Video+Audio AAC H.265 2880x1616, Sub Video+Audio G.711U.
	binary.BigEndian.PutUint32(s.compressBuf[0x00:0x04], 0x74)
	s.compressBuf[0x04+0x00] = hik8000.StreamTypeWireVideoAndAudio
	s.compressBuf[0x04+0x01] = 169 // 2880x1616
	binary.BigEndian.PutUint32(s.compressBuf[0x04+0x04:0x04+0x08], 0x16)
	binary.BigEndian.PutUint32(s.compressBuf[0x04+0x08:0x04+0x0C], 15)
	binary.BigEndian.PutUint16(s.compressBuf[0x04+0x0C:0x04+0x0E], 50)
	s.compressBuf[0x04+0x10] = 10 // H.265
	s.compressBuf[0x04+0x11] = hik8000.AudioEncAAC
	s.compressBuf[0x3C+0x00] = 0x83 // Event block sentinel
	s.compressBuf[0x58+0x00] = hik8000.StreamTypeWireVideoAndAudio
	s.compressBuf[0x58+0x01] = 3 // 768x432
	binary.BigEndian.PutUint32(s.compressBuf[0x58+0x04:0x58+0x08], 0x11)
	s.compressBuf[0x58+0x10] = 10 // H.265
	s.compressBuf[0x58+0x11] = hik8000.AudioEncG711U

	// 7. Seed AudioInputCfg (8B): MicIn(0), vol=75, noiseFilter=1, sentinel byte [7]=0x77.
	s.audioInBuf[0] = hik8000.AudioInputMicIn
	s.audioInBuf[1] = 75
	s.audioInBuf[2] = 1
	s.audioInBuf[7] = 0x77

	// 8. Seed AudioOutVolumeCfg (68B BE16 wSize): vol=60, sentinel byte [67]=0x88.
	binary.BigEndian.PutUint16(s.audioOutBuf[0:2], hik8000.AudioOutVolumeCfgSize)
	s.audioOutBuf[4] = 60
	s.audioOutBuf[67] = 0x88

	// 9. Seed AudioTalkCodecCfg (8B): G.711U(1), sampleRate=1, support=0x07.
	s.talkCodecBuf[0] = hik8000.AudioEncG711U
	s.talkCodecBuf[1] = hik8000.AudioSampleRate16kHz
	s.talkCodecBuf[7] = 0x07

	// 10. Seed AlarmSoundModeCfg (24B BE16 wSize): ch=1, SoundMode=0 (Beep), sentinel [23]=0x99.
	binary.BigEndian.PutUint16(s.alarmSoundBuf[0:2], hik8000.AlarmSoundModeCfgSize)
	binary.BigEndian.PutUint32(s.alarmSoundBuf[4:8], 1)
	binary.BigEndian.PutUint32(s.alarmSoundBuf[8:12], hik8000.AlarmSoundModeHint)
	s.alarmSoundBuf[23] = 0x99

	// 11. Seed PicCfgFull (1968B): ChanName="Hallway", OSD enabled, 1 privacy mask zone, Motion enabled with EMap bit 0x40!
	binary.BigEndian.PutUint32(s.picBuf[0x00:0x04], hik8000.PicCfgV30Size)
	copy(s.picBuf[0x04:0x24], "Hallway")
	binary.BigEndian.PutUint32(s.picBuf[0x24:0x28], 2) // PAL
	binary.BigEndian.PutUint32(s.picBuf[0x68:0x6C], 1) // ShowChanName
	binary.BigEndian.PutUint16(s.picBuf[0x6C:0x6E], 512)
	binary.BigEndian.PutUint16(s.picBuf[0x6E:0x70], 544)
	// Motion grid: full 22x18 initially
	for r := 0; r < hik8000.MotionGridEZVIZRows; r++ {
		off := 0x260 + r*12
		s.picBuf[off+0] = 0xFF
		s.picBuf[off+1] = 0xFF
		s.picBuf[off+2] = 0x3F
	}
	s.picBuf[0x560] = 3 // Sensitivity=3
	s.picBuf[0x561] = 1 // Enable=true
	// HandleType = Audio(0x02) | NotifyCenter(0x04) | EMap(0x40) = 0x46 (live EZVIZ signature)
	binary.BigEndian.PutUint32(s.picBuf[0x564:0x568], hik8000.MotionHandleAudioWarning|hik8000.MotionHandleNotifyCenter|hik8000.MotionHandleEMap)
	for d := 0; d < 7; d++ {
		off := 0x578 + (d*8)*4
		s.picBuf[off+0] = 0
		s.picBuf[off+1] = 0
		s.picBuf[off+2] = 24
		s.picBuf[off+3] = 0
	}
	s.picBuf[0x658] = 0x01 // RelRecordChan ch=1
	// Untouched VILost/HideAlarm sentinel
	s.picBuf[0x700] = 0xDA
	// Privacy Mask: enabled, 1 zone (10,20,100,80)
	binary.BigEndian.PutUint32(s.picBuf[0x768:0x76C], 1)
	binary.BigEndian.PutUint16(s.picBuf[0x76C:0x76E], 10)
	binary.BigEndian.PutUint16(s.picBuf[0x76E:0x770], 20)
	binary.BigEndian.PutUint16(s.picBuf[0x770:0x772], 100)
	binary.BigEndian.PutUint16(s.picBuf[0x772:0x774], 80)
	// Date/Time OSD
	binary.BigEndian.PutUint32(s.picBuf[0x78C:0x790], 1) // ShowOSD
	binary.BigEndian.PutUint16(s.picBuf[0x790:0x792], 16)
	binary.BigEndian.PutUint16(s.picBuf[0x792:0x794], 32)
	s.picBuf[0x794] = 0 // YYYY-MM-DD
	s.picBuf[0x795] = 0 // DispWeek=false
	s.picBuf[0x796] = 4 // OSDAttrib=4
	s.picBuf[0x797] = 0 // 24h

	// 12. Seed LogoOverlayCfg (36B): enabled=true, x=560, y=520, w=120, h=40, name="EZVIZ".
	binary.BigEndian.PutUint32(s.logoBuf[0x00:0x04], hik8000.LogoOverlayCfgSize)
	s.logoBuf[0x04] = 1
	s.logoBuf[0x05] = 0x6B // reserved sentinel
	binary.BigEndian.PutUint32(s.logoBuf[0x08:0x0C], 560)
	binary.BigEndian.PutUint32(s.logoBuf[0x0C:0x10], 520)
	binary.BigEndian.PutUint16(s.logoBuf[0x10:0x12], 120)
	binary.BigEndian.PutUint16(s.logoBuf[0x12:0x14], 40)
	copy(s.logoBuf[0x14:0x24], "EZVIZ")

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *fakeIVMSABHikServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *fakeIVMSABHikServer) handleConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	var peek [16]byte
	if _, err := io.ReadFull(conn, peek[:]); err != nil {
		return
	}
	totalLen := binary.BigEndian.Uint32(peek[0:4])
	cmd := binary.BigEndian.Uint32(peek[0x0C:0x10])
	rest := make([]byte, int(totalLen)-16)
	if _, err := io.ReadFull(conn, rest); err != nil {
		return
	}
	frame := append(peek[:], rest...)

	if cmd == hik8000.CmdLogin {
		const chal = "EzvizIVMSABChallenge1234567890"
		const salt = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		chalBlob := append([]byte(base64.StdEncoding.EncodeToString([]byte(chal))), []byte(salt)...)
		writeFakeResp(conn, 0x1000, 0x01000064, 0, chalBlob)

		var p2 [16]byte
		if _, err := io.ReadFull(conn, p2[:]); err != nil {
			return
		}
		l2 := binary.BigEndian.Uint32(p2[0:4])
		r2 := make([]byte, int(l2)-16)
		if _, err := io.ReadFull(conn, r2); err != nil {
			return
		}
		f2 := append(p2[:], r2...)
		hdrLen := 36
		if f2[5] == 1 {
			hdrLen = 52
		}
		h := sha256.Sum256([]byte("admin" + salt + s.cred))
		pwHex := hex.EncodeToString(h[:])
		want := make([]byte, 48)
		hu := hmac.New(md5.New, []byte(chal))
		hu.Write([]byte("admin"))
		copy(want[0:16], hu.Sum(nil))
		hp := hmac.New(md5.New, []byte(chal))
		hp.Write([]byte(pwHex))
		copy(want[32:48], hp.Sum(nil))
		if !bytes.Equal(f2[hdrLen:], want) {
			writeFakeResp(conn, 0, 3, 0, nil)
			return
		}
		devInfo := make([]byte, 0x64)
		binary.BigEndian.PutUint32(devInfo[0x00:0x04], 0x4001)
		copy(devInfo[0x04:0x34], "CS-H6c-R105-1J5WF0120240101CCWR000000010")
		devInfo[0x34] = 31
		devInfo[0x35] = 1
		devInfo[0x36] = 1
		writeFakeResp(conn, 0, 1, 0x05003d16, devInfo)
		return
	}

	hdrLen := 32
	if frame[5] == 1 {
		hdrLen = 48
	}
	payload := frame[hdrLen:]

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(payload) >= 4 {
		s.lastChannel[cmd] = binary.BigEndian.Uint32(payload[0:4])
	}

	switch cmd {
	case hik8000.CmdLogout:
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetRecordCfgV30:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.recordBuf[:]...))
	case hik8000.CmdSetRecordCfgV30:
		if len(payload) != 4+hik8000.RecordCfgV30Size {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.recordBuf[:], payload[4:])
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetDeviceCfgV40:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.devCfgBuf[:]...))
	case hik8000.CmdSetDeviceCfgV40:
		if len(payload) != hik8000.DeviceCfgV40Size {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.devCfgBuf[:], payload)
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetHDCfg:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.hdCfgBuf[:]...))
	case hik8000.CmdSetHDCfg:
		if len(payload) != hik8000.HDCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.hdCfgBuf[:], payload)
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetDiskQuotaCfg:
		if s.rejectQuota {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.quotaBuf[:]...))
	case hik8000.CmdSetDiskQuotaCfg:
		if s.rejectQuota {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		if len(payload) != 4+hik8000.DiskQuotaCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.quotaBuf[:], payload[4:])
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetWorkStateV30:
		if s.rejectWorkState {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.workStateBuf[:]...))

	case hik8000.CmdGetCompressCfgV30:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.compressBuf[:]...))
	case hik8000.CmdSetCompressCfgV30:
		if len(payload) != 4+len(s.compressBuf) {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.compressBuf[:], payload[4:])
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetAudioInput:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.audioInBuf[:]...))
	case hik8000.CmdSetAudioInput:
		if len(payload) != 4+hik8000.AudioInputCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.audioInBuf[:], payload[4:])
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetAudioOutVolume:
		if s.rejectAudioOut {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.audioOutBuf[:]...))
	case hik8000.CmdSetAudioOutVolume:
		if s.rejectAudioOut {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		if len(payload) != 4+hik8000.AudioOutVolumeCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.audioOutBuf[:], payload[4:])
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetCompressCfgAud:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.talkCodecBuf[:]...))
	case hik8000.CmdSetCompressCfgAud:
		if len(payload) != hik8000.AudioTalkCodecCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.talkCodecBuf[:], payload)
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetAlarmSoundMode:
		if s.rejectAlarmSound {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.alarmSoundBuf[:]...))
	case hik8000.CmdSetAlarmSoundMode:
		if s.rejectAlarmSound {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		if len(payload) != 4+hik8000.AlarmSoundModeCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.alarmSoundBuf[:], payload[4:])
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetPicCfgV30:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.picBuf[:]...))
	case hik8000.CmdSetPicCfgV30:
		if len(payload) != 4+hik8000.PicCfgV30Size {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.picBuf[:], payload[4:])
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetLogoOverlay:
		if s.rejectLogo {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.logoBuf[:]...))
	case hik8000.CmdSetLogoOverlay:
		if s.rejectLogo {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		if len(payload) != 4+hik8000.LogoOverlayCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.logoBuf[:], payload[4:])
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdSTDXMLGet, hik8000.CmdSTDXMLPut, hik8000.CmdSTDXMLDelete:
		if s.stdxmlHandler == nil {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		var urlLine, reqBody []byte
		if len(payload) >= 20 {
			seg1Total := int(binary.BigEndian.Uint32(payload[8:12]))
			seg1Len := int(binary.BigEndian.Uint32(payload[12:16]))
			if 20+seg1Len <= len(payload) {
				urlLine = payload[20 : 20+seg1Len]
			}
			seg2Off := 8 + seg1Total
			if seg2Off+12 <= len(payload) {
				seg2Len := int(binary.BigEndian.Uint32(payload[seg2Off+4 : seg2Off+8]))
				if seg2Off+12+seg2Len <= len(payload) {
					reqBody = payload[seg2Off+12 : seg2Off+12+seg2Len]
				}
			}
		}
		parts := strings.Fields(strings.TrimSpace(string(urlLine)))
		method, path := "", ""
		if len(parts) >= 2 {
			method, path = parts[0], parts[1]
		}
		st, resp := s.stdxmlHandler(method, path, reqBody)
		var tlv []byte
		if len(resp) > 0 {
			tlv = make([]byte, 12+len(resp))
			binary.BigEndian.PutUint32(tlv[0:4], uint32(12+len(resp)))
			binary.BigEndian.PutUint32(tlv[4:8], uint32(len(resp)))
			tlv[8] = 1
			copy(tlv[12:], resp)
		}
		writeFakeResp(conn, 0, st, 0, tlv)

	default:
		writeFakeResp(conn, 0, 13, 0, nil)
	}
}

func ptrBool(v bool) *bool    { return &v }
func ptrInt(v int) *int       { return &v }
func ptrStr(v string) *string { return &v }

func TestHik8000IVMS_RecordSchedule_RoundTripAndRMW(t *testing.T) {
	srv := startFakeIVMSABHikServer(t)
	withHik8000FallbackPort(t, srv.port, srv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: testIVMSFixtureCred,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()

	rm := cam.(RecordScheduleManager)

	// 1. Initial GET
	got, err := rm.GetRecordSchedule(ctx, 0)
	if err != nil {
		t.Fatalf("GetRecordSchedule: %v", err)
	}
	if !got.Enabled || got.Mode != "event" || !got.AudioRec || got.PreRecord != 2 || got.RecordDelay != 1 ||
		!got.RecycleRecord || got.DeviceName != "EZVIZ-LAB" {
		t.Fatalf("initial schedule mismatch: %+v", got)
	}
	if !got.Quota.Supported || got.Quota.PicRatio != 2 || got.Quota.RecRatio != 98 {
		t.Fatalf("initial quota mismatch: %+v", got.Quota)
	}
	if !got.WorkState.Recording || !got.WorkState.SignalOK || got.WorkState.BitrateKbps != 1850 ||
		got.WorkState.ClientLinks != 2 || got.WorkState.DiskVolumeMB != 60906 || got.WorkState.DiskFreeMB != 1536 {
		t.Fatalf("initial workState mismatch: %+v", got.WorkState)
	}
	if len(got.Days) != 7 || len(got.Days[0].Segments) != 1 || got.Days[0].Segments[0].RecordType != 13 {
		t.Fatalf("initial days mismatch: %+v", got.Days)
	}

	// 2. SET continuous + quota + recycleRecord=false
	after, err := rm.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{
		Mode:          ptrStr("continuous"),
		AudioRec:      ptrBool(false),
		PreRecord:     ptrInt(3),
		RecordDelay:   ptrInt(4),
		RecycleRecord: ptrBool(false),
		PicRatio:      ptrInt(10),
		RecRatio:      ptrInt(90),
	})
	if err != nil {
		t.Fatalf("SetRecordSchedule continuous: %v", err)
	}
	if !after.Enabled || after.Mode != "continuous" || after.AudioRec || after.PreRecord != 3 ||
		after.RecordDelay != 4 || after.RecycleRecord || after.Quota.PicRatio != 10 || after.Quota.RecRatio != 90 {
		t.Fatalf("post-set schedule mismatch: %+v", after)
	}
	// Verify lossless RMW sentinels in RecordCfgV30, DeviceCfgV40, DiskQuotaCfg.
	srv.mu.Lock()
	if srv.recordBuf[0x1FB] != 0xEE || srv.recordBuf[0x08+3] != 0xA0 {
		t.Fatal("RecordCfgV30 RMW clobbered reserved bytes")
	}
	if binary.BigEndian.Uint32(srv.devCfgBuf[0x24:0x28]) != 88 {
		t.Fatal("DeviceCfgV40 RMW clobbered DVRID")
	}
	if srv.quotaBuf[0x9F] != 0xCD {
		t.Fatal("DiskQuotaCfg RMW clobbered reserved byte")
	}
	srv.mu.Unlock()

	// 3. SET custom Smart day segment (type=6 -> wire 0x09 -> read-back 6)
	custom, err := rm.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{
		Days: []RecordDayInfo{{
			Day: 0, AllDay: false, RecordType: 6,
			Segments: []RecordSegmentInfo{{StartH: 8, StartM: 30, StopH: 18, StopM: 0, RecordType: 6}},
		}},
	})
	if err != nil {
		t.Fatalf("SetRecordSchedule custom days: %v", err)
	}
	if custom.Mode != "custom" || len(custom.Days[0].Segments) != 1 || custom.Days[0].Segments[0].RecordType != 6 {
		t.Fatalf("custom day read-back mismatch: %+v", custom.Days[0])
	}

	// 4. SET mode="off"
	off, err := rm.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{Mode: ptrStr("off")})
	if err != nil {
		t.Fatalf("SetRecordSchedule off: %v", err)
	}
	if off.Enabled || off.Mode != "off" {
		t.Fatalf("off mode mismatch: %+v", off)
	}

	// 5. SetStorageProperty (hdNo=0 -> ReadOnly=2, recycle=false)
	if err := rm.SetStorageProperty(ctx, 0, 2, ptrBool(false)); err != nil {
		t.Fatalf("SetStorageProperty: %v", err)
	}
	srv.mu.Lock()
	e0 := srv.hdCfgBuf[0x08 : 0x08+0x90]
	if e0[0x10] != hik8000.HDAttrReadOnly || e0[0x18] != 0 || e0[0x20] != 0xAB {
		t.Fatalf("HDCfg RMW mismatch: attr=%d rec=%d sentinel=0x%x", e0[0x10], e0[0x18], e0[0x20])
	}
	srv.mu.Unlock()

	// 6. Validation errors return ErrInvalidParam
	if _, err := rm.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{Mode: ptrStr("invalid")}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for bad mode, got %v", err)
	}
	if _, err := rm.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{PicRatio: ptrInt(60), RecRatio: ptrInt(50)}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for ratio sum > 100, got %v", err)
	}
	if err := rm.SetStorageProperty(ctx, -1, 0, nil); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for negative hdNo, got %v", err)
	}
	if err := rm.SetStorageProperty(ctx, 0, 9, nil); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for out-of-range attr, got %v", err)
	}
}

func TestHik8000IVMS_GracefulPartialTolerance(t *testing.T) {
	srv := startFakeIVMSABHikServer(t)
	srv.rejectQuota = true
	srv.rejectWorkState = true
	srv.rejectLogo = true
	srv.rejectAlarmSound = true
	srv.rejectAudioOut = true
	withHik8000FallbackPort(t, srv.port, srv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: testIVMSFixtureCred,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()

	// RecordSchedule GET succeeds with quota.supported=false despite DiskQuota + WorkState NOSUPPORT.
	rs, err := cam.(RecordScheduleManager).GetRecordSchedule(ctx, 0)
	if err != nil {
		t.Fatalf("GetRecordSchedule partial tolerance failed: %v", err)
	}
	if rs.Quota.Supported {
		t.Fatal("expected quota.supported=false when DiskQuotaCfg returns NOSUPPORT")
	}
	if rs.WorkState.Recording || rs.WorkState.DiskVolumeMB != 0 {
		t.Fatalf("expected zero WorkState on NOSUPPORT, got %+v", rs.WorkState)
	}

	// OSD GET succeeds with logoOverlay.supported=false despite LogoOverlay NOSUPPORT.
	osd, err := cam.(OSDConfigManager).GetOSDConfig(ctx, 0)
	if err != nil {
		t.Fatalf("GetOSDConfig partial tolerance failed: %v", err)
	}
	if osd.LogoOverlay.Supported || osd.ChannelName != "Hallway" {
		t.Fatalf("unexpected partial OSD response: %+v", osd)
	}
	// Explicit SET of unsupported logoOverlayEnabled surfaces ErrUnsupported.
	if _, err := cam.(OSDConfigManager).SetOSDConfig(ctx, 0, OSDConfigUpdate{LogoOverlayEnabled: ptrBool(false)}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on SetLogoOverlayCfg, got %v", err)
	}

	// Audio GET succeeds despite SpeakerVolume + AlarmSound NOSUPPORT.
	aud, err := cam.(HikAudioManager).GetHikAudio(ctx, 0)
	if err != nil {
		t.Fatalf("GetHikAudio partial tolerance failed: %v", err)
	}
	if aud.Vendor != "hikvision" || aud.MainAudioCodec != "AAC" || aud.MicVolume != 75 || aud.SpeakerVolume != 0 || aud.AlarmSoundMode != 0 {
		t.Fatalf("unexpected partial audio response: %+v", aud)
	}
}

func TestHik8000IVMS_Audio_RoundTripAndLosslessRMW(t *testing.T) {
	srv := startFakeIVMSABHikServer(t)
	withHik8000FallbackPort(t, srv.port, srv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: testIVMSFixtureCred,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()

	am := cam.(HikAudioManager)

	got, err := am.GetHikAudio(ctx, 0)
	if err != nil {
		t.Fatalf("GetHikAudio: %v", err)
	}
	if got.Vendor != "hikvision" || !got.MainAudioEnabled || got.MainAudioCodec != "AAC" ||
		!got.SubAudioEnabled || got.SubAudioCodec != "G.711U" ||
		got.MicInputType != 0 || got.MicVolume != 75 || !got.NoiseFilter ||
		got.SpeakerVolume != 60 || got.TalkCodec != "G.711U" || got.AlarmSoundMode != 0 ||
		len(got.SupportedAudioCodecs) != 3 {
		t.Fatalf("initial audio mismatch: %+v", got)
	}

	updated, err := am.SetHikAudio(ctx, 0, HikAudioUpdate{
		MainAudioCodec:  ptrStr("G.711A"),
		SubAudioEnabled: ptrBool(false),
		MicInputType:    ptrInt(1),
		MicVolume:       ptrInt(85),
		NoiseFilter:     ptrBool(false),
		SpeakerVolume:   ptrInt(40),
		TalkCodec:       ptrStr("AAC"),
		AlarmSoundMode:  ptrInt(2),
	})
	if err != nil {
		t.Fatalf("SetHikAudio: %v", err)
	}
	if !updated.MainAudioEnabled || updated.MainAudioCodec != "G.711A" ||
		updated.SubAudioEnabled || updated.SubAudioCodec != "G.711U" ||
		updated.MicInputType != 1 || updated.MicVolume != 85 || updated.NoiseFilter ||
		updated.SpeakerVolume != 40 || updated.TalkCodec != "AAC" || updated.AlarmSoundMode != 2 {
		t.Fatalf("post-set audio mismatch: %+v", updated)
	}

	// Verify CompressCfgV30 video parameters and Event block sentinel are intact!
	srv.mu.Lock()
	if srv.compressBuf[0x04+0x01] != 169 || srv.compressBuf[0x04+0x10] != 10 || srv.compressBuf[0x3C+0x00] != 0x83 {
		t.Fatal("SetHikAudio corrupted video/Event fields in CompressCfgV30")
	}
	if srv.audioInBuf[7] != 0x77 || srv.audioOutBuf[67] != 0x88 || srv.alarmSoundBuf[23] != 0x99 {
		t.Fatal("SetHikAudio corrupted reserved sentinel bytes in audio sub-configs")
	}
	srv.mu.Unlock()

	// Validation errors
	if _, err := am.SetHikAudio(ctx, 0, HikAudioUpdate{MainAudioCodec: ptrStr("BOGUS")}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for bad codec, got %v", err)
	}
	if _, err := am.SetHikAudio(ctx, 0, HikAudioUpdate{MicVolume: ptrInt(101)}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for micVolume > 100, got %v", err)
	}
	if _, err := am.SetHikAudio(ctx, 0, HikAudioUpdate{AlarmSoundMode: ptrInt(3)}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for alarmSoundMode > 2, got %v", err)
	}
}

func TestHik8000IVMS_OSD_PrivacyMask_Motion_CrossRMW(t *testing.T) {
	srv := startFakeIVMSABHikServer(t)
	withHik8000FallbackPort(t, srv.port, srv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: testIVMSFixtureCred,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()

	om := cam.(OSDConfigManager)
	pm := cam.(PrivacyMaskManager)
	mm := cam.(MotionManager)

	// 1. OSD GET + SET (including logo watermark disable)
	osd0, err := om.GetOSDConfig(ctx, 0)
	if err != nil {
		t.Fatalf("GetOSDConfig: %v", err)
	}
	if osd0.ChannelName != "Hallway" || !osd0.ShowName || !osd0.ShowDateTime || !osd0.LogoOverlay.Supported || !osd0.LogoOverlay.Enabled {
		t.Fatalf("initial OSD mismatch: %+v", osd0)
	}
	osd1, err := om.SetOSDConfig(ctx, 0, OSDConfigUpdate{
		ChannelName:        ptrStr("Front Door"),
		NameX:              ptrInt(64),
		NameY:              ptrInt(480),
		OSDType:            ptrInt(4),
		ShowWeek:           ptrBool(true),
		Hour12:             ptrBool(true),
		OSDAttrib:          ptrInt(2),
		LogoOverlayEnabled: ptrBool(false),
	})
	if err != nil {
		t.Fatalf("SetOSDConfig: %v", err)
	}
	if osd1.ChannelName != "Front Door" || osd1.NameX != 64 || osd1.NameY != 480 ||
		osd1.OSDType != 4 || !osd1.ShowWeek || !osd1.Hour12 || osd1.OSDAttrib != 2 || osd1.LogoOverlay.Enabled {
		t.Fatalf("post-set OSD mismatch: %+v", osd1)
	}

	// 2. PrivacyMask GET + SET zones + toggle enabled preserving zones + explicit empty clear
	pm0, err := pm.GetPrivacyMask(ctx, 0)
	if err != nil {
		t.Fatalf("GetPrivacyMask: %v", err)
	}
	if !pm0.Enabled || pm0.MaxZones != 4 || pm0.CanvasW != 704 || pm0.CanvasH != 576 || len(pm0.Zones) != 1 {
		t.Fatalf("initial privacy mask mismatch: %+v", pm0)
	}
	twoZones := []PrivacyMaskZone{{X: 16, Y: 32, W: 200, H: 150}, {X: 500, Y: 400, W: 300, H: 250}}
	pm1, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: ptrBool(true), Zones: &twoZones})
	if err != nil {
		t.Fatalf("SetPrivacyMask 2 zones: %v", err)
	}
	if len(pm1.Zones) != 2 || pm1.Zones[1].W != 204 || pm1.Zones[1].H != 176 { // clamped to 704x576
		t.Fatalf("clamped privacy mask mismatch: %+v", pm1.Zones)
	}
	// Toggle enabled=false WITHOUT passing zones -> must preserve existing 2 zones!
	pm2, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: ptrBool(false)})
	if err != nil {
		t.Fatalf("SetPrivacyMask disable only: %v", err)
	}
	if pm2.Enabled || len(pm2.Zones) != 2 {
		t.Fatalf("expected disabled with 2 preserved zones, got %+v", pm2)
	}
	// Explicit empty zones slice -> clears all masks!
	emptyZones := []PrivacyMaskZone{}
	pm3, err := pm.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &emptyZones})
	if err != nil {
		t.Fatalf("SetPrivacyMask clear zones: %v", err)
	}
	if len(pm3.Zones) != 0 {
		t.Fatalf("expected 0 zones after clear, got %+v", pm3.Zones)
	}

	// 3. Motion GET + custom grid SET + fullScreen SET + EMap 0x40 preservation!
	m0, err := mm.GetMotionConfig(ctx, 0)
	if err != nil {
		t.Fatalf("GetMotionConfig: %v", err)
	}
	if !m0.Enabled || m0.Sensitivity != 3 || !m0.FullScreen || m0.CellCount != 396 ||
		!m0.RecordTrigger || !m0.NotifyCenter || !m0.AudibleWarning || !m0.Schedule24x7 {
		t.Fatalf("initial motion mismatch: %+v", m0)
	}

	customGrid := make([][]bool, hik8000.MotionGridEZVIZRows)
	for r := range customGrid {
		customGrid[r] = make([]bool, hik8000.MotionGridEZVIZCols)
	}
	customGrid[0][0] = true
	customGrid[5][10] = true
	customGrid[17][21] = true

	m1, err := mm.SetMotionConfig(ctx, 0, MotionConfigUpdate{
		Sensitivity:    ptrInt(5),
		FullScreen:     ptrBool(false),
		Grid:           customGrid,
		AudibleWarning: ptrBool(false),
		EmailWarning:   ptrBool(true),
		Schedule24x7:   ptrBool(false),
	})
	if err != nil {
		t.Fatalf("SetMotionConfig custom grid: %v", err)
	}
	if m1.Sensitivity != 5 || m1.FullScreen || m1.CellCount != 3 ||
		m1.AudibleWarning || !m1.NotifyCenter || !m1.EmailWarning || m1.Schedule24x7 {
		t.Fatalf("post-set custom motion mismatch: %+v", m1)
	}

	// Verify wire invariants: EMap bit 0x40 + VILost sentinel + Logo sentinel + OSD still intact!
	srv.mu.Lock()
	ht := binary.BigEndian.Uint32(srv.picBuf[0x564:0x568])
	if (ht & hik8000.MotionHandleEMap) == 0 {
		t.Fatalf("SetMotionConfig clobbered untouched MotionHandleEMap bit (0x40): got 0x%x", ht)
	}
	if srv.picBuf[0x700] != 0xDA || srv.logoBuf[0x05] != 0x6B {
		t.Fatal("PicCfgV30 or LogoOverlayCfg RMW clobbered untouched sentinel bytes")
	}
	srv.mu.Unlock()

	// Confirm OSD survived both PrivacyMask and Motion writes untouched!
	osdAfter, err := om.GetOSDConfig(ctx, 0)
	if err != nil || osdAfter.ChannelName != "Front Door" || osdAfter.OSDType != 4 {
		t.Fatalf("OSD corrupted by PrivacyMask/Motion writes: %+v err=%v", osdAfter, err)
	}

	// Full-screen toggle
	m2, err := mm.SetMotionConfig(ctx, 0, MotionConfigUpdate{FullScreen: ptrBool(true), Schedule24x7: ptrBool(true)})
	if err != nil || !m2.FullScreen || m2.CellCount != 396 || !m2.Schedule24x7 {
		t.Fatalf("fullScreen toggle failed: %+v err=%v", m2, err)
	}
}

func TestHik8000IVMS_ChannelMappingAndHTTPOnlyUnsupported(t *testing.T) {
	srv := startFakeIVMSABHikServer(t)
	withHik8000FallbackPort(t, srv.port, srv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// NVR channel device (NVRChannel=4, NVRID="") resolves ch=0 -> 4, ch=2 -> 3, ch=-1 -> 1.
	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: testIVMSFixtureCred,
		NVRChannel: 4,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()

	om := cam.(OSDConfigManager)
	if _, err := om.GetOSDConfig(ctx, 0); err != nil {
		t.Fatalf("GetOSDConfig ch=0: %v", err)
	}
	srv.mu.Lock()
	chFor0 := srv.lastChannel[hik8000.CmdGetPicCfgV30]
	srv.mu.Unlock()
	if chFor0 != 4 {
		t.Fatalf("expected NVRChannel 4 for ch=0, got %d", chFor0)
	}

	if _, err := om.GetOSDConfig(ctx, 2); err != nil {
		t.Fatalf("GetOSDConfig ch=2: %v", err)
	}
	srv.mu.Lock()
	chFor2 := srv.lastChannel[hik8000.CmdGetPicCfgV30]
	srv.mu.Unlock()
	if chFor2 != 3 {
		t.Fatalf("expected 1-based channel 3 for ch=2, got %d", chFor2)
	}

	if _, err := om.GetOSDConfig(ctx, -1); err != nil {
		t.Fatalf("GetOSDConfig ch=-1: %v", err)
	}
	srv.mu.Lock()
	chForNeg := srv.lastChannel[hik8000.CmdGetPicCfgV30]
	srv.mu.Unlock()
	if chForNeg != 1 {
		t.Fatalf("expected default channel 1 for ch=-1, got %d", chForNeg)
	}

	// HTTP-only hikCamera (sdk == nil) returns ErrUnsupported for all 5 Phase A+B+C interfaces.
	httpCam := &hikCamera{}
	if _, err := httpCam.GetRecordSchedule(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for GetRecordSchedule on sdk=nil, got %v", err)
	}
	if err := httpCam.SetStorageProperty(ctx, 0, 0, nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for SetStorageProperty on sdk=nil, got %v", err)
	}
	if _, err := httpCam.GetHikAudio(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for GetHikAudio on sdk=nil, got %v", err)
	}
	if _, err := httpCam.GetOSDConfig(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for GetOSDConfig on sdk=nil, got %v", err)
	}
	if _, err := httpCam.GetPrivacyMask(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for GetPrivacyMask on sdk=nil, got %v", err)
	}
	if _, err := httpCam.GetMotionConfig(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for GetMotionConfig on sdk=nil, got %v", err)
	}
}

func TestHikHTTPISAPI_PrivacyMask_YAxisScalingAndErrors(t *testing.T) {
	var (
		mu         sync.Mutex
		normW      = 1000
		normH      = 1000
		currentXML = `<?xml version="1.0" encoding="UTF-8"?>
<PrivacyMask version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema">
<enabled>true</enabled>
<normalizedScreenSize>
<normalizedScreenWidth>1000</normalizedScreenWidth>
<normalizedScreenHeight>1000</normalizedScreenHeight>
</normalizedScreenSize>
<PrivacyMaskRegionList version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema">
<PrivacyMaskRegion>
<id>1</id>
<enabled>true</enabled>
<RegionCoordinatesList>
<RegionCoordinates><positionX>0</positionX><positionY>1000</positionY></RegionCoordinates>
<RegionCoordinates><positionX>500</positionX><positionY>1000</positionY></RegionCoordinates>
<RegionCoordinates><positionX>500</positionX><positionY>500</positionY></RegionCoordinates>
<RegionCoordinates><positionX>0</positionX><positionY>500</positionY></RegionCoordinates>
</RegionCoordinatesList>
</PrivacyMaskRegion>
</PrivacyMaskRegionList>
</PrivacyMask>`
		lastPutXML   string
		lowPrivilege bool
		notSupported bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if notSupported {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>notSupport</subStatusCode></ResponseStatus>`))
			return
		}
		if r.URL.Path == "/ISAPI/System/deviceInfo" {
			_, _ = w.Write([]byte(`<DeviceInfo><model>DS-2CD2143G2</model></DeviceInfo>`))
			return
		}
		if r.URL.Path == "/ISAPI/System/Video/inputs/channels/1/privacyMask/regions" && r.Method == http.MethodDelete {
			if lowPrivilege {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>lowPrivilege</subStatusCode></ResponseStatus>`))
				return
			}
			_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
			return
		}
		if r.URL.Path == "/ISAPI/System/Video/inputs/channels/1/privacyMask" {
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(currentXML))
				return
			}
			if r.Method == http.MethodPut {
				if lowPrivilege {
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>lowPrivilege</subStatusCode></ResponseStatus>`))
					return
				}
				b, _ := io.ReadAll(r.Body)
				lastPutXML = string(b)
				currentXML = lastPutXML
				_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	port, _ := strconv.Atoi(u.Port())
	cli := hik.Dial(u.Hostname(), port, false, "admin", testIVMSFixtureCred, 3*time.Second)
	cam := &hikCamera{
		client: cli,
		device: config.Device{Host: u.Hostname(), Port: port, Vendor: config.VendorHikvision},
	}
	ctx := context.Background()

	// 1. GET from 1000x1000 bottom-left [0..500] x [500..1000] -> canonical top-left 704x576 quadrant {0,0,352,288}!
	pm0, err := cam.GetPrivacyMask(ctx, 0)
	if err != nil {
		t.Fatalf("GetPrivacyMask ISAPI: %v", err)
	}
	wantTL := PrivacyMaskZone{X: 0, Y: 0, W: 352, H: 288}
	if !pm0.Enabled || pm0.CanvasW != 704 || pm0.CanvasH != 576 || len(pm0.Zones) != 1 || pm0.Zones[0] != wantTL {
		t.Fatalf("ISAPI 1000x1000 -> 704x576 mismatch: %+v", pm0)
	}

	// 2. SET bottom-right quadrant {352, 288, 352, 288} -> wire bottom-left X=[500..1000], Y=[0..500]!
	brZone := []PrivacyMaskZone{{X: 352, Y: 288, W: 352, H: 288}}
	pm1, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: ptrBool(true), Zones: &brZone})
	if err != nil {
		t.Fatalf("SetPrivacyMask ISAPI BR: %v", err)
	}
	if !pm1.Enabled || len(pm1.Zones) != 1 || pm1.Zones[0] != brZone[0] {
		t.Fatalf("ISAPI BR read-back mismatch: %+v", pm1)
	}
	mu.Lock()
	putBody := lastPutXML
	mu.Unlock()
	var wire struct {
		Screen struct {
			W int `xml:"normalizedScreenWidth"`
			H int `xml:"normalizedScreenHeight"`
		} `xml:"normalizedScreenSize"`
		List struct {
			Regions []struct {
				ID     int `xml:"id"`
				Coords struct {
					Pts []struct {
						X int `xml:"positionX"`
						Y int `xml:"positionY"`
					} `xml:"RegionCoordinates"`
				} `xml:"RegionCoordinatesList"`
			} `xml:"PrivacyMaskRegion"`
		} `xml:"PrivacyMaskRegionList"`
	}
	if err := xml.Unmarshal([]byte(putBody), &wire); err != nil {
		t.Fatalf("unmarshal ISAPI PUT: %v", err)
	}
	if wire.Screen.W != normW || wire.Screen.H != normH || len(wire.List.Regions) != 1 {
		t.Fatalf("wire screen/regions mismatch: %+v", wire)
	}
	pts := wire.List.Regions[0].Coords.Pts
	if len(pts) != 4 || pts[0].X != 500 || pts[0].Y != 500 || pts[2].X != 1000 || pts[2].Y != 0 {
		t.Fatalf("wire bottom-left BR coords = %+v, want (500,500)->(1000,500)->(1000,0)->(500,0)", pts)
	}

	// 3. lowPrivilege on PUT -> ErrAuthorityDenied (HTTP 403).
	mu.Lock()
	lowPrivilege = true
	mu.Unlock()
	if _, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: ptrBool(false)}); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied on ISAPI lowPrivilege, got %v", err)
	}

	// 4. notSupport / 404 on both paths -> ErrUnsupported (HTTP 501).
	mu.Lock()
	lowPrivilege = false
	notSupported = true
	mu.Unlock()
	if _, err := cam.GetPrivacyMask(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on ISAPI notSupport, got %v", err)
	}
}

func TestHik8000_WrapNoPermissionMapsToAuthorityDenied(t *testing.T) {
	err := wrapHikIVMSErr("SetPicCfgFull", hik8000.ErrNoPermission)
	if !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied for hik8000.ErrNoPermission, got %v", err)
	}
	if !strings.Contains(err.Error(), "SetPicCfgFull") {
		t.Fatalf("missing op context in error: %v", err)
	}
}

func TestHik8000_Port8000STDXML_PrivacyMaskAndBinaryFallback(t *testing.T) {
	srv := startFakeIVMSABHikServer(t)
	withHik8000FallbackPort(t, srv.port, srv.port)

	var (
		mu             sync.Mutex
		pmSupported    = true
		stdxmlPMDoc    = `<?xml version="1.0" encoding="UTF-8"?><PrivacyMask version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema"><enabled>true</enabled><normalizedScreenSize><normalizedScreenWidth>704</normalizedScreenWidth><normalizedScreenHeight>576</normalizedScreenHeight></normalizedScreenSize><PrivacyMaskRegionList version="2.0" xmlns="http://www.isapi.org/ver20/XMLSchema"><PrivacyMaskRegion><id>1</id><enabled>true</enabled><RegionCoordinatesList><RegionCoordinates><positionX>0</positionX><positionY>576</positionY></RegionCoordinates><RegionCoordinates><positionX>200</positionX><positionY>576</positionY></RegionCoordinates><RegionCoordinates><positionX>200</positionX><positionY>476</positionY></RegionCoordinates><RegionCoordinates><positionX>0</positionX><positionY>476</positionY></RegionCoordinates></RegionCoordinatesList></PrivacyMaskRegion></PrivacyMaskRegionList></PrivacyMask>`
		stdxmlGetCount int
	)
	srv.stdxmlHandler = func(method, path string, body []byte) (uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		if path == "/ISAPI/System/deviceInfo" {
			return 1, []byte(`<DeviceInfo><model>DS-7632NXI-K2</model></DeviceInfo>`)
		}
		if !pmSupported {
			return 1, []byte(`<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>notSupport</subStatusCode></ResponseStatus>`)
		}
		if strings.HasSuffix(path, "/privacyMask/regions") && method == "DELETE" {
			return 1, []byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		}
		if strings.HasSuffix(path, "/privacyMask") {
			if method == "GET" {
				stdxmlGetCount++
				return 1, []byte(stdxmlPMDoc)
			}
			if method == "PUT" {
				stdxmlPMDoc = string(body)
				return 1, []byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
			}
		}
		return 1, []byte(`<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>notSupport</subStatusCode></ResponseStatus>`)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: testIVMSFixtureCred,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()

	pm := cam.(PrivacyMaskManager)

	// 1. With STDXMLConfig supported on Port 8000, GetPrivacyMask routes via ISAPI and flips Y!
	got, err := pm.GetPrivacyMask(ctx, 0)
	if err != nil {
		t.Fatalf("GetPrivacyMask via STDXML: %v", err)
	}
	wantTL := PrivacyMaskZone{X: 0, Y: 0, W: 200, H: 100}
	if !got.Enabled || len(got.Zones) != 1 || got.Zones[0] != wantTL {
		t.Fatalf("STDXML GetPrivacyMask = %+v, want %+v", got, wantTL)
	}
	mu.Lock()
	c1 := stdxmlGetCount
	mu.Unlock()
	if c1 == 0 {
		t.Fatal("expected STDXML GET path to be used")
	}

	// 2. When STDXML /privacyMask returns notSupport, gracefully fall back to binary INTER_PICCFG_V30!
	mu.Lock()
	pmSupported = false
	mu.Unlock()
	gotBin, err := pm.GetPrivacyMask(ctx, 0)
	if err != nil {
		t.Fatalf("GetPrivacyMask binary fallback: %v", err)
	}
	// Seeded picBuf has 1 zone from startFakeIVMSABHikServer.
	if !gotBin.Enabled || len(gotBin.Zones) != 1 || gotBin.Zones[0] == wantTL {
		t.Fatalf("expected binary INTER_PICCFG_V30 fallback zone, got %+v", gotBin)
	}
}
