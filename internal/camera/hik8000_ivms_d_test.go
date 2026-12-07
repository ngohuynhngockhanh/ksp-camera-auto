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
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

const (
	testIVMSDFixtureCred      = "UnitTestCred#D1"
	testIVMSDFixtureVerifCode = "V7K4M2"
)

type fakeIVMSDHikServer struct {
	ln   net.Listener
	port int
	cred string

	mu             sync.Mutex
	lastChannel    map[uint32]uint32
	abilityTypes   []uint32
	rejectNAT      bool
	rejectRTSP     bool
	rejectSecurity bool

	excBuf    [hik8000.ExceptionCfgV30Size]byte
	ezvizBuf  [hik8000.EzvizAccessCfgSize]byte
	rtspBuf   [hik8000.RTSPCfgSize]byte
	netBuf    [hik8000.NetCfgV30Size]byte
	natBuf    [hik8000.NATCfgSize]byte
	wifiBuf   [hik8000.WiFiCfgSize]byte
	secBuf    [hik8000.SecurityCfgSize]byte
	devCfgBuf [hik8000.DeviceCfgV40Size]byte
	zoneBuf   [hik8000.ZoneAndDSTCfgSize]byte
	picBuf    [hik8000.PicCfgV30Size]byte
}

func startFakeIVMSDHikServer(t *testing.T) *fakeIVMSDHikServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake ivms-d server: %v", err)
	}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	s := &fakeIVMSDHikServer{
		ln:          ln,
		port:        port,
		cred:        testIVMSDFixtureCred,
		lastChannel: map[uint32]uint32{},
	}

	// 1. Seed ExceptionCfgV30 (644B): slot 1 (diskError) has AudioWarning | NotifyCenter | EMap(0x40) + alarmOut bit 2 + tail sentinel.
	binary.BigEndian.PutUint32(s.excBuf[0:4], hik8000.ExceptionCfgV30Size)
	off1 := 4 + hik8000.ExceptionSlotDiskError*20
	binary.BigEndian.PutUint32(s.excBuf[off1:off1+4], hik8000.ExceptionHandleAudioWarning|hik8000.ExceptionHandleNotifyCenter|hik8000.ExceptionHandleEMap)
	s.excBuf[off1+4] = 0x04 // RelAlarmOut bit 2
	s.excBuf[off1+19] = 0xAB
	// Untouched slot 10 sentinel
	off10 := 4 + 10*20
	binary.BigEndian.PutUint32(s.excBuf[off10:off10+4], hik8000.ExceptionHandleUploadFTP)

	// 2. Seed EzvizAccessCfg (516B BE16): enabled, online, domain, verifCode, operateCode sentinel.
	for i := range s.ezvizBuf {
		s.ezvizBuf[i] = byte(0x40 ^ (i & 0x1F))
	}
	binary.BigEndian.PutUint16(s.ezvizBuf[0:2], hik8000.EzvizAccessCfgSize)
	s.ezvizBuf[2] = 0
	s.ezvizBuf[3] = 0
	s.ezvizBuf[0x04] = 1
	s.ezvizBuf[0x05] = hik8000.EzvizStatusOnline
	s.ezvizBuf[0x06] = hik8000.EzvizRedirectYes
	clear(s.ezvizBuf[0x07:0x47])
	copy(s.ezvizBuf[0x07:0x47], "litedev.vn.ezvizlife.com")
	s.ezvizBuf[0x47] = 0xFF
	clear(s.ezvizBuf[0x48:0x68])
	copy(s.ezvizBuf[0x48:0x68], testIVMSDFixtureVerifCode)
	s.ezvizBuf[0x68] = hik8000.EzvizNetModeAuto
	s.ezvizBuf[0x69] = 0
	s.ezvizBuf[0x6A] = 0

	// 3. Seed RTSPCfg (60B): Port=554, RTSPSPort=322, sentinel byte [59]=0x7E.
	binary.BigEndian.PutUint32(s.rtspBuf[0:4], hik8000.RTSPCfgSize)
	binary.BigEndian.PutUint16(s.rtspBuf[0x04:0x06], 554)
	binary.BigEndian.PutUint16(s.rtspBuf[0x2E:0x30], 322)
	s.rtspBuf[59] = 0x7E

	// 4. Seed NetCfgV30 (492B): NIC0 IP 192.168.1.230, SDKPort=8000, MTU=1500, HTTPPort=80.
	binary.BigEndian.PutUint32(s.netBuf[0:4], hik8000.NetCfgV30Size)
	// NIC0 IP 192.168.1.230 reversed -> [230, 1, 168, 192]
	s.netBuf[0x04], s.netBuf[0x05], s.netBuf[0x06], s.netBuf[0x07] = 230, 1, 168, 192
	// NIC0 Mask 255.255.255.0 reversed -> [0, 255, 255, 255]
	s.netBuf[0x1C], s.netBuf[0x1D], s.netBuf[0x1E], s.netBuf[0x1F] = 0, 255, 255, 255
	binary.BigEndian.PutUint16(s.netBuf[0x38:0x3A], 8000) // DVRPort
	binary.BigEndian.PutUint16(s.netBuf[0x3A:0x3C], 1500) // MTU
	s.netBuf[0xD2] = hik8000.DHCPEnabled
	binary.BigEndian.PutUint16(s.netBuf[0x14E:0x150], 80) // HTTPPort
	s.netBuf[0x1EB] = 0xCD                                // sentinel

	// 5. Seed NATCfg (240B): UPnP=true, NAT=true, FriendName="EZVIZ-NAT".
	binary.BigEndian.PutUint32(s.natBuf[0:4], hik8000.NATCfgSize)
	binary.BigEndian.PutUint16(s.natBuf[0x04:0x06], 1)
	binary.BigEndian.PutUint16(s.natBuf[0x06:0x08], 1)
	copy(s.natBuf[0x50:0x90], "EZVIZ-NAT")
	s.natBuf[0xEF] = 0x55

	// 6. Seed WiFiCfg (236B): CloseWiFi=0, SSID="OfficeWiFi", WPA2-PSK with PSK bytes in Raw.
	binary.BigEndian.PutUint32(s.wifiBuf[0:4], hik8000.WiFiCfgSize)
	s.wifiBuf[0x12] = 0
	copy(s.wifiBuf[0x30:0x50], "OfficeWiFi")
	binary.BigEndian.PutUint32(s.wifiBuf[0x54:0x58], hik8000.WiFiSecurityWPA2PSK)
	binary.BigEndian.PutUint32(s.wifiBuf[0x58:0x5C], 12)
	copy(s.wifiBuf[0x5C:0x9B], "FixturePSK12")

	// 7. Seed SecurityCfg (40B BE16): CommuMode=0, WebAuth=1, RTSPAuth=0, Telnet=0, SSH=0, LoginLock=0(Enabled!), StreamEncrypt=0, AntiAttack=0.
	binary.BigEndian.PutUint16(s.secBuf[0:2], hik8000.SecurityCfgSize)
	s.secBuf[0x04] = hik8000.SecurityCommuCompat
	s.secBuf[0x07] = hik8000.SecurityWebAuthBasic
	s.secBuf[0x08] = hik8000.SecurityRTSPAuthDisable
	s.secBuf[0x09] = 0
	s.secBuf[0x0A] = 0
	s.secBuf[0x0B] = 0 // 0 = Enabled (inverted wire polarity!)
	s.secBuf[0x0C] = 0
	s.secBuf[0x0D] = 0
	s.secBuf[0x27] = 0x9E // reserved sentinel

	// 8. Seed DeviceCfgV40 (180B): DeviceName="EZVIZ H6c", RecycleRecord=1.
	binary.BigEndian.PutUint32(s.devCfgBuf[0:4], hik8000.DeviceCfgV40Size)
	copy(s.devCfgBuf[0x04:0x24], "EZVIZ H6c")
	binary.BigEndian.PutUint32(s.devCfgBuf[0x28:0x2C], 1)
	copy(s.devCfgBuf[0x2C:0x5C], "CS-H6c-R105-PHASED001")
	s.devCfgBuf[0xB3] = 0x6F

	// 9. Seed ZoneAndDSTCfg (68B): TimeZoneIndex=26 (UTC+7), EnableDST=0, DSTBiasMin=60.
	binary.BigEndian.PutUint32(s.zoneBuf[0:4], hik8000.ZoneAndDSTCfgSize)
	binary.BigEndian.PutUint32(s.zoneBuf[0x04:0x08], 26)
	s.zoneBuf[0x0A] = 0x77 // byRes1 sentinel
	binary.BigEndian.PutUint32(s.zoneBuf[0x14:0x18], 0)
	s.zoneBuf[0x18] = 60
	s.zoneBuf[0x1A] = 0x88                               // byRes2 sentinel
	binary.BigEndian.PutUint32(s.zoneBuf[0x1C:0x20], 2)  // Begin month=March(2)
	binary.BigEndian.PutUint32(s.zoneBuf[0x30:0x34], 10) // End month=Nov(10)

	// 10. Seed PicCfgV30 (1968B) for profile.SetOSD test.
	binary.BigEndian.PutUint32(s.picBuf[0:4], hik8000.PicCfgV30Size)
	copy(s.picBuf[0x04:0x24], "OldName")
	binary.BigEndian.PutUint32(s.picBuf[0x68:0x6C], 0)
	s.picBuf[0x700] = 0xBE // sentinel

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *fakeIVMSDHikServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *fakeIVMSDHikServer) handleConn(conn net.Conn) {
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
		const chal = "EzvizIVMSDChallenge12345678901"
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
		binary.BigEndian.PutUint32(devInfo[0x00:0x04], 0x6001)
		copy(devInfo[0x04:0x34], "CS-H6c-R105-1J5WF0120240101CCWR000000099")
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

	case hik8000.CmdGetExceptionCfgV30:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.excBuf[:]...))
	case hik8000.CmdSetExceptionCfgV30:
		if len(payload) != hik8000.ExceptionCfgV30Size {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.excBuf[:], payload)
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetEzvizAccessCfg:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.ezvizBuf[:]...))
	case hik8000.CmdSetEzvizAccessCfg:
		if len(payload) != 4+hik8000.EzvizAccessCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.ezvizBuf[:], payload[4:])
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetRTSPCfg:
		if s.rejectRTSP {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.rtspBuf[:]...))
	case hik8000.CmdSetRTSPCfg:
		if len(payload) != hik8000.RTSPCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.rtspBuf[:], payload)
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetNetCfgV30:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.netBuf[:]...))
	case hik8000.CmdSetNetCfgV30:
		if len(payload) != hik8000.NetCfgV30Size {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.netBuf[:], payload)
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetNATCfg:
		if s.rejectNAT {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.natBuf[:]...))
	case hik8000.CmdSetNATCfg:
		if len(payload) != hik8000.NATCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.natBuf[:], payload)
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetWiFiCfg:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.wifiBuf[:]...))
	case hik8000.CmdSetWiFiCfg:
		if len(payload) != hik8000.WiFiCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.wifiBuf[:], payload)
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetSecurityCfg:
		if s.rejectSecurity {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		if len(payload) < 4 || binary.BigEndian.Uint32(payload[0:4]) < 1 {
			writeFakeResp(conn, 0, 7, 0, nil)
			return
		}
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.secBuf[:]...))
	case hik8000.CmdSetSecurityCfg:
		if len(payload) != 4+hik8000.SecurityCfgSize || binary.BigEndian.Uint32(payload[0:4]) < 1 {
			writeFakeResp(conn, 0, 7, 0, nil)
			return
		}
		copy(s.secBuf[:], payload[4:])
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

	case hik8000.CmdGetZoneAndDST:
		writeFakeResp(conn, 0, 1, 0, append([]byte(nil), s.zoneBuf[:]...))
	case hik8000.CmdSetZoneAndDST:
		if len(payload) != hik8000.ZoneAndDSTCfgSize {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.zoneBuf[:], payload)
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

	case hik8000.CmdGetDeviceAbility:
		if len(payload) < 4 {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		aType := binary.BigEndian.Uint32(payload[0:4])
		s.abilityTypes = append(s.abilityTypes, aType)
		inXML := string(payload[4:])
		switch aType {
		case hik8000.AbilitySoftHardware:
			writeFakeResp(conn, 0, 1, 0, []byte(`<BasicCapability><SoftwareCapability><ShelterSupport>1</ShelterSupport><LogoOverlay>1</LogoOverlay><ShowStringNumber>0</ShowStringNumber><QuotaRatio>1</QuotaRatio><PTZSupport>1</PTZSupport></SoftwareCapability></BasicCapability>`))
		case hik8000.AbilityEncodeAllV20:
			writeFakeResp(conn, 0, 1, 0, []byte(`<AudioVideoCompressInfo><VideoEncodeType opt="1,10"/><MainAudioEncodeType opt="1,2,7"/><VoiceTalkEncodeType opt="1,2,7"/><MainChannel><VideoResolutionList><VideoResolutionEntry><Index>169</Index><Name>2880*1616</Name></VideoResolutionEntry><VideoResolutionEntry><Index>27</Index><Name>1920*1080</Name></VideoResolutionEntry></VideoResolutionList></MainChannel><SubChannelList><SubChannelEntry><VideoResolutionList><VideoResolutionEntry><Index>3</Index><Name>768*432</Name></VideoResolutionEntry><VideoResolutionEntry><Index>27</Index><Name>1920*1080</Name></VideoResolutionEntry></VideoResolutionList></SubChannelEntry></SubChannelList></AudioVideoCompressInfo>`))
		case hik8000.AbilityIPCFrontParam:
			writeFakeResp(conn, 0, 1, 0, []byte(`<CAMERAPARA><WDR><WDREnabled opt="0,1"/></WDR><LightInhibit><LightInhibitEnable opt="0,1"/></LightInhibit><SmartIR><SmartIREnable opt="0,1"/></SmartIR></CAMERAPARA>`))
		case hik8000.AbilityNetApp:
			writeFakeResp(conn, 0, 1, 0, []byte(`<NetAppAbility><MTU min="500" max="9676"/><UPnP opt="0,1"/></NetAppAbility>`))
		case hik8000.AbilityDeviceInfo:
			if strings.Contains(inXML, "PTZAbility") {
				writeFakeResp(conn, 0, 1, 0, []byte(`<PTZAbility><PTZChannel><maxPresetNum>32</maxPresetNum></PTZChannel></PTZAbility>`))
			} else {
				writeFakeResp(conn, 0, 1, 0, []byte(`<EventAbility><EventChannel><MotionDetection/><Exception><exceptionType opt="diskFull,diskError,nicBroken,ipConflict,illAccess"/></Exception></EventChannel></EventAbility>`))
			}
		default:
			writeFakeResp(conn, 0, 13, 0, nil)
		}

	default:
		writeFakeResp(conn, 0, 13, 0, nil)
	}
}

func openFakeIVMSDCamera(t *testing.T, srv *fakeIVMSDHikServer) Camera {
	t.Helper()
	restore := SetHik8000DialFuncForTest(func(ctx context.Context, _ string, _ bool) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.ln.Addr().String())
	})
	t.Cleanup(restore)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cam, err := Open(ctx, config.Device{
		ID:          "ezviz-d-test",
		Name:        "Ban 07",
		ChannelName: "Ban 07 VIP",
		Host:        "127.0.0.1",
		Port:        8000,
		Vendor:      config.VendorHikvision,
		Username:    "admin",
		Password:    srv.cred,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("Open fake hik8000 camera: %v", err)
	}
	t.Cleanup(func() { _ = cam.Close() })
	return cam
}

func TestHik8000IVMSD_Exceptions_LosslessRMW(t *testing.T) {
	srv := startFakeIVMSDHikServer(t)
	cam := openFakeIVMSDCamera(t, srv)
	ctx := context.Background()

	em := cam.(ExceptionManager)
	got, err := em.GetExceptions(ctx)
	if err != nil {
		t.Fatalf("GetExceptions: %v", err)
	}
	if len(got.Items) != 5 {
		t.Fatalf("len(Items) = %d, want 5", len(got.Items))
	}
	if got.Items[1].Key != "diskError" || !got.Items[1].AudibleWarning || !got.Items[1].NotifyCenter || got.Items[1].Email {
		t.Fatalf("diskError mismatch: %+v", got.Items[1])
	}

	// Update diskError (turn off audible, turn on email) & illAccess (turn on monitorWarning).
	after, err := em.SetExceptions(ctx, ExceptionsUpdate{
		Items: []ExceptionItem{
			{Key: "diskError", AudibleWarning: false, NotifyCenter: true, Email: true},
			{Key: "illAccess", MonitorWarning: true, NotifyCenter: true},
		},
	})
	if err != nil {
		t.Fatalf("SetExceptions: %v", err)
	}
	if after.Items[1].AudibleWarning || !after.Items[1].Email || !after.Items[1].NotifyCenter {
		t.Fatalf("after diskError mismatch: %+v", after.Items[1])
	}
	if !after.Items[4].MonitorWarning || !after.Items[4].NotifyCenter {
		t.Fatalf("after illAccess mismatch: %+v", after.Items[4])
	}

	// Verify lossless RMW: EMap bit (0x40), RelAlarmOut bit 2, tail sentinel, and slot 10 all survived!
	srv.mu.Lock()
	off1 := 4 + hik8000.ExceptionSlotDiskError*20
	ht1 := binary.BigEndian.Uint32(srv.excBuf[off1 : off1+4])
	rel1 := srv.excBuf[off1+4]
	tail1 := srv.excBuf[off1+19]
	ht10 := binary.BigEndian.Uint32(srv.excBuf[4+10*20 : 4+10*20+4])
	srv.mu.Unlock()
	if (ht1 & hik8000.ExceptionHandleEMap) == 0 {
		t.Fatalf("EMap bit 0x40 clobbered during RMW (ht=0x%x)", ht1)
	}
	if rel1 != 0x04 || tail1 != 0xAB || ht10 != hik8000.ExceptionHandleUploadFTP {
		t.Fatalf("RMW clobbered untouched bytes: rel1=0x%x tail1=0x%x ht10=0x%x", rel1, tail1, ht10)
	}

	// Invalid key -> ErrInvalidParam
	if _, err := em.SetExceptions(ctx, ExceptionsUpdate{Items: []ExceptionItem{{Key: "nonExistent"}}}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("unknown exception key err = %v, want ErrInvalidParam", err)
	}
}

func TestHik8000IVMSD_EzvizCloud_RedactionAndRMW(t *testing.T) {
	srv := startFakeIVMSDHikServer(t)
	cam := openFakeIVMSDCamera(t, srv)
	ctx := context.Background()

	cm := cam.(EzvizCloudManager)
	got, err := cm.GetEzvizCloud(ctx)
	if err != nil {
		t.Fatalf("GetEzvizCloud: %v", err)
	}
	if !got.Enabled || !got.Online || got.DevStatus != 1 || got.Domain != "litedev.vn.ezvizlife.com" || !got.HasVerifCode {
		t.Fatalf("GetEzvizCloud mismatch: %+v", got)
	}
	js, _ := json.Marshal(got)
	if bytes.Contains(js, []byte(testIVMSDFixtureVerifCode)) {
		t.Fatalf("GET EzvizCloud JSON leaked verification code!")
	}

	// Capture original verifCode & operateCode raw bytes before disabling cloud.
	srv.mu.Lock()
	origVerif := append([]byte(nil), srv.ezvizBuf[0x48:0x68]...)
	origOperate := append([]byte(nil), srv.ezvizBuf[0x6C:0xAC]...)
	srv.mu.Unlock()

	f := false
	dom := "airgap.local"
	nm := 3
	tFlag := true
	after, err := cm.SetEzvizCloud(ctx, EzvizCloudUpdate{
		Enabled:      &f,
		Domain:       &dom,
		NetMode:      &nm,
		EnableTiming: &tFlag,
	})
	if err != nil {
		t.Fatalf("SetEzvizCloud: %v", err)
	}
	if after.Enabled || after.Domain != "airgap.local" || after.NetMode != 3 || !after.EnableTiming || !after.HasVerifCode {
		t.Fatalf("SetEzvizCloud read-back mismatch: %+v", after)
	}
	srv.mu.Lock()
	if !bytes.Equal(srv.ezvizBuf[0x48:0x68], origVerif) || !bytes.Equal(srv.ezvizBuf[0x6C:0xAC], origOperate) {
		srv.mu.Unlock()
		t.Fatalf("SetEzvizCloud without VerifCode clobbered existing verif/operate bytes")
	}
	srv.mu.Unlock()

	// Validation: oversized verifCode returns ErrInvalidParam without echoing secret.
	oversized := strings.Repeat("Z", 40)
	if _, err := cm.SetEzvizCloud(ctx, EzvizCloudUpdate{VerifCode: &oversized}); !errors.Is(err, ErrInvalidParam) || strings.Contains(err.Error(), oversized) {
		t.Fatalf("oversized verifCode err = %v (must be ErrInvalidParam and not echo value)", err)
	}
}

func TestHik8000IVMSD_NetworkAdvanced_And_DisableWiFi(t *testing.T) {
	srv := startFakeIVMSDHikServer(t)
	cam := openFakeIVMSDCamera(t, srv)
	ctx := context.Background()

	nm := cam.(NetworkAdvancedManager)
	got, err := nm.GetNetworkAdvanced(ctx)
	if err != nil {
		t.Fatalf("GetNetworkAdvanced: %v", err)
	}
	if got.RTSPPort != 554 || got.HTTPPort != 80 || got.SDKPort != 8000 || got.MTU != 1500 || !got.UPnPEnabled || !got.NATEnabled || !got.RebootRequiredOnPortChange {
		t.Fatalf("GetNetworkAdvanced mismatch: %+v", got)
	}

	// 1. Update MTU + UPnP only -> rebootRecommended MUST be false!
	mtu := 1480
	f := false
	after1, reboot1, err := nm.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{
		MTU:         &mtu,
		UPnPEnabled: &f,
		NATEnabled:  &f,
	})
	if err != nil {
		t.Fatalf("SetNetworkAdvanced(MTU/NAT): %v", err)
	}
	if reboot1 {
		t.Fatalf("expected rebootRecommended=false when only MTU/UPnP/NAT changed")
	}
	if after1.MTU != 1480 || after1.UPnPEnabled || after1.NATEnabled {
		t.Fatalf("after1 mismatch: %+v", after1)
	}

	// 2. Update RTSP + HTTP port -> rebootRecommended MUST be true!
	rtsp := 1554
	httpP := 8080
	after2, reboot2, err := nm.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{
		RTSPPort: &rtsp,
		HTTPPort: &httpP,
	})
	if err != nil {
		t.Fatalf("SetNetworkAdvanced(ports): %v", err)
	}
	if !reboot2 {
		t.Fatalf("expected rebootRecommended=true when RTSP/HTTP port changed")
	}
	if after2.RTSPPort != 1554 || after2.HTTPPort != 8080 || after2.SDKPort != 8000 || after2.MTU != 1480 {
		t.Fatalf("after2 mismatch: %+v", after2)
	}

	// Verify NetCfgV30 IP/sentinel untouched
	srv.mu.Lock()
	if srv.netBuf[0x04] != 230 || srv.netBuf[0x1EB] != 0xCD {
		srv.mu.Unlock()
		t.Fatalf("NetCfgV30 IP or sentinel clobbered")
	}
	srv.mu.Unlock()

	// Validation
	badMTU := 200
	if _, _, err := nm.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{MTU: &badMTU}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("bad MTU err = %v, want ErrInvalidParam", err)
	}
	badPort := 0
	if _, _, err := nm.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{RTSPPort: &badPort}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("bad RTSPPort err = %v, want ErrInvalidParam", err)
	}

	// 3. DisableWiFi (CloseWiFi=true) preserving PSK in Raw
	srv.mu.Lock()
	origPSK := append([]byte(nil), srv.wifiBuf[0x5C:0x9B]...)
	srv.mu.Unlock()
	wd := cam.(WiFiDisabler)
	if err := wd.DisableWiFi(ctx); err != nil {
		t.Fatalf("DisableWiFi: %v", err)
	}
	srv.mu.Lock()
	if srv.wifiBuf[0x12] != 1 {
		srv.mu.Unlock()
		t.Fatalf("wifiBuf[0x12] CloseWiFi = %d, want 1", srv.wifiBuf[0x12])
	}
	if !bytes.Equal(srv.wifiBuf[0x5C:0x9B], origPSK) {
		srv.mu.Unlock()
		t.Fatalf("DisableWiFi clobbered existing PSK bytes in Raw")
	}
	srv.mu.Unlock()
}

func TestHik8000IVMSD_Security_ZoneDST_Capabilities_And_ApplyOSD(t *testing.T) {
	srv := startFakeIVMSDHikServer(t)
	cam := openFakeIVMSDCamera(t, srv)
	ctx := context.Background()

	// 1. SecurityManager (including inverted byIllegalLoginLock & ch>=1)
	sm := cam.(SecurityManager)
	sec, err := sm.GetSecurityConfig(ctx)
	if err != nil {
		t.Fatalf("GetSecurityConfig: %v", err)
	}
	if sec.DeviceName != "EZVIZ H6c" || !sec.RecycleRecord || !sec.LoginLockEnabled || sec.WebAuth != 1 || sec.RTSPAuth != 0 {
		t.Fatalf("GetSecurityConfig mismatch: %+v", sec)
	}
	srv.mu.Lock()
	if srv.lastChannel[hik8000.CmdGetSecurityCfg] < 1 {
		srv.mu.Unlock()
		t.Fatalf("CmdGetSecurityCfg sent ch=%d, want >= 1", srv.lastChannel[hik8000.CmdGetSecurityCfg])
	}
	srv.mu.Unlock()

	newName := "Cam-Gate-01"
	webAuth := 0
	rtspAuth := 2
	lockOff := false
	antiOn := true
	secAfter, err := sm.SetSecurityConfig(ctx, SecurityConfigUpdate{
		DeviceName:        &newName,
		WebAuth:           &webAuth,
		RTSPAuth:          &rtspAuth,
		LoginLockEnabled:  &lockOff,
		AntiAttackEnabled: &antiOn,
	})
	if err != nil {
		t.Fatalf("SetSecurityConfig: %v", err)
	}
	if secAfter.DeviceName != "Cam-Gate-01" || secAfter.WebAuth != 0 || secAfter.RTSPAuth != 2 || secAfter.LoginLockEnabled || !secAfter.AntiAttackEnabled {
		t.Fatalf("SetSecurityConfig mismatch: %+v", secAfter)
	}
	srv.mu.Lock()
	if srv.secBuf[0x0B] != 1 || srv.secBuf[0x27] != 0x9E {
		srv.mu.Unlock()
		t.Fatalf("inverted LoginLock wire byte = %d (want 1) or sentinel clobbered (0x%x)", srv.secBuf[0x0B], srv.secBuf[0x27])
	}
	srv.mu.Unlock()

	// 2. ZoneDSTManager
	zm := cam.(ZoneDSTManager)
	z, err := zm.GetZoneAndDST(ctx)
	if err != nil {
		t.Fatalf("GetZoneAndDST: %v", err)
	}
	if z.TimezoneIndex != 26 || z.DSTEnabled || z.DSTBiasMin != 60 || z.BeginPoint == nil || z.BeginPoint.Month != 2 {
		t.Fatalf("GetZoneAndDST mismatch: %+v", z)
	}
	tzIdx := 28
	dstOn := true
	bias := 30
	zAfter, err := zm.SetZoneAndDST(ctx, ZoneAndDSTUpdate{
		TimezoneIndex: &tzIdx,
		DSTEnabled:    &dstOn,
		DSTBiasMin:    &bias,
	})
	if err != nil {
		t.Fatalf("SetZoneAndDST: %v", err)
	}
	if zAfter.TimezoneIndex != 28 || !zAfter.DSTEnabled || zAfter.DSTBiasMin != 30 {
		t.Fatalf("SetZoneAndDST mismatch: %+v", zAfter)
	}
	srv.mu.Lock()
	if srv.zoneBuf[0x0A] != 0x77 || srv.zoneBuf[0x1A] != 0x88 {
		srv.mu.Unlock()
		t.Fatalf("ZoneAndDST RMW clobbered reserved bytes")
	}
	srv.mu.Unlock()

	// 3. CapabilitiesManager (never calls t=7!)
	cm := cam.(CapabilitiesManager)
	caps, err := cm.GetDeviceCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetDeviceCapabilities: %v", err)
	}
	if !caps.HasWDR || !caps.HasHLC || !caps.HasSmartIR || !caps.HasPrivacyMask || !caps.HasLogoOverlay ||
		caps.ShowStringNumber != 0 || !caps.PTZSupported || caps.MaxPresets != 32 || !caps.QuotaRatioSupported {
		t.Fatalf("GetDeviceCapabilities flags mismatch: %+v", caps)
	}
	if len(caps.Resolutions) != 3 || caps.Resolutions[0] != "2880x1616" {
		t.Fatalf("Resolutions deduplication mismatch: %+v", caps.Resolutions)
	}
	srv.mu.Lock()
	for _, aType := range srv.abilityTypes {
		if aType == hik8000.AbilityRAIDUnsafe {
			srv.mu.Unlock()
			t.Fatalf("GetDeviceCapabilities must NEVER call unsafe t=7")
		}
	}
	srv.mu.Unlock()

	// 4. Bulk Profile SetOSD on hikCamera.Apply()
	steps := cam.Apply(ctx, Profile{
		SetOSD:   true,
		OSDLines: []string{"{name}"},
	}, nil)
	if len(steps) != 1 || !steps[0].OK {
		t.Fatalf("Apply(SetOSD) steps = %+v, want 1 OK step", steps)
	}
	name, _, enabled, _, err := cam.ChannelInfo(ctx, 0)
	if err != nil || name != "Ban 07 VIP" || len(enabled) == 0 || !enabled[0] {
		t.Fatalf("after Apply(SetOSD) ChannelInfo = (%q, %v, %v)", name, enabled, err)
	}
}

func TestHik8000IVMSD_HTTPOnlyReturnsUnsupported(t *testing.T) {
	ctx := context.Background()
	h := &hikCamera{} // HTTP-only (sdk == nil)

	if _, err := h.GetExceptions(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("GetExceptions err = %v, want ErrUnsupported", err)
	}
	if _, err := h.GetEzvizCloud(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("GetEzvizCloud err = %v, want ErrUnsupported", err)
	}
	if _, err := h.GetNetworkAdvanced(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("GetNetworkAdvanced err = %v, want ErrUnsupported", err)
	}
	if err := h.DisableWiFi(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("DisableWiFi err = %v, want ErrUnsupported", err)
	}
	if _, err := h.GetSecurityConfig(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("GetSecurityConfig err = %v, want ErrUnsupported", err)
	}
	if _, err := h.GetZoneAndDST(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("GetZoneAndDST err = %v, want ErrUnsupported", err)
	}
	if _, err := h.GetDeviceCapabilities(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("GetDeviceCapabilities err = %v, want ErrUnsupported", err)
	}
}
