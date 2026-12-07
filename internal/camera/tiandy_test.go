package camera

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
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
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
)

const (
	tiandyTestUser        = "admin"
	tiandyTestFixtureCred = "tiandy-cam-adapter-fixture-cred"
	tiandyTestNewCred     = "tiandy-cam-adapter-new-cred"
)

func setDeviceTestCred(d *config.Device, cred string) { d.Password = cred }
func setManageUserTestCred(r *ManageUserRequest, cred string) {
	r.Password = cred
}
func setNVRChannelTestCred(r *NVRChannelManageRequest, cred string) {
	r.Password = cred
}

func tiandyMD5(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func tiandySessionDigest(user, cred, key string, iters int) string {
	up := func(sum [32]byte) string { return strings.ToUpper(hex.EncodeToString(sum[:])) }
	a := up(sha256.Sum256([]byte(user + cred)))
	for i := 0; i < iters; i++ {
		a = up(sha256.Sum256([]byte(a + key)))
	}
	return a
}

// tiandyMockDevice simulates either a live 2024 TC-C130N Digest IPC (:80,
// diskless, wired, non-AI) or a multi-channel TC-R3440 Session NVR (:8081,
// HDDs+SMART, InputProxy PoE channels, AI SMD, .box export, ISAPI search).
type tiandyMockDevice struct {
	mu          sync.Mutex
	isNVR       bool
	sessionMode bool
	validSess   string

	// Mutable device state for read-after-write verification.
	codec            string
	width, height    int
	fps, gop         int
	bitrate          int
	bitrateMode      string
	smartCodec       bool
	mainAudioEn      bool
	channelName      string
	osdLines         []string
	osdEnabled       []bool
	logoEnabled      bool
	brightness       int
	contrast         int
	saturation       int
	hue              int
	sharpness        int
	wdrMode          string
	wdrLevel         int
	blcEn, hlcEn     bool
	wbStyle          string
	nrMode           string
	nrLevel          int
	smartIRMode      string
	defogEn          bool
	irMode           string
	whiteLightOn     bool
	videoTurn        int
	ipAddr           string
	subnetMask       string
	gateway          string
	dns1             string
	mtu              int
	dhcp             bool
	autoRebootFreq   string
	autoRebootH      int
	autoRebootM      int
	timeMode         string
	localTime        string
	timeZone         string
	ntpServer        string
	ntpInterval      int
	privEnabled      bool
	privZones        string
	motionEnabled    bool
	motionSens       int
	motionGrid       string
	motionTriggers   string
	motionSched24x7  bool
	excTriggers      map[string]string
	p2pEnabled       bool
	onvifEnabled     bool
	cgiEnabled       bool
	httpPort         int
	rtspPort         int
	upnpEnabled      bool
	httpAuth         string
	rtspAuth         string
	ipFilterEnabled  bool
	telnetEnabled    bool
	twaSpeakerVol    int
	twaNoiseReduce   int
	twaCodec         string
	recEnabled       bool
	recAction        string
	recOverwrite     bool
	quotaPic         int
	quotaRec         int
	diskWorkMode     string
	smdEnabled       bool
	smdSens          int
	smdHuman         bool
	smdVehicle       bool
	users            []string
	nvrChannels      map[int]string
	ptzLastPan       int
	ptzLastTilt      int
	ptzLastPreset    int
	lastRestoreBody  string
	rebootCount      int
	formattedDisks   []string
	playAudioActions []int
}

func newTiandyMockDevice(isNVR, sessionMode bool) *tiandyMockDevice {
	m := &tiandyMockDevice{
		isNVR:           isNVR,
		sessionMode:     sessionMode,
		validSess:       "sess-mock-tiandy-999",
		codec:           "H.265",
		width:           2304,
		height:          1296,
		fps:             25,
		gop:             50,
		bitrate:         2048,
		bitrateMode:     "CBR",
		smartCodec:      true,
		mainAudioEn:     true,
		channelName:     "BidaTable01",
		osdLines:        []string{"Mỹ Đình 01", "Line 2"},
		osdEnabled:      []bool{true, false},
		logoEnabled:     true,
		brightness:      52,
		contrast:        50,
		saturation:      48,
		hue:             50,
		sharpness:       55,
		wdrMode:         "open",
		wdrLevel:        60,
		wbStyle:         "auto",
		nrMode:          "general",
		nrLevel:         50,
		smartIRMode:     "open",
		defogEn:         false,
		irMode:          "inside",
		whiteLightOn:    false,
		videoTurn:       4,
		ipAddr:          "10.1.1.219",
		subnetMask:      "255.255.255.0",
		gateway:         "10.1.1.1",
		dns1:            "8.8.8.8",
		mtu:             1500,
		autoRebootFreq:  "everyday",
		autoRebootH:     3,
		autoRebootM:     15,
		timeMode:        "NTP",
		localTime:       "2026-12-07T15:30:00",
		timeZone:        "CST+7:00:00",
		ntpServer:       "pool.ntp.org",
		ntpInterval:     60,
		privEnabled:     true,
		privZones:       `<PrivacyMaskRegion><id>0</id><RegionCoordinatesList><RegionCoordinates><positionX>142</positionX><positionY>347</positionY></RegionCoordinates><RegionCoordinates><positionX>1563</positionX><positionY>2083</positionY></RegionCoordinates></RegionCoordinatesList></PrivacyMaskRegion>`,
		motionEnabled:   true,
		motionSens:      60,
		motionGrid:      strings.Repeat("fffffc", 18),
		motionTriggers:  `<EventTriggerNotification><id>1</id><notificationMethod>record</notificationMethod></EventTriggerNotification><EventTriggerNotification><id>2</id><notificationMethod>upload</notificationMethod></EventTriggerNotification>`,
		motionSched24x7: true,
		excTriggers: map[string]string{
			"diskfull":   `<EventTriggerNotification><id>1</id><notificationMethod>email</notificationMethod></EventTriggerNotification>`,
			"diskerror":  `<EventTriggerNotification><id>1</id><notificationMethod>beep</notificationMethod></EventTriggerNotification>`,
			"nicbroken":  `<EventTriggerNotification><id>1</id><notificationMethod>upload</notificationMethod></EventTriggerNotification>`,
			"ipconflict": `<EventTriggerNotification><id>1</id><notificationMethod>monitor</notificationMethod></EventTriggerNotification>`,
			"illaccess":  `<EventTriggerNotification><id>1</id><notificationMethod>email</notificationMethod></EventTriggerNotification>`,
		},
		p2pEnabled:      true,
		onvifEnabled:    true,
		cgiEnabled:      true,
		httpPort:        80,
		rtspPort:        554,
		upnpEnabled:     true,
		httpAuth:        "digest",
		rtspAuth:        "digest",
		ipFilterEnabled: false,
		telnetEnabled:   false,
		twaSpeakerVol:   75,
		twaNoiseReduce:  1,
		twaCodec:        "G.711A",
		recEnabled:      true,
		recAction:       "CMR",
		recOverwrite:    true,
		quotaPic:        20,
		quotaRec:        80,
		diskWorkMode:    "RW",
		smdEnabled:      true,
		smdSens:         50,
		smdHuman:        true,
		smdVehicle:      false,
		users:           []string{"Admin", "viewer1"},
		nvrChannels: map[int]string{
			1: "10.1.1.219",
			2: "10.1.1.220",
		},
	}
	return m
}

func (m *tiandyMockDevice) serveHTTP(w http.ResponseWriter, r *http.Request) {
	// Auth handshake routes.
	if strings.HasPrefix(r.URL.Path, "/CGI/Security/SessionCheck") {
		if m.sessionMode {
			_, _ = io.WriteString(w, `<SessionCheck><session>tmp-s1</session><key>K123</key><iterations>4</iterations></SessionCheck>`)
			return
		}
		w.Header().Set("WWW-Authenticate", `Digest qop="auth", realm="CGI", nonce="mock-nonce-1"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/CGI/Security/Logon") {
		b, _ := io.ReadAll(r.Body)
		want := tiandySessionDigest(tiandyTestUser, tiandyTestFixtureCred, "K123", 4)
		if !strings.Contains(string(b), want) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprintf(w, `<UserLogon><statusString>OK</statusString><session>%s</session></UserLogon>`, m.validSess)
		return
	}

	// ONVIF routes (Digest realm="gSOAP Web Service").
	if strings.HasPrefix(r.URL.Path, "/onvif/") {
		if r.Header.Get("Authorization") == "" && strings.HasPrefix(r.URL.Path, "/onvif/getsnapshot") {
			w.Header().Set("WWW-Authenticate", `Digest qop="auth", realm="gSOAP Web Service", nonce="onvif-n1"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		m.handleONVIF(w, r)
		return
	}

	// Check session or Digest auth.
	if m.sessionMode {
		if r.Header.Get("HttpSession") != m.validSess {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	} else {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			w.Header().Set("WWW-Authenticate", `Digest qop="auth", realm="CGI", nonce="mock-nonce-1"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	bodyBytes, _ := io.ReadAll(r.Body)
	bodyStr := string(bodyBytes)

	switch {
	case r.URL.Path == "/CGI/System/deviceInfo":
		model := "TC-C130N SPEC:AK/I3/E/Y/2.8mm"
		sn := "489494C4524A00652"
		if m.isNVR {
			model = "TC-R3440"
			sn = "TCR3440SN999"
		}
		_, _ = fmt.Fprintf(w, `<DeviceInfo><deviceName>%s</deviceName><model>%s</model><serialNumber>%s</serialNumber><firmwareVersion>NVSS_V26.2.01.20240604_SP1</firmwareVersion><hardwareVersion>HW_V3</hardwareVersion><CPU>43</CPU><Memory>54</Memory><FLASH>88</FLASH><systemUpTime>86400</systemUpTime></DeviceInfo>`,
			m.channelName, model, sn)

	case r.URL.Path == "/ISAPI/System/basic/capabilities":
		dig := 0
		if m.isNVR {
			dig = 16
		}
		_, _ = fmt.Fprintf(w, `<BasicCapabilities><videoInputChannelNum>1</videoInputChannelNum><digitalChannelNum>%d</digitalChannelNum><streamNum>3</streamNum></BasicCapabilities>`, dig)

	case r.URL.Path == "/CGI/Device/AllCapabilities/AllCapabilities":
		// Include UTF-8 BOM to test BOM stripping end-to-end.
		_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
		_, _ = fmt.Fprintf(w, `<AllCapabilities><oNetWork><bWireless>false</bWireless></oNetWork><oDigital><bDigital>%t</bDigital></oDigital><oVCA><bNoIntelliTrace>true</bNoIntelliTrace></oVCA><bWhiteLightSet>true</bWhiteLightSet><bNoLoudSpeaker>false</bNoLoudSpeaker><bNoPtz>%t</bNoPtz></AllCapabilities>`,
			m.isNVR, !m.isNVR)

	case strings.HasPrefix(r.URL.Path, "/CGI/Streaming/channels/"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<StreamingChannel><id>1</id><channelName>%s</channelName><enabled>true</enabled><Video><videoCodecType opt="H.264,H.265">%s</videoCodecType><videoResolutionWidth>%d</videoResolutionWidth><videoResolutionHeight>%d</videoResolutionHeight><videoQualityControlType opt="CBR,VBR">%s</videoQualityControlType><constantBitRate max="16384">%d</constantBitRate><vbrUpperCap max="16384">%d</vbrUpperCap><maxFrameRate opt="25,20,15,10,5">%d</maxFrameRate><GovLength>%d</GovLength><SPlus265>%t</SPlus265></Video><Audio><enabled>%t</enabled><audioCompressionType>G.711A</audioCompressionType></Audio></StreamingChannel>`,
				m.channelName, m.codec, m.width, m.height, m.bitrateMode, m.bitrate, m.bitrate, m.fps, m.gop, m.smartCodec, m.mainAudioEn)
			return
		}
		if v := extractTag(bodyStr, "videoCodecType"); v != "" {
			m.codec = v
		}
		if v := extractTag(bodyStr, "videoResolutionWidth"); v != "" {
			m.width, _ = strconv.Atoi(v)
		}
		if v := extractTag(bodyStr, "videoResolutionHeight"); v != "" {
			m.height, _ = strconv.Atoi(v)
		}
		if v := extractTag(bodyStr, "maxFrameRate"); v != "" {
			m.fps, _ = strconv.Atoi(v)
		}
		if v := extractTag(bodyStr, "GovLength"); v != "" {
			m.gop, _ = strconv.Atoi(v)
		}
		if v := extractTag(bodyStr, "videoQualityControlType"); v != "" {
			m.bitrateMode = v
		}
		if v := extractTag(bodyStr, "constantBitRate"); v != "" && m.bitrateMode == "CBR" {
			m.bitrate, _ = strconv.Atoi(v)
		}
		if v := extractTag(bodyStr, "vbrUpperCap"); v != "" && m.bitrateMode == "VBR" {
			m.bitrate, _ = strconv.Atoi(v)
		}
		if v := extractTag(bodyStr, "SPlus265"); v != "" {
			m.smartCodec = v == "true"
		}
		if idx := strings.Index(bodyStr, "<Audio>"); idx >= 0 {
			if v := extractTag(bodyStr[idx:], "enabled"); v != "" {
				m.mainAudioEn = v == "true"
			}
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasSuffix(r.URL.Path, "/dynamicCap"):
		_, _ = io.WriteString(w, `<DynamicCap><ResolutionAvailableDscriptorList><ResolutionAvailableDscriptor><videoResolutionWidth>2304</videoResolutionWidth><videoResolutionHeight>1296</videoResolutionHeight><supportedFrameRate>25,20,15,10,5,1</supportedFrameRate><videoCodecType>H.265,H.264</videoCodecType></ResolutionAvailableDscriptor><ResolutionAvailableDscriptor><videoResolutionWidth>1920</videoResolutionWidth><videoResolutionHeight>1080</videoResolutionHeight><supportedFrameRate>30,25,20,15</supportedFrameRate><videoCodecType>H.265,H.264</videoCodecType></ResolutionAvailableDscriptor></ResolutionAvailableDscriptorList></DynamicCap>`)

	case strings.HasSuffix(r.URL.Path, "/overlays/type/1"):
		if r.Method == http.MethodGet {
			var list strings.Builder
			for i, l := range m.osdLines {
				en := i < len(m.osdEnabled) && m.osdEnabled[i]
				fmt.Fprintf(&list, `<TextOverlay><id>%d</id><enabled>%t</enabled><positionX>16</positionX><positionY>%d</positionY><displayText>%s</displayText></TextOverlay>`, i+1, en, 64+i*32, l)
			}
			_, _ = fmt.Fprintf(w, `<VideoOverlay><fontSize>32</fontSize><channelNameOverlay><enabled>true</enabled><positionX>16</positionX><positionY>16</positionY><channelName>%s</channelName></channelNameOverlay><DateTimeOverlay><enabled>true</enabled><positionX>500</positionX><positionY>16</positionY><dateStyle>YYYY-MM-DD</dateStyle><timeStyle>24hour</timeStyle><displayWeek>true</displayWeek></DateTimeOverlay><TextOverlayList>%s</TextOverlayList></VideoOverlay>`,
				m.channelName, list.String())
			return
		}
		if v := extractTag(bodyStr, "channelName"); v != "" {
			m.channelName = v
		}
		if strings.Contains(bodyStr, "<TextOverlay>") {
			parts := strings.Split(bodyStr, "<TextOverlay>")[1:]
			m.osdLines = nil
			m.osdEnabled = nil
			for _, p := range parts {
				m.osdLines = append(m.osdLines, extractTag(p, "displayText"))
				m.osdEnabled = append(m.osdEnabled, extractTag(p, "enabled") == "true")
			}
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasSuffix(r.URL.Path, "/Logo"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<TextOverlayLogo><enabled>%t</enabled><positionX>10</positionX><positionY>10</positionY><width>64</width><height>32</height></TextOverlayLogo>`, m.logoEnabled)
			return
		}
		m.logoEnabled = extractTag(bodyStr, "enabled") == "true"
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.Contains(r.URL.Path, "/CGI/Image/channels/") || strings.Contains(r.URL.Path, "/CGI/Image/Channels/") || strings.HasSuffix(r.URL.Path, "/WhiteLight"):
		m.handlePicture(w, r, bodyStr)

	case strings.HasPrefix(r.URL.Path, "/ISAPI/System/Network/interfaces/1/ipAddress"):
		if r.Method == http.MethodGet {
			addrType := "static"
			if m.dhcp {
				addrType = "dynamic"
			}
			_, _ = fmt.Fprintf(w, `<NetworkInterface><id>1</id><IPAddress><addressingType>%s</addressingType><ipAddress>%s</ipAddress><subnetMask>%s</subnetMask><DefaultGateway><ipAddress>%s</ipAddress></DefaultGateway><PrimaryDNS><ipAddress>%s</ipAddress></PrimaryDNS></IPAddress><Link><MACAddress>e4:e6:6c:ed:bb:c9</MACAddress><MTU>%d</MTU></Link></NetworkInterface>`,
				addrType, m.ipAddr, m.subnetMask, m.gateway, m.dns1, m.mtu)
			return
		}
		m.dhcp = extractTag(bodyStr, "addressingType") == "dynamic"
		if v := extractTag(bodyStr, "ipAddress"); v != "" {
			m.ipAddr = v
		}
		if v := extractTag(bodyStr, "subnetMask"); v != "" {
			m.subnetMask = v
		}
		if v := extractTag(bodyStr, "MTU"); v != "" {
			m.mtu, _ = strconv.Atoi(v)
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasPrefix(r.URL.Path, "/ISAPI/System/Network/interfaces/2/ipAddress"):
		w.WriteHeader(http.StatusNotFound)

	case strings.HasPrefix(r.URL.Path, "/ISAPI/System/Network/interfaces/0/wireless"):
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>4</statusCode><subStatusCode>notSupport</subStatusCode></ResponseStatus>`)

	case r.URL.Path == "/ISAPI/Security/adminAccesses":
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<AdminAccessProtocolList><AdminAccessProtocol><id>1</id><enabled>true</enabled><protocol>HTTP</protocol><portNo>%d</portNo></AdminAccessProtocol><AdminAccessProtocol><id>2</id><enabled>true</enabled><protocol>RTSP</protocol><portNo>%d</portNo></AdminAccessProtocol><AdminAccessProtocol><id>3</id><enabled>true</enabled><protocol>DATA_PORT</protocol><portNo>3000</portNo></AdminAccessProtocol></AdminAccessProtocolList>`,
				m.httpPort, m.rtspPort)
			return
		}
		for _, seg := range strings.Split(bodyStr, "<AdminAccessProtocol>")[1:] {
			proto := extractTag(seg, "protocol")
			p, _ := strconv.Atoi(extractTag(seg, "portNo"))
			if proto == "HTTP" && p > 0 {
				m.httpPort = p
			}
			if proto == "RTSP" && p > 0 {
				m.rtspPort = p
			}
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/ISAPI/System/Network/UPnP":
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<UPnP><enabled>%t</enabled></UPnP>`, m.upnpEnabled)
			return
		}
		m.upnpEnabled = extractTag(bodyStr, "enabled") == "true"
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/ISAPI/System/Network/UPnP/ports/status":
		_, _ = io.WriteString(w, `<portStatusList><portStatus><protocolName>HTTP</protocolName><internalPortNo>80</internalPortNo><externalPortNo>8080</externalPortNo><ipAddress>203.0.113.5</ipAddress><status>valid</status></portStatus></portStatusList>`)

	case r.URL.Path == "/CGI/System/Platform":
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<PlatformList><Platform><platformName>p2p</platformName><enabled>%t</enabled><status>online</status><serverAddr>p2p.tiandy.com</serverAddr></Platform><Platform><platformName>onvif</platformName><enabled>%t</enabled></Platform><Platform><platformName>cgi</platformName><enabled>%t</enabled></Platform></PlatformList>`,
				m.p2pEnabled, m.onvifEnabled, m.cgiEnabled)
			return
		}
		for _, seg := range strings.Split(bodyStr, "<Platform>")[1:] {
			name := extractTag(seg, "platformName")
			en := extractTag(seg, "enabled") == "true"
			switch name {
			case "p2p":
				m.p2pEnabled = en
			case "onvif":
				m.onvifEnabled = en
			case "cgi":
				m.cgiEnabled = en
			}
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/CGI/System/Network/InternetStatus":
		_, _ = io.WriteString(w, `<InternetStatus><status>online</status></InternetStatus>`)

	case r.URL.Path == "/CGI/System/Network/ProtocolAuthType":
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<ProtocolAuthType><http>%s</http><rtsp>%s</rtsp></ProtocolAuthType>`, m.httpAuth, m.rtspAuth)
			return
		}
		if v := extractTag(bodyStr, "http"); v != "" {
			m.httpAuth = v
		}
		if v := extractTag(bodyStr, "rtsp"); v != "" {
			m.rtspAuth = v
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/ISAPI/System/Network/ipFilter":
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<IPFilter><enabled>%t</enabled><permissionType>allow</permissionType><IPFilterAddressList max="16"><IPFilterAddress><id>1</id><ipV4Address>10.1.1.254</ipV4Address></IPFilterAddress></IPFilterAddressList></IPFilter>`, m.ipFilterEnabled)
			return
		}
		m.ipFilterEnabled = extractTag(bodyStr, "enabled") == "true"
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/CGI/System/TelnetCtrl":
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<TelnetCtrl><enable>%t</enable></TelnetCtrl>`, m.telnetEnabled)
			return
		}
		m.telnetEnabled = extractTag(bodyStr, "enable") == "true"
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/CGI/System/AutoReboot":
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<AutoRebootPara><frequency>%s</frequency><month>0</month><day>0</day><hour>%d</hour><minute>%d</minute></AutoRebootPara>`,
				m.autoRebootFreq, m.autoRebootH, m.autoRebootM)
			return
		}
		m.autoRebootFreq = extractTag(bodyStr, "frequency")
		m.autoRebootH, _ = strconv.Atoi(extractTag(bodyStr, "hour"))
		m.autoRebootM, _ = strconv.Atoi(extractTag(bodyStr, "minute"))
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/ISAPI/System/time":
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<Time><timeMode>%s</timeMode><localTime>%s</localTime><timeZone>%s</timeZone></Time>`,
				m.timeMode, m.localTime, m.timeZone)
			return
		}
		if v := extractTag(bodyStr, "timeMode"); v != "" {
			m.timeMode = v
		}
		if v := extractTag(bodyStr, "localTime"); v != "" {
			m.localTime = v
		}
		if v := extractTag(bodyStr, "timeZone"); v != "" {
			m.timeZone = v
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/CGI/System/Network/NTP":
		if r.Method == http.MethodGet {
			// Preserve Tiandy typo <Inerval>!
			_, _ = fmt.Fprintf(w, `<NTP><NTPServer>%s</NTPServer><PortNO>123</PortNO><Inerval>%d</Inerval></NTP>`, m.ntpServer, m.ntpInterval)
			return
		}
		if v := extractTag(bodyStr, "NTPServer"); v != "" {
			m.ntpServer = v
		}
		if v := extractTag(bodyStr, "Inerval"); v != "" {
			m.ntpInterval, _ = strconv.Atoi(v)
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasPrefix(r.URL.Path, "/ISAPI/System/TwoWayAudio/channels/"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<TwoWayAudioChannel><id>1</id><enabled>true</enabled><audioCompressionType opt="G.711A,G.711U">%s</audioCompressionType><audioBitRate opt="8,16">8</audioBitRate><audioInputType>MicIn</audioInputType><inputVolume>60</inputVolume><speakerVolume>%d</speakerVolume><noisereduce>%d</noisereduce></TwoWayAudioChannel>`,
				m.twaCodec, m.twaSpeakerVol, m.twaNoiseReduce)
			return
		}
		if v := extractTag(bodyStr, "audioCompressionType"); v != "" {
			m.twaCodec = v
		}
		if v := extractTag(bodyStr, "speakerVolume"); v != "" {
			m.twaSpeakerVol, _ = strconv.Atoi(v)
		}
		if v := extractTag(bodyStr, "noisereduce"); v != "" {
			m.twaNoiseReduce, _ = strconv.Atoi(v)
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasSuffix(r.URL.Path, "/PrivacyMask"):
		if r.Method == http.MethodGet {
			if !m.privEnabled || strings.TrimSpace(m.privZones) == "" {
				_, _ = io.WriteString(w, `<PrivacyMask><enabled>false</enabled><PrivacyMaskRegionList/></PrivacyMask>`)
				return
			}
			_, _ = fmt.Fprintf(w, `<PrivacyMask><enabled>true</enabled><PrivacyMaskRegionList>%s</PrivacyMaskRegionList></PrivacyMask>`, m.privZones)
			return
		}
		// Emulate strict Tiandy V26.2 firmware: reads ONLY first 2 RegionCoordinates
		// per region as (topLeft, bottomRight); drops zero-height/zero-width slots and
		// clears all zones when enabled=false.
		var pmIn struct {
			Enabled string `xml:"enabled"`
			Regions []struct {
				ID     int `xml:"id"`
				Coords []struct {
					X int `xml:"positionX"`
					Y int `xml:"positionY"`
				} `xml:"RegionCoordinatesList>RegionCoordinates"`
			} `xml:"PrivacyMaskRegionList>PrivacyMaskRegion"`
		}
		_ = xml.Unmarshal([]byte(bodyStr), &pmIn)
		m.privEnabled = pmIn.Enabled == "true"
		var kept strings.Builder
		if m.privEnabled {
			for _, reg := range pmIn.Regions {
				if len(reg.Coords) < 2 {
					continue
				}
				p0, p1 := reg.Coords[0], reg.Coords[1]
				if p0.X == p1.X || p0.Y == p1.Y {
					continue
				}
				fmt.Fprintf(&kept, `<PrivacyMaskRegion><id>%d</id><RegionCoordinatesList>`+
					`<RegionCoordinates><positionX>%d</positionX><positionY>%d</positionY></RegionCoordinates>`+
					`<RegionCoordinates><positionX>%d</positionX><positionY>%d</positionY></RegionCoordinates>`+
					`</RegionCoordinatesList></PrivacyMaskRegion>`,
					reg.ID, p0.X, p0.Y, p1.X, p1.Y)
			}
		}
		m.privZones = kept.String()
		if m.privZones == "" {
			m.privEnabled = false
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasSuffix(r.URL.Path, "/motionDetection"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<MotionDetection><enabled>%t</enabled><Grid><rowGranularity>18</rowGranularity><columnGranularity>22</columnGranularity></Grid><MotionDetectionLayout><sensitivityLevel>%d</sensitivityLevel><layout><gridMap>%s</gridMap></layout></MotionDetectionLayout></MotionDetection>`,
				m.motionEnabled, m.motionSens, m.motionGrid)
			return
		}
		m.motionEnabled = extractTag(bodyStr, "enabled") == "true"
		if v := extractTag(bodyStr, "sensitivityLevel"); v != "" {
			m.motionSens, _ = strconv.Atoi(v)
		}
		if v := extractTag(bodyStr, "gridMap"); v != "" {
			m.motionGrid = v
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasPrefix(r.URL.Path, "/ISAPI/Event/schedules/motionDetections/"):
		if r.Method == http.MethodGet {
			var b strings.Builder
			b.WriteString(`<Schedule><TimeBlockList>`)
			if m.motionSched24x7 {
				for d := 1; d <= 7; d++ {
					fmt.Fprintf(&b, `<TimeBlock><dayOfWeek>%d</dayOfWeek><TimeRange><beginTime>00:00:00</beginTime><endTime>24:00:00</endTime></TimeRange></TimeBlock>`, d)
				}
			}
			b.WriteString(`</TimeBlockList></Schedule>`)
			_, _ = io.WriteString(w, b.String())
			return
		}
		m.motionSched24x7 = strings.Contains(bodyStr, "<dayOfWeek>7</dayOfWeek>")
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasPrefix(r.URL.Path, "/ISAPI/Event/triggers/VMD/channels/"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<EventTrigger><enabled>true</enabled><EventTriggerNotificationList>%s</EventTriggerNotificationList></EventTrigger>`, m.motionTriggers)
			return
		}
		if s := strings.Index(bodyStr, "<EventTriggerNotificationList>"); s >= 0 {
			if e := strings.Index(bodyStr, "</EventTriggerNotificationList>"); e > s {
				m.motionTriggers = bodyStr[s+len("<EventTriggerNotificationList>") : e]
			}
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasPrefix(r.URL.Path, "/ISAPI/Event/triggers/"):
		key := strings.TrimPrefix(r.URL.Path, "/ISAPI/Event/triggers/")
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<EventTrigger><enabled>true</enabled><EventTriggerNotificationList>%s</EventTriggerNotificationList></EventTrigger>`, m.excTriggers[key])
			return
		}
		if s := strings.Index(bodyStr, "<EventTriggerNotificationList>"); s >= 0 {
			if e := strings.Index(bodyStr, "</EventTriggerNotificationList>"); e > s {
				m.excTriggers[key] = bodyStr[s+len("<EventTriggerNotificationList>") : e]
			}
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasPrefix(r.URL.Path, "/ISAPI/ContentMgmt/Storage/hdd/"):
		m.handleStorage(w, r, bodyStr)

	case r.URL.Path == "/CGI/ContentMgmt/Storage/Policy":
		if !m.isNVR {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<StoragePolicy><overwrite>%t</overwrite></StoragePolicy>`, m.recOverwrite)
			return
		}
		m.recOverwrite = extractTag(bodyStr, "overwrite") == "true"
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/CGI/ContentMgmt/Storage/quota/1":
		if !m.isNVR {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<StorageQuota><pictureRatio>%d</pictureRatio><recordRatio>%d</recordRatio></StorageQuota>`, m.quotaPic, m.quotaRec)
			return
		}
		m.quotaPic, _ = strconv.Atoi(extractTag(bodyStr, "pictureRatio"))
		m.quotaRec, _ = strconv.Atoi(extractTag(bodyStr, "recordRatio"))
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/CGI/ContentMgmt/Storage/ModeAndHddInfo":
		if !m.isNVR {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		m.diskWorkMode = extractTag(bodyStr, "property")
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasPrefix(r.URL.Path, "/CGI/ContentMgmt/record/tracks/"):
		if !m.isNVR {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodGet {
			var slots strings.Builder
			if m.recEnabled {
				for d := 1; d <= 7; d++ {
					fmt.Fprintf(&slots, `<ScheduleBlock><dayOfWeek>%d</dayOfWeek><TimeRange><beginTime>00:00:00</beginTime><endTime>24:00:00</endTime></TimeRange><recordType>%s</recordType></ScheduleBlock>`, d, m.recAction)
				}
			}
			_, _ = fmt.Fprintf(w, `<Track><enableSchedule>%t</enableSchedule><streamType>0</streamType><ScheduleBlockList>%s</ScheduleBlockList></Track>`, m.recEnabled, slots.String())
			return
		}
		m.recEnabled = extractTag(bodyStr, "enableSchedule") == "true"
		if v := extractTag(bodyStr, "recordType"); v != "" {
			m.recAction = v
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasPrefix(r.URL.Path, "/CGI/ContentMgmt/preAlarmRecord/channels/"):
		if !m.isNVR {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `<PreAlarmRecord><preRecordTimeSeconds>10</preRecordTimeSeconds><postRecordTimeSeconds>30</postRecordTimeSeconds><saveAudio>true</saveAudio><redundancyRecord>false</redundancyRecord><streamType>0</streamType></PreAlarmRecord>`)
			return
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasPrefix(r.URL.Path, "/ISAPI/Smart/channels/") && strings.HasSuffix(r.URL.Path, "/capabilities"):
		_, _ = fmt.Fprintf(w, `<SmartCapList><HumanDetect><IsSupport>%t</IsSupport></HumanDetect><LineDetection><IsSupport>%t</IsSupport></LineDetection><FieldDetection><IsSupport>false</IsSupport></FieldDetection></SmartCapList>`,
			m.isNVR, m.isNVR)

	case strings.HasPrefix(r.URL.Path, "/CGI/Smart/HumanDetect/"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<HumanDetect><enabled>%t</enabled><sensitivityLevel>%d</sensitivityLevel><humanDetect>%t</humanDetect><vehicleDetect>%t</vehicleDetect></HumanDetect>`,
				m.smdEnabled, m.smdSens, m.smdHuman, m.smdVehicle)
			return
		}
		m.smdEnabled = extractTag(bodyStr, "enabled") == "true"
		if v := extractTag(bodyStr, "sensitivityLevel"); v != "" {
			m.smdSens, _ = strconv.Atoi(v)
		}
		m.smdHuman = extractTag(bodyStr, "humanDetect") == "true"
		m.smdVehicle = extractTag(bodyStr, "vehicleDetect") == "true"
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/CGI/Event/PlayAudio":
		act, _ := strconv.Atoi(extractTag(bodyStr, "action"))
		m.playAudioActions = append(m.playAudioActions, act)
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasPrefix(r.URL.Path, "/ISAPI/PTZCtrl/channels/"):
		if strings.HasSuffix(r.URL.Path, "/continuous") {
			m.ptzLastPan, _ = strconv.Atoi(extractTag(bodyStr, "pan"))
			m.ptzLastTilt, _ = strconv.Atoi(extractTag(bodyStr, "tilt"))
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/presets") {
			if !m.isNVR {
				// Fixed IPC: force ONVIF /onvif/ptz GetPresets fallback!
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `<ResponseStatus><statusCode>4</statusCode><subStatusCode>notSupport</subStatusCode></ResponseStatus>`)
				return
			}
			_, _ = io.WriteString(w, `<PTZPresetList><PTZPreset><id>1</id><presetName>Entrance</presetName></PTZPreset></PTZPresetList>`)
			return
		}
		if strings.Contains(r.URL.Path, "/presets/") {
			parts := strings.Split(strings.TrimSuffix(r.URL.Path, "/goto"), "/")
			m.ptzLastPreset, _ = strconv.Atoi(parts[len(parts)-1])
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
			return
		}

	case strings.HasPrefix(r.URL.Path, "/ISAPI/ContentMgmt/InputProxy/") || strings.HasPrefix(r.URL.Path, "/CGI/ContentMgmt/InputProxy/"):
		m.handleInputProxy(w, r, bodyStr)

	case r.URL.Path == "/ISAPI/ContentMgmt/logSearch":
		_, _ = io.WriteString(w, `<CMSearchResult><numOfMatches>2</numOfMatches><matchList><searchMatchItem><logDescriptor><metaId>User</metaId><StartDateTime>2026-12-07T10:00:00Z</StartDateTime><userName>Admin</userName><ipAddress>10.1.1.254</ipAddress><content>Login Success</content></logDescriptor></searchMatchItem><searchMatchItem><logDescriptor><metaId>System</metaId><StartDateTime>2026-12-07T10:05:00Z</StartDateTime><userName>System</userName><content>NTP Sync OK</content></logDescriptor></searchMatchItem></matchList></CMSearchResult>`)

	case r.URL.Path == "/CGI/System/Network/ConnectInfo":
		_, _ = io.WriteString(w, `<ConnectInfoList><ConnectInfo><UserIP>10.1.1.254</UserIP><UserName>Admin</UserName><ChannelType>RTSP</ChannelType><NetMode>TCP</NetMode></ConnectInfo></ConnectInfoList>`)

	case strings.HasPrefix(r.URL.Path, "/ISAPI/Security/users"):
		if r.Method == http.MethodPost {
			m.users = append(m.users, "newop")
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/CGI/UploadCheck":
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case strings.HasPrefix(r.URL.Path, "/CGI/System/S/configData/export/"):
		if m.isNVR {
			_, _ = w.Write([]byte("TIANDY-BINARY-CONFIG-BOX-PAYLOAD-001"))
			return
		}
		// TC-C130N IPC returns 400 -> triggers sanitized bundle fallback!
		w.WriteHeader(http.StatusBadRequest)

	case r.URL.Path == "/ISAPI/System/factoryReset/type/0":
		m.lastRestoreBody = bodyStr
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/ISAPI/System/reboot":
		m.rebootCount++
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)

	case r.URL.Path == "/ISAPI/ContentMgmt/search":
		if m.isNVR {
			_, _ = io.WriteString(w, `<CMSearchResult><matchList><searchMatchItem><timeSpan><startTime>2026-12-07T08:00:00Z</startTime><endTime>2026-12-07T08:10:00Z</endTime></timeSpan><mediaSegmentDescriptor><playbackURI>rtsp://10.1.1.219/cam/playback?channel=1</playbackURI></mediaSegmentDescriptor></searchMatchItem></matchList></CMSearchResult>`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>4</statusCode><subStatusCode>notSupport</subStatusCode></ResponseStatus>`)

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (m *tiandyMockDevice) handleONVIF(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/onvif/getsnapshot") {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0xFF, 0xD9})
		return
	}
	if r.URL.Path == "/onvif/device" {
		m.mu.Lock()
		users := append([]string(nil), m.users...)
		m.mu.Unlock()
		var b strings.Builder
		b.WriteString(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetUsersResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">`)
		for _, u := range users {
			lvl := "User"
			if strings.EqualFold(u, "admin") {
				lvl = "Administrator"
			}
			fmt.Fprintf(&b, `<tds:User><tt:Username>%s</tt:Username><tt:UserLevel>%s</tt:UserLevel></tds:User>`, u, lvl)
		}
		b.WriteString(`</tds:GetUsersResponse></s:Body></s:Envelope>`)
		_, _ = io.WriteString(w, b.String())
		return
	}
	if r.URL.Path == "/onvif/ptz" {
		_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tptz:GetPresetsResponse xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema"><tptz:Preset token="1"><tt:Name>HomeONVIF</tt:Name><tt:PTZPosition><tt:PanTilt x="0.25" y="-0.10"/><tt:Zoom x="0.50"/></tt:PTZPosition></tptz:Preset></tptz:GetPresetsResponse></s:Body></s:Envelope>`)
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (m *tiandyMockDevice) handlePicture(w http.ResponseWriter, r *http.Request, bodyStr string) {
	switch {
	case strings.Contains(r.URL.Path, "/color/template/0"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<Color><brightnessLevel>%d</brightnessLevel><contrastLevel>%d</contrastLevel><saturationLevel>%d</saturationLevel><hueLevel>%d</hueLevel></Color>`,
				m.brightness, m.contrast, m.saturation, m.hue)
			return
		}
		m.brightness, _ = strconv.Atoi(extractTag(bodyStr, "brightnessLevel"))
		m.contrast, _ = strconv.Atoi(extractTag(bodyStr, "contrastLevel"))
		m.saturation, _ = strconv.Atoi(extractTag(bodyStr, "saturationLevel"))
		m.hue, _ = strconv.Atoi(extractTag(bodyStr, "hueLevel"))
	case strings.Contains(r.URL.Path, "/sharpness/template/0"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<Sharpness><SharpnessLevel>%d</SharpnessLevel></Sharpness>`, m.sharpness)
			return
		}
		m.sharpness, _ = strconv.Atoi(extractTag(bodyStr, "SharpnessLevel"))
	case strings.Contains(r.URL.Path, "/WDREX/template/0"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<WDREX><mode>%s</mode><WDRLevel>%d</WDRLevel></WDREX>`, m.wdrMode, m.wdrLevel)
			return
		}
		m.wdrMode = extractTag(bodyStr, "mode")
		m.wdrLevel, _ = strconv.Atoi(extractTag(bodyStr, "WDRLevel"))
	case strings.Contains(r.URL.Path, "/BLC/template/0"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<BLC><enabled>%t</enabled></BLC>`, m.blcEn)
			return
		}
		m.blcEn = extractTag(bodyStr, "enabled") == "true"
	case strings.Contains(r.URL.Path, "/lightSuppression/template/0"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<LightSuppression><enabled>%t</enabled><level>50</level></LightSuppression>`, m.hlcEn)
			return
		}
		m.hlcEn = extractTag(bodyStr, "enabled") == "true"
	case strings.Contains(r.URL.Path, "/whiteBalance/template/0"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<WhiteBalance><WhiteBalanceStyle>%s</WhiteBalanceStyle><WhiteBalanceRed>50</WhiteBalanceRed><WhiteBalanceBlue>50</WhiteBalanceBlue></WhiteBalance>`, m.wbStyle)
			return
		}
		m.wbStyle = extractTag(bodyStr, "WhiteBalanceStyle")
	case strings.Contains(r.URL.Path, "/noiseReduce/template/0"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<NoiseReduce><mode>%s</mode><generalLevel>%d</generalLevel></NoiseReduce>`, m.nrMode, m.nrLevel)
			return
		}
		m.nrMode = extractTag(bodyStr, "mode")
		m.nrLevel, _ = strconv.Atoi(extractTag(bodyStr, "generalLevel"))
	case strings.Contains(r.URL.Path, "/smartIR/template/0/type/0"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<SmartIR><mode>%s</mode><level>50</level></SmartIR>`, m.smartIRMode)
			return
		}
		m.smartIRMode = extractTag(bodyStr, "mode")
	case strings.Contains(r.URL.Path, "/Defog/template/0"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<Defog><enbaled>%t</enbaled><level>30</level></Defog>`, m.defogEn)
			return
		}
		m.defogEn = extractTag(bodyStr, "enbaled") == "true"
	case strings.Contains(r.URL.Path, "/ImageStyle/template/0"):
		_, _ = io.WriteString(w, `<ImageStyle><style>standard</style></ImageStyle>`)
		return
	case strings.Contains(r.URL.Path, "/SceneMode/template/0"):
		_, _ = io.WriteString(w, `<SceneMode><DoorMode>indoor</DoorMode></SceneMode>`)
		return
	case strings.HasSuffix(r.URL.Path, "/irLight"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<IrLight><mode>%s</mode><infraredLampMode>auto</infraredLampMode><infraredLampPower>80</infraredLampPower></IrLight>`, m.irMode)
			return
		}
		m.irMode = extractTag(bodyStr, "mode")
	case strings.HasSuffix(r.URL.Path, "/WhiteLight"):
		if r.Method == http.MethodGet {
			ct := "close"
			pwr := 0
			if m.whiteLightOn {
				ct = "manual"
				pwr = 100
			}
			_, _ = fmt.Fprintf(w, `<WhiteLight><contrltype>%s</contrltype><infraredLampPower>%d</infraredLampPower><enabled>%t</enabled></WhiteLight>`, ct, pwr, m.whiteLightOn)
			return
		}
		m.whiteLightOn = extractTag(bodyStr, "enabled") == "true"
	case strings.Contains(r.URL.Path, "/VideoTurn"):
		if r.Method == http.MethodGet {
			_, _ = fmt.Fprintf(w, `<VideoTurn>%d</VideoTurn>`, m.videoTurn)
			return
		}
		parts := strings.Split(r.URL.Path, "/")
		m.videoTurn, _ = strconv.Atoi(parts[len(parts)-1])
	}
	_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
}

func (m *tiandyMockDevice) handleStorage(w http.ResponseWriter, r *http.Request, _ string) {
	if strings.HasSuffix(r.URL.Path, "/SMARTTest/status") {
		if !m.isNVR {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `<SMARTTestStatus><temperature>41</temperature><powerOnHours>1200</powerOnHours><SMARTAttributeList><SMARTAttribute><id>5</id><name>Reallocated_Sector_Ct</name><value>100</value><worst>100</worst><threshold>36</threshold><rawValue>0</rawValue><status>OK</status></SMARTAttribute><SMARTAttribute><id>194</id><name>Temperature_Celsius</name><value>59</value><worst>50</worst><threshold>0</threshold><rawValue>41</rawValue><status>OK</status></SMARTAttribute></SMARTAttributeList></SMARTTestStatus>`)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/format") {
		parts := strings.Split(r.URL.Path, "/")
		m.formattedDisks = append(m.formattedDisks, parts[len(parts)-2])
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		return
	}
	if !m.isNVR {
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><hddList/>`)
		return
	}
	_, _ = fmt.Fprintf(w, `<hddList><hdd><id>1</id><hddName>SATA1</hddName><hddType>SATA</hddType><status>ok</status><capacity>4000000</capacity><freeSpace>1500000</freeSpace><property>%s</property><model>WD40PURZ</model><serialNumber>WD-MOCK-001</serialNumber></hdd></hddList>`, m.diskWorkMode)
}

func (m *tiandyMockDevice) handleInputProxy(w http.ResponseWriter, r *http.Request, bodyStr string) {
	if !m.isNVR {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>4</statusCode><subStatusCode>notSupport</subStatusCode></ResponseStatus>`)
		return
	}
	switch {
	case r.URL.Path == "/ISAPI/ContentMgmt/InputProxy/channels":
		var b strings.Builder
		b.WriteString(`<InputProxyChannelList>`)
		for id := 1; id <= 4; id++ {
			ip, ok := m.nvrChannels[id]
			if !ok {
				continue
			}
			fmt.Fprintf(&b, `<InputProxyChannel><id>%d</id><name>Table %02d</name><enabled>true</enabled><sourceInputPortDescriptor><proxyProtocol>ONVIF</proxyProtocol><ipAddress>%s</ipAddress><managePortNo>80</managePortNo><srcInputPort>1</srcInputPort><userName>admin</userName></sourceInputPortDescriptor></InputProxyChannel>`, id, id, ip)
		}
		b.WriteString(`</InputProxyChannelList>`)
		_, _ = io.WriteString(w, b.String())
	case r.URL.Path == "/ISAPI/ContentMgmt/InputProxy/channels/status":
		_, _ = io.WriteString(w, `<InputProxyChannelStatusList><InputProxyChannelStatus><id>1</id><online>true</online></InputProxyChannelStatus><InputProxyChannelStatus><id>2</id><online>false</online></InputProxyChannelStatus></InputProxyChannelStatusList>`)
	case r.URL.Path == "/CGI/ContentMgmt/InputProxy/channels/pseStatus":
		_, _ = io.WriteString(w, `<PSEStatusList><PSEStatus><id>1</id><status>supply</status></PSEStatus><PSEStatus><id>2</id><status>off</status></PSEStatus></PSEStatusList>`)
	case r.URL.Path == "/ISAPI/ContentMgmt/InputProxy/search":
		_, _ = io.WriteString(w, `<InputProxySearchResult><SearchDevice><ipAddress>10.1.1.225</ipAddress><portNo>80</portNo><httpPort>80</httpPort><rtspPort>554</rtspPort><manufacturer>Tiandy</manufacturer><deviceModel>TC-C130N</deviceModel><macAddress>e4:e6:6c:47:70:01</macAddress><protocol>ONVIF</protocol><activated>true</activated></SearchDevice></InputProxySearchResult>`)
	default:
		parts := strings.Split(r.URL.Path, "/")
		id, _ := strconv.Atoi(parts[len(parts)-1])
		switch r.Method {
		case http.MethodPost, http.MethodPut:
			m.nvrChannels[id] = extractTag(bodyStr, "ipAddress")
		case http.MethodDelete:
			delete(m.nvrChannels, id)
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
	}
}

func extractTag(s, tag string) string {
	open := "<" + tag + ">"
	closeTag := "</" + tag + ">"
	if i := strings.Index(s, open); i >= 0 {
		i += len(open)
		if j := strings.Index(s[i:], closeTag); j >= 0 {
			return strings.TrimSpace(s[i : i+j])
		}
	}
	return ""
}

func TestTiandyAdapterAll35InterfacesIPCAndNVR(t *testing.T) {
	t.Run("DigestIPC_TC_C130N", func(t *testing.T) {
		mock := newTiandyMockDevice(false, false)
		srv := httptest.NewServer(http.HandlerFunc(mock.serveHTTP))
		defer srv.Close()

		h, pStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
		port, _ := strconv.Atoi(pStr)
		dev := config.Device{
			ID:       "tiandy-ipc-219",
			Name:     "Cam 01",
			Vendor:   config.VendorTiandy,
			Host:     h,
			Port:     port,
			Username: tiandyTestUser,
		}
		setDeviceTestCred(&dev, tiandyTestFixtureCred)

		cam, err := openTiandyAdapter(context.Background(), dev, 5*time.Second)
		if err != nil {
			t.Fatalf("openTiandyAdapter: %v", err)
		}
		defer cam.Close()
		ctx := context.Background()

		// Verify all 35 interfaces compile & type-assert cleanly on cam.
		idDev := cam.(DeviceIdentity)
		fpsDev := cam.(FPSSettings)
		picDev := cam.(PictureSettings)
		netDev := cam.(NetworkSettings)
		rebDev := cam.(Rebooter)
		arDev := cam.(AutoRebootConfig)
		tmDev := cam.(DeviceTimeConfig)
		ptzDev := cam.(PTZControl)
		stDev := cam.(StorageManager)
		rdDev := cam.(RemoteDeviceLister)
		recDev := cam.(Recorder)
		rsDev := cam.(RecordScheduleManager)
		swmDev := cam.(StorageWorkModeManager)
		audDev := cam.(HikAudioManager)
		osdDev := cam.(OSDConfigManager)
		pmDev := cam.(PrivacyMaskManager)
		motDev := cam.(MotionManager)
		excDev := cam.(ExceptionManager)
		cldDev := cam.(EzvizCloudManager)
		naDev := cam.(NetworkAdvancedManager)
		secDev := cam.(SecurityManager)
		zdDev := cam.(ZoneDSTManager)
		capDev := cam.(CapabilitiesManager)
		ppDev := cam.(PTZPresetManager)
		hddDev := cam.(HDDHealthDevice)
		telDev := cam.(SystemTelemetryDevice)
		smdDev := cam.(SMDManager)
		detDev := cam.(DeterrenceManager)
		imouDev := cam.(ImouPTZExtrasManager)
		nvrDev := cam.(NVRChannelManager)
		logDev := cam.(DeviceLogReader)
		usrDev := cam.(UsersSessionsManager)
		bakDev := cam.(ConfigBackupRestoreManager)
		_ = cam.(NVRHealthConfig)
		_ = recDev

		// 1. DeviceIdentity
		if sn, err := idDev.GetSerialNumber(ctx); err != nil || sn != "489494C4524A00652" {
			t.Fatalf("GetSerialNumber = %q err=%v", sn, err)
		}
		// 2. Probe + Apply + FPSCapability
		streams, err := cam.Probe(ctx)
		if err != nil || len(streams) != 3 || streams[0].Width != 2304 {
			t.Fatalf("Probe = %+v err=%v", streams, err)
		}
		fcap, err := fpsDev.GetFPSCapability(ctx, 0, 0, 2304, 1296, "H.265")
		if err != nil || fcap.Source != "capability" || fcap.MaxFPS != 25 {
			t.Fatalf("GetFPSCapability = %+v err=%v", fcap, err)
		}
		steps := cam.Apply(ctx, Profile{
			SetCodec: true, Codec: "H.264",
			SetResolution: true, Width: 1920, Height: 1080,
			SetFPS: true, FPS: 20,
			SetGOP: true, GOP: 40,
			SetBitrate: true, Bitrate: 3072, BitrateMode: "VBR",
			SetSmartCodec: true, SmartCodec: false,
			SetAudioAAC: true,
			SetOSD:      true, OSDLines: []string{"{name} Live"},
		}, nil)
		for _, st := range steps {
			if !st.OK {
				t.Fatalf("Apply step %q failed: %s", st.Step, st.Err)
			}
		}
		// 3. Snapshot (pure-Go HTTP Digest JPEG)
		jpg, err := cam.Snapshot(ctx, 0, 0)
		if err != nil || len(jpg) < 4 || jpg[0] != 0xFF || jpg[1] != 0xD8 {
			t.Fatalf("Snapshot failed: len=%d err=%v", len(jpg), err)
		}
		// 4. ChannelInfo + SetChannelName + SetOSDLines
		if err := cam.SetChannelName(ctx, 0, "Table-09"); err != nil {
			t.Fatalf("SetChannelName: %v", err)
		}
		chName, lines, _, ok, err := cam.ChannelInfo(ctx, 0)
		if err != nil || !ok || chName != "Table-09" || len(lines) == 0 {
			t.Fatalf("ChannelInfo = name=%q lines=%v ok=%v err=%v", chName, lines, ok, err)
		}
		// 5. PictureSettings
		col, opts, err := picDev.SetPicture(ctx, 0, map[string]any{"Brightness": 65, "Sharpness": 70}, map[string]any{"Flip": true, "Mirror": true, "DefogEnable": true, "DayNightColor": 2})
		if err != nil || col["Brightness"] != 65 || opts["Flip"] != true || opts["Mirror"] != true || opts["DefogEnable"] != true || opts["DayNightColor"] != 2 {
			t.Fatalf("SetPicture = col=%v opts=%v err=%v", col, opts, err)
		}
		if pcaps, err := picDev.GetPictureCaps(ctx, 0); err != nil || pcaps["colorMax"] != 100 {
			t.Fatalf("GetPictureCaps = %v err=%v", pcaps, err)
		}
		// 6. NetworkSettings (static IP + wired Wi-Fi ErrUnsupported)
		ncfg, err := netDev.GetNetworkConfig(ctx)
		if err != nil || ncfg.Interfaces["eth0"]["IPAddress"] != "10.1.1.219" {
			t.Fatalf("GetNetworkConfig = %+v err=%v", ncfg, err)
		}
		if err := netDev.SetStaticIP(ctx, "eth0", false, "10.1.1.240", "255.255.255.0", "10.1.1.1", []string{"8.8.8.8"}); err != nil {
			t.Fatalf("SetStaticIP: %v", err)
		}
		if err := netDev.SetStaticIP(ctx, "eth0", false, "bad-ip", "255.255.255.0", "", nil); !errors.Is(err, ErrInvalidParam) {
			t.Fatalf("SetStaticIP bad IP want ErrInvalidParam, got %v", err)
		}
		if _, err := netDev.GetWiFiConfig(ctx); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("GetWiFiConfig on wired IPC want ErrUnsupported, got %v", err)
		}
		if _, err := netDev.ScanWiFi(ctx); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("ScanWiFi on wired IPC want ErrUnsupported, got %v", err)
		}
		// 7. AutoReboot + Time + ZoneDST
		if err := arDev.SetAutoReboot(ctx, dahua.AutoReboot{Enable: true, Day: 1, Hour: 4, Minute: 0}); err != nil {
			t.Fatalf("SetAutoReboot: %v", err)
		}
		ar, err := arDev.GetAutoReboot(ctx)
		if err != nil || !ar.Enable || ar.Day != 1 || ar.Hour != 4 {
			t.Fatalf("GetAutoReboot = %+v err=%v", ar, err)
		}
		tc, err := tmDev.GetTimeConfig(ctx)
		if err != nil || tc.TimeZone != 7 || !tc.NTPEnable || tc.NTPAddress != "pool.ntp.org" {
			t.Fatalf("GetTimeConfig = %+v err=%v", tc, err)
		}
		if err := tmDev.SetTimeConfig(ctx, dahua.TimeConfig{NTPEnable: true, NTPAddress: "time.google.com", TimeZone: 7}); err != nil {
			t.Fatalf("SetTimeConfig: %v", err)
		}
		tzIdx := 8
		dstOn := true
		zd, err := zdDev.SetZoneAndDST(ctx, ZoneAndDSTUpdate{TimezoneIndex: &tzIdx, DSTEnabled: &dstOn})
		if err != nil || zd.TimezoneIndex != 8 || !zd.DSTEnabled {
			t.Fatalf("SetZoneAndDST = %+v err=%v", zd, err)
		}
		// 8. PTZControl + PTZPresetManager (ONVIF GetPresets fallback on fixed IPC!)
		if err := ptzDev.PTZMove(ctx, 0, "Right", 4, true); err != nil {
			t.Fatalf("PTZMove: %v", err)
		}
		if err := ptzDev.PTZMove(ctx, 0, "GotoPreset:5", 0, true); err != nil {
			t.Fatalf("PTZMove preset: %v", err)
		}
		presets, err := ppDev.GetPTZPresets(ctx, 0)
		if err != nil || len(presets) != 1 || presets[0].Name != "HomeONVIF" {
			t.Fatalf("GetPTZPresets ONVIF fallback = %+v err=%v", presets, err)
		}
		// 9. Diskless IPC Storage & RecordSchedule graceful handling
		if st, err := stDev.GetStorageInfo(ctx); err != nil || len(st) != 0 {
			t.Fatalf("diskless GetStorageInfo = %+v err=%v", st, err)
		}
		if hdds, err := hddDev.GetHDDHealth(ctx); err != nil || len(hdds) != 0 {
			t.Fatalf("diskless GetHDDHealth = %+v err=%v", hdds, err)
		}
		if _, err := rsDev.GetRecordSchedule(ctx, 0); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("diskless GetRecordSchedule want ErrUnsupported, got %v", err)
		}
		if err := swmDev.SetStorageWorkMode(ctx, "1", "ReadWrite"); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("diskless SetStorageWorkMode want ErrUnsupported, got %v", err)
		}
		if rds, err := rdDev.GetRemoteDevices(ctx); err != nil || len(rds) != 0 {
			t.Fatalf("standalone IPC GetRemoteDevices = %+v err=%v", rds, err)
		}
		// 10. HikAudioManager
		spk := 88
		aud, err := audDev.SetHikAudio(ctx, 0, HikAudioUpdate{SpeakerVolume: &spk})
		if err != nil || aud.Vendor != "tiandy" || aud.SpeakerVolume != 88 {
			t.Fatalf("SetHikAudio = %+v err=%v", aud, err)
		}
		// 11. OSDConfigManager
		logoOff := false
		osdCfg, err := osdDev.SetOSDConfig(ctx, 0, OSDConfigUpdate{LogoOverlayEnabled: &logoOff})
		if err != nil || osdCfg.LogoOverlay.Enabled {
			t.Fatalf("SetOSDConfig = %+v err=%v", osdCfg, err)
		}
		// 12. PrivacyMaskManager
		zones := []PrivacyMaskZone{{X: 50, Y: 50, W: 100, H: 80}}
		pm, err := pmDev.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &zones})
		if err != nil || len(pm.Zones) != 1 || pm.Zones[0].W != 100 {
			t.Fatalf("SetPrivacyMask = %+v err=%v", pm, err)
		}
		// 13. MotionManager (native 18x22 grid)
		sens := 4
		email := true
		mot, err := motDev.SetMotionConfig(ctx, 0, MotionConfigUpdate{Sensitivity: &sens, EmailWarning: &email})
		if err != nil || mot.Sensitivity != 4 || !mot.EmailWarning || mot.CellCount != 18*22 {
			t.Fatalf("SetMotionConfig = %+v err=%v", mot, err)
		}
		// 14. ExceptionManager (5 live exceptions)
		excs, err := excDev.GetExceptions(ctx)
		if err != nil || len(excs.Items) != 5 {
			t.Fatalf("GetExceptions = %+v err=%v", excs, err)
		}
		if _, err := excDev.SetExceptions(ctx, ExceptionsUpdate{Items: []ExceptionItem{{Key: "diskFull", Email: true, NotifyCenter: true}}}); err != nil {
			t.Fatalf("SetExceptions: %v", err)
		}
		// 15. EzvizCloudManager (Tiandy P2P)
		p2pOff := false
		cld, err := cldDev.SetEzvizCloud(ctx, EzvizCloudUpdate{Enabled: &p2pOff})
		if err != nil || cld.CloudType != "tiandy_p2p" || cld.Enabled {
			t.Fatalf("SetEzvizCloud = %+v err=%v", cld, err)
		}
		// 16. NetworkAdvancedManager
		newHTTP := 8080
		na, rb, err := naDev.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{HTTPPort: &newHTTP})
		if err != nil || !rb || na.HTTPPort != 8080 || !na.UPnPWorking {
			t.Fatalf("SetNetworkAdvanced = %+v rb=%v err=%v", na, rb, err)
		}
		// 17. SecurityManager
		telOn := true
		sec, err := secDev.SetSecurityConfig(ctx, SecurityConfigUpdate{TelnetEnabled: &telOn})
		if err != nil || !sec.TelnetEnabled || sec.WebAuth != 1 {
			t.Fatalf("SetSecurityConfig = %+v err=%v", sec, err)
		}
		// 18. CapabilitiesManager
		caps, err := capDev.GetDeviceCapabilities(ctx)
		if err != nil || caps.Vendor != "tiandy" || caps.MaxPresets != 256 || !caps.SupportsDeterrenceLight || caps.SupportsNVRChannels {
			t.Fatalf("GetDeviceCapabilities = %+v err=%v", caps, err)
		}
		// 19. SystemTelemetryDevice (live CPU & Memory!)
		tel, err := telDev.GetSystemTelemetry(ctx)
		if err != nil || tel.CPUUsagePercent != 43 || tel.MemoryUsedPercent != 54 || tel.SerialNumber != "489494C4524A00652" {
			t.Fatalf("GetSystemTelemetry = %+v err=%v", tel, err)
		}
		// 20. SMDManager (non-AI IPC -> honest Supported=false)
		smd, err := smdDev.GetSMD(ctx, 0)
		if err != nil || smd.Supported {
			t.Fatalf("non-AI IPC GetSMD = %+v err=%v", smd, err)
		}
		if _, err := smdDev.SetSMD(ctx, 0, SMDConfigUpdate{}); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("non-AI IPC SetSMD want ErrUnsupported, got %v", err)
		}
		// 21. DeterrenceManager (WhiteLight + PlayAudio)
		det, err := detDev.TriggerDeterrence(ctx, 0, "white_light", true)
		if err != nil || !det.LightOn || !det.SupportedLight || !det.SupportedSpeaker {
			t.Fatalf("TriggerDeterrence(white_light) = %+v err=%v", det, err)
		}
		det2, err := detDev.TriggerDeterrence(ctx, 0, "speaker", true)
		if err != nil || !det2.SpeakerOn {
			t.Fatalf("TriggerDeterrence(speaker) = %+v err=%v", det2, err)
		}
		// 22. ImouPTZExtrasManager
		imou, err := imouDev.GetImouPTZExtras(ctx, 0)
		if err != nil || imou.SupportedSmartTrack || imou.SupportedLensMask {
			t.Fatalf("GetImouPTZExtras = %+v err=%v", imou, err)
		}
		trBool := true
		if _, err := imouDev.SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{SmartTrack: &trBool}); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("SetImouPTZExtras want ErrUnsupported, got %v", err)
		}
		// 23. NVRChannelManager (standalone IPC -> ErrUnsupported)
		if _, err := nvrDev.GetNVRChannelsLive(ctx); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("standalone IPC GetNVRChannelsLive want ErrUnsupported, got %v", err)
		}
		// 24. DeviceLogReader
		logs, err := logDev.QueryDeviceLogs(ctx, time.Now().Add(-24*time.Hour), time.Now(), 20)
		if err != nil || len(logs) != 2 || logs[0].Type != "User" {
			t.Fatalf("QueryDeviceLogs = %+v err=%v", logs, err)
		}
		// 25. UsersSessionsManager (ONVIF GetUsers + ConnectInfo; KickSession -> ErrUnsupported; Admin delete blocked)
		us, err := usrDev.GetUsersAndSessions(ctx)
		if err != nil || len(us.Users) != 2 || len(us.Sessions) != 1 || us.Sessions[0].ClientAddress != "10.1.1.254" {
			t.Fatalf("GetUsersAndSessions = %+v err=%v", us, err)
		}
		if err := usrDev.KickSession(ctx, 1); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("KickSession want ErrUnsupported, got %v", err)
		}
		if err := usrDev.ManageUser(ctx, ManageUserRequest{Action: "delete", Name: "Admin"}); !errors.Is(err, ErrInvalidParam) {
			t.Fatalf("delete Admin want ErrInvalidParam, got %v", err)
		}
		createReq := ManageUserRequest{Action: "create", Name: "newop", Group: "Operator"}
		setManageUserTestCred(&createReq, tiandyTestNewCred)
		if err := usrDev.ManageUser(ctx, createReq); err != nil {
			t.Fatalf("ManageUser create: %v", err)
		}
		if err := cam.ChangePassword(ctx, "Admin", tiandyTestNewCred); err != nil {
			t.Fatalf("ChangePassword: %v", err)
		}
		// 26. ConfigBackupRestoreManager (IPC sanitized fallback + <net>false</net> restore)
		bak, err := bakDev.ExportConfigBackup(ctx)
		if err != nil || bak.Format != "tiandy-sanitized-bundle" || bak.SizeBytes == 0 || len(bak.SHA256) != 64 || len(bak.Sections) < 5 {
			t.Fatalf("ExportConfigBackup IPC = %+v err=%v", bak, err)
		}
		preserved, err := bakDev.RestoreConfigSafe(ctx, []string{"User"})
		if err != nil || len(preserved) < 1 || preserved[0] != "Network" {
			t.Fatalf("RestoreConfigSafe = %v err=%v", preserved, err)
		}
		if !strings.Contains(mock.lastRestoreBody, "<net>false</net>") {
			t.Fatalf("RestoreConfigSafe MUST send <net>false</net>, got: %s", mock.lastRestoreBody)
		}
		// 27. Reboot
		if err := rebDev.Reboot(ctx); err != nil || mock.rebootCount != 1 {
			t.Fatalf("Reboot err=%v count=%d", err, mock.rebootCount)
		}
	})

	t.Run("SessionNVR_TC_R3440_8081Fallback", func(t *testing.T) {
		mock := newTiandyMockDevice(true, true)
		srv := httptest.NewServer(http.HandlerFunc(mock.serveHTTP))
		defer srv.Close()
		srvAddr := srv.Listener.Addr().String()

		// Configure port=554 to test :80 -> :8081 Session fallback on legacy TC-R3440 NVR!
		cl := tiandy.NewWithPort("192.168.1.250", 554, tiandyTestUser, tiandyTestFixtureCred, 5*time.Second)
		cl.SetNVRHint(true)
		cl.SetDialContext(func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, p, _ := net.SplitHostPort(addr)
			if p == "80" {
				return nil, errors.New("connection refused on :80")
			}
			var d net.Dialer
			return d.DialContext(ctx, network, srvAddr)
		})
		dev := config.Device{ID: "nvr-3440", Name: "NVR3440", Vendor: config.VendorTiandy, Host: "192.168.1.250", Port: 554, IsNVR: true}
		cam := &tiandyAdapter{client: cl, device: dev, timeout: 5 * time.Second}
		defer cam.Close()
		ctx := context.Background()

		// Probe enumerates NVR channels.
		streams, err := cam.Probe(ctx)
		if err != nil || len(streams) != 2 {
			t.Fatalf("NVR Probe = %+v err=%v", streams, err)
		}
		// Storage + SMART + Format + WorkMode + RecordSchedule + NVRHealthConfig.
		st, err := cam.GetStorageInfo(ctx)
		if err != nil || len(st) != 1 || st[0].Name != "SATA1" {
			t.Fatalf("NVR GetStorageInfo = %+v err=%v", st, err)
		}
		hdds, err := cam.GetHDDHealth(ctx)
		if err != nil || len(hdds) != 1 || !hdds[0].SmartSupported || hdds[0].TemperatureC != 41 || hdds[0].Health != dahua.HDDHealthHealthy {
			t.Fatalf("NVR GetHDDHealth = %+v err=%v", hdds, err)
		}
		if err := cam.FormatStorage(ctx, "SATA1"); err != nil {
			t.Fatalf("FormatStorage: %v", err)
		}
		if err := cam.SetStorageWorkMode(ctx, "SATA1", "ReadOnly"); err != nil || mock.diskWorkMode != "RO" {
			t.Fatalf("SetStorageWorkMode err=%v mode=%q", err, mock.diskWorkMode)
		}
		if err := cam.SetStorageProperty(ctx, 0, 1, nil); err != nil || mock.diskWorkMode != "Redundancy" {
			t.Fatalf("SetStorageProperty err=%v mode=%q", err, mock.diskWorkMode)
		}
		modeEvt := "event"
		picR, recR := 30, 70
		rs, err := cam.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{Mode: &modeEvt, PicRatio: &picR, RecRatio: &recR})
		if err != nil || rs.Mode != "event" || !rs.Quota.Supported || rs.Quota.PicRatio != 30 {
			t.Fatalf("NVR SetRecordSchedule = %+v err=%v", rs, err)
		}
		states, err := cam.GetRecordState(ctx, 2)
		if err != nil || len(states) != 2 || !states[0].Timing24x7 {
			t.Fatalf("GetRecordState = %+v err=%v", states, err)
		}
		if err := cam.EnableTimingRecord(ctx, []int{0}); err != nil {
			t.Fatalf("EnableTimingRecord: %v", err)
		}
		if up, err := cam.GetUptime(ctx); err != nil || up != 86400*time.Second {
			t.Fatalf("GetUptime = %v err=%v", up, err)
		}

		// AI SMD supported on NVR fixture.
		highSens := "High"
		veh := true
		smd, err := cam.SetSMD(ctx, 0, SMDConfigUpdate{Sensitivity: &highSens, Vehicle: &veh})
		if err != nil || !smd.Supported || smd.Sensitivity != "High" || !smd.Vehicle {
			t.Fatalf("NVR SetSMD = %+v err=%v", smd, err)
		}

		// NVR InputProxy live roster, PoE PSE, LAN discover, add/update/delete CRUD.
		live, err := cam.GetNVRChannelsLive(ctx)
		if err != nil || live.TotalChannels != 2 || live.ActiveChannels != 1 || !live.Channels[0].PoE {
			t.Fatalf("GetNVRChannelsLive = %+v err=%v", live, err)
		}
		found, err := cam.DiscoverNVRCameras(ctx, "10.1.1.200", "10.1.1.250", 5)
		if err != nil || len(found) != 1 || found[0].IP != "10.1.1.225" {
			t.Fatalf("DiscoverNVRCameras = %+v err=%v", found, err)
		}
		addReq := NVRChannelManageRequest{Action: "add", Channel: 2, Name: "Table 03", IP: "10.1.1.225", Port: 80, Protocol: "ONVIF", Username: tiandyTestUser}
		setNVRChannelTestCred(&addReq, tiandyTestFixtureCred)
		if err := cam.ManageNVRChannel(ctx, addReq); err != nil {
			t.Fatalf("ManageNVRChannel add: %v", err)
		}
		if err := cam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "delete", Channel: 2}); err != nil {
			t.Fatalf("ManageNVRChannel delete: %v", err)
		}

		// Native NVR .box backup export returns metadata ONLY (SHA256 + SizeBytes).
		bak, err := cam.ExportConfigBackup(ctx)
		if err != nil || bak.Format != "tiandy-box" || bak.SizeBytes != len("TIANDY-BINARY-CONFIG-BOX-PAYLOAD-001") || len(bak.SHA256) != 64 {
			t.Fatalf("NVR ExportConfigBackup = %+v err=%v", bak, err)
		}

		// ISAPI ContentMgmt/search recordings.
		recs, err := cam.FindRecordings(ctx, 0, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC))
		if err != nil || len(recs) != 1 || recs[0].Duration != 600 {
			t.Fatalf("NVR FindRecordings = %+v err=%v", recs, err)
		}
	})
}

func TestTiandyLinkedNVRIPCIgnoresNVRChannel(t *testing.T) {
	mock := newTiandyMockDevice(false, false)
	srv := httptest.NewServer(http.HandlerFunc(mock.serveHTTP))
	defer srv.Close()

	h, pStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(pStr)
	dev := config.Device{
		ID:         "tiandy-linked-ipc",
		Name:       "Linked Tiandy IPC",
		Vendor:     config.VendorTiandy,
		Host:       h,
		Port:       port,
		Username:   tiandyTestUser,
		NVRID:      "192.168.1.138:80",
		NVRChannel: 4,
	}
	setDeviceTestCred(&dev, tiandyTestFixtureCred)

	rawCam, err := openTiandyAdapter(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openTiandyAdapter: %v", err)
	}
	defer rawCam.Close()
	cam := rawCam.(*tiandyAdapter)
	ctx := context.Background()

	if ch0, err := cam.resolveChannel0(0); err != nil || ch0 != 0 {
		t.Fatalf("linked IPC resolveChannel0(0) = (%d, %v), want (0, nil)", ch0, err)
	}
	streams, err := cam.Probe(ctx)
	if err != nil || len(streams) == 0 || streams[0].Channel != 1 {
		t.Fatalf("linked IPC Probe = (%+v, %v), want channel 1 streams", streams, err)
	}
	if _, _, err := cam.GetPicture(ctx, 0); err != nil {
		t.Fatalf("linked IPC GetPicture(0) failed: %v", err)
	}

	// Direct NVR sub-channel entry (NVRID == "", NVRChannel == 4) still targets channel 3.
	direct := &tiandyAdapter{device: config.Device{NVRChannel: 4}}
	if ch0, err := direct.resolveChannel0(0); err != nil || ch0 != 3 {
		t.Fatalf("direct NVR sub-channel resolveChannel0(0) = (%d, %v), want (3, nil)", ch0, err)
	}
}

func TestTiandyFixedNonPTZPresetsCalm501AndVideoCodecsDedup(t *testing.T) {
	// Emulates live Tiandy V26.2 TC-C130N fixed non-PTZ IPC where:
	//  - /CGI/System/capabilities reports bNoPtz=1 (ptzSupported=false)
	//  - /ISAPI/PTZCtrl/channels/1/presets returns 404
	//  - /onvif/ptz GetPresets returns HTTP 400 SOAP Fault (ter:InvalidArgVal)
	//  - /ISAPI/Streaming/channels/101 reports opt="H.264B,H.264M,H.264H,H.265"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/CGI/System/capabilities":
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Capabilities><bNoPtz>1</bNoPtz></Capabilities>`)
		case r.URL.Path == "/ISAPI/System/capabilities":
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><DeviceCap><digitalChannelNum>0</digitalChannelNum></DeviceCap>`)
		case r.URL.Path == "/ISAPI/Streaming/channels/1/dynamicCap":
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Path == "/CGI/Streaming/channels/1/type/1":
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><StreamingChannel><id>101</id><Video><videoCodecType opt="H.264B,H.264M,H.264H,H.265">H.265</videoCodecType><videoResolutionWidth>2304</videoResolutionWidth><videoResolutionHeight>1296</videoResolutionHeight><maxFrameRate>2500</maxFrameRate><constantBitRate>1024</constantBitRate></Video></StreamingChannel>`)
		case r.URL.Path == "/ISAPI/PTZCtrl/channels/1/presets":
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Path == "/onvif/ptz":
			w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:InvalidArgVal</s:Value></s:Subcode></s:Code><s:Reason><s:Text>No PTZ configuration on profile</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	h, pStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(pStr)
	dev := config.Device{
		ID:       "tiandy-v262-fixed",
		Name:     "TC-C130N V26.2",
		Vendor:   config.VendorTiandy,
		Host:     h,
		Port:     port,
		Username: tiandyTestUser,
	}
	setDeviceTestCred(&dev, tiandyTestFixtureCred)

	rawCam, err := openTiandyAdapter(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openTiandyAdapter: %v", err)
	}
	defer rawCam.Close()
	cam := rawCam.(*tiandyAdapter)
	ctx := context.Background()

	// Fixed non-PTZ /onvif/ptz HTTP 400 SOAP fault must return calm ErrUnsupported (501), NOT ErrInvalidParam (400).
	if _, err := cam.GetPTZPresets(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("fixed non-PTZ GetPTZPresets err = %v, want ErrUnsupported (501)", err)
	}

	// videoCodecs must deduplicate H.264B + H.264H -> single "H.264" while preserving order.
	caps, err := cam.GetDeviceCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetDeviceCapabilities: %v", err)
	}
	if caps.PTZSupported {
		t.Fatalf("expected PTZSupported=false on fixed cam, got true")
	}
	wantCodecs := []string{"H.264", "H.264M", "H.265"}
	if len(caps.VideoCodecs) != len(wantCodecs) {
		t.Fatalf("VideoCodecs = %v, want deduplicated %v", caps.VideoCodecs, wantCodecs)
	}
	for i, w := range wantCodecs {
		if caps.VideoCodecs[i] != w {
			t.Fatalf("VideoCodecs[%d] = %q, want %q (full=%v)", i, caps.VideoCodecs[i], w, caps.VideoCodecs)
		}
	}
}

func TestTiandySetOSDConfigSkipsUnchangedLogoAndToleratesBadXmlFormat(t *testing.T) {
	// Reproduces the exact live 77.88.205.80 (10.1.1.219 TC-C130N FW NVSS_V26.2)
	// bug: camera declares <bLogo>false</bLogo>, GET /Logo returns <enable>false</enable>,
	// and PUT /Logo returns HTTP 200 statusCode=5 Invalid XML Format / badXmlFormat.
	var (
		mu          sync.Mutex
		channelName = "Original"
		logoPuts    int
		osdPuts     int
		logoCur     = false
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/CGI/Device/AllCapabilities/AllCapabilities":
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><AllCapabilities><oAVideo><bLogo>false</bLogo></oAVideo></AllCapabilities>`)
		case "/CGI/System/Video/inputs/channels/1/overlays/type/1":
			if r.Method == http.MethodGet {
				_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><VideoOverlay><channelNameOverlay><enabled>true</enabled><positionX>16</positionX><positionY>16</positionY><channelName>%s</channelName></channelNameOverlay><DateTimeOverlay><enabled>true</enabled><positionX>0</positionX><positionY>7</positionY><dateStyle>YYYY/MM/DD</dateStyle><timeStyle>24hour</timeStyle><displayWeek>false</displayWeek></DateTimeOverlay><TextOverlayList/></VideoOverlay>`, channelName)
				return
			}
			osdPuts++
			b, _ := io.ReadAll(r.Body)
			if v := extractTag(string(b), "channelName"); v != "" {
				channelName = v
			}
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		case "/CGI/System/Video/inputs/channels/1/Logo":
			if r.Method == http.MethodGet {
				_, _ = fmt.Fprintf(w, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<TextOverlayLogo>\r\n<channelID>1</channelID>\r\n<enable>%t</enable>\r\n<LogoPosition>\r\n<LeftUpX>0</LeftUpX>\r\n<LeftUpY>0</LeftUpY>\r\n</LogoPosition>\r\n</TextOverlayLogo>\r\n", logoCur)
				return
			}
			logoPuts++
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>5</statusCode><statusString>Invalid XML Format</statusString><subStatusCode>badXmlFormat</subStatusCode></ResponseStatus>`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	h, pStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(pStr)
	dev := config.Device{
		ID:       "tiandy-580-logo",
		Name:     "TC-C130N-219",
		Vendor:   config.VendorTiandy,
		Host:     h,
		Port:     port,
		Username: tiandyTestUser,
	}
	setDeviceTestCred(&dev, tiandyTestFixtureCred)

	rawCam, err := openTiandyAdapter(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openTiandyAdapter: %v", err)
	}
	defer rawCam.Close()
	cam := rawCam.(*tiandyAdapter)
	ctx := context.Background()

	// 1. GetOSDConfig honors <bLogo>false</bLogo> -> LogoOverlay.Supported=false.
	cfg0, err := cam.GetOSDConfig(ctx, 0)
	if err != nil {
		t.Fatalf("GetOSDConfig: %v", err)
	}
	if cfg0.LogoOverlay.Supported {
		t.Fatalf("expected LogoOverlay.Supported=false when AllCapabilities has <bLogo>false</bLogo>")
	}

	// 2. Saving OSD with unchanged logoOverlayEnabled=false MUST NOT call PUT /Logo at all!
	newName := "Table-01"
	logoOff := false
	cfg1, err := cam.SetOSDConfig(ctx, 0, OSDConfigUpdate{
		ChannelName:        &newName,
		LogoOverlayEnabled: &logoOff,
	})
	if err != nil {
		t.Fatalf("SetOSDConfig with unchanged logoOff failed: %v", err)
	}
	if cfg1.ChannelName != "Table-01" {
		t.Fatalf("ChannelName = %q, want Table-01", cfg1.ChannelName)
	}
	mu.Lock()
	if logoPuts != 0 || osdPuts != 1 {
		mu.Unlock()
		t.Fatalf("expected 0 PUT /Logo and 1 PUT /overlays, got logoPuts=%d osdPuts=%d", logoPuts, osdPuts)
	}
	// 3. Even if camera reports logoCur=true or caller toggles logo while PUT /Logo returns
	// HTTP 200 statusCode=5 badXmlFormat, OSD save MUST complete gracefully without aborting!
	logoCur = true
	mu.Unlock()

	newName2 := "Table-02"
	cfg2, err := cam.SetOSDConfig(ctx, 0, OSDConfigUpdate{
		ChannelName:        &newName2,
		LogoOverlayEnabled: &logoOff,
	})
	if err != nil {
		t.Fatalf("SetOSDConfig must tolerate badXmlFormat on PUT /Logo when disabling/unconfigured: %v", err)
	}
	if cfg2.ChannelName != "Table-02" {
		t.Fatalf("ChannelName = %q, want Table-02", cfg2.ChannelName)
	}
	mu.Lock()
	defer mu.Unlock()
	if logoPuts != 1 || osdPuts != 2 {
		t.Fatalf("expected 1 PUT /Logo (gracefully ignored) and 2 PUT /overlays, got logoPuts=%d osdPuts=%d", logoPuts, osdPuts)
	}
}

func TestTiandySetSecurityConfigHonestSSHAndLockedTelnet(t *testing.T) {
	// Emulates live Tiandy TC-C130N (FW NVSS_V26.2) / TC-C14XN (FW NVSS_V26.1):
	//  - No SSH endpoint/daemon exists.
	//  - PUT /CGI/System/TelnetCtrl replies HTTP 200 statusCode=1 OK, yet GET keeps <enable>false</enable>.
	//  - GET /ISAPI/System/Network/ipFilter starts at enabled=false, permissionType=unset, empty list.
	//  - GET /CGI/System/Network/ProtocolAuthType returns nested <protocolList><protocol> XML.
	var (
		mu             sync.Mutex
		telnetPuts     int
		ipFilterPuts   int
		platformPuts   int
		authPuts       int
		ipFilterEn     = false
		ipFilterPerm   = "unset"
		onvifEn        = true
		cgiEn          = true
		lastIPFilterPM string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		bodyStr := string(b)
		switch r.URL.Path {
		case "/CGI/System/deviceInfo":
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><DeviceInfo><model>TC-C130N</model><deviceName></deviceName></DeviceInfo>`)
		case "/CGI/System/Network/ProtocolAuthType":
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><ProtocolAuthType><protocolList><protocol><name>http</name><digest>true</digest><basic>false</basic></protocol><protocol><name>rtsp</name><digest>true</digest><basic>false</basic></protocol></protocolList></ProtocolAuthType>`)
				return
			}
			authPuts++
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		case "/ISAPI/System/Network/ipFilter":
			if r.Method == http.MethodGet {
				_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><IPFilter><enabled>%t</enabled><permissionType>%s</permissionType><IPFilterAddressList max="16"/></IPFilter>`, ipFilterEn, ipFilterPerm)
				return
			}
			ipFilterPuts++
			ipFilterEn = extractTag(bodyStr, "enabled") == "true"
			ipFilterPerm = extractTag(bodyStr, "permissionType")
			lastIPFilterPM = ipFilterPerm
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		case "/CGI/System/TelnetCtrl":
			if r.Method == http.MethodGet {
				// Hardened firmware always reads back false even after PUT returns 200 OK.
				_, _ = io.WriteString(w, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\r\n<telnetCtrl>\r\n<enable>false</enable>\r\n</telnetCtrl>\r\n")
				return
			}
			telnetPuts++
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		case "/CGI/System/Platform":
			if r.Method == http.MethodGet {
				_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><PlatformList><Platform><platformName>onvif</platformName><enabled>%t</enabled><supportH265>true</supportH265></Platform><Platform><platformName>cgi</platformName><enabled>%t</enabled></Platform></PlatformList>`, onvifEn, cgiEn)
				return
			}
			platformPuts++
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		case "/CGI/ContentMgmt/Storage/Policy":
			_, _ = io.WriteString(w, `<StoragePolicy><overWrite>true</overWrite></StoragePolicy>`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	h, pStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(pStr)
	dev := config.Device{
		ID:       "tiandy-v262-sec",
		Name:     "TC-C130N-219",
		Vendor:   config.VendorTiandy,
		Host:     h,
		Port:     port,
		Username: tiandyTestUser,
	}
	setDeviceTestCred(&dev, tiandyTestFixtureCred)

	rawCam, err := openTiandyAdapter(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openTiandyAdapter: %v", err)
	}
	defer rawCam.Close()
	cam := rawCam.(*tiandyAdapter)
	ctx := context.Background()

	// 1. GetSecurityConfig reads nested ProtocolAuthType cleanly and reports SSHEnabled=false + SSHSupported=false.
	sec0, err := cam.GetSecurityConfig(ctx)
	if err != nil {
		t.Fatalf("GetSecurityConfig: %v", err)
	}
	if sec0.SSHEnabled || sec0.TelnetEnabled || sec0.WebAuth != 1 || sec0.RTSPAuth != 2 {
		t.Fatalf("GetSecurityConfig = %+v, want SSH=false Telnet=false WebAuth=1 RTSPAuth=2", sec0)
	}
	if sec0.SSHSupported == nil || *sec0.SSHSupported {
		t.Fatalf("GetSecurityConfig SSHSupported = %v, want *false", sec0.SSHSupported)
	}

	// 2. Explicitly enabling SSH MUST fail honestly with ErrUnsupported (HTTP 501), NOT silently succeed!
	sshOn := true
	if _, err := cam.SetSecurityConfig(ctx, SecurityConfigUpdate{SSHEnabled: &sshOn}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("SetSecurityConfig(SSHEnabled=true) err = %v, want ErrUnsupported", err)
	}
	mu.Lock()
	if telnetPuts != 0 || ipFilterPuts != 0 || platformPuts != 0 || authPuts != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 PUTs when SSH rejected, got telnet=%d ipf=%d plat=%d auth=%d", telnetPuts, ipFilterPuts, platformPuts, authPuts)
	}
	mu.Unlock()

	// 3. Submitting unchanged UI form (including sshEnabled=false) MUST succeed with ZERO unnecessary PUTs!
	bFalse := false
	bTrue := true
	if _, err := cam.SetSecurityConfig(ctx, SecurityConfigUpdate{
		SSHEnabled:          &bFalse,
		TelnetEnabled:       &bFalse,
		ONVIFEnabled:        &bTrue,
		CGIEnabled:          &bTrue,
		AccessFilterEnabled: &bFalse,
	}); err != nil {
		t.Fatalf("SetSecurityConfig(unchanged UI payload): %v", err)
	}
	mu.Lock()
	if telnetPuts != 0 || ipFilterPuts != 0 || platformPuts != 0 {
		mu.Unlock()
		t.Fatalf("unchanged UI save must skip no-op PUTs, got telnet=%d ipf=%d plat=%d", telnetPuts, ipFilterPuts, platformPuts)
	}
	mu.Unlock()

	// 4. Enabling AccessFilter with sshEnabled=false only PUTs ipFilter (with safe permissionType=deny on empty list).
	secAF, err := cam.SetSecurityConfig(ctx, SecurityConfigUpdate{
		SSHEnabled:          &bFalse,
		TelnetEnabled:       &bFalse,
		ONVIFEnabled:        &bTrue,
		CGIEnabled:          &bTrue,
		AccessFilterEnabled: &bTrue,
	})
	if err != nil {
		t.Fatalf("SetSecurityConfig(AccessFilter=true): %v", err)
	}
	if secAF.AccessFilterEnabled == nil || !*secAF.AccessFilterEnabled {
		t.Fatalf("expected AccessFilterEnabled=true after save, got %+v", secAF)
	}
	mu.Lock()
	if ipFilterPuts != 1 || lastIPFilterPM != "deny" || telnetPuts != 0 || platformPuts != 0 {
		mu.Unlock()
		t.Fatalf("expected 1 ipFilter PUT (deny), got ipf=%d perm=%q telnet=%d plat=%d", ipFilterPuts, lastIPFilterPM, telnetPuts, platformPuts)
	}
	mu.Unlock()

	// 5. Enabling Telnet on hardened firmware that returns 200 OK yet reads back enable=false
	// MUST return honest ErrUnsupported instead of silently succeeding with TelnetEnabled=false!
	if _, err := cam.SetSecurityConfig(ctx, SecurityConfigUpdate{TelnetEnabled: &bTrue}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("SetSecurityConfig(TelnetEnabled=true on locked firmware) err = %v, want ErrUnsupported", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if telnetPuts != 1 {
		t.Fatalf("expected 1 PUT /TelnetCtrl before read-back detected lockout, got %d", telnetPuts)
	}
}

// TestTiandyPrivacyMask_CoordScalingAndValidation verifies canonical 704x576 <->
// Tiandy native 0..10000 coordinate scaling, multi-zone save/delete, native
// 0..10000 passthrough, disable/clear, and ErrInvalidParam bounds checks.
func TestTiandyPrivacyMask_CoordScalingAndValidation(t *testing.T) {
	mock := newTiandyMockDevice(false, false)
	mock.privEnabled = false
	mock.privZones = ""
	srv := httptest.NewServer(http.HandlerFunc(mock.serveHTTP))
	defer srv.Close()

	h, pStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(pStr)
	dev := config.Device{
		ID:       "tiandy-pm-219",
		Name:     "Cam PM",
		Vendor:   config.VendorTiandy,
		Host:     h,
		Port:     port,
		Username: tiandyTestUser,
	}
	setDeviceTestCred(&dev, tiandyTestFixtureCred)

	raw, err := openTiandyAdapter(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openTiandyAdapter: %v", err)
	}
	defer raw.Close()
	pmDev := raw.(PrivacyMaskManager)
	ctx := context.Background()

	// 1. Initial empty state reports canonical 704x576 canvas and MaxZones=4.
	pm0, err := pmDev.GetPrivacyMask(ctx, 0)
	if err != nil || pm0.Enabled || pm0.CanvasW != 704 || pm0.CanvasH != 576 || pm0.MaxZones != 4 || len(pm0.Zones) != 0 {
		t.Fatalf("initial GetPrivacyMask = %+v err=%v", pm0, err)
	}

	// 2. Save 2 zones in canonical 704x576 -> stored on wire as 0..10000 2-point XML and round-trips losslessly.
	en := true
	zones2 := []PrivacyMaskZone{
		{X: 35, Y: 29, W: 282, H: 173},
		{X: 422, Y: 346, W: 211, H: 173},
	}
	pm2, err := pmDev.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &en, Zones: &zones2})
	if err != nil || !pm2.Enabled || len(pm2.Zones) != 2 {
		t.Fatalf("SetPrivacyMask(2 zones) = %+v err=%v", pm2, err)
	}
	for i, want := range zones2 {
		if pm2.Zones[i] != want {
			t.Errorf("zone[%d] = %+v, want %+v", i, pm2.Zones[i], want)
		}
	}
	mock.mu.Lock()
	wire2 := mock.privZones
	mock.mu.Unlock()
	if !strings.Contains(wire2, "<positionX>497</positionX>") || !strings.Contains(wire2, "<positionX>4503</positionX>") {
		t.Errorf("expected scaled 0..10000 coordinates on wire, got: %s", wire2)
	}

	// 3. Delete zone 2 -> only zone 1 survives.
	zones1 := []PrivacyMaskZone{{X: 70, Y: 58, W: 200, H: 150}}
	pm1, err := pmDev.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &en, Zones: &zones1})
	if err != nil || !pm1.Enabled || len(pm1.Zones) != 1 || pm1.Zones[0] != zones1[0] {
		t.Fatalf("SetPrivacyMask(1 zone) = %+v err=%v", pm1, err)
	}

	// 4. Native 0..10000 passthrough (caller supplies >704/>576) scales cleanly on read-back.
	nativeZones := []PrivacyMaskZone{{X: 1000, Y: 1000, W: 4000, H: 4000}}
	pmNat, err := pmDev.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &en, Zones: &nativeZones})
	if err != nil || !pmNat.Enabled || len(pmNat.Zones) != 1 {
		t.Fatalf("SetPrivacyMask(native 10000) = %+v err=%v", pmNat, err)
	}
	if pmNat.Zones[0].X != 70 || pmNat.Zones[0].Y != 58 || pmNat.Zones[0].W != 282 || pmNat.Zones[0].H != 230 {
		t.Errorf("native 10000 read-back = %+v, want {70 58 282 230}", pmNat.Zones[0])
	}

	// 5. Disable -> clears device zones cleanly.
	dis := false
	pmOff, err := pmDev.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &dis})
	if err != nil || pmOff.Enabled || len(pmOff.Zones) != 0 {
		t.Fatalf("SetPrivacyMask(disable) = %+v err=%v", pmOff, err)
	}

	// 6. Validation guards: >4 zones or >10000 bounds return ErrInvalidParam.
	tooMany := make([]PrivacyMaskZone, 5)
	for i := range tooMany {
		tooMany[i] = PrivacyMaskZone{X: 10, Y: 10, W: 50, H: 50}
	}
	if _, err := pmDev.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &en, Zones: &tooMany}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for 5 zones, got %v", err)
	}
	outOfBounds := []PrivacyMaskZone{{X: 9000, Y: 1000, W: 2000, H: 1000}}
	if _, err := pmDev.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &en, Zones: &outOfBounds}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for x+w>10000, got %v", err)
	}
}
