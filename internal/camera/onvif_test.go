package camera

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

const (
	onvifTestFixtureUser = "admin"
	onvifTestFixtureCred = "fixture-onvif-token-77"
	onvifTestAltCred     = "fixture-onvif-updated-66"
)

func onvifTestSOAPOK(inner string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>` + inner + `</s:Body></s:Envelope>`
}

func onvifTestSOAPFault(subcode, reason string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>%s</s:Value></s:Subcode></s:Code><s:Reason><s:Text xml:lang="en">%s</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`, subcode, reason)
}

func onvifTestJPEG() []byte {
	buf := make([]byte, 512)
	buf[0], buf[1], buf[2], buf[3] = 0xff, 0xd8, 0xff, 0xe0
	buf[len(buf)-2], buf[len(buf)-1] = 0xff, 0xd9
	return buf
}

func openONVIFTestCam(t *testing.T, srv *httptest.Server, user, cred string) *onvifCamera {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse mock URL: %v", err)
	}
	port, _ := strconv.Atoi(u.Port())
	dev := config.Device{
		ID:       u.Host,
		Name:     "ONVIF Test Cam",
		Host:     u.Hostname(),
		Port:     port,
		Username: user,
	}
	dev.Password = cred
	cam, err := openONVIF(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openONVIF: %v", err)
	}
	t.Cleanup(func() { _ = cam.Close() })
	return cam
}

func TestONVIFCameraCompileTimeInterfaces(t *testing.T) {
	var cam any = (*onvifCamera)(nil)
	checks := []struct {
		name string
		ok   bool
	}{
		{"Camera", func() bool { _, ok := cam.(Camera); return ok }()},
		{"FPSSettings", func() bool { _, ok := cam.(FPSSettings); return ok }()},
		{"DeviceIdentity", func() bool { _, ok := cam.(DeviceIdentity); return ok }()},
		{"PictureSettings", func() bool { _, ok := cam.(PictureSettings); return ok }()},
		{"NetworkSettings", func() bool { _, ok := cam.(NetworkSettings); return ok }()},
		{"Rebooter", func() bool { _, ok := cam.(Rebooter); return ok }()},
		{"DeviceTimeConfig", func() bool { _, ok := cam.(DeviceTimeConfig); return ok }()},
		{"PTZControl", func() bool { _, ok := cam.(PTZControl); return ok }()},
		{"Recorder", func() bool { _, ok := cam.(Recorder); return ok }()},
		{"RemoteDeviceLister", func() bool { _, ok := cam.(RemoteDeviceLister); return ok }()},
		{"HikAudioManager", func() bool { _, ok := cam.(HikAudioManager); return ok }()},
		{"OSDConfigManager", func() bool { _, ok := cam.(OSDConfigManager); return ok }()},
		{"PrivacyMaskManager", func() bool { _, ok := cam.(PrivacyMaskManager); return ok }()},
		{"NetworkAdvancedManager", func() bool { _, ok := cam.(NetworkAdvancedManager); return ok }()},
		{"SecurityManager", func() bool { _, ok := cam.(SecurityManager); return ok }()},
		{"ZoneDSTManager", func() bool { _, ok := cam.(ZoneDSTManager); return ok }()},
		{"CapabilitiesManager", func() bool { _, ok := cam.(CapabilitiesManager); return ok }()},
		{"PTZPresetManager", func() bool { _, ok := cam.(PTZPresetManager); return ok }()},
		{"UsersSessionsManager", func() bool { _, ok := cam.(UsersSessionsManager); return ok }()},
		{"NVRChannelManager", func() bool { _, ok := cam.(NVRChannelManager); return ok }()},
		{"SystemTelemetryDevice", func() bool { _, ok := cam.(SystemTelemetryDevice); return ok }()},
	}
	for _, c := range checks {
		if !c.ok {
			t.Fatalf("*onvifCamera does not implement %s", c.name)
		}
	}
}

func TestONVIFCameraHeroSpeedEndToEnd(t *testing.T) {
	jpeg := onvifTestJPEG()
	var mu sync.Mutex
	curEnc := "H264"
	curW, curH := 1920, 1080
	curFPS := 20
	curGOP := 40
	curBitrate := 2048
	curCBR := true
	curAudio := "PCMU"
	curBright := 128
	curContrast := 128
	curSat := 128
	curSharp := 64
	curIRCut := "AUTO"
	curWDRMode := "ON"
	curWDRLevel := 50
	curPlainOSD := ""
	curHostname := "hiviz4"
	curTZ := "CST-7"
	curDST := false
	curNTP := "time.windows.com"
	curIP := "192.168.77.146"
	curMTU := 1500
	curRTSPPort := 554
	users := []struct{ name, level string }{{"admin", "Administrator"}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/snap.jpg" {
			u, p, ok := r.BasicAuth()
			if !ok || u != onvifTestFixtureUser || p != onvifTestFixtureCred {
				w.Header().Set("WWW-Authenticate", `Basic realm="HeroSpeed"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Write(jpeg)
			return
		}
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(txt, "GetSystemDateAndTime"):
			now := time.Now().UTC().Add(30 * time.Second)
			loc := now.Add(7 * time.Hour)
			fmt.Fprintf(w, onvifTestSOAPOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime>`+
				`<tt:DateTimeType>NTP</tt:DateTimeType><tt:DaylightSavings>%t</tt:DaylightSavings>`+
				`<tt:TimeZone><tt:TZ>%s</tt:TZ></tt:TimeZone>`+
				`<tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime>`+
				`<tt:LocalDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:LocalDateTime>`+
				`</tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`),
				curDST, curTZ,
				now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day(),
				loc.Hour(), loc.Minute(), loc.Second(), loc.Year(), int(loc.Month()), loc.Day())
		case strings.Contains(txt, "SetSystemDateAndTime"):
			if strings.Contains(txt, "<tds:DaylightSavings>true</tds:DaylightSavings>") {
				curDST = true
			} else if strings.Contains(txt, "<tds:DaylightSavings>false</tds:DaylightSavings>") {
				curDST = false
			}
			if idx := strings.Index(txt, "<tt:TZ>"); idx >= 0 {
				rest := txt[idx+len("<tt:TZ>"):]
				if end := strings.Index(rest, "</tt:TZ>"); end >= 0 {
					curTZ = rest[:end]
				}
			}
			w.Write([]byte(onvifTestSOAPOK(`<tds:SetSystemDateAndTimeResponse/>`)))
		case strings.Contains(txt, "GetServices"):
			w.Write([]byte(onvifTestSOAPOK(`<tds:GetServicesResponse>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/device/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.146/onvif</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.146/onvif</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.146/onvif</tds:XAddr><tds:Capabilities2><tr2:Capabilities2 SnapshotUri="true" OSD="true" Mask="false"/></tds:Capabilities2></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/imaging/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.146:/onvif</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/ptz/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.146/onvif</tds:XAddr></tds:Service>` +
				`</tds:GetServicesResponse>`)))
		case strings.Contains(txt, "GetDeviceInformation"):
			w.Write([]byte(onvifTestSOAPOK(`<tds:GetDeviceInformationResponse><tds:Manufacturer>HeroSpeed</tds:Manufacturer><tds:Model>HI-I212S20P-V1</tds:Model><tds:FirmwareVersion>9.1.51.5</tds:FirmwareVersion><tds:SerialNumber>HS-SN-146</tds:SerialNumber><tds:HardwareId>3516EV200</tds:HardwareId></tds:GetDeviceInformationResponse>`)))
		case strings.Contains(txt, "tr2:GetProfiles"):
			fmt.Fprintf(w, onvifTestSOAPOK(`<tr2:GetProfilesResponse>`+
				`<tr2:Profiles token=%q><tr2:Name>main</tr2:Name><tr2:Configurations>`+
				`<tr2:VideoSource token=%q><tt:SourceToken>VideoStream</tt:SourceToken></tr2:VideoSource>`+
				`<tr2:VideoEncoder token=%q GovLength="%d" Profile="Main"><tt:Name>main</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution><tt:RateControl ConstantBitRate="%t"><tt:FrameRateLimit>%d</tt:FrameRateLimit><tt:BitrateLimit>%d</tt:BitrateLimit></tt:RateControl></tr2:VideoEncoder>`+
				`<tr2:AudioEncoder token=%q><tt:Name>audio</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Bitrate>64</tt:Bitrate><tt:SampleRate>8</tt:SampleRate></tr2:AudioEncoder>`+
				`<tr2:PTZ token="ptz_tok"><tt:NodeToken>node_1</tt:NodeToken></tr2:PTZ>`+
				`</tr2:Configurations></tr2:Profiles>`+
				`</tr2:GetProfilesResponse>`),
				"mainStream_Profile_Token", "VideoStream_Config_Token", "mainVideoStream_Encoder_Token",
				curGOP, curEnc, curW, curH, curCBR, curFPS, curBitrate, "AudioStream_Encoder_Token", curAudio)
		case strings.Contains(txt, "GetVideoEncoderConfigurationOptions"):
			w.Write([]byte(onvifTestSOAPOK(`<tr2:GetVideoEncoderConfigurationOptionsResponse>` +
				`<tr2:Options GovLengthRange="1 125" FrameRatesSupported="25 20 15" ProfilesSupported="Main High" ConstantBitRateSupported="true"><tt:Encoding>H264</tt:Encoding><tt:ResolutionsAvailable><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:ResolutionsAvailable><tt:ResolutionsAvailable><tt:Width>1280</tt:Width><tt:Height>720</tt:Height></tt:ResolutionsAvailable><tt:BitrateRange><tt:Min>64</tt:Min><tt:Max>8192</tt:Max></tt:BitrateRange></tr2:Options>` +
				`<tr2:Options GovLengthRange="1 400" FrameRatesSupported="25 20 15" ProfilesSupported="Main" ConstantBitRateSupported="true"><tt:Encoding>H265</tt:Encoding><tt:ResolutionsAvailable><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:ResolutionsAvailable><tt:BitrateRange><tt:Min>64</tt:Min><tt:Max>8192</tt:Max></tt:BitrateRange></tr2:Options>` +
				`</tr2:GetVideoEncoderConfigurationOptionsResponse>`)))
		case strings.Contains(txt, "SetVideoEncoderConfiguration"):
			if strings.Contains(txt, "<tt:Encoding>H265</tt:Encoding>") {
				curEnc = "H265"
			}
			if strings.Contains(txt, "<tt:Width>1280</tt:Width>") {
				curW, curH = 1280, 720
			}
			if strings.Contains(txt, "<tt:FrameRateLimit>25</tt:FrameRateLimit>") {
				curFPS = 25
			}
			if strings.Contains(txt, `GovLength="50"`) {
				curGOP = 50
			}
			if strings.Contains(txt, "<tt:BitrateLimit>4096</tt:BitrateLimit>") {
				curBitrate = 4096
			}
			if strings.Contains(txt, `ConstantBitRate="false"`) {
				curCBR = false
			}
			w.Write([]byte(onvifTestSOAPOK(`<tr2:SetVideoEncoderConfigurationResponse/>`)))
		case strings.Contains(txt, "GetAudioEncoderConfigurations"):
			fmt.Fprintf(w, onvifTestSOAPOK(`<tr2:GetAudioEncoderConfigurationsResponse><tr2:Configurations token=%q><tt:Name>audio</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Bitrate>64</tt:Bitrate><tt:SampleRate>8</tt:SampleRate></tr2:Configurations></tr2:GetAudioEncoderConfigurationsResponse>`), "AudioStream_Encoder_Token", curAudio)
		case strings.Contains(txt, "SetAudioEncoderConfiguration"):
			if strings.Contains(txt, "<tt:Encoding>PCMA</tt:Encoding>") {
				curAudio = "PCMA"
			} else if strings.Contains(txt, "<tt:Encoding>AAC</tt:Encoding>") {
				curAudio = "AAC"
			}
			w.Write([]byte(onvifTestSOAPOK(`<tr2:SetAudioEncoderConfigurationResponse/>`)))
		case strings.Contains(txt, "GetAudioEncoderConfigurationOptions"):
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(onvifTestSOAPFault("ter:ActionNotSupported", "no audio options")))
		case strings.Contains(txt, "GetSnapshotUri"):
			w.Write([]byte(onvifTestSOAPOK(`<tr2:GetSnapshotUriResponse><tr2:Uri>http://192.168.77.146:80/snap.jpg</tr2:Uri></tr2:GetSnapshotUriResponse>`)))
		case strings.Contains(txt, "GetStreamUri"):
			w.Write([]byte(onvifTestSOAPOK(`<tr2:GetStreamUriResponse><tr2:Uri>rtsp://192.168.77.146:80/0</tr2:Uri></tr2:GetStreamUriResponse>`)))
		case strings.Contains(txt, "GetImagingSettings"):
			fmt.Fprintf(w, onvifTestSOAPOK(`<timg:GetImagingSettingsResponse><timg:ImagingSettings><tt:Brightness>%d</tt:Brightness><tt:ColorSaturation>%d</tt:ColorSaturation><tt:Contrast>%d</tt:Contrast><tt:Sharpness>%d</tt:Sharpness><tt:IrCutFilter>%s</tt:IrCutFilter><tt:WideDynamicRange><tt:Mode>%s</tt:Mode><tt:Level>%d</tt:Level></tt:WideDynamicRange></timg:ImagingSettings></timg:GetImagingSettingsResponse>`),
				curBright, curSat, curContrast, curSharp, curIRCut, curWDRMode, curWDRLevel)
		case strings.Contains(txt, "timg:GetOptions"):
			w.Write([]byte(onvifTestSOAPOK(`<timg:GetOptionsResponse><timg:ImagingOptions><tt:Brightness><tt:Min>0</tt:Min><tt:Max>255</tt:Max></tt:Brightness><tt:ColorSaturation><tt:Min>0</tt:Min><tt:Max>255</tt:Max></tt:ColorSaturation><tt:Contrast><tt:Min>0</tt:Min><tt:Max>255</tt:Max></tt:Contrast><tt:Sharpness><tt:Min>0</tt:Min><tt:Max>255</tt:Max></tt:Sharpness><tt:IrCutFilterModes>ON</tt:IrCutFilterModes><tt:IrCutFilterModes>OFF</tt:IrCutFilterModes><tt:IrCutFilterModes>AUTO</tt:IrCutFilterModes><tt:WideDynamicRange><tt:Mode>OFF</tt:Mode><tt:Mode>ON</tt:Mode><tt:Level><tt:Min>0</tt:Min><tt:Max>100</tt:Max></tt:Level></tt:WideDynamicRange></timg:ImagingOptions></timg:GetOptionsResponse>`)))
		case strings.Contains(txt, "SetImagingSettings"):
			if idx := strings.Index(txt, "<tt:Brightness>"); idx >= 0 {
				rest := txt[idx+len("<tt:Brightness>"):]
				if end := strings.Index(rest, "</tt:Brightness>"); end >= 0 {
					curBright, _ = strconv.Atoi(rest[:end])
				}
			}
			if strings.Contains(txt, "<tt:IrCutFilter>OFF</tt:IrCutFilter>") {
				curIRCut = "OFF"
			}
			w.Write([]byte(onvifTestSOAPOK(`<timg:SetImagingSettingsResponse/>`)))
		case strings.Contains(txt, "GetOSDOptions"):
			w.Write([]byte(onvifTestSOAPOK(`<tr2:GetOSDOptionsResponse><tr2:OSDOptions><tt:MaximumNumberOfOSDs Total="9" PlainText="4" DateAndTime="1"/></tr2:OSDOptions></tr2:GetOSDOptionsResponse>`)))
		case strings.Contains(txt, "GetOSDs"):
			extra := ""
			if curPlainOSD != "" {
				extra = fmt.Sprintf(`<tr2:OSDs token="Plain1"><tt:VideoSourceConfigurationToken>VideoStream_Config_Token</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type><tt:Position><tt:Type>Custom</tt:Type><tt:Pos x="-0.5" y="0.5"/></tt:Position><tt:TextString><tt:Type>Plain</tt:Type><tt:PlainText>%s</tt:PlainText></tt:TextString></tr2:OSDs>`, curPlainOSD)
			}
			w.Write([]byte(onvifTestSOAPOK(`<tr2:GetOSDsResponse><tr2:OSDs token="OsdToken"><tt:VideoSourceConfigurationToken>VideoStream_Config_Token</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type><tt:Position><tt:Type>UpperLeft</tt:Type></tt:Position><tt:TextString><tt:Type>DateAndTime</tt:Type><tt:DateFormat>yyyy-MM-dd</tt:DateFormat><tt:TimeFormat>HH:mm:ss</tt:TimeFormat></tt:TextString></tr2:OSDs>` + extra + `</tr2:GetOSDsResponse>`)))
		case strings.Contains(txt, "CreateOSD"), strings.Contains(txt, "SetOSD"):
			if idx := strings.Index(txt, "<tt:PlainText>"); idx >= 0 {
				rest := txt[idx+len("<tt:PlainText>"):]
				if end := strings.Index(rest, "</tt:PlainText>"); end >= 0 {
					curPlainOSD = rest[:end]
				}
			}
			if strings.Contains(txt, "CreateOSD") {
				w.Write([]byte(onvifTestSOAPOK(`<tr2:CreateOSDResponse><tr2:OSDToken>Plain1</tr2:OSDToken></tr2:CreateOSDResponse>`)))
			} else {
				w.Write([]byte(onvifTestSOAPOK(`<tr2:SetOSDResponse/>`)))
			}
		case strings.Contains(txt, "GetNTP"):
			fmt.Fprintf(w, onvifTestSOAPOK(`<tds:GetNTPResponse><tds:NTPInformation><tt:FromDHCP>false</tt:FromDHCP><tt:NTPManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>%s</tt:IPv4Address></tt:NTPManual></tds:NTPInformation></tds:GetNTPResponse>`), curNTP)
		case strings.Contains(txt, "SetNTP"):
			if idx := strings.Index(txt, "<tt:DNSname>"); idx >= 0 {
				rest := txt[idx+len("<tt:DNSname>"):]
				if end := strings.Index(rest, "</tt:DNSname>"); end >= 0 {
					curNTP = rest[:end]
				}
			}
			w.Write([]byte(onvifTestSOAPOK(`<tds:SetNTPResponse/>`)))
		case strings.Contains(txt, "GetNetworkInterfaces"):
			fmt.Fprintf(w, onvifTestSOAPOK(`<tds:GetNetworkInterfacesResponse><tds:NetworkInterfaces token="eth0"><tt:Enabled>true</tt:Enabled><tt:Info><tt:Name>eth0</tt:Name><tt:HwAddress>2C:6F:51:AA:BB:CC</tt:HwAddress><tt:MTU>%d</tt:MTU></tt:Info><tt:IPv4><tt:Enabled>true</tt:Enabled><tt:Config><tt:Manual><tt:Address>%s</tt:Address><tt:PrefixLength>24</tt:PrefixLength></tt:Manual><tt:DHCP>false</tt:DHCP></tt:Config></tt:IPv4></tds:NetworkInterfaces></tds:GetNetworkInterfacesResponse>`), curMTU, curIP)
		case strings.Contains(txt, "SetNetworkInterfaces"):
			if idx := strings.Index(txt, "<tt:Address>"); idx >= 0 {
				rest := txt[idx+len("<tt:Address>"):]
				if end := strings.Index(rest, "</tt:Address>"); end >= 0 {
					curIP = rest[:end]
				}
			}
			if idx := strings.Index(txt, "<tt:MTU>"); idx >= 0 {
				rest := txt[idx+len("<tt:MTU>"):]
				if end := strings.Index(rest, "</tt:MTU>"); end >= 0 {
					curMTU, _ = strconv.Atoi(rest[:end])
				}
			}
			w.Write([]byte(onvifTestSOAPOK(`<tds:SetNetworkInterfacesResponse><tds:RebootNeeded>false</tds:RebootNeeded></tds:SetNetworkInterfacesResponse>`)))
		case strings.Contains(txt, "GetDNS"):
			w.Write([]byte(onvifTestSOAPOK(`<tds:GetDNSResponse><tds:DNSInformation><tt:FromDHCP>false</tt:FromDHCP><tt:DNSManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>8.8.8.8</tt:IPv4Address></tt:DNSManual></tds:DNSInformation></tds:GetDNSResponse>`)))
		case strings.Contains(txt, "SetDNS"):
			w.Write([]byte(onvifTestSOAPOK(`<tds:SetDNSResponse/>`)))
		case strings.Contains(txt, "GetNetworkDefaultGateway"):
			w.Write([]byte(onvifTestSOAPOK(`<tds:GetNetworkDefaultGatewayResponse><tds:NetworkGateway><tt:IPv4Address>192.168.77.1</tt:IPv4Address></tds:NetworkGateway></tds:GetNetworkDefaultGatewayResponse>`)))
		case strings.Contains(txt, "SetNetworkDefaultGateway"):
			w.Write([]byte(onvifTestSOAPOK(`<tds:SetNetworkDefaultGatewayResponse/>`)))
		case strings.Contains(txt, "GetNetworkProtocols"):
			fmt.Fprintf(w, onvifTestSOAPOK(`<tds:GetNetworkProtocolsResponse><tds:NetworkProtocols><tt:Name>HTTP</tt:Name><tt:Enabled>true</tt:Enabled><tt:Port>80</tt:Port></tds:NetworkProtocols><tds:NetworkProtocols><tt:Name>RTSP</tt:Name><tt:Enabled>true</tt:Enabled><tt:Port>%d</tt:Port></tds:NetworkProtocols></tds:GetNetworkProtocolsResponse>`), curRTSPPort)
		case strings.Contains(txt, "SetNetworkProtocols"):
			if strings.Contains(txt, "<tt:Port>8554</tt:Port>") {
				curRTSPPort = 8554
			}
			w.Write([]byte(onvifTestSOAPOK(`<tds:SetNetworkProtocolsResponse/>`)))
		case strings.Contains(txt, "GetHostname"):
			fmt.Fprintf(w, onvifTestSOAPOK(`<tds:GetHostnameResponse><tds:HostnameInformation><tt:Name>%s</tt:Name></tds:HostnameInformation></tds:GetHostnameResponse>`), curHostname)
		case strings.Contains(txt, "SetHostname"):
			if idx := strings.Index(txt, "<tds:Name>"); idx >= 0 {
				rest := txt[idx+len("<tds:Name>"):]
				if end := strings.Index(rest, "</tds:Name>"); end >= 0 {
					curHostname = rest[:end]
				}
			}
			w.Write([]byte(onvifTestSOAPOK(`<tds:SetHostnameResponse/>`)))
		case strings.Contains(txt, "GetUsers"):
			var ub strings.Builder
			ub.WriteString(`<tds:GetUsersResponse>`)
			for _, u := range users {
				fmt.Fprintf(&ub, `<tds:User><tt:Username>%s</tt:Username><tt:UserLevel>%s</tt:UserLevel></tds:User>`, u.name, u.level)
			}
			ub.WriteString(`</tds:GetUsersResponse>`)
			w.Write([]byte(onvifTestSOAPOK(ub.String())))
		case strings.Contains(txt, "CreateUsers"):
			users = append(users, struct{ name, level string }{"viewer2", "User"})
			w.Write([]byte(onvifTestSOAPOK(`<tds:CreateUsersResponse/>`)))
		case strings.Contains(txt, "SetUser"):
			w.Write([]byte(onvifTestSOAPOK(`<tds:SetUserResponse/>`)))
		case strings.Contains(txt, "DeleteUsers"):
			users = users[:1]
			w.Write([]byte(onvifTestSOAPOK(`<tds:DeleteUsersResponse/>`)))
		case strings.Contains(txt, "SystemReboot"):
			w.Write([]byte(onvifTestSOAPOK(`<tds:SystemRebootResponse><tds:Message>OK</tds:Message></tds:SystemRebootResponse>`)))
		case strings.Contains(txt, "GetNodes"):
			w.Write([]byte(onvifTestSOAPOK(`<tptz:GetNodesResponse><tptz:PTZNode token="node_1"><tt:MaximumNumberOfPresets>128</tt:MaximumNumberOfPresets></tptz:PTZNode></tptz:GetNodesResponse>`)))
		case strings.Contains(txt, "GetPresets"):
			w.Write([]byte(onvifTestSOAPOK(`<tptz:GetPresetsResponse>` +
				`<tptz:Preset token="preset0"><tt:Name>Nousd0</tt:Name><tt:PTZPosition><tt:PanTilt x="-1" y="-1"/></tt:PTZPosition></tptz:Preset>` +
				`<tptz:Preset token="preset5"><tt:Name>Lobby</tt:Name><tt:PTZPosition><tt:PanTilt x="0.3" y="0.1"/></tt:PTZPosition></tptz:Preset>` +
				`</tptz:GetPresetsResponse>`)))
		case strings.Contains(txt, "ContinuousMove"), strings.Contains(txt, "Stop"), strings.Contains(txt, "GotoPreset"), strings.Contains(txt, "SetPreset"), strings.Contains(txt, "RemovePreset"):
			w.Write([]byte(onvifTestSOAPOK(`<tptz:OK/>`)))
		default:
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(onvifTestSOAPFault("ter:ActionNotSupported", "unhandled")))
		}
	}))
	defer srv.Close()

	cam := openONVIFTestCam(t, srv, onvifTestFixtureUser, onvifTestFixtureCred)
	ctx := context.Background()

	// 1. Identity & Telemetry
	sn, err := cam.GetSerialNumber(ctx)
	if err != nil || sn != "HS-SN-146" {
		t.Fatalf("GetSerialNumber: %q err=%v", sn, err)
	}
	tel, err := cam.GetSystemTelemetry(ctx)
	if err != nil || tel.SerialNumber != "HS-SN-146" || !tel.HasRTC || !strings.Contains(tel.DeviceType, "HeroSpeed") {
		t.Fatalf("GetSystemTelemetry: %+v err=%v", tel, err)
	}

	// 2. Probe + FPS Capability + Apply (Codec, Resolution, FPS, GOP, Bitrate, Audio, OSD)
	streams, err := cam.Probe(ctx)
	if err != nil || len(streams) != 1 || streams[0].Width != 1920 || streams[0].AudioCodec != "G.711U" {
		t.Fatalf("Probe: %+v err=%v", streams, err)
	}
	fpsCap, err := cam.GetFPSCapability(ctx, 0, 0, 1920, 1080, "H.265")
	if err != nil || fpsCap.MaxFPS != 25 || fpsCap.Source != "capability" {
		t.Fatalf("GetFPSCapability: %+v err=%v", fpsCap, err)
	}
	results := cam.Apply(ctx, Profile{
		SetCodec:      true,
		Codec:         "H.265",
		SetResolution: true,
		Width:         1280,
		Height:        720,
		SetFPS:        true,
		FPS:           25,
		SetGOP:        true,
		GOP:           50,
		SetBitrate:    true,
		Bitrate:       4096,
		BitrateMode:   "VBR",
		SetSmartCodec: true,
		SmartCodec:    true,
		SetAudioAAC:   true,
		SetOSD:        true,
		OSDLines:      []string{"{name} Front"},
	}, nil)
	for _, r := range results {
		if !r.OK {
			t.Fatalf("Apply step %q failed: %s (%s)", r.Step, r.Err, r.Detail)
		}
	}

	// 3. Snapshot (Basic auth) + StreamURI
	img, err := cam.Snapshot(ctx, 0, 0)
	if err != nil || !bytes.Equal(img, jpeg) {
		t.Fatalf("Snapshot: len=%d err=%v", len(img), err)
	}
	rtspURI, err := cam.StreamURI(ctx, 0, 0)
	if err != nil || !strings.HasSuffix(rtspURI, ":80/0") {
		t.Fatalf("StreamURI: %q err=%v", rtspURI, err)
	}

	// 4. ChannelInfo / OSDConfigManager (PlainText created via CreateOSD)
	name, lines, _, osdSup, err := cam.ChannelInfo(ctx, 0)
	if err != nil || !osdSup || name != "ONVIF Test Cam Front" || len(lines) != 1 {
		t.Fatalf("ChannelInfo: name=%q lines=%v sup=%v err=%v", name, lines, osdSup, err)
	}
	newName := "Gate 04"
	osdCfg, err := cam.SetOSDConfig(ctx, 0, OSDConfigUpdate{ChannelName: &newName})
	if err != nil || osdCfg.ChannelName != "Gate 04" || !osdCfg.ShowDateTime {
		t.Fatalf("SetOSDConfig: %+v err=%v", osdCfg, err)
	}

	// 5. PictureSettings auto-scaling (native 0..255 <-> canonical 0..100)
	col, opts, err := cam.GetPicture(ctx, 0)
	if err != nil || col["Brightness"] != 50 || opts["WDREnable"] != 1 {
		t.Fatalf("GetPicture: col=%v opts=%v err=%v", col, opts, err)
	}
	col2, opts2, err := cam.SetPicture(ctx, 0, map[string]any{"Brightness": 75}, map[string]any{"DayNightColor": 2})
	if err != nil || col2["Brightness"] != 75 || opts2["DayNightColor"] != 2 {
		t.Fatalf("SetPicture: col=%v opts=%v err=%v", col2, opts2, err)
	}
	pCaps, err := cam.GetPictureCaps(ctx, 0)
	if err != nil || pCaps["colorMax"] != 100 || pCaps["nativeColorMax"] != 255 || pCaps["WDREnable"] != "true" {
		t.Fatalf("GetPictureCaps: %v err=%v", pCaps, err)
	}

	// 6. Audio (HikAudioManager)
	aud, err := cam.GetHikAudio(ctx, 0)
	if err != nil || aud.Vendor != "onvif" || aud.MainAudioCodec != "AAC" {
		t.Fatalf("GetHikAudio: %+v err=%v", aud, err)
	}
	g711a := "G.711A"
	aud2, err := cam.SetHikAudio(ctx, 0, HikAudioUpdate{MainAudioCodec: &g711a})
	if err != nil || aud2.MainAudioCodec != "G.711A" {
		t.Fatalf("SetHikAudio: %+v err=%v", aud2, err)
	}

	// 7. NetworkSettings + WiFi ErrUnsupported + NetworkAdvancedManager
	netCfg, err := cam.GetNetworkConfig(ctx)
	if err != nil || netCfg.DefaultInterface != "eth0" || netCfg.Interfaces["eth0"]["IPAddress"] != "192.168.77.146" {
		t.Fatalf("GetNetworkConfig: %+v err=%v", netCfg, err)
	}
	if err := cam.SetStaticIP(ctx, "eth0", false, "192.168.77.150", "255.255.255.0", "192.168.77.1", []string{"1.1.1.1"}); err != nil {
		t.Fatalf("SetStaticIP: %v", err)
	}
	if _, err := cam.GetWiFiConfig(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for GetWiFiConfig, got %v", err)
	}
	newPort := 8554
	newMTU := 1400
	adv, rb, err := cam.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{RTSPPort: &newPort, MTU: &newMTU})
	if err != nil || !rb || adv.RTSPPort != 8554 || adv.MTU != 1400 {
		t.Fatalf("SetNetworkAdvanced: adv=%+v rb=%v err=%v", adv, rb, err)
	}

	// 8. DeviceTimeConfig & ZoneDSTManager
	tc, err := cam.GetTimeConfig(ctx)
	if err != nil || !tc.NTPEnable || tc.NTPAddress != "time.windows.com" || tc.TimeZone != 7 {
		t.Fatalf("GetTimeConfig: %+v err=%v", tc, err)
	}
	if err := cam.SetTimeConfig(ctx, dahua.TimeConfig{NTPEnable: true, NTPAddress: "pool.ntp.org", TimeZone: 7}); err != nil {
		t.Fatalf("SetTimeConfig: %v", err)
	}
	tzIdx := 8
	dstOn := true
	zd, err := cam.SetZoneAndDST(ctx, ZoneAndDSTUpdate{TimezoneIndex: &tzIdx, DSTEnabled: &dstOn})
	if err != nil || zd.TimezoneIndex != 8 || !zd.DSTEnabled {
		t.Fatalf("SetZoneAndDST: %+v err=%v", zd, err)
	}

	// 9. SecurityManager
	secName := "cam-yard"
	sec, err := cam.SetSecurityConfig(ctx, SecurityConfigUpdate{DeviceName: &secName})
	if err != nil || sec.DeviceName != "cam-yard" || sec.ONVIFEnabled == nil || !*sec.ONVIFEnabled {
		t.Fatalf("SetSecurityConfig: %+v err=%v", sec, err)
	}
	sshOn := true
	if _, err := cam.SetSecurityConfig(ctx, SecurityConfigUpdate{SSHEnabled: &sshOn}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for SSH-only SecurityConfigUpdate, got %v", err)
	}

	// 10. PTZControl + PTZPresetManager (Nousd0 filtered out!)
	presets, err := cam.GetPTZPresets(ctx, 0)
	if err != nil || len(presets) != 1 || presets[0].Name != "Lobby" || presets[0].Index != 5 {
		t.Fatalf("GetPTZPresets: %+v err=%v", presets, err)
	}
	if err := cam.PTZMove(ctx, 0, "Right", 4, true); err != nil {
		t.Fatalf("PTZMove(Right): %v", err)
	}
	if err := cam.PTZMove(ctx, 0, "Right", 4, false); err != nil {
		t.Fatalf("PTZMove(Stop): %v", err)
	}
	if err := cam.PTZMove(ctx, 0, "GotoPreset:5", 0, true); err != nil {
		t.Fatalf("PTZMove(GotoPreset): %v", err)
	}
	if err := cam.PTZMove(ctx, 0, "FocusNear", 4, true); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for FocusNear, got %v", err)
	}

	// 11. UsersSessionsManager + ChangePassword + Reboot
	if err := cam.ChangePassword(ctx, "admin", onvifTestAltCred); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	createReq := ManageUserRequest{Action: "create", Name: "viewer2", Group: "User"}
	createReq.Password = onvifTestAltCred
	if err := cam.ManageUser(ctx, createReq); err != nil {
		t.Fatalf("ManageUser(create): %v", err)
	}
	us, err := cam.GetUsersAndSessions(ctx)
	if err != nil || len(us.Users) != 2 {
		t.Fatalf("GetUsersAndSessions: %+v err=%v", us, err)
	}
	if err := cam.ManageUser(ctx, ManageUserRequest{Action: "delete", Name: "viewer2"}); err != nil {
		t.Fatalf("ManageUser(delete): %v", err)
	}
	if err := cam.KickSession(ctx, 1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for KickSession, got %v", err)
	}
	if err := cam.Reboot(ctx); err != nil {
		t.Fatalf("Reboot: %v", err)
	}

	// 12. PrivacyMask (Mask=false) & Recorder (Profile G omitted) -> ErrUnsupported cleanly
	if _, err := cam.GetPrivacyMask(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for GetPrivacyMask, got %v", err)
	}
	if _, err := cam.FindRecordings(ctx, 0, time.Now().Add(-time.Hour), time.Now()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for FindRecordings without Profile G, got %v", err)
	}

	// 13. CapabilitiesManager
	caps, err := cam.GetDeviceCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetDeviceCapabilities: %v", err)
	}
	if caps.Vendor != "onvif" || caps.HasPrivacyMask || !caps.PTZSupported || caps.MaxPresets != 128 || !caps.HasWDR || caps.ShowStringNumber != 4 || caps.SupportsRecordSchedule || caps.SupportsSMART {
		t.Fatalf("unexpected GetDeviceCapabilities: %+v", caps)
	}
}

func TestONVIFCameraPrivacyMaskAndMultiChannelProfileG(t *testing.T) {
	var mu sync.Mutex
	type storedMask struct {
		token   string
		enabled bool
		pts     string
	}
	masks := []storedMask{{
		token:   "m1",
		enabled: true,
		pts:     `<tt:Point x="-0.5" y="0.5"/><tt:Point x="0.5" y="0.5"/><tt:Point x="0.5" y="-0.5"/><tt:Point x="-0.5" y="-0.5"/>`,
	}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(txt, "GetSystemDateAndTime"):
			now := time.Now().UTC()
			fmt.Fprintf(w, onvifTestSOAPOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>Manual</tt:DateTimeType><tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`),
				now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day())
		case strings.Contains(txt, "GetServices"):
			w.Write([]byte(onvifTestSOAPOK(`<tds:GetServicesResponse>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/device/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/device_service</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/Media2</tds:XAddr><tds:Capabilities><tr2:Capabilities Mask="true" MaxMasks="4" OSD="true"/></tds:Capabilities></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/recording/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/Recording</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/search/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/SearchRecording</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/replay/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/Replay</tds:XAddr></tds:Service>` +
				`</tds:GetServicesResponse>`)))
		case strings.Contains(txt, "GetProfiles"):
			w.Write([]byte(onvifTestSOAPOK(`<tr2:GetProfilesResponse>` +
				`<tr2:Profiles token="p1"><tr2:Configurations><tr2:VideoSource token="vsc1"><tt:SourceToken>vs1</tt:SourceToken></tr2:VideoSource><tr2:VideoEncoder token="ve1"><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution><tt:RateControl><tt:FrameRateLimit>25</tt:FrameRateLimit><tt:BitrateLimit>2048</tt:BitrateLimit></tt:RateControl></tr2:VideoEncoder></tr2:Configurations></tr2:Profiles>` +
				`<tr2:Profiles token="p2"><tr2:Configurations><tr2:VideoSource token="vsc2"><tt:SourceToken>vs2</tt:SourceToken></tr2:VideoSource><tr2:VideoEncoder token="ve2"><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution><tt:RateControl><tt:FrameRateLimit>25</tt:FrameRateLimit><tt:BitrateLimit>2048</tt:BitrateLimit></tt:RateControl></tr2:VideoEncoder></tr2:Configurations></tr2:Profiles>` +
				`</tr2:GetProfilesResponse>`)))
		case strings.Contains(txt, "GetOSDs"):
			w.Write([]byte(onvifTestSOAPOK(`<tr2:GetOSDsResponse>` +
				`<tr2:OSDs token="o1"><tt:VideoSourceConfigurationToken>vsc1</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type><tt:TextString><tt:Type>Plain</tt:Type><tt:PlainText>Table 01</tt:PlainText></tt:TextString></tr2:OSDs>` +
				`<tr2:OSDs token="o2"><tt:VideoSourceConfigurationToken>vsc2</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type><tt:TextString><tt:Type>Plain</tt:Type><tt:PlainText>Table 02</tt:PlainText></tt:TextString></tr2:OSDs>` +
				`</tr2:GetOSDsResponse>`)))
		case strings.Contains(txt, "GetMasks"):
			var b strings.Builder
			b.WriteString(`<tr2:GetMasksResponse>`)
			for _, m := range masks {
				fmt.Fprintf(&b, `<tr2:Masks token="%s"><tr2:ConfigurationToken>vsc1</tr2:ConfigurationToken><tr2:Polygon>%s</tr2:Polygon><tr2:Type>Color</tr2:Type><tr2:Enabled>%t</tr2:Enabled></tr2:Masks>`, m.token, m.pts, m.enabled)
			}
			b.WriteString(`</tr2:GetMasksResponse>`)
			w.Write([]byte(onvifTestSOAPOK(b.String())))
		case strings.Contains(txt, "ModifyMask"):
			masks[0].enabled = strings.Contains(txt, "<tr2:Enabled>true</tr2:Enabled>")
			w.Write([]byte(onvifTestSOAPOK(`<tr2:ModifyMaskResponse/>`)))
		case strings.Contains(txt, "DeleteMask"):
			masks = nil
			w.Write([]byte(onvifTestSOAPOK(`<tr2:DeleteMaskResponse/>`)))
		case strings.Contains(txt, "GetRecordings"):
			w.Write([]byte(onvifTestSOAPOK(`<trc:GetRecordingsResponse><trc:RecordingItem><trc:RecordingToken>Rec1</trc:RecordingToken><trc:Configuration><tt:Source><tt:SourceId>vs1</tt:SourceId></tt:Source></trc:Configuration></trc:RecordingItem></trc:GetRecordingsResponse>`)))
		case strings.Contains(txt, "GetRecordingInformation"):
			w.Write([]byte(onvifTestSOAPOK(`<tse:GetRecordingInformationResponse><tse:RecordingInformation><tt:RecordingToken>Rec1</tt:RecordingToken><tt:EarliestRecording>2026-12-07T00:00:00Z</tt:EarliestRecording><tt:LatestRecording>2026-12-07T06:00:00Z</tt:LatestRecording></tse:RecordingInformation></tse:GetRecordingInformationResponse>`)))
		case strings.Contains(txt, "FindEvents"):
			w.Write([]byte(onvifTestSOAPOK(`<tse:FindEventsResponse><tse:SearchToken>st-1</tse:SearchToken></tse:FindEventsResponse>`)))
		case strings.Contains(txt, "GetEventSearchResults"):
			w.Write([]byte(onvifTestSOAPOK(`<tse:GetEventSearchResultsResponse><tse:ResultList><tt:SearchState>Completed</tt:SearchState>` +
				`<tt:Result><tt:Time>2026-12-07T01:00:00Z</tt:Time><tt:Event><wsnt:Topic>tns1:RecordingHistory/Recording/State</wsnt:Topic><wsnt:Message><tt:Message><tt:Data><tt:SimpleItem Name="IsRecording" Value="true"/></tt:Data></tt:Message></wsnt:Message></tt:Event></tt:Result>` +
				`<tt:Result><tt:Time>2026-12-07T01:10:00Z</tt:Time><tt:Event><wsnt:Topic>tns1:RecordingHistory/Recording/State</wsnt:Topic><wsnt:Message><tt:Message><tt:Data><tt:SimpleItem Name="IsRecording" Value="false"/></tt:Data></tt:Message></wsnt:Message></tt:Event></tt:Result>` +
				`</tse:ResultList></tse:GetEventSearchResultsResponse>`)))
		case strings.Contains(txt, "EndSearch"):
			w.Write([]byte(onvifTestSOAPOK(`<tse:EndSearchResponse/>`)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cam := openONVIFTestCam(t, srv, onvifTestFixtureUser, onvifTestFixtureCred)
	ctx := context.Background()

	// PrivacyMask Get + Set (clear all zones)
	pm, err := cam.GetPrivacyMask(ctx, 0)
	if err != nil || !pm.Enabled || len(pm.Zones) != 1 || pm.Zones[0].W != 352 || pm.Zones[0].H != 288 {
		t.Fatalf("GetPrivacyMask: %+v err=%v", pm, err)
	}
	empty := []PrivacyMaskZone{}
	enFalse := false
	pm2, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &enFalse, Zones: &empty})
	if err != nil || pm2.Enabled || len(pm2.Zones) != 0 {
		t.Fatalf("SetPrivacyMask(clear): %+v err=%v", pm2, err)
	}

	// NVRChannelManager + RemoteDeviceLister
	live, err := cam.GetNVRChannelsLive(ctx)
	if err != nil || live.TotalChannels != 2 || live.Channels[0].Name != "Table 01" || live.Channels[1].Name != "Table 02" {
		t.Fatalf("GetNVRChannelsLive: %+v err=%v", live, err)
	}
	if _, err := cam.DiscoverNVRCameras(ctx, "", "", 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for DiscoverNVRCameras, got %v", err)
	}
	if err := cam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "add"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for ManageNVRChannel, got %v", err)
	}

	// Profile G Recorder
	recs, err := cam.FindRecordings(ctx, 0, time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC))
	if err != nil || len(recs) != 1 || recs[0].Duration != 600 {
		t.Fatalf("FindRecordings: %+v err=%v", recs, err)
	}

	// CapabilitiesManager detects NVR + PrivacyMask + RecordingHistory + NO PTZ
	caps, err := cam.GetDeviceCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetDeviceCapabilities: %v", err)
	}
	if !caps.HasPrivacyMask || !caps.SupportsNVRChannels || caps.PTZSupported || len(caps.EventTypes) != 1 || caps.EventTypes[0] != "RecordingHistory" {
		t.Fatalf("unexpected NVR capabilities: %+v", caps)
	}
}

func TestONVIFLinkedNVRIPCIgnoresNVRChannel(t *testing.T) {
	// Standalone 1-channel ONVIF IPC linked to a separate NVR (NVRID != "", NVRChannel == 4)
	// must target channel 0 on itself for Probe/Picture/OSD/Snapshot/FPS/Apply, NOT channel 3.
	jpeg := onvifTestJPEG()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/snap.jpg" {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(jpeg)
			return
		}
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(txt, "GetSystemDateAndTime"):
			_, _ = w.Write([]byte(onvifTestSOAPOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>Manual</tt:DateTimeType><tt:UTCDateTime><tt:Time><tt:Hour>10</tt:Hour><tt:Minute>0</tt:Minute><tt:Second>0</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>12</tt:Month><tt:Day>7</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`)))
		case strings.Contains(txt, "GetServices"):
			_, _ = w.Write([]byte(onvifTestSOAPOK(`<tds:GetServicesResponse>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/media/wsdl</tds:Namespace><tds:XAddr>` + srv.URL + `/onvif/media2</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>` + srv.URL + `/onvif/media</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/imaging/wsdl</tds:Namespace><tds:XAddr>` + srv.URL + `/onvif/imaging</tds:XAddr></tds:Service>` +
				`</tds:GetServicesResponse>`)))
		case strings.Contains(txt, "GetProfiles"):
			_, _ = w.Write([]byte(onvifTestSOAPOK(`<tr2:GetProfilesResponse>` +
				`<tr2:Profiles token="p0"><tr2:Configurations><tr2:VideoSource token="vsc0"><tt:SourceToken>vs0</tt:SourceToken></tr2:VideoSource><tr2:VideoEncoder token="ve0"><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution><tt:RateControl><tt:FrameRateLimit>25</tt:FrameRateLimit><tt:BitrateLimit>2048</tt:BitrateLimit></tt:RateControl></tr2:VideoEncoder></tr2:Configurations></tr2:Profiles>` +
				`</tr2:GetProfilesResponse>`)))
		case strings.Contains(txt, "GetOSDs"):
			_, _ = w.Write([]byte(onvifTestSOAPOK(`<tr2:GetOSDsResponse><tr2:OSDs token="osd0"><tt:VideoSourceConfigurationToken>vsc0</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type><tt:TextString><tt:Type>Plain</tt:Type><tt:PlainText>HeroSpeed Cam4</tt:PlainText></tt:TextString></tr2:OSDs></tr2:GetOSDsResponse>`)))
		case strings.Contains(txt, "GetImagingSettings"):
			_, _ = w.Write([]byte(onvifTestSOAPOK(`<timg:GetImagingSettingsResponse><timg:ImagingSettings><tt:Brightness>128</tt:Brightness><tt:ColorSaturation>128</tt:ColorSaturation><tt:Contrast>128</tt:Contrast><tt:Sharpness>128</tt:Sharpness></timg:ImagingSettings></timg:GetImagingSettingsResponse>`)))
		case strings.Contains(txt, "GetOptions"):
			_, _ = w.Write([]byte(onvifTestSOAPOK(`<timg:GetOptionsResponse><timg:ImagingOptions><tt:Brightness><tt:Min>0</tt:Min><tt:Max>255</tt:Max></tt:Brightness></timg:ImagingOptions></timg:GetOptionsResponse>`)))
		case strings.Contains(txt, "GetSnapshotUri"):
			_, _ = w.Write([]byte(onvifTestSOAPOK(`<tr2:GetSnapshotUriResponse><tr2:Uri>` + srv.URL + `/snap.jpg</tr2:Uri></tr2:GetSnapshotUriResponse>`)))
		case strings.Contains(txt, "GetVideoEncoderConfigurationOptions"):
			_, _ = w.Write([]byte(onvifTestSOAPOK(`<tr2:GetVideoEncoderConfigurationOptionsResponse><tr2:Options><tr2:Encoding>H265</tr2:Encoding><tr2:FrameRateRange><tt:Min>1</tt:Min><tt:Max>25</tt:Max></tr2:FrameRateRange></tr2:Options></tr2:GetVideoEncoderConfigurationOptionsResponse>`)))
		case strings.Contains(txt, "SetVideoEncoderConfiguration"):
			_, _ = w.Write([]byte(onvifTestSOAPOK(`<tr2:SetVideoEncoderConfigurationResponse/>`)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	dev := config.Device{
		ID:         u.Host,
		Name:       "Linked HeroSpeed IPC",
		Host:       u.Hostname(),
		Port:       port,
		Username:   onvifTestFixtureUser,
		NVRID:      "192.168.1.138:80",
		NVRChannel: 4,
	}
	dev.Password = onvifTestFixtureCred
	cam, err := openONVIF(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openONVIF: %v", err)
	}
	defer cam.Close()
	ctx := context.Background()

	if got := cam.resolveChannel(0); got != 0 {
		t.Fatalf("linked IPC resolveChannel(0) = %d, want 0", got)
	}
	streams, err := cam.Probe(ctx)
	if err != nil || len(streams) != 1 || streams[0].Channel != 1 {
		t.Fatalf("linked IPC Probe = (%+v, %v), want channel 1 stream", streams, err)
	}
	if _, _, err := cam.GetPicture(ctx, 0); err != nil {
		t.Fatalf("linked IPC GetPicture(0) failed: %v", err)
	}
	if _, err := cam.GetOSDConfig(ctx, 0); err != nil {
		t.Fatalf("linked IPC GetOSDConfig(0) failed: %v", err)
	}
	if snap, err := cam.Snapshot(ctx, 0, 0); err != nil || len(snap) != len(jpeg) {
		t.Fatalf("linked IPC Snapshot(0,0) = (len=%d, %v)", len(snap), err)
	}
	if fps, err := cam.GetFPSCapability(ctx, 0, 0, 1920, 1080, "H.265"); err != nil || fps.MaxFPS != 25 {
		t.Fatalf("linked IPC GetFPSCapability(0) = (%+v, %v)", fps, err)
	}
	steps := cam.Apply(ctx, Profile{SetFPS: true, FPS: 20}, nil)
	if len(steps) == 0 || !steps[0].OK || !strings.Contains(steps[0].Step, "K1") {
		t.Fatalf("linked IPC Apply steps = %+v, want OK on K1", steps)
	}

	// Direct NVR sub-channel entry (NVRID == "", NVRChannel == 4) still targets channel 3.
	direct := &onvifCamera{device: config.Device{NVRChannel: 4}}
	if got := direct.resolveChannel(0); got != 3 {
		t.Fatalf("direct NVR sub-channel resolveChannel(0) = %d, want 3", got)
	}
}

func TestONVIFPrivacyMask_YAxisOrientation_TypePreserve_Toggle_And_Delete(t *testing.T) {
	// 1. Pure math verification: ONVIF X is [-1..+1] (left->right), Y is [+1..-1] (TOP->BOTTOM).
	cases := []struct {
		name      string
		zone      PrivacyMaskZone
		wantMinX  float64
		wantMaxX  float64
		wantMinY  float64 // bottom in ONVIF (smaller Y)
		wantMaxY  float64 // top in ONVIF (larger Y)
	}{
		{"top_left_quadrant", PrivacyMaskZone{X: 0, Y: 0, W: 176, H: 144}, -1.0, -0.5, 0.5, 1.0},
		{"bottom_right_quadrant", PrivacyMaskZone{X: 528, Y: 432, W: 176, H: 144}, 0.5, 1.0, -1.0, -0.5},
		{"top_right_asymmetric", PrivacyMaskZone{X: 528, Y: 0, W: 176, H: 144}, 0.5, 1.0, 0.5, 1.0},
		{"bottom_left_asymmetric", PrivacyMaskZone{X: 0, Y: 432, W: 176, H: 144}, -1.0, -0.5, -1.0, -0.5},
		{"full_frame", PrivacyMaskZone{X: 0, Y: 0, W: 704, H: 576}, -1.0, 1.0, -1.0, 1.0},
	}
	for _, tc := range cases {
		poly := zoneToONVIFPolygon(tc.zone)
		if len(poly) != 4 {
			t.Fatalf("%s: expected 4 points, got %d", tc.name, len(poly))
		}
		minX, maxX := poly[0].X, poly[0].X
		minY, maxY := poly[0].Y, poly[0].Y
		for _, p := range poly[1:] {
			minX = math.Min(minX, p.X)
			maxX = math.Max(maxX, p.X)
			minY = math.Min(minY, p.Y)
			maxY = math.Max(maxY, p.Y)
		}
		if math.Abs(minX-tc.wantMinX) > 0.002 || math.Abs(maxX-tc.wantMaxX) > 0.002 ||
			math.Abs(minY-tc.wantMinY) > 0.002 || math.Abs(maxY-tc.wantMaxY) > 0.002 {
			t.Fatalf("%s: ONVIF polygon bounds X=[%.3f..%.3f] Y=[%.3f..%.3f], want X=[%.3f..%.3f] Y=[%.3f..%.3f]",
				tc.name, minX, maxX, minY, maxY, tc.wantMinX, tc.wantMaxX, tc.wantMinY, tc.wantMaxY)
		}
		back, ok := onvifPolygonToZone(poly)
		if !ok || back != tc.zone {
			t.Fatalf("%s: round-trip got (%+v, ok=%v), want %+v", tc.name, back, ok, tc.zone)
		}
	}

	// 2. End-to-end stateful ONVIF Media2 privacy mask lifecycle.
	type wireMask struct {
		token   string
		cfgTok  string
		mType   string
		enabled bool
		pts     []struct {
			X float64 `xml:"x,attr"`
			Y float64 `xml:"y,attr"`
		}
	}
	parseReqMask := func(raw string) (tok, cfgTok, mType string, en bool, pts []struct {
		X float64 `xml:"x,attr"`
		Y float64 `xml:"y,attr"`
	}) {
		var env struct {
			Body struct {
				Create *struct {
					Mask struct {
						Token              string `xml:"token,attr"`
						ConfigurationToken string `xml:"ConfigurationToken"`
						Polygon            struct {
							Point []struct {
								X float64 `xml:"x,attr"`
								Y float64 `xml:"y,attr"`
							} `xml:"Point"`
						} `xml:"Polygon"`
						Type    string `xml:"Type"`
						Enabled bool   `xml:"Enabled"`
					} `xml:"Mask"`
				} `xml:"CreateMask"`
				Modify *struct {
					Mask struct {
						Token              string `xml:"token,attr"`
						ConfigurationToken string `xml:"ConfigurationToken"`
						Polygon            struct {
							Point []struct {
								X float64 `xml:"x,attr"`
								Y float64 `xml:"y,attr"`
							} `xml:"Point"`
						} `xml:"Polygon"`
						Type    string `xml:"Type"`
						Enabled bool   `xml:"Enabled"`
					} `xml:"Mask"`
				} `xml:"ModifyMask"`
			} `xml:"Body"`
		}
		_ = xml.Unmarshal([]byte(raw), &env)
		if env.Body.Create != nil {
			m := env.Body.Create.Mask
			return m.Token, m.ConfigurationToken, m.Type, m.Enabled, m.Polygon.Point
		}
		if env.Body.Modify != nil {
			m := env.Body.Modify.Mask
			return m.Token, m.ConfigurationToken, m.Type, m.Enabled, m.Polygon.Point
		}
		return "", "", "", false, nil
	}

	var (
		mu      sync.Mutex
		nextID  = 2
		masks   = []wireMask{{token: "m1", cfgTok: "", mType: "Mosaic", enabled: true, pts: []struct {
			X float64 `xml:"x,attr"`
			Y float64 `xml:"y,attr"`
		}{{X: -1, Y: 1}, {X: -0.5, Y: 1}, {X: -0.5, Y: 0.5}, {X: -1, Y: 0.5}}}}
		delToks []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(txt, "GetSystemDateAndTime"):
			now := time.Now().UTC()
			fmt.Fprintf(w, onvifTestSOAPOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>Manual</tt:DateTimeType><tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`),
				now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day())
		case strings.Contains(txt, "GetServices"):
			w.Write([]byte(onvifTestSOAPOK(`<tds:GetServicesResponse>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/device/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/device_service</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/Media2</tds:XAddr><tds:Capabilities><tr2:Capabilities Mask="true"/></tds:Capabilities></tds:Service>` +
				`</tds:GetServicesResponse>`)))
		case strings.Contains(txt, "GetProfiles"):
			w.Write([]byte(onvifTestSOAPOK(`<tr2:GetProfilesResponse><tr2:Profiles token="p1"><tr2:Configurations><tr2:VideoSource token="vsc1"><tt:SourceToken>vs1</tt:SourceToken></tr2:VideoSource><tr2:VideoEncoder token="ve1"><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution></tr2:VideoEncoder></tr2:Configurations></tr2:Profiles></tr2:GetProfilesResponse>`)))
		case strings.Contains(txt, "GetMaskOptions"):
			w.Write([]byte(onvifTestSOAPOK(`<tr2:GetMaskOptionsResponse><tr2:Options MaxMasks="4" MaxPoints="4"><tr2:Types>Mosaic</tr2:Types><tr2:Types>Color</tr2:Types></tr2:Options></tr2:GetMaskOptionsResponse>`)))
		case strings.Contains(txt, "GetMasks"):
			var b strings.Builder
			b.WriteString(`<tr2:GetMasksResponse>`)
			for _, m := range masks {
				fmt.Fprintf(&b, `<tr2:Masks token="%s"><tr2:ConfigurationToken>%s</tr2:ConfigurationToken><tr2:Polygon>`, m.token, m.cfgTok)
				for _, pt := range m.pts {
					fmt.Fprintf(&b, `<tt:Point x="%v" y="%v"/>`, pt.X, pt.Y)
				}
				fmt.Fprintf(&b, `</tr2:Polygon><tr2:Type>%s</tr2:Type><tr2:Enabled>%t</tr2:Enabled></tr2:Masks>`, m.mType, m.enabled)
			}
			b.WriteString(`</tr2:GetMasksResponse>`)
			w.Write([]byte(onvifTestSOAPOK(b.String())))
		case strings.Contains(txt, "CreateMask"):
			_, cfgTok, mType, en, pts := parseReqMask(txt)
			tok := fmt.Sprintf("m%d", nextID)
			nextID++
			masks = append(masks, wireMask{token: tok, cfgTok: cfgTok, mType: mType, enabled: en, pts: pts})
			fmt.Fprintf(w, onvifTestSOAPOK(`<tr2:CreateMaskResponse><tr2:Token>%s</tr2:Token></tr2:CreateMaskResponse>`), tok)
		case strings.Contains(txt, "ModifyMask"):
			tok, cfgTok, mType, en, pts := parseReqMask(txt)
			if cfgTok == "" {
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(onvifTestSOAPFault("ter:InvalidArgVal", "empty ConfigurationToken")))
				return
			}
			for i := range masks {
				if masks[i].token == tok {
					masks[i].cfgTok = cfgTok
					masks[i].mType = mType
					masks[i].enabled = en
					masks[i].pts = pts
				}
			}
			w.Write([]byte(onvifTestSOAPOK(`<tr2:ModifyMaskResponse/>`)))
		case strings.Contains(txt, "DeleteMask"):
			var env struct {
				Body struct {
					Del struct {
						Token string `xml:"Token"`
					} `xml:"DeleteMask"`
				} `xml:"Body"`
			}
			_ = xml.Unmarshal(body, &env)
			delToks = append(delToks, env.Body.Del.Token)
			var kept []wireMask
			for _, m := range masks {
				if m.token != env.Body.Del.Token {
					kept = append(kept, m)
				}
			}
			masks = kept
			w.Write([]byte(onvifTestSOAPOK(`<tr2:DeleteMaskResponse/>`)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cam := openONVIFTestCam(t, srv, onvifTestFixtureUser, onvifTestFixtureCred)
	ctx := context.Background()

	// GET reads top-left quadrant accurately.
	pm0, err := cam.GetPrivacyMask(ctx, 0)
	if err != nil || !pm0.Enabled || pm0.MaxZones != 4 || len(pm0.Zones) != 1 || pm0.Zones[0] != (PrivacyMaskZone{X: 0, Y: 0, W: 176, H: 144}) {
		t.Fatalf("initial GetPrivacyMask = (%+v, %v)", pm0, err)
	}

	// Toggle Enabled=false without Zones: fills missing ConfigurationToken, preserves Mosaic type & zone geometry!
	enFalse := false
	pmOff, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &enFalse})
	if err != nil || pmOff.Enabled || len(pmOff.Zones) != 1 || pmOff.Zones[0] != (PrivacyMaskZone{X: 0, Y: 0, W: 176, H: 144}) {
		t.Fatalf("SetPrivacyMask(disable toggle) must preserve zones, got (%+v, %v)", pmOff, err)
	}

	// Re-enable and save 2 asymmetric zones (top-right + bottom-left): preserves Mosaic type!
	enTrue := true
	twoZones := []PrivacyMaskZone{
		{X: 528, Y: 0, W: 176, H: 144},
		{X: 0, Y: 432, W: 176, H: 144},
	}
	pmTwo, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: &enTrue, Zones: &twoZones})
	if err != nil || !pmTwo.Enabled || len(pmTwo.Zones) != 2 || pmTwo.Zones[0] != twoZones[0] || pmTwo.Zones[1] != twoZones[1] {
		t.Fatalf("SetPrivacyMask(2 asymmetric zones) = (%+v, %v)", pmTwo, err)
	}
	mu.Lock()
	if masks[0].mType != "Mosaic" || masks[1].mType != "Mosaic" {
		mu.Unlock()
		t.Fatalf("expected Mosaic type preserved on Modify+Create, got %+v", masks)
	}
	mu.Unlock()

	// Shrink from 2 -> 1 deletes m2 cleanly.
	oneZone := []PrivacyMaskZone{{X: 0, Y: 432, W: 176, H: 144}}
	pmOne, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &oneZone})
	if err != nil || !pmOne.Enabled || len(pmOne.Zones) != 1 || pmOne.Zones[0] != oneZone[0] {
		t.Fatalf("SetPrivacyMask(shrink 2->1) = (%+v, %v)", pmOne, err)
	}
	mu.Lock()
	deleted := append([]string(nil), delToks...)
	mu.Unlock()
	if len(deleted) != 1 || deleted[0] != "m2" {
		t.Fatalf("expected DeleteMask(m2), got %v", deleted)
	}

	// Out-of-bounds and >maxZones rejected with ErrInvalidParam.
	bad := []PrivacyMaskZone{{X: 600, Y: 0, W: 200, H: 100}}
	if _, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &bad}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for out-of-bounds zone, got %v", err)
	}
}
