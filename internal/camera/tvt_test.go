package camera

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
)

// Compile-time assertions verifying *tvtCamera satisfies ALL 34 interfaces
// (12 core + 12 shared camera_ivms_types.go + 10 SmartPSS / NVR superpowers).
var (
	_ Camera                     = (*tvtCamera)(nil)
	_ FPSSettings                = (*tvtCamera)(nil)
	_ DeviceIdentity             = (*tvtCamera)(nil)
	_ Rebooter                   = (*tvtCamera)(nil)
	_ StorageManager             = (*tvtCamera)(nil)
	_ RemoteDeviceLister         = (*tvtCamera)(nil)
	_ Recorder                   = (*tvtCamera)(nil)
	_ PictureSettings            = (*tvtCamera)(nil)
	_ NetworkSettings            = (*tvtCamera)(nil)
	_ AutoRebootConfig           = (*tvtCamera)(nil)
	_ DeviceTimeConfig           = (*tvtCamera)(nil)
	_ PTZControl                 = (*tvtCamera)(nil)
	_ RecordScheduleManager      = (*tvtCamera)(nil)
	_ StorageWorkModeManager     = (*tvtCamera)(nil)
	_ HikAudioManager            = (*tvtCamera)(nil)
	_ OSDConfigManager           = (*tvtCamera)(nil)
	_ PrivacyMaskManager         = (*tvtCamera)(nil)
	_ MotionManager              = (*tvtCamera)(nil)
	_ ExceptionManager           = (*tvtCamera)(nil)
	_ EzvizCloudManager          = (*tvtCamera)(nil)
	_ NetworkAdvancedManager     = (*tvtCamera)(nil)
	_ SecurityManager            = (*tvtCamera)(nil)
	_ ZoneDSTManager             = (*tvtCamera)(nil)
	_ CapabilitiesManager        = (*tvtCamera)(nil)
	_ PTZPresetManager           = (*tvtCamera)(nil)
	_ HDDHealthDevice            = (*tvtCamera)(nil)
	_ SystemTelemetryDevice      = (*tvtCamera)(nil)
	_ SMDManager                 = (*tvtCamera)(nil)
	_ DeterrenceManager          = (*tvtCamera)(nil)
	_ ImouPTZExtrasManager       = (*tvtCamera)(nil)
	_ NVRChannelManager          = (*tvtCamera)(nil)
	_ DeviceLogReader            = (*tvtCamera)(nil)
	_ UsersSessionsManager       = (*tvtCamera)(nil)
	_ ConfigBackupRestoreManager = (*tvtCamera)(nil)
)

const (
	tvtTestFixtureAdminUser = "admin"
	tvtTestFixtureONVIFUser = "rtsp"
	tvtTestFixtureCred      = "FixtureMockCred!9"
	tvtTestFixtureNewCred   = "FixtureRotated!2"
	tvtTestFixtureIPCCred   = "FixtureIPCMock!7"
	tvtTestFixtureSecCode   = "FIXTURE_CODE_NEVER_EXPOSED"
	tvtTestFixtureAESKey16  = "0123456789abcdef"
)

func tvtHostPort(t *testing.T, srv *httptest.Server) (string, int) {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	h, pStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatalf("split host:port: %v", err)
	}
	p, err := strconv.Atoi(pStr)
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	return h, p
}

func makeTVTTestJPEG(size int) []byte {
	if size < 256 {
		size = 256
	}
	b := make([]byte, size)
	b[0], b[1], b[2], b[3] = 0xff, 0xd8, 0xff, 0xe0
	for i := 4; i < size-2; i++ {
		b[i] = byte((i * 29) & 0xff)
	}
	b[size-2], b[size-1] = 0xff, 0xd9
	return b
}

func writeTVTNVMSOK(w http.ResponseWriter, contentXML string) {
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status>` + contentXML + `</response>`))
}

func writeTVTNVMSFail(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>fail</status><errorCode>` + code + `</errorCode></response>`))
}

func md5HexTest(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func openTVTTestCam(t *testing.T, srv *httptest.Server, user, cred string) *tvtCamera {
	t.Helper()
	h, p := tvtHostPort(t, srv)
	cam, err := Open(context.Background(), config.Device{
		ID:       "tvt-test-nvr",
		Name:     "Secuvision-NVR",
		Vendor:   config.VendorTVT,
		Host:     h,
		Port:     p,
		Username: user,
		Password: cred,
		IsNVR:    true,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("Open(VendorTVT) failed: %v", err)
	}
	t.Cleanup(func() { _ = cam.Close() })
	tc, ok := cam.(*tvtCamera)
	if !ok {
		t.Fatalf("Open(VendorTVT) returned %T, want *tvtCamera", cam)
	}
	return tc
}

// ============================================================================
// Plane 1: Full NVMS-9000 XML + WebSocket Backup Adapter Tests
// ============================================================================

func TestTVTAdapterPlane1XMLFullSuite(t *testing.T) {
	const (
		guidCh1   = "{11111111-1111-1111-1111-111111111101}"
		guidCh2   = "{11111111-1111-1111-1111-111111111102}"
		nonceVal  = "nvms-nonce-77"
		sessionID = "SESS-TVT-ADAPTER-01"
	)

	backupPayload := []byte("TVT-NVMS9000-BINARY-BACKUP-ARCHIVE-DATA-0123456789ABCDEF")
	expectedBackupSum := sha256.Sum256(backupPayload)
	expectedBackupHex := hex.EncodeToString(expectedBackupSum[:])

	var (
		mu                  sync.Mutex
		mainCodec           = "H265"
		mainRes             = "2560x1440"
		mainFPS             = 20
		mainGOP             = 40
		mainBitrate         = 4096
		mainBitType         = "VBR"
		ch1Name             = "Front Gate"
		wmText              = "KSP-WM"
		wmSwitch            = true
		logoSwitch          = false
		bright              = 52
		contrast            = 55
		saturation          = 60
		hue                 = 50
		sharpness           = 45
		flipSwitch          = false
		mirrorSwitch        = true
		wdrSwitch           = true
		wdrVal              = 70
		blcMode             = "HLC"
		irCutMode           = "auto"
		smartIRSwitch       = true
		antiflicker         = "50Hz"
		wbMode              = "manual"
		denoiseSwitch       = true
		denoiseVal          = 30
		nicIP               = "192.168.1.253"
		nicMask             = "255.255.255.0"
		nicGW               = "192.168.1.1"
		nicDHCP             = false
		nicMTU              = 1500
		nicDNS1             = "8.8.8.8"
		nicDNS2             = "1.1.1.1"
		autoMaintSwitch     = true
		autoMaintInterval   = 7
		autoMaintTime       = "03:30"
		tzStr               = "GMT+10:00"
		dstSwitch           = true
		syncType            = "NTP"
		ntpSrv              = "pool.ntp.org"
		curTimeStr          = "2026-12-07 10:00:00"
		recModeScheduleID   = "tmpl-24x7"
		recModeMotionID     = ""
		loopRecSwitch       = true
		diskModeProp        = "read/write"
		audioInSwitch       = true
		audioEncode         = "G711U"
		audioInput          = "MIC"
		micVol              = 65
		outVol              = 70
		audioDenoise        = true
		maskEnabled         = true
		maskW               = 120
		maskH               = 90
		motionSwitch        = true
		motionSens          = 6
		motionPerson        = true
		motionCar           = true
		motionMotor         = false
		motionBuzzer        = true
		motionPop           = false
		motionEmail         = true
		motionPush          = true
		motionSysRec        = true
		motionArea          = []string{"11110000", "11110000"}
		abDiskFullEmail     = true
		abDiskFullBuzzer    = false
		p2pSwitch           = true
		p2pNatType          = "NAT2_0"
		hasSecCode          = true
		httpPort            = 80
		httpsPort           = 443
		netPort             = 6036
		rtspPort            = 554
		rtspSwitch          = true
		rtspAuth            = "digest"
		apiSwitch           = true
		apiAuth             = "digest"
		upnpSwitch          = true
		onvifSwitch         = true
		lockEnable          = true
		lockTimes           = 5
		lockDurMin          = 10
		bwSwitch            = false
		bwFilterType        = "allow"
		wlSwitch            = false
		aaSwitch            = false
		smartTrackSwitch    = true
		lastPTZAction       string
		lastPresetGoto      int
		lastPresetSet       int
		lastPresetDel       int
		formatSawAuth       bool
		restoreSawAuth      bool
		restoreSawExceptNet bool
		passwordChanged     bool
		createUserSawAuth   bool
		deleteUserID        string
		addDevSawEncPass    bool
		editDevCalled       bool
		delDevID            string
		securityCodeCalled  atomic.Int32
	)

	_, md5Hex := tvt.ComputePasswordDigest(tvtTestFixtureCred, nonceVal)
	encSessionKey := tvt.EncryptECBZeroPad(tvtTestFixtureAESKey16, []byte(md5Hex))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/requestWebsocketConnection" {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "done")
			_, _, _ = conn.Read(r.Context()) // read /device/file/download/start
			metaJSON := []byte(`{"file_name":"secuvision_cfg.bin","seq":1,"end":true}`)
			frame := make([]byte, 16+len(metaJSON)+len(backupPayload))
			copy(frame[0:4], "1111")
			binary.LittleEndian.PutUint32(frame[4:8], 1)
			binary.LittleEndian.PutUint32(frame[8:12], uint32(len(metaJSON)))
			binary.LittleEndian.PutUint32(frame[12:16], uint32(len(backupPayload)))
			copy(frame[16:16+len(metaJSON)], metaJSON)
			copy(frame[16+len(metaJSON):], backupPayload)
			_ = conn.Write(r.Context(), websocket.MessageBinary, frame)
			_, _, _ = conn.Read(r.Context())
			return
		}

		body, _ := io.ReadAll(r.Body)
		txt := string(body)

		mu.Lock()
		defer mu.Unlock()

		switch r.URL.Path {
		case "/reqLogin":
			writeTVTNVMSOK(w, `<content><nonce>`+nonceVal+`</nonce><sessionId>{`+sessionID+`}</sessionId><token>tok-xml-1</token></content>`)
		case "/doLogin":
			writeTVTNVMSOK(w, `<content><sessionKey>`+encSessionKey+`</sessionKey><securityVer>1</securityVer></content>`)
		case "/doLogout", "/reboot":
			writeTVTNVMSOK(w, "")
		case "/queryBasicCfg":
			writeTVTNVMSOK(w, `<content><name>Secuvision-HQ</name><productModel>NVR-0816B2-16P</productModel><softwareVersion>1.4.10.220</softwareVersion><hardwareVersion>HI3536D</hardwareVersion><kenerlVersion>4.9.37</kenerlVersion><sn>NF020086R54E</sn><videoType>PAL</videoType></content>`)
		case "/querySystemCaps":
			writeTVTNVMSOK(w, `<content><chlMaxCount>16</chlMaxCount><ipChlMaxCount>16</ipChlMaxCount><poeChlMaxCount>16</poeChlMaxCount><supportRaid>false</supportRaid><supportFaceMatch>true</supportFaceMatch><supportPlateMatch>false</supportPlateMatch><supportAlarmAudioConfig>true</supportAlarmAudioConfig><supportModifyPoeMode>true</supportModifyPoeMode><supportDiskHealth>true</supportDiskHealth><supportSmartTrack>true</supportSmartTrack></content>`)
		case "/queryDevList":
			writeTVTNVMSOK(w, `<content><item id="`+guidCh1+`"><name>`+ch1Name+`</name><ip>10.1.1.101</ip><port>6036</port><httpPort>80</httpPort><rtspPort>554</rtspPort><userName>admin</userName><protocolType>TVT</protocolType><productModel>TD-9442S3</productModel><chlIndex>1</chlIndex><enable>true</enable></item><item id="`+guidCh2+`"><name>Pool Table 2</name><ip>10.1.1.102</ip><port>80</port><protocolType>ONVIF</protocolType><chlIndex>2</chlIndex><enable>true</enable></item></content>`)
		case "/queryOnlineChlList":
			writeTVTNVMSOK(w, `<content><item id="`+guidCh1+`"><chlIndex>1</chlIndex><online>true</online></item><item id="`+guidCh2+`"><chlIndex>2</chlIndex><online>false</online></item></content>`)
		case "/queryChlStatus":
			writeTVTNVMSOK(w, `<content><item id="`+guidCh1+`"><chlIndex>1</chlIndex><online>true</online><recStatus>on</recStatus></item><item id="`+guidCh2+`"><chlIndex>2</chlIndex><online>false</online><recStatus>off</recStatus></item></content>`)
		case "/queryPoePower":
			writeTVTNVMSOK(w, `<content><totalPower>120.0</totalPower><remainPower>108.5</remainPower><poePort><item index="1"><switch>true</switch><power>6.5</power><status>on</status></item><item index="2"><switch>true</switch><power>0</power><status>off</status></item></poePort></content>`)
		case "/queryNetStatus":
			writeTVTNVMSOK(w, `<content><item id="eth0"><linkState>connected</linkState><speed>1000Mbps</speed><ip>`+nicIP+`</ip><rxRate>12000</rxRate><txRate>4500</txRate></item></content>`)
		case "/queryNodeEncodeInfo":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><item id="%s"><name>%s</name><chlIndex>1</chlIndex><main enct="%s" aGOP="%d"></main><an res="%s" fps="%d" QoI="%d" audio="true" bitType="%s"></an></item></content>`,
				guidCh1, ch1Name, mainCodec, mainGOP, mainRes, mainFPS, mainBitrate, mainBitType))
		case "/queryNetworkNodeEncodeInfo":
			writeTVTNVMSOK(w, `<content><item id="`+guidCh1+`"><name>`+ch1Name+`</name><chlIndex>1</chlIndex><sub res="704x576" fps="15" QoI="512" bitType="CBR" enct="H264" GOP="30"></sub></item></content>`)
		case "/editNodeEncodeInfo":
			if strings.Contains(txt, `enct="H264"`) {
				mainCodec = "H264"
			} else if strings.Contains(txt, `enct="H265S"`) {
				mainCodec = "H265S"
			} else if strings.Contains(txt, `enct="H265"`) {
				mainCodec = "H265"
			}
			if strings.Contains(txt, `res="1920x1080"`) {
				mainRes = "1920x1080"
			}
			if strings.Contains(txt, `fps="25"`) {
				mainFPS = 25
			}
			if strings.Contains(txt, `aGOP="50"`) {
				mainGOP = 50
			}
			if strings.Contains(txt, `QoI="2048"`) {
				mainBitrate = 2048
			}
			if strings.Contains(txt, `bitType="CBR"`) {
				mainBitType = "CBR"
			}
			writeTVTNVMSOK(w, "")
		case "/onvif/Media2":
			if strings.Contains(txt, "GetVideoEncoderConfigurations") {
				vecTok := "entities_1_0_2"
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetVideoEncoderConfigurationsResponse><Configurations token="%s" GovLength="40" Profile="Main"><Name>Ch1Main</Name><Encoding>H265</Encoding><Resolution><Width>2560</Width><Height>1440</Height></Resolution><RateControl ConstantBitRate="false"><FrameRateLimit>20</FrameRateLimit><BitrateLimit>4096</BitrateLimit></RateControl></Configurations></GetVideoEncoderConfigurationsResponse></s:Body></s:Envelope>`, vecTok)))
				return
			}
			if strings.Contains(txt, "GetVideoEncoderConfigurationOptions") {
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetVideoEncoderConfigurationOptionsResponse><Options GovLengthRange="10 100" FrameRatesSupported="25 20 15 10" ProfilesSupported="Main" ConstantBitRateSupported="true"><Encoding>H265</Encoding><ResolutionsAvailable><Width>2560</Width><Height>1440</Height></ResolutionsAvailable><ResolutionsAvailable><Width>1920</Width><Height>1080</Height></ResolutionsAvailable><BitrateRange><Min>256</Min><Max>8192</Max></BitrateRange></Options><Options GovLengthRange="10 100" FrameRatesSupported="25 20 15" ProfilesSupported="Main High" ConstantBitRateSupported="true"><Encoding>H264</Encoding><ResolutionsAvailable><Width>1920</Width><Height>1080</Height></ResolutionsAvailable><BitrateRange><Min>256</Min><Max>6144</Max></BitrateRange></Options></GetVideoEncoderConfigurationOptionsResponse></s:Body></s:Envelope>`))
				return
			}
			if strings.Contains(txt, "GetAudioEncoderConfigurationOptions") {
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetAudioEncoderConfigurationOptionsResponse><Options><Encoding>PCMU</Encoding></Options><Options><Encoding>PCMA</Encoding></Options></GetAudioEncoderConfigurationOptionsResponse></s:Body></s:Envelope>`))
				return
			}
			http.NotFound(w, r)
		case "/onvif/device_service":
			if strings.Contains(txt, "GetServices") {
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetServicesResponse><Service><Namespace>http://www.onvif.org/ver20/ptz/wsdl</Namespace><XAddr>http://127.0.0.1/onvif/PTZ</XAddr><Version><Major>19</Major><Minor>6</Minor></Version></Service></GetServicesResponse></s:Body></s:Envelope>`))
				return
			}
			http.NotFound(w, r)
		case "/editUserPassword":
			if strings.Contains(txt, tvt.PasswordMD5Base64(tvtTestFixtureNewCred)) {
				passwordChanged = true
			}
			writeTVTNVMSOK(w, "")
		case "/snapChlPicture":
			jpg := makeTVTTestJPEG(512)
			writeTVTNVMSOK(w, `<content><item>`+fmt.Sprintf("data:image/jpeg;base64,%s", encodeBase64Test(jpg))+`</item></content>`)
		case "/queryIPChlORChlOSD":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><chl id="%s"><chlName><switch>true</switch><X>10</X><Y>20</Y><name>%s</name></chlName><time><switch>true</switch><X>500</X><Y>20</Y><dateFormat>dd/MM/yyyy</dateFormat><timeFormat>24</timeFormat></time><watermark><switch>%t</switch><value>%s</value></watermark></chl></content>`,
				guidCh1, ch1Name, wmSwitch, wmText))
		case "/editIPChlORChlOSD":
			if strings.Contains(txt, "Lobby Cam") {
				ch1Name = "Lobby Cam"
			}
			writeTVTNVMSOK(w, "")
		case "/queryChlWaterMark":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><chl id="%s"><waterMark><switch>%t</switch><customText>%s</customText></waterMark></chl></content>`, guidCh1, wmSwitch, wmText))
		case "/editChlWaterMark":
			if strings.Contains(txt, "NewWM-2026") {
				wmText = "NewWM-2026"
			}
			if strings.Contains(txt, "<switch>false</switch>") {
				wmSwitch = false
			} else if strings.Contains(txt, "<switch>true</switch>") {
				wmSwitch = true
			}
			writeTVTNVMSOK(w, "")
		case "/queryIPChlORChlLogo":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><chl id="%s"><switch>%t</switch><opacity>70</opacity><X>15</X><Y>25</Y></chl></content>`, guidCh1, logoSwitch))
		case "/editIPChlORChlLogo":
			logoSwitch = strings.Contains(txt, "<switch>true</switch>")
			writeTVTNVMSOK(w, "")
		case "/queryStorageDevInfo":
			writeTVTNVMSOK(w, `<content><cycleRecord>true</cycleRecord><diskList><item id="disk-1"><name>SATA-1</name><diskInterfaceType>SATA</diskInterfaceType><slotIndex>1</slotIndex><model>WD Purple 4TB</model><serialNum>WD-4T-001</serialNum><firmwareVersion>82.00A82</firmwareVersion><size>3815447</size><freeSpace>1200000</freeSpace><diskStatus>read/write</diskStatus><property>read/write</property></item><item id="disk-2"><name>SATA-2</name><diskInterfaceType>SATA</diskInterfaceType><slotIndex>2</slotIndex><model>Seagate SkyHawk</model><serialNum>ST-4T-002</serialNum><size>3815447</size><freeSpace>500000</freeSpace><diskStatus>read/write</diskStatus></item><item id="disk-3"><name>SATA-3</name><diskInterfaceType>SATA</diskInterfaceType><slotIndex>3</slotIndex><model>HotDisk</model><serialNum>HOT-003</serialNum><size>1907729</size><freeSpace>100000</freeSpace><diskStatus>read/write</diskStatus></item></diskList></content>`)
		case "/queryDiskStatus":
			writeTVTNVMSOK(w, `<content><item id="disk-1"><diskStatus>read/write</diskStatus><property>`+diskModeProp+`</property></item></content>`)
		case "/queryAllDisksHealthStatus":
			writeTVTNVMSOK(w, `<content><item id="disk-1"><healthStatus>normal</healthStatus></item><item id="disk-2"><healthStatus>normal</healthStatus></item><item id="disk-3"><healthStatus>normal</healthStatus></item></content>`)
		case "/queryDiskSmartInfo":
			switch {
			case strings.Contains(txt, "disk-1"):
				writeTVTNVMSOK(w, `<content><diskStatus>good</diskStatus><powerOnDays>100</powerOnDays><temperature>38</temperature><smartItems><item id="5"><value>200</value><worstValue>200</worstValue><threshold>140</threshold><rawValue>0</rawValue><smartStatus>OK</smartStatus></item><item id="194"><value>110</value><worstValue>100</worstValue><threshold>0</threshold><rawValue>38</rawValue><smartStatus>OK</smartStatus></item></smartItems></content>`)
			case strings.Contains(txt, "disk-2"):
				writeTVTNVMSOK(w, `<content><diskStatus>good</diskStatus><powerOnDays>200</powerOnDays><temperature>57</temperature><smartItems><item id="194"><value>90</value><worstValue>85</worstValue><threshold>0</threshold><rawValue>57</rawValue><smartStatus>OK</smartStatus></item></smartItems></content>`)
			default:
				writeTVTNVMSOK(w, `<content><diskStatus>good</diskStatus><powerOnDays>300</powerOnDays><temperature>62</temperature><smartItems><item id="194"><value>80</value><worstValue>75</worstValue><threshold>0</threshold><rawValue>62</rawValue><smartStatus>OK</smartStatus></item></smartItems></content>`)
			}
		case "/queryDiskHealthDetailInfo":
			writeTVTNVMSOK(w, `<content><healthStatus>normal</healthStatus></content>`)
		case "/formatDisk":
			formatSawAuth = strings.Contains(txt, "<auth>") && strings.Contains(txt, "disk-1")
			writeTVTNVMSOK(w, "")
		case "/queryDiskMode":
			writeTVTNVMSOK(w, `<content><diskMode>normal</diskMode><raidSwitch>false</raidSwitch><diskList><item id="disk-1"><property>`+diskModeProp+`</property></item></diskList></content>`)
		case "/editDiskMode":
			if !strings.Contains(txt, "<auth>") {
				writeTVTNVMSFail(w, "536870953")
				return
			}
			if strings.Contains(txt, "<property>read</property>") {
				diskModeProp = "read"
			} else if strings.Contains(txt, "<property>redundant</property>") {
				diskModeProp = "redundant"
			} else {
				diskModeProp = "read/write"
			}
			writeTVTNVMSOK(w, "")
		case "/queryChlVideoParam":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><chl id="%s"><bright>%d</bright><contrast>%d</contrast><hue>%d</hue><saturation>%d</saturation><sharpen><switch>true</switch><value>%d</value></sharpen><denoise><switch>%t</switch><value>%d</value></denoise><flipSwitch>%t</flipSwitch><mirrorSwitch>%t</mirrorSwitch><imageRotate>0</imageRotate><WDR><switch>%t</switch><value>%d</value></WDR><backlightCompensation><mode>%s</mode><HWDRLevel>40</HWDRLevel></backlightCompensation><IRCutMode>%s</IRCutMode><smartIR><switch>%t</switch><level>3</level></smartIR><whiteBalance><mode>%s</mode><red>48</red><blue>53</blue></whiteBalance><antiflicker>%s</antiflicker></chl></content>`,
				guidCh1, bright, contrast, hue, saturation, sharpness, denoiseSwitch, denoiseVal, flipSwitch, mirrorSwitch, wdrSwitch, wdrVal, blcMode, irCutMode, smartIRSwitch, wbMode, antiflicker))
		case "/editChlVideoParam":
			if strings.Contains(txt, "<bright>72</bright>") {
				bright = 72
			}
			if strings.Contains(txt, "<flipSwitch>true</flipSwitch>") {
				flipSwitch = true
			}
			if strings.Contains(txt, "<IRCutMode>night</IRCutMode>") {
				irCutMode = "night"
			}
			if strings.Contains(txt, "<antiflicker>60Hz</antiflicker>") {
				antiflicker = "60Hz"
			}
			writeTVTNVMSOK(w, "")
		case "/queryNetCfgV2":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><defaultNic>eth0</defaultNic><nicConfigs><item id="eth0"><ip>%s</ip><mask>%s</mask><gateway>%s</gateway><dhcpSwitch>%t</dhcpSwitch><mtu>%d</mtu><dns1>%s</dns1><dns2>%s</dns2><mac>00:11:22:33:44:55</mac></item></nicConfigs></content>`,
				nicIP, nicMask, nicGW, nicDHCP, nicMTU, nicDNS1, nicDNS2))
		case "/editNetCfgV2":
			if strings.Contains(txt, "<ip>192.168.1.250</ip>") {
				nicIP = "192.168.1.250"
			}
			if strings.Contains(txt, "<mtu>1400</mtu>") {
				nicMTU = 1400
			}
			writeTVTNVMSOK(w, "")
		case "/queryAutoMaintenance":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><autoMaintenanceCfg><switch>%t</switch><interval>%d</interval><time>%s</time></autoMaintenanceCfg></content>`,
				autoMaintSwitch, autoMaintInterval, autoMaintTime))
		case "/editAutoMaintenance":
			autoMaintSwitch = strings.Contains(txt, "<switch>true</switch>")
			if strings.Contains(txt, "<interval>1</interval>") {
				autoMaintInterval = 1
			}
			if strings.Contains(txt, "<time>04:15</time>") {
				autoMaintTime = "04:15"
			}
			writeTVTNVMSOK(w, "")
		case "/queryTimeCfg":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><timezoneInfo><timeZone>%s</timeZone><daylightSwitch>%t</daylightSwitch></timezoneInfo><synchronizeInfo><type>%s</type><ntpServer>%s</ntpServer><currentTime>%s</currentTime></synchronizeInfo><formatInfo><date>dd/MM/yyyy</date><time>24</time></formatInfo></content>`,
				tzStr, dstSwitch, syncType, ntpSrv, curTimeStr))
		case "/editTimeCfg":
			if strings.Contains(txt, "<timeZone>GMT+07:00</timeZone>") {
				tzStr = "GMT+07:00"
			}
			dstSwitch = strings.Contains(txt, "<daylightSwitch>true</daylightSwitch>")
			if strings.Contains(txt, "<ntpServer>time.google.com</ntpServer>") {
				ntpSrv = "time.google.com"
			}
			writeTVTNVMSOK(w, "")
		case "/ptzMoveCall":
			if strings.Contains(txt, "<actionType>Up</actionType>") {
				lastPTZAction = "Up"
			} else if strings.Contains(txt, "<actionType>StopAction</actionType>") {
				lastPTZAction = "StopAction"
			}
			writeTVTNVMSOK(w, "")
		case "/goToPtzPreset":
			if strings.Contains(txt, "<index>3</index>") {
				lastPresetGoto = 3
			}
			writeTVTNVMSOK(w, "")
		case "/editChlPresetPosition":
			if strings.Contains(txt, "<index>5</index>") {
				lastPresetSet = 5
			}
			writeTVTNVMSOK(w, "")
		case "/editChlPreset":
			writeTVTNVMSOK(w, "")
		case "/delChlPreset":
			if strings.Contains(txt, "<index>5</index>") {
				lastPresetDel = 5
			}
			writeTVTNVMSOK(w, "")
		case "/queryChlPresetList":
			writeTVTNVMSOK(w, `<content><presets maxCount="255"><item index="1"><name>Entrance</name><speed>4</speed><stayTime>10</stayTime></item><item index="3"><name>Cashier</name><speed>6</speed><stayTime>15</stayTime></item></presets></content>`)
		case "/queryRecordScheduleList":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><item id="%s"><chlIndex>1</chlIndex><scheduleRec id="%s"/><motionRec id="%s"/></item></content>`,
				guidCh1, recModeScheduleID, recModeMotionID))
		case "/queryScheduleList":
			writeTVTNVMSOK(w, `<content><item id="tmpl-24x7"><name>24x7</name></item></content>`)
		case "/querySchedule":
			writeTVTNVMSOK(w, `<content><schedule><name>24x7</name><weekly><day name="Monday"><item start="00:00" end="24:00"/></day><day name="Tuesday"><item start="00:00" end="24:00"/></day><day name="Wednesday"><item start="00:00" end="24:00"/></day><day name="Thursday"><item start="00:00" end="24:00"/></day><day name="Friday"><item start="00:00" end="24:00"/></day><day name="Saturday"><item start="00:00" end="24:00"/></day><day name="Sunday"><item start="00:00" end="24:00"/></day></weekly></schedule></content>`)
		case "/editRecordScheduleList":
			if strings.Contains(txt, `<motionRec id="tmpl-24x7"/>`) {
				recModeScheduleID = ""
				recModeMotionID = "tmpl-24x7"
			}
			writeTVTNVMSOK(w, "")
		case "/editSchedule":
			writeTVTNVMSOK(w, "")
		case "/queryRecordDistributeInfo":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><loopRecSwitch>%t</loopRecSwitch><doubleStreamRecSwitch>false</doubleStreamRecSwitch><maxBitrate>160000</maxBitrate><usedBitrate>24000</usedBitrate></content>`, loopRecSwitch))
		case "/editRecordDistributeInfo":
			loopRecSwitch = strings.Contains(txt, "<loopRecSwitch>true</loopRecSwitch>")
			writeTVTNVMSOK(w, "")
		case "/queryRecStatus":
			writeTVTNVMSOK(w, `<content><item id="`+guidCh1+`"><chlIndex>1</chlIndex><recStatus>on</recStatus><quality>4096</quality></item></content>`)
		case "/queryAudioStreamConfig":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><chl id="%s"><audioInSwitch>%t</audioInSwitch><audioEncode>%s</audioEncode><audioInput>%s</audioInput><volume><micInVolume>%d</micInVolume><linInVolume>50</linInVolume><audioOutVolume>%d</audioOutVolume></volume><denoiseSwitch>%t</denoiseSwitch></chl></content>`,
				guidCh1, audioInSwitch, audioEncode, audioInput, micVol, outVol, audioDenoise))
		case "/editAudioStreamConfig":
			if strings.Contains(txt, "<audioEncode>G711A</audioEncode>") {
				audioEncode = "G711A"
			}
			if strings.Contains(txt, "<micInVolume>80</micInVolume>") {
				micVol = 80
			}
			writeTVTNVMSOK(w, "")
		case "/queryPrivacyMask":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><chl id="%s"><privacyMask type="list" count="1" maxCount="4"><item id="1"><switch>%t</switch><rectangle><X>10</X><Y>20</Y><width>%d</width><height>%d</height></rectangle><color>black</color></item></privacyMask></chl></content>`,
				guidCh1, maskEnabled, maskW, maskH))
		case "/editPrivacyMask":
			if strings.Contains(txt, "<width>200</width>") {
				maskW = 200
				maskH = 150
			}
			maskEnabled = strings.Contains(txt, "<switch>true</switch>")
			writeTVTNVMSOK(w, "")
		case "/queryMotion":
			if strings.Contains(txt, "<trigger/>") {
				sysRecXML := ""
				if motionSysRec {
					sysRecXML = `<item id="` + guidCh1 + `"/>`
				}
				writeTVTNVMSOK(w, fmt.Sprintf(`<content><trigger><sysRec>%s</sysRec><buzzerSwitch>%t</buzzerSwitch><popVideoSwitch>%t</popVideoSwitch><emailSwitch>%t</emailSwitch><pushSwitch>%t</pushSwitch></trigger></content>`,
					sysRecXML, motionBuzzer, motionPop, motionEmail, motionPush))
				return
			}
			var areaXML strings.Builder
			for _, r := range motionArea {
				areaXML.WriteString("<item>" + r + "</item>")
			}
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><param><switch>%t</switch><sensitivity min="1" max="8">%d</sensitivity><holdTime>20</holdTime><area>%s</area><objectFilter><person><switch>%t</switch></person><car><switch>%t</switch></car><motor><switch>%t</switch></motor></objectFilter></param></content>`,
				motionSwitch, motionSens, areaXML.String(), motionPerson, motionCar, motionMotor))
		case "/editMotion":
			if strings.Contains(txt, "<trigger>") {
				motionPop = strings.Contains(txt, "<popVideoSwitch>true</popVideoSwitch>")
				writeTVTNVMSOK(w, "")
				return
			}
			if strings.Contains(txt, "<sensitivity>8</sensitivity>") {
				motionSens = 8
			}
			if strings.Contains(txt, "<person><switch>false</switch></person>") {
				motionPerson = false
			}
			if strings.Contains(txt, "<car><switch>false</switch></car>") {
				motionCar = false
			}
			writeTVTNVMSOK(w, "")
		case "/queryAbnormalTrigger":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><item><abnormalType>diskFull</abnormalType><buzzerSwitch>%t</buzzerSwitch><emailSwitch>%t</emailSwitch><popVideoSwitch>true</popVideoSwitch></item><item><abnormalType>diskRWError</abnormalType><buzzerSwitch>true</buzzerSwitch><emailSwitch>true</emailSwitch></item><item><abnormalType>networkBreak</abnormalType><buzzerSwitch>false</buzzerSwitch><emailSwitch>true</emailSwitch></item><item><abnormalType>ipConflict</abnormalType><buzzerSwitch>true</buzzerSwitch></item><item><abnormalType>illegalAccess</abnormalType><emailSwitch>true</emailSwitch></item></content>`,
				abDiskFullBuzzer, abDiskFullEmail))
		case "/editAbnormalTrigger":
			abDiskFullBuzzer = strings.Contains(txt, "<buzzerSwitch>true</buzzerSwitch>")
			writeTVTNVMSOK(w, "")
		case "/queryP2PCfg":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><switch index="1">%t</switch><natServerState>online</natServerState><natServerType>%s</natServerType><sn>NF020086R54E</sn></content>`,
				p2pSwitch, p2pNatType))
		case "/editP2PCfg":
			p2pSwitch = strings.Contains(txt, ">true</switch>")
			writeTVTNVMSOK(w, "")
		case "/querySecurityCode":
			securityCodeCalled.Add(1)
			writeTVTNVMSOK(w, `<content><securityCode>`+tvtTestFixtureSecCode+`</securityCode></content>`)
		case "/querySecurityAccess":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><switch>true</switch><hasSecurityCode>%t</hasSecurityCode><securityCode>%s</securityCode></content>`, hasSecCode, tvtTestFixtureSecCode))
		case "/editSecurityAccess":
			hasSecCode = true
			writeTVTNVMSOK(w, "")
		case "/queryNetPortCfg":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><httpPort>%d</httpPort><httpsPort>%d</httpsPort><netPort>%d</netPort></content>`, httpPort, httpsPort, netPort))
		case "/editNetPortCfg":
			if strings.Contains(txt, "<httpPort>8080</httpPort>") {
				httpPort = 8080
			}
			writeTVTNVMSOK(w, "")
		case "/queryRTSPServer":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><rtspServerSwitch>%t</rtspServerSwitch><rtspAuthType>%s</rtspAuthType><rtspPort>%d</rtspPort></content>`, rtspSwitch, rtspAuth, rtspPort))
		case "/editRTSPServer":
			if strings.Contains(txt, "<rtspPort>8554</rtspPort>") {
				rtspPort = 8554
			}
			if strings.Contains(txt, "<rtspAuthType>basic</rtspAuthType>") {
				rtspAuth = "basic"
			}
			writeTVTNVMSOK(w, "")
		case "/queryApiServer":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><apiserverSwitch>%t</apiserverSwitch><authenticationType>%s</authenticationType></content>`, apiSwitch, apiAuth))
		case "/editApiServer":
			apiSwitch = strings.Contains(txt, "<apiserverSwitch>true</apiserverSwitch>")
			writeTVTNVMSOK(w, "")
		case "/queryUPnPCfg":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><switch>%t</switch><mappingType>auto</mappingType><ports><item><portType>HTTP</portType><externalPort>8080</externalPort><internalPort>80</internalPort><status>valid</status></item></ports></content>`, upnpSwitch))
		case "/editUPnPCfg":
			upnpSwitch = strings.Contains(txt, "<switch>true</switch>")
			writeTVTNVMSOK(w, "")
		case "/queryOnvifCfg":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><switch>%t</switch><version>19.6</version></content>`, onvifSwitch))
		case "/editOnvifCfg":
			onvifSwitch = strings.Contains(txt, "<switch>true</switch>")
			writeTVTNVMSOK(w, "")
		case "/queryPasswordSecurity":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><pwdSecLevel>strong</pwdSecLevel><lockEnable>%t</lockEnable><lockTimes>%d</lockTimes><lockDuration>%d</lockDuration></content>`, lockEnable, lockTimes, lockDurMin))
		case "/editPasswordSecurity":
			if strings.Contains(txt, "<lockTimes>3</lockTimes>") {
				lockTimes = 3
			}
			writeTVTNVMSOK(w, "")
		case "/queryBlackAndWhiteList":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><switch>%t</switch><filterType>%s</filterType><filterList><item><ip>192.168.1.10</ip></item></filterList></content>`, bwSwitch, bwFilterType))
		case "/editBlackAndWhiteList":
			bwSwitch = strings.Contains(txt, "<switch>true</switch>")
			writeTVTNVMSOK(w, "")
		case "/queryWhiteLightAlarmOutCfg":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><chl id="%s"><lightSwitch>%t</lightSwitch><durationTime>15</durationTime></chl></content>`, guidCh1, wlSwitch))
		case "/editWhiteLightAlarmOutCfg":
			wlSwitch = strings.Contains(txt, "<lightSwitch>true</lightSwitch>")
			writeTVTNVMSOK(w, "")
		case "/queryAudioAlarmOutCfg":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><chl id="%s"><switch>%t</switch><alarmTimes>2</alarmTimes><audioVolume>90</audioVolume></chl></content>`, guidCh1, aaSwitch))
		case "/editAudioAlarmOutCfg":
			aaSwitch = strings.Contains(txt, "<switch>true</switch>")
			writeTVTNVMSOK(w, "")
		case "/queryBallIPCATCfg":
			if strings.Contains(txt, guidCh2) {
				writeTVTNVMSFail(w, "536870943")
				return
			}
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><chl id="%s"><autoTrackSwitch>%t</autoTrackSwitch><trackDuration>30</trackDuration></chl></content>`, guidCh1, smartTrackSwitch))
		case "/editBallIPCATCfg":
			smartTrackSwitch = strings.Contains(txt, "<autoTrackSwitch>true</autoTrackSwitch>")
			writeTVTNVMSOK(w, "")
		case "/queryLanFreeDeviceList":
			writeTVTNVMSOK(w, `<content><item><ip>10.1.1.115</ip><port>80</port><httpPort>80</httpPort><rtspPort>554</rtspPort><protocolType>ONVIF</protocolType><manufacturer>TVT</manufacturer><productModel>TD-9441E3</productModel><mac>AA:BB:CC:DD:EE:FF</mac><sn>SN-LAN-115</sn><activated>true</activated></item></content>`)
		case "/createDevList":
			expectedEnc := tvt.EncryptECBZeroPad(tvtTestFixtureIPCCred, []byte(tvtTestFixtureAESKey16))
			if strings.Contains(txt, expectedEnc) && strings.Contains(txt, `securityVer="1"`) && !strings.Contains(txt, tvtTestFixtureIPCCred) {
				addDevSawEncPass = true
			}
			writeTVTNVMSOK(w, "")
		case "/editDev":
			editDevCalled = true
			if strings.Contains(txt, "Renamed Gate") {
				ch1Name = "Renamed Gate"
			}
			writeTVTNVMSOK(w, "")
		case "/delDevList":
			if strings.Contains(txt, guidCh2) {
				delDevID = guidCh2
			}
			writeTVTNVMSOK(w, "")
		case "/queryLog":
			writeTVTNVMSOK(w, `<content total="1"><item><logType>OPERATION</logType><time>2026-12-07 09:00:00</time><userName>admin</userName><clientType>WEB</clientType><content>Login success</content><ip>192.168.1.50</ip></item></content>`)
		case "/queryUserList":
			writeTVTNVMSOK(w, `<content><item id="u-1"><userName>admin</userName><authGroupId>g-admin</authGroupId><email>ops@example.com</email><userType>admin</userType><enable>true</enable></item><item id="u-2"><userName>operator1</userName><authGroupId>g-op</authGroupId><enable>true</enable></item></content>`)
		case "/queryAuthGroupList":
			writeTVTNVMSOK(w, `<content><item id="g-admin"><name>Administrator</name><authorities><item>ALL</item></authorities></item><item id="g-op"><name>Operator</name><authorities><item>LIVE</item></authorities></item></content>`)
		case "/queryOnlineUserInfo":
			writeTVTNVMSOK(w, `<content><item id="901"><userName>admin</userName><loginType>WEB</loginType><ip>192.168.1.50</ip><time>2026-12-07 09:00:00</time></item></content>`)
		case "/createUser":
			createUserSawAuth = strings.Contains(txt, "<auth>") && strings.Contains(txt, "auditor")
			writeTVTNVMSOK(w, "")
		case "/delUser":
			if strings.Contains(txt, "u-2") {
				deleteUserID = "u-2"
			}
			writeTVTNVMSOK(w, "")
		case "/exportConfig":
			writeTVTNVMSOK(w, `<content><fileId>config_file</fileId><fileName>secuvision_cfg.bin</fileName></content>`)
		case "/restoreDefaults":
			restoreSawAuth = strings.Contains(txt, "<auth>")
			restoreSawExceptNet = strings.Contains(txt, "<exceptNetworkConfigSwitch>true</exceptNetworkConfigSwitch>")
			writeTVTNVMSOK(w, "")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	cam := openTVTTestCam(t, srv, tvtTestFixtureAdminUser, tvtTestFixtureCred)

	// 1. Core interfaces: DeviceIdentity, Probe, FPSSettings (real MaxFPS=25, NOT 30!), Apply, ChangePassword, Snapshot, Storage, Reboot.
	sn, err := cam.GetSerialNumber(ctx)
	if err != nil || sn != "NF020086R54E" {
		t.Fatalf("GetSerialNumber = (%q, %v), want NF020086R54E", sn, err)
	}
	streams, err := cam.Probe(ctx)
	if err != nil || len(streams) < 2 {
		t.Fatalf("Probe = (%d, %v), want >=2 streams", len(streams), err)
	}
	fpsCap, err := cam.GetFPSCapability(ctx, 0, 0, 1920, 1080, "H.265")
	if err != nil || fpsCap.MaxFPS != 25 || fpsCap.Source != "capability" {
		t.Fatalf("GetFPSCapability = (%+v, %v), want MaxFPS=25 capability", fpsCap, err)
	}
	steps := cam.Apply(ctx, Profile{
		SetCodec:      true,
		Codec:         "H.264",
		SetResolution: true,
		Width:         1920,
		Height:        1080,
		SetFPS:        true,
		FPS:           25,
		SetGOP:        true,
		GOP:           50,
		SetBitrate:    true,
		Bitrate:       2048,
		BitrateMode:   "CBR",
		SetAudioAAC:   true,
		SetOSD:        true,
		OSDLines:      []string{"NewWM-2026"},
	}, nil)
	for _, st := range steps {
		if !st.OK {
			t.Errorf("Apply step %q failed: err=%s detail=%s", st.Step, st.Err, st.Detail)
		}
	}
	if err := cam.ChangePassword(ctx, tvtTestFixtureAdminUser, tvtTestFixtureNewCred); err != nil || !passwordChanged {
		t.Fatalf("ChangePassword failed: err=%v changed=%v", err, passwordChanged)
	}
	if jpg, err := cam.Snapshot(ctx, 0, 0); err != nil || len(jpg) < 256 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		t.Fatalf("Snapshot failed: len=%d err=%v", len(jpg), err)
	}
	if err := cam.SetChannelName(ctx, 0, "Renamed Gate"); err != nil {
		t.Fatalf("SetChannelName failed: %v", err)
	}
	if devs, err := cam.GetStorageInfo(ctx); err != nil || len(devs) != 3 {
		t.Fatalf("GetStorageInfo = (%d, %v), want 3", len(devs), err)
	}
	if err := cam.FormatStorage(ctx, "SATA-1"); err != nil || !formatSawAuth {
		t.Fatalf("FormatStorage failed: err=%v sawAuth=%v", err, formatSawAuth)
	}
	if err := cam.Reboot(ctx); err != nil {
		t.Fatalf("Reboot failed: %v", err)
	}

	// 2. PictureSettings, NetworkSettings, AutoRebootConfig, DeviceTimeConfig, PTZControl.
	col, opts, err := cam.GetPicture(ctx, 0)
	if err != nil || col["Brightness"] != 52 || opts["Mirror"] != true {
		t.Fatalf("GetPicture unexpected: col=%v opts=%v err=%v", col, opts, err)
	}
	col2, opts2, err := cam.SetPicture(ctx, 0, map[string]any{"Brightness": 72}, map[string]any{"Flip": true, "DayNightColor": 2, "AntiFlicker": 1})
	if err != nil || col2["Brightness"] != 72 || opts2["Flip"] != true || opts2["DayNightColor"] != 2 || opts2["AntiFlicker"] != 1 {
		t.Fatalf("SetPicture unexpected: col=%v opts=%v err=%v", col2, opts2, err)
	}
	if pcaps, err := cam.GetPictureCaps(ctx, 0); err != nil || pcaps["WDREnable"] != "true" {
		t.Fatalf("GetPictureCaps = (%v, %v)", pcaps, err)
	}

	netCfg, err := cam.GetNetworkConfig(ctx)
	if err != nil || netCfg.DefaultInterface != "eth0" || netCfg.Interfaces["eth0"]["IPAddress"] != "192.168.1.253" {
		t.Fatalf("GetNetworkConfig = (%+v, %v)", netCfg, err)
	}
	if err := cam.SetStaticIP(ctx, "eth0", false, "not-an-ip", "255.255.255.0", "", nil); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("SetStaticIP bad IP err = %v, want ErrInvalidParam", err)
	}
	if err := cam.SetStaticIP(ctx, "eth0", false, "192.168.1.250", "255.255.255.0", "192.168.1.1", []string{"8.8.8.8"}); err != nil {
		t.Fatalf("SetStaticIP failed: %v", err)
	}
	if _, err := cam.GetWiFiConfig(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("GetWiFiConfig err = %v, want ErrUnsupported", err)
	}
	if err := cam.SetWiFiConfig(ctx, "wlan0", "ssid", tvtTestFixtureCred, "WPA2"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("SetWiFiConfig err = %v, want ErrUnsupported", err)
	}
	if _, err := cam.ScanWiFi(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ScanWiFi err = %v, want ErrUnsupported", err)
	}

	ar, err := cam.GetAutoReboot(ctx)
	if err != nil || !ar.Enable || ar.Day != 7 || ar.Hour != 3 || ar.Minute != 30 {
		t.Fatalf("GetAutoReboot = (%+v, %v)", ar, err)
	}
	if err := cam.SetAutoReboot(ctx, dahua.AutoReboot{Enable: true, Day: dahua.AutoRebootEveryday, Hour: 4, Minute: 15}); err != nil {
		t.Fatalf("SetAutoReboot failed: %v", err)
	}
	ar2, err := cam.GetAutoReboot(ctx)
	if err != nil || ar2.Day != 0 || ar2.Hour != 4 || ar2.Minute != 15 {
		t.Fatalf("GetAutoReboot read-back = (%+v, %v)", ar2, err)
	}

	tc, err := cam.GetTimeConfig(ctx)
	if err != nil || !tc.NTPEnable || tc.TimeZone != 10 {
		t.Fatalf("GetTimeConfig = (%+v, %v)", tc, err)
	}
	if err := cam.SetTimeConfig(ctx, dahua.TimeConfig{NTPEnable: true, NTPAddress: "time.google.com", TimeZone: 7}); err != nil {
		t.Fatalf("SetTimeConfig failed: %v", err)
	}

	if err := cam.PTZMove(ctx, 0, "Up", 5, true); err != nil || lastPTZAction != "Up" {
		t.Fatalf("PTZMove(Up) failed: err=%v last=%q", err, lastPTZAction)
	}
	if err := cam.PTZMove(ctx, 0, "Up", 5, false); err != nil || lastPTZAction != "StopAction" {
		t.Fatalf("PTZMove(Stop) failed: err=%v last=%q", err, lastPTZAction)
	}
	if err := cam.PTZMove(ctx, 0, "GotoPreset:3", 0, true); err != nil || lastPresetGoto != 3 {
		t.Fatalf("PTZMove(GotoPreset:3) failed: err=%v goto=%d", err, lastPresetGoto)
	}
	if err := cam.PTZMove(ctx, 0, "SetPreset:5", 0, true); err != nil || lastPresetSet != 5 {
		t.Fatalf("PTZMove(SetPreset:5) failed: err=%v set=%d", err, lastPresetSet)
	}
	if err := cam.PTZMove(ctx, 0, "ClearPreset:5", 0, true); err != nil || lastPresetDel != 5 {
		t.Fatalf("PTZMove(ClearPreset:5) failed: err=%v del=%d", err, lastPresetDel)
	}
	if err := cam.PTZMove(ctx, 0, "GotoPreset:256", 0, true); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("PTZMove(GotoPreset:256) err = %v, want ErrInvalidParam", err)
	}

	// 3. All 12 Shared iVMS Interfaces.
	sched, err := cam.GetRecordSchedule(ctx, 0)
	if err != nil || sched.Mode != "continuous" || !sched.RecycleRecord || !sched.WorkState.Recording {
		t.Fatalf("GetRecordSchedule = (%+v, %v)", sched, err)
	}
	evMode := "event"
	recOff := false
	sched2, err := cam.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{Mode: &evMode, RecycleRecord: &recOff})
	if err != nil || sched2.Mode != "event" || sched2.RecycleRecord {
		t.Fatalf("SetRecordSchedule = (%+v, %v)", sched2, err)
	}
	if err := cam.SetStorageProperty(ctx, 0, 2, nil); err != nil || diskModeProp != "read" {
		t.Fatalf("SetStorageProperty failed: err=%v prop=%q", err, diskModeProp)
	}
	if err := cam.SetStorageWorkMode(ctx, "SATA-1", "Redundant"); err != nil || diskModeProp != "redundant" {
		t.Fatalf("SetStorageWorkMode failed: err=%v prop=%q", err, diskModeProp)
	}

	aud, err := cam.GetHikAudio(ctx, 0)
	if err != nil || aud.Vendor != "tvt" || aud.MainAudioCodec != "G.711U" || aud.MicVolume != 65 {
		t.Fatalf("GetHikAudio = (%+v, %v)", aud, err)
	}
	newAudCodec, newMicVol := "G.711A", 80
	aud2, err := cam.SetHikAudio(ctx, 0, HikAudioUpdate{MainAudioCodec: &newAudCodec, MicVolume: &newMicVol})
	if err != nil || aud2.MainAudioCodec != "G.711A" || aud2.MicVolume != 80 {
		t.Fatalf("SetHikAudio = (%+v, %v)", aud2, err)
	}

	osdCfg, err := cam.GetOSDConfig(ctx, 0)
	if err != nil || !osdCfg.WatermarkSupported || osdCfg.WatermarkText != "NewWM-2026" || !osdCfg.LogoOverlay.Supported {
		t.Fatalf("GetOSDConfig = (%+v, %v)", osdCfg, err)
	}
	newTitle, logoOn := "Lobby Cam", true
	osdCfg2, err := cam.SetOSDConfig(ctx, 0, OSDConfigUpdate{ChannelName: &newTitle, LogoOverlayEnabled: &logoOn})
	if err != nil || osdCfg2.ChannelName != "Lobby Cam" || !osdCfg2.LogoOverlay.Enabled {
		t.Fatalf("SetOSDConfig = (%+v, %v)", osdCfg2, err)
	}

	pm, err := cam.GetPrivacyMask(ctx, 0)
	if err != nil || !pm.Enabled || len(pm.Zones) != 1 || pm.MaxZones != 4 {
		t.Fatalf("GetPrivacyMask = (%+v, %v)", pm, err)
	}
	newZones := []PrivacyMaskZone{{X: 10, Y: 20, W: 200, H: 150}}
	pm2, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &newZones})
	if err != nil || len(pm2.Zones) != 1 || pm2.Zones[0].W != 200 {
		t.Fatalf("SetPrivacyMask = (%+v, %v)", pm2, err)
	}

	mot, err := cam.GetMotionConfig(ctx, 0)
	if err != nil || !mot.Enabled || len(mot.Grid) != 18 || len(mot.Grid[0]) != 22 || !mot.RecordTrigger {
		t.Fatalf("GetMotionConfig = (%+v, %v)", mot, err)
	}
	maxSens, popOn := 5, true
	mot2, err := cam.SetMotionConfig(ctx, 0, MotionConfigUpdate{Sensitivity: &maxSens, MonitorWarning: &popOn})
	if err != nil || mot2.Sensitivity != 5 || !mot2.MonitorWarning {
		t.Fatalf("SetMotionConfig = (%+v, %v)", mot2, err)
	}

	ex, err := cam.GetExceptions(ctx)
	if err != nil || len(ex.Items) != 5 || ex.Items[0].Key != "diskFull" || ex.Items[1].Key != "diskError" {
		t.Fatalf("GetExceptions = (%+v, %v)", ex, err)
	}
	ex2, err := cam.SetExceptions(ctx, ExceptionsUpdate{Items: []ExceptionItem{{Key: "diskFull", AudibleWarning: true, Email: true}}})
	if err != nil || !ex2.Items[0].AudibleWarning {
		t.Fatalf("SetExceptions = (%+v, %v)", ex2, err)
	}

	cloud, err := cam.GetEzvizCloud(ctx)
	if err != nil || cloud.CloudType != "tvt_p2p" || !cloud.Enabled || !cloud.Online || !cloud.HasVerifCode {
		t.Fatalf("GetEzvizCloud = (%+v, %v)", cloud, err)
	}
	cloudJSON, _ := json.Marshal(cloud)
	if strings.Contains(string(cloudJSON), tvtTestFixtureSecCode) || securityCodeCalled.Load() != 0 {
		t.Fatalf("SECURITY VIOLATION: securityCode leaked or querySecurityCode called (%d): %s", securityCodeCalled.Load(), cloudJSON)
	}
	p2pOff := false
	cloud2, err := cam.SetEzvizCloud(ctx, EzvizCloudUpdate{Enabled: &p2pOff})
	if err != nil || cloud2.Enabled {
		t.Fatalf("SetEzvizCloud = (%+v, %v)", cloud2, err)
	}

	na, err := cam.GetNetworkAdvanced(ctx)
	if err != nil || na.HTTPPort != 80 || na.SDKPort != 6036 || na.RTSPPort != 554 || !na.UPnPEnabled || !na.UPnPWorking {
		t.Fatalf("GetNetworkAdvanced = (%+v, %v)", na, err)
	}
	newHTTP, newRTSP, newMTU := 8080, 8554, 1400
	na2, rebootRec, err := cam.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{HTTPPort: &newHTTP, RTSPPort: &newRTSP, MTU: &newMTU})
	if err != nil || !rebootRec || na2.HTTPPort != 8080 || na2.RTSPPort != 8554 || na2.MTU != 1400 {
		t.Fatalf("SetNetworkAdvanced = (%+v, rb=%v, %v)", na2, rebootRec, err)
	}

	sec, err := cam.GetSecurityConfig(ctx)
	if err != nil || sec.DeviceName != "Secuvision-HQ" || !sec.LoginLockEnabled || sec.LockLoginTimes != 5 || sec.LoginFailLockTime != 600 {
		t.Fatalf("GetSecurityConfig = (%+v, %v)", sec, err)
	}
	newLockTimes, newRTSPAuth, afOn := 3, 1, true
	sec2, err := cam.SetSecurityConfig(ctx, SecurityConfigUpdate{LockLoginTimes: &newLockTimes, RTSPAuth: &newRTSPAuth, AccessFilterEnabled: &afOn})
	if err != nil || sec2.LockLoginTimes != 3 || sec2.RTSPAuth != 1 || sec2.AccessFilterEnabled == nil || !*sec2.AccessFilterEnabled {
		t.Fatalf("SetSecurityConfig = (%+v, %v)", sec2, err)
	}

	zd, err := cam.GetZoneAndDST(ctx)
	if err != nil || zd.TimezoneIndex != 7 {
		t.Fatalf("GetZoneAndDST = (%+v, %v)", zd, err)
	}
	dstOff := false
	zd2, err := cam.SetZoneAndDST(ctx, ZoneAndDSTUpdate{DSTEnabled: &dstOff})
	if err != nil || zd2.DSTEnabled {
		t.Fatalf("SetZoneAndDST = (%+v, %v)", zd2, err)
	}

	caps, err := cam.GetDeviceCapabilities(ctx)
	if err != nil || caps.Vendor != "tvt" || caps.MaxPresets != 255 || caps.MaxPTZSpeed != 8 ||
		!caps.SupportsSMART || !caps.SupportsNVRChannels || !caps.SupportsAuditLogs || !caps.SupportsSMD ||
		!caps.SupportsDeterrenceLight || !caps.SupportsDeterrenceSpeaker || !caps.SupportsImouSmartTrack {
		t.Fatalf("GetDeviceCapabilities unexpected: %+v err=%v", caps, err)
	}

	// 4. All 10 SmartPSS / NVR Superpower Interfaces.
	presets, err := cam.GetPTZPresets(ctx, 0)
	if err != nil || len(presets) != 2 || presets[1].Index != 3 || presets[1].Name != "Cashier" {
		t.Fatalf("GetPTZPresets = (%+v, %v)", presets, err)
	}

	hddHealth, err := cam.GetHDDHealth(ctx)
	if err != nil || len(hddHealth) != 3 {
		t.Fatalf("GetHDDHealth = (%d, %v), want 3", len(hddHealth), err)
	}
	if hddHealth[0].Health != dahua.HDDHealthHealthy || hddHealth[1].Health != dahua.HDDHealthWarning || hddHealth[2].Health != dahua.HDDHealthCritical {
		t.Fatalf("HDD thermal classification mismatch: d0=%s(%dC) d1=%s(%dC) d2=%s(%dC)",
			hddHealth[0].Health, hddHealth[0].TemperatureC,
			hddHealth[1].Health, hddHealth[1].TemperatureC,
			hddHealth[2].Health, hddHealth[2].TemperatureC)
	}

	tel, err := cam.GetSystemTelemetry(ctx)
	if err != nil || tel.CPUUsagePercent != 0 || tel.MemoryTotalMB != 0 || tel.UptimeSeconds != 0 || tel.AuthorityLimited || tel.SerialNumber != "NF020086R54E" {
		t.Fatalf("GetSystemTelemetry = (%+v, %v)", tel, err)
	}

	smd, err := cam.GetSMD(ctx, 0)
	if err != nil || !smd.Supported || !smd.Human || !smd.Vehicle || smd.TableName != "Motion.ObjectFilter" {
		t.Fatalf("GetSMD = (%+v, %v)", smd, err)
	}
	humanOff := false
	smd2, err := cam.SetSMD(ctx, 0, SMDConfigUpdate{Human: &humanOff})
	if err != nil || smd2.Human || !smd2.Vehicle {
		t.Fatalf("SetSMD = (%+v, %v)", smd2, err)
	}

	det, err := cam.GetDeterrence(ctx, 0)
	if err != nil || !det.Supported || !det.SupportedLight || !det.SupportedSpeaker || det.LightOn || det.SpeakerOn {
		t.Fatalf("GetDeterrence = (%+v, %v)", det, err)
	}
	det2, err := cam.TriggerDeterrence(ctx, 0, "white_light", true)
	if err != nil || !det2.LightOn {
		t.Fatalf("TriggerDeterrence(white_light) = (%+v, %v)", det2, err)
	}
	det3, err := cam.TriggerDeterrence(ctx, 0, "speaker", true)
	if err != nil || !det3.SpeakerOn {
		t.Fatalf("TriggerDeterrence(speaker) = (%+v, %v)", det3, err)
	}
	if _, err := cam.TriggerDeterrence(ctx, 0, "laser", true); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("TriggerDeterrence invalid target err = %v, want ErrInvalidParam", err)
	}

	exPTZ, err := cam.GetImouPTZExtras(ctx, 0)
	if err != nil || !exPTZ.SupportedSmartTrack || exPTZ.SupportedLensMask || !exPTZ.SmartTrack {
		t.Fatalf("GetImouPTZExtras(ch0) = (%+v, %v)", exPTZ, err)
	}
	stOff := false
	exPTZ2, err := cam.SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{SmartTrack: &stOff})
	if err != nil || exPTZ2.SmartTrack {
		t.Fatalf("SetImouPTZExtras(ch0) = (%+v, %v)", exPTZ2, err)
	}
	// Unsupported channel ch1 returns clean SupportedSmartTrack: false, SupportedLensMask: false.
	exPTZUnsup, err := cam.GetImouPTZExtras(ctx, 1)
	if err != nil || exPTZUnsup.SupportedSmartTrack || exPTZUnsup.SupportedLensMask {
		t.Fatalf("GetImouPTZExtras(ch1) = (%+v, %v)", exPTZUnsup, err)
	}
	lmOn := true
	if _, err := cam.SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{LensMask: &lmOn}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("SetImouPTZExtras(LensMask) err = %v, want ErrUnsupported", err)
	}

	live, err := cam.GetNVRChannelsLive(ctx)
	if err != nil || live.TotalChannels != 16 || live.ActiveChannels != 1 || len(live.Channels) != 2 || !live.Channels[0].PoE || live.Channels[0].Status != "Connected" || live.Channels[1].Status != "Disconnected" {
		t.Fatalf("GetNVRChannelsLive = (%+v, %v)", live, err)
	}
	liveJSON, _ := json.Marshal(live)
	if strings.Contains(strings.ToLower(string(liveJSON)), "password") {
		t.Fatalf("SECURITY VIOLATION: NVRChannelsLive JSON contains password field: %s", liveJSON)
	}
	disc, err := cam.DiscoverNVRCameras(ctx, "", "", 5)
	if err != nil || len(disc) != 1 || disc[0].IP != "10.1.1.115" {
		t.Fatalf("DiscoverNVRCameras = (%+v, %v)", disc, err)
	}
	if err := cam.ManageNVRChannel(ctx, NVRChannelManageRequest{
		Action:   "add",
		Channel:  2,
		Name:     "Table 3",
		IP:       "10.1.1.115",
		Port:     80,
		Protocol: "ONVIF",
		Username: "admin",
		Password: tvtTestFixtureIPCCred,
	}); err != nil || !addDevSawEncPass {
		t.Fatalf("ManageNVRChannel(add) failed: err=%v encPass=%v", err, addDevSawEncPass)
	}
	if err := cam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "update", Channel: 0, Name: "Gate Updated"}); err != nil || !editDevCalled {
		t.Fatalf("ManageNVRChannel(update) failed: err=%v edited=%v", err, editDevCalled)
	}
	if err := cam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "delete", Channel: 1}); err != nil || delDevID != guidCh2 {
		t.Fatalf("ManageNVRChannel(delete) failed: err=%v delID=%q", err, delDevID)
	}

	logs, err := cam.QueryDeviceLogs(ctx, time.Now().Add(-time.Hour), time.Now(), 50)
	if err != nil || len(logs) != 1 || logs[0].User != "admin" {
		t.Fatalf("QueryDeviceLogs = (%+v, %v)", logs, err)
	}

	us, err := cam.GetUsersAndSessions(ctx)
	if err != nil || len(us.Users) != 2 || len(us.Groups) != 2 || len(us.Sessions) != 1 || us.AuthorityLimited {
		t.Fatalf("GetUsersAndSessions = (%+v, %v)", us, err)
	}
	usJSON, _ := json.Marshal(us)
	if strings.Contains(strings.ToLower(string(usJSON)), "password") || strings.Contains(string(usJSON), tvtTestFixtureCred) {
		t.Fatalf("SECURITY VIOLATION: UsersSessions JSON leaks secret: %s", usJSON)
	}
	if err := cam.KickSession(ctx, 901); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("KickSession err = %v, want ErrUnsupported", err)
	}
	if err := cam.ManageUser(ctx, ManageUserRequest{Action: "create", Name: "auditor", Password: tvtTestFixtureNewCred, Group: "Operator"}); err != nil || !createUserSawAuth {
		t.Fatalf("ManageUser(create) failed: err=%v sawAuth=%v", err, createUserSawAuth)
	}
	if err := cam.ManageUser(ctx, ManageUserRequest{Action: "delete", Name: "operator1"}); err != nil || deleteUserID != "u-2" {
		t.Fatalf("ManageUser(delete) failed: err=%v delID=%q", err, deleteUserID)
	}

	backup, err := cam.ExportConfigBackup(ctx)
	if err != nil || backup.SizeBytes != len(backupPayload) || backup.SHA256 != expectedBackupHex || backup.Format != "tvt-nvms-config" {
		t.Fatalf("ExportConfigBackup = (%+v, %v)", backup, err)
	}
	backupJSON, _ := json.Marshal(backup)
	if strings.Contains(string(backupJSON), "BINARY-BACKUP-ARCHIVE") {
		t.Fatalf("SECURITY VIOLATION: ConfigBackup JSON leaked raw payload: %s", backupJSON)
	}
	preserved, err := cam.RestoreConfigSafe(ctx, nil)
	if err != nil || !restoreSawAuth || !restoreSawExceptNet || len(preserved) == 0 || preserved[0] != "Network" {
		t.Fatalf("RestoreConfigSafe = (%v, %v) auth=%v exceptNet=%v", preserved, err, restoreSawAuth, restoreSawExceptNet)
	}
}

func encodeBase64Test(b []byte) string {
	const table = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var out strings.Builder
	for i := 0; i < len(b); i += 3 {
		var n uint32
		rem := len(b) - i
		n |= uint32(b[i]) << 16
		if rem > 1 {
			n |= uint32(b[i+1]) << 8
		}
		if rem > 2 {
			n |= uint32(b[i+2])
		}
		out.WriteByte(table[(n>>18)&63])
		out.WriteByte(table[(n>>12)&63])
		if rem > 1 {
			out.WriteByte(table[(n>>6)&63])
		} else {
			out.WriteByte('=')
		}
		if rem > 2 {
			out.WriteByte(table[n&63])
		} else {
			out.WriteByte('=')
		}
	}
	return out.String()
}

// ============================================================================
// Plane 2: ONVIF-Only ("rtsp" media account) Fallback + Ch16/Ch04 + 403 Gates
// ============================================================================

func TestTVTAdapterPlane2ONVIFOnlyFallbackAndLastChannel(t *testing.T) {
	ch16JPEG := makeTVTTestJPEG(1024)
	ch04JPEG := makeTVTTestJPEG(768)

	const (
		digestRealm = "TVT-NVMS9000"
		digestNonce = "nonce-onvif-ch16"
	)

	var (
		mu             sync.Mutex
		encCodec       = "H265"
		encW           = 2560
		encH           = 1440
		encFPS         = 20.0
		encBR          = 4096
		encGOP         = 40
		encCBR         = false
		imgBright      = 50.0
		imgContrast    = 50.0
		imgSat         = 50.0
		imgSharp       = 100.0
		imgIR          = "AUTO"
		imgWBMode      = "AUTO"
		imgWDRMode     = "OFF"
		imgBLCMode     = "OFF"
		ch16Title      = "Table 15"
		ch04Title      = "Table 2"
		ch16DateFmt    = "dd/MM/yyyy"
		ch16TimeFmt    = "HH:mm:ss"
		audioEnc       = "PCMU"
		nicIP          = "192.168.1.253"
		nicPrefix      = 24
		nicDHCP        = false
		nicMTU         = 1500
		gwIP           = "192.168.1.1"
		dnsIP          = "8.8.8.8"
		httpPort       = 80
		rtspPort       = 554
		dtType         = "NTP"
		dtDST          = true
		posixTZ        = "EST-10EST,M10.1.0,M4.1.0/3"
		ntpServer      = "au.pool.ntp.org"
		ptzMoved       bool
		ptzStopped     bool
		ptzPresetGoto  string
		ptzPresetSet   string
		ptzPresetDel   string
		onvifUsersList = []string{"admin", "rtsp"}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)

		mu.Lock()
		defer mu.Unlock()

		switch r.URL.Path {
		case "/reqLogin":
			writeTVTNVMSOK(w, `<content><nonce>n-rtsp</nonce><sessionId>{SID-RTSP}</sessionId><token>t</token></content>`)
		case "/doLogin":
			// Simulate rtsp ONVIF-only account rejected on NVMS-9000 XML login.
			writeTVTNVMSFail(w, "536870948")
		case "/onvif/device_service":
			switch {
			case strings.Contains(txt, "GetDeviceInformation"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetDeviceInformationResponse><Manufacturer>TVT</Manufacturer><Model>NVR-0816B2-16P</Model><FirmwareVersion>1.4.10</FirmwareVersion><SerialNumber>NF020086R54E</SerialNumber><HardwareId>HI3536D</HardwareId></GetDeviceInformationResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetServices"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetServicesResponse><Service><Namespace>http://www.onvif.org/ver20/ptz/wsdl</Namespace><XAddr>http://127.0.0.1/onvif/PTZ</XAddr><Version><Major>19</Major><Minor>6</Minor></Version></Service><Service><Namespace>http://www.onvif.org/ver20/imaging/wsdl</Namespace><XAddr>http://127.0.0.1/onvif/Imaging</XAddr><Version><Major>19</Major><Minor>6</Minor></Version></Service></GetServicesResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetHostname"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetHostnameResponse><HostnameInformation><Name>Secuvision-ONVIF</Name></HostnameInformation></GetHostnameResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetNetworkInterfaces"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetNetworkInterfacesResponse><NetworkInterfaces token="eth0"><Enabled>true</Enabled><Info><Name>eth0</Name><HwAddress>00:11:22:33:44:99</HwAddress><MTU>%d</MTU></Info><IPv4><Enabled>true</Enabled><Config><Manual><Address>%s</Address><PrefixLength>%d</PrefixLength></Manual><DHCP>%t</DHCP></Config></IPv4></NetworkInterfaces></GetNetworkInterfacesResponse></s:Body></s:Envelope>`,
					nicMTU, nicIP, nicPrefix, nicDHCP)))
			case strings.Contains(txt, "SetNetworkInterfaces"):
				if strings.Contains(txt, "<tt:Address>192.168.1.240</tt:Address>") {
					nicIP = "192.168.1.240"
				}
				if strings.Contains(txt, "<tt:MTU>1450</tt:MTU>") {
					nicMTU = 1450
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetNetworkInterfacesResponse><RebootNeeded>false</RebootNeeded></SetNetworkInterfacesResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetDNS"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetDNSResponse><DNSInformation><FromDHCP>false</FromDHCP><DNSManual><IPv4Address>%s</IPv4Address></DNSManual></DNSInformation></GetDNSResponse></s:Body></s:Envelope>`, dnsIP)))
			case strings.Contains(txt, "SetDNS"):
				if strings.Contains(txt, "1.1.1.1") {
					dnsIP = "1.1.1.1"
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetDNSResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetNetworkDefaultGateway"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetNetworkDefaultGatewayResponse><NetworkGateway><IPv4Address>%s</IPv4Address></NetworkGateway></GetNetworkDefaultGatewayResponse></s:Body></s:Envelope>`, gwIP)))
			case strings.Contains(txt, "SetNetworkDefaultGateway"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetNetworkDefaultGatewayResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetNetworkProtocols"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetNetworkProtocolsResponse><NetworkProtocols><Name>HTTP</Name><Enabled>true</Enabled><Port>%d</Port></NetworkProtocols><NetworkProtocols><Name>RTSP</Name><Enabled>true</Enabled><Port>%d</Port></NetworkProtocols></GetNetworkProtocolsResponse></s:Body></s:Envelope>`, httpPort, rtspPort)))
			case strings.Contains(txt, "SetNetworkProtocols"):
				if strings.Contains(txt, "<tt:Port>8081</tt:Port>") {
					httpPort = 8081
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetNetworkProtocolsResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetSystemDateAndTime"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetSystemDateAndTimeResponse><SystemDateAndTime><DateTimeType>%s</DateTimeType><DaylightSavings>%t</DaylightSavings><TimeZone><TZ>%s</TZ></TimeZone><UTCDateTime><Time><Hour>2</Hour><Minute>0</Minute><Second>0</Second></Time><Date><Year>2026</Year><Month>12</Month><Day>7</Day></Date></UTCDateTime><LocalDateTime><Time><Hour>12</Hour><Minute>0</Minute><Second>0</Second></Time><Date><Year>2026</Year><Month>12</Month><Day>7</Day></Date></LocalDateTime></SystemDateAndTime></GetSystemDateAndTimeResponse></s:Body></s:Envelope>`, dtType, dtDST, posixTZ)))
			case strings.Contains(txt, "SetSystemDateAndTime"):
				dtDST = strings.Contains(txt, "<tds:DaylightSavings>true</tds:DaylightSavings>")
				if strings.Contains(txt, "STD-7") {
					posixTZ = "STD-7"
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetSystemDateAndTimeResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetNTP"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetNTPResponse><NTPInformation><FromDHCP>false</FromDHCP><NTPManual><DNSname>%s</DNSname></NTPManual></NTPInformation></GetNTPResponse></s:Body></s:Envelope>`, ntpServer)))
			case strings.Contains(txt, "SetNTP"):
				if strings.Contains(txt, "time.cloudflare.com") {
					ntpServer = "time.cloudflare.com"
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetNTPResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetUsers"):
				var ub strings.Builder
				for _, u := range onvifUsersList {
					lvl := "User"
					if u == "admin" {
						lvl = "Administrator"
					}
					fmt.Fprintf(&ub, `<User><Username>%s</Username><UserLevel>%s</UserLevel></User>`, u, lvl)
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetUsersResponse>` + ub.String() + `</GetUsersResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "CreateUsers"):
				onvifUsersList = append(onvifUsersList, "viewer1")
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><CreateUsersResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "DeleteUsers"):
				onvifUsersList = []string{"admin", "rtsp"}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><DeleteUsersResponse/></s:Body></s:Envelope>`))
			default:
				http.NotFound(w, r)
			}

		case "/onvif/Recording":
			// TVT Recording exposes ALL 16 channels incl. Ch04 & Ch16!
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetRecordingsResponse><RecordingItem><RecordingToken>Record_1_0</RecordingToken></RecordingItem><RecordingItem><RecordingToken>Record_4_0</RecordingToken></RecordingItem><RecordingItem><RecordingToken>Record_16_0</RecordingToken></RecordingItem></GetRecordingsResponse></s:Body></s:Envelope>`))

		case "/onvif/Media1":
			if strings.Contains(txt, "GetSnapshotUri") {
				// Simulate live TVT NVR off-by-one bug: ter:NoProfile on Ch16 & Ch04!
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:InvalidArgVal</s:Value><s:Subcode><s:Value>ter:NoProfile</s:Value></s:Subcode></s:Subcode></s:Code><s:Reason><s:Text>NoProfile</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`))
				return
			}
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetProfilesResponse><Profiles token="Profile_1_0"><Name>Ch1</Name><AudioEncoderConfiguration><Encoding>PCMU</Encoding></AudioEncoderConfiguration></Profiles></GetProfilesResponse></s:Body></s:Envelope>`))

		case "/onvif/Media2":
			switch {
			case strings.Contains(txt, "GetVideoEncoderConfigurations"):
				vecTok := "entities_1_0_2"
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetVideoEncoderConfigurationsResponse><Configurations token="%s" GovLength="%d" Profile="Main"><Name>Ch1Main</Name><Encoding>%s</Encoding><Resolution><Width>%d</Width><Height>%d</Height></Resolution><RateControl ConstantBitRate="%t"><FrameRateLimit>%.0f</FrameRateLimit><BitrateLimit>%d</BitrateLimit></RateControl></Configurations></GetVideoEncoderConfigurationsResponse></s:Body></s:Envelope>`,
					vecTok, encGOP, encCodec, encW, encH, encCBR, encFPS, encBR)))
			case strings.Contains(txt, "GetVideoEncoderConfigurationOptions"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetVideoEncoderConfigurationOptionsResponse><Options GovLengthRange="10 90" FrameRatesSupported="25 20 15" ProfilesSupported="Main" ConstantBitRateSupported="true"><Encoding>H265</Encoding><ResolutionsAvailable><Width>2560</Width><Height>1440</Height></ResolutionsAvailable><ResolutionsAvailable><Width>1920</Width><Height>1080</Height></ResolutionsAvailable><BitrateRange><Min>256</Min><Max>8192</Max></BitrateRange></Options></GetVideoEncoderConfigurationOptionsResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "SetVideoEncoderConfiguration"):
				if strings.Contains(txt, "<tt:Encoding>H264</tt:Encoding>") {
					encCodec = "H264"
				}
				if strings.Contains(txt, "<tt:Width>1920</tt:Width>") {
					encW, encH = 1920, 1080
				}
				if strings.Contains(txt, "<tt:FrameRateLimit>25</tt:FrameRateLimit>") {
					encFPS = 25
				}
				if strings.Contains(txt, "<tt:BitrateLimit>2048</tt:BitrateLimit>") {
					encBR = 2048
				}
				if strings.Contains(txt, `ConstantBitRate="true"`) {
					encCBR = true
				}
				if strings.Contains(txt, `GovLength="50"`) {
					encGOP = 50
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetVideoEncoderConfigurationResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetOSDs"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetOSDsResponse>
<OSDs token="osd_1_1"><VideoSourceConfigurationToken>entities_1_0_1</VideoSourceConfigurationToken><Type>Text</Type><Position><Type>Custom</Type><Pos x="-0.8" y="0.8"/></Position><TextString><Type>Plain</Type><FontSize>18</FontSize><PlainText>Main Bar</PlainText></TextString></OSDs>
<OSDs token="osd_4_1"><VideoSourceConfigurationToken>entities_4_0_1</VideoSourceConfigurationToken><Type>Text</Type><Position><Type>Custom</Type><Pos x="-0.8" y="0.8"/></Position><TextString><Type>Plain</Type><FontSize>18</FontSize><PlainText>%s</PlainText></TextString></OSDs>
<OSDs token="osd_16_1"><VideoSourceConfigurationToken>entities_16_0_1</VideoSourceConfigurationToken><Type>Text</Type><Position><Type>Custom</Type><Pos x="-0.8" y="0.8"/></Position><TextString><Type>Plain</Type><FontSize>20</FontSize><PlainText>%s</PlainText></TextString></OSDs>
<OSDs token="osd_16_2"><VideoSourceConfigurationToken>entities_16_0_1</VideoSourceConfigurationToken><Type>Text</Type><Position><Type>Custom</Type><Pos x="0.5" y="0.8"/></Position><TextString><Type>DateAndTime</Type><DateFormat>%s</DateFormat><TimeFormat>%s</TimeFormat><FontSize>20</FontSize></TextString></OSDs>
</GetOSDsResponse></s:Body></s:Envelope>`, ch04Title, ch16Title, ch16DateFmt, ch16TimeFmt)))
			case strings.Contains(txt, "SetOSD"):
				if strings.Contains(txt, "Table 15 VIP") {
					ch16Title = "Table 15 VIP"
				}
				if strings.Contains(txt, "yyyy-MM-dd") {
					ch16DateFmt = "yyyy-MM-dd"
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetOSDResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetAudioEncoderConfigurations"):
				aecTok := "entities_1_0_3"
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetAudioEncoderConfigurationsResponse><Configurations token="%s"><Name>Audio1</Name><UseCount>1</UseCount><Encoding>%s</Encoding><Bitrate>64</Bitrate><SampleRate>8</SampleRate></Configurations></GetAudioEncoderConfigurationsResponse></s:Body></s:Envelope>`, aecTok, audioEnc)))
			case strings.Contains(txt, "GetAudioEncoderConfigurationOptions"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetAudioEncoderConfigurationOptionsResponse><Options><Encoding>PCMU</Encoding></Options><Options><Encoding>PCMA</Encoding></Options></GetAudioEncoderConfigurationOptionsResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "SetAudioEncoderConfiguration"):
				if strings.Contains(txt, "<tt:Encoding>PCMA</tt:Encoding>") {
					audioEnc = "PCMA"
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetAudioEncoderConfigurationResponse/></s:Body></s:Envelope>`))
			default:
				http.NotFound(w, r)
			}

		case "/onvif/Imaging":
			switch {
			case strings.Contains(txt, "GetImagingSettings"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetImagingSettingsResponse><ImagingSettings><BacklightCompensation><Mode>%s</Mode><Level>20</Level></BacklightCompensation><Brightness>%.0f</Brightness><ColorSaturation>%.0f</ColorSaturation><Contrast>%.0f</Contrast><IrCutFilter>%s</IrCutFilter><Sharpness>%.0f</Sharpness><WideDynamicRange><Mode>%s</Mode><Level>50</Level></WideDynamicRange><WhiteBalance><Mode>%s</Mode><CrGain>50</CrGain><CbGain>50</CbGain></WhiteBalance></ImagingSettings></GetImagingSettingsResponse></s:Body></s:Envelope>`,
					imgBLCMode, imgBright, imgSat, imgContrast, imgIR, imgSharp, imgWDRMode, imgWBMode)))
			case strings.Contains(txt, "SetImagingSettings"):
				if strings.Contains(txt, "<tt:Brightness>68</tt:Brightness>") {
					imgBright = 68
				}
				if strings.Contains(txt, "<tt:IrCutFilter>ON</tt:IrCutFilter>") {
					imgIR = "ON"
				}
				if strings.Contains(txt, "<tt:WideDynamicRange><tt:Mode>ON</tt:Mode>") {
					imgWDRMode = "ON"
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetImagingSettingsResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetOptions"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetOptionsResponse><ImagingOptions><Brightness><Min>0</Min><Max>100</Max></Brightness><ColorSaturation><Min>0</Min><Max>100</Max></ColorSaturation><Contrast><Min>0</Min><Max>100</Max></Contrast><Sharpness><Min>0</Min><Max>255</Max></Sharpness><IrCutFilterModes>ON</IrCutFilterModes><IrCutFilterModes>OFF</IrCutFilterModes><IrCutFilterModes>AUTO</IrCutFilterModes><WideDynamicRange><Mode>OFF</Mode><Mode>ON</Mode></WideDynamicRange><WhiteBalance><Mode>AUTO</Mode><Mode>MANUAL</Mode></WhiteBalance></ImagingOptions></GetOptionsResponse></s:Body></s:Envelope>`))
			default:
				http.NotFound(w, r)
			}

		case "/onvif/PTZ":
			switch {
			case strings.Contains(txt, "ContinuousMove"):
				ptzMoved = true
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><ContinuousMoveResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "<tptz:Stop>"):
				ptzStopped = true
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><StopResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetPresets"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetPresetsResponse><Preset token="2"><Name>VIP Corner</Name><PTZPosition><PanTilt x="0.2" y="-0.1"/><Zoom x="0.5"/></PTZPosition></Preset></GetPresetsResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GotoPreset"):
				ptzPresetGoto = "2"
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GotoPresetResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "SetPreset"):
				ptzPresetSet = "4"
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetPresetResponse><PresetToken>4</PresetToken></SetPresetResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "RemovePreset"):
				ptzPresetDel = "4"
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><RemovePresetResponse/></s:Body></s:Envelope>`))
			default:
				http.NotFound(w, r)
			}

		case "/onvif/snapshot":
			authHdr := r.Header.Get("Authorization")
			wantURI := r.URL.RequestURI()
			ha1 := md5HexTest(tvtTestFixtureONVIFUser + ":" + digestRealm + ":" + tvtTestFixtureCred)
			ha2 := md5HexTest(http.MethodGet + ":" + wantURI)
			expectedResp := md5HexTest(ha1 + ":" + digestNonce + ":" + ha2)
			if !strings.Contains(authHdr, `response="`+expectedResp+`"`) {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s"`, digestRealm, digestNonce))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch r.URL.RawQuery {
			case "16_0":
				w.Header().Set("Content-Type", "image/jpeg")
				w.Write(ch16JPEG)
			case "4_0":
				w.Header().Set("Content-Type", "image/jpeg")
				w.Write(ch04JPEG)
			default:
				http.NotFound(w, r)
			}

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	cam := openTVTTestCam(t, srv, tvtTestFixtureONVIFUser, tvtTestFixtureCred)

	// Verify ONVIF-only negotiation + DeviceIdentity + real MaxFPS (25, NOT 30!).
	sn, err := cam.GetSerialNumber(ctx)
	if err != nil || sn != "NF020086R54E" || !cam.client.IsONVIFOnly() {
		t.Fatalf("ONVIF-only GetSerialNumber = (%q, %v) onvifOnly=%v", sn, err, cam.client.IsONVIFOnly())
	}
	fpsCap, err := cam.GetFPSCapability(ctx, 0, 0, 2560, 1440, "H.265")
	if err != nil || fpsCap.MaxFPS != 25 || fpsCap.Source != "capability" {
		t.Fatalf("ONVIF GetFPSCapability = (%+v, %v), want MaxFPS=25 capability", fpsCap, err)
	}

	// Verify Apply works over Plane 2 (SetVideoEncoderONVIF)!
	steps := cam.Apply(ctx, Profile{
		SetCodec:      true,
		Codec:         "H.264",
		SetResolution: true,
		Width:         1920,
		Height:        1080,
		SetFPS:        true,
		FPS:           25,
		SetGOP:        true,
		GOP:           50,
		SetBitrate:    true,
		Bitrate:       2048,
		BitrateMode:   "CBR",
	}, nil)
	for _, st := range steps {
		if !st.OK {
			t.Errorf("ONVIF Apply step %q failed: err=%s detail=%s", st.Step, st.Err, st.Detail)
		}
	}

	// Verify last-channel Ch16 ("Table 15") & Ch04 ("Table 2") Snapshot + OSD + RemoteDevices + NVRChannelsLive!
	snap16, err := cam.Snapshot(ctx, 15, 0)
	if err != nil || len(snap16) != len(ch16JPEG) {
		t.Fatalf("Snapshot Ch16 fallback failed: len=%d err=%v", len(snap16), err)
	}
	snap04, err := cam.Snapshot(ctx, 3, 0)
	if err != nil || len(snap04) != len(ch04JPEG) {
		t.Fatalf("Snapshot Ch04 fallback failed: len=%d err=%v", len(snap04), err)
	}
	rcs, err := cam.GetRemoteDevices(ctx)
	if err != nil || len(rcs) != 3 || rcs[1].Channel != 3 || rcs[1].Name != "Table 2" || rcs[2].Channel != 15 || rcs[2].Name != "Table 15" {
		t.Fatalf("ONVIF GetRemoteDevices Ch04/Ch16 unexpected: %+v err=%v", rcs, err)
	}
	ch16Name, ch16Lines, _, ch16OSDOK, err := cam.ChannelInfo(ctx, 15)
	if err != nil || !ch16OSDOK || ch16Name != "Table 15" || len(ch16Lines) != 1 {
		t.Fatalf("ONVIF ChannelInfo(15) = (%q, %v, ok=%v, err=%v)", ch16Name, ch16Lines, ch16OSDOK, err)
	}
	osd16, err := cam.GetOSDConfig(ctx, 15)
	if err != nil || osd16.ChannelName != "Table 15" || osd16.OSDType != 5 || !osd16.ShowDateTime {
		t.Fatalf("ONVIF GetOSDConfig(15) = (%+v, %v)", osd16, err)
	}
	newTitle16, newOSDType := "Table 15 VIP", 0
	osd16After, err := cam.SetOSDConfig(ctx, 15, OSDConfigUpdate{ChannelName: &newTitle16, OSDType: &newOSDType})
	if err != nil || osd16After.ChannelName != "Table 15 VIP" || osd16After.OSDType != 0 {
		t.Fatalf("ONVIF SetOSDConfig(15) = (%+v, %v)", osd16After, err)
	}

	// Verify Dual-Plane ONVIF fallbacks: Picture, Network, Time/ZoneDST, PTZ, Audio, NetAdv, Security, Telemetry, NVRChannelsLive, Users, Caps.
	col, opts, err := cam.SetPicture(ctx, 0, map[string]any{"Brightness": 68}, map[string]any{"DayNightColor": 0, "WDREnable": 1})
	if err != nil || col["Brightness"] != 68 || opts["DayNightColor"] != 0 || opts["WDREnable"] != 1 {
		t.Fatalf("ONVIF SetPicture = (col=%v opts=%v err=%v)", col, opts, err)
	}
	if pcaps, err := cam.GetPictureCaps(ctx, 0); err != nil || pcaps["sharpnessMax"] != 255 || pcaps["WDREnable"] != "true" {
		t.Fatalf("ONVIF GetPictureCaps = (%v, %v)", pcaps, err)
	}

	nc, err := cam.GetNetworkConfig(ctx)
	if err != nil || nc.Interfaces["eth0"]["IPAddress"] != "192.168.1.253" || nc.Interfaces["eth0"]["DefaultGateway"] != "192.168.1.1" {
		t.Fatalf("ONVIF GetNetworkConfig = (%+v, %v)", nc, err)
	}
	if err := cam.SetStaticIP(ctx, "eth0", false, "192.168.1.240", "255.255.255.0", "192.168.1.1", []string{"1.1.1.1"}); err != nil {
		t.Fatalf("ONVIF SetStaticIP failed: %v", err)
	}

	tc, err := cam.GetTimeConfig(ctx)
	if err != nil || !tc.NTPEnable || tc.NTPAddress != "au.pool.ntp.org" || tc.TimeZone != 10 {
		t.Fatalf("ONVIF GetTimeConfig = (%+v, %v)", tc, err)
	}
	zd, err := cam.GetZoneAndDST(ctx)
	if err != nil || zd.TimezoneIndex != 10 || !zd.DSTEnabled || zd.BeginPoint == nil || zd.BeginPoint.Month != 9 || zd.EndPoint == nil || zd.EndPoint.Month != 3 {
		t.Fatalf("ONVIF GetZoneAndDST POSIX TZ+DST = (%+v, %v)", zd, err)
	}
	tz7, dstOff := 7, false
	zd2, err := cam.SetZoneAndDST(ctx, ZoneAndDSTUpdate{TimezoneIndex: &tz7, DSTEnabled: &dstOff})
	if err != nil || zd2.TimezoneIndex != 7 || zd2.DSTEnabled {
		t.Fatalf("ONVIF SetZoneAndDST = (%+v, %v)", zd2, err)
	}

	if err := cam.PTZMove(ctx, 0, "Left", 4, true); err != nil || !ptzMoved {
		t.Fatalf("ONVIF PTZMove(Left) failed: %v", err)
	}
	if err := cam.PTZMove(ctx, 0, "Left", 4, false); err != nil || !ptzStopped {
		t.Fatalf("ONVIF PTZMove(Stop) failed: %v", err)
	}
	if err := cam.PTZMove(ctx, 0, "GotoPreset:2", 0, true); err != nil || ptzPresetGoto != "2" {
		t.Fatalf("ONVIF GotoPreset failed: %v", err)
	}
	if err := cam.PTZMove(ctx, 0, "SetPreset:4", 0, true); err != nil || ptzPresetSet != "4" {
		t.Fatalf("ONVIF SetPreset failed: %v", err)
	}
	if err := cam.PTZMove(ctx, 0, "ClearPreset:4", 0, true); err != nil || ptzPresetDel != "4" {
		t.Fatalf("ONVIF RemovePreset failed: %v", err)
	}
	if presets, err := cam.GetPTZPresets(ctx, 0); err != nil || len(presets) != 1 || presets[0].Name != "VIP Corner" {
		t.Fatalf("ONVIF GetPTZPresets = (%+v, %v)", presets, err)
	}

	aud, err := cam.GetHikAudio(ctx, 0)
	if err != nil || aud.MainAudioCodec != "G.711U" {
		t.Fatalf("ONVIF GetHikAudio = (%+v, %v)", aud, err)
	}
	pcma := "G.711A"
	aud2, err := cam.SetHikAudio(ctx, 0, HikAudioUpdate{MainAudioCodec: &pcma})
	if err != nil || aud2.MainAudioCodec != "G.711A" {
		t.Fatalf("ONVIF SetHikAudio = (%+v, %v)", aud2, err)
	}
	volOnly := 50
	if _, err := cam.SetHikAudio(ctx, 0, HikAudioUpdate{MicVolume: &volOnly}); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("ONVIF SetHikAudio(MicVolume) err = %v, want ErrAuthorityDenied", err)
	}

	na, err := cam.GetNetworkAdvanced(ctx)
	if err != nil || !na.AuthorityLimited || na.HTTPPort != 80 || na.RTSPPort != 554 {
		t.Fatalf("ONVIF GetNetworkAdvanced = (%+v, %v)", na, err)
	}
	newHTTP8081, newMTU1450 := 8081, 1450
	na2, rb, err := cam.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{HTTPPort: &newHTTP8081, MTU: &newMTU1450})
	if err != nil || !rb || na2.HTTPPort != 8081 || na2.MTU != 1450 {
		t.Fatalf("ONVIF SetNetworkAdvanced = (%+v, rb=%v, %v)", na2, rb, err)
	}
	upnpOn := true
	if _, _, err := cam.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{UPnPEnabled: &upnpOn}); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("ONVIF SetNetworkAdvanced(UPnP) err = %v, want ErrAuthorityDenied", err)
	}

	sec, err := cam.GetSecurityConfig(ctx)
	if err != nil || !sec.AuthorityLimited || sec.DeviceName != "Secuvision-ONVIF" || sec.ONVIFEnabled == nil || !*sec.ONVIFEnabled {
		t.Fatalf("ONVIF GetSecurityConfig = (%+v, %v)", sec, err)
	}
	if _, err := cam.SetSecurityConfig(ctx, SecurityConfigUpdate{LoginLockEnabled: &upnpOn}); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("ONVIF SetSecurityConfig err = %v, want ErrAuthorityDenied", err)
	}

	tel, err := cam.GetSystemTelemetry(ctx)
	if err != nil || !tel.AuthorityLimited || tel.CPUUsagePercent != 0 || tel.MemoryTotalMB != 0 || tel.UptimeSeconds != 0 || tel.DeviceType != "NVR-0816B2-16P" {
		t.Fatalf("ONVIF GetSystemTelemetry = (%+v, %v)", tel, err)
	}

	live, err := cam.GetNVRChannelsLive(ctx)
	if err != nil || len(live.Channels) != 3 || live.Channels[2].Name != "Table 15 VIP" {
		t.Fatalf("ONVIF GetNVRChannelsLive = (%+v, %v)", live, err)
	}

	us, err := cam.GetUsersAndSessions(ctx)
	if err != nil || !us.AuthorityLimited || len(us.Users) != 2 {
		t.Fatalf("ONVIF GetUsersAndSessions = (%+v, %v)", us, err)
	}
	if err := cam.ManageUser(ctx, ManageUserRequest{Action: "create", Name: "viewer1", Password: tvtTestFixtureNewCred, Group: "User"}); err != nil {
		t.Fatalf("ONVIF ManageUser(create) failed: %v", err)
	}
	if err := cam.ManageUser(ctx, ManageUserRequest{Action: "delete", Name: "viewer1"}); err != nil {
		t.Fatalf("ONVIF ManageUser(delete) failed: %v", err)
	}
	if err := cam.KickSession(ctx, 1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ONVIF KickSession err = %v, want ErrUnsupported", err)
	}

	exPTZ, err := cam.GetImouPTZExtras(ctx, 0)
	if err != nil || exPTZ.SupportedSmartTrack || exPTZ.SupportedLensMask {
		t.Fatalf("ONVIF GetImouPTZExtras = (%+v, %v)", exPTZ, err)
	}
	stOn := true
	if _, err := cam.SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{SmartTrack: &stOn}); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("ONVIF SetImouPTZExtras err = %v, want ErrAuthorityDenied", err)
	}

	caps, err := cam.GetDeviceCapabilities(ctx)
	if err != nil || caps.Vendor != "tvt" || caps.MaxPresets != 255 || caps.MaxPTZSpeed != 8 ||
		caps.SupportsSMART || caps.SupportsAuditLogs || caps.SupportsRecordSchedule || !caps.PTZSupported || !caps.SupportsUsersSessions {
		t.Fatalf("ONVIF GetDeviceCapabilities unexpected: %+v err=%v", caps, err)
	}

	// Verify ALL XML-only ops return honest ErrAuthorityDenied (HTTP 403) in ONVIF-only mode!
	deniedChecks := []struct {
		name string
		err  error
	}{
		{"ChangePassword", cam.ChangePassword(ctx, tvtTestFixtureONVIFUser, tvtTestFixtureNewCred)},
		{"GetStorageInfo", func() error { _, e := cam.GetStorageInfo(ctx); return e }()},
		{"FormatStorage", cam.FormatStorage(ctx, "disk-1")},
		{"GetAutoReboot", func() error { _, e := cam.GetAutoReboot(ctx); return e }()},
		{"SetAutoReboot", cam.SetAutoReboot(ctx, dahua.AutoReboot{Enable: true, Day: 0, Hour: 3, Minute: 0})},
		{"GetRecordSchedule", func() error { _, e := cam.GetRecordSchedule(ctx, 0); return e }()},
		{"SetRecordSchedule", func() error { _, e := cam.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{}); return e }()},
		{"SetStorageProperty", cam.SetStorageProperty(ctx, 0, 0, nil)},
		{"SetStorageWorkMode", cam.SetStorageWorkMode(ctx, "SATA-1", "ReadOnly")},
		{"GetPrivacyMask", func() error { _, e := cam.GetPrivacyMask(ctx, 0); return e }()},
		{"SetPrivacyMask", func() error { _, e := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{}); return e }()},
		{"GetMotionConfig", func() error { _, e := cam.GetMotionConfig(ctx, 0); return e }()},
		{"SetMotionConfig", func() error { _, e := cam.SetMotionConfig(ctx, 0, MotionConfigUpdate{}); return e }()},
		{"GetExceptions", func() error { _, e := cam.GetExceptions(ctx); return e }()},
		{"SetExceptions", func() error { _, e := cam.SetExceptions(ctx, ExceptionsUpdate{}); return e }()},
		{"GetEzvizCloud", func() error { _, e := cam.GetEzvizCloud(ctx); return e }()},
		{"SetEzvizCloud", func() error { _, e := cam.SetEzvizCloud(ctx, EzvizCloudUpdate{}); return e }()},
		{"GetHDDHealth", func() error { _, e := cam.GetHDDHealth(ctx); return e }()},
		{"GetSMD", func() error { _, e := cam.GetSMD(ctx, 0); return e }()},
		{"SetSMD", func() error { _, e := cam.SetSMD(ctx, 0, SMDConfigUpdate{}); return e }()},
		{"GetDeterrence", func() error { _, e := cam.GetDeterrence(ctx, 0); return e }()},
		{"TriggerDeterrence", func() error { _, e := cam.TriggerDeterrence(ctx, 0, "white_light", true); return e }()},
		{"DiscoverNVRCameras", func() error { _, e := cam.DiscoverNVRCameras(ctx, "", "", 5); return e }()},
		{"ManageNVRChannel(add)", cam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "add", Channel: 1, IP: "10.1.1.5"})},
		{"ManageNVRChannel(delete)", cam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "delete", Channel: 1})},
		{"QueryDeviceLogs", func() error { _, e := cam.QueryDeviceLogs(ctx, time.Now().Add(-time.Hour), time.Now(), 10); return e }()},
		{"ExportConfigBackup", func() error { _, e := cam.ExportConfigBackup(ctx); return e }()},
		{"RestoreConfigSafe", func() error { _, e := cam.RestoreConfigSafe(ctx, nil); return e }()},
	}
	for _, dc := range deniedChecks {
		if !errors.Is(dc.err, ErrAuthorityDenied) {
			t.Errorf("ONVIF-only %s err = %v, want ErrAuthorityDenied", dc.name, dc.err)
		}
	}
}

// ============================================================================
// SMD Tripwire/Perimeter Fallback + Sentinel Error Mapping + Race Stress
// ============================================================================

func TestTVTSMDTripwireFallbackAndErrorMapping(t *testing.T) {
	// Verify wrapTVTErr maps all three sentinel classes consistently.
	if !errors.Is(wrapTVTErr("op", tvt.ErrAuthorityDenied), ErrAuthorityDenied) {
		t.Fatal("expected tvt.ErrAuthorityDenied -> camera.ErrAuthorityDenied")
	}
	if !errors.Is(wrapTVTErr("op", tvt.ErrInvalidParam), ErrInvalidParam) {
		t.Fatal("expected tvt.ErrInvalidParam -> camera.ErrInvalidParam")
	}
	if !errors.Is(wrapTVTErr("op", tvt.ErrUnsupported), ErrUnsupported) {
		t.Fatal("expected tvt.ErrUnsupported -> camera.ErrUnsupported")
	}

	var (
		mu       sync.Mutex
		twPerson = true
		twCar    = false
		twMotor  = true
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/reqLogin":
			writeTVTNVMSOK(w, `<content><nonce>n</nonce><sessionId>{S}</sessionId><token>t</token></content>`)
		case "/doLogin":
			writeTVTNVMSOK(w, `<content><securityVer>1</securityVer></content>`)
		case "/doLogout":
			writeTVTNVMSOK(w, "")
		case "/queryDevList":
			writeTVTNVMSOK(w, `<content><item id="1"><name>Ch1</name><chlIndex>1</chlIndex></item></content>`)
		case "/queryMotion":
			// Motion WITHOUT objectFilter -> adapter should fall back to Tripwire!
			writeTVTNVMSOK(w, `<content><param><switch>true</switch><sensitivity min="1" max="8">5</sensitivity></param></content>`)
		case "/queryTripwire":
			writeTVTNVMSOK(w, fmt.Sprintf(`<content><param><switch>true</switch><objectFilter><person><switch>%t</switch></person><car><switch>%t</switch></car><motor><switch>%t</switch></motor></objectFilter></param></content>`,
				twPerson, twCar, twMotor))
		case "/editTripwire":
			twPerson = strings.Contains(txt, "<person><switch>true</switch></person>")
			twCar = strings.Contains(txt, "<car><switch>true</switch></car>")
			twMotor = strings.Contains(txt, "<motor><switch>true</switch></motor>")
			writeTVTNVMSOK(w, "")
		case "/queryBasicCfg":
			writeTVTNVMSOK(w, `<content><productModel>TD-3316B2</productModel><sn>SN-RACE</sn><videoType>PAL</videoType></content>`)
		default:
			writeTVTNVMSFail(w, "536870953")
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	cam := openTVTTestCam(t, srv, tvtTestFixtureAdminUser, tvtTestFixtureCred)

	smd, err := cam.GetSMD(ctx, 0)
	if err != nil || !smd.Supported || smd.TableName != "Tripwire" || !smd.Human || !smd.Vehicle {
		t.Fatalf("Tripwire SMD fallback = (%+v, %v)", smd, err)
	}
	vehOff := false
	smd2, err := cam.SetSMD(ctx, 0, SMDConfigUpdate{Vehicle: &vehOff})
	if err != nil || smd2.Vehicle || !smd2.Human {
		t.Fatalf("Tripwire SetSMD = (%+v, %v)", smd2, err)
	}
	// Verify XML 536870953 maps to ErrAuthorityDenied on an XML-authed session.
	if _, err := cam.GetExceptions(ctx); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("536870953 GetExceptions err = %v, want ErrAuthorityDenied", err)
	}

	// Concurrent -race stress test across adapter methods.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = cam.GetSerialNumber(ctx)
			_, _ = cam.GetSMD(ctx, 0)
			_, _ = cam.GetSystemTelemetry(ctx)
			_, _ = cam.GetImouPTZExtras(ctx, 0)
		}()
	}
	wg.Wait()
}

func TestTVTLinkedNVRIPCIgnoresNVRChannel(t *testing.T) {
	linked := &tvtCamera{device: config.Device{NVRID: "192.168.1.138:80", NVRChannel: 4}}
	if got := linked.resolveChannel(0); got != 0 {
		t.Fatalf("linked IPC resolveChannel(0) = %d, want 0", got)
	}
	direct := &tvtCamera{device: config.Device{NVRChannel: 4}}
	if got := direct.resolveChannel(0); got != 3 {
		t.Fatalf("direct NVR sub-channel resolveChannel(0) = %d, want 3", got)
	}
}

func TestTVTPrivacyMask_Scale10000_640x480_ColorPreserve_Toggle_And_ONVIFPlane2(t *testing.T) {
	ctx := context.Background()

	// --- Subtest 1: XML 0..10000 canvas, edge rounding, color preservation, toggle & shrink ---
	t.Run("XML_10000_ColorPreserve_Toggle_Shrink", func(t *testing.T) {
		var (
			mu    sync.Mutex
			zones = []tvt.PrivacyMaskZoneXML{
				{Index: 1, Switch: true, X: 9995, Y: 9995, Width: 5, Height: 5, Color: "gray"},
				{Index: 2, Switch: true, X: 1000, Y: 2000, Width: 3000, Height: 2500, Color: "white"},
				{Index: 3, Switch: false, Color: "black"},
				{Index: 4, Switch: false, Color: "black"},
			}
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			defer mu.Unlock()
			switch r.URL.Path {
			case "/reqLogin":
				writeTVTNVMSOK(w, `<content><nonce>n10k</nonce><sessionId>{SID-10K}</sessionId><token>t10k</token></content>`)
			case "/doLogin":
				writeTVTNVMSOK(w, `<content><securityVer>1</securityVer></content>`)
			case "/queryDevList":
				writeTVTNVMSOK(w, `<content><item id="{GUID-10K}"><chlIndex>1</chlIndex><name>Cam1</name></item></content>`)
			case "/queryPrivacyMask":
				var b strings.Builder
				b.WriteString(`<content><chl id="{GUID-10K}"><privacyMask type="list" count="4" maxCount="4"><itemType><rectangle><X max="10000"/><Y max="10000"/><width max="10000"/><height max="10000"/></rectangle></itemType>`)
				for _, z := range zones {
					fmt.Fprintf(&b, `<item id="%d"><switch>%t</switch><rectangle><X>%d</X><Y>%d</Y><width>%d</width><height>%d</height></rectangle><color>%s</color></item>`,
						z.Index, z.Switch, z.X, z.Y, z.Width, z.Height, z.Color)
				}
				b.WriteString(`</privacyMask></chl></content>`)
				writeTVTNVMSOK(w, b.String())
			case "/editPrivacyMask":
				var env struct {
					Content struct {
						Chl struct {
							PM struct {
								Items []struct {
									ID        int    `xml:"id,attr"`
									Switch    string `xml:"switch"`
									Color     string `xml:"color"`
									Rectangle struct {
										X      int `xml:"X"`
										Y      int `xml:"Y"`
										Width  int `xml:"width"`
										Height int `xml:"height"`
									} `xml:"rectangle"`
								} `xml:"item"`
							} `xml:"privacyMask"`
						} `xml:"chl"`
					} `xml:"content"`
				}
				_ = xml.Unmarshal(raw, &env)
				zones = nil
				for _, it := range env.Content.Chl.PM.Items {
					zones = append(zones, tvt.PrivacyMaskZoneXML{
						Index:  it.ID,
						Switch: it.Switch == "true",
						X:      it.Rectangle.X,
						Y:      it.Rectangle.Y,
						Width:  it.Rectangle.Width,
						Height: it.Rectangle.Height,
						Color:  it.Color,
					})
				}
				writeTVTNVMSOK(w, `<content/>`)
			case "/doLogout":
				writeTVTNVMSOK(w, `<content/>`)
			default:
				writeTVTNVMSOK(w, `<content/>`)
			}
		}))
		defer srv.Close()

		cam := openTVTTestCam(t, srv, tvtTestFixtureAdminUser, tvtTestFixtureCred)
		pm, err := cam.GetPrivacyMask(ctx, 0)
		if err != nil || !pm.Enabled || len(pm.Zones) != 2 {
			t.Fatalf("GetPrivacyMask(10000) = (%+v, %v)", pm, err)
		}
		// Edge box 9995+5=10000 must NEVER overflow 704x576!
		if pm.Zones[0].X+pm.Zones[0].W > 704 || pm.Zones[0].Y+pm.Zones[0].H > 576 || pm.Zones[0].W < 1 || pm.Zones[0].H < 1 {
			t.Fatalf("edge box overflowed 704x576: %+v", pm.Zones[0])
		}

		// Disable toggle without Zones must preserve both zones on read-back!
		enFalse := false
		pmOff, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &enFalse})
		if err != nil || pmOff.Enabled || len(pmOff.Zones) != 2 {
			t.Fatalf("disable toggle lost zones: (%+v, %v)", pmOff, err)
		}

		// Save 1 canonical 704x576 zone + enable: scales to 0..10000, preserves "gray", pads 4 slots!
		enTrue := true
		one := []PrivacyMaskZone{{X: 176, Y: 144, W: 352, H: 288}}
		pmOne, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &enTrue, Zones: &one})
		if err != nil || !pmOne.Enabled || len(pmOne.Zones) != 1 || pmOne.Zones[0] != one[0] {
			t.Fatalf("SetPrivacyMask(704->10000->704) = (%+v, %v)", pmOne, err)
		}
		mu.Lock()
		if len(zones) != 4 || zones[0].X != 2500 || zones[0].Y != 2500 || zones[0].Width != 5000 || zones[0].Height != 5000 || zones[0].Color != "gray" || zones[1].Switch || zones[1].Width != 0 {
			mu.Unlock()
			t.Fatalf("unexpected wire XML zones: %+v", zones)
		}
		mu.Unlock()

		// Native 0..10000 input passes through cleanly and reads back scaled to 704x576.
		nat := []PrivacyMaskZone{{X: 2500, Y: 2500, W: 5000, H: 5000}}
		pmNat, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &enTrue, Zones: &nat})
		if err != nil || len(pmNat.Zones) != 1 || pmNat.Zones[0] != (PrivacyMaskZone{X: 176, Y: 144, W: 352, H: 288}) {
			t.Fatalf("SetPrivacyMask(native 10000) = (%+v, %v)", pmNat, err)
		}
		bad := []PrivacyMaskZone{{X: 9000, Y: 0, W: 2000, H: 1000}}
		if _, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &bad}); !errors.Is(err, ErrInvalidParam) {
			t.Fatalf("expected ErrInvalidParam on >10000 zone, got %v", err)
		}
	})

	// --- Subtest 2: Plane 2 ONVIF Media2 fallback when TVT device advertises Mask="true" ---
	t.Run("ONVIF_Plane2_MaskTrue_YAxis", func(t *testing.T) {
		type wireMask struct {
			tok, cfg, typ string
			en            bool
			pts           []tvt.ONVIFMaskPoint
		}
		var (
			mu    sync.Mutex
			masks []wireMask
			seq   = 1
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			txt := string(raw)
			mu.Lock()
			defer mu.Unlock()
			switch r.URL.Path {
			case "/reqLogin":
				writeTVTNVMSOK(w, `<content><nonce>n-onvif</nonce><sessionId>{SID-O}</sessionId><token>to</token></content>`)
			case "/doLogin":
				writeTVTNVMSFail(w, "536870953") // force Plane 2 ONVIF-only!
			case "/onvif/device_service":
				switch {
				case strings.Contains(txt, "GetServices"):
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetServicesResponse>` +
						`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.1.253/onvif/Media2</tds:XAddr><tds:Capabilities><tr2:Capabilities Mask="true" MaxMasks="4"/></tds:Capabilities></tds:Service>` +
						`</tds:GetServicesResponse></s:Body></s:Envelope>`))
				case strings.Contains(txt, "GetDeviceInformation"):
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetDeviceInformationResponse><tds:Manufacturer>TVT</tds:Manufacturer><tds:Model>TD-9442S4</tds:Model><tds:SerialNumber>SN-TVT-PM</tds:SerialNumber></tds:GetDeviceInformationResponse></s:Body></s:Envelope>`))
				default:
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body/></s:Envelope>`))
				}
			case "/onvif/Media2":
				switch {
				case strings.Contains(txt, "GetOSDs"):
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:GetOSDsResponse><tr2:OSDs token="osd1"><tt:VideoSourceConfigurationToken>vsc_1</tt:VideoSourceConfigurationToken><tt:TextString><tt:Type>Plain</tt:Type><tt:PlainText>Cam1</tt:PlainText></tt:TextString></tr2:OSDs></tr2:GetOSDsResponse></s:Body></s:Envelope>`))
				case strings.Contains(txt, "GetMasks"):
					var b strings.Builder
					b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:GetMasksResponse>`)
					for _, m := range masks {
						fmt.Fprintf(&b, `<tr2:Masks token="%s"><tr2:ConfigurationToken>%s</tr2:ConfigurationToken><tr2:Polygon>`, m.tok, m.cfg)
						for _, p := range m.pts {
							fmt.Fprintf(&b, `<tt:Point x="%v" y="%v"/>`, p.X, p.Y)
						}
						fmt.Fprintf(&b, `</tr2:Polygon><tr2:Type>%s</tr2:Type><tr2:Enabled>%t</tr2:Enabled></tr2:Masks>`, m.typ, m.en)
					}
					b.WriteString(`</tr2:GetMasksResponse></s:Body></s:Envelope>`)
					w.Write([]byte(b.String()))
				case strings.Contains(txt, "CreateMask"):
					var env struct {
						Body struct {
							Create struct {
								Mask struct {
									Cfg     string `xml:"ConfigurationToken"`
									Type    string `xml:"Type"`
									Enabled bool   `xml:"Enabled"`
									Poly    struct {
										Pts []struct {
											X float64 `xml:"x,attr"`
											Y float64 `xml:"y,attr"`
										} `xml:"Point"`
									} `xml:"Polygon"`
								} `xml:"Mask"`
							} `xml:"CreateMask"`
						} `xml:"Body"`
					}
					_ = xml.Unmarshal(raw, &env)
					m := env.Body.Create.Mask
					pts := make([]tvt.ONVIFMaskPoint, 0, len(m.Poly.Pts))
					for _, p := range m.Poly.Pts {
						pts = append(pts, tvt.ONVIFMaskPoint{X: p.X, Y: p.Y})
					}
					tok := fmt.Sprintf("tm%d", seq)
					seq++
					masks = append(masks, wireMask{tok: tok, cfg: m.Cfg, typ: m.Type, en: m.Enabled, pts: pts})
					fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:CreateMaskResponse><tr2:Token>%s</tr2:Token></tr2:CreateMaskResponse></s:Body></s:Envelope>`, tok)
				case strings.Contains(txt, "DeleteMask"):
					masks = nil
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:DeleteMaskResponse/></s:Body></s:Envelope>`))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		cam := openTVTTestCam(t, srv, tvtTestFixtureONVIFUser, tvtTestFixtureCred)
		caps, err := cam.GetDeviceCapabilities(ctx)
		if err != nil || !caps.HasPrivacyMask {
			t.Fatalf("Plane 2 Mask=true capabilities = (%+v, %v), want HasPrivacyMask=true", caps, err)
		}
		enTrue := true
		topLeft := []PrivacyMaskZone{{X: 0, Y: 0, W: 176, H: 144}}
		pm, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &enTrue, Zones: &topLeft})
		if err != nil || !pm.Enabled || len(pm.Zones) != 1 || pm.Zones[0] != topLeft[0] {
			t.Fatalf("TVT Plane 2 SetPrivacyMask = (%+v, %v)", pm, err)
		}
		mu.Lock()
		if len(masks) != 1 || math.Abs(masks[0].pts[0].Y-1.0) > 0.002 || math.Abs(masks[0].pts[2].Y-0.5) > 0.002 {
			mu.Unlock()
			t.Fatalf("TVT Plane 2 ONVIF Y-axis wrong (must be +1.0 top -> +0.5): %+v", masks)
		}
		mu.Unlock()
		empty := []PrivacyMaskZone{}
		enFalse := false
		pmClear, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &enFalse, Zones: &empty})
		if err != nil || pmClear.Enabled || len(pmClear.Zones) != 0 {
			t.Fatalf("TVT Plane 2 clear = (%+v, %v)", pmClear, err)
		}
	})
}
