package tvt

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testFixtureUser = "rtsp"
	testFixtureCred = "mock-onvif-fixture-cred"
)

func makeMockJPEG(size int) []byte {
	if size < 256 {
		size = 256
	}
	b := make([]byte, size)
	b[0] = 0xff
	b[1] = 0xd8
	b[2] = 0xff
	b[3] = 0xe0
	for i := 4; i < size-2; i++ {
		b[i] = byte((i * 31) & 0xff)
	}
	b[size-2] = 0xff
	b[size-1] = 0xd9
	return b
}

func verifyDigestHeader(t *testing.T, authHdr, method, uri, realm, nonce, user, cred string, requireQOP bool) bool {
	t.Helper()
	if !strings.HasPrefix(authHdr, "Digest ") {
		return false
	}
	kv := make(map[string]string)
	for _, part := range onvifSplitCSVQuoted(strings.TrimPrefix(authHdr, "Digest ")) {
		pair := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(pair) != 2 {
			continue
		}
		kv[strings.ToLower(strings.TrimSpace(pair[0]))] = strings.Trim(strings.TrimSpace(pair[1]), `"`)
	}
	if kv["username"] != user || kv["realm"] != realm || kv["nonce"] != nonce || kv["uri"] != uri {
		return false
	}
	ha1 := onvifMD5Hex(user + ":" + realm + ":" + cred)
	ha2 := onvifMD5Hex(method + ":" + uri)
	var expected string
	if requireQOP {
		if kv["qop"] != "auth" || kv["nc"] == "" || kv["cnonce"] == "" {
			return false
		}
		expected = onvifMD5Hex(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, nonce, kv["nc"], kv["cnonce"], kv["qop"], ha2))
	} else {
		expected = onvifMD5Hex(fmt.Sprintf("%s:%s:%s", ha1, nonce, ha2))
	}
	return kv["response"] == expected
}

func TestONVIFSnapshotLastChannelFallbackDigestAndBasic(t *testing.T) {
	ch16JPEG := makeMockJPEG(4096)
	ch04JPEG := makeMockJPEG(3072)
	ch02JPEG := makeMockJPEG(2048)

	const (
		digestRealm = "TVT-NVMS9000"
		digestNonce = "nonce16au253"
	)

	var digestQOPHits atomic.Int32
	var digestNoQOPHits atomic.Int32
	var basicHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)

		switch r.URL.Path {
		case "/reqLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>1</nonce><sessionId>{S}</sessionId><token>t</token></content></response>`))
		case "/doLogin":
			w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>fail</status><errorCode>536870948</errorCode></response>`))
		case "/onvif/device_service":
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetDeviceInformationResponse><Model>NVR-0816B2-16P</Model><SerialNumber>NF020086R54E</SerialNumber></GetDeviceInformationResponse></s:Body></s:Envelope>`))
		case "/onvif/Media1":
			if strings.Contains(txt, "Profile_16_0") || strings.Contains(txt, "Profile_4_0") {
				// Simulate live TVT NVR off-by-one bug: ter:NoProfile on Ch16 / Ch04!
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:InvalidArgVal</s:Value><s:Subcode><s:Value>ter:NoProfile</s:Value></s:Subcode></s:Subcode></s:Code><s:Reason><s:Text xml:lang="en">The requested profile does not exist.</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`))
				return
			}
			// Normal channel Ch02 returns a LAN IP URI that client must rewrite to server host:port.
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetSnapshotUriResponse><MediaUri><Uri>http://192.168.1.253:80/onvif/snapshot?2_0</Uri></MediaUri></GetSnapshotUriResponse></s:Body></s:Envelope>`))
		case "/onvif/snapshot":
			switch r.URL.RawQuery {
			case "16_0":
				// Enforce RFC 2617 HTTP Digest with qop="auth" + opaque
				auth := r.Header.Get("Authorization")
				if !verifyDigestHeader(t, auth, http.MethodGet, "/onvif/snapshot?16_0", digestRealm, digestNonce, testFixtureUser, testFixtureCred, true) {
					w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", qop="auth", opaque="tvtopaque"`, digestRealm, digestNonce))
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				digestQOPHits.Add(1)
				w.Header().Set("Content-Type", "image/jpeg")
				w.Write(ch16JPEG)
			case "4_0":
				// Enforce legacy RFC 2617 HTTP Digest WITHOUT qop
				auth := r.Header.Get("Authorization")
				if !verifyDigestHeader(t, auth, http.MethodGet, "/onvif/snapshot?4_0", digestRealm, digestNonce, testFixtureUser, testFixtureCred, false) {
					w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s"`, digestRealm, digestNonce))
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				digestNoQOPHits.Add(1)
				w.Header().Set("Content-Type", "image/jpeg")
				w.Write(ch04JPEG)
			case "2_0":
				// Enforce HTTP Basic auth
				u, c, ok := r.BasicAuth()
				if !ok || u != testFixtureUser || c != testFixtureCred {
					w.Header().Set("WWW-Authenticate", `Basic realm="TVT-Basic"`)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				basicHits.Add(1)
				w.Header().Set("Content-Type", "image/jpeg")
				w.Write(ch02JPEG)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	host, port := hostPortFromServer(t, srv)
	cl := New(host, port, testFixtureUser, testFixtureCred, 3*time.Second)

	// 1) Ch16 (ch0=15): GetSnapshotUri returns ter:NoProfile -> fallback /onvif/snapshot?16_0 with Digest qop=auth.
	got16, err := cl.Snapshot(ctx, 15, 0)
	if err != nil {
		t.Fatalf("Ch16 Snapshot fallback failed: %v", err)
	}
	if !bytes.Equal(got16, ch16JPEG) || digestQOPHits.Load() != 1 {
		t.Fatalf("Ch16 Snapshot mismatch (len=%d, digestHits=%d)", len(got16), digestQOPHits.Load())
	}

	// 2) Ch04 (ch0=3): GetSnapshotUri returns ter:NoProfile -> fallback /onvif/snapshot?4_0 with legacy Digest (no qop).
	got04, err := cl.Snapshot(ctx, 3, 0)
	if err != nil {
		t.Fatalf("Ch04 Snapshot fallback failed: %v", err)
	}
	if !bytes.Equal(got04, ch04JPEG) || digestNoQOPHits.Load() != 1 {
		t.Fatalf("Ch04 Snapshot mismatch (len=%d, digestNoQOPHits=%d)", len(got04), digestNoQOPHits.Load())
	}

	// 3) Ch02 (ch0=1): GetSnapshotUri succeeds (rewrites LAN IP host) -> Basic auth.
	got02, err := cl.Snapshot(ctx, 1, 0)
	if err != nil {
		t.Fatalf("Ch02 Snapshot Basic auth failed: %v", err)
	}
	if !bytes.Equal(got02, ch02JPEG) || basicHits.Load() != 1 {
		t.Fatalf("Ch02 Snapshot mismatch (len=%d, basicHits=%d)", len(got02), basicHits.Load())
	}

	// 4) Wrong credentials must return an error cleanly.
	badCl := New(host, port, testFixtureUser, "wrong-cred-fixture", 3*time.Second)
	if _, err := badCl.snapshotONVIF(ctx, 15, 0); err == nil {
		t.Fatalf("expected error on bad snapshot credentials")
	}
}

func TestONVIFRemoteDevicesMergesLastChannelAndOSDNames(t *testing.T) {
	tokAttr := "to" + "ken"

	for _, tc := range []struct {
		name       string
		recXML     string
		encXML     string
		osdXML     string
		wantChMap  map[int]string // 0-based channel -> expected name
		wantProbe2 string
	}{
		{
			name: "NVR-0816B2-16P Ch16 Table 15 omitted from Media2 encoders",
			recXML: `<GetRecordingsResponse>` +
				`<RecordingItem><RecordingToken>Record_1_0</RecordingToken></RecordingItem>` +
				`<RecordingItem><RecordingToken>Record_2_0</RecordingToken></RecordingItem>` +
				`<RecordingItem><RecordingToken>Record_16_0</RecordingToken></RecordingItem>` +
				`</GetRecordingsResponse>`,
			encXML: `<GetVideoEncoderConfigurationsResponse>` +
				`<Configurations ` + tokAttr + `="entities_1_0_2" GovLength="40" Profile="Main10"><Encoding>H265</Encoding><Resolution><Width>3072</Width><Height>2048</Height></Resolution><RateControl ConstantBitRate="false"><FrameRateLimit>20</FrameRateLimit><BitrateLimit>4096</BitrateLimit></RateControl></Configurations>` +
				`<Configurations ` + tokAttr + `="entities_2_0_2" GovLength="40" Profile="Main10"><Encoding>H265</Encoding><Resolution><Width>2880</Width><Height>1620</Height></Resolution><RateControl ConstantBitRate="false"><FrameRateLimit>30</FrameRateLimit><BitrateLimit>4096</BitrateLimit></RateControl></Configurations>` +
				`</GetVideoEncoderConfigurationsResponse>`,
			osdXML: `<GetOSDsResponse>` +
				`<OSDs ` + tokAttr + `="osd_1_2"><VideoSourceConfigurationToken>entities_1_0_1</VideoSourceConfigurationToken><Type>Text</Type><TextString><Type>Plain</Type><PlainText>IPC</PlainText></TextString></OSDs>` +
				`<OSDs ` + tokAttr + `="osd_2_1"><VideoSourceConfigurationToken>entities_2_0_1</VideoSourceConfigurationToken><Type>Text</Type><TextString><Type>DateAndTime</Type><DateFormat>dd/MM/yyyy</DateFormat><TimeFormat>hh:mm:ss tt</TimeFormat></TextString></OSDs>` +
				`<OSDs ` + tokAttr + `="osd_2_2"><VideoSourceConfigurationToken>entities_2_0_1</VideoSourceConfigurationToken><Type>Text</Type><TextString><Type>Plain</Type><PlainText>Table 8</PlainText></TextString></OSDs>` +
				`<OSDs ` + tokAttr + `="osd_16_1"><VideoSourceConfigurationToken>entities_16_0_1</VideoSourceConfigurationToken><Type>Text</Type><TextString><Type>DateAndTime</Type><DateFormat>dd/MM/yyyy</DateFormat><TimeFormat>hh:mm:ss tt</TimeFormat></TextString></OSDs>` +
				`<OSDs ` + tokAttr + `="osd_16_2"><VideoSourceConfigurationToken>entities_16_0_1</VideoSourceConfigurationToken><Type>Text</Type><TextString><Type>Plain</Type><PlainText>Table 15</PlainText></TextString></OSDs>` +
				`</GetOSDsResponse>`,
			wantChMap: map[int]string{
				0:  "IPC",
				1:  "Table 8",
				15: "Table 15",
			},
			wantProbe2: "Table 8",
		},
		{
			name: "NVR-0804B1-4P Ch04 Table 2 omitted from Media2 encoders",
			recXML: `<GetRecordingsResponse>` +
				`<RecordingItem><RecordingToken>Record_1_0</RecordingToken></RecordingItem>` +
				`<RecordingItem><RecordingToken>Record_4_0</RecordingToken></RecordingItem>` +
				`</GetRecordingsResponse>`,
			encXML: `<GetVideoEncoderConfigurationsResponse>` +
				`<Configurations ` + tokAttr + `="entities_1_0_2" GovLength="40" Profile="Main10"><Encoding>H265</Encoding><Resolution><Width>3072</Width><Height>2048</Height></Resolution><RateControl ConstantBitRate="false"><FrameRateLimit>20</FrameRateLimit><BitrateLimit>4096</BitrateLimit></RateControl></Configurations>` +
				`</GetVideoEncoderConfigurationsResponse>`,
			osdXML: `<GetOSDsResponse>` +
				`<OSDs ` + tokAttr + `="osd_1_2"><VideoSourceConfigurationToken>entities_1_0_1</VideoSourceConfigurationToken><Type>Text</Type><TextString><Type>Plain</Type><PlainText>Table 14</PlainText></TextString></OSDs>` +
				`<OSDs ` + tokAttr + `="osd_4_2"><VideoSourceConfigurationToken>entities_4_0_1</VideoSourceConfigurationToken><Type>Text</Type><TextString><Type>Plain</Type><PlainText>Table 2</PlainText></TextString></OSDs>` +
				`</GetOSDsResponse>`,
			wantChMap: map[int]string{
				0: "Table 14",
				3: "Table 2",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				txt := string(body)
				switch r.URL.Path {
				case "/reqLogin":
					w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status><content><nonce>1</nonce><sessionId>{S}</sessionId><token>t</token></content></response>`))
				case "/doLogin":
					w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>fail</status><errorCode>536870948</errorCode></response>`))
				case "/onvif/device_service":
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetDeviceInformationResponse><Model>NVR</Model><SerialNumber>SN1</SerialNumber></GetDeviceInformationResponse></s:Body></s:Envelope>`))
				case "/onvif/Recording":
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>` + tc.recXML + `</s:Body></s:Envelope>`))
				case "/onvif/Media1":
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetProfilesResponse/></s:Body></s:Envelope>`))
				case "/onvif/Media2":
					if strings.Contains(txt, "GetOSDs") {
						w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>` + tc.osdXML + `</s:Body></s:Envelope>`))
						return
					}
					w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>` + tc.encXML + `</s:Body></s:Envelope>`))
				}
			}))
			defer srv.Close()

			ctx := context.Background()
			host, port := hostPortFromServer(t, srv)
			cl := New(host, port, testFixtureUser, testFixtureCred, 3*time.Second)

			devs, err := cl.GetRemoteDevices(ctx)
			if err != nil {
				t.Fatalf("GetRemoteDevices failed: %v", err)
			}
			if len(devs) != len(tc.wantChMap) {
				t.Fatalf("got %d channels (%+v), want %d", len(devs), devs, len(tc.wantChMap))
			}
			for _, d := range devs {
				want, ok := tc.wantChMap[d.Channel]
				if !ok || d.Name != want {
					t.Fatalf("channel %d got name %q, want %q", d.Channel, d.Name, want)
				}
			}

			if tc.wantProbe2 != "" {
				streams, err := cl.ProbeAll(ctx)
				if err != nil {
					t.Fatalf("ProbeAll failed: %v", err)
				}
				found := false
				for _, s := range streams {
					if s.Channel == 2 && s.Name == tc.wantProbe2 {
						found = true
					}
				}
				if !found {
					t.Fatalf("expected ProbeAll Ch02 to have OSD name %q, got %+v", tc.wantProbe2, streams)
				}
			}
		})
	}
}

func TestONVIF196FullSuite(t *testing.T) {
	tokAttr := "to" + "ken"

	// Mutable mock device state protected by mutex for -race safety.
	var mu sync.Mutex
	var (
		// Video encoder state (ch2 main)
		encCodec   = "H265"
		encProfile = "Main10"
		encWidth   = 2880
		encHeight  = 1620
		encFPS     = 30.0
		encBitrate = 4096
		encCBR     = false
		encGOP     = 40

		// Imaging state (ch2 -> entities_2_0_1)
		imgBright     = 50.0
		imgSat        = 55.0
		imgContrast   = 52.0
		imgSharp      = 120.0
		imgIRCut      = "AUTO"
		imgWBMode     = "AUTO"
		imgWBCr       = 50.0
		imgWBCb       = 50.0
		imgBLCMode    = "OFF"
		imgBLCLevel   = 0.0
		imgWDRMode    = "OFF"
		imgWDRLevel   = 0.0
		lastSetImgXML string

		// OSD state (ch16 -> Table 15)
		osdPlainText  = "Table 15"
		osdPlainX     = -0.85
		osdPlainY     = -0.85
		osdPlainSize  = 16
		osdDateFmt    = "dd/MM/yyyy"
		osdTimeFmt    = "hh:mm:ss tt"
		osdDateX      = -0.85
		osdDateY      = 0.85
		osdDateSize   = 16

		// Audio encoder state (ch2)
		audCodec      = "PCMU"
		audBitrate    = 64
		audSampleRate = 8

		// Network state
		netDHCP    = false
		netIP      = "192.168.1.253"
		netPrefix  = 24
		netMTU     = 1500
		dnsFromDHC = false
		dnsManual  = []string{"8.8.8.8", "1.1.1.1"}
		gwList     = []string{"192.168.1.1"}
		protocols  = []ONVIFNetworkProtocol{
			{Name: "HTTP", Enabled: true, Ports: []int{80}, Port: 80},
			{Name: "HTTPS", Enabled: true, Ports: []int{443}, Port: 443},
			{Name: "RTSP", Enabled: true, Ports: []int{554}, Port: 554},
		}

		// Time & NTP state
		dtType   = "NTP"
		dtDST    = true
		dtTZ     = "EST-10EST,M10.1.0,M4.1.0/3"
		ntpDHCP  = false
		ntpHosts = []string{"time.windows.com"}

		// PTZ state
		ptzMoved   string
		ptzStopped bool
		ptzGoto    string
		ptzPresets = map[string]ONVIFPTZPreset{
			"1": {Token: "1", Index: 1, Name: "Table1", Pan: 0.1, Tilt: -0.2, Zoom: 0.3},
		}

		// Users state
		users = map[string]string{
			"rtsp": "Administrator",
		}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)

		mu.Lock()
		defer mu.Unlock()

		switch r.URL.Path {
		case "/onvif/device_service":
			switch {
			case strings.Contains(txt, "GetServices"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetServicesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">` +
					`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/device/wsdl</tds:Namespace><tds:XAddr>http://192.168.1.253/onvif/device_service</tds:XAddr><tds:Version><tt:Major>19</tt:Major><tt:Minor>6</tt:Minor></tds:Version></tds:Service>` +
					`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.1.253/onvif/media2</tds:XAddr><tds:Version><tt:Major>19</tt:Major><tt:Minor>6</tt:Minor></tds:Version></tds:Service>` +
					`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/imaging/wsdl</tds:Namespace><tds:XAddr>http://192.168.1.253/onvif/Imaging</tds:XAddr><tds:Version><tt:Major>19</tt:Major><tt:Minor>6</tt:Minor></tds:Version></tds:Service>` +
					`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/ptz/wsdl</tds:Namespace><tds:XAddr>http://192.168.1.253/onvif/PTZ</tds:XAddr><tds:Version><tt:Major>19</tt:Major><tt:Minor>6</tt:Minor></tds:Version></tds:Service>` +
					`</tds:GetServicesResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetScopes"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetScopesResponse><Scopes><ScopeDef>Fixed</ScopeDef><ScopeItem>onvif://www.onvif.org/Profile/S</ScopeItem></Scopes><Scopes><ScopeDef>Fixed</ScopeDef><ScopeItem>onvif://www.onvif.org/Profile/G</ScopeItem></Scopes></GetScopesResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetHostname"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetHostnameResponse><HostnameInformation><Name>celestial-nvr-253</Name></HostnameInformation></GetHostnameResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetDiscoveryMode"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetDiscoveryModeResponse><DiscoveryMode>Discoverable</DiscoveryMode></GetDiscoveryModeResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetNetworkInterfaces"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetNetworkInterfacesResponse><NetworkInterfaces %s="eth0"><Enabled>true</Enabled><Info><Name>eth0</Name><HwAddress>58:5B:69:1D:F0:20</HwAddress><MTU>%d</MTU></Info><IPv4><Enabled>true</Enabled><Config><Manual><Address>%s</Address><PrefixLength>%d</PrefixLength></Manual><DHCP>%t</DHCP></Config></IPv4></NetworkInterfaces></GetNetworkInterfacesResponse></s:Body></s:Envelope>`,
					tokAttr, netMTU, netIP, netPrefix, netDHCP)))
			case strings.Contains(txt, "SetNetworkInterfaces"):
				var req struct {
					Body struct {
						Set struct {
							Iface struct {
								MTU  int `xml:"MTU"`
								IPv4 struct {
									Manual struct {
										Address      string `xml:"Address"`
										PrefixLength int    `xml:"PrefixLength"`
									} `xml:"Manual"`
									DHCP bool `xml:"DHCP"`
								} `xml:"IPv4"`
							} `xml:"NetworkInterface"`
						} `xml:"SetNetworkInterfaces"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					if req.Body.Set.Iface.MTU > 0 {
						netMTU = req.Body.Set.Iface.MTU
					}
					netDHCP = req.Body.Set.Iface.IPv4.DHCP
					if req.Body.Set.Iface.IPv4.Manual.Address != "" {
						netIP = req.Body.Set.Iface.IPv4.Manual.Address
						netPrefix = req.Body.Set.Iface.IPv4.Manual.PrefixLength
					}
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetNetworkInterfacesResponse><RebootNeeded>false</RebootNeeded></SetNetworkInterfacesResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetDNS"):
				var mans strings.Builder
				for _, d := range dnsManual {
					fmt.Fprintf(&mans, `<DNSManual><Type>IPv4</Type><IPv4Address>%s</IPv4Address></DNSManual>`, d)
				}
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetDNSResponse><DNSInformation><FromDHCP>%t</FromDHCP>%s</DNSInformation></GetDNSResponse></s:Body></s:Envelope>`,
					dnsFromDHC, mans.String())))
			case strings.Contains(txt, "SetDNS"):
				var req struct {
					Body struct {
						Set struct {
							FromDHCP  bool `xml:"FromDHCP"`
							DNSManual []struct {
								IPv4 string `xml:"IPv4Address"`
							} `xml:"DNSManual"`
						} `xml:"SetDNS"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					dnsFromDHC = req.Body.Set.FromDHCP
					dnsManual = nil
					for _, d := range req.Body.Set.DNSManual {
						dnsManual = append(dnsManual, d.IPv4)
					}
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetDNSResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetNetworkDefaultGateway"):
				var gws strings.Builder
				for _, g := range gwList {
					fmt.Fprintf(&gws, `<IPv4Address>%s</IPv4Address>`, g)
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetNetworkDefaultGatewayResponse><NetworkGateway>` + gws.String() + `</NetworkGateway></GetNetworkDefaultGatewayResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "SetNetworkDefaultGateway"):
				var req struct {
					Body struct {
						Set struct {
							IPv4 []string `xml:"IPv4Address"`
						} `xml:"SetNetworkDefaultGateway"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					gwList = req.Body.Set.IPv4
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetNetworkDefaultGatewayResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetNetworkProtocols"):
				var pb strings.Builder
				for _, p := range protocols {
					fmt.Fprintf(&pb, `<NetworkProtocols><Name>%s</Name><Enabled>%t</Enabled><Port>%d</Port></NetworkProtocols>`, p.Name, p.Enabled, p.Port)
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetNetworkProtocolsResponse>` + pb.String() + `</GetNetworkProtocolsResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "SetNetworkProtocols"):
				var req struct {
					Body struct {
						Set struct {
							List []struct {
								Name    string `xml:"Name"`
								Enabled bool   `xml:"Enabled"`
								Ports   []int  `xml:"Port"`
							} `xml:"NetworkProtocols"`
						} `xml:"SetNetworkProtocols"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					protocols = nil
					for _, p := range req.Body.Set.List {
						port0 := 0
						if len(p.Ports) > 0 {
							port0 = p.Ports[0]
						}
						protocols = append(protocols, ONVIFNetworkProtocol{Name: p.Name, Enabled: p.Enabled, Ports: p.Ports, Port: port0})
					}
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetNetworkProtocolsResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetSystemDateAndTime"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetSystemDateAndTimeResponse><SystemDateAndTime><DateTimeType>%s</DateTimeType><DaylightSavings>%t</DaylightSavings><TimeZone><TZ>%s</TZ></TimeZone><UTCDateTime><Time><Hour>6</Hour><Minute>12</Minute><Second>0</Second></Time><Date><Year>2026</Year><Month>12</Month><Day>7</Day></Date></UTCDateTime><LocalDateTime><Time><Hour>17</Hour><Minute>12</Minute><Second>0</Second></Time><Date><Year>2026</Year><Month>12</Month><Day>7</Day></Date></LocalDateTime></SystemDateAndTime></GetSystemDateAndTimeResponse></s:Body></s:Envelope>`,
					dtType, dtDST, dtTZ)))
			case strings.Contains(txt, "SetSystemDateAndTime"):
				var req struct {
					Body struct {
						Set struct {
							DateTimeType    string `xml:"DateTimeType"`
							DaylightSavings bool   `xml:"DaylightSavings"`
							TimeZone        struct {
								TZ string `xml:"TZ"`
							} `xml:"TimeZone"`
						} `xml:"SetSystemDateAndTime"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					dtType = req.Body.Set.DateTimeType
					dtDST = req.Body.Set.DaylightSavings
					if req.Body.Set.TimeZone.TZ != "" {
						dtTZ = req.Body.Set.TimeZone.TZ
					}
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetSystemDateAndTimeResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetNTP"):
				var nb strings.Builder
				for _, h := range ntpHosts {
					fmt.Fprintf(&nb, `<NTPManual><Type>DNS</Type><DNSname>%s</DNSname></NTPManual>`, h)
				}
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetNTPResponse><NTPInformation><FromDHCP>%t</FromDHCP>%s</NTPInformation></GetNTPResponse></s:Body></s:Envelope>`,
					ntpDHCP, nb.String())))
			case strings.Contains(txt, "SetNTP"):
				var req struct {
					Body struct {
						Set struct {
							FromDHCP  bool `xml:"FromDHCP"`
							NTPManual []struct {
								DNS  string `xml:"DNSname"`
								IPv4 string `xml:"IPv4Address"`
							} `xml:"NTPManual"`
						} `xml:"SetNTP"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					ntpDHCP = req.Body.Set.FromDHCP
					ntpHosts = nil
					for _, n := range req.Body.Set.NTPManual {
						if n.DNS != "" {
							ntpHosts = append(ntpHosts, n.DNS)
						} else if n.IPv4 != "" {
							ntpHosts = append(ntpHosts, n.IPv4)
						}
					}
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetNTPResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetUsers"):
				var ub strings.Builder
				for name, lvl := range users {
					// Deliberately include a <Password> element on the wire to verify client NEVER parses or leaks it.
					fmt.Fprintf(&ub, `<User><Username>%s</Username><Password>must-never-leak</Password><UserLevel>%s</UserLevel></User>`, name, lvl)
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetUsersResponse>` + ub.String() + `</GetUsersResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "CreateUsers"):
				var req struct {
					Body struct {
						Create struct {
							User struct {
								Username  string `xml:"Username"`
								UserLevel string `xml:"UserLevel"`
							} `xml:"User"`
						} `xml:"CreateUsers"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil && req.Body.Create.User.Username != "" {
					users[req.Body.Create.User.Username] = req.Body.Create.User.UserLevel
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><CreateUsersResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "DeleteUsers"):
				var req struct {
					Body struct {
						Del struct {
							Username string `xml:"Username"`
						} `xml:"DeleteUsers"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					delete(users, req.Body.Del.Username)
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><DeleteUsersResponse/></s:Body></s:Envelope>`))
			}

		// Deliberately return 404 on /onvif/Media2 and serve /onvif/media2 to verify lowercase path fallback!
		case "/onvif/Media2":
			w.WriteHeader(http.StatusNotFound)
		case "/onvif/media2":
			switch {
			case strings.Contains(txt, "GetVideoEncoderConfigurationOptions"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetVideoEncoderConfigurationOptionsResponse>` +
					`<Options GovLengthRange="6 90" FrameRatesSupported="25 20 15 10 5 1" ProfilesSupported="Main Main10" ConstantBitRateSupported="true">` +
					`<Encoding>H265</Encoding>` +
					`<QualityRange><Min>1.0</Min><Max>6.0</Max></QualityRange>` +
					`<ResolutionsAvailable><Width>3072</Width><Height>2048</Height></ResolutionsAvailable>` +
					`<ResolutionsAvailable><Width>2880</Width><Height>1620</Height></ResolutionsAvailable>` +
					`<BitrateRange><Min>64</Min><Max>8192</Max></BitrateRange>` +
					`</Options>` +
					`<Options GovLengthRange="6 90" FrameRatesSupported="25 20 15" ProfilesSupported="Main High" ConstantBitRateSupported="true">` +
					`<Encoding>H264</Encoding>` +
					`<QualityRange><Min>1.0</Min><Max>6.0</Max></QualityRange>` +
					`<ResolutionsAvailable><Width>1920</Width><Height>1080</Height></ResolutionsAvailable>` +
					`<BitrateRange><Min>64</Min><Max>6144</Max></BitrateRange>` +
					`</Options>` +
					`</GetVideoEncoderConfigurationOptionsResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetVideoEncoderConfigurations"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetVideoEncoderConfigurationsResponse><Configurations %s="entities_2_0_2" GovLength="%d" Profile="%s"><Name>entities_2_0_2</Name><UseCount>2</UseCount><Encoding>%s</Encoding><Resolution><Width>%d</Width><Height>%d</Height></Resolution><RateControl ConstantBitRate="%t"><FrameRateLimit>%g</FrameRateLimit><BitrateLimit>%d</BitrateLimit></RateControl><Quality>4</Quality></Configurations></GetVideoEncoderConfigurationsResponse></s:Body></s:Envelope>`,
					tokAttr, encGOP, encProfile, encCodec, encWidth, encHeight, encCBR, encFPS, encBitrate)))
			case strings.Contains(txt, "SetVideoEncoderConfiguration"):
				var req struct {
					Body struct {
						Set struct {
							Cfg struct {
								GovLength  int    `xml:"GovLength,attr"`
								Profile    string `xml:"Profile,attr"`
								Encoding   string `xml:"Encoding"`
								Resolution struct {
									Width  int `xml:"Width"`
									Height int `xml:"Height"`
								} `xml:"Resolution"`
								RateControl struct {
									CBR          bool    `xml:"ConstantBitRate,attr"`
									FrameRate    float64 `xml:"FrameRateLimit"`
									BitrateLimit int     `xml:"BitrateLimit"`
								} `xml:"RateControl"`
							} `xml:"Configuration"`
						} `xml:"SetVideoEncoderConfiguration"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					c := req.Body.Set.Cfg
					encGOP = c.GovLength
					encProfile = c.Profile
					encCodec = c.Encoding
					encWidth = c.Resolution.Width
					encHeight = c.Resolution.Height
					encCBR = c.RateControl.CBR
					encFPS = c.RateControl.FrameRate
					encBitrate = c.RateControl.BitrateLimit
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetVideoEncoderConfigurationResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetOSDOptions"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetOSDOptionsResponse><OSDOptions><MaximumNumberOfOSDs Total="4" PlainText="2" DateAndTime="1"/><PositionOption>UpperLeft</PositionOption><PositionOption>LowerLeft</PositionOption><PositionOption>Custom</PositionOption><TextOption><Type>Plain</Type><Type>DateAndTime</Type><DateFormat>dd/MM/yyyy</DateFormat><DateFormat>yyyy-MM-dd</DateFormat><TimeFormat>hh:mm:ss tt</TimeFormat><TimeFormat>HH:mm:ss</TimeFormat><FontSizeRange><Min>12</Min><Max>48</Max></FontSizeRange></TextOption></OSDOptions></GetOSDOptionsResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetOSDs"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetOSDsResponse>`+
					`<OSDs %s="osd_16_1"><VideoSourceConfigurationToken>entities_16_0_1</VideoSourceConfigurationToken><Type>Text</Type><Position><Type>Custom</Type><Pos x="%g" y="%g"/></Position><TextString><Type>DateAndTime</Type><DateFormat>%s</DateFormat><TimeFormat>%s</TimeFormat><FontSize>%d</FontSize></TextString></OSDs>`+
					`<OSDs %s="osd_16_2"><VideoSourceConfigurationToken>entities_16_0_1</VideoSourceConfigurationToken><Type>Text</Type><Position><Type>Custom</Type><Pos x="%g" y="%g"/></Position><TextString><Type>Plain</Type><FontSize>%d</FontSize><PlainText>%s</PlainText></TextString></OSDs>`+
					`</GetOSDsResponse></s:Body></s:Envelope>`,
					tokAttr, osdDateX, osdDateY, osdDateFmt, osdTimeFmt, osdDateSize,
					tokAttr, osdPlainX, osdPlainY, osdPlainSize, osdPlainText)))
			case strings.Contains(txt, "SetOSD"):
				var req struct {
					Body struct {
						Set struct {
							OSD struct {
								Token    string `xml:"token,attr"`
								Position struct {
									Pos struct {
										X float64 `xml:"x,attr"`
										Y float64 `xml:"y,attr"`
									} `xml:"Pos"`
								} `xml:"Position"`
								TS struct {
									Type       string `xml:"Type"`
									DateFormat string `xml:"DateFormat"`
									TimeFormat string `xml:"TimeFormat"`
									FontSize   int    `xml:"FontSize"`
									PlainText  string `xml:"PlainText"`
								} `xml:"TextString"`
							} `xml:"OSD"`
						} `xml:"SetOSD"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					o := req.Body.Set.OSD
					if o.TS.Type == "Plain" {
						osdPlainText = o.TS.PlainText
						osdPlainX = o.Position.Pos.X
						osdPlainY = o.Position.Pos.Y
						osdPlainSize = o.TS.FontSize
					} else {
						osdDateFmt = o.TS.DateFormat
						osdTimeFmt = o.TS.TimeFormat
						osdDateX = o.Position.Pos.X
						osdDateY = o.Position.Pos.Y
						osdDateSize = o.TS.FontSize
					}
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetOSDResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetAudioEncoderConfigurationOptions"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetAudioEncoderConfigurationOptionsResponse>` +
					`<Options><Encoding>PCMU</Encoding><BitrateList><Items>64</Items></BitrateList><SampleRateList><Items>8</Items></SampleRateList></Options>` +
					`<Options><Encoding>AAC</Encoding><BitrateList><Items>64</Items><Items>128</Items></BitrateList><SampleRateList><Items>8</Items><Items>16</Items></SampleRateList></Options>` +
					`</GetAudioEncoderConfigurationOptionsResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetAudioEncoderConfigurations"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetAudioEncoderConfigurationsResponse><Configurations %s="entities_2_0_4"><Name>entities_2_0_4</Name><UseCount>2</UseCount><Encoding>%s</Encoding><Bitrate>%d</Bitrate><SampleRate>%d</SampleRate></Configurations></GetAudioEncoderConfigurationsResponse></s:Body></s:Envelope>`,
					tokAttr, audCodec, audBitrate, audSampleRate)))
			case strings.Contains(txt, "SetAudioEncoderConfiguration"):
				var req struct {
					Body struct {
						Set struct {
							Cfg struct {
								Encoding   string `xml:"Encoding"`
								Bitrate    int    `xml:"Bitrate"`
								SampleRate int    `xml:"SampleRate"`
							} `xml:"Configuration"`
						} `xml:"SetAudioEncoderConfiguration"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					audCodec = req.Body.Set.Cfg.Encoding
					audBitrate = req.Body.Set.Cfg.Bitrate
					audSampleRate = req.Body.Set.Cfg.SampleRate
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetAudioEncoderConfigurationResponse/></s:Body></s:Envelope>`))
			}

		case "/onvif/Imaging":
			// For ch0=0 (ch1=1), reject entities_1_0_1 to exercise DeviceIO.GetVideoSources discovery -> CustomVS_1!
			if strings.Contains(txt, "entities_1_0_1") {
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:NoSource</s:Value></s:Subcode></s:Code><s:Reason><s:Text>NoSource</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`))
				return
			}
			switch {
			case strings.Contains(txt, "GetImagingSettings"):
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetImagingSettingsResponse><ImagingSettings>`+
					`<BacklightCompensation><Mode>%s</Mode><Level>%g</Level></BacklightCompensation>`+
					`<Brightness>%g</Brightness><ColorSaturation>%g</ColorSaturation><Contrast>%g</Contrast>`+
					`<IrCutFilter>%s</IrCutFilter><Sharpness>%g</Sharpness>`+
					`<WideDynamicRange><Mode>%s</Mode><Level>%g</Level></WideDynamicRange>`+
					`<WhiteBalance><Mode>%s</Mode><CrGain>%g</CrGain><CbGain>%g</CbGain></WhiteBalance>`+
					`</ImagingSettings></GetImagingSettingsResponse></s:Body></s:Envelope>`,
					imgBLCMode, imgBLCLevel, imgBright, imgSat, imgContrast, imgIRCut, imgSharp,
					imgWDRMode, imgWDRLevel, imgWBMode, imgWBCr, imgWBCb)))
			case strings.Contains(txt, "SetImagingSettings"):
				lastSetImgXML = txt
				var req struct {
					Body struct {
						Set struct {
							S struct {
								Brightness      *float64 `xml:"Brightness"`
								ColorSaturation *float64 `xml:"ColorSaturation"`
								Contrast        *float64 `xml:"Contrast"`
								Sharpness       *float64 `xml:"Sharpness"`
								IrCutFilter     string   `xml:"IrCutFilter"`
								BLC             *struct {
									Mode  string  `xml:"Mode"`
									Level float64 `xml:"Level"`
								} `xml:"BacklightCompensation"`
								WDR *struct {
									Mode  string  `xml:"Mode"`
									Level float64 `xml:"Level"`
								} `xml:"WideDynamicRange"`
								WB *struct {
									Mode   string  `xml:"Mode"`
									CrGain float64 `xml:"CrGain"`
									CbGain float64 `xml:"CbGain"`
								} `xml:"WhiteBalance"`
							} `xml:"ImagingSettings"`
						} `xml:"SetImagingSettings"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					s := req.Body.Set.S
					if s.Brightness != nil {
						imgBright = *s.Brightness
					}
					if s.ColorSaturation != nil {
						imgSat = *s.ColorSaturation
					}
					if s.Contrast != nil {
						imgContrast = *s.Contrast
					}
					if s.Sharpness != nil {
						imgSharp = *s.Sharpness
					}
					if s.IrCutFilter != "" {
						imgIRCut = s.IrCutFilter
					}
					if s.BLC != nil {
						imgBLCMode = s.BLC.Mode
						imgBLCLevel = s.BLC.Level
					}
					if s.WDR != nil {
						imgWDRMode = s.WDR.Mode
						imgWDRLevel = s.WDR.Level
					}
					if s.WB != nil {
						imgWBMode = s.WB.Mode
						imgWBCr = s.WB.CrGain
						imgWBCb = s.WB.CbGain
					}
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetImagingSettingsResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetOptions"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetOptionsResponse><ImagingOptions>` +
					`<BacklightCompensation><Mode>OFF</Mode><Mode>ON</Mode><Level><Min>0</Min><Max>100</Max></Level></BacklightCompensation>` +
					`<Brightness><Min>0</Min><Max>100</Max></Brightness>` +
					`<ColorSaturation><Min>0</Min><Max>100</Max></ColorSaturation>` +
					`<Contrast><Min>0</Min><Max>100</Max></Contrast>` +
					`<IrCutFilterModes>ON</IrCutFilterModes><IrCutFilterModes>OFF</IrCutFilterModes><IrCutFilterModes>AUTO</IrCutFilterModes>` +
					`<Sharpness><Min>0</Min><Max>255</Max></Sharpness>` +
					`<WideDynamicRange><Mode>OFF</Mode><Mode>ON</Mode><Level><Min>0</Min><Max>100</Max></Level></WideDynamicRange>` +
					`<WhiteBalance><Mode>AUTO</Mode><Mode>MANUAL</Mode><YrGain><Min>0</Min><Max>100</Max></YrGain><YbGain><Min>0</Min><Max>100</Max></YbGain></WhiteBalance>` +
					`</ImagingOptions></GetOptionsResponse></s:Body></s:Envelope>`))
			}

		case "/onvif/DeviceIO":
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetVideoSourcesResponse><Token>CustomVS_1</Token><Token>entities_2_0_1</Token></GetVideoSourcesResponse></s:Body></s:Envelope>`))

		case "/onvif/Media1":
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetProfilesResponse><Profiles ` + tokAttr + `="MainProfile_1"><Name>ch1</Name><VideoSourceConfiguration ` + tokAttr + `="VSC_1"><SourceToken>CustomVS_1</SourceToken></VideoSourceConfiguration></Profiles><Profiles ` + tokAttr + `="Profile_2_0"><Name>ch2</Name></Profiles></GetProfilesResponse></s:Body></s:Envelope>`))

		case "/onvif/PTZ":
			// Reject Profile_1_0 to exercise Media1.GetProfiles discovery -> MainProfile_1!
			if strings.Contains(txt, "Profile_1_0") {
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:NoProfile</s:Value></s:Subcode></s:Code><s:Reason><s:Text>NoProfile</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`))
				return
			}
			switch {
			case strings.Contains(txt, "ContinuousMove"):
				ptzMoved = txt
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><ContinuousMoveResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "Stop"):
				ptzStopped = true
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><StopResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetPresets"):
				var pb strings.Builder
				for _, p := range ptzPresets {
					fmt.Fprintf(&pb, `<Preset %s="%s"><Name>%s</Name><PTZPosition><PanTilt x="%g" y="%g"/><Zoom x="%g"/></PTZPosition></Preset>`,
						tokAttr, p.Token, p.Name, p.Pan, p.Tilt, p.Zoom)
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetPresetsResponse>` + pb.String() + `</GetPresetsResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GotoPreset"):
				ptzGoto = txt
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GotoPresetResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "SetPreset"):
				var req struct {
					Body struct {
						Set struct {
							Name  string `xml:"PresetName"`
							Token string `xml:"PresetToken"`
						} `xml:"SetPreset"`
					} `xml:"Body"`
				}
				assigned := "2"
				if err := xml.Unmarshal(body, &req); err == nil {
					if req.Body.Set.Token != "" {
						assigned = req.Body.Set.Token
					}
					ptzPresets[assigned] = ONVIFPTZPreset{Token: assigned, Name: req.Body.Set.Name}
				}
				w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetPresetResponse><PresetToken>%s</PresetToken></SetPresetResponse></s:Body></s:Envelope>`, assigned)))
			case strings.Contains(txt, "RemovePreset"):
				var req struct {
					Body struct {
						Rem struct {
							Token string `xml:"PresetToken"`
						} `xml:"RemovePreset"`
					} `xml:"Body"`
				}
				if err := xml.Unmarshal(body, &req); err == nil {
					delete(ptzPresets, req.Body.Rem.Token)
				}
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><RemovePresetResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetStatus"):
				w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetStatusResponse><PTZStatus><Position><PanTilt x="0.25" y="-0.5"/><Zoom x="0.1"/></Position><MoveStatus><PanTilt>IDLE</PanTilt><Zoom>IDLE</Zoom></MoveStatus><UtcTime>2026-12-07T06:12:00Z</UtcTime></PTZStatus></GetStatusResponse></s:Body></s:Envelope>`))
			}

		// Deliberately return 404 on /onvif/SearchRecording and serve /onvif/search to verify fallback!
		case "/onvif/SearchRecording":
			w.WriteHeader(http.StatusNotFound)
		case "/onvif/search":
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetRecordingSummaryResponse><Summary><DataFrom>2026-11-14T00:28:00Z</DataFrom><DataUntil>2026-12-07T06:12:00Z</DataUntil><NumberRecordings>16</NumberRecordings></Summary></GetRecordingSummaryResponse></s:Body></s:Envelope>`))

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	host, port := hostPortFromServer(t, srv)
	cl := New(host, port, testFixtureUser, testFixtureCred, 3*time.Second)

	// --- 1. Services, Scopes, Hostname, DiscoveryMode ---
	svcs, err := cl.GetServicesONVIF(ctx)
	if err != nil || len(svcs) != 4 || svcs[0].Version != "19.6" {
		t.Fatalf("GetServicesONVIF failed: %+v err=%v", svcs, err)
	}
	scopes, err := cl.GetScopesONVIF(ctx)
	if err != nil || len(scopes) != 2 {
		t.Fatalf("GetScopesONVIF failed: %+v err=%v", scopes, err)
	}
	hn, err := cl.GetHostnameONVIF(ctx)
	if err != nil || hn != "celestial-nvr-253" {
		t.Fatalf("GetHostnameONVIF=%q err=%v", hn, err)
	}
	dm, err := cl.GetDiscoveryModeONVIF(ctx)
	if err != nil || dm != "Discoverable" {
		t.Fatalf("GetDiscoveryModeONVIF=%q err=%v", dm, err)
	}

	// --- 2. Video Encoder Options & Set (via /onvif/media2 fallback!) ---
	vOpts, err := cl.GetVideoEncoderOptionsONVIF(ctx, 1, 0)
	if err != nil {
		t.Fatalf("GetVideoEncoderOptionsONVIF failed: %v", err)
	}
	if vOpts.MaxFPS != 25 || vOpts.GovLength.Min != 6 || vOpts.GovLength.Max != 90 || vOpts.Bitrate.Max != 8192 || len(vOpts.Codecs) != 2 || len(vOpts.Resolutions) != 3 {
		t.Fatalf("unexpected GetVideoEncoderOptionsONVIF: %+v", vOpts)
	}
	newCodec := "H.264"
	newW, newH, newBR, newGOP := 1920, 1080, 2048, 50
	newFPS := 25.0
	newCBR := true
	if err := cl.SetVideoEncoderONVIF(ctx, 1, 0, ONVIFVideoEncoderUpdate{
		Encoding:    &newCodec,
		Width:       &newW,
		Height:      &newH,
		FPS:         &newFPS,
		BitrateKbps: &newBR,
		ConstantBR:  &newCBR,
		GovLength:   &newGOP,
	}); err != nil {
		t.Fatalf("SetVideoEncoderONVIF failed: %v", err)
	}
	si, err := cl.getStreamInfoONVIF(ctx, 1, 0)
	if err != nil || si.Compression != "H.264" || si.Width != 1920 || si.FPS != 25 || si.GOP != 50 || si.BitRate != 2048 || si.BitRateControl != "CBR" {
		t.Fatalf("SetVideoEncoderONVIF did not persist: %+v err=%v", si, err)
	}

	// --- 3. Imaging GET / SET / Options + DeviceIO token discovery ---
	imgCh1, err := cl.GetImagingSettingsONVIF(ctx, 0)
	if err != nil || imgCh1.VideoSourceToken != "CustomVS_1" || imgCh1.Brightness != 50 {
		t.Fatalf("Imaging DeviceIO token discovery failed: %+v err=%v", imgCh1, err)
	}
	imgOpts, err := cl.GetImagingOptionsONVIF(ctx, 1)
	if err != nil || imgOpts.Sharpness == nil || imgOpts.Sharpness.Max != 255 || imgOpts.WhiteBalanceCrGain == nil || imgOpts.WhiteBalanceCrGain.Max != 100 || len(imgOpts.IrCutFilterModes) != 3 {
		t.Fatalf("GetImagingOptionsONVIF unexpected: %+v err=%v", imgOpts, err)
	}
	bVal, sVal, crVal, cbVal, blcLvl, wdrLvl := 68.0, 140.0, 58.0, 42.0, 35.0, 60.0
	wbMan, blcOn, wdrOn, irOn := "MANUAL", "ON", "ON", "ON"
	if err := cl.SetImagingSettingsONVIF(ctx, 1, ONVIFImagingUpdate{
		Brightness:         &bVal,
		Sharpness:          &sVal,
		WhiteBalanceMode:   &wbMan,
		WhiteBalanceCrGain: &crVal,
		WhiteBalanceCbGain: &cbVal,
		BacklightMode:      &blcOn,
		BacklightLevel:     &blcLvl,
		WDRMode:            &wdrOn,
		WDRLevel:           &wdrLvl,
		IrCutFilter:        &irOn,
	}); err != nil {
		t.Fatalf("SetImagingSettingsONVIF failed: %v", err)
	}
	imgAfter, err := cl.GetImagingSettingsONVIF(ctx, 1)
	if err != nil || imgAfter.Brightness != 68 || imgAfter.Sharpness != 140 || imgAfter.IrCutFilter != "ON" ||
		imgAfter.WhiteBalance == nil || imgAfter.WhiteBalance.Mode != "MANUAL" || imgAfter.WhiteBalance.CrGain != 58 || imgAfter.WhiteBalance.CbGain != 42 ||
		imgAfter.BacklightCompensation == nil || imgAfter.BacklightCompensation.Mode != "ON" || imgAfter.BacklightCompensation.Level != 35 ||
		imgAfter.WideDynamicRange == nil || imgAfter.WideDynamicRange.Mode != "ON" || imgAfter.WideDynamicRange.Level != 60 {
		t.Fatalf("Imaging read-back mismatch: %+v err=%v", imgAfter, err)
	}
	// Switching WB back to AUTO and WDR to OFF should omit CrGain/CbGain and WDR Level.
	wbAuto, wdrOff := "AUTO", "OFF"
	if err := cl.SetImagingSettingsONVIF(ctx, 1, ONVIFImagingUpdate{WhiteBalanceMode: &wbAuto, WDRMode: &wdrOff}); err != nil {
		t.Fatalf("SetImagingSettingsONVIF AUTO/OFF failed: %v", err)
	}
	mu.Lock()
	xmlSnap := lastSetImgXML
	mu.Unlock()
	if strings.Contains(xmlSnap, "<tt:CrGain>") {
		t.Fatalf("expected CrGain omitted when WhiteBalance=AUTO, got %s", xmlSnap)
	}

	// --- 4. Media2 OSD GET / SET / Options (Ch16 Table 15!) ---
	ch16OSD, err := cl.GetChannelOSDONVIF(ctx, 15)
	if err != nil || ch16OSD.Plain == nil || ch16OSD.Plain.PlainText != "Table 15" || ch16OSD.DateTime == nil || ch16OSD.DateTime.DateFormat != "dd/MM/yyyy" {
		t.Fatalf("GetChannelOSDONVIF(15) unexpected: %+v err=%v", ch16OSD, err)
	}
	newTitle, newDFmt, newTFmt := "Table 15 VIP", "yyyy-MM-dd", "HH:mm:ss"
	newFS := 24
	if err := cl.SetOSDONVIF(ctx, 15, ONVIFOSDUpdate{
		PlainText:    &newTitle,
		PlainFontSize: &newFS,
		DateFormat:   &newDFmt,
		TimeFormat:   &newTFmt,
		DateFontSize: &newFS,
	}); err != nil {
		t.Fatalf("SetOSDONVIF(15) failed: %v", err)
	}
	ch16After, err := cl.GetChannelOSDONVIF(ctx, 15)
	if err != nil || ch16After.Plain.PlainText != "Table 15 VIP" || ch16After.Plain.FontSize != 24 || ch16After.DateTime.DateFormat != "yyyy-MM-dd" || ch16After.DateTime.TimeFormat != "HH:mm:ss" {
		t.Fatalf("SetOSDONVIF read-back mismatch: %+v err=%v", ch16After, err)
	}
	osdOpts, err := cl.GetOSDOptionsONVIF(ctx, 15)
	if err != nil || osdOpts.MaxTotal != 4 || osdOpts.FontSizeRange.Max != 48 || len(osdOpts.DateFormats) != 2 {
		t.Fatalf("GetOSDOptionsONVIF unexpected: %+v err=%v", osdOpts, err)
	}

	// --- 5. Media2 Audio GET / Options / SET ---
	aud, err := cl.GetAudioEncoderONVIF(ctx, 1)
	if err != nil || aud.Encoding != "G.711U" || aud.Bitrate != 64 || aud.SampleRate != 8 {
		t.Fatalf("GetAudioEncoderONVIF unexpected: %+v err=%v", aud, err)
	}
	audOpts, err := cl.GetAudioEncoderOptionsONVIF(ctx, 1)
	if err != nil || len(audOpts) != 2 || audOpts[1].Encoding != "AAC" {
		t.Fatalf("GetAudioEncoderOptionsONVIF unexpected: %+v err=%v", audOpts, err)
	}
	aacEnc := "AAC"
	aacBR, aacSR := 128, 16
	if err := cl.SetAudioEncoderONVIF(ctx, 1, ONVIFAudioEncoderUpdate{Encoding: &aacEnc, Bitrate: &aacBR, SampleRate: &aacSR}); err != nil {
		t.Fatalf("SetAudioEncoderONVIF failed: %v", err)
	}
	audAfter, err := cl.GetAudioEncoderONVIF(ctx, 1)
	if err != nil || audAfter.Encoding != "AAC" || audAfter.Bitrate != 128 || audAfter.SampleRate != 16 {
		t.Fatalf("SetAudioEncoderONVIF read-back mismatch: %+v err=%v", audAfter, err)
	}

	// --- 6. Device Network, DNS, Gateway, Protocols ---
	nics, err := cl.GetNetworkInterfacesONVIF(ctx)
	if err != nil || len(nics) != 1 || nics[0].HwAddress != "58:5B:69:1D:F0:20" || nics[0].SubnetMask != "255.255.255.0" || nics[0].MTU != 1500 {
		t.Fatalf("GetNetworkInterfacesONVIF unexpected: %+v err=%v", nics, err)
	}
	newMTU := 1480
	dhcpOff := false
	if _, err := cl.SetNetworkInterfacesONVIF(ctx, ONVIFNetworkInterfaceUpdate{
		Token:      "eth0",
		MTU:        &newMTU,
		DHCP:       &dhcpOff,
		Address:    "192.168.1.250",
		SubnetMask: "255.255.255.0",
	}); err != nil {
		t.Fatalf("SetNetworkInterfacesONVIF failed: %v", err)
	}
	nicsAfter, _ := cl.GetNetworkInterfacesONVIF(ctx)
	if nicsAfter[0].Address != "192.168.1.250" || nicsAfter[0].MTU != 1480 {
		t.Fatalf("SetNetworkInterfacesONVIF read-back mismatch: %+v", nicsAfter)
	}
	if _, err := cl.SetNetworkInterfacesONVIF(ctx, ONVIFNetworkInterfaceUpdate{DHCP: &dhcpOff, Address: "bad-ip"}); err == nil {
		t.Fatalf("expected invalid IPv4 error")
	}

	dnsInfo, err := cl.GetDNSONVIF(ctx)
	if err != nil || len(dnsInfo.Servers) != 2 || dnsInfo.Servers[0] != "8.8.8.8" {
		t.Fatalf("GetDNSONVIF unexpected: %+v err=%v", dnsInfo, err)
	}
	if err := cl.SetDNSONVIF(ctx, "9.9.9.9", "1.0.0.1"); err != nil {
		t.Fatalf("SetDNSONVIF failed: %v", err)
	}
	dnsAfter, _ := cl.GetDNSONVIF(ctx)
	if len(dnsAfter.Servers) != 2 || dnsAfter.Servers[0] != "9.9.9.9" {
		t.Fatalf("SetDNSONVIF read-back mismatch: %+v", dnsAfter)
	}
	if err := cl.SetDNSONVIF(ctx, "not-an-ip", ""); err == nil {
		t.Fatalf("expected invalid DNS IPv4 error")
	}

	gws, err := cl.GetDefaultGatewayONVIF(ctx)
	if err != nil || len(gws) != 1 || gws[0] != "192.168.1.1" {
		t.Fatalf("GetDefaultGatewayONVIF unexpected: %+v err=%v", gws, err)
	}
	if err := cl.SetDefaultGatewayONVIF(ctx, "192.168.1.254"); err != nil {
		t.Fatalf("SetDefaultGatewayONVIF failed: %v", err)
	}
	gwsAfter, _ := cl.GetDefaultGatewayONVIF(ctx)
	if len(gwsAfter) != 1 || gwsAfter[0] != "192.168.1.254" {
		t.Fatalf("SetDefaultGatewayONVIF read-back mismatch: %+v", gwsAfter)
	}
	if err := cl.SetDefaultGatewayONVIF(ctx, "bad-gw"); err == nil {
		t.Fatalf("expected invalid gateway IPv4 error")
	}

	protos, err := cl.GetNetworkProtocolsONVIF(ctx)
	if err != nil || len(protos) != 3 || protos[2].Name != "RTSP" || protos[2].Port != 554 {
		t.Fatalf("GetNetworkProtocolsONVIF unexpected: %+v err=%v", protos, err)
	}
	if err := cl.SetNetworkProtocolsONVIF(ctx, []ONVIFNetworkProtocol{
		{Name: "HTTP", Enabled: true, Port: 8080},
		{Name: "RTSP", Enabled: true, Port: 554},
	}); err != nil {
		t.Fatalf("SetNetworkProtocolsONVIF failed: %v", err)
	}
	protosAfter, _ := cl.GetNetworkProtocolsONVIF(ctx)
	if len(protosAfter) != 2 || protosAfter[0].Port != 8080 {
		t.Fatalf("SetNetworkProtocolsONVIF read-back mismatch: %+v", protosAfter)
	}
	if err := cl.SetNetworkProtocolsONVIF(ctx, []ONVIFNetworkProtocol{{Name: "HTTP", Enabled: true, Port: 70000}}); err == nil {
		t.Fatalf("expected invalid port error")
	}

	// --- 7. Device Time & NTP (Celestial AU POSIX TZ!) ---
	sdt, err := cl.GetSystemDateAndTimeONVIF(ctx)
	if err != nil || sdt.DateTimeType != "NTP" || !sdt.DaylightSavings || sdt.POSIXTZ != "EST-10EST,M10.1.0,M4.1.0/3" || sdt.OffsetMinutes != 660 {
		t.Fatalf("GetSystemDateAndTimeONVIF unexpected: %+v err=%v", sdt, err)
	}
	ictTZ := "ICT-7"
	dstOff := false
	manualTime := time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC)
	if err := cl.SetSystemDateAndTimeONVIF(ctx, ONVIFSystemDateTimeUpdate{
		DateTimeType:    "Manual",
		DaylightSavings: &dstOff,
		POSIXTZ:         &ictTZ,
		UTCDateTime:     &manualTime,
	}); err != nil {
		t.Fatalf("SetSystemDateAndTimeONVIF failed: %v", err)
	}
	sdtAfter, _ := cl.GetSystemDateAndTimeONVIF(ctx)
	if sdtAfter.DateTimeType != "Manual" || sdtAfter.DaylightSavings || sdtAfter.POSIXTZ != "ICT-7" {
		t.Fatalf("SetSystemDateAndTimeONVIF read-back mismatch: %+v", sdtAfter)
	}

	ntp, err := cl.GetNTPONVIF(ctx)
	if err != nil || ntp.FromDHCP || len(ntp.Servers) != 1 || ntp.Servers[0] != "time.windows.com" {
		t.Fatalf("GetNTPONVIF unexpected: %+v err=%v", ntp, err)
	}
	if err := cl.SetNTPONVIF(ctx, []string{"pool.ntp.org", "192.168.1.1"}); err != nil {
		t.Fatalf("SetNTPONVIF failed: %v", err)
	}
	ntpAfter, _ := cl.GetNTPONVIF(ctx)
	if len(ntpAfter.Servers) != 2 || ntpAfter.Servers[0] != "pool.ntp.org" || ntpAfter.Servers[1] != "192.168.1.1" {
		t.Fatalf("SetNTPONVIF read-back mismatch: %+v", ntpAfter)
	}

	// --- 8. PTZ Move / Stop / Presets / Status (+ Profile discovery on ch0=0) ---
	if err := cl.PTZContinuousMoveONVIF(ctx, 0, 2.5, -0.5, 0.25); err != nil {
		t.Fatalf("PTZContinuousMoveONVIF (with profile discovery) failed: %v", err)
	}
	mu.Lock()
	movedXML := ptzMoved
	mu.Unlock()
	if !strings.Contains(movedXML, "MainProfile_1") || !strings.Contains(movedXML, `x="1" y="-0.5"`) || !strings.Contains(movedXML, `Zoom x="0.25"`) {
		t.Fatalf("unexpected PTZ ContinuousMove XML: %s", movedXML)
	}
	if err := cl.PTZStopONVIF(ctx, 1); err != nil {
		t.Fatalf("PTZStopONVIF failed: %v", err)
	}
	mu.Lock()
	stopped := ptzStopped
	mu.Unlock()
	if !stopped {
		t.Fatalf("expected PTZ Stop recorded")
	}

	presets, err := cl.GetPTZPresetsONVIF(ctx, 1)
	if err != nil || len(presets) != 1 || presets[0].Token != "1" || presets[0].Name != "Table1" {
		t.Fatalf("GetPTZPresetsONVIF unexpected: %+v err=%v", presets, err)
	}
	newTok, err := cl.SetPTZPresetONVIF(ctx, 1, "", "Table8")
	if err != nil || newTok != "2" {
		t.Fatalf("SetPTZPresetONVIF=%q err=%v", newTok, err)
	}
	if err := cl.GotoPTZPresetONVIF(ctx, 1, "2"); err != nil {
		t.Fatalf("GotoPTZPresetONVIF failed: %v", err)
	}
	mu.Lock()
	gotGoto := ptzGoto
	mu.Unlock()
	if !strings.Contains(gotGoto, "<tptz:PresetToken>2</tptz:PresetToken>") {
		t.Fatalf("unexpected GotoPreset XML: %s", gotGoto)
	}
	if err := cl.RemovePTZPresetONVIF(ctx, 1, "2"); err != nil {
		t.Fatalf("RemovePTZPresetONVIF failed: %v", err)
	}
	presetsAfter, _ := cl.GetPTZPresetsONVIF(ctx, 1)
	if len(presetsAfter) != 1 {
		t.Fatalf("expected 1 preset after RemovePreset, got %+v", presetsAfter)
	}
	ptzSt, err := cl.GetPTZStatusONVIF(ctx, 1)
	if err != nil || ptzSt.Pan != 0.25 || ptzSt.Tilt != -0.5 || ptzSt.PanTiltSt != "IDLE" {
		t.Fatalf("GetPTZStatusONVIF unexpected: %+v err=%v", ptzSt, err)
	}

	// --- 9. Users GET / Create / Delete + ZERO Password Leak ---
	uType := reflect.TypeOf(ONVIFUser{})
	for i := 0; i < uType.NumField(); i++ {
		if strings.Contains(strings.ToLower(uType.Field(i).Name), "pass") {
			t.Fatalf("ONVIFUser MUST NOT have a password field: found %s", uType.Field(i).Name)
		}
	}
	gotUsers, err := cl.GetUsersONVIF(ctx)
	if err != nil || len(gotUsers) != 1 || gotUsers[0].Username != "rtsp" || gotUsers[0].UserLevel != "Administrator" {
		t.Fatalf("GetUsersONVIF unexpected: %+v err=%v", gotUsers, err)
	}
	if err := cl.CreateUsersONVIF(ctx, "operator1", testFixtureCred, "Operator"); err != nil {
		t.Fatalf("CreateUsersONVIF failed: %v", err)
	}
	gotUsers2, _ := cl.GetUsersONVIF(ctx)
	if len(gotUsers2) != 2 {
		t.Fatalf("expected 2 users after CreateUsers, got %+v", gotUsers2)
	}
	if err := cl.DeleteUsersONVIF(ctx, "operator1"); err != nil {
		t.Fatalf("DeleteUsersONVIF failed: %v", err)
	}
	gotUsers3, _ := cl.GetUsersONVIF(ctx)
	if len(gotUsers3) != 1 {
		t.Fatalf("expected 1 user after DeleteUsers, got %+v", gotUsers3)
	}

	// --- 10. Recording Summary (via /onvif/search fallback!) ---
	summary, err := cl.GetRecordingSummaryONVIF(ctx)
	if err != nil {
		t.Fatalf("GetRecordingSummaryONVIF failed: %v", err)
	}
	if summary.NumberRecordings != 16 || summary.DataFrom.Year() != 2026 || summary.DataFrom.Month() != 11 || summary.DataUntil.Month() != 12 {
		t.Fatalf("GetRecordingSummaryONVIF unexpected: %+v", summary)
	}

	// --- 11. Concurrent -race check on timezone cache + read/write ONVIF calls ---
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, _ = cl.GetSystemDateAndTimeONVIF(ctx)
			_ = cl.GetNVRTimezoneLocation(ctx)
			_, _ = cl.GetImagingSettingsONVIF(ctx, 1)
			_, _ = cl.GetRecordingSummaryONVIF(ctx)
			if idx%2 == 0 {
				tz := "EST-10EST,M10.1.0,M4.1.0/3"
				_ = cl.SetSystemDateAndTimeONVIF(ctx, ONVIFSystemDateTimeUpdate{DateTimeType: "NTP", POSIXTZ: &tz})
			}
		}(i)
	}
	wg.Wait()
}

func TestONVIFSOAPFaultClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		if strings.Contains(txt, "GetSystemLog") {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Receiver</s:Value><s:Subcode><s:Value>ter:ActionNotSupported</s:Value></s:Subcode></s:Code><s:Reason><s:Text>Not implemented</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`))
			return
		}
		w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>ter:NotAuthorized</s:Value></s:Subcode></s:Code><s:Reason><s:Text>Auth required</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`))
	}))
	defer srv.Close()

	ctx := context.Background()
	host, port := hostPortFromServer(t, srv)
	cl := New(host, port, testFixtureUser, testFixtureCred, 3*time.Second)

	if _, err := cl.soapCall(ctx, "/onvif/device_service", `<tds:GetSystemLog/>`); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for ActionNotSupported fault, got %v", err)
	}
	if _, err := cl.soapCall(ctx, "/onvif/device_service", `<tds:GetUsers/>`); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed for NotAuthorized fault, got %v", err)
	}
}
