package onvif

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testFixtureUser    = "admin"
	testFixtureCred    = "fixture-sample-key-99"
	testAltFixtureCred = "fixture-updated-key-88"
)

func makeValidTestJPEG() []byte {
	buf := make([]byte, 512)
	buf[0] = 0xff
	buf[1] = 0xd8
	buf[2] = 0xff
	buf[3] = 0xe0
	buf[len(buf)-2] = 0xff
	buf[len(buf)-1] = 0xd9
	return buf
}

// verifyWSSE parses the WS-UsernameToken header from a SOAP request, verifies
// the SHA-1 PasswordDigest against expectedSecret, and checks timestamp drift
// against serverNow within maxDrift.
func verifyWSSE(body []byte, expectedUser, expectedSecret string, serverNow time.Time, maxDrift time.Duration) (bool, time.Duration, string) {
	var env struct {
		Header struct {
			Security struct {
				Token struct {
					Username string `xml:"Username"`
					Digest   string `xml:"Password"`
					Nonce    string `xml:"Nonce"`
					Created  string `xml:"Created"`
				} `xml:"UsernameToken"`
			} `xml:"Security"`
		} `xml:"Header"`
	}
	if err := xml.Unmarshal(body, &env); err != nil {
		return false, 0, "xml decode failed"
	}
	tok := env.Header.Security.Token
	if tok.Username != expectedUser {
		return false, 0, "user mismatch"
	}
	created, err := time.Parse(time.RFC3339, strings.TrimSpace(tok.Created))
	if err != nil {
		return false, 0, "bad created timestamp"
	}
	drift := created.Sub(serverNow)
	if drift < 0 {
		drift = -drift
	}
	if maxDrift > 0 && drift > maxDrift {
		return false, drift, fmt.Sprintf("clock drift %v > %v", drift, maxDrift)
	}
	nonceBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(tok.Nonce))
	if err != nil {
		return false, drift, "bad nonce b64"
	}
	h := sha1.New()
	h.Write(nonceBytes)
	h.Write([]byte(strings.TrimSpace(tok.Created)))
	h.Write([]byte(expectedSecret))
	want := base64.StdEncoding.EncodeToString(h.Sum(nil))
	if want != strings.TrimSpace(tok.Digest) {
		return false, drift, "digest mismatch"
	}
	return true, drift, ""
}

func soapOK(inner string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>` + inner + `</s:Body></s:Envelope>`
}

func soapFault(subcode, reason string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value><s:Subcode><s:Value>%s</s:Value></s:Subcode></s:Code><s:Reason><s:Text xml:lang="en">%s</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`, subcode, reason)
}

func TestRewriteXAddrSanitizer(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		scheme string
		host   string
		port   int
		want   string
	}{
		{
			name:   "herospeed_empty_port",
			raw:    "http://192.168.77.146:/onvif/DeviceIO",
			scheme: "http",
			host:   "192.168.77.146",
			port:   80,
			want:   "http://192.168.77.146:80/onvif/DeviceIO",
		},
		{
			name:   "placeholder_camera_ip",
			raw:    "http://Camera-IP/onvif/recording_service",
			scheme: "http",
			host:   "10.20.30.40",
			port:   8080,
			want:   "http://10.20.30.40:8080/onvif/recording_service",
		},
		{
			name:   "nat_preserve_path_and_query",
			raw:    "http://192.168.1.99:80/onvif/media_service?profile=1&v=2",
			scheme: "https",
			host:   "203.0.113.5",
			port:   8443,
			want:   "https://203.0.113.5:8443/onvif/media_service?profile=1&v=2",
		},
		{
			name:   "relative_path",
			raw:    "/onvif/Media2",
			scheme: "http",
			host:   "192.168.1.50",
			port:   2020,
			want:   "http://192.168.1.50:2020/onvif/Media2",
		},
		{
			name:   "ipv6_target",
			raw:    "http://192.168.77.71/onvif",
			scheme: "http",
			host:   "::1",
			port:   18080,
			want:   "http://[::1]:18080/onvif",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := RewriteXAddr(tc.raw, tc.scheme, tc.host, tc.port)
			if got != tc.want {
				t.Fatalf("RewriteXAddr(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestClockOffsetSyncPreventsLockout(t *testing.T) {
	// Simulate a camera whose UTC clock is +2 hours ahead of host UTC and strictly
	// rejects WSSE timestamps drifting by > 10s (matching live Lechange/Imou behavior).
	camNow := time.Now().UTC().Add(2 * time.Hour)
	var mu sync.Mutex
	var unauthTimeCalls, devInfoCalls int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(txt, "GetSystemDateAndTime") {
			unauthTimeCalls++
			now := camNow
			loc := now.Add(7 * time.Hour)
			w.WriteHeader(http.StatusOK)
			fmt.Fprintf(w, soapOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime>`+
				`<tt:DateTimeType>NTP</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings>`+
				`<tt:TimeZone><tt:TZ>CST-7</tt:TZ></tt:TimeZone>`+
				`<tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime>`+
				`<tt:LocalDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:LocalDateTime>`+
				`</tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`),
				now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day(),
				loc.Hour(), loc.Minute(), loc.Second(), loc.Year(), int(loc.Month()), loc.Day())
			return
		}
		if strings.Contains(txt, "GetDeviceInformation") {
			devInfoCalls++
			ok, _, msg := verifyWSSE(body, testFixtureUser, testFixtureCred, camNow, 10*time.Second)
			if !ok {
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(soapFault("ter:NotAuthorized", "You still have 5 attempt(s): "+msg)))
				return
			}
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(soapOK(`<tds:GetDeviceInformationResponse><tds:Manufacturer>Imou</tds:Manufacturer><tds:Model>IPC-C22C-D</tds:Model><tds:FirmwareVersion>2.800</tds:FirmwareVersion><tds:SerialNumber>SN-CLOCK-SYNC</tds:SerialNumber><tds:HardwareId>HW1</tds:HardwareId></tds:GetDeviceInformationResponse>`)))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	cl, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer cl.Close()

	info, err := cl.GetDeviceInformation(context.Background())
	if err != nil {
		t.Fatalf("GetDeviceInformation failed despite clock sync: %v", err)
	}
	if info.SerialNumber != "SN-CLOCK-SYNC" {
		t.Fatalf("unexpected serial: %+v", info)
	}
	off := cl.ClockOffset()
	if off < 115*time.Minute || off > 125*time.Minute {
		t.Fatalf("expected ~2h clock offset, got %v", off)
	}
	if unauthTimeCalls != 1 || devInfoCalls != 1 {
		t.Fatalf("expected 1 unauth GetSystemDateAndTime + 1 GetDeviceInformation, got time=%d dev=%d", unauthTimeCalls, devInfoCalls)
	}
}

func TestHTTPDigestSHA256AndMD5SessSOAPAndSnapshot(t *testing.T) {
	jpegBytes := makeValidTestJPEG()

	for _, alg := range []string{"MD5", "MD5-sess", "SHA-256", "SHA-256-sess"} {
		t.Run("Digest_"+alg, func(t *testing.T) {
			const realm = "ONVIF-Test-Realm"
			const nonce = "abc123def456"
			var sawAuthHeader string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				auth := r.Header.Get("Authorization")
				if !strings.HasPrefix(auth, "Digest ") {
					w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", qop="auth", algorithm=%s, opaque="op123"`, realm, nonce, alg))
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				// Verify the computed digest matches buildDigestAuth!
				chal := digestChallenge{Realm: realm, Nonce: nonce, QOP: "auth", Algorithm: alg, Opaque: "op123"}
				// Extract cnonce & nc from header
				var cnonce, nc, gotResp string
				for _, part := range splitCSVQuoted(strings.TrimPrefix(auth, "Digest ")) {
					kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
					if len(kv) != 2 {
						continue
					}
					k := strings.ToLower(strings.TrimSpace(kv[0]))
					v := strings.Trim(strings.TrimSpace(kv[1]), `"`)
					switch k {
					case "cnonce":
						cnonce = v
					case "nc":
						nc = v
					case "response":
						gotResp = v
					}
				}
				expected := buildDigestAuth(chal, r.Method, r.URL.RequestURI(), testFixtureUser, testFixtureCred, cnonce, nc)
				if !strings.Contains(expected, `response="`+gotResp+`"`) {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				sawAuthHeader = auth

				if r.Method == http.MethodGet && r.URL.Path == "/snap.jpg" {
					w.Header().Set("Content-Type", "image/jpeg")
					w.Write(jpegBytes)
					return
				}
				body, _ := io.ReadAll(r.Body)
				txt := string(body)
				switch {
				case strings.Contains(txt, "GetSystemDateAndTime"):
					w.Write([]byte(soapOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>Manual</tt:DateTimeType><tt:UTCDateTime><tt:Time><tt:Hour>12</tt:Hour><tt:Minute>0</tt:Minute><tt:Second>0</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>12</tt:Month><tt:Day>7</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`)))
				case strings.Contains(txt, "GetServices"):
					w.Write([]byte(soapOK(`<tds:GetServicesResponse>` +
						`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/device/wsdl</tds:Namespace><tds:XAddr>http://10.0.0.1/onvif/device_service</tds:XAddr></tds:Service>` +
						`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>http://10.0.0.1/onvif/media_service</tds:XAddr></tds:Service>` +
						`</tds:GetServicesResponse>`)))
				case strings.Contains(txt, "GetDeviceInformation"):
					w.Write([]byte(soapOK(`<tds:GetDeviceInformationResponse><tds:Manufacturer>Axis</tds:Manufacturer><tds:Model>P1448</tds:Model><tds:SerialNumber>AX-123</tds:SerialNumber></tds:GetDeviceInformationResponse>`)))
				case strings.Contains(txt, "GetProfiles"):
					w.Write([]byte(soapOK(`<trt:GetProfilesResponse><trt:Profiles token="p_main"><tt:Name>main</tt:Name><tt:VideoSourceConfiguration token="vsc1"><tt:SourceToken>vs1</tt:SourceToken></tt:VideoSourceConfiguration><tt:VideoEncoderConfiguration token="ve1"><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution></tt:VideoEncoderConfiguration></trt:Profiles></trt:GetProfilesResponse>`)))
				case strings.Contains(txt, "GetSnapshotUri"):
					w.Write([]byte(soapOK(`<trt:GetSnapshotUriResponse><trt:MediaUri><tt:Uri>http://10.0.0.1:80/snap.jpg</tt:Uri></trt:MediaUri></trt:GetSnapshotUriResponse>`)))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			cl, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
			if err != nil {
				t.Fatalf("NewWithBaseURL: %v", err)
			}
			defer cl.Close()

			info, err := cl.GetDeviceInformation(context.Background())
			if err != nil {
				t.Fatalf("GetDeviceInformation(%s): %v", alg, err)
			}
			if info.SerialNumber != "AX-123" {
				t.Fatalf("unexpected serial %q", info.SerialNumber)
			}
			img, err := cl.Snapshot(context.Background(), 0, 0)
			if err != nil {
				t.Fatalf("Snapshot(%s): %v", alg, err)
			}
			if !bytes.Equal(img, jpegBytes) {
				t.Fatalf("snapshot bytes mismatch")
			}
			if !strings.Contains(sawAuthHeader, "algorithm="+alg) {
				t.Fatalf("expected algorithm=%s in header %q", alg, sawAuthHeader)
			}
		})
	}
}

func TestHeroSpeedUnifiedEndpointAndAllLiveQuirks(t *testing.T) {
	// Simulates HeroSpeed HI-I212S20P-V1 (FW 9.1.51.5):
	// - Unified XAddr http://192.168.77.146/onvif for ALL services
	// - <Capabilities2 Mask="false" SnapshotUri="true" OSD="true"/> on Media2
	// - Non-numeric tokens (mainStream_Profile_Token, secondStream_Profile_Token, VideoStream, OsdToken)
	// - Media2 exposes H265 + PCMU + discrete FrameRatesSupported="25 23 20 17 15"
	// - GetAudioEncoderConfigurationOptions returns ter:ActionNotSupported
	// - Snapshot requires HTTP Basic on /snap.jpg
	// - Imaging range 0..255 (brightness=128) + GetVideoSources carries WDR/IrCutFilter
	// - GetOSDs initially has ONLY DateAndTime (no PlainText), M2.GetOSDOptions has PlainText=4 -> CreateOSD creates PlainText
	// - GetNTP puts "time.windows.com" inside <Type>IPv4</Type><IPv4Address>
	// - PTZ GetPresets returns 2 Nousd* placeholders (x=-1,y=-1) + 1 real preset
	// - Profile G omitted from GetServices -> FindRecordings returns ErrUnsupported
	jpegBytes := makeValidTestJPEG()
	var mu sync.Mutex
	createdOSDs := []OSD{}
	var lastImagingSet string
	var lastVideoSet string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/snap.jpg" {
			u, p, ok := r.BasicAuth()
			if !ok || u != testFixtureUser || p != testFixtureCred {
				w.Header().Set("WWW-Authenticate", `Basic realm="HeroSpeed"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write(jpegBytes)
			return
		}

		body, _ := io.ReadAll(r.Body)
		txt := string(body)

		// Verify unified /onvif routing after GetServices (only initial syncClock/GetServices hit /onvif/device_service).
		if r.URL.Path != "/onvif/device_service" && r.URL.Path != "/onvif" {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(txt, "GetSystemDateAndTime"):
			now := time.Now().UTC().Add(45 * time.Second)
			loc := now.Add(7 * time.Hour)
			fmt.Fprintf(w, soapOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime>`+
				`<tt:DateTimeType>NTP</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings>`+
				`<tt:TimeZone><tt:TZ>CST-7:00</tt:TZ></tt:TimeZone>`+
				`<tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime>`+
				`<tt:LocalDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:LocalDateTime>`+
				`</tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`),
				now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day(),
				loc.Hour(), loc.Minute(), loc.Second(), loc.Year(), int(loc.Month()), loc.Day())
		case strings.Contains(txt, "GetServices"):
			w.Write([]byte(soapOK(`<tds:GetServicesResponse>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/device/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.146/onvif</tds:XAddr><tds:Version><tt:Major>2</tt:Major><tt:Minor>6</tt:Minor></tds:Version></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.146/onvif</tds:XAddr><tds:Version><tt:Major>2</tt:Major><tt:Minor>6</tt:Minor></tds:Version></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.146/onvif</tds:XAddr><tds:Capabilities2><tr2:Capabilities2 SnapshotUri="true" OSD="true" Mask="false" Rotation="false"/></tds:Capabilities2><tds:Version><tt:Major>2</tt:Major><tt:Minor>0</tt:Minor></tds:Version></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/imaging/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.146:/onvif</tds:XAddr><tds:Version><tt:Major>2</tt:Major><tt:Minor>0</tt:Minor></tds:Version></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/ptz/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.146/onvif</tds:XAddr><tds:Version><tt:Major>2</tt:Major><tt:Minor>0</tt:Minor></tds:Version></tds:Service>` +
				`</tds:GetServicesResponse>`)))
		case strings.Contains(txt, "GetDeviceInformation"):
			w.Write([]byte(soapOK(`<tds:GetDeviceInformationResponse><tds:Manufacturer>HeroSpeed</tds:Manufacturer><tds:Model>HI-I212S20P-V1</tds:Model><tds:FirmwareVersion>3516EV200_9.1.51.5</tds:FirmwareVersion><tds:SerialNumber>HS-146</tds:SerialNumber><tds:HardwareId>IMX307</tds:HardwareId></tds:GetDeviceInformationResponse>`)))
		case strings.Contains(txt, "tr2:GetProfiles"):
			// Return sub stream BEFORE main stream intentionally to verify dynamic sorting by resolution + keywords!
			fmt.Fprintf(w, soapOK(`<tr2:GetProfilesResponse>`+
				`<tr2:Profiles token=%q fixed="true"><tr2:Name>secondStream</tr2:Name><tr2:Configurations>`+
				`<tr2:VideoSource token=%q><tt:SourceToken>VideoStream</tt:SourceToken></tr2:VideoSource>`+
				`<tr2:VideoEncoder token=%q GovLength="50" Profile="Main"><tt:Name>sub</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>720</tt:Width><tt:Height>576</tt:Height></tt:Resolution><tt:RateControl ConstantBitRate="true"><tt:FrameRateLimit>20</tt:FrameRateLimit><tt:BitrateLimit>512</tt:BitrateLimit></tt:RateControl></tr2:VideoEncoder>`+
				`<tr2:AudioEncoder token=%q><tt:Name>aud</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>PCMU</tt:Encoding><tt:Bitrate>64</tt:Bitrate><tt:SampleRate>8</tt:SampleRate></tr2:AudioEncoder>`+
				`<tr2:PTZ token="ptz_cfg"><tt:NodeToken>ptz_node</tt:NodeToken></tr2:PTZ>`+
				`</tr2:Configurations></tr2:Profiles>`+
				`<tr2:Profiles token=%q fixed="true"><tr2:Name>mainStream</tr2:Name><tr2:Configurations>`+
				`<tr2:VideoSource token=%q><tt:SourceToken>VideoStream</tt:SourceToken></tr2:VideoSource>`+
				`<tr2:VideoEncoder token=%q GovLength="50" Profile="High"><tt:Name>main</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution><tt:RateControl ConstantBitRate="true"><tt:FrameRateLimit>25</tt:FrameRateLimit><tt:BitrateLimit>2048</tt:BitrateLimit></tt:RateControl></tr2:VideoEncoder>`+
				`<tr2:AudioEncoder token=%q><tt:Name>aud</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>PCMU</tt:Encoding><tt:Bitrate>64</tt:Bitrate><tt:SampleRate>8</tt:SampleRate></tr2:AudioEncoder>`+
				`<tr2:PTZ token="ptz_cfg"><tt:NodeToken>ptz_node</tt:NodeToken></tr2:PTZ>`+
				`</tr2:Configurations></tr2:Profiles>`+
				`</tr2:GetProfilesResponse>`),
				"secondStream_Profile_Token", "VideoStream_Config_Token", "secondVideoStream_Encoder_Token", "AudioStream_Encoder_Token",
				"mainStream_Profile_Token", "VideoStream_Config_Token", "mainVideoStream_Encoder_Token", "AudioStream_Encoder_Token")
		case strings.Contains(txt, "GetVideoEncoderConfigurationOptions"):
			w.Write([]byte(soapOK(`<tr2:GetVideoEncoderConfigurationOptionsResponse>` +
				`<tr2:Options GovLengthRange="1 125" FrameRatesSupported="25 23 20 17 15" ProfilesSupported="Baseline Main High" ConstantBitRateSupported="true"><tt:Encoding>H264</tt:Encoding><tt:ResolutionsAvailable><tt:Width>2304</tt:Width><tt:Height>1296</tt:Height></tt:ResolutionsAvailable><tt:ResolutionsAvailable><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:ResolutionsAvailable><tt:BitrateRange><tt:Min>64</tt:Min><tt:Max>12288</tt:Max></tt:BitrateRange></tr2:Options>` +
				`<tr2:Options GovLengthRange="1 400" FrameRatesSupported="25 20 15" ProfilesSupported="Main" ConstantBitRateSupported="true"><tt:Encoding>H265</tt:Encoding><tt:ResolutionsAvailable><tt:Width>2304</tt:Width><tt:Height>1296</tt:Height></tt:ResolutionsAvailable><tt:BitrateRange><tt:Min>64</tt:Min><tt:Max>12288</tt:Max></tt:BitrateRange></tr2:Options>` +
				`</tr2:GetVideoEncoderConfigurationOptionsResponse>`)))
		case strings.Contains(txt, "SetVideoEncoderConfiguration"):
			lastVideoSet = txt
			w.Write([]byte(soapOK(`<tr2:SetVideoEncoderConfigurationResponse/>`)))
		case strings.Contains(txt, "GetAudioEncoderConfigurationOptions"):
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(soapFault("ter:ActionNotSupported", "audio options unsupported")))
		case strings.Contains(txt, "GetStreamUri"):
			w.Write([]byte(soapOK(`<tr2:GetStreamUriResponse><tr2:Uri>rtsp://192.168.77.146:80/0</tr2:Uri></tr2:GetStreamUriResponse>`)))
		case strings.Contains(txt, "GetSnapshotUri"):
			w.Write([]byte(soapOK(`<tr2:GetSnapshotUriResponse><tr2:Uri>http://192.168.77.146:80/snap.jpg</tr2:Uri></tr2:GetSnapshotUriResponse>`)))
		case strings.Contains(txt, "GetImagingSettings"):
			w.Write([]byte(soapOK(`<timg:GetImagingSettingsResponse><timg:ImagingSettings><tt:Brightness>128</tt:Brightness><tt:ColorSaturation>128</tt:ColorSaturation><tt:Contrast>128</tt:Contrast><tt:Sharpness>64</tt:Sharpness></timg:ImagingSettings></timg:GetImagingSettingsResponse>`)))
		case strings.Contains(txt, "GetVideoSources"):
			w.Write([]byte(soapOK(`<trt:GetVideoSourcesResponse><trt:VideoSources token="VideoStream"><tt:Framerate>25</tt:Framerate><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution><tt:Imaging><tt:BacklightCompensation><tt:Mode>ON</tt:Mode><tt:Level>50</tt:Level></tt:BacklightCompensation><tt:IrCutFilter>AUTO</tt:IrCutFilter><tt:WideDynamicRange><tt:Mode>ON</tt:Mode><tt:Level>60</tt:Level></tt:WideDynamicRange><tt:WhiteBalance><tt:Mode>AUTO</tt:Mode></tt:WhiteBalance></tt:Imaging></trt:VideoSources></trt:GetVideoSourcesResponse>`)))
		case strings.Contains(txt, "timg:GetOptions"):
			w.Write([]byte(soapOK(`<timg:GetOptionsResponse><timg:ImagingOptions><tt:Brightness><tt:Min>0</tt:Min><tt:Max>255</tt:Max></tt:Brightness><tt:ColorSaturation><tt:Min>0</tt:Min><tt:Max>255</tt:Max></tt:ColorSaturation><tt:Contrast><tt:Min>0</tt:Min><tt:Max>255</tt:Max></tt:Contrast><tt:Sharpness><tt:Min>0</tt:Min><tt:Max>255</tt:Max></tt:Sharpness><tt:IrCutFilterModes>ON</tt:IrCutFilterModes><tt:IrCutFilterModes>OFF</tt:IrCutFilterModes><tt:IrCutFilterModes>AUTO</tt:IrCutFilterModes><tt:WideDynamicRange><tt:Mode>OFF</tt:Mode><tt:Mode>ON</tt:Mode></tt:WideDynamicRange></timg:ImagingOptions></timg:GetOptionsResponse>`)))
		case strings.Contains(txt, "SetImagingSettings"):
			lastImagingSet = txt
			w.Write([]byte(soapOK(`<timg:SetImagingSettingsResponse/>`)))
		case strings.Contains(txt, "GetOSDOptions"):
			w.Write([]byte(soapOK(`<tr2:GetOSDOptionsResponse><tr2:OSDOptions><tt:MaximumNumberOfOSDs Total="9" PlainText="4" DateAndTime="1"/><tt:PositionOption>Custom</tt:PositionOption><tt:TextOption><tt:Type>Plain</tt:Type><tt:Type>DateAndTime</tt:Type><tt:FontSizeRange><tt:Min>12</tt:Min><tt:Max>64</tt:Max></tt:FontSizeRange></tt:TextOption></tr2:OSDOptions></tr2:GetOSDOptionsResponse>`)))
		case strings.Contains(txt, "GetOSDs"):
			var extra strings.Builder
			for _, o := range createdOSDs {
				fmt.Fprintf(&extra, `<tr2:OSDs token="%s"><tt:VideoSourceConfigurationToken>%s</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type><tt:Position><tt:Type>Custom</tt:Type><tt:Pos x="0" y="0"/></tt:Position><tt:TextString><tt:Type>Plain</tt:Type><tt:PlainText>%s</tt:PlainText></tt:TextString></tr2:OSDs>`, o.Token, o.VideoSourceToken, xmlEscapeText(o.PlainText))
			}
			w.Write([]byte(soapOK(`<tr2:GetOSDsResponse><tr2:OSDs token="OsdToken"><tt:VideoSourceConfigurationToken>VideoStream_Config_Token</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type><tt:Position><tt:Type>UpperLeft</tt:Type></tt:Position><tt:TextString><tt:Type>DateAndTime</tt:Type><tt:DateFormat>YYYY-MM-DD</tt:DateFormat><tt:TimeFormat>HH:mm:ss</tt:TimeFormat><tt:FontSize>32</tt:FontSize></tt:TextString></tr2:OSDs>` + extra.String() + `</tr2:GetOSDsResponse>`)))
		case strings.Contains(txt, "CreateOSD"):
			tok := fmt.Sprintf("PlainOsd_%d", len(createdOSDs)+1)
			createdOSDs = append(createdOSDs, OSD{Token: tok, VideoSourceToken: "VideoStream_Config_Token", TextType: "Plain", PlainText: "Hiviz Cam 4"})
			w.Write([]byte(soapOK(`<tr2:CreateOSDResponse><tr2:OSDToken>` + tok + `</tr2:OSDToken></tr2:CreateOSDResponse>`)))
		case strings.Contains(txt, "GetNTP"):
			// Live HeroSpeed FW 9.1.51.5 quirk: hostname placed inside IPv4Address!
			w.Write([]byte(soapOK(`<tds:GetNTPResponse><tds:NTPInformation><tt:FromDHCP>false</tt:FromDHCP><tt:NTPManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>time.windows.com</tt:IPv4Address></tt:NTPManual></tds:NTPInformation></tds:GetNTPResponse>`)))
		case strings.Contains(txt, "GetPresets"):
			w.Write([]byte(soapOK(`<tptz:GetPresetsResponse>` +
				`<tptz:Preset token="preset0"><tt:Name>Nousd0</tt:Name><tt:PTZPosition><tt:PanTilt x="-1" y="-1"/></tt:PTZPosition></tptz:Preset>` +
				`<tptz:Preset token="preset1"><tt:Name>Nousd1</tt:Name><tt:PTZPosition><tt:PanTilt x="-1" y="-1"/></tt:PTZPosition></tptz:Preset>` +
				`<tptz:Preset token="preset2"><tt:Name>Gate Entry</tt:Name><tt:PTZPosition><tt:PanTilt x="0.25" y="-0.1"/><tt:Zoom x="0.5"/></tt:PTZPosition></tptz:Preset>` +
				`</tptz:GetPresetsResponse>`)))
		default:
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(soapFault("ter:ActionNotSupported", "unhandled in mock: "+txt)))
		}
	}))
	defer srv.Close()

	cl, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer cl.Close()

	ctx := context.Background()

	// 1. Dynamic service discovery + Capabilities2 + empty-port XAddr rewrite
	svcs, err := cl.GetServices(ctx)
	if err != nil || len(svcs) != 5 {
		t.Fatalf("GetServices: len=%d err=%v", len(svcs), err)
	}
	m2Caps := cl.Media2Caps(ctx)
	if !m2Caps.Supported || !m2Caps.OSD || !m2Caps.MaskKnown || m2Caps.Mask {
		t.Fatalf("unexpected Media2Caps from <Capabilities2>: %+v", m2Caps)
	}
	if imgURL, ok := cl.ServiceXAddr(ctx, NSImaging); !ok || !strings.HasSuffix(imgURL, "/onvif") || strings.Contains(strings.TrimPrefix(imgURL, "http://"), ":/") {
		t.Fatalf("expected sanitized imaging XAddr, got %q ok=%v", imgURL, ok)
	}

	// 2. Non-numeric Profile Topology sorted Main (1920x1080) -> Sub (720x576 H.265)
	topo, err := cl.DiscoverTopology(ctx)
	if err != nil || len(topo) != 1 {
		t.Fatalf("DiscoverTopology: len=%d err=%v", len(topo), err)
	}
	if topo[0].VideoSourceToken != "VideoStream" || len(topo[0].Streams) != 2 {
		t.Fatalf("unexpected topology: %+v", topo[0])
	}
	if topo[0].Streams[0].ProfileToken != "mainStream_Profile_Token" || topo[0].Streams[0].Encoding != "H.264" || topo[0].Streams[0].AudioCodec != "G.711U" {
		t.Fatalf("expected mainStream first with G.711U, got %+v", topo[0].Streams[0])
	}
	if topo[0].Streams[1].ProfileToken != "secondStream_Profile_Token" || topo[0].Streams[1].Encoding != "H.265" || !topo[0].Streams[1].ConstantBitRate {
		t.Fatalf("expected secondStream H.265 CBR, got %+v", topo[0].Streams[1])
	}

	// 3. Video encoder options (discrete FrameRatesSupported + H264/H265) & SetVideoEncoderConfiguration
	vopts, err := cl.GetVideoEncoderConfigurationOptions(ctx, 0, 0)
	if err != nil {
		t.Fatalf("GetVideoEncoderConfigurationOptions: %v", err)
	}
	if vopts.MaxFPS != 25 || len(vopts.Codecs) != 2 || vopts.Bitrate.Max != 12288 {
		t.Fatalf("unexpected vopts: %+v", vopts)
	}
	enc := "H.265"
	if err := cl.SetVideoEncoderConfiguration(ctx, 0, 0, VideoEncoderUpdate{Encoding: &enc}); err != nil {
		t.Fatalf("SetVideoEncoderConfiguration: %v", err)
	}
	if !strings.Contains(lastVideoSet, "<tt:Encoding>H265</tt:Encoding>") {
		t.Fatalf("expected H265 in SetVideoEncoderConfiguration payload: %s", lastVideoSet)
	}

	// 4. Audio options ActionNotSupported -> ErrUnsupported
	if _, err := cl.GetAudioEncoderConfigurationOptions(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for audio options, got %v", err)
	}

	// 5. Dual-protocol RTSP port :80 preserved on GetStreamUri + Basic auth Snapshot
	rtspURI, err := cl.GetStreamUri(ctx, 0, 0)
	if err != nil || !strings.HasSuffix(rtspURI, ":80/0") {
		t.Fatalf("GetStreamUri = %q, err=%v", rtspURI, err)
	}
	snap, err := cl.Snapshot(ctx, 0, 0)
	if err != nil || !bytes.Equal(snap, jpegBytes) {
		t.Fatalf("Snapshot (Basic): len=%d err=%v", len(snap), err)
	}

	// 6. Imaging 0..255 scaling + Media1.GetVideoSources WDR/IrCutFilter merge
	img, err := cl.GetImagingSettings(ctx, 0)
	if err != nil {
		t.Fatalf("GetImagingSettings: %v", err)
	}
	if img.Brightness != 128 || img.IrCutFilter != "AUTO" || img.WideDynamicRange == nil || img.WideDynamicRange.Mode != "ON" {
		t.Fatalf("expected merged imaging settings, got %+v", img)
	}
	imgOpts, err := cl.GetImagingOptions(ctx, 0)
	if err != nil || imgOpts.Brightness == nil || imgOpts.Brightness.Max != 255 {
		t.Fatalf("unexpected imaging options: %+v err=%v", imgOpts, err)
	}
	if pct := ScaleNativeToPercent(128, imgOpts.Brightness); pct != 50 {
		t.Fatalf("ScaleNativeToPercent(128, 0..255) = %d, want 50", pct)
	}
	if nat := ScalePercentToNative(50, imgOpts.Brightness); nat != 128 {
		t.Fatalf("ScalePercentToNative(50, 0..255) = %v, want 128", nat)
	}
	newBr := ScalePercentToNative(75, imgOpts.Brightness)
	if err := cl.SetImagingSettings(ctx, 0, ImagingUpdate{Brightness: &newBr}); err != nil {
		t.Fatalf("SetImagingSettings: %v", err)
	}
	if !strings.Contains(lastImagingSet, "<tt:Brightness>191</tt:Brightness>") {
		t.Fatalf("expected Brightness 191 in SetImagingSettings: %s", lastImagingSet)
	}

	// 7. OSD options & CreateOSD when only DateAndTime exists
	osdOpts, err := cl.GetOSDOptions(ctx, 0)
	if err != nil || osdOpts.MaxPlainText != 4 || osdOpts.FontSizeRange.Max != 64 {
		t.Fatalf("unexpected OSDOptions: %+v err=%v", osdOpts, err)
	}
	tok, err := cl.CreateOSD(ctx, OSD{VideoSourceToken: "VideoStream_Config_Token", TextType: "Plain", PlainText: "Hiviz Cam 4"})
	if err != nil || tok != "PlainOsd_1" {
		t.Fatalf("CreateOSD: tok=%q err=%v", tok, err)
	}

	// 8. PrivacyMask gated by Mask="false" -> ErrUnsupported
	if _, err := cl.GetMasks(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for Mask=false, got %v", err)
	}

	// 9. GetNTP DNS-in-IPv4 quirk
	ntp, err := cl.GetNTP(ctx)
	if err != nil || len(ntp.Servers) != 1 || ntp.Servers[0] != "time.windows.com" {
		t.Fatalf("GetNTP failed DNS-in-IPv4 quirk: %+v err=%v", ntp, err)
	}

	// 10. PTZ GetPresets filters Nousd0/Nousd1 placeholders
	presets, err := cl.GetPTZPresets(ctx, 0)
	if err != nil || len(presets) != 1 || presets[0].Name != "Gate Entry" || presets[0].Index != 2 {
		t.Fatalf("GetPTZPresets failed placeholder filtering: %+v err=%v", presets, err)
	}

	// 11. Profile G absent -> ErrUnsupported
	if cl.HasProfileG(ctx) {
		t.Fatalf("expected HasProfileG=false")
	}
	if _, err := cl.FindRecordings(ctx, 0, time.Now().Add(-time.Hour), time.Now()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported when Profile G omitted, got %v", err)
	}
}

func TestProfileGFindEventsEndSearchEpoch1970AndReplay(t *testing.T) {
	var mu sync.Mutex
	endSearchTokens := []string{}
	emptyMode := false
	findEventsUnsupported := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(txt, "GetSystemDateAndTime"):
			now := time.Now().UTC()
			fmt.Fprintf(w, soapOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>NTP</tt:DateTimeType><tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`),
				now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day())
		case strings.Contains(txt, "GetServices"):
			w.Write([]byte(soapOK(`<tds:GetServicesResponse>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/device/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.71/onvif</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.71/onvif</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/recording/wsdl</tds:Namespace><tds:XAddr>http://Camera-IP/onvif/recording_service</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/search/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.71/onvif/SearchRecording</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/replay/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.71/onvif/Replay</tds:XAddr></tds:Service>` +
				`</tds:GetServicesResponse>`)))
		case strings.Contains(txt, "GetProfiles"):
			w.Write([]byte(soapOK(`<trt:GetProfilesResponse><trt:Profiles token="main_prof"><tt:VideoSourceConfiguration token="vsc_1"><tt:SourceToken>vs_1</tt:SourceToken></tt:VideoSourceConfiguration><tt:VideoEncoderConfiguration token="ve_1"><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution></tt:VideoEncoderConfiguration></trt:Profiles></trt:GetProfilesResponse>`)))
		case strings.Contains(txt, "GetRecordings"):
			w.Write([]byte(soapOK(`<trc:GetRecordingsResponse><trc:RecordingItem><trc:RecordingToken>RecordingToken-1</trc:RecordingToken><trc:Configuration><tt:Source><tt:SourceId>vs_1</tt:SourceId><tt:Name>Cam1</tt:Name></tt:Source></trc:Configuration></trc:RecordingItem></trc:GetRecordingsResponse>`)))
		case strings.Contains(txt, "GetRecordingSummary"):
			w.Write([]byte(soapOK(`<tse:GetRecordingSummaryResponse><tse:Summary><tt:DataFrom>2026-12-06T00:00:00Z</tt:DataFrom><tt:DataUntil>2026-12-07T12:00:00Z</tt:DataUntil><tt:NumberRecordings>1</tt:NumberRecordings></tse:Summary></tse:GetRecordingSummaryResponse>`)))
		case strings.Contains(txt, "GetRecordingInformation"):
			if emptyMode {
				w.Write([]byte(soapOK(`<tse:GetRecordingInformationResponse><tse:RecordingInformation><tt:RecordingToken>RecordingToken-1</tt:RecordingToken><tt:EarliestRecording>1970-01-01T00:00:00Z</tt:EarliestRecording><tt:LatestRecording>1970-01-01T00:00:00Z</tt:LatestRecording><tt:RecordingStatus>Initiated</tt:RecordingStatus></tse:RecordingInformation></tse:GetRecordingInformationResponse>`)))
				return
			}
			w.Write([]byte(soapOK(`<tse:GetRecordingInformationResponse><tse:RecordingInformation><tt:RecordingToken>RecordingToken-1</tt:RecordingToken><tt:EarliestRecording>2026-12-06T00:00:00Z</tt:EarliestRecording><tt:LatestRecording>2026-12-07T12:00:00Z</tt:LatestRecording><tt:RecordingStatus>Recording</tt:RecordingStatus></tse:RecordingInformation></tse:GetRecordingInformationResponse>`)))
		case strings.Contains(txt, "FindEvents"):
			if findEventsUnsupported {
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(soapFault("ter:ActionNotSupported", "FindEvents not implemented")))
				return
			}
			w.Write([]byte(soapOK(`<tse:FindEventsResponse><tse:SearchToken>search-ev-1</tse:SearchToken></tse:FindEventsResponse>`)))
		case strings.Contains(txt, "GetEventSearchResults"):
			w.Write([]byte(soapOK(`<tse:GetEventSearchResultsResponse><tse:ResultList><tt:SearchState>Completed</tt:SearchState>` +
				`<tt:Result><tt:Time>2026-12-07T08:00:00Z</tt:Time><tt:Event><wsnt:Topic>tns1:RecordingHistory/Recording/State</wsnt:Topic><wsnt:Message><tt:Message><tt:Data><tt:SimpleItem Name="IsRecording" Value="true"/></tt:Data></tt:Message></wsnt:Message></tt:Event></tt:Result>` +
				`<tt:Result><tt:Time>2026-12-07T08:15:00Z</tt:Time><tt:Event><wsnt:Topic>tns1:RecordingHistory/Recording/State</wsnt:Topic><wsnt:Message><tt:Message><tt:Data><tt:SimpleItem Name="IsRecording" Value="false"/></tt:Data></tt:Message></wsnt:Message></tt:Event></tt:Result>` +
				`</tse:ResultList></tse:GetEventSearchResultsResponse>`)))
		case strings.Contains(txt, "FindRecordings"):
			w.Write([]byte(soapOK(`<tse:FindRecordingsResponse><tse:SearchToken>search-rec-2</tse:SearchToken></tse:FindRecordingsResponse>`)))
		case strings.Contains(txt, "GetRecordingSearchResults"):
			w.Write([]byte(soapOK(`<tse:GetRecordingSearchResultsResponse><tse:ResultList><tt:SearchState>Completed</tt:SearchState>` +
				`<tt:RecordingInformation><tt:RecordingToken>RecordingToken-1</tt:RecordingToken><tt:EarliestRecording>2026-12-07T09:00:00Z</tt:EarliestRecording><tt:LatestRecording>2026-12-07T09:30:00Z</tt:LatestRecording></tt:RecordingInformation>` +
				`</tse:ResultList></tse:GetRecordingSearchResultsResponse>`)))
		case strings.Contains(txt, "EndSearch"):
			var ev struct {
				Body struct {
					Req struct {
						Token string `xml:"SearchToken"`
					} `xml:"EndSearch"`
				} `xml:"Body"`
			}
			_ = xml.Unmarshal(body, &ev)
			endSearchTokens = append(endSearchTokens, strings.TrimSpace(ev.Body.Req.Token))
			w.Write([]byte(soapOK(`<tse:EndSearchResponse/>`)))
		case strings.Contains(txt, "GetReplayUri"):
			w.Write([]byte(soapOK(`<trp:GetReplayUriResponse><trp:Uri>rtsp://Camera-IP:554/ProfileG/RecordingToken-1/recording/play.smp</trp:Uri></trp:GetReplayUriResponse>`)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer cl.Close()
	ctx := context.Background()

	if !cl.HasProfileG(ctx) {
		t.Fatalf("expected HasProfileG=true")
	}
	sum, err := cl.GetRecordingSummary(ctx)
	if err != nil || sum.NumberRecordings != 1 {
		t.Fatalf("GetRecordingSummary: %+v err=%v", sum, err)
	}

	// 1. Real FindEvents interval + EndSearch called
	start := time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	recs, err := cl.FindRecordings(ctx, 0, start, end)
	if err != nil || len(recs) != 1 || recs[0].Duration != 900 {
		t.Fatalf("FindRecordings (FindEvents): %+v err=%v", recs, err)
	}

	// 2. Fallback to FindRecordings when FindEvents unsupported
	mu.Lock()
	findEventsUnsupported = true
	mu.Unlock()
	recs2, err := cl.FindRecordings(ctx, 0, start, end)
	if err != nil || len(recs2) != 1 || recs2[0].Duration != 1800 {
		t.Fatalf("FindRecordings (fallback): %+v err=%v", recs2, err)
	}

	// 3. Epoch-1970 empty SD returns nil, nil (NOT error)
	mu.Lock()
	emptyMode = true
	mu.Unlock()
	recsEmpty, err := cl.FindRecordings(ctx, 0, start, end)
	if err != nil || len(recsEmpty) != 0 {
		t.Fatalf("expected empty slice on epoch-1970 SD, got %+v err=%v", recsEmpty, err)
	}

	// 4. Verify EndSearch cleanup ran for BOTH search tokens
	mu.Lock()
	gotEnds := append([]string(nil), endSearchTokens...)
	mu.Unlock()
	if len(gotEnds) != 2 || gotEnds[0] != "search-ev-1" || gotEnds[1] != "search-rec-2" {
		t.Fatalf("expected EndSearch for search-ev-1 and search-rec-2, got %v", gotEnds)
	}

	// 5. GetReplayUri rewrites placeholder Camera-IP host to client dial host
	replayURI, err := cl.GetReplayUri(ctx, 0)
	if err != nil {
		t.Fatalf("GetReplayUri: %v", err)
	}
	if strings.Contains(replayURI, "Camera-IP") || !strings.Contains(replayURI, cl.Host()+":554/ProfileG/RecordingToken-1/recording/play.smp") {
		t.Fatalf("unexpected rewritten ReplayUri: %q", replayURI)
	}
}

func TestMultiChannelNVRTopologyAndHikvisionMasks(t *testing.T) {
	// Simulates a 4-channel NVR with Media2 + Mask="true" and out-of-order VideoSource_1..4.
	var mu sync.Mutex
	masks := []Mask{{
		Token:              "mask_1",
		ConfigurationToken: "vsc_1",
		Type:               "Color",
		Enabled:            true,
		Polygon:            []Point{{X: -0.5, Y: 0.5}, {X: 0.5, Y: 0.5}, {X: 0.5, Y: -0.5}, {X: -0.5, Y: -0.5}},
	}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(txt, "GetSystemDateAndTime"):
			now := time.Now().UTC()
			fmt.Fprintf(w, soapOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>Manual</tt:DateTimeType><tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`),
				now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day())
		case strings.Contains(txt, "GetServices"):
			w.Write([]byte(soapOK(`<tds:GetServicesResponse>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/device/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/device_service</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/Media</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/Media2</tds:XAddr><tds:Capabilities><tr2:Capabilities Mask="true" MaxMasks="4" OSD="true" SnapshotUri="true"/></tds:Capabilities></tds:Service>` +
				`</tds:GetServicesResponse>`)))
		case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "GetProfiles"):
			// Out-of-order channels 10, 2, 1 to test numeric sorting (1, 2, 10 — NOT lexicographic 1, 10, 2!)
			w.Write([]byte(soapOK(`<tr2:GetProfilesResponse>` +
				`<tr2:Profiles token="p_10_sub"><tr2:Configurations><tr2:VideoSource token="vsc_10"><tt:SourceToken>VideoSource_10</tt:SourceToken></tr2:VideoSource><tr2:VideoEncoder token="ve_10_1"><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>640</tt:Width><tt:Height>480</tt:Height></tt:Resolution></tr2:VideoEncoder></tr2:Configurations></tr2:Profiles>` +
				`<tr2:Profiles token="p_10_main"><tr2:Configurations><tr2:VideoSource token="vsc_10"><tt:SourceToken>VideoSource_10</tt:SourceToken></tr2:VideoSource><tr2:VideoEncoder token="ve_10_0"><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>2560</tt:Width><tt:Height>1440</tt:Height></tt:Resolution></tr2:VideoEncoder></tr2:Configurations></tr2:Profiles>` +
				`<tr2:Profiles token="p_2_main"><tr2:Configurations><tr2:VideoSource token="vsc_2"><tt:SourceToken>VideoSource_2</tt:SourceToken></tr2:VideoSource><tr2:VideoEncoder token="ve_2_0"><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution></tr2:VideoEncoder></tr2:Configurations></tr2:Profiles>` +
				`<tr2:Profiles token="p_1_main"><tr2:Configurations><tr2:VideoSource token="vsc_1"><tt:SourceToken>VideoSource_1</tt:SourceToken></tr2:VideoSource><tr2:VideoEncoder token="ve_1_0"><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution></tr2:VideoEncoder></tr2:Configurations></tr2:Profiles>` +
				`</tr2:GetProfilesResponse>`)))
		case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "GetMasks"):
			var b strings.Builder
			b.WriteString(`<tr2:GetMasksResponse>`)
			for _, m := range masks {
				fmt.Fprintf(&b, `<tr2:Masks token="%s"><tr2:ConfigurationToken>%s</tr2:ConfigurationToken><tr2:Polygon>`, m.Token, m.ConfigurationToken)
				for _, pt := range m.Polygon {
					fmt.Fprintf(&b, `<tt:Point x="%s" y="%s"/>`, formatFloat(pt.X), formatFloat(pt.Y))
				}
				fmt.Fprintf(&b, `</tr2:Polygon><tr2:Type>%s</tr2:Type><tr2:Enabled>%t</tr2:Enabled></tr2:Masks>`, m.Type, m.Enabled)
			}
			b.WriteString(`</tr2:GetMasksResponse>`)
			w.Write([]byte(soapOK(b.String())))
		case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "CreateMask"):
			masks = append(masks, Mask{Token: "mask_2", ConfigurationToken: "vsc_1", Type: "Color", Enabled: true, Polygon: []Point{{X: 0, Y: 0}, {X: 0.2, Y: 0}, {X: 0.2, Y: 0.2}}})
			w.Write([]byte(soapOK(`<tr2:CreateMaskResponse><tr2:Token>mask_2</tr2:Token></tr2:CreateMaskResponse>`)))
		case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "ModifyMask"):
			w.Write([]byte(soapOK(`<tr2:ModifyMaskResponse/>`)))
		case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "DeleteMask"):
			masks = masks[:1]
			w.Write([]byte(soapOK(`<tr2:DeleteMaskResponse/>`)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer cl.Close()
	ctx := context.Background()

	topo, err := cl.DiscoverTopology(ctx)
	if err != nil || len(topo) != 3 {
		t.Fatalf("expected 3 channels, got %d err=%v", len(topo), err)
	}
	// Verify numeric channel order: VideoSource_1, VideoSource_2, VideoSource_10!
	if topo[0].VideoSourceToken != "VideoSource_1" || topo[1].VideoSourceToken != "VideoSource_2" || topo[2].VideoSourceToken != "VideoSource_10" {
		t.Fatalf("wrong channel sort order: %q, %q, %q", topo[0].VideoSourceToken, topo[1].VideoSourceToken, topo[2].VideoSourceToken)
	}
	if len(topo[2].Streams) != 2 || topo[2].Streams[0].ProfileToken != "p_10_main" || topo[2].Streams[1].ProfileToken != "p_10_sub" {
		t.Fatalf("wrong stream sort order on ch 2: %+v", topo[2].Streams)
	}

	gotMasks, err := cl.GetMasks(ctx, 0)
	if err != nil || len(gotMasks) != 1 || gotMasks[0].Token != "mask_1" {
		t.Fatalf("GetMasks: %+v err=%v", gotMasks, err)
	}
	tok, err := cl.CreateMask(ctx, Mask{ConfigurationToken: "vsc_1", Enabled: true, Polygon: []Point{{X: 0, Y: 0}, {X: 0.2, Y: 0}, {X: 0.2, Y: 0.2}}})
	if err != nil || tok != "mask_2" {
		t.Fatalf("CreateMask: tok=%q err=%v", tok, err)
	}
	if err := cl.ModifyMask(ctx, Mask{Token: "mask_2", ConfigurationToken: "vsc_1", Enabled: false, Polygon: []Point{{X: 0, Y: 0}, {X: 0.2, Y: 0}, {X: 0.2, Y: 0.2}}}); err != nil {
		t.Fatalf("ModifyMask: %v", err)
	}
	if err := cl.DeleteMask(ctx, "mask_2"); err != nil {
		t.Fatalf("DeleteMask: %v", err)
	}
}

func TestDeviceAdminErrorMappingAndZeroSecretLeakage(t *testing.T) {
	var mu sync.Mutex
	var lastSetUserBody string
	denyUsers := false
	lockAccount := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		mu.Lock()
		defer mu.Unlock()
		if lockAccount {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(soapFault("ter:NotAuthorized", "Account locked due to too many failed attempts")))
			return
		}
		switch {
		case strings.Contains(txt, "GetSystemDateAndTime"):
			now := time.Now().UTC()
			fmt.Fprintf(w, soapOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>Manual</tt:DateTimeType><tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`),
				now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day())
		case strings.Contains(txt, "GetCapabilities"):
			w.Write([]byte(soapOK(`<tds:GetCapabilitiesResponse><tds:Capabilities><tt:Device><tt:XAddr>http://192.168.1.20/onvif/device_service</tt:XAddr></tt:Device><tt:Media><tt:XAddr>http://192.168.1.20/onvif/media_service</tt:XAddr></tt:Media></tds:Capabilities></tds:GetCapabilitiesResponse>`)))
		case strings.Contains(txt, "GetServices"):
			// Force GetCapabilities fallback!
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(soapFault("ter:ActionNotSupported", "GetServices unsupported")))
		case strings.Contains(txt, "GetDeviceInformation"):
			w.Write([]byte(soapOK(`<tds:GetDeviceInformationResponse><tds:Manufacturer>Dahua</tds:Manufacturer><tds:Model>IPC-HDW</tds:Model><tds:SerialNumber>DH-99</tds:SerialNumber></tds:GetDeviceInformationResponse>`)))
		case strings.Contains(txt, "GetUsers"):
			if denyUsers {
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(soapFault("ter:NotAuthorized", "Operator not authorized for GetUsers")))
				return
			}
			// Even if the camera sends a <Password> element on the wire, GetUsers MUST ignore it!
			w.Write([]byte(soapOK(`<tds:GetUsersResponse><tds:User><tt:Username>admin</tt:Username><tt:Password>must-never-leak</tt:Password><tt:UserLevel>Administrator</tt:UserLevel></tds:User><tds:User><tt:Username>viewer</tt:Username><tt:UserLevel>User</tt:UserLevel></tds:User></tds:GetUsersResponse>`)))
		case strings.Contains(txt, "SetUser"):
			lastSetUserBody = txt
			w.Write([]byte(soapOK(`<tds:SetUserResponse/>`)))
		case strings.Contains(txt, "CreateUsers"):
			w.Write([]byte(soapOK(`<tds:CreateUsersResponse/>`)))
		case strings.Contains(txt, "DeleteUsers"):
			w.Write([]byte(soapOK(`<tds:DeleteUsersResponse/>`)))
		case strings.Contains(txt, "SystemReboot"):
			w.Write([]byte(soapOK(`<tds:SystemRebootResponse><tds:Message>Rebooting now</tds:Message></tds:SystemRebootResponse>`)))
		default:
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(soapFault("ter:InvalidArgVal", "bad argument")))
		}
	}))
	defer srv.Close()

	cl, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer cl.Close()
	ctx := context.Background()

	// GetCapabilities fallback when GetServices is unsupported.
	svcs, err := cl.GetServices(ctx)
	if err != nil || len(svcs) != 2 || !cl.HasService(ctx, NSMedia1) {
		t.Fatalf("GetCapabilities fallback failed: %+v err=%v", svcs, err)
	}

	// Authenticate once so authSucceeded becomes true.
	if _, err := cl.GetDeviceInformation(ctx); err != nil {
		t.Fatalf("GetDeviceInformation: %v", err)
	}

	// GetUsers never exposes raw secrets.
	users, err := cl.GetUsers(ctx)
	if err != nil || len(users) != 2 || users[0].Username != "admin" || users[0].UserLevel != "Administrator" {
		t.Fatalf("GetUsers: %+v err=%v", users, err)
	}

	// SetUser preserves Administrator level when omitted.
	if err := cl.SetUser(ctx, "admin", testAltFixtureCred, ""); err != nil {
		t.Fatalf("SetUser: %v", err)
	}
	if !strings.Contains(lastSetUserBody, "<tt:UserLevel>Administrator</tt:UserLevel>") {
		t.Fatalf("expected preserved Administrator level in SetUser: %s", lastSetUserBody)
	}

	// CreateUsers + DeleteUsers + Reboot
	if err := cl.CreateUsers(ctx, "op1", testAltFixtureCred, "Operator"); err != nil {
		t.Fatalf("CreateUsers: %v", err)
	}
	if err := cl.DeleteUsers(ctx, "op1"); err != nil {
		t.Fatalf("DeleteUsers: %v", err)
	}
	if msg, err := cl.SystemReboot(ctx); err != nil || msg != "Rebooting now" {
		t.Fatalf("SystemReboot: msg=%q err=%v", msg, err)
	}

	// Privileged op denied after successful auth -> ErrAuthorityDenied (not ErrAuthFailed).
	mu.Lock()
	denyUsers = true
	mu.Unlock()
	if _, err := cl.GetUsers(ctx); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied for denied privileged op, got %v", err)
	}

	// Lockout fault -> ErrAccountLocked.
	mu.Lock()
	lockAccount = true
	mu.Unlock()
	if _, err := cl.GetDeviceInformation(ctx); !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("expected ErrAccountLocked, got %v", err)
	}

	// ProbeONVIFHTTP verifies unauth ONVIF endpoint detection.
	pr, err := ProbeONVIFHTTP(ctx, cl.Host(), cl.Port(), 3*time.Second)
	if err != nil || !pr.IsONVIF {
		t.Fatalf("ProbeONVIFHTTP: %+v err=%v", pr, err)
	}
}

func TestDahuaServiceLayoutMedia1FallbackNetworkAndPTZ(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var lastMedia1Set, lastNetSet, lastPTZMove string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		mu.Lock()
		calls = append(calls, r.URL.Path)
		defer mu.Unlock()
		switch {
		case strings.Contains(txt, "GetSystemDateAndTime"):
			now := time.Now().UTC()
			fmt.Fprintf(w, soapOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>NTP</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings><tt:TimeZone><tt:TZ>CST-7</tt:TZ></tt:TimeZone><tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`),
				now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day())
		case strings.Contains(txt, "GetServices"):
			// Dahua / Imou *_service layout WITHOUT Media2 (Media1-only) + PTZ + Imaging.
			w.Write([]byte(soapOK(`<tds:GetServicesResponse>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/device/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.147/onvif/device_service</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.147/onvif/media_service</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/imaging/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.147/onvif/imaging_service</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/ptz/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.147/onvif/ptz_service</tds:XAddr></tds:Service>` +
				`</tds:GetServicesResponse>`)))
		case r.URL.Path == "/onvif/media_service" && strings.Contains(txt, "GetProfiles"):
			fmt.Fprintf(w, soapOK(`<trt:GetProfilesResponse>`+
				`<trt:Profiles token=%q><tt:Name>MainStream</tt:Name><tt:VideoSourceConfiguration token="000"><tt:SourceToken>000</tt:SourceToken></tt:VideoSourceConfiguration><tt:VideoEncoderConfiguration token="000"><tt:Name>VEnc0</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution><tt:Quality>4</tt:Quality><tt:RateControl><tt:FrameRateLimit>25</tt:FrameRateLimit><tt:EncodingInterval>1</tt:EncodingInterval><tt:BitrateLimit>2048</tt:BitrateLimit></tt:RateControl><tt:H264><tt:GovLength>50</tt:GovLength><tt:H264Profile>Main</tt:H264Profile></tt:H264><tt:SessionTimeout>PT60S</tt:SessionTimeout></tt:VideoEncoderConfiguration><tt:AudioEncoderConfiguration token="000"><tt:Name>AEnc0</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>AAC</tt:Encoding><tt:Bitrate>64</tt:Bitrate><tt:SampleRate>16</tt:SampleRate></tt:AudioEncoderConfiguration><tt:PTZConfiguration token="000"><tt:NodeToken>PTZNode0</tt:NodeToken></tt:PTZConfiguration></trt:Profiles>`+
				`</trt:GetProfilesResponse>`), "MediaProfile000")
		case r.URL.Path == "/onvif/media_service" && strings.Contains(txt, "GetVideoEncoderConfigurationOptions"):
			w.Write([]byte(soapOK(`<trt:GetVideoEncoderConfigurationOptionsResponse><trt:Options><tt:QualityRange><tt:Min>1</tt:Min><tt:Max>6</tt:Max></tt:QualityRange><tt:H264><tt:ResolutionsAvailable><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:ResolutionsAvailable><tt:GovLengthRange><tt:Min>1</tt:Min><tt:Max>150</tt:Max></tt:GovLengthRange><tt:FrameRateRange><tt:Min>1</tt:Min><tt:Max>30</tt:Max></tt:FrameRateRange><tt:H264ProfilesSupported>Main</tt:H264ProfilesSupported><tt:H264ProfilesSupported>High</tt:H264ProfilesSupported></tt:H264><tt:Extension><tt:H264><tt:BitrateRange><tt:Min>64</tt:Min><tt:Max>8192</tt:Max></tt:BitrateRange></tt:H264></tt:Extension></trt:Options></trt:GetVideoEncoderConfigurationOptionsResponse>`)))
		case r.URL.Path == "/onvif/media_service" && strings.Contains(txt, "SetVideoEncoderConfiguration"):
			lastMedia1Set = txt
			w.Write([]byte(soapOK(`<trt:SetVideoEncoderConfigurationResponse/>`)))
		case r.URL.Path == "/onvif/media_service" && strings.Contains(txt, "GetStreamUri"):
			w.Write([]byte(soapOK(`<trt:GetStreamUriResponse><trt:MediaUri><tt:Uri>rtsp://192.168.77.147:554/cam/realmonitor?channel=1&amp;subtype=0</tt:Uri></trt:MediaUri></trt:GetStreamUriResponse>`)))
		case r.URL.Path == "/onvif/media_service" && strings.Contains(txt, "SetOSD"):
			w.Write([]byte(soapOK(`<trt:SetOSDResponse/>`)))
		case r.URL.Path == "/onvif/media_service" && strings.Contains(txt, "DeleteOSD"):
			w.Write([]byte(soapOK(`<trt:DeleteOSDResponse/>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "GetNetworkInterfaces"):
			w.Write([]byte(soapOK(`<tds:GetNetworkInterfacesResponse><tds:NetworkInterfaces token="eth0"><tt:Enabled>true</tt:Enabled><tt:Info><tt:Name>eth0</tt:Name><tt:HwAddress>AA:BB:CC:DD:EE:FF</tt:HwAddress><tt:MTU>1500</tt:MTU></tt:Info><tt:IPv4><tt:Enabled>true</tt:Enabled><tt:Config><tt:Manual><tt:Address>192.168.77.147</tt:Address><tt:PrefixLength>24</tt:PrefixLength></tt:Manual><tt:DHCP>false</tt:DHCP></tt:Config></tt:IPv4></tds:NetworkInterfaces></tds:GetNetworkInterfacesResponse>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "SetNetworkInterfaces"):
			lastNetSet = txt
			w.Write([]byte(soapOK(`<tds:SetNetworkInterfacesResponse><tds:RebootNeeded>false</tds:RebootNeeded></tds:SetNetworkInterfacesResponse>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "GetDNS"):
			w.Write([]byte(soapOK(`<tds:GetDNSResponse><tds:DNSInformation><tt:FromDHCP>false</tt:FromDHCP><tt:DNSManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>8.8.8.8</tt:IPv4Address></tt:DNSManual></tds:DNSInformation></tds:GetDNSResponse>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "SetDNS"):
			w.Write([]byte(soapOK(`<tds:SetDNSResponse/>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "GetNetworkDefaultGateway"):
			w.Write([]byte(soapOK(`<tds:GetNetworkDefaultGatewayResponse><tds:NetworkGateway><tt:IPv4Address>192.168.77.1</tt:IPv4Address></tds:NetworkGateway></tds:GetNetworkDefaultGatewayResponse>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "SetNetworkDefaultGateway"):
			w.Write([]byte(soapOK(`<tds:SetNetworkDefaultGatewayResponse/>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "GetNetworkProtocols"):
			w.Write([]byte(soapOK(`<tds:GetNetworkProtocolsResponse><tds:NetworkProtocols><tt:Name>HTTP</tt:Name><tt:Enabled>true</tt:Enabled><tt:Port>80</tt:Port></tds:NetworkProtocols><tds:NetworkProtocols><tt:Name>RTSP</tt:Name><tt:Enabled>true</tt:Enabled><tt:Port>554</tt:Port></tds:NetworkProtocols></tds:GetNetworkProtocolsResponse>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "SetNetworkProtocols"):
			w.Write([]byte(soapOK(`<tds:SetNetworkProtocolsResponse/>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "GetHostname"):
			w.Write([]byte(soapOK(`<tds:GetHostnameResponse><tds:HostnameInformation><tt:Name>imou-front</tt:Name></tds:HostnameInformation></tds:GetHostnameResponse>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "SetHostname"):
			w.Write([]byte(soapOK(`<tds:SetHostnameResponse/>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "GetDiscoveryMode"):
			w.Write([]byte(soapOK(`<tds:GetDiscoveryModeResponse><tds:DiscoveryMode>Discoverable</tds:DiscoveryMode></tds:GetDiscoveryModeResponse>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "SetDiscoveryMode"):
			w.Write([]byte(soapOK(`<tds:SetDiscoveryModeResponse/>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "GetScopes"):
			w.Write([]byte(soapOK(`<tds:GetScopesResponse><tds:Scopes><tt:ScopeItem>onvif://www.onvif.org/hardware/IPC-C22C-D</tt:ScopeItem></tds:Scopes></tds:GetScopesResponse>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "SetSystemDateAndTime"):
			w.Write([]byte(soapOK(`<tds:SetSystemDateAndTimeResponse/>`)))
		case r.URL.Path == "/onvif/device_service" && strings.Contains(txt, "SetNTP"):
			w.Write([]byte(soapOK(`<tds:SetNTPResponse/>`)))
		case r.URL.Path == "/onvif/imaging_service" && strings.Contains(txt, "GetStatus"):
			w.Write([]byte(soapOK(`<timg:GetStatusResponse><timg:Status><tt:FocusStatus20><tt:Position>0.5</tt:Position><tt:MoveStatus>IDLE</tt:MoveStatus></tt:FocusStatus20></timg:Status></timg:GetStatusResponse>`)))
		case r.URL.Path == "/onvif/ptz_service" && strings.Contains(txt, "GetNodes"):
			w.Write([]byte(soapOK(`<tptz:GetNodesResponse><tptz:PTZNode token="PTZNode0"><tt:Name>PTZ0</tt:Name><tt:MaximumNumberOfPresets>64</tt:MaximumNumberOfPresets><tt:HomeSupported>true</tt:HomeSupported></tptz:PTZNode></tptz:GetNodesResponse>`)))
		case r.URL.Path == "/onvif/ptz_service" && strings.Contains(txt, "GetConfigurations"):
			w.Write([]byte(soapOK(`<tptz:GetConfigurationsResponse><tptz:PTZConfiguration token="000"><tt:Name>PTZCfg</tt:Name><tt:NodeToken>PTZNode0</tt:NodeToken></tptz:PTZConfiguration></tptz:GetConfigurationsResponse>`)))
		case r.URL.Path == "/onvif/ptz_service" && strings.Contains(txt, "GetStatus"):
			w.Write([]byte(soapOK(`<tptz:GetStatusResponse><tptz:PTZStatus><tt:Position><tt:PanTilt x="0.1" y="0.2"/><tt:Zoom x="0.3"/></tt:Position><tt:MoveStatus><tt:PanTilt>IDLE</tt:PanTilt><tt:Zoom>IDLE</tt:Zoom></tt:MoveStatus></tptz:PTZStatus></tptz:GetStatusResponse>`)))
		case r.URL.Path == "/onvif/ptz_service" && strings.Contains(txt, "ContinuousMove"):
			lastPTZMove = txt
			w.Write([]byte(soapOK(`<tptz:ContinuousMoveResponse/>`)))
		case r.URL.Path == "/onvif/ptz_service" && strings.Contains(txt, "Stop"):
			w.Write([]byte(soapOK(`<tptz:StopResponse/>`)))
		case r.URL.Path == "/onvif/ptz_service" && strings.Contains(txt, "GotoPreset"):
			w.Write([]byte(soapOK(`<tptz:GotoPresetResponse/>`)))
		case r.URL.Path == "/onvif/ptz_service" && strings.Contains(txt, "SetPreset"):
			w.Write([]byte(soapOK(`<tptz:SetPresetResponse><tptz:PresetToken>3</tptz:PresetToken></tptz:SetPresetResponse>`)))
		case r.URL.Path == "/onvif/ptz_service" && strings.Contains(txt, "RemovePreset"):
			w.Write([]byte(soapOK(`<tptz:RemovePresetResponse/>`)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer cl.Close()
	ctx := context.Background()

	// Media1-only options + SetVideoEncoderConfiguration + StreamUri
	opts, err := cl.GetVideoEncoderConfigurationOptions(ctx, 0, 0)
	if err != nil || opts.MaxFPS != 30 || opts.Bitrate.Max != 8192 {
		t.Fatalf("Media1 GetVideoEncoderConfigurationOptions: %+v err=%v", opts, err)
	}
	br := 4096
	if err := cl.SetVideoEncoderConfiguration(ctx, 0, 0, VideoEncoderUpdate{BitrateKbps: &br}); err != nil {
		t.Fatalf("Media1 SetVideoEncoderConfiguration: %v", err)
	}
	if !strings.Contains(lastMedia1Set, "<trt:ForcePersistence>true</trt:ForcePersistence>") || !strings.Contains(lastMedia1Set, "<tt:BitrateLimit>4096</tt:BitrateLimit>") {
		t.Fatalf("unexpected Media1 SetVideoEncoderConfiguration payload: %s", lastMedia1Set)
	}
	u, err := cl.GetStreamUri(ctx, 0, 0)
	if err != nil || !strings.Contains(u, "/cam/realmonitor?channel=1&subtype=0") {
		t.Fatalf("Media1 GetStreamUri: %q err=%v", u, err)
	}
	if err := cl.SetOSD(ctx, OSD{Token: "o1", VideoSourceToken: "000", TextType: "Plain", PlainText: "Front"}); err != nil {
		t.Fatalf("Media1 SetOSD: %v", err)
	}
	if err := cl.DeleteOSD(ctx, "o1"); err != nil {
		t.Fatalf("Media1 DeleteOSD: %v", err)
	}

	// Device network / hostname / discovery / scopes / time / NTP
	ifaces, err := cl.GetNetworkInterfaces(ctx)
	if err != nil || len(ifaces) != 1 || ifaces[0].SubnetMask != "255.255.255.0" || ifaces[0].HwAddress != "AA:BB:CC:DD:EE:FF" {
		t.Fatalf("GetNetworkInterfaces: %+v err=%v", ifaces, err)
	}
	dhcp := false
	if _, err := cl.SetNetworkInterfaces(ctx, NetworkInterfaceUpdate{Token: "eth0", DHCP: &dhcp, Address: "192.168.77.199", SubnetMask: "255.255.255.0"}); err != nil {
		t.Fatalf("SetNetworkInterfaces: %v", err)
	}
	if !strings.Contains(lastNetSet, "<tt:Address>192.168.77.199</tt:Address><tt:PrefixLength>24</tt:PrefixLength>") {
		t.Fatalf("unexpected SetNetworkInterfaces body: %s", lastNetSet)
	}
	if dns, err := cl.GetDNS(ctx); err != nil || len(dns.Servers) != 1 || dns.Servers[0] != "8.8.8.8" {
		t.Fatalf("GetDNS: %+v err=%v", dns, err)
	}
	if err := cl.SetDNS(ctx, []string{"1.1.1.1", "8.8.8.8"}); err != nil {
		t.Fatalf("SetDNS: %v", err)
	}
	if gws, err := cl.GetDefaultGateway(ctx); err != nil || len(gws) != 1 || gws[0] != "192.168.77.1" {
		t.Fatalf("GetDefaultGateway: %+v err=%v", gws, err)
	}
	if err := cl.SetDefaultGateway(ctx, "192.168.77.1"); err != nil {
		t.Fatalf("SetDefaultGateway: %v", err)
	}
	if protos, err := cl.GetNetworkProtocols(ctx); err != nil || len(protos) != 2 {
		t.Fatalf("GetNetworkProtocols: %+v err=%v", protos, err)
	}
	if err := cl.SetNetworkProtocols(ctx, []NetworkProtocol{{Name: "RTSP", Enabled: true, Port: 554}}); err != nil {
		t.Fatalf("SetNetworkProtocols: %v", err)
	}
	if hn, err := cl.GetHostname(ctx); err != nil || hn != "imou-front" {
		t.Fatalf("GetHostname: %q err=%v", hn, err)
	}
	if err := cl.SetHostname(ctx, "front-gate"); err != nil {
		t.Fatalf("SetHostname: %v", err)
	}
	if dm, err := cl.GetDiscoveryMode(ctx); err != nil || dm != "Discoverable" {
		t.Fatalf("GetDiscoveryMode: %q err=%v", dm, err)
	}
	if err := cl.SetDiscoveryMode(ctx, "NonDiscoverable"); err != nil {
		t.Fatalf("SetDiscoveryMode: %v", err)
	}
	if scopes, err := cl.GetScopes(ctx); err != nil || len(scopes) != 1 {
		t.Fatalf("GetScopes: %+v err=%v", scopes, err)
	}
	if err := cl.SetNTP(ctx, []string{"pool.ntp.org"}); err != nil {
		t.Fatalf("SetNTP: %v", err)
	}
	tz := "CST-7"
	if err := cl.SetSystemDateAndTime(ctx, SystemDateTimeUpdate{DateTimeType: "NTP", POSIXTZ: &tz}); err != nil {
		t.Fatalf("SetSystemDateAndTime: %v", err)
	}

	// Imaging status & full PTZ
	if is, err := cl.GetImagingStatus(ctx, 0); err != nil || is.MoveStatus != "IDLE" {
		t.Fatalf("GetImagingStatus: %+v err=%v", is, err)
	}
	if !cl.IsPTZSupported(ctx, 0) {
		t.Fatalf("expected IsPTZSupported=true")
	}
	if nodes, err := cl.GetPTZNodes(ctx); err != nil || len(nodes) != 1 || nodes[0].MaximumNumberOfPresets != 64 {
		t.Fatalf("GetPTZNodes: %+v err=%v", nodes, err)
	}
	if cfgs, err := cl.GetPTZConfigurations(ctx); err != nil || len(cfgs) != 1 {
		t.Fatalf("GetPTZConfigurations: %+v err=%v", cfgs, err)
	}
	if st, err := cl.GetPTZStatus(ctx, 0); err != nil || st.Pan != 0.1 || st.Zoom != 0.3 {
		t.Fatalf("GetPTZStatus: %+v err=%v", st, err)
	}
	if err := cl.PTZContinuousMove(ctx, 0, -0.5, 0.25, 0); err != nil {
		t.Fatalf("PTZContinuousMove: %v", err)
	}
	if !strings.Contains(lastPTZMove, `x="-0.5" y="0.25"`) {
		t.Fatalf("unexpected PTZ ContinuousMove body: %s", lastPTZMove)
	}
	if err := cl.PTZStop(ctx, 0); err != nil {
		t.Fatalf("PTZStop: %v", err)
	}
	if tok, err := cl.SetPTZPreset(ctx, 0, "3", "Entrance"); err != nil || tok != "3" {
		t.Fatalf("SetPTZPreset: tok=%q err=%v", tok, err)
	}
	if err := cl.GotoPTZPreset(ctx, 0, "3"); err != nil {
		t.Fatalf("GotoPTZPreset: %v", err)
	}
	if err := cl.RemovePTZPreset(ctx, 0, "3"); err != nil {
		t.Fatalf("RemovePTZPreset: %v", err)
	}
}

func TestSetSynchronizationPointMedia2FallbackAndUnsupported(t *testing.T) {
	const (
		profMain = "prof_main_0"
		profSub  = "prof_sub_1"
		vscTok   = "vsc_0"
		vecMain  = "vec_0"
		vecSub   = "vec_1"
	)

	profilesMedia2XML := func() string {
		return soapOK(fmt.Sprintf(
			`<tr2:GetProfilesResponse>`+
				`<tr2:Profiles %s="%s"><tr2:Name>Main</tr2:Name><tr2:Configurations>`+
				`<tr2:VideoSource %s="%s"><tt:SourceToken>vs_0</tt:SourceToken></tr2:VideoSource>`+
				`<tr2:VideoEncoder %s="%s"><tt:Name>V0</tt:Name><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution></tr2:VideoEncoder>`+
				`</tr2:Configurations></tr2:Profiles>`+
				`<tr2:Profiles %s="%s"><tr2:Name>Sub</tr2:Name><tr2:Configurations>`+
				`<tr2:VideoSource %s="%s"><tt:SourceToken>vs_0</tt:SourceToken></tr2:VideoSource>`+
				`<tr2:VideoEncoder %s="%s"><tt:Name>V1</tt:Name><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>640</tt:Width><tt:Height>360</tt:Height></tt:Resolution></tr2:VideoEncoder>`+
				`</tr2:Configurations></tr2:Profiles>`+
				`</tr2:GetProfilesResponse>`,
			"token", profMain, "token", vscTok, "token", vecMain,
			"token", profSub, "token", vscTok, "token", vecSub,
		))
	}

	t.Run("Media2_DirectSuccess", func(t *testing.T) {
		var mu sync.Mutex
		var m2Bodies []string
		var m1Hits int

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			txt := string(raw)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case strings.Contains(txt, "GetSystemDateAndTime"):
				w.WriteHeader(http.StatusNotFound)
			case strings.Contains(txt, "GetServices"):
				fmt.Fprintf(w, soapOK(`<tds:GetServicesResponse>`+
					`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s/onvif/Media2</tds:XAddr></tds:Service>`+
					`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s/onvif/media_service</tds:XAddr></tds:Service>`+
					`</tds:GetServicesResponse>`), NSMedia2, srv.URL, NSMedia1, srv.URL)
			case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "GetProfiles"):
				_, _ = w.Write([]byte(profilesMedia2XML()))
			case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "SetSynchronizationPoint"):
				m2Bodies = append(m2Bodies, txt)
				_, _ = w.Write([]byte(soapOK(`<tr2:SetSynchronizationPointResponse/>`)))
			case r.URL.Path == "/onvif/media_service" && strings.Contains(txt, "SetSynchronizationPoint"):
				m1Hits++
				_, _ = w.Write([]byte(soapOK(`<trt:SetSynchronizationPointResponse/>`)))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		cl, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
		if err != nil {
			t.Fatalf("NewWithBaseURL: %v", err)
		}
		defer cl.Close()

		ctx := context.Background()
		if err := cl.SetSynchronizationPoint(ctx, 0, 0); err != nil {
			t.Fatalf("Media2 SetSynchronizationPoint main: %v", err)
		}
		if err := cl.SetSynchronizationPoint(ctx, 0, 1); err != nil {
			t.Fatalf("Media2 SetSynchronizationPoint sub: %v", err)
		}

		mu.Lock()
		defer mu.Unlock()
		if m1Hits != 0 || len(m2Bodies) != 2 {
			t.Fatalf("expected 2 Media2 calls and 0 Media1 calls, got m2=%d m1=%d", len(m2Bodies), m1Hits)
		}
		if !strings.Contains(m2Bodies[0], "<tr2:ProfileToken>"+profMain+"</tr2:ProfileToken>") {
			t.Fatalf("unexpected Media2 main payload: %s", m2Bodies[0])
		}
		if !strings.Contains(m2Bodies[1], "<tr2:ProfileToken>"+profSub+"</tr2:ProfileToken>") {
			t.Fatalf("unexpected Media2 sub payload: %s", m2Bodies[1])
		}
	})

	t.Run("Media2_FaultFallbackToMedia1", func(t *testing.T) {
		var mu sync.Mutex
		var m2Hits, m1Hits int
		var lastM1Body string

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			txt := string(raw)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case strings.Contains(txt, "GetSystemDateAndTime"):
				w.WriteHeader(http.StatusNotFound)
			case strings.Contains(txt, "GetServices"):
				fmt.Fprintf(w, soapOK(`<tds:GetServicesResponse>`+
					`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s/onvif/Media2</tds:XAddr></tds:Service>`+
					`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s/onvif/media_service</tds:XAddr></tds:Service>`+
					`</tds:GetServicesResponse>`), NSMedia2, srv.URL, NSMedia1, srv.URL)
			case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "GetProfiles"):
				_, _ = w.Write([]byte(profilesMedia2XML()))
			case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "SetSynchronizationPoint"):
				m2Hits++
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(soapFault("ter:ActionNotSupported", "SetSynchronizationPoint not supported in Media2")))
			case r.URL.Path == "/onvif/media_service" && strings.Contains(txt, "SetSynchronizationPoint"):
				m1Hits++
				lastM1Body = txt
				_, _ = w.Write([]byte(soapOK(`<trt:SetSynchronizationPointResponse/>`)))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		cl, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
		if err != nil {
			t.Fatalf("NewWithBaseURL: %v", err)
		}
		defer cl.Close()

		if err := cl.SetSynchronizationPoint(context.Background(), 0, 1); err != nil {
			t.Fatalf("Media2->Media1 fallback failed: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if m2Hits != 1 || m1Hits != 1 {
			t.Fatalf("expected m2=1 m1=1, got m2=%d m1=%d", m2Hits, m1Hits)
		}
		if !strings.Contains(lastM1Body, "<trt:SetSynchronizationPoint><trt:ProfileToken>"+profSub+"</trt:ProfileToken></trt:SetSynchronizationPoint>") {
			t.Fatalf("unexpected Media1 fallback payload: %s", lastM1Body)
		}
	})

	for _, faultCode := range []string{"ter:ActionNotSupported", "ter:MethodNotSupported"} {
		t.Run("UnsupportedFault_"+faultCode, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				txt := string(raw)
				switch {
				case strings.Contains(txt, "GetSystemDateAndTime"):
					w.WriteHeader(http.StatusNotFound)
				case strings.Contains(txt, "GetServices"):
					fmt.Fprintf(w, soapOK(`<tds:GetServicesResponse>`+
						`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s/onvif/Media2</tds:XAddr></tds:Service>`+
						`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s/onvif/media_service</tds:XAddr></tds:Service>`+
						`</tds:GetServicesResponse>`), NSMedia2, srv.URL, NSMedia1, srv.URL)
				case r.URL.Path == "/onvif/Media2" && strings.Contains(txt, "GetProfiles"):
					_, _ = w.Write([]byte(profilesMedia2XML()))
				case strings.Contains(txt, "SetSynchronizationPoint"):
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(soapFault(faultCode, "operation unsupported")))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			cl, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
			if err != nil {
				t.Fatalf("NewWithBaseURL: %v", err)
			}
			defer cl.Close()

			err = cl.SetSynchronizationPoint(context.Background(), 0, 0)
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("expected ErrUnsupported for %s, got %v", faultCode, err)
			}
		})
	}
}

func TestMedia2Masks_GetMaskOptions_MultiChannelFilter_And_GetServiceCapabilities(t *testing.T) {
	var (
		mu             sync.Mutex
		svcCapsCalls   int
		lastModifyBody string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		txt := string(raw)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(txt, "GetSystemDateAndTime"):
			now := time.Now().UTC()
			fmt.Fprintf(w, soapOK(`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>Manual</tt:DateTimeType><tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`),
				now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day())
		case strings.Contains(txt, "GetServices"):
			// Omit Capabilities on Media2 so Media2Caps lazily probes tr2:GetServiceCapabilities.
			w.Write([]byte(soapOK(`<tds:GetServicesResponse>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/device/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/device_service</tds:XAddr></tds:Service>` +
				`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.77.205/onvif/Media2</tds:XAddr></tds:Service>` +
				`</tds:GetServicesResponse>`)))
		case strings.Contains(txt, "GetServiceCapabilities"):
			svcCapsCalls++
			w.Write([]byte(soapOK(`<tr2:GetServiceCapabilitiesResponse><tr2:Capabilities Mask="true" OSD="true" SnapshotUri="true"/></tr2:GetServiceCapabilitiesResponse>`)))
		case strings.Contains(txt, "GetProfiles"):
			w.Write([]byte(soapOK(`<tr2:GetProfilesResponse>` +
				`<tr2:Profiles token="p1"><tr2:Configurations><tr2:VideoSource token="vsc1"><tt:SourceToken>vs1</tt:SourceToken></tr2:VideoSource><tr2:VideoEncoder token="ve1"><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution></tr2:VideoEncoder></tr2:Configurations></tr2:Profiles>` +
				`<tr2:Profiles token="p2"><tr2:Configurations><tr2:VideoSource token="vsc2"><tt:SourceToken>vs2</tt:SourceToken></tr2:VideoSource><tr2:VideoEncoder token="ve2"><tt:Encoding>H265</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution></tr2:VideoEncoder></tr2:Configurations></tr2:Profiles>` +
				`</tr2:GetProfilesResponse>`)))
		case strings.Contains(txt, "GetMaskOptions"):
			w.Write([]byte(soapOK(`<tr2:GetMaskOptionsResponse><tr2:Options MaxMasks="6" MaxPoints="4" RectangleOnly="true"><tr2:Types>Mosaic</tr2:Types><tr2:Types>Color</tr2:Types></tr2:Options></tr2:GetMaskOptionsResponse>`)))
		case strings.Contains(txt, "GetMasks"):
			// Simulate NVR returning masks from BOTH vsc1 and vsc2 (using singular <Mask> element).
			w.Write([]byte(soapOK(`<tr2:GetMasksResponse>` +
				`<tr2:Mask token="m1"><tr2:ConfigurationToken>vsc1</tr2:ConfigurationToken><tr2:Polygon><tt:Point x="-1" y="1"/><tt:Point x="-0.5" y="1"/><tt:Point x="-0.5" y="0.5"/><tt:Point x="-1" y="0.5"/></tr2:Polygon><tr2:Type>Mosaic</tr2:Type><tr2:Enabled>true</tr2:Enabled></tr2:Mask>` +
				`<tr2:Mask token="m2"><tr2:ConfigurationToken>vsc2</tr2:ConfigurationToken><tr2:Polygon><tt:Point x="0.5" y="-0.5"/><tt:Point x="1" y="-0.5"/><tt:Point x="1" y="-1"/><tt:Point x="0.5" y="-1"/></tr2:Polygon><tr2:Type>Color</tr2:Type><tr2:Enabled>true</tr2:Enabled></tr2:Mask>` +
				`</tr2:GetMasksResponse>`)))
		case strings.Contains(txt, "ModifyMask"):
			lastModifyBody = txt
			w.Write([]byte(soapOK(`<tr2:ModifyMaskResponse/>`)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer cl.Close()
	ctx := context.Background()

	// Lazy tr2:GetServiceCapabilities runs once and discovers Mask=true.
	caps := cl.Media2Caps(ctx)
	if !caps.Supported || !caps.MaskKnown || !caps.Mask {
		t.Fatalf("expected Mask=true via GetServiceCapabilities, got %+v", caps)
	}
	_ = cl.Media2Caps(ctx)
	mu.Lock()
	calls := svcCapsCalls
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected 1 cached GetServiceCapabilities call, got %d", calls)
	}

	opts, err := cl.GetMaskOptions(ctx, 0)
	if err != nil || opts.MaxMasks != 6 || !opts.RectangleOnly || len(opts.Types) != 2 || opts.Types[0] != "Mosaic" {
		t.Fatalf("GetMaskOptions = (%+v, %v)", opts, err)
	}

	// Channel 0 must isolate vsc1 and ignore vsc2!
	ch0Masks, err := cl.GetMasks(ctx, 0)
	if err != nil || len(ch0Masks) != 1 || ch0Masks[0].Token != "m1" || ch0Masks[0].Type != "Mosaic" {
		t.Fatalf("GetMasks(0) = (%+v, %v)", ch0Masks, err)
	}
	ch1Masks, err := cl.GetMasks(ctx, 1)
	if err != nil || len(ch1Masks) != 1 || ch1Masks[0].Token != "m2" {
		t.Fatalf("GetMasks(1) = (%+v, %v)", ch1Masks, err)
	}

	// ModifyMask rejects <3 polygon points.
	if err := cl.ModifyMask(ctx, Mask{Token: "m1", ConfigurationToken: "vsc1", Polygon: []Point{{X: 0, Y: 0}}}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("ModifyMask(<3 pts) err = %v, want ErrInvalidParam", err)
	}
	if err := cl.ModifyMask(ctx, ch0Masks[0]); err != nil {
		t.Fatalf("ModifyMask: %v", err)
	}
	mu.Lock()
	modXML := lastModifyBody
	mu.Unlock()
	if !strings.Contains(modXML, "<tr2:Type>Mosaic</tr2:Type>") {
		t.Fatalf("ModifyMask did not preserve Mosaic type: %s", modXML)
	}
}
