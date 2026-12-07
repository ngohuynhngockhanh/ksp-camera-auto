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
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

type fakeCCDHikServer struct {
	ln          net.Listener
	port        int
	password    string
	support2    byte
	support6    byte
	rejectEx    bool
	mu          sync.Mutex
	ccdBuf      [hik8000.CCDParamCfgSize]byte
	ccdExBuf    [hik8000.CCDParamCfgExSize]byte
	getPayloads [][]byte
	setPayloads [][]byte
	exCalls     int
}

func startFakeCCDHikServer(t *testing.T, support2, support6 byte, rejectEx bool) *fakeCCDHikServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake ccd server: %v", err)
	}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	s := &fakeCCDHikServer{
		ln:       ln,
		port:     port,
		password: "Verify123",
		support2: support2,
		support6: support6,
		rejectEx: rejectEx,
	}

	// Seed realistic EZVIZ PQ STAR live CCD state (#670) + non-zero sentinels in untouched regions.
	for i := range s.ccdBuf {
		s.ccdBuf[i] = byte(0xC0 ^ (i & 0x3F))
	}
	binary.BigEndian.PutUint32(s.ccdBuf[0x00:0x04], hik8000.CCDParamCfgSize)
	s.ccdBuf[0x04] = 18 // Brightness
	s.ccdBuf[0x05] = 50 // Contrast
	s.ccdBuf[0x06] = 50 // Sharpness
	s.ccdBuf[0x07] = 50 // Saturation
	s.ccdBuf[0x08] = 50 // Hue
	s.ccdBuf[0x09] = hik8000.CCDEnableFuncSmartIR | hik8000.CCDEnableFuncIllumination // SmartIR=true, Illumination=true (must preserve!), HLC=false
	s.ccdBuf[0x0A] = 2
	s.ccdBuf[0x0B] = 0
	s.ccdBuf[0x0C] = 100 // GainLevel
	s.ccdBuf[0x14] = 1   // AWB1
	s.ccdBuf[0x1C] = 1   // Exposure Auto
	s.ccdBuf[0x1D] = 50
	binary.BigEndian.PutUint32(s.ccdBuf[0x20:0x24], 40000)
	s.ccdBuf[0x34] = 1 // WDR On
	s.ccdBuf[0x35] = 50
	s.ccdBuf[0x48] = hik8000.CCDDayNightAuto // 2 = Auto -> canonical DayNightColor = 1
	s.ccdBuf[0x4C] = 4                       // D2N
	s.ccdBuf[0x4D] = 4                       // N2D
	s.ccdBuf[0x4E] = 3                       // FilterTime = 3s
	s.ccdBuf[0x54] = 0                       // BackLight Off
	s.ccdBuf[0x55] = 5                       // BackLightLevel
	s.ccdBuf[0x6C] = 1                       // NoiseRemove Normal
	s.ccdBuf[0x6D] = 50
	s.ccdBuf[0x6E] = 50
	s.ccdBuf[0x6F] = 50
	s.ccdBuf[0x74] = 0                      // PowerLineFreq 50Hz
	s.ccdBuf[0x75] = 1                      // IrisMode
	s.ccdBuf[0x76] = hik8000.CCDMirrorCenter // 3 = 180° ceiling flip (Flip=true, Mirror=true)

	copy(s.ccdExBuf[:hik8000.CCDParamCfgSize], s.ccdBuf[:])
	binary.BigEndian.PutUint32(s.ccdExBuf[0x00:0x04], hik8000.CCDParamCfgExSize)
	binary.BigEndian.PutUint16(s.ccdExBuf[0x98:0x9A], 0x0158)
	for i := 0x9C; i < hik8000.CCDParamCfgExSize; i++ {
		s.ccdExBuf[i] = byte((i * 11) & 0xFF)
	}

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *fakeCCDHikServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *fakeCCDHikServer) handleConn(conn net.Conn) {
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
		const chal = "EzvizCCDTestChallenge1234567890"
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
		h := sha256.Sum256([]byte("admin" + salt + s.password))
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
		binary.BigEndian.PutUint32(devInfo[0x00:0x04], 0x3001)
		copy(devInfo[0x04:0x34], "CS-H6c-R105-1J5WF0120240101CCWR000000009")
		devInfo[0x34] = 31
		devInfo[0x35] = 1
		devInfo[0x36] = 1
		devInfo[0x41] = s.support2
		devInfo[0x4F] = s.support6
		writeFakeResp(conn, 0, 1, 0x05003d16, devInfo)
		return
	}

	hdrLen := 32
	if frame[5] == 1 {
		hdrLen = 48
	}
	payload := frame[hdrLen:]

	switch cmd {
	case hik8000.CmdLogout:
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetCCDParamCfgEx:
		s.mu.Lock()
		s.exCalls++
		reject := s.rejectEx
		out := append([]byte(nil), s.ccdExBuf[:]...)
		s.mu.Unlock()
		if reject {
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		if len(payload) != 4 {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		writeFakeResp(conn, 0, 1, 0, out)

	case hik8000.CmdSetCCDParamCfgEx:
		s.mu.Lock()
		s.exCalls++
		if s.rejectEx {
			s.mu.Unlock()
			writeFakeResp(conn, 0, 13, 0, nil)
			return
		}
		if len(payload) != 4+hik8000.CCDParamCfgExSize {
			s.mu.Unlock()
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.ccdExBuf[:], payload[4:])
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)

	case hik8000.CmdGetCCDParamCfg:
		wantLen := 0
		if (s.support2 & 0x08) != 0 {
			wantLen = 4
		}
		s.mu.Lock()
		s.getPayloads = append(s.getPayloads, append([]byte(nil), payload...))
		out := append([]byte(nil), s.ccdBuf[:]...)
		s.mu.Unlock()
		if len(payload) != wantLen {
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		writeFakeResp(conn, 0, 1, 0, out)

	case hik8000.CmdSetCCDParamCfg:
		prefix := 0
		if (s.support2 & 0x08) != 0 {
			prefix = 4
		}
		s.mu.Lock()
		s.setPayloads = append(s.setPayloads, append([]byte(nil), payload...))
		if len(payload) != prefix+hik8000.CCDParamCfgSize {
			s.mu.Unlock()
			writeFakeResp(conn, 0, 14, 0, nil)
			return
		}
		copy(s.ccdBuf[:], payload[prefix:])
		s.mu.Unlock()
		writeFakeResp(conn, 0, 1, 0, nil)

	default:
		writeFakeResp(conn, 0, 13, 0, nil)
	}
}

func TestHik8000CCDPictureFullRoundTripAndLosslessRMW(t *testing.T) {
	// EZVIZ: Support2=0x02 (bit3==0, NO channel prefix!), Support6=0x00.
	srv := startFakeCCDHikServer(t, 0x02, 0x00, true)
	withHik8000FallbackPort(t, srv.port, srv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: srv.password,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()

	ps := cam.(PictureSettings)

	// 1. Initial GET matches live EZVIZ values (including Brightness=18 without 0x30007 crush!).
	col, opts, err := ps.GetPicture(ctx, 0)
	if err != nil {
		t.Fatalf("GetPicture: %v", err)
	}
	if col["Brightness"] != 18 || col["Contrast"] != 50 || col["Saturation"] != 50 || col["Sharpness"] != 50 || col["Hue"] != 50 {
		t.Fatalf("initial color mismatch: %+v", col)
	}
	if opts["Flip"] != true || opts["Mirror"] != true ||
		opts["DayNightColor"] != 1 || opts["DayNightSensitivity"] != 4 || opts["DayNightFilterTime"] != 3 ||
		opts["WDREnable"] != 1 || opts["WideDynamicRange"] != 50 ||
		opts["BacklightMode"] != 0 || opts["BacklightLevel"] != 5 ||
		opts["HLC"] != false || opts["SmartIR"] != true ||
		opts["AntiFlicker"] != 0 || opts["WhiteBalance"] != 1 ||
		opts["NoiseReduceMode"] != 1 || opts["NoiseReduceLevel"] != 50 ||
		opts["ExposureMode"] != 1 || opts["GainLevel"] != 100 {
		t.Fatalf("initial options mismatch: %+v", opts)
	}

	// 2. GetPictureCaps advertises colorMax=100 and real Hikvision/EZVIZ flags.
	caps, err := ps.GetPictureCaps(ctx, 0)
	if err != nil {
		t.Fatalf("GetPictureCaps: %v", err)
	}
	if caps["colorMax"] != 100 || caps["Flip"] != "true" || caps["Mirror"] != "true" ||
		caps["DayNightColor"] != "true" || caps["WDREnable"] != "true" || caps["HLC"] != "true" ||
		caps["SmartIR"] != "true" || caps["Sharpness"] != "true" || caps["Rotate90"] != "false" {
		t.Fatalf("unexpected caps: %+v", caps)
	}

	// Capture untouched CmosModeCfg & WDR reserved regions before SET.
	srv.mu.Lock()
	origCmos := append([]byte(nil), srv.ccdBuf[0x84:0x94]...)
	origWDRRes := append([]byte(nil), srv.ccdBuf[0x38:0x48]...)
	srv.mu.Unlock()

	// 3. Partial SetPicture: toggle ONLY Flip=false (must keep Mirror=true -> byMirror=1!),
	// set DayNightColor=0 (Luôn màu -> Hik FilterType=0), HLC=true (must preserve Illumination bit1!),
	// string enum coercion ("60hz", "13", "2").
	col2, opts2, err := ps.SetPicture(ctx, 0,
		map[string]any{"Brightness": 25, "Sharpness": 58},
		map[string]any{
			"Flip":                false,
			"DayNightColor":       "0",
			"DayNightSensitivity": 6,
			"DayNightFilterTime":  12,
			"WDREnable":           "2",
			"WideDynamicRange":    65,
			"BacklightMode":       5,
			"BacklightLevel":      10,
			"HLC":                 true,
			"AntiFlicker":         "1",
			"WhiteBalance":        "13",
			"NoiseReduceMode":     2,
			"NoiseReduceLevel":    70,
			"ExposureMode":        0,
			"GainLevel":           45,
		},
	)
	if err != nil {
		t.Fatalf("SetPicture: %v", err)
	}
	if col2["Brightness"] != 25 || col2["Contrast"] != 50 || col2["Sharpness"] != 58 {
		t.Fatalf("post-set color mismatch: %+v", col2)
	}
	if opts2["Flip"] != false || opts2["Mirror"] != true ||
		opts2["DayNightColor"] != 0 || opts2["DayNightSensitivity"] != 6 || opts2["DayNightFilterTime"] != 12 ||
		opts2["WDREnable"] != 2 || opts2["WideDynamicRange"] != 65 ||
		opts2["BacklightMode"] != 5 || opts2["BacklightLevel"] != 10 ||
		opts2["HLC"] != true || opts2["SmartIR"] != true ||
		opts2["AntiFlicker"] != 1 || opts2["WhiteBalance"] != 13 ||
		opts2["NoiseReduceMode"] != 2 || opts2["NoiseReduceLevel"] != 70 ||
		opts2["ExposureMode"] != 0 || opts2["GainLevel"] != 45 {
		t.Fatalf("post-set options mismatch: %+v", opts2)
	}

	// Verify raw wire invariants on server buffer:
	srv.mu.Lock()
	if srv.ccdBuf[0x76] != hik8000.CCDMirrorLeftRight {
		t.Fatalf("wire byMirror = %d, want 1 (Left-Right only)", srv.ccdBuf[0x76])
	}
	if srv.ccdBuf[0x48] != hik8000.CCDDayNightDay {
		t.Fatalf("wire DayNightFilterType = %d, want 0 (Day/AlwaysColor)", srv.ccdBuf[0x48])
	}
	if srv.ccdBuf[0x4C] != 6 || srv.ccdBuf[0x4D] != 6 {
		t.Fatalf("wire D2N/N2D = %d/%d, want 6/6", srv.ccdBuf[0x4C], srv.ccdBuf[0x4D])
	}
	// EnableFunc: bit0 (SmartIR) + bit1 (Illumination, untouched!) + bit2 (HLC) must ALL be set!
	wantFunc := hik8000.CCDEnableFuncSmartIR | hik8000.CCDEnableFuncIllumination | hik8000.CCDEnableFuncLightInhibit
	if srv.ccdBuf[0x09] != wantFunc {
		t.Fatalf("wire EnableFunc = 0x%02x, want 0x%02x (Illumination bit1 must be preserved!)", srv.ccdBuf[0x09], wantFunc)
	}
	if !bytes.Equal(srv.ccdBuf[0x84:0x94], origCmos) || !bytes.Equal(srv.ccdBuf[0x38:0x48], origWDRRes) {
		t.Fatal("CCD RMW corrupted untouched reserved/CmosModeCfg bytes!")
	}
	// Verify EZVIZ framing: 0B GET, 152B SET (NO channel prefix!).
	if len(srv.getPayloads) == 0 || len(srv.getPayloads[0]) != 0 {
		t.Fatalf("EZVIZ GET must send 0B payload, got %dB", len(srv.getPayloads[0]))
	}
	if len(srv.setPayloads) != 1 || len(srv.setPayloads[0]) != hik8000.CCDParamCfgSize {
		t.Fatalf("EZVIZ SET must send raw 152B payload, got %dB", len(srv.setPayloads[0]))
	}
	srv.mu.Unlock()

	// 4. Verify DayNightColor=2 (B&W) maps to Hik FilterType=1.
	_, opts3, err := ps.SetPicture(ctx, 0, nil, map[string]any{"DayNightColor": 2})
	if err != nil || opts3["DayNightColor"] != 2 {
		t.Fatalf("DayNightColor=2 failed: opts=%+v err=%v", opts3, err)
	}
	srv.mu.Lock()
	if srv.ccdBuf[0x48] != hik8000.CCDDayNightNight {
		t.Fatalf("wire DayNightFilterType = %d, want 1 (Night/B&W)", srv.ccdBuf[0x48])
	}
	srv.mu.Unlock()
}

func TestHik8000CCDPictureExAndFallback(t *testing.T) {
	// Support2=0x08 (channel prefix on base), Support6=0x80 (Ex supported), rejectEx=false.
	srv := startFakeCCDHikServer(t, 0x08, 0x80, false)
	withHik8000FallbackPort(t, srv.port, srv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: srv.password,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()

	origTail := append([]byte(nil), srv.ccdExBuf[0x98:]...)
	ps := cam.(PictureSettings)
	col, opts, err := ps.SetPicture(ctx, 0, map[string]any{"Brightness": 42}, map[string]any{"Mirror": false})
	if err != nil {
		t.Fatalf("Ex SetPicture: %v", err)
	}
	if col["Brightness"] != 42 || opts["Flip"] != true || opts["Mirror"] != false {
		t.Fatalf("Ex read-back mismatch: col=%+v opts=%+v", col, opts)
	}
	srv.mu.Lock()
	if srv.exCalls < 2 {
		t.Fatalf("expected Ex GET+SET calls, got %d", srv.exCalls)
	}
	if !bytes.Equal(srv.ccdExBuf[0x98:], origTail) {
		t.Fatal("Ex SET corrupted extended tail bytes 0x98..0x1EF")
	}
	srv.mu.Unlock()
}

func TestHikHTTPISAPIPictureFullRoundTripAndCaps(t *testing.T) {
	var mu sync.Mutex
	doc := `<?xml version="1.0" encoding="UTF-8"?>
<ImageChannel version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">
  <id>1</id>
  <Color>
    <brightnessLevel>40</brightnessLevel>
    <contrastLevel>50</contrastLevel>
    <saturationLevel>55</saturationLevel>
    <hueLevel>50</hueLevel>
  </Color>
  <Sharpness><SharpnessLevel>52</SharpnessLevel></Sharpness>
  <WDR><mode>open</mode><WDRLevel>60</WDRLevel></WDR>
  <IrcutFilter>
    <IrcutFilterType>auto</IrcutFilterType>
    <nightToDayFilterLevel>4</nightToDayFilterLevel>
    <nightToDayFilterTime>5</nightToDayFilterTime>
  </IrcutFilter>
  <ImageFlip><enabled>true</enabled><ImageFlipStyle>CENTER</ImageFlipStyle></ImageFlip>
  <PowerLineFrequency><powerLineFrequencyMode>50hz</powerLineFrequencyMode></PowerLineFrequency>
  <WhiteBalance><WhiteBalanceStyle>auto1</WhiteBalanceStyle></WhiteBalance>
  <BLC><enabled>false</enabled><BLCMode>OFF</BLCMode><BLCLevel>4</BLCLevel></BLC>
  <HLC><enabled>false</enabled></HLC>
  <NoiseReduce><mode>general</mode><GeneralMode><generalLevel>45</generalLevel></GeneralMode></NoiseReduce>
  <Exposure><ExposureType>auto</ExposureType><OverexposeSuppress><enabled>true</enabled></OverexposeSuppress></Exposure>
  <Gain><GainLevel>90</GainLevel></Gain>
  <VendorExtra>keep-intact</VendorExtra>
</ImageChannel>`

	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ISAPI/System/deviceInfo":
			_, _ = w.Write([]byte(`<DeviceInfo><model>DS-2CD2143G0-I</model><serialNumber>HIK-ISAPI-PIC-1</serialNumber></DeviceInfo>`))
		case "/ISAPI/Image/channels/1":
			mu.Lock()
			defer mu.Unlock()
			if r.Method == http.MethodPut {
				b, _ := io.ReadAll(r.Body)
				doc = string(b)
				_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
				return
			}
			_, _ = w.Write([]byte(doc))
		default:
			http.NotFound(w, r)
		}
	}))
	defer httpSrv.Close()
	_, portStr, _ := net.SplitHostPort(httpSrv.Listener.Addr().String())
	httpPort, _ := strconv.Atoi(portStr)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: httpPort, Vendor: config.VendorHikvision, Username: "admin", Password: "pw",
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open HTTP Hikvision: %v", err)
	}
	defer cam.Close()

	ps := cam.(PictureSettings)
	col, opts, err := ps.GetPicture(ctx, 0)
	if err != nil {
		t.Fatalf("HTTP GetPicture: %v", err)
	}
	if col["Brightness"] != 40 || col["Sharpness"] != 52 ||
		opts["Flip"] != true || opts["Mirror"] != true ||
		opts["DayNightColor"] != 1 || opts["WDREnable"] != 1 || opts["WideDynamicRange"] != 60 ||
		opts["WhiteBalance"] != 1 || opts["SmartIR"] != true || opts["GainLevel"] != 90 {
		t.Fatalf("HTTP GetPicture mismatch: col=%+v opts=%+v", col, opts)
	}

	caps, err := ps.GetPictureCaps(ctx, 0)
	if err != nil {
		t.Fatalf("HTTP GetPictureCaps: %v", err)
	}
	if caps["colorMax"] != 100 || caps["Flip"] != "true" || caps["DayNightColor"] != "true" || caps["WDREnable"] != "true" {
		t.Fatalf("HTTP caps mismatch: %+v", caps)
	}

	col2, opts2, err := ps.SetPicture(ctx, 0,
		map[string]any{"Brightness": 22, "Sharpness": 60},
		map[string]any{
			"Flip":          false, // keeps Mirror=true -> LEFTRIGHT!
			"DayNightColor": 0,     // Always Color -> day
			"HLC":           true,
			"AntiFlicker":   1, // 60hz
			"BacklightMode": 5, // CENTER
		},
	)
	if err != nil {
		t.Fatalf("HTTP SetPicture: %v", err)
	}
	if col2["Brightness"] != 22 || col2["Sharpness"] != 60 ||
		opts2["Flip"] != false || opts2["Mirror"] != true ||
		opts2["DayNightColor"] != 0 || opts2["HLC"] != true ||
		opts2["AntiFlicker"] != 1 || opts2["BacklightMode"] != 5 {
		t.Fatalf("HTTP SetPicture read-back mismatch: col=%+v opts=%+v", col2, opts2)
	}

	mu.Lock()
	if !strings.Contains(doc, "<VendorExtra>keep-intact</VendorExtra>") {
		t.Fatalf("HTTP ISAPI RMW lost untouched XML tag:\n%s", doc)
	}
	mu.Unlock()
}

func TestHik8000LegacyVideoEffectFallbackCaps(t *testing.T) {
	// fakeHik8000Server does not implement CmdGetCCDParamCfg -> returns status=13
	// -> hikCamera falls back to legacy VideoEffect (0x30007) with colorMax=255!
	sdkSrv := startFakeHik8000Server(t, false, "DS-LEGACY-001", "DS-2CD-LEGACY")
	withHik8000FallbackPort(t, sdkSrv.port, sdkSrv.port)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cam, err := Open(ctx, config.Device{
		Host: "127.0.0.1", Port: 8000, Vendor: config.VendorHikvision, Username: "admin", Password: sdkSrv.password,
	}, 3*time.Second)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer cam.Close()

	ps := cam.(PictureSettings)
	caps, err := ps.GetPictureCaps(ctx, 0)
	if err != nil {
		t.Fatalf("GetPictureCaps: %v", err)
	}
	if caps["colorMax"] != 255 || caps["Flip"] != "false" || caps["DayNightColor"] != "false" {
		t.Fatalf("expected legacy VideoEffect caps colorMax=255, got %+v", caps)
	}
}
