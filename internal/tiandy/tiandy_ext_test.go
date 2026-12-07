package tiandy

import (
	"bytes"
	"context"
	"crypto/md5"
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
	"sync/atomic"
	"testing"
	"time"
)

const (
	testFixtureUser    = "admin"
	testFixtureCred    = "tiandy-unit-fixture-cred"
	testNewFixtureCred = "tiandy-unit-rotated-cred"
)

func testMD5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// verifyDigestAuth validates an RFC 2617 MD5 qop=auth Authorization header.
func verifyDigestAuth(r *http.Request, wantUser, wantCred, realm, nonce string) bool {
	hdr := r.Header.Get("Authorization")
	if !strings.HasPrefix(hdr, "Digest ") {
		return false
	}
	ch := parseDigestChallenge(hdr[len("Digest "):])
	var gotUser, gotResp, gotURI, gotNC, gotCnonce string
	for _, part := range splitCommaQuoted(hdr[len("Digest "):]) {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.Trim(strings.TrimSpace(v), `"`)
		switch k {
		case "username":
			gotUser = v
		case "response":
			gotResp = v
		case "uri":
			gotURI = v
		case "nc":
			gotNC = v
		case "cnonce":
			gotCnonce = v
		}
	}
	if gotUser != wantUser || ch.Realm != realm || ch.Nonce != nonce {
		return false
	}
	ha1 := testMD5Hex(wantUser + ":" + realm + ":" + wantCred)
	ha2 := testMD5Hex(r.Method + ":" + gotURI)
	expected := testMD5Hex(fmt.Sprintf("%s:%s:%s:%s:auth:%s", ha1, nonce, gotNC, gotCnonce, ha2))
	return strings.EqualFold(gotResp, expected)
}

func hostPortFromServer(t *testing.T, srv *httptest.Server) (string, int) {
	t.Helper()
	h, pStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("split addr: %v", err)
	}
	p, err := strconv.Atoi(pStr)
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	return h, p
}

func TestDualAuthDigestAndStaleNonceRetry(t *testing.T) {
	var mu sync.Mutex
	curNonce := "nonce-initial-001"
	staleTriggered := false
	var sawIfModifiedSince bool
	var putSawOptAttr bool
	var restoreBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Modified-Since") == "0" {
			mu.Lock()
			sawIfModifiedSince = true
			mu.Unlock()
		}

		// SessionCheck returns 401 Digest challenge (2022-2024 NVSS_V26.x IPC behavior).
		if strings.HasPrefix(r.URL.Path, "/CGI/Security/SessionCheck") {
			mu.Lock()
			n := curNonce
			mu.Unlock()
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest qop="auth", realm="CGI", nonce="%s"`, n))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		// ONVIF snapshot uses a separate Digest realm ("gSOAP Web Service").
		if strings.HasPrefix(r.URL.Path, "/onvif/getsnapshot") {
			const onvifNonce = "onvif-nonce-777"
			if !verifyDigestAuth(r, testFixtureUser, testFixtureCred, "gSOAP Web Service", onvifNonce) {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest qop="auth", realm="gSOAP Web Service", nonce="%s"`, onvifNonce))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0xFF, 0xD9})
			return
		}

		// Standard CGI/ISAPI endpoints enforce Digest realm="CGI" + simulate stale nonce once.
		mu.Lock()
		n := curNonce
		if r.URL.Path == "/CGI/System/AutoReboot" && !staleTriggered {
			staleTriggered = true
			curNonce = "nonce-rotated-002"
			n = curNonce
			mu.Unlock()
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest qop="auth", realm="CGI", nonce="%s", stale="true"`, n))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Unlock()

		if !verifyDigestAuth(r, testFixtureUser, testFixtureCred, "CGI", n) {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest qop="auth", realm="CGI", nonce="%s"`, n))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch r.URL.Path {
		case "/CGI/System/deviceInfo":
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><DeviceInfo><deviceName>IPC-219</deviceName><model>TC-C130N</model><serialNumber>489494C4524A00652</serialNumber><firmwareVersion>NVSS_V26.2.01.20240604_SP1</firmwareVersion><CPU>43</CPU><Memory>54</Memory><FLASH>88</FLASH></DeviceInfo>`)
		case "/CGI/Device/AllCapabilities/AllCapabilities":
			// Prefix with UTF-8 BOM (0xEF 0xBB 0xBF) as observed live on TC-C130N!
			bom := []byte{0xEF, 0xBB, 0xBF}
			xmlDoc := `<?xml version="1.0" encoding="UTF-8"?><AllCapabilities><oNetWork><bWireless>false</bWireless></oNetWork><oDigital><bDigital>false</bDigital></oDigital><oVCA><bNoIntelliTrace>true</bNoIntelliTrace></oVCA><bWhiteLightSet>true</bWhiteLightSet><bNoLoudSpeaker>false</bNoLoudSpeaker></AllCapabilities>`
			_, _ = w.Write(append(bom, []byte(xmlDoc)...))
		case "/CGI/System/AutoReboot":
			_, _ = io.WriteString(w, `<AutoRebootPara><frequency>everyday</frequency><month>0</month><day>0</day><hour>3</hour><minute>30</minute></AutoRebootPara>`)
		case "/CGI/Streaming/channels/1/type/1":
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><StreamingChannel><id>1</id><channelName>Cam01</channelName><enabled>true</enabled><Video><videoCodecType opt="H.264,H.265">H.265</videoCodecType><videoResolutionWidth>2304</videoResolutionWidth><videoResolutionHeight>1296</videoResolutionHeight><videoQualityControlType opt="CBR,VBR">CBR</videoQualityControlType><constantBitRate max="16384">2048</constantBitRate><maxFrameRate opt="25,20,15,10,5">25</maxFrameRate><GovLength>50</GovLength><SPlus265>true</SPlus265></Video><Audio><enabled>true</enabled><audioCompressionType>G.711A</audioCompressionType></Audio></StreamingChannel>`)
				return
			}
			b, _ := io.ReadAll(r.Body)
			if bytes.Contains(b, []byte(`opt="`)) || bytes.Contains(b, []byte(`max="`)) {
				mu.Lock()
				putSawOptAttr = true
				mu.Unlock()
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `<ResponseStatus><statusCode>254</statusCode><statusString>Parameter Error</statusString></ResponseStatus>`)
				return
			}
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		case "/ISAPI/System/factoryReset/type/0":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			restoreBody = string(b)
			mu.Unlock()
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		case "/CGI/ContentMgmt/record/tracks/1":
			// Simulate diskless IPC HTTP 400 (which also invalidates Digest nonce on real Tiandy).
			mu.Lock()
			curNonce = "nonce-after-400-003"
			mu.Unlock()
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>notSupport</subStatusCode></ResponseStatus>`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	host, port := hostPortFromServer(t, srv)
	c := NewWithPort(host, port, testFixtureUser, testFixtureCred, 5*time.Second)
	defer c.Close()
	ctx := context.Background()

	// 1. DeviceInfo over Digest auth.
	di, err := c.GetDeviceInfo(ctx)
	if err != nil {
		t.Fatalf("GetDeviceInfo: %v", err)
	}
	if di.SerialNumber != "489494C4524A00652" || di.CPU != 43 || di.Memory != 54 {
		t.Fatalf("unexpected DeviceInfo: %+v", di)
	}
	if c.AuthMode() != "digest" {
		t.Fatalf("AuthMode = %q, want digest", c.AuthMode())
	}

	// 2. UTF-8 BOM stripping on AllCapabilities.
	caps, err := c.GetAllCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetAllCapabilities (with BOM): %v", err)
	}
	if caps.HasWireless() || caps.IsDigitalNVR() || caps.HasSmartTrack() || !caps.HasWhiteLight() || !caps.HasLoudSpeaker() {
		t.Fatalf("unexpected capability flags: wireless=%v nvr=%v smartTrack=%v whiteLight=%v speaker=%v",
			caps.HasWireless(), caps.IsDigitalNVR(), caps.HasSmartTrack(), caps.HasWhiteLight(), caps.HasLoudSpeaker())
	}

	// 3. Stale-nonce automatic single retry on /CGI/System/AutoReboot.
	ar, err := c.GetAutoReboot(ctx)
	if err != nil {
		t.Fatalf("GetAutoReboot after stale nonce rotation: %v", err)
	}
	if ar.Frequency != "everyday" || ar.Hour != 3 || ar.Minute != 30 {
		t.Fatalf("unexpected AutoReboot: %+v", ar)
	}

	// 4. Post-400 nonce invalidation recovery: call diskless 400 endpoint, then
	// verify next call recovers seamlessly via fresh 401 challenge!
	_, err = c.GetRecordTrack(ctx, 1)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("diskless GetRecordTrack err = %v, want ErrUnsupported", err)
	}
	if _, err := c.GetDeviceInfo(ctx); err != nil {
		t.Fatalf("GetDeviceInfo after post-400 nonce reset failed: %v", err)
	}

	// 5. StreamingChannel merge-PUT strips opt/max attributes.
	newFPS := 15
	if err := c.SetStreamingChannel(ctx, 1, 1, StreamingChannelUpdate{FPS: &newFPS}); err != nil {
		t.Fatalf("SetStreamingChannel: %v", err)
	}
	if putSawOptAttr {
		t.Fatal("SetStreamingChannel leaked opt/max attributes into PUT body")
	}

	// 6. Native pure-Go HTTP Digest JPEG Snapshot (realm="gSOAP Web Service").
	jpegBytes, err := c.Snapshot(ctx, 0, 0)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !isJPEG(jpegBytes) {
		t.Fatalf("Snapshot returned non-JPEG bytes: % x", jpegBytes)
	}

	// 7. RestoreConfigSafe MUST preserve <net>false</net>.
	if err := c.RestoreConfigSafe(ctx); err != nil {
		t.Fatalf("RestoreConfigSafe: %v", err)
	}
	if !strings.Contains(restoreBody, "<net>false</net>") {
		t.Fatalf("RestoreConfigSafe missing <net>false</net>: %s", restoreBody)
	}
	if !sawIfModifiedSince {
		t.Error("expected If-Modified-Since: 0 header on requests")
	}
}

func TestDualAuthSessionModeAndPort8081Fallback(t *testing.T) {
	var logonCount atomic.Int32
	var sessionExpiredOnce atomic.Bool
	const validSession = "tiandy-sess-live-2025"
	const chalSession = "tiandy-tmp-001"
	const chalKey = "SALTKEY99"
	const chalIters = 5

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/CGI/Security/SessionCheck"):
			_, _ = fmt.Fprintf(w, `<SessionCheck><session>%s</session><key>%s</key><iterations>%d</iterations></SessionCheck>`,
				chalSession, chalKey, chalIters)
		case strings.HasPrefix(r.URL.Path, "/CGI/Security/Logon"):
			b, _ := io.ReadAll(r.Body)
			wantDigest := sessionDigest(testFixtureUser, testFixtureCred, chalKey, chalIters)
			if xmlField(b, "passwd") != wantDigest {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `<ResponseStatus><statusCode>401</statusCode><statusString>Unauthorized</statusString><passwdLeftValue>0</passwdLeftValue></ResponseStatus>`)
				return
			}
			logonCount.Add(1)
			_, _ = fmt.Fprintf(w, `<UserLogon><statusString>OK</statusString><session>%s</session></UserLogon>`, validSession)
		case r.URL.Path == "/CGI/System/deviceInfo":
			if r.Header.Get("HttpSession") != validSession {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			// Simulate one mid-flight session expiry to verify single re-login recovery.
			if !sessionExpiredOnce.Swap(true) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `<DeviceInfo><model>TC-R3440</model><serialNumber>NVR3440SN001</serialNumber><CPU>28</CPU><Memory>41</Memory></DeviceInfo>`)
		case r.URL.Path == "/ISAPI/System/Network/interfaces/1/ipAddress":
			if r.Header.Get("HttpSession") != validSession {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><NetworkInterface><id>1</id><IPAddress><addressingType>static</addressingType><ipAddress>10.1.1.10</ipAddress><subnetMask>255.255.255.0</subnetMask><DefaultGateway><ipAddress>10.1.1.1</ipAddress></DefaultGateway><PrimaryDNS><ipAddress>8.8.8.8</ipAddress></PrimaryDNS></IPAddress><Link><MACAddress>e4:e6:6c:11:22:33</MACAddress><MTU>1500</MTU></Link></NetworkInterface>`)
		case r.URL.Path == "/ISAPI/System/Network/interfaces/2/ipAddress":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	srvAddr := srv.Listener.Addr().String()
	var dialedPorts []string
	var dialMu sync.Mutex

	// Configure port=554 (legacy RTSP port in old cameras.yaml!) -> must probe :80
	// first (simulated refused) and fall back seamlessly to :8081!
	c := NewWithPort("192.168.1.99", 554, testFixtureUser, testFixtureCred, 5*time.Second)
	defer c.Close()
	c.SetDialContext(func(ctx context.Context, network, addr string) (net.Conn, error) {
		_, p, _ := net.SplitHostPort(addr)
		dialMu.Lock()
		dialedPorts = append(dialedPorts, p)
		dialMu.Unlock()
		if p == "80" {
			return nil, errors.New("connection refused on :80")
		}
		var d net.Dialer
		return d.DialContext(ctx, network, srvAddr)
	})

	ctx := context.Background()
	di, err := c.GetDeviceInfo(ctx)
	if err != nil {
		t.Fatalf("GetDeviceInfo via :8081 fallback: %v", err)
	}
	if di.Model != "TC-R3440" || di.SerialNumber != "NVR3440SN001" {
		t.Fatalf("unexpected DeviceInfo: %+v", di)
	}
	if c.HTTPPort() != LegacyHTTPPort {
		t.Fatalf("HTTPPort() = %d, want %d", c.HTTPPort(), LegacyHTTPPort)
	}
	if c.AuthMode() != "session" {
		t.Fatalf("AuthMode() = %q, want session", c.AuthMode())
	}
	if logonCount.Load() != 2 {
		t.Fatalf("expected 2 logons (initial + 1 expiry retry), got %d", logonCount.Load())
	}
	dialMu.Lock()
	if len(dialedPorts) < 2 || dialedPorts[0] != "80" || dialedPorts[1] != "8081" {
		t.Fatalf("expected port fallback sequence [80, 8081], got %v", dialedPorts)
	}
	dialMu.Unlock()

	// Verify locked-account error classification on wrong cred (passwdLeftValue=0).
	cBad := NewWithPort("192.168.1.99", LegacyHTTPPort, testFixtureUser, "wrong-cred-fixture", 5*time.Second)
	defer cBad.Close()
	cBad.SetDialContext(func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, srvAddr)
	})
	if _, err := cBad.GetDeviceInfo(ctx); !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("expected ErrAccountLocked on passwdLeftValue=0, got %v", err)
	}

	// Verify backward-compatible NewISAPIClientWithDialer works over :8081 fallback too.
	isapiCl := NewISAPIClientWithDialer("192.168.1.99", testFixtureUser, testFixtureCred, 5*time.Second, func(ctx context.Context, network, addr string) (net.Conn, error) {
		_, p, _ := net.SplitHostPort(addr)
		if p == "80" {
			return nil, errors.New("connection refused on :80")
		}
		var d net.Dialer
		return d.DialContext(ctx, network, srvAddr)
	})
	nis, err := isapiCl.GetNetworkInterfaces(ctx)
	if err != nil {
		t.Fatalf("NewISAPIClientWithDialer GetNetworkInterfaces: %v", err)
	}
	if len(nis) != 1 || nis[0].IPAddress != "10.1.1.10" || nis[0].MAC != "e4:e6:6c:11:22:33" {
		t.Fatalf("unexpected synthesized interfaces: %+v", nis)
	}
}

func TestErrorClassificationSentinels(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"auth_401", 401, `<ResponseStatus><statusCode>401</statusCode></ResponseStatus>`, ErrAuthFailed},
		{"locked_401", 401, `<ResponseStatus><passwdLeftValue>0</passwdLeftValue></ResponseStatus>`, ErrAccountLocked},
		{"forbidden_403", 403, `<ResponseStatus><statusCode>4</statusCode><subStatusCode>lowPrivilege</subStatusCode></ResponseStatus>`, ErrAuthorityDenied},
		{"invalid_op", 400, `<ResponseStatus><statusCode>5</statusCode><statusString>Invalid Operation</statusString></ResponseStatus>`, ErrAuthorityDenied},
		{"not_support", 400, `<ResponseStatus><statusCode>4</statusCode><statusString>Invalid Operation</statusString><subStatusCode>notSupport</subStatusCode></ResponseStatus>`, ErrUnsupported},
		{"fixed_ptz_code3", 200, `<ResponseStatus><statusCode>3</statusCode><statusString>Device Error</statusString></ResponseStatus>`, ErrUnsupported},
		{"param_err_6", 400, `<ResponseStatus><statusCode>6</statusCode><statusString>Parameter Error</statusString></ResponseStatus>`, ErrInvalidParam},
		{"param_err_254", 400, `<ResponseStatus><statusCode>254</statusCode><statusString>Parameter Error</statusString></ResponseStatus>`, ErrInvalidParam},
		{"ok_200", 200, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := classifyTiandyResponse(http.MethodPut, "/test", tc.status, []byte(tc.body))
			if tc.want == nil {
				if err != nil {
					t.Fatalf("got err=%v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("got err=%v, want errors.Is(_, %v)", err, tc.want)
			}
		})
	}
}

func TestDiscoveryHelpersAndHTTPBanner(t *testing.T) {
	// 1. Tiandy Digest IPC banner (with UTF-8 BOM on conf.js).
	digestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/conf/conf.js":
			_, _ = w.Write(append([]byte{0xEF, 0xBB, 0xBF}, []byte(`var g_conf = { theme: "tiandy", lang: "en" };`)...))
		case strings.HasPrefix(r.URL.Path, "/CGI/Security/SessionCheck"):
			w.Header().Set("WWW-Authenticate", `Digest qop="auth", realm="CGI", nonce="abc"`)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer digestSrv.Close()
	dh, dp := hostPortFromServer(t, digestSrv)
	info, err := ProbeHTTPBanner(context.Background(), dh, dp, 2*time.Second)
	if err != nil || !info.IsTiandy || info.AuthMode != "digest" || info.AuthRealm != "CGI" {
		t.Fatalf("digest banner probe = %+v err=%v", info, err)
	}

	// 2. 2025 Tiandy Session IPC banner.
	sessSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/conf/conf.js":
			_, _ = io.WriteString(w, `window.theme = "tiandy";`)
		case strings.HasPrefix(r.URL.Path, "/CGI/Security/SessionCheck"):
			_, _ = io.WriteString(w, `<SessionCheck><session>s1</session><key>k1</key><iterations>20</iterations></SessionCheck>`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sessSrv.Close()
	sh, sp := hostPortFromServer(t, sessSrv)
	info2, err := ProbeHTTPBanner(context.Background(), sh, sp, 2*time.Second)
	if err != nil || !info2.IsTiandy || info2.AuthMode != "session" {
		t.Fatalf("session banner probe = %+v err=%v", info2, err)
	}

	// 3. Seetong/Topsee MUST be rejected.
	seetongSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "TpseeCAM")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "gSOAP/2.8 fault")
	}))
	defer seetongSrv.Close()
	th, tp := hostPortFromServer(t, seetongSrv)
	info3, err := ProbeHTTPBanner(context.Background(), th, tp, 2*time.Second)
	if err != nil || info3.IsTiandy {
		t.Fatalf("Seetong must not match Tiandy: %+v err=%v", info3, err)
	}

	// 4. RTSP path detection, channel extraction & path building.
	for _, good := range []string{
		"/1/1?transmode=unicast&profile=vaom",
		"/1/1?transmode=unicast&profile=vam",
		"rtsp://admin:cred@10.1.1.219:554/1/2?transmode=unicast&profile=vaom",
		"/2/1",
	} {
		if !IsTiandyRTSPPath(good) {
			t.Errorf("IsTiandyRTSPPath(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{
		"/Streaming/Channels/101",
		"/chID=1&streamType=main&linkType=tcp",
		"/mpeg4?channel=1",
		"/media/video1",
	} {
		if IsTiandyRTSPPath(bad) {
			t.Errorf("IsTiandyRTSPPath(%q) = true, want false", bad)
		}
	}
	if ch, ok := ParseChannelFromRTSP("rtsp://u:p@10.1.1.219:554/3/1?transmode=unicast&profile=vaom", ""); !ok || ch != 3 {
		t.Errorf("ParseChannelFromRTSP IPC = (%d, %v), want (3, true)", ch, ok)
	}
	if ch, ok := ParseChannelFromRTSP("", "/cam/realmonitor?channel=12&subtype=0"); !ok || ch != 12 {
		t.Errorf("ParseChannelFromRTSP NVR = (%d, %v), want (12, true)", ch, ok)
	}
	if got := BuildRTSPLivePath(false, 1, 0); got != "/1/1?transmode=unicast&profile=vaom" {
		t.Errorf("BuildRTSPLivePath IPC = %q", got)
	}
	if got := BuildRTSPLivePath(true, 4, 1); got != "/cam/realmonitor?channel=4&subtype=1" {
		t.Errorf("BuildRTSPLivePath NVR = %q", got)
	}
}

func TestTiandyDESAndGridAndTimezoneHelpers(t *testing.T) {
	// 1. DES-ECB round-trip.
	key := DeriveTiandyDESKey("abcdef123456", testFixtureCred, "")
	if len(key) != 8 {
		t.Fatalf("DES key len = %d, want 8", len(key))
	}
	enc, err := TiandyDESEncryptBase64("operator1", key)
	if err != nil {
		t.Fatalf("DES encrypt: %v", err)
	}
	dec, err := TiandyDESDecryptBase64(enc, key)
	if err != nil || dec != "operator1" {
		t.Fatalf("DES decrypt = %q err=%v, want operator1", dec, err)
	}

	// 2. 18x22 Motion grid hex encode/decode round-trip.
	grid := make([][]bool, 18)
	for r := 0; r < 18; r++ {
		grid[r] = make([]bool, 22)
		for c := 0; c < 22; c++ {
			grid[r][c] = (r+c)%2 == 0
		}
	}
	hexStr := EncodeGridMapHex(grid)
	if len(hexStr) != 18*6 {
		t.Fatalf("grid hex len = %d, want %d", len(hexStr), 18*6)
	}
	back := DecodeGridMapHex(hexStr, 18, 22)
	for r := 0; r < 18; r++ {
		for c := 0; c < 22; c++ {
			if back[r][c] != grid[r][c] {
				t.Fatalf("grid mismatch at (%d,%d): got %v want %v", r, c, back[r][c], grid[r][c])
			}
		}
	}

	// 3. Timezone + DST parsing & formatting (direct Vietnam UTC+7 CST+7:00:00).
	offMin, dstEn, bias, beg, end, ok := ParseTiandyTimeZone("CST+7:00:00")
	if !ok || offMin != 420 || dstEn {
		t.Fatalf("ParseTiandyTimeZone CST+7:00:00 = off=%d dst=%v ok=%v", offMin, dstEn, ok)
	}
	formatted := FormatTiandyTimeZone(-300, true, 60, "M3.2.0/02:00:00", "M11.1.0/02:00:00")
	if formatted != "CST-5:00:00DST+01:00:00,M3.2.0/02:00:00,M11.1.0/02:00:00" {
		t.Fatalf("FormatTiandyTimeZone = %q", formatted)
	}
	offMin, dstEn, bias, beg, end, ok = ParseTiandyTimeZone(formatted)
	if !ok || offMin != -300 || !dstEn || bias != 60 || beg != "M3.2.0/02:00:00" || end != "M11.1.0/02:00:00" {
		t.Fatalf("round-trip ParseTiandyTimeZone failed: off=%d dst=%v bias=%d beg=%q end=%q ok=%v",
			offMin, dstEn, bias, beg, end, ok)
	}
}

func TestConcurrentDualAuthRaceFree(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/CGI/Security/SessionCheck") {
			w.Header().Set("WWW-Authenticate", `Digest qop="auth", realm="CGI", nonce="race-nonce-1"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !verifyDigestAuth(r, testFixtureUser, testFixtureCred, "CGI", "race-nonce-1") {
			w.Header().Set("WWW-Authenticate", `Digest qop="auth", realm="CGI", nonce="race-nonce-1"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `<DeviceInfo><model>TC-C130N</model><serialNumber>RACE123</serialNumber><CPU>22</CPU><Memory>33</Memory></DeviceInfo>`)
	}))
	defer srv.Close()

	h, p := hostPortFromServer(t, srv)
	c := NewWithPort(h, p, testFixtureUser, testFixtureCred, 5*time.Second)
	defer c.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			di, err := c.GetDeviceInfo(context.Background())
			if err != nil {
				errs <- err
				return
			}
			if di.SerialNumber != "RACE123" {
				errs <- fmt.Errorf("unexpected serial %q", di.SerialNumber)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent GetDeviceInfo error: %v", err)
	}
}

func TestGetAdminAccessesEmptyEnabledXML(t *testing.T) {
	// Live Tiandy V26.1/V26.2 cameras return empty <enabled/> (and occasionally empty <portNo/>)
	// in /ISAPI/Security/adminAccesses, which previously crashed xml.Unmarshal into bool.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ISAPI/Security/adminAccesses" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>
<AdminAccessProtocolList>
  <AdminAccessProtocol><id>1</id><enabled>true</enabled><protocol>HTTP</protocol><portNo>80</portNo></AdminAccessProtocol>
  <AdminAccessProtocol><id>2</id><enabled/><protocol>HTTPS</protocol><portNo>443</portNo></AdminAccessProtocol>
  <AdminAccessProtocol><id>3</id><enabled>1</enabled><protocol>RTSP</protocol><portNo>554</portNo></AdminAccessProtocol>
  <AdminAccessProtocol><id>4</id><enabled>false</enabled><protocol>DATA_PORT</protocol><portNo/></AdminAccessProtocol>
</AdminAccessProtocolList>`)
	}))
	defer srv.Close()

	h, p := hostPortFromServer(t, srv)
	cl := NewWithPort(h, p, testFixtureUser, testFixtureCred, 5*time.Second)
	defer cl.Close()

	items, err := cl.GetAdminAccesses(context.Background())
	if err != nil {
		t.Fatalf("GetAdminAccesses failed on empty <enabled/>: %v", err)
	}
	if len(items) != 4 {
		t.Fatalf("len(items) = %d, want 4: %+v", len(items), items)
	}
	if !items[0].Enabled || items[0].Protocol != "HTTP" || items[0].PortNo != 80 {
		t.Errorf("items[0] = %+v, want HTTP:80 enabled=true", items[0])
	}
	if items[1].Enabled || items[1].Protocol != "HTTPS" || items[1].PortNo != 443 {
		t.Errorf("items[1] = %+v, want HTTPS:443 enabled=false (from empty <enabled/>)", items[1])
	}
	if !items[2].Enabled || items[2].Protocol != "RTSP" || items[2].PortNo != 554 {
		t.Errorf("items[2] = %+v, want RTSP:554 enabled=true (from '1')", items[2])
	}
	if items[3].Enabled || items[3].Protocol != "DATA_PORT" || items[3].PortNo != 0 {
		t.Errorf("items[3] = %+v, want DATA_PORT:0 enabled=false", items[3])
	}
}

func TestLogoOverlayGetModifyPutPreservesV262XML(t *testing.T) {
	// Emulates exact live Tiandy TC-C130N (FW NVSS_V26.2) /Logo XML using
	// <channelID>, <enable>, and <LogoPosition><LeftUpX>/<LeftUpY> (plus namespace attr),
	// rejecting legacy <enabled>/<positionX> with HTTP 200 statusCode=5 badXmlFormat.
	var (
		mu         sync.Mutex
		getCount   int
		putCount   int
		lastPutXML string
		curEnabled = false
		curX       = 120
		curY       = 45
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/CGI/System/Video/inputs/channels/1/Logo" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet {
			getCount++
			_, _ = fmt.Fprintf(w,
				"<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<TextOverlayLogo version=\"2.0\" xmlns=\"http://www.isapi.org/ver20/XMLSchema\">\r\n<channelID>1</channelID>\r\n<enable>%t</enable>\r\n<LogoPosition>\r\n<LeftUpX max=\"10000\">%d</LeftUpX>\r\n<LeftUpY max=\"10000\">%d</LeftUpY>\r\n</LogoPosition>\r\n</TextOverlayLogo>\r\n",
				curEnabled, curX, curY)
			return
		}
		if r.Method == http.MethodPut {
			putCount++
			b, _ := io.ReadAll(r.Body)
			lastPutXML = string(b)
			if strings.Contains(lastPutXML, "<enabled>") || strings.Contains(lastPutXML, "<positionX>") || strings.Contains(lastPutXML, `max="`) {
				_, _ = io.WriteString(w, `<ResponseStatus><statusCode>5</statusCode><statusString>Invalid XML Format</statusString><subStatusCode>badXmlFormat</subStatusCode></ResponseStatus>`)
				return
			}
			if !strings.Contains(lastPutXML, "<channelID>1</channelID>") ||
				!strings.Contains(lastPutXML, `xmlns="http://www.isapi.org/ver20/XMLSchema"`) ||
				!strings.Contains(lastPutXML, "<LogoPosition>") {
				_, _ = io.WriteString(w, `<ResponseStatus><statusCode>5</statusCode><statusString>Invalid XML Format</statusString><subStatusCode>badXmlFormat</subStatusCode></ResponseStatus>`)
				return
			}
			curEnabled = xmlField(b, "enable") == "true"
			curX = parseIntLoose(xmlField(b, "LeftUpX"))
			curY = parseIntLoose(xmlField(b, "LeftUpY"))
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		}
	}))
	defer srv.Close()

	h, p := hostPortFromServer(t, srv)
	cl := NewWithPort(h, p, testFixtureUser, testFixtureCred, 5*time.Second)
	defer cl.Close()
	ctx := context.Background()

	// 1. GetLogoOverlay parses <enable>, <LeftUpX>, <LeftUpY>.
	got, err := cl.GetLogoOverlay(ctx, 1)
	if err != nil {
		t.Fatalf("GetLogoOverlay: %v", err)
	}
	if got.Enabled || got.X != 120 || got.Y != 45 {
		t.Fatalf("GetLogoOverlay = %+v, want Enabled=false X=120 Y=45", got)
	}

	// 2. SetLogoOverlay WITHOUT RawXML performs GET-modify-PUT, preserves exact root/namespace/LeftUpX/Y, strips max="...".
	if err := cl.SetLogoOverlay(ctx, 1, LogoOverlay{Enabled: true}); err != nil {
		t.Fatalf("SetLogoOverlay (auto GET-modify-PUT): %v", err)
	}
	got2, err := cl.GetLogoOverlay(ctx, 1)
	if err != nil {
		t.Fatalf("GetLogoOverlay after enable: %v", err)
	}
	if !got2.Enabled || got2.X != 120 || got2.Y != 45 {
		t.Fatalf("after auto GET-modify-PUT = %+v, want Enabled=true X=120 Y=45", got2)
	}

	// 3. SetLogoOverlay WITH RawXML updates <enable> and <LeftUpX>/<LeftUpY> cleanly.
	got2.Enabled = false
	got2.X = 240
	got2.Y = 80
	if err := cl.SetLogoOverlay(ctx, 1, got2); err != nil {
		t.Fatalf("SetLogoOverlay (with RawXML): %v", err)
	}
	got3, err := cl.GetLogoOverlay(ctx, 1)
	if err != nil {
		t.Fatalf("GetLogoOverlay after disable+move: %v", err)
	}
	if got3.Enabled || got3.X != 240 || got3.Y != 80 {
		t.Fatalf("after explicit RawXML PUT = %+v, want Enabled=false X=240 Y=80", got3)
	}

	mu.Lock()
	defer mu.Unlock()
	if putCount != 2 || getCount < 3 {
		t.Fatalf("expected getCount>=3 putCount=2, got get=%d put=%d lastPut=%s", getCount, putCount, lastPutXML)
	}
}

func TestTelnetProtocolAuthIPFilterAndPlatformV262XML(t *testing.T) {
	var (
		mu              sync.Mutex
		lastTelnetBody  string
		lastAuthBody    string
		lastIPFilter    string
		lastPlatformXML string
		telnetEn        = false
		httpBasic       = false
		rtspBasic       = false
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/CGI/System/TelnetCtrl":
			if r.Method == http.MethodGet {
				_, _ = fmt.Fprintf(w, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\r\n<telnetCtrl>\r\n<enable>%t</enable>\r\n</telnetCtrl>\r\n", telnetEn)
				return
			}
			lastTelnetBody = string(b)
			if !strings.Contains(lastTelnetBody, "<telnetCtrl>") {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `<ResponseStatus><statusCode>5</statusCode><subStatusCode>badXmlFormat</subStatusCode></ResponseStatus>`)
				return
			}
			telnetEn = xmlField(b, "enable") == "true"
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		case "/CGI/System/Network/ProtocolAuthType":
			if r.Method == http.MethodGet {
				_, _ = fmt.Fprintf(w, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\r\n<ProtocolAuthType><protocolList><protocol><name>http</name><digest>true</digest><basic>%t</basic></protocol><protocol><name>rtsp</name><digest>true</digest><basic>%t</basic></protocol></protocolList></ProtocolAuthType>", httpBasic, rtspBasic)
				return
			}
			lastAuthBody = string(b)
			if !strings.Contains(lastAuthBody, "<protocolList>") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			httpBasic = strings.Contains(lastAuthBody, "<name>http</name><digest>true</digest><basic>true</basic>")
			rtspBasic = strings.Contains(lastAuthBody, "<name>rtsp</name><digest>true</digest><basic>true</basic>")
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		case "/ISAPI/System/Network/ipFilter":
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><IPFilter><enabled>false</enabled><permissionType>unset</permissionType><IPFilterAddressList max="16"><IPFilterAddress><id>0</id><permissionType>allow</permissionType><addressFilterType>mask</addressFilterType><AddressMask><ipAddress>10.1.1.254</ipAddress><bitMask>24</bitMask></AddressMask></IPFilterAddress></IPFilterAddressList></IPFilter>`)
				return
			}
			lastIPFilter = string(b)
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		case "/CGI/System/Platform":
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><PlatformList><Platform><platformName>onvif</platformName><enabled>true</enabled><supportH265>true</supportH265></Platform><Platform><platformName>cgi</platformName><enabled>true</enabled></Platform></PlatformList>`)
				return
			}
			lastPlatformXML = string(b)
			_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	h, p := hostPortFromServer(t, srv)
	cl := NewWithPort(h, p, testFixtureUser, testFixtureCred, 5*time.Second)
	defer cl.Close()
	ctx := context.Background()

	// 1. TelnetCtrl uses lowercase <telnetCtrl> root tag.
	if err := cl.SetTelnetCtrl(ctx, true); err != nil {
		t.Fatalf("SetTelnetCtrl(true): %v", err)
	}
	if got, err := cl.GetTelnetCtrl(ctx); err != nil || !got {
		t.Fatalf("GetTelnetCtrl = (%v, %v), want (true, nil)", got, err)
	}

	// 2. ProtocolAuthType parses & writes live <protocolList><protocol> XML.
	pa, err := cl.GetProtocolAuthType(ctx)
	if err != nil || pa.HTTP != "digest" || pa.RTSP != "digest" {
		t.Fatalf("GetProtocolAuthType = %+v err=%v, want digest/digest", pa, err)
	}
	pa.RTSP = "digest/basic"
	if err := cl.SetProtocolAuthType(ctx, pa); err != nil {
		t.Fatalf("SetProtocolAuthType: %v", err)
	}
	pa2, err := cl.GetProtocolAuthType(ctx)
	if err != nil || pa2.HTTP != "digest" || pa2.RTSP != "digest/basic" {
		t.Fatalf("GetProtocolAuthType after PUT = %+v err=%v", pa2, err)
	}

	// 3. IPFilter parses <AddressMask><ipAddress> and preserves AddressMask on PUT.
	ipf, err := cl.GetIPFilter(ctx)
	if err != nil || ipf.Enabled || ipf.PermissionType != "unset" || len(ipf.Addresses) != 1 || ipf.Addresses[0] != "10.1.1.254" {
		t.Fatalf("GetIPFilter = %+v err=%v", ipf, err)
	}
	ipf.Enabled = true
	if err := cl.SetIPFilter(ctx, ipf); err != nil {
		t.Fatalf("SetIPFilter: %v", err)
	}
	// Empty-list enable with permissionType="unset" defaults safely to "deny".
	if err := cl.SetIPFilter(ctx, IPFilterConfig{Enabled: true, PermissionType: "unset"}); err != nil {
		t.Fatalf("SetIPFilter(empty): %v", err)
	}

	// 4. Platforms preserves <supportH265>.
	plats, _, err := cl.GetPlatforms(ctx)
	if err != nil || len(plats) != 2 || plats[0].SupportH265 != "true" {
		t.Fatalf("GetPlatforms = %+v err=%v", plats, err)
	}
	if err := cl.SetPlatforms(ctx, plats); err != nil {
		t.Fatalf("SetPlatforms: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(lastTelnetBody, "<telnetCtrl><enable>true</enable></telnetCtrl>") {
		t.Errorf("SetTelnetCtrl body = %q", lastTelnetBody)
	}
	if !strings.Contains(lastIPFilter, "<permissionType>deny</permissionType>") {
		t.Errorf("SetIPFilter empty-list body = %q, want permissionType=deny", lastIPFilter)
	}
	if !strings.Contains(lastPlatformXML, "<supportH265>true</supportH265>") {
		t.Errorf("SetPlatforms stripped <supportH265>: %q", lastPlatformXML)
	}
}

// TestTiandyPrivacyMaskV262Schema verifies GET/PUT /ISAPI/System/Video/inputs/channels/1/PrivacyMask
// matches live Tiandy NVSS V26.1/V26.2 Web6 schema:
//   - 0-based <id>0..3</id>, NO <enabled> inside <PrivacyMaskRegion>
//   - Exactly 2 <RegionCoordinates> points (top-left, bottom-right) in 0..10000
//   - Unused slots padded to maxRegions (4) with (0,0)-(0,0)
//   - GET-modify-PUT preserves root XML attributes and sibling tags
func TestTiandyPrivacyMaskV262Schema(t *testing.T) {
	type coordDoc struct {
		X int `xml:"positionX"`
		Y int `xml:"positionY"`
	}
	type regDoc struct {
		ID      int        `xml:"id"`
		Enabled string     `xml:"enabled"`
		Coords  []coordDoc `xml:"RegionCoordinatesList>RegionCoordinates"`
	}
	type pmDoc struct {
		Enabled string   `xml:"enabled"`
		Regions []regDoc `xml:"PrivacyMaskRegionList>PrivacyMaskRegion"`
	}

	var (
		mu          sync.Mutex
		storedXML   = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\r\n<PrivacyMask version=\"2.0\">\r\n<enabled>false</enabled>\r\n<PrivacyMaskRegionList/></PrivacyMask>"
		lastPutBody string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/CGI/Security/SessionCheck") {
			w.Header().Set("WWW-Authenticate", `Digest realm="CGI", nonce="pmv262", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="CGI", nonce="pmv262", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/ISAPI/System/Video/inputs/channels/1/PrivacyMask" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, storedXML)
			return
		}
		b, _ := io.ReadAll(r.Body)
		lastPutBody = string(b)

		// Emulate strict Tiandy V26.2 firmware parser:
		// reads ONLY first 2 <RegionCoordinates> as (x1,y1),(x2,y2), discards
		// zero-width/zero-height slots and clears everything when enabled=false.
		var parsed pmDoc
		if err := xml.Unmarshal(b, &parsed); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		en := parseBoolLoose(parsed.Enabled)
		var active []regDoc
		if en {
			for _, reg := range parsed.Regions {
				if len(reg.Coords) < 2 {
					continue
				}
				p0, p1 := reg.Coords[0], reg.Coords[1]
				if p0.X == p1.X || p0.Y == p1.Y {
					continue
				}
				active = append(active, regDoc{ID: reg.ID, Coords: []coordDoc{p0, p1}})
			}
		}
		if len(active) == 0 {
			storedXML = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<PrivacyMask version=\"2.0\">\n<enabled>false</enabled>\n<PrivacyMaskRegionList/></PrivacyMask>"
		} else {
			var sb strings.Builder
			sb.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<PrivacyMask version=\"2.0\">\n<enabled>true</enabled>\n<PrivacyMaskRegionList>\n")
			for _, a := range active {
				fmt.Fprintf(&sb, "<PrivacyMaskRegion><id>%d</id><RegionCoordinatesList>"+
					"<RegionCoordinates><positionX>%d</positionX><positionY>%d</positionY></RegionCoordinates>"+
					"<RegionCoordinates><positionX>%d</positionX><positionY>%d</positionY></RegionCoordinates>"+
					"</RegionCoordinatesList></PrivacyMaskRegion>\n",
					a.ID, a.Coords[0].X, a.Coords[0].Y, a.Coords[1].X, a.Coords[1].Y)
			}
			sb.WriteString("</PrivacyMaskRegionList>\n</PrivacyMask>")
			storedXML = sb.String()
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`)
	}))
	defer srv.Close()

	h, p := hostPortFromServer(t, srv)
	cl := NewWithPort(h, p, testFixtureUser, testFixtureCred, 5*time.Second)
	defer cl.Close()
	ctx := context.Background()

	// 1. Initial empty self-closing <PrivacyMaskRegionList/>
	pm0, err := cl.GetPrivacyMask(ctx, 1)
	if err != nil || pm0.Enabled || pm0.MaxRegions != 4 || len(pm0.Regions) != 0 {
		t.Fatalf("initial GetPrivacyMask = %+v err=%v", pm0, err)
	}

	// 2. Save 2 zones using GET-modify-PUT -> verify strict Tiandy Web6 XML on the wire
	err = cl.SetPrivacyMask(ctx, 1, PrivacyMask{
		Enabled:    true,
		MaxRegions: pm0.MaxRegions,
		RawXML:     pm0.RawXML,
		Regions: []PrivacyMaskRect{
			{ID: 0, Enabled: true, X: 500, Y: 500, W: 4000, H: 3000},
			{ID: 1, Enabled: true, X: 6000, Y: 6000, W: 3000, H: 3000},
		},
	})
	if err != nil {
		t.Fatalf("SetPrivacyMask(2 zones): %v", err)
	}

	mu.Lock()
	put2 := lastPutBody
	mu.Unlock()
	if !strings.Contains(put2, `<PrivacyMask version="2.0">`) {
		t.Errorf("SetPrivacyMask lost root version attribute: %s", put2)
	}
	var sent2 pmDoc
	if err := xml.Unmarshal([]byte(put2), &sent2); err != nil {
		t.Fatalf("unmarshal PUT body: %v\n%s", err, put2)
	}
	if sent2.Enabled != "true" || len(sent2.Regions) != 4 {
		t.Fatalf("PUT sent enabled=%q regions=%d, want true & 4 padded slots:\n%s", sent2.Enabled, len(sent2.Regions), put2)
	}
	for i, reg := range sent2.Regions {
		if reg.ID != i {
			t.Errorf("slot %d id=%d, want %d", i, reg.ID, i)
		}
		if reg.Enabled != "" {
			t.Errorf("slot %d must NOT contain inner <enabled> tag, got %q", i, reg.Enabled)
		}
		if len(reg.Coords) != 2 {
			t.Fatalf("slot %d has %d RegionCoordinates, want exactly 2", i, len(reg.Coords))
		}
	}
	if sent2.Regions[0].Coords[0] != (coordDoc{500, 500}) || sent2.Regions[0].Coords[1] != (coordDoc{4500, 3500}) {
		t.Errorf("slot 0 coords = %+v, want (500,500)-(4500,3500)", sent2.Regions[0].Coords)
	}
	if sent2.Regions[2].Coords[0] != (coordDoc{0, 0}) || sent2.Regions[2].Coords[1] != (coordDoc{0, 0}) {
		t.Errorf("padded slot 2 coords = %+v, want (0,0)-(0,0)", sent2.Regions[2].Coords)
	}

	// Read-back confirms both zones persisted with 0-based IDs
	pm2, err := cl.GetPrivacyMask(ctx, 1)
	if err != nil || !pm2.Enabled || len(pm2.Regions) != 2 {
		t.Fatalf("GetPrivacyMask after 2 zones = %+v err=%v", pm2, err)
	}
	if pm2.Regions[0].ID != 0 || pm2.Regions[0].X != 500 || pm2.Regions[0].W != 4000 || pm2.Regions[0].H != 3000 {
		t.Errorf("zone 0 mismatch: %+v", pm2.Regions[0])
	}
	if pm2.Regions[1].ID != 1 || pm2.Regions[1].X != 6000 || pm2.Regions[1].W != 3000 {
		t.Errorf("zone 1 mismatch: %+v", pm2.Regions[1])
	}

	// 3. Delete zone 2 (save 1 zone) -> padded slot 1 (0,0) clears zone 2 cleanly
	if err := cl.SetPrivacyMask(ctx, 1, PrivacyMask{
		Enabled: true,
		Regions: []PrivacyMaskRect{{ID: 0, Enabled: true, X: 500, Y: 500, W: 2000, H: 2000}},
	}); err != nil {
		t.Fatalf("SetPrivacyMask(1 zone): %v", err)
	}
	pm1, err := cl.GetPrivacyMask(ctx, 1)
	if err != nil || !pm1.Enabled || len(pm1.Regions) != 1 || pm1.Regions[0].W != 2000 {
		t.Fatalf("GetPrivacyMask after deleting zone 2 = %+v err=%v", pm1, err)
	}

	// 4. Disable -> clears all slots cleanly
	if err := cl.SetPrivacyMask(ctx, 1, PrivacyMask{Enabled: false}); err != nil {
		t.Fatalf("SetPrivacyMask(disable): %v", err)
	}
	pmOff, err := cl.GetPrivacyMask(ctx, 1)
	if err != nil || pmOff.Enabled || len(pmOff.Regions) != 0 {
		t.Fatalf("GetPrivacyMask after disable = %+v err=%v", pmOff, err)
	}
}
