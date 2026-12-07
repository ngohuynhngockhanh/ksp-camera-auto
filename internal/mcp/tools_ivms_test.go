package mcp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

const (
	testMCPIVMSCred  = "UnitTestCred#MCP1"
	testMCPIVMSVerif = "M8K2Q4"
	testMCPIVMSPSK   = "UnitTestWiFiKey88"
)

type fakeMCPIVMSHik struct {
	ln   net.Listener
	addr string
	cred string

	mu sync.Mutex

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
	excBuf        [hik8000.ExceptionCfgV30Size]byte
	ezvizBuf      [hik8000.EzvizAccessCfgSize]byte
	rtspBuf       [hik8000.RTSPCfgSize]byte
	netBuf        [hik8000.NetCfgV30Size]byte
	natBuf        [hik8000.NATCfgSize]byte
	wifiBuf       [hik8000.WiFiCfgSize]byte
	wifiStatusBuf [hik8000.WiFiStatusSize]byte
	secBuf        [hik8000.SecurityCfgSize]byte
	zoneBuf       [hik8000.ZoneAndDSTCfgSize]byte
	timeBuf       [24]byte
	ntpBuf        [0x50]byte

	formattedDisks []uint32
	lastPTZCmd     uint32
	lastPTZArg     uint32
}

func writeMCPHikResp(conn net.Conn, flag, status, bodyExtra uint32, payload []byte) {
	total := 16 + len(payload)
	buf := make([]byte, total)
	binary.BigEndian.PutUint32(buf[0:4], uint32(total))
	binary.BigEndian.PutUint32(buf[4:8], flag)
	binary.BigEndian.PutUint32(buf[8:12], status)
	binary.BigEndian.PutUint32(buf[12:16], bodyExtra)
	copy(buf[16:], payload)
	_, _ = conn.Write(buf)
}

func startFakeMCPIVMSHik(t *testing.T) *fakeMCPIVMSHik {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake mcp hik: %v", err)
	}
	s := &fakeMCPIVMSHik{
		ln:   ln,
		addr: ln.Addr().String(),
		cred: testMCPIVMSCred,
	}

	// Phase A
	binary.BigEndian.PutUint32(s.recordBuf[0:4], hik8000.RecordCfgV30Size)
	binary.BigEndian.PutUint32(s.recordBuf[4:8], 1)
	for d := 0; d < 7; d++ {
		segOff := 0x24 + (d*8)*8
		s.recordBuf[segOff+2] = 24
		s.recordBuf[segOff+4] = hik8000.RecordSchedTypeEZVIZEvent
	}
	binary.BigEndian.PutUint32(s.devCfgBuf[0:4], hik8000.DeviceCfgV40Size)
	copy(s.devCfgBuf[0x04:0x24], "EZVIZ-MCP-1")
	binary.BigEndian.PutUint32(s.devCfgBuf[0x28:0x2C], 1)

	binary.BigEndian.PutUint32(s.hdCfgBuf[0:4], hik8000.HDCfgSize)
	binary.BigEndian.PutUint32(s.hdCfgBuf[4:8], 1)
	e0 := s.hdCfgBuf[8 : 8+0x90]
	binary.BigEndian.PutUint32(e0[0:4], 0)
	binary.BigEndian.PutUint32(e0[4:8], 60906)
	binary.BigEndian.PutUint32(e0[8:12], 8192)
	e0[0x10] = hik8000.HDAttrReadWrite
	e0[0x11] = 5
	e0[0x18] = 1

	binary.BigEndian.PutUint32(s.quotaBuf[0:4], hik8000.DiskQuotaCfgSize)
	s.quotaBuf[4] = hik8000.DiskQuotaByRatio
	s.quotaBuf[4+0x18] = 5
	s.quotaBuf[0x34] = hik8000.DiskQuotaByRatio
	s.quotaBuf[0x34+0x18] = 95

	binary.BigEndian.PutUint32(s.workStateBuf[4:8], 60906)
	binary.BigEndian.PutUint32(s.workStateBuf[8:12], 8192)
	s.workStateBuf[0x190] = 1

	// Phase B
	binary.BigEndian.PutUint32(s.compressBuf[0:4], 0x74)
	s.compressBuf[4] = hik8000.StreamTypeWireVideoAndAudio
	s.compressBuf[4+0x11] = hik8000.AudioEncAAC
	s.audioInBuf[0] = hik8000.AudioInputMicIn
	s.audioInBuf[1] = 80
	s.audioInBuf[2] = 1
	binary.BigEndian.PutUint16(s.audioOutBuf[0:2], hik8000.AudioOutVolumeCfgSize)
	s.audioOutBuf[4] = 75
	s.talkCodecBuf[0] = hik8000.AudioEncAAC
	binary.BigEndian.PutUint16(s.alarmSoundBuf[0:2], hik8000.AlarmSoundModeCfgSize)
	binary.BigEndian.PutUint32(s.alarmSoundBuf[4:8], 1)
	binary.BigEndian.PutUint32(s.alarmSoundBuf[8:12], hik8000.AlarmSoundModeHint)

	// Phase C
	binary.BigEndian.PutUint32(s.picBuf[0:4], hik8000.PicCfgV30Size)
	copy(s.picBuf[0x04:0x24], "Table 01")
	binary.BigEndian.PutUint32(s.picBuf[0x68:0x6C], 1)
	s.picBuf[0x560] = 3
	s.picBuf[0x561] = 1
	binary.BigEndian.PutUint32(s.picBuf[0x78C:0x790], 1)
	s.picBuf[0x796] = 4
	binary.BigEndian.PutUint32(s.logoBuf[0:4], hik8000.LogoOverlayCfgSize)
	s.logoBuf[0x04] = 1

	// Phase D
	binary.BigEndian.PutUint32(s.excBuf[0:4], hik8000.ExceptionCfgV30Size)
	binary.BigEndian.PutUint16(s.ezvizBuf[0:2], hik8000.EzvizAccessCfgSize)
	s.ezvizBuf[0x04] = 1
	s.ezvizBuf[0x05] = hik8000.EzvizStatusOnline
	copy(s.ezvizBuf[0x07:0x47], "litedev.vn.ezvizlife.com")
	copy(s.ezvizBuf[0x48:0x68], testMCPIVMSVerif)
	s.ezvizBuf[0x68] = hik8000.EzvizNetModeAuto

	binary.BigEndian.PutUint32(s.rtspBuf[0:4], hik8000.RTSPCfgSize)
	binary.BigEndian.PutUint16(s.rtspBuf[0x04:0x06], 554)

	binary.BigEndian.PutUint32(s.netBuf[0:4], hik8000.NetCfgV30Size)
	s.netBuf[0x04], s.netBuf[0x05], s.netBuf[0x06], s.netBuf[0x07] = 230, 1, 168, 192
	s.netBuf[0x1C], s.netBuf[0x1D], s.netBuf[0x1E], s.netBuf[0x1F] = 0, 255, 255, 255
	binary.BigEndian.PutUint16(s.netBuf[0x38:0x3A], 8000)
	binary.BigEndian.PutUint16(s.netBuf[0x3A:0x3C], 1500)
	binary.BigEndian.PutUint16(s.netBuf[0x14E:0x150], 80)

	binary.BigEndian.PutUint32(s.natBuf[0:4], hik8000.NATCfgSize)
	binary.BigEndian.PutUint16(s.natBuf[0x04:0x06], 1)
	binary.BigEndian.PutUint16(s.natBuf[0x06:0x08], 1)

	binary.BigEndian.PutUint32(s.wifiBuf[0:4], hik8000.WiFiCfgSize)
	copy(s.wifiBuf[0x30:0x50], "Arena-WiFi")
	binary.BigEndian.PutUint32(s.wifiBuf[0x54:0x58], hik8000.WiFiSecurityWPA2PSK)
	binary.BigEndian.PutUint32(s.wifiBuf[0x58:0x5C], uint32(len(testMCPIVMSPSK)))
	copy(s.wifiBuf[0x5C:0x9B], testMCPIVMSPSK)
	binary.BigEndian.PutUint16(s.wifiStatusBuf[0:2], hik8000.WiFiStatusSize)
	s.wifiStatusBuf[0x04] = hik8000.WiFiStatusConnected

	binary.BigEndian.PutUint16(s.secBuf[0:2], hik8000.SecurityCfgSize)
	s.secBuf[0x07] = hik8000.SecurityWebAuthBasic
	s.secBuf[0x0B] = 0 // LoginLock enabled

	binary.BigEndian.PutUint32(s.zoneBuf[0:4], hik8000.ZoneAndDSTCfgSize)
	binary.BigEndian.PutUint32(s.zoneBuf[0x04:0x08], 26)
	s.zoneBuf[0x18] = 60

	binary.BigEndian.PutUint32(s.timeBuf[0:4], 2026)
	binary.BigEndian.PutUint32(s.timeBuf[4:8], 12)
	binary.BigEndian.PutUint32(s.timeBuf[8:12], 7)
	binary.BigEndian.PutUint32(s.timeBuf[12:16], 10)
	binary.BigEndian.PutUint32(s.timeBuf[16:20], 30)
	binary.BigEndian.PutUint32(s.timeBuf[20:24], 0)

	copy(s.ntpBuf[0:0x40], "pool.ntp.org")
	binary.BigEndian.PutUint16(s.ntpBuf[0x40:0x42], 60)
	s.ntpBuf[0x42] = 1
	s.ntpBuf[0x43] = 7
	binary.BigEndian.PutUint16(s.ntpBuf[0x46:0x48], 123)

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *fakeMCPIVMSHik) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *fakeMCPIVMSHik) handleConn(conn net.Conn) {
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
		const chal = "MCPIVMSChallenge12345678901234"
		const salt = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		chalBlob := append([]byte(base64.StdEncoding.EncodeToString([]byte(chal))), []byte(salt)...)
		writeMCPHikResp(conn, 0x1000, 0x01000064, 0, chalBlob)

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
			writeMCPHikResp(conn, 0, 3, 0, nil)
			return
		}
		devInfo := make([]byte, 0x64)
		binary.BigEndian.PutUint32(devInfo[0:4], 0x8001)
		copy(devInfo[0x04:0x34], "CS-H6c-R105-MCPTEST0001")
		devInfo[0x34] = 31
		devInfo[0x35] = 1
		devInfo[0x36] = 1
		writeMCPHikResp(conn, 0, 1, 0x05003d16, devInfo)
		return
	}

	hdrLen := 32
	if frame[5] == 1 {
		hdrLen = 48
	}
	payload := frame[hdrLen:]

	s.mu.Lock()
	defer s.mu.Unlock()

	switch cmd {
	case hik8000.CmdLogout:
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetRecordCfgV30:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.recordBuf[:]...))
	case hik8000.CmdSetRecordCfgV30:
		copy(s.recordBuf[:], payload[4:])
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetDeviceCfgV40:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.devCfgBuf[:]...))
	case hik8000.CmdSetDeviceCfgV40:
		copy(s.devCfgBuf[:], payload)
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetHDCfg:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.hdCfgBuf[:]...))
	case hik8000.CmdSetHDCfg:
		copy(s.hdCfgBuf[:], payload)
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdFormatDisk, hik8000.CmdFormatDiskV50:
		var diskNo uint32
		if cmd == hik8000.CmdFormatDisk && len(payload) >= 4 {
			diskNo = binary.BigEndian.Uint32(payload[0:4])
		} else if len(payload) >= 8 {
			diskNo = binary.BigEndian.Uint32(payload[4:8])
		}
		s.formattedDisks = append(s.formattedDisks, diskNo)
		// Initial openLongLink ACK, then streamed format chunks [len, status, body].
		writeMCPHikResp(conn, 0, 1, 0, nil)
		prog := make([]byte, 16)
		binary.BigEndian.PutUint32(prog[0:4], 16)
		binary.BigEndian.PutUint32(prog[4:8], hik8000.ChunkFormatInProgress)
		binary.BigEndian.PutUint32(prog[8:12], diskNo)
		binary.BigEndian.PutUint32(prog[12:16], 100)
		_, _ = conn.Write(prog)
		done := make([]byte, 8)
		binary.BigEndian.PutUint32(done[0:4], 8)
		binary.BigEndian.PutUint32(done[4:8], hik8000.ChunkFormatSuccess)
		_, _ = conn.Write(done)
	case hik8000.CmdGetDiskQuotaCfg:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.quotaBuf[:]...))
	case hik8000.CmdSetDiskQuotaCfg:
		copy(s.quotaBuf[:], payload[4:])
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetWorkStateV30:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.workStateBuf[:]...))
	case hik8000.CmdGetCompressCfgV30:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.compressBuf[:]...))
	case hik8000.CmdSetCompressCfgV30:
		copy(s.compressBuf[:], payload[4:])
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetAudioInput:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.audioInBuf[:]...))
	case hik8000.CmdSetAudioInput:
		copy(s.audioInBuf[:], payload[4:])
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetAudioOutVolume:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.audioOutBuf[:]...))
	case hik8000.CmdSetAudioOutVolume:
		copy(s.audioOutBuf[:], payload[4:])
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetCompressCfgAud:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.talkCodecBuf[:]...))
	case hik8000.CmdSetCompressCfgAud:
		copy(s.talkCodecBuf[:], payload)
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetAlarmSoundMode:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.alarmSoundBuf[:]...))
	case hik8000.CmdSetAlarmSoundMode:
		copy(s.alarmSoundBuf[:], payload[4:])
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetPicCfgV30:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.picBuf[:]...))
	case hik8000.CmdSetPicCfgV30:
		copy(s.picBuf[:], payload[4:])
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetLogoOverlay:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.logoBuf[:]...))
	case hik8000.CmdSetLogoOverlay:
		copy(s.logoBuf[:], payload[4:])
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetExceptionCfgV30:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.excBuf[:]...))
	case hik8000.CmdSetExceptionCfgV30:
		copy(s.excBuf[:], payload)
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetEzvizAccessCfg:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.ezvizBuf[:]...))
	case hik8000.CmdSetEzvizAccessCfg:
		copy(s.ezvizBuf[:], payload[4:])
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetRTSPCfg:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.rtspBuf[:]...))
	case hik8000.CmdSetRTSPCfg:
		copy(s.rtspBuf[:], payload)
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetNetCfgV30:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.netBuf[:]...))
	case hik8000.CmdSetNetCfgV30:
		copy(s.netBuf[:], payload)
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetNATCfg:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.natBuf[:]...))
	case hik8000.CmdSetNATCfg:
		copy(s.natBuf[:], payload)
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetWiFiCfg:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.wifiBuf[:]...))
	case hik8000.CmdSetWiFiCfg:
		copy(s.wifiBuf[:], payload)
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetWiFiStatus:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.wifiStatusBuf[:]...))
	case hik8000.CmdGetSecurityCfg:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.secBuf[:]...))
	case hik8000.CmdSetSecurityCfg:
		copy(s.secBuf[:], payload[4:])
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetZoneAndDST:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.zoneBuf[:]...))
	case hik8000.CmdSetZoneAndDST:
		copy(s.zoneBuf[:], payload)
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetTime:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.timeBuf[:]...))
	case hik8000.CmdSetTime:
		copy(s.timeBuf[:], payload)
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetNTP:
		writeMCPHikResp(conn, 0, 1, 0, append([]byte(nil), s.ntpBuf[:]...))
	case hik8000.CmdSetNTP:
		copy(s.ntpBuf[:], payload)
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdPTZControl, hik8000.CmdPTZControlSpeed:
		if len(payload) >= 12 {
			s.lastPTZCmd = binary.BigEndian.Uint32(payload[4:8])
			s.lastPTZArg = binary.BigEndian.Uint32(payload[8:12])
		}
		writeMCPHikResp(conn, 0, 1, 0, nil)
	case hik8000.CmdGetDeviceAbility:
		switch binary.BigEndian.Uint32(payload[0:4]) {
		case hik8000.AbilitySoftHardware:
			writeMCPHikResp(conn, 0, 1, 0, []byte(`<BasicCapability><SoftwareCapability><ShelterSupport>1</ShelterSupport><LogoOverlay>1</LogoOverlay><QuotaRatio>1</QuotaRatio><PTZSupport>1</PTZSupport></SoftwareCapability></BasicCapability>`))
		case hik8000.AbilityEncodeAllV20:
			writeMCPHikResp(conn, 0, 1, 0, []byte(`<AudioVideoCompressInfo><VideoEncodeType opt="1,10"/><MainAudioEncodeType opt="1,2,7"/><MainChannel><VideoResolutionList><VideoResolutionEntry><Index>169</Index><Name>2880*1616</Name></VideoResolutionEntry></VideoResolutionList></MainChannel></AudioVideoCompressInfo>`))
		case hik8000.AbilityIPCFrontParam:
			writeMCPHikResp(conn, 0, 1, 0, []byte(`<CAMERAPARA><WDR><WDREnabled opt="0,1"/></WDR></CAMERAPARA>`))
		case hik8000.AbilityDeviceInfo:
			if strings.Contains(string(payload[4:]), "PTZAbility") {
				writeMCPHikResp(conn, 0, 1, 0, []byte(`<PTZAbility><PTZChannel><maxPresetNum>32</maxPresetNum></PTZChannel></PTZAbility>`))
			} else {
				writeMCPHikResp(conn, 0, 1, 0, []byte(`<EventAbility><EventChannel><MotionDetection/></EventChannel></EventAbility>`))
			}
		default:
			writeMCPHikResp(conn, 0, 13, 0, nil)
		}
	default:
		writeMCPHikResp(conn, 0, 13, 0, nil)
	}
}

func callMCPToolOK(t *testing.T, srv *Server, name string, args map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args for %s: %v", name, err)
	}
	res, err := srv.Registry().Call(context.Background(), name, raw)
	if err != nil {
		t.Fatalf("%s returned err: %v (res=%+v)", name, err, res)
	}
	if res.IsError || len(res.Content) == 0 {
		t.Fatalf("%s returned error ToolResult: %+v", name, res)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(res.Content[0].Text)); err != nil {
		t.Fatalf("%s returned invalid JSON (%v): %s", name, err, res.Content[0].Text)
	}
	return compact.String()
}

func TestTools_IVMSFullParity_All30Tools(t *testing.T) {
	fake := startFakeMCPIVMSHik(t)
	restore := camera.SetHik8000DialFuncForTest(func(ctx context.Context, _ string, _ bool) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", fake.addr)
	})
	t.Cleanup(restore)

	_, inv, srv := newTestSetup(t)
	if err := inv.Upsert(config.Device{
		ID:       "ezviz-mcp-1",
		Name:     "EZVIZ MCP Test",
		Host:     "127.0.0.1",
		Port:     8000,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: testMCPIVMSCred,
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	// 1. Storage info, property, and format safety guard + confirmed format
	if txt := callMCPToolOK(t, srv, "kspcam_get_storage", map[string]any{"id": "ezviz-mcp-1"}); !strings.Contains(txt, "SD-0") {
		t.Fatalf("kspcam_get_storage unexpected: %s", txt)
	}
	// Safety guard: confirm=false MUST fail without formatting!
	if res, err := srv.Registry().Call(context.Background(), "kspcam_format_storage", []byte(`{"id":"ezviz-mcp-1","name":"SD-0","confirm":false}`)); err == nil || !res.IsError {
		t.Fatalf("expected confirm=false error on kspcam_format_storage")
	}
	callMCPToolOK(t, srv, "kspcam_format_storage", map[string]any{"id": "ezviz-mcp-1", "name": "SD-0", "confirm": true})
	fake.mu.Lock()
	if len(fake.formattedDisks) != 1 || fake.formattedDisks[0] != 0 {
		fake.mu.Unlock()
		t.Fatalf("formattedDisks = %v, want [0]", fake.formattedDisks)
	}
	fake.mu.Unlock()
	callMCPToolOK(t, srv, "kspcam_set_storage_property", map[string]any{"id": "ezviz-mcp-1", "hdNo": 0, "attr": 2, "recycle": true})

	// 2. Device time + ZONEANDDST
	if txt := callMCPToolOK(t, srv, "kspcam_get_device_time", map[string]any{"id": "ezviz-mcp-1"}); !strings.Contains(txt, `"timezoneIndex":26`) {
		t.Fatalf("kspcam_get_device_time unexpected: %s", txt)
	}
	if txt := callMCPToolOK(t, srv, "kspcam_set_device_time", map[string]any{"id": "ezviz-mcp-1", "timezoneIndex": 28, "dstEnabled": true, "dstBiasMin": 30}); !strings.Contains(txt, `"timezoneIndex":28`) {
		t.Fatalf("kspcam_set_device_time unexpected: %s", txt)
	}

	// 3. PTZ move & preset
	callMCPToolOK(t, srv, "kspcam_ptz_move", map[string]any{"id": "ezviz-mcp-1", "code": "Right", "speed": 5, "start": true})
	callMCPToolOK(t, srv, "kspcam_ptz_preset", map[string]any{"id": "ezviz-mcp-1", "code": "GotoPreset", "preset": 4})
	fake.mu.Lock()
	if fake.lastPTZCmd != hik8000.PTZGotoPreset || fake.lastPTZArg != 4 {
		fake.mu.Unlock()
		t.Fatalf("lastPTZ = (%d, %d), want (%d, 4)", fake.lastPTZCmd, fake.lastPTZArg, hik8000.PTZGotoPreset)
	}
	fake.mu.Unlock()
	if res, err := srv.Registry().Call(context.Background(), "kspcam_ptz_preset", []byte(`{"id":"ezviz-mcp-1","code":"GotoPreset","preset":99}`)); err == nil || !res.IsError {
		t.Fatalf("expected out-of-range preset error")
	}

	// 4. Network, Wi-Fi (no PSK leak!), Disable Wi-Fi, Channel Info
	callMCPToolOK(t, srv, "kspcam_set_network", map[string]any{"id": "ezviz-mcp-1", "interface": "1", "dhcpEnable": true})
	if txt := callMCPToolOK(t, srv, "kspcam_get_wifi", map[string]any{"id": "ezviz-mcp-1"}); !strings.Contains(txt, "Arena-WiFi") || strings.Contains(txt, testMCPIVMSPSK) {
		t.Fatalf("kspcam_get_wifi unexpected or leaked PSK: %s", txt)
	}
	if txt := callMCPToolOK(t, srv, "kspcam_set_wifi", map[string]any{"id": "ezviz-mcp-1", "ssid": "Club-5G", "password": testMCPIVMSPSK}); strings.Contains(txt, testMCPIVMSPSK) {
		t.Fatalf("kspcam_set_wifi echoed passphrase: %s", txt)
	}
	callMCPToolOK(t, srv, "kspcam_set_wifi", map[string]any{"id": "ezviz-mcp-1", "disable": true})
	if txt := callMCPToolOK(t, srv, "kspcam_get_channel_info", map[string]any{"id": "ezviz-mcp-1"}); !strings.Contains(txt, "Table 01") {
		t.Fatalf("kspcam_get_channel_info unexpected: %s", txt)
	}

	// 5. Phase A/B/C tools
	if txt := callMCPToolOK(t, srv, "kspcam_get_record_schedule", map[string]any{"id": "ezviz-mcp-1"}); !strings.Contains(txt, `"mode":"event"`) {
		t.Fatalf("kspcam_get_record_schedule unexpected: %s", txt)
	}
	if txt := callMCPToolOK(t, srv, "kspcam_set_record_schedule", map[string]any{"id": "ezviz-mcp-1", "mode": "continuous", "audioRec": true}); !strings.Contains(txt, `"mode":"continuous"`) {
		t.Fatalf("kspcam_set_record_schedule unexpected: %s", txt)
	}
	if txt := callMCPToolOK(t, srv, "kspcam_get_audio", map[string]any{"id": "ezviz-mcp-1"}); !strings.Contains(txt, `"vendor":"hikvision"`) {
		t.Fatalf("kspcam_get_audio unexpected: %s", txt)
	}
	if txt := callMCPToolOK(t, srv, "kspcam_set_audio", map[string]any{"id": "ezviz-mcp-1", "alarmSoundMode": 2, "speakerVolume": 50}); !strings.Contains(txt, `"alarmSoundMode":2`) {
		t.Fatalf("kspcam_set_audio unexpected: %s", txt)
	}
	if txt := callMCPToolOK(t, srv, "kspcam_get_osd_config", map[string]any{"id": "ezviz-mcp-1"}); !strings.Contains(txt, `"channelName":"Table 01"`) {
		t.Fatalf("kspcam_get_osd_config unexpected: %s", txt)
	}
	if txt := callMCPToolOK(t, srv, "kspcam_set_osd_config", map[string]any{"id": "ezviz-mcp-1", "channelName": "Table 09", "logoOverlayEnabled": false}); !strings.Contains(txt, `"channelName":"Table 09"`) {
		t.Fatalf("kspcam_set_osd_config unexpected: %s", txt)
	}
	callMCPToolOK(t, srv, "kspcam_get_privacy_mask", map[string]any{"id": "ezviz-mcp-1"})
	if txt := callMCPToolOK(t, srv, "kspcam_set_privacy_mask", map[string]any{"id": "ezviz-mcp-1", "enabled": true, "zones": []map[string]any{{"x": 10, "y": 20, "w": 100, "h": 80}}}); !strings.Contains(txt, `"enabled":true`) {
		t.Fatalf("kspcam_set_privacy_mask unexpected: %s", txt)
	}
	callMCPToolOK(t, srv, "kspcam_get_motion", map[string]any{"id": "ezviz-mcp-1"})
	if txt := callMCPToolOK(t, srv, "kspcam_set_motion", map[string]any{"id": "ezviz-mcp-1", "enabled": true, "sensitivity": 4, "fullScreen": true}); !strings.Contains(txt, `"sensitivity":4`) {
		t.Fatalf("kspcam_set_motion unexpected: %s", txt)
	}

	// 6. Phase D tools (with zero verifCode leak assertion!)
	callMCPToolOK(t, srv, "kspcam_get_exceptions", map[string]any{"id": "ezviz-mcp-1"})
	if txt := callMCPToolOK(t, srv, "kspcam_set_exceptions", map[string]any{"id": "ezviz-mcp-1", "items": []map[string]any{{"key": "diskError", "email": true}}}); !strings.Contains(txt, `"email":true`) {
		t.Fatalf("kspcam_set_exceptions unexpected: %s", txt)
	}
	if txt := callMCPToolOK(t, srv, "kspcam_get_ezviz_cloud", map[string]any{"id": "ezviz-mcp-1"}); strings.Contains(txt, testMCPIVMSVerif) || !strings.Contains(txt, `"hasVerifCode":true`) {
		t.Fatalf("kspcam_get_ezviz_cloud unexpected or leaked verifCode: %s", txt)
	}
	if txt := callMCPToolOK(t, srv, "kspcam_set_ezviz_cloud", map[string]any{"id": "ezviz-mcp-1", "enabled": false}); strings.Contains(txt, testMCPIVMSVerif) || !strings.Contains(txt, `"enabled":false`) {
		t.Fatalf("kspcam_set_ezviz_cloud unexpected or leaked verifCode: %s", txt)
	}
	callMCPToolOK(t, srv, "kspcam_get_network_advanced", map[string]any{"id": "ezviz-mcp-1"})
	if txt := callMCPToolOK(t, srv, "kspcam_set_network_advanced", map[string]any{"id": "ezviz-mcp-1", "rtspPort": 1554}); !strings.Contains(txt, `"rebootRecommended":true`) {
		t.Fatalf("kspcam_set_network_advanced unexpected: %s", txt)
	}
	callMCPToolOK(t, srv, "kspcam_get_security", map[string]any{"id": "ezviz-mcp-1"})
	if txt := callMCPToolOK(t, srv, "kspcam_set_security", map[string]any{"id": "ezviz-mcp-1", "deviceName": "Arena-Cam-01", "antiAttackEnabled": true}); !strings.Contains(txt, `"deviceName":"Arena-Cam-01"`) {
		t.Fatalf("kspcam_set_security unexpected: %s", txt)
	}
	if txt := callMCPToolOK(t, srv, "kspcam_get_capabilities", map[string]any{"id": "ezviz-mcp-1"}); !strings.Contains(txt, `"maxPresets":32`) || !strings.Contains(txt, `"2880x1616"`) {
		t.Fatalf("kspcam_get_capabilities unexpected: %s", txt)
	}
}
