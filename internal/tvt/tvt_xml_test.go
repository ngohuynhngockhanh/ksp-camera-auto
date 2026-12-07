package tvt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const (
	xmlTestFixtureUser      = "admin"
	xmlTestFixtureCred      = "FixtureMockValue!9"
	xmlTestFixtureNewCred   = "FixtureUpdatedVal!2"
	xmlTestFixtureIPCCred   = "FixtureIPCMock!7"
	xmlTestFixtureSecCode   = "FIXTURE_CODE_NEVER_ECHO"
	xmlTestFixtureSessionID = "SESS-GUID-9000"
	xmlTestFixtureAESKey16  = "0123456789abcdef"
)

func newMockNVMSClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	h, p := hostPortFromServer(t, srv)
	cl := New(h, p, xmlTestFixtureUser, xmlTestFixtureCred, 5*time.Second)
	t.Cleanup(func() { _ = cl.Close() })
	return cl, srv
}

func writeNVMSOK(w http.ResponseWriter, contentXML string) {
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>success</status>` + contentXML + `</response>`))
}

func writeNVMSFail(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><response version="1.0" systemType="NVMS-9000"><status>fail</status><errorCode>` + code + `</errorCode></response>`))
}

func TestCryptoHelpersAndErrorMappings(t *testing.T) {
	// AES-ECB zero-pad roundtrip (AES-128 & AES-256)
	ct16 := EncryptECBZeroPad(xmlTestFixtureIPCCred, []byte(xmlTestFixtureAESKey16))
	if ct16 == "" || strings.Contains(ct16, xmlTestFixtureIPCCred) {
		t.Fatalf("EncryptECBZeroPad(16B) failed or leaked plaintext: %q", ct16)
	}
	if got := DecryptECBZeroPad(ct16, xmlTestFixtureAESKey16); got != xmlTestFixtureIPCCred {
		t.Fatalf("DecryptECBZeroPad(16B) = %q, want %q", got, xmlTestFixtureIPCCred)
	}

	_, md5Hex := ComputePasswordDigest(xmlTestFixtureCred, "nonce-42")
	ct32 := EncryptECBZeroPad("session-key-16ch", []byte(md5Hex))
	if got := DecryptECBZeroPad(ct32, md5Hex); got != "session-key-16ch" {
		t.Fatalf("DecryptECBZeroPad(32B) = %q, want session-key-16ch", got)
	}
	if bad := EncryptECBZeroPad("hello", []byte("short")); bad != "" {
		t.Fatalf("expected empty ciphertext for invalid key length, got %q", bad)
	}

	// PasswordMD5Base64 = base64(hex_lower(md5(pw)))
	b64 := PasswordMD5Base64(xmlTestFixtureCred)
	if len(b64) != 44 || strings.Contains(b64, xmlTestFixtureCred) {
		t.Fatalf("unexpected PasswordMD5Base64 output: %q", b64)
	}

	// NVMS error code sentinel mappings
	cases := []struct {
		code string
		want error
	}{
		{"536870953", ErrAuthorityDenied},
		{"536870943", ErrInvalidParam},
		{"536871004", ErrInvalidParam},
		{"536870947", ErrAuthFailed},
		{"536870948", ErrAuthFailed},
		{"536870951", ErrAccountLocked},
		{"536871011", ErrSessionTimeout},
		{"536871011", ErrSessionExpired},
	}
	for _, tc := range cases {
		raw := []byte(`<response><status>fail</status><errorCode>` + tc.code + `</errorCode></response>`)
		err := checkXMLSuccess("testOp", raw)
		if !errors.Is(err, tc.want) {
			t.Errorf("errorCode %s -> %v, want %v", tc.code, err, tc.want)
		}
	}
}

func TestONVIFOnlyReturnsAuthorityDeniedOnXML(t *testing.T) {
	cl, _ := newMockNVMSClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			writeNVMSOK(w, `<content><nonce>n1</nonce><sessionId>{SID-ONVIF}</sessionId><token>t1</token></content>`)
		case "/doLogin":
			writeNVMSFail(w, "536870948")
		case "/onvif/device_service":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetDeviceInformationResponse><Manufacturer>TVT</Manufacturer><Model>NVR-0816B2-16P</Model><SerialNumber>NF020086R54E</SerialNumber></GetDeviceInformationResponse></s:Body></s:Envelope>`))
		default:
			http.NotFound(w, r)
		}
	})
	ctx := context.Background()
	if _, err := cl.GetDeviceInfo(ctx); err != nil {
		t.Fatalf("GetDeviceInfo ONVIF fallback failed: %v", err)
	}
	if cl.IsXMLAuthed() {
		t.Fatalf("expected IsXMLAuthed()=false in ONVIF-only mode")
	}
	if !cl.IsONVIFOnly() {
		t.Fatalf("expected IsONVIFOnly()=true in ONVIF-only mode")
	}
	if _, err := cl.GetDisksSMART(ctx); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied in ONVIF-only mode, got %v", err)
	}
	if _, err := cl.ExportConfigBackupXML(ctx); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied for WS backup in ONVIF-only mode, got %v", err)
	}
}

func TestGUIDChannelIDsDualWatermarkAndStorageFormatRelogin(t *testing.T) {
	const (
		guidCh1 = "{11111111-AAAA-BBBB-CCCC-000000000001}"
		guidCh2 = "{22222222-AAAA-BBBB-CCCC-000000000002}"
		diskID1 = "{DISK-SATA-GUID-01}"
	)
	var (
		loginCount       atomic.Int32
		formatNonceMu    sync.Mutex
		formatAuthSeen   string
		editEncodeBody   string
		editDevBody      string
		editWMBody       string
		editDiskModeBody string
		calledLegacyDisk atomic.Bool
	)

	cl, _ := newMockNVMSClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		switch r.URL.Path {
		case "/reqLogin":
			n := loginCount.Add(1)
			nonce := fmt.Sprintf("NONCE-%d", n)
			writeNVMSOK(w, `<content><nonce>`+nonce+`</nonce><sessionId>{`+xmlTestFixtureSessionID+`}</sessionId><token>tok-`+nonce+`</token></content>`)
		case "/doLogin":
			n := loginCount.Load()
			nonce := fmt.Sprintf("NONCE-%d", n)
			wantSha, md5Hex := ComputePasswordDigest(xmlTestFixtureCred, nonce)
			if !strings.Contains(txt, wantSha) {
				writeNVMSFail(w, "536870948")
				return
			}
			encSK := EncryptECBZeroPad(xmlTestFixtureAESKey16, []byte(md5Hex))
			writeNVMSOK(w, `<content><sessionKey>`+encSK+`</sessionKey><securityVer>1</securityVer></content>`)
		case "/queryDevList":
			// Deliberately out of order to verify chlIndex sorting.
			writeNVMSOK(w, `<content>`+
				`<item id="`+guidCh2+`"><name>Table 8</name><ip>192.168.1.102</ip><port>80</port><chlIndex>2</chlIndex><protocolType>TVT</protocolType></item>`+
				`<item id="`+guidCh1+`"><name>Table 1</name><ip>192.168.1.101</ip><port>80</port><chlIndex>1</chlIndex><protocolType>TVT</protocolType></item>`+
				`</content>`)
		case "/queryNodeEncodeInfo":
			writeNVMSOK(w, `<content>`+
				`<item id="`+guidCh1+`"><name>Table 1</name><main enct="H265" aGOP="40"/><an res="3072x2048" fps="20" QoI="4096" audio="true" bitType="VBR"/></item>`+
				`<item id="`+guidCh2+`"><name>Table 8</name><main enct="H264" aGOP="60"/><an res="2880x1620" fps="30" QoI="4096" audio="false" bitType="VBR"/></item>`+
				`</content>`)
		case "/queryNetworkNodeEncodeInfo":
			writeNVMSOK(w, `<content>`+
				`<item id="`+guidCh2+`"><name>Table 8</name><sub res="704x480" fps="15" QoI="512" bitType="CBR" enct="H265" GOP="30"/></item>`+
				`</content>`)
		case "/editNodeEncodeInfo":
			editEncodeBody = txt
			writeNVMSOK(w, "")
		case "/queryIPChlORChlOSD":
			if !strings.Contains(txt, guidCh2) {
				writeNVMSFail(w, "536870943")
				return
			}
			writeNVMSOK(w, `<content><chl id="`+guidCh2+`"><chlName><switch>true</switch><X>10</X><Y>20</Y><name>Table 8</name></chlName><time><switch>true</switch><X>80</X><Y>20</Y><dateFormat>dd/MM/yyyy</dateFormat><timeFormat>24</timeFormat></time><waterMark><switch>true</switch><customText>Celestial AU</customText></waterMark></chl></content>`)
		case "/editDev":
			editDevBody = txt
			writeNVMSOK(w, "")
		case "/editChlWaterMark":
			editWMBody = txt
			writeNVMSOK(w, "")
		case "/queryDiskInfo":
			calledLegacyDisk.Store(true)
			http.NotFound(w, r)
		case "/queryStorageDevInfo":
			writeNVMSOK(w, `<content><cycleRecord>true</cycleRecord><diskList><item id="`+diskID1+`"><diskInterfaceType>SATA</diskInterfaceType><slotIndex>1</slotIndex><serialNum>WD-SER-123</serialNum><model>WD40PURZ</model><size>3815447</size><freeSpace>500000</freeSpace><recStartDate>2026-11-14</recStartDate><recEndDate>2026-12-07</recEndDate></item></diskList></content>`)
		case "/queryDiskStatus":
			writeNVMSOK(w, `<content><item id="`+diskID1+`"><diskStatus>read/write</diskStatus><diskEncryptStatus>none</diskEncryptStatus></item></content>`)
		case "/queryDiskDetailInfo":
			writeNVMSOK(w, `<content><model>WD40PURZ</model><serialNum>WD-SER-123</serialNum><size>3815447</size><freeSpace>500000</freeSpace><diskStatus>read/write</diskStatus></content>`)
		case "/formatDisk":
			// Force session timeout on first attempt so we verify AuthBlockXML recomputes with NONCE-2!
			if loginCount.Load() == 1 {
				writeNVMSFail(w, "536871011")
				return
			}
			formatNonceMu.Lock()
			formatAuthSeen = txt
			formatNonceMu.Unlock()
			writeNVMSOK(w, "")
		case "/queryDiskMode":
			writeNVMSOK(w, `<content><diskMode>normal</diskMode><raidSwitch>false</raidSwitch><diskList><item id="`+diskID1+`"><property>read/write</property><diskGroup>1</diskGroup></item></diskList></content>`)
		case "/editDiskMode":
			editDiskModeBody = txt
			writeNVMSOK(w, "")
		case "/doLogout":
			writeNVMSOK(w, "")
		default:
			http.NotFound(w, r)
		}
	})

	ctx := context.Background()

	// ChannelID cache + GUID resolution + numeric fallback for ch0=2 (ch1=3)
	if got := cl.ChannelID(ctx, 0); got != guidCh1 {
		t.Fatalf("ChannelID(0) = %q, want %q", got, guidCh1)
	}
	if got := cl.ChannelID(ctx, 1); got != guidCh2 {
		t.Fatalf("ChannelID(1) = %q, want %q", got, guidCh2)
	}
	if got := cl.ChannelID(ctx, 2); got != "3" {
		t.Fatalf("ChannelID(2) fallback = %q, want 3", got)
	}
	if !cl.IsXMLAuthed() || cl.IsONVIFOnly() {
		t.Fatalf("expected IsXMLAuthed=true IsONVIFOnly=false")
	}

	// ProbeAll with GUID channel IDs
	streams, err := cl.ProbeAll(ctx)
	if err != nil || len(streams) != 3 {
		t.Fatalf("ProbeAll GUID streams=%+v err=%v", streams, err)
	}
	if streams[0].Channel != 1 || streams[1].Channel != 2 || streams[2].Channel != 2 || streams[2].Stream != 1 {
		t.Fatalf("unexpected GUID stream channel mapping: %+v", streams)
	}

	// SetStreamConfig uses GUID id attribute
	if err := cl.SetStreamConfig(ctx, 1, 0, func(si *StreamInfo) { si.Compression = "H.265" }); err != nil {
		t.Fatalf("SetStreamConfig: %v", err)
	}
	if !strings.Contains(editEncodeBody, `id="`+guidCh2+`"`) {
		t.Fatalf("editNodeEncodeInfo missing GUID id: %s", editEncodeBody)
	}

	// GetChannelOSD parses dual <waterMark><customText> + GUID
	nm, lines, en, ok, err := cl.GetChannelOSD(ctx, 1)
	if err != nil || !ok || nm != "Table 8" || len(lines) != 2 || lines[1] != "Celestial AU" || !en[1] {
		t.Fatalf("GetChannelOSD got name=%q lines=%v en=%v ok=%v err=%v", nm, lines, en, ok, err)
	}

	// SetChannelName & SetOSD (dual watermark tags)
	if err := cl.SetChannelName(ctx, 1, "Table 8 VIP"); err != nil {
		t.Fatalf("SetChannelName: %v", err)
	}
	if !strings.Contains(editDevBody, "<id>"+guidCh2+"</id>") {
		t.Fatalf("editDev missing GUID: %s", editDevBody)
	}
	if n, err := cl.SetOSD(ctx, 1, []string{"WaterMark Text"}, []bool{true}); err != nil || n != 1 {
		t.Fatalf("SetOSD n=%d err=%v", n, err)
	}
	if !strings.Contains(editWMBody, `<watermark><value>WaterMark Text</value><switch>true</switch></watermark>`) ||
		!strings.Contains(editWMBody, `<waterMark><switch>true</switch><customText>WaterMark Text</customText></waterMark>`) {
		t.Fatalf("SetOSD missing dual watermark tags: %s", editWMBody)
	}

	// GetStorageInfo uses real endpoints, NEVER /queryDiskInfo
	disks, err := cl.GetStorageInfo(ctx)
	if err != nil || len(disks) != 1 || disks[0].Details[0].Path != diskID1 || disks[0].Details[0].Type != "ReadWrite" {
		t.Fatalf("GetStorageInfo=%+v err=%v", disks, err)
	}
	if calledLegacyDisk.Load() {
		t.Fatalf("broken /queryDiskInfo endpoint was called!")
	}

	// FormatDisk triggers 536871011 relogin and recomputes AuthBlockXML with NONCE-2 + resolves "SATA-1" -> diskID1
	if err := cl.FormatDisk(ctx, "SATA-1"); err != nil {
		t.Fatalf("FormatDisk: %v", err)
	}
	wantSha2, _ := ComputePasswordDigest(xmlTestFixtureCred, "NONCE-2")
	formatNonceMu.Lock()
	seen := formatAuthSeen
	formatNonceMu.Unlock()
	if !strings.Contains(seen, diskID1) || !strings.Contains(seen, "<auth><userName>"+xmlTestFixtureUser+"</userName><password>"+wantSha2+"</password></auth>") {
		t.Fatalf("FormatDisk missing resolved diskID or fresh NONCE-2 auth block: %s", seen)
	}

	// GetDiskMode / SetDiskMode with AuthBlockXML
	dm, err := cl.GetDiskMode(ctx)
	if err != nil || dm.DiskMode != "normal" || len(dm.Disks) != 1 {
		t.Fatalf("GetDiskMode=%+v err=%v", dm, err)
	}
	if err := cl.SetDiskMode(ctx, *dm); err != nil {
		t.Fatalf("SetDiskMode: %v", err)
	}
	if !strings.Contains(editDiskModeBody, "<auth><userName>"+xmlTestFixtureUser+"</userName><password>"+wantSha2+"</password></auth>") {
		t.Fatalf("editDiskMode missing AuthBlockXML: %s", editDiskModeBody)
	}
}

func TestGetDisksSMARTClassification(t *testing.T) {
	cl, _ := newMockNVMSClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		switch r.URL.Path {
		case "/reqLogin":
			writeNVMSOK(w, `<content><nonce>sn1</nonce><sessionId>{SID-SM}</sessionId><token>t</token></content>`)
		case "/doLogin":
			writeNVMSOK(w, `<content><securityVer>1</securityVer></content>`)
		case "/queryStorageDevInfo":
			writeNVMSOK(w, `<content><cycleRecord>true</cycleRecord><diskList>`+
				`<item id="disk-hot"><diskInterfaceType>SATA</diskInterfaceType><slotIndex>1</slotIndex><model>WD40PURZ</model><serialNum>S1</serialNum><size>4000000</size><freeSpace>1000000</freeSpace></item>`+
				`<item id="disk-warm"><diskInterfaceType>SATA</diskInterfaceType><slotIndex>2</slotIndex><model>ST4000VX013</model><serialNum>S2</serialNum><size>4000000</size><freeSpace>2000000</freeSpace></item>`+
				`<item id="disk-ok"><diskInterfaceType>SATA</diskInterfaceType><slotIndex>3</slotIndex><model>WD60PURZ</model><serialNum>S3</serialNum><size>6000000</size><freeSpace>3000000</freeSpace></item>`+
				`<item id="disk-badsec"><diskInterfaceType>SATA</diskInterfaceType><slotIndex>4</slotIndex><model>ST2000VX008</model><serialNum>S4</serialNum><size>2000000</size><freeSpace>500000</freeSpace></item>`+
				`</diskList></content>`)
		case "/queryDiskStatus":
			writeNVMSOK(w, `<content>`+
				`<item id="disk-hot"><diskStatus>read/write</diskStatus></item>`+
				`<item id="disk-warm"><diskStatus>read/write</diskStatus></item>`+
				`<item id="disk-ok"><diskStatus>read/write</diskStatus></item>`+
				`<item id="disk-badsec"><diskStatus>read/write</diskStatus></item>`+
				`</content>`)
		case "/queryAllDisksHealthStatus":
			writeNVMSOK(w, `<content>`+
				`<item id="disk-hot"><healthStatus>normal</healthStatus></item>`+
				`<item id="disk-warm"><healthStatus>advisory</healthStatus></item>`+
				`<item id="disk-ok"><healthStatus>normal</healthStatus></item>`+
				`<item id="disk-badsec"><healthStatus>warning</healthStatus></item>`+
				`</content>`)
		case "/queryDiskSmartInfo":
			switch {
			case strings.Contains(txt, "disk-hot"):
				writeNVMSOK(w, `<content><diskStatus>normal</diskStatus><powerOnDays>100</powerOnDays><temperature>62</temperature><smartItems><item id="5"><value>100</value><worstValue>100</worstValue><threshold>10</threshold><rawValue>0</rawValue><smartStatus>ok</smartStatus></item></smartItems></content>`)
			case strings.Contains(txt, "disk-warm"):
				writeNVMSOK(w, `<content><diskStatus>normal</diskStatus><powerOnDays>50</powerOnDays><temperature>55</temperature><smartItems><item id="194"><value>45</value><worstValue>40</worstValue><threshold>0</threshold><rawValue>55</rawValue><smartStatus>ok</smartStatus></item></smartItems></content>`)
			case strings.Contains(txt, "disk-ok"):
				writeNVMSOK(w, `<content><diskStatus>normal</diskStatus><powerOnDays>10</powerOnDays><temperature>38</temperature><smartItems><item id="9"><value>99</value><worstValue>99</worstValue><threshold>0</threshold><rawValue>245</rawValue><smartStatus>ok</smartStatus></item></smartItems></content>`)
			case strings.Contains(txt, "disk-badsec"):
				writeNVMSOK(w, `<content><diskStatus>normal</diskStatus><powerOnDays>400</powerOnDays><temperature>41</temperature><smartItems><item id="198"><value>100</value><worstValue>100</worstValue><threshold>0</threshold><rawValue>3</rawValue><smartStatus>bad</smartStatus></item><item id="197"><value>100</value><worstValue>100</worstValue><threshold>0</threshold><rawValue>2</rawValue><smartStatus>warning</smartStatus></item></smartItems></content>`)
			}
		case "/queryDiskHealthDetailInfo":
			writeNVMSOK(w, `<content><healthStatus>normal</healthStatus><firmwareVersion>80.00A80</firmwareVersion></content>`)
		case "/doLogout":
			writeNVMSOK(w, "")
		default:
			http.NotFound(w, r)
		}
	})

	disks, err := cl.GetDisksSMART(context.Background())
	if err != nil {
		t.Fatalf("GetDisksSMART: %v", err)
	}
	if len(disks) != 4 {
		t.Fatalf("got %d disks, want 4", len(disks))
	}
	// Disk 0: 62C -> critical
	if disks[0].TemperatureC != 62 || disks[0].Health != "critical" || disks[0].PowerOnHours != 2400 {
		t.Fatalf("disk-hot unexpected: %+v", disks[0])
	}
	// Disk 1: 55C -> warning
	if disks[1].TemperatureC != 55 || disks[1].Health != "warning" {
		t.Fatalf("disk-warm unexpected: %+v", disks[1])
	}
	// Disk 2: 38C -> healthy, PowerOnHours from SMART attr 9
	if disks[2].TemperatureC != 38 || disks[2].Health != "healthy" || disks[2].PowerOnHours != 245 || disks[2].Firmware != "80.00A80" {
		t.Fatalf("disk-ok unexpected: %+v", disks[2])
	}
	// Disk 3: uncorrectable=3 -> critical
	if disks[3].UncorrectableSectors != 3 || disks[3].PendingSectors != 2 || disks[3].Health != "critical" {
		t.Fatalf("disk-badsec unexpected: %+v", disks[3])
	}
}

func TestMediaEventsAndPTZXML(t *testing.T) {
	const guidCh = "{CH-MEDIA-001}"
	var (
		mu             sync.Mutex
		calledActions  = make(map[string]int)
		lastPayloads   = make(map[string]string)
	)
	cl, _ := newMockNVMSClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		mu.Lock()
		calledActions[r.URL.Path]++
		lastPayloads[r.URL.Path] = txt
		mu.Unlock()
		switch r.URL.Path {
		case "/reqLogin":
			writeNVMSOK(w, `<content><nonce>m1</nonce><sessionId>{SID-M}</sessionId><token>tm</token></content>`)
		case "/doLogin":
			writeNVMSOK(w, `<content><securityVer>1</securityVer></content>`)
		case "/queryDevList":
			writeNVMSOK(w, `<content><item id="`+guidCh+`"><name>Lobby</name><chlIndex>1</chlIndex></item></content>`)
		case "/queryChlVideoParam":
			writeNVMSOK(w, `<content><chl id="`+guidCh+`"><bright>52</bright><contrast>55</contrast><hue>50</hue><saturation>60</saturation><sharpen><switch>true</switch><value>45</value></sharpen><denoise><switch>true</switch><value>30</value></denoise><flipSwitch>false</flipSwitch><mirrorSwitch>true</mirrorSwitch><imageRotate>0</imageRotate><WDR><switch>true</switch><value>70</value></WDR><backlightCompensation><mode>HLC</mode><HWDRLevel>40</HWDRLevel></backlightCompensation><IRCutMode>auto</IRCutMode><smartIR><switch>true</switch><level>3</level></smartIR><Whitelight><WhitelightMode>auto</WhitelightMode><WhitelightStrength>80</WhitelightStrength></Whitelight><whiteBalance><mode>manual</mode><red>48</red><blue>53</blue></whiteBalance><antiflicker>50Hz</antiflicker><fogReduction><switch>true</switch><mode>auto</mode><level>2</level></fogReduction><shutter>1/100</shutter><gain><mode>auto</mode><value>25</value></gain></chl></content>`)
		case "/editChlVideoParam", "/editIPChlORChlOSD", "/editChlWaterMark", "/editIPChlORChlLogo",
			"/editPrivacyMask", "/editMotion", "/editTripwire", "/editPerimeter",
			"/editAudioStreamConfig", "/editAudioAlarmOutCfg", "/editWhiteLightAlarmOutCfg",
			"/setAlarmOutStatus", "/editAbnormalTrigger",
			"/ptzMoveCall", "/goToPtzPreset", "/editChlPresetPosition", "/editChlPreset", "/delChlPreset",
			"/editBallIPCATCfg", "/doLogout":
			writeNVMSOK(w, "")
		case "/queryIPChlORChlOSD":
			writeNVMSOK(w, `<content><chl id="`+guidCh+`"><chlName><switch>true</switch><X>5</X><Y>10</Y><name>Lobby</name></chlName><time><switch>true</switch><X>70</X><Y>10</Y><dateFormat>dd/MM/yyyy</dateFormat><timeFormat>24</timeFormat></time></chl></content>`)
		case "/queryChlWaterMark":
			writeNVMSOK(w, `<content><chl id="`+guidCh+`"><watermark><value>LegacyWM</value><switch>true</switch></watermark></chl></content>`)
		case "/queryIPChlORChlLogo":
			writeNVMSOK(w, `<content><chl id="`+guidCh+`"><switch>true</switch><opacity>65</opacity><X>12</X><Y>34</Y></chl></content>`)
		case "/queryPrivacyMask":
			writeNVMSOK(w, `<content><chl id="`+guidCh+`"><privacyMask type="list" count="2" maxCount="4"><item id="1"><switch>true</switch><rectangle><X>10</X><Y>20</Y><width>100</width><height>80</height></rectangle><color>black</color></item><item id="2"><switch>false</switch><rectangle><X>0</X><Y>0</Y><width>0</width><height>0</height></rectangle><color>gray</color></item></privacyMask></chl></content>`)
		case "/queryMotion":
			if strings.Contains(txt, "<trigger/>") {
				writeNVMSOK(w, `<content><trigger><sysRec><item id="`+guidCh+`"/></sysRec><alarmOut><item id="ao-1"/></alarmOut><preset><item id="1"/></preset><sysSnap><item id="`+guidCh+`"/></sysSnap><buzzerSwitch>true</buzzerSwitch><popVideoSwitch>false</popVideoSwitch><emailSwitch>true</emailSwitch><sysAudio><switch>true</switch></sysAudio></trigger></content>`)
				return
			}
			writeNVMSOK(w, `<content><param><switch>true</switch><sensitivity min="1" max="8">6</sensitivity><holdTime>20</holdTime><area><item>11110000</item></area><objectFilter><person><switch>true</switch></person><car><switch>true</switch></car><motor><switch>false</switch></motor></objectFilter></param></content>`)
		case "/queryTripwire":
			writeNVMSOK(w, `<content><param><switch>true</switch><holdTime>15</holdTime><objectFilter><person><switch>true</switch></person><car><switch>false</switch></car><motor><switch>true</switch></motor></objectFilter><line><item id="1"><direction>both</direction><startPoint><X>100</X><Y>200</Y></startPoint><endPoint><X>800</X><Y>200</Y></endPoint></item></line></param></content>`)
		case "/queryPerimeter":
			writeNVMSOK(w, `<content><param><switch>true</switch><holdTime>30</holdTime><objectFilter><person><switch>true</switch></person><car><switch>true</switch></car><motor><switch>false</switch></motor></objectFilter><perimeter><item id="1"><point><item><X>10</X><Y>10</Y></item><item><X>90</X><Y>10</Y></item><item><X>90</X><Y>90</Y></item></point></item></perimeter></param></content>`)
		case "/queryAudioStreamConfig":
			writeNVMSOK(w, `<content><chl id="`+guidCh+`"><audioInSwitch>true</audioInSwitch><audioEncode>G711A</audioEncode><audioInput>MIC</audioInput><audioOutput>SPEAKER</audioOutput><loudSpeaker>true</loudSpeaker><volume><micInVolume>75</micInVolume><linInVolume>50</linInVolume><audioOutVolume>80</audioOutVolume></volume></chl></content>`)
		case "/queryAudioAlarmOutCfg":
			writeNVMSOK(w, `<content><chl id="`+guidCh+`"><switch>true</switch><audioType>siren</audioType><alarmTimes>3</alarmTimes><audioVolume>90</audioVolume></chl></content>`)
		case "/queryWhiteLightAlarmOutCfg":
			writeNVMSOK(w, `<content><chl id="`+guidCh+`"><lightSwitch>true</lightSwitch><durationTime>25</durationTime><frequency>high</frequency></chl></content>`)
		case "/getAlarmOutStatus":
			writeNVMSOK(w, `<content><item id="ao-1"><name>Siren Relay</name><status>true</status></item></content>`)
		case "/queryAbnormalTrigger":
			writeNVMSOK(w, `<content><item><abnormalType>diskFull</abnormalType><triggerAlarmOut><item id="ao-1"/></triggerAlarmOut><buzzerSwitch>true</buzzerSwitch><emailSwitch>true</emailSwitch><popVideoSwitch>false</popVideoSwitch><sysAudio><switch>true</switch></sysAudio></item><item><abnormalType>raidException</abnormalType><buzzerSwitch>true</buzzerSwitch></item></content>`)
		case "/queryChlPresetList":
			writeNVMSOK(w, `<content><presets maxCount="255"><item index="1"><name>Table 1</name><speed>5</speed></item><item index="2"><name>Door</name></item></presets></content>`)
		case "/queryBallIPCATCfg":
			writeNVMSOK(w, `<content><chl id="`+guidCh+`"><autoTrackSwitch>true</autoTrackSwitch><trackDuration>45</trackDuration><returnHomeSwitch>true</returnHomeSwitch><returnHomeTime>15</returnHomeTime><sensitivity>7</sensitivity></chl></content>`)
		default:
			http.NotFound(w, r)
		}
	})

	ctx := context.Background()

	// Picture/ISP
	vp, err := cl.GetChlVideoParam(ctx, 0)
	if err != nil || vp.Bright != 52 || !vp.WDRSwitch || vp.BLCMode != "HLC" || !vp.SmartIRSwitch || vp.WhiteLightStrength != 80 || vp.Shutter != "1/100" {
		t.Fatalf("GetChlVideoParam=%+v err=%v", vp, err)
	}
	if err := cl.SetChlVideoParam(ctx, 0, *vp); err != nil {
		t.Fatalf("SetChlVideoParam: %v", err)
	}

	// OSD + Watermark + Logo
	osd, err := cl.GetChlOSD(ctx, 0)
	if err != nil || osd.Name != "Lobby" || osd.DateFormat != "dd/MM/yyyy" {
		t.Fatalf("GetChlOSD=%+v err=%v", osd, err)
	}
	if err := cl.SetChlOSD(ctx, 0, *osd); err != nil {
		t.Fatalf("SetChlOSD: %v", err)
	}
	wm, err := cl.GetChlWaterMark(ctx, 0)
	if err != nil || !wm.Switch || wm.Text != "LegacyWM" {
		t.Fatalf("GetChlWaterMark=%+v err=%v", wm, err)
	}
	if err := cl.SetChlWaterMark(ctx, 0, *wm); err != nil {
		t.Fatalf("SetChlWaterMark: %v", err)
	}
	logo, err := cl.GetChlLogo(ctx, 0)
	if err != nil || !logo.Switch || logo.Opacity != 65 {
		t.Fatalf("GetChlLogo=%+v err=%v", logo, err)
	}
	if err := cl.SetChlLogo(ctx, 0, *logo); err != nil {
		t.Fatalf("SetChlLogo: %v", err)
	}

	// Privacy Mask
	pm, err := cl.GetPrivacyMask(ctx, 0)
	if err != nil || pm.MaxCount != 4 || len(pm.Zones) != 2 || pm.Zones[0].Width != 100 {
		t.Fatalf("GetPrivacyMask=%+v err=%v", pm, err)
	}
	if err := cl.SetPrivacyMask(ctx, 0, *pm); err != nil {
		t.Fatalf("SetPrivacyMask: %v", err)
	}

	// Motion + SMD ObjectFilter + Tripwire + Perimeter
	mot, err := cl.GetMotionXML(ctx, 0)
	if err != nil || !mot.Switch || mot.Sensitivity != 6 || !mot.ObjectFilter.Supported || !mot.ObjectFilter.PersonSwitch || !mot.ObjectFilter.CarSwitch || !mot.Trigger.EmailSwitch || len(mot.Trigger.SysRec) != 1 {
		t.Fatalf("GetMotionXML=%+v err=%v", mot, err)
	}
	if err := cl.SetMotionXML(ctx, 0, *mot, true); err != nil {
		t.Fatalf("SetMotionXML: %v", err)
	}
	tw, err := cl.GetTripwire(ctx, 0)
	if err != nil || !tw.Switch || !tw.ObjectFilter.MotorSwitch || len(tw.Lines) != 1 {
		t.Fatalf("GetTripwire=%+v err=%v", tw, err)
	}
	if err := cl.SetTripwire(ctx, 0, *tw); err != nil {
		t.Fatalf("SetTripwire: %v", err)
	}
	per, err := cl.GetPerimeter(ctx, 0)
	if err != nil || !per.Switch || len(per.Zones) != 1 || len(per.Zones[0].Points) != 3 {
		t.Fatalf("GetPerimeter=%+v err=%v", per, err)
	}
	if err := cl.SetPerimeter(ctx, 0, *per); err != nil {
		t.Fatalf("SetPerimeter: %v", err)
	}

	// Audio & Active Deterrence & AlarmOut
	aud, err := cl.GetAudioStreamConfig(ctx, 0)
	if err != nil || aud.AudioEncode != "G711A" || aud.MicInVolume != 75 || aud.AudioOutVolume != 80 {
		t.Fatalf("GetAudioStreamConfig=%+v err=%v", aud, err)
	}
	if err := cl.SetAudioStreamConfig(ctx, 0, *aud); err != nil {
		t.Fatalf("SetAudioStreamConfig: %v", err)
	}
	aao, err := cl.GetAudioAlarmOut(ctx, 0)
	if err != nil || !aao.Switch || aao.AudioVolume != 90 {
		t.Fatalf("GetAudioAlarmOut=%+v err=%v", aao, err)
	}
	if err := cl.SetAudioAlarmOut(ctx, 0, *aao); err != nil {
		t.Fatalf("SetAudioAlarmOut: %v", err)
	}
	wlo, err := cl.GetWhiteLightAlarmOut(ctx, 0)
	if err != nil || !wlo.LightSwitch || wlo.DurationTime != 25 {
		t.Fatalf("GetWhiteLightAlarmOut=%+v err=%v", wlo, err)
	}
	if err := cl.SetWhiteLightAlarmOut(ctx, 0, *wlo); err != nil {
		t.Fatalf("SetWhiteLightAlarmOut: %v", err)
	}
	aos, err := cl.GetAlarmOutStatus(ctx)
	if err != nil || len(aos) != 1 || !aos[0].Status {
		t.Fatalf("GetAlarmOutStatus=%+v err=%v", aos, err)
	}
	if err := cl.SetAlarmOutStatus(ctx, "ao-1", false); err != nil {
		t.Fatalf("SetAlarmOutStatus: %v", err)
	}

	// Exceptions
	abn, err := cl.GetAbnormalTrigger(ctx)
	if err != nil || len(abn) != 2 || abn[0].AbnormalType != "diskFull" || abn[1].AbnormalType != "raidException" {
		t.Fatalf("GetAbnormalTrigger=%+v err=%v", abn, err)
	}
	if err := cl.SetAbnormalTrigger(ctx, abn); err != nil {
		t.Fatalf("SetAbnormalTrigger: %v", err)
	}

	// PTZ, Presets, SmartTrack
	if err := cl.PTZMoveXML(ctx, 0, "LeftUp", 6); err != nil {
		t.Fatalf("PTZMoveXML: %v", err)
	}
	if err := cl.PTZMoveXML(ctx, 0, "InvalidDir", 4); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("PTZMoveXML invalid action expected ErrInvalidParam, got %v", err)
	}
	if err := cl.GotoPTZPresetXML(ctx, 0, 2); err != nil {
		t.Fatalf("GotoPTZPresetXML: %v", err)
	}
	presets, maxP, err := cl.GetPTZPresetsXML(ctx, 0)
	if err != nil || maxP != 255 || len(presets) != 2 || presets[0].Name != "Table 1" {
		t.Fatalf("GetPTZPresetsXML presets=%+v max=%d err=%v", presets, maxP, err)
	}
	if err := cl.SetPTZPresetXML(ctx, 0, 3, "Corner"); err != nil {
		t.Fatalf("SetPTZPresetXML: %v", err)
	}
	if err := cl.DeletePTZPresetXML(ctx, 0, 3); err != nil {
		t.Fatalf("DeletePTZPresetXML: %v", err)
	}
	at, err := cl.GetBallIPCATCfg(ctx, 0)
	if err != nil || !at.AutoTrackSwitch || at.TrackDuration != 45 {
		t.Fatalf("GetBallIPCATCfg=%+v err=%v", at, err)
	}
	if err := cl.SetBallIPCATCfg(ctx, 0, *at); err != nil {
		t.Fatalf("SetBallIPCATCfg: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if calledActions["/editMotion"] != 2 {
		t.Fatalf("expected 2 /editMotion calls (param+trigger), got %d", calledActions["/editMotion"])
	}
	if !strings.Contains(lastPayloads["/ptzMoveCall"], "<actionType>LeftUp</actionType>") {
		t.Fatalf("unexpected ptzMoveCall payload: %s", lastPayloads["/ptzMoveCall"])
	}
}

func TestSystemNetworkNVRUsersLogsAndSafeRestore(t *testing.T) {
	const (
		guidCh1  = "{DEV-GUID-01}"
		schedID  = "{SCHED-24X7}"
		groupID  = "{GRP-ADMIN}"
		userID1  = "{USR-01}"
		nonceVal = "SYS-NONCE-77"
	)
	var (
		mu                  sync.Mutex
		calledSecCode       atomic.Bool
		addDevPayload       string
		createUserPayload   string
		editPassPayload     string
		restorePayload      string
	)
	cl, _ := newMockNVMSClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		txt := string(body)
		switch r.URL.Path {
		case "/reqLogin":
			writeNVMSOK(w, `<content><nonce>`+nonceVal+`</nonce><sessionId>{SID-SYS}</sessionId><token>tsys</token></content>`)
		case "/doLogin":
			_, md5Hex := ComputePasswordDigest(xmlTestFixtureCred, nonceVal)
			encSK := EncryptECBZeroPad(xmlTestFixtureAESKey16, []byte(md5Hex))
			writeNVMSOK(w, `<content><sessionKey>`+encSK+`</sessionKey><securityVer>1</securityVer></content>`)
		case "/querySecurityCode":
			calledSecCode.Store(true)
			writeNVMSOK(w, `<content><securityCode>`+xmlTestFixtureSecCode+`</securityCode></content>`)
		case "/queryNetCfgV2":
			writeNVMSOK(w, `<content><defaultNic>eth0</defaultNic><curWorkMode>multiAddr</curWorkMode><nicConfigs><item id="eth0"><ip>192.168.1.253</ip><mask>255.255.255.0</mask><gateway>192.168.1.1</gateway><dhcpSwitch>false</dhcpSwitch><mtu>1500</mtu><dns1>8.8.8.8</dns1><dns2>1.1.1.1</dns2><ipv4DnsDhcpSwitch>false</ipv4DnsDhcpSwitch><mac>58:5B:69:1D:F0:20</mac></item></nicConfigs></content>`)
		case "/queryNetStatus":
			writeNVMSOK(w, `<content><item id="eth0"><linkState>connected</linkState><speed>1000Mbps</speed><ip>192.168.1.253</ip><rxRate>12000</rxRate><txRate>4500</txRate></item></content>`)
		case "/queryNetPortCfg":
			writeNVMSOK(w, `<content><httpPort>80</httpPort><httpsPort>443</httpsPort><netPort>6036</netPort><posPort>9000</posPort><virtualHostEnabled>true</virtualHostEnabled></content>`)
		case "/queryRTSPServer":
			writeNVMSOK(w, `<content><rtspServerSwitch>true</rtspServerSwitch><rtspAuthType>digest</rtspAuthType><rtspPort>554</rtspPort><anonymousAccess>false</anonymousAccess></content>`)
		case "/queryApiServer":
			writeNVMSOK(w, `<content><apiserverSwitch>true</apiserverSwitch><authenticationType>digest</authenticationType></content>`)
		case "/queryUPnPCfg":
			writeNVMSOK(w, `<content><switch>true</switch><mappingType>auto</mappingType><ports><item><portType>HTTP</portType><externalPort>8080</externalPort><internalPort>80</internalPort><status>valid</status></item></ports></content>`)
		case "/queryP2PCfg":
			writeNVMSOK(w, `<content><switch index="1">true</switch><natServerState>online</natServerState><natServerType>NAT2_0</natServerType><sn>NF020086R54E</sn><qrCodeContent>tvt://NF020086R54E</qrCodeContent></content>`)
		case "/querySecurityAccess":
			writeNVMSOK(w, `<content><switch>true</switch><allowAnonymous>false</allowAnonymous><authMode>token</authMode><securityCode>`+xmlTestFixtureSecCode+`</securityCode></content>`)
		case "/queryOnvifCfg":
			writeNVMSOK(w, `<content><switch>true</switch><authType>digest</authType><version>19.6</version><discoverySwitch>true</discoverySwitch></content>`)
		case "/queryPasswordSecurity":
			writeNVMSOK(w, `<content><pwdSecLevel>strong</pwdSecLevel><expiration>90</expiration><lockEnable>true</lockEnable><lockTimes>5</lockTimes><lockDuration>30</lockDuration></content>`)
		case "/queryBlackAndWhiteList":
			writeNVMSOK(w, `<content><switch>true</switch><filterType>allow</filterType><filterList><item><ip>192.168.1.0/24</ip></item></filterList></content>`)
		case "/queryArpCfg":
			writeNVMSOK(w, `<content><switch>true</switch><autoBind>true</autoBind><gatewayIp>192.168.1.1</gatewayIp><gatewayMac>AA:BB:CC:DD:EE:FF</gatewayMac></content>`)
		case "/queryTimeCfg":
			writeNVMSOK(w, `<content><timezoneInfo><timeZone>GMT+10:00</timeZone><daylightSwitch>true</daylightSwitch></timezoneInfo><synchronizeInfo><type>NTP</type><ntpServer>time.windows.com</ntpServer><currentTime>2026-12-07 13:00:00</currentTime></synchronizeInfo><formatInfo><date>dd/MM/yyyy</date><time>24</time></formatInfo></content>`)
		case "/queryAutoMaintenance":
			writeNVMSOK(w, `<content><autoMaintenanceCfg><switch>true</switch><interval>7</interval><time>03:30</time></autoMaintenanceCfg></content>`)
		case "/querySystemCaps":
			writeNVMSOK(w, `<content><chlMaxCount>16</chlMaxCount><ipChlMaxCount>16</ipChlMaxCount><poeChlMaxCount>16</poeChlMaxCount><supportRaid>false</supportRaid><supportFaceMatch>true</supportFaceMatch><supportPlateMatch>true</supportPlateMatch><supportAlarmAudioConfig>true</supportAlarmAudioConfig><supportModifyPoeMode>true</supportModifyPoeMode></content>`)
		case "/queryBasicCfg":
			writeNVMSOK(w, `<content><name>Celestial-NVR</name><productModel>NVR-0816B2-16P</productModel><softwareVersion>1.4.8</softwareVersion><hardwareVersion>200006-V0</hardwareVersion><kenerlVersion>4.9.84</kenerlVersion><mcuVersion>2.1</mcuVersion><sn>NF020086R54E</sn><apiVersion>1.0</apiVersion><onvifVersion>19.6</onvifVersion></content>`)
		case "/queryRecordScheduleList":
			writeNVMSOK(w, `<content><item id="`+guidCh1+`"><chlIndex>1</chlIndex><scheduleRec id="`+schedID+`"/><motionRec id="`+schedID+`"/></item></content>`)
		case "/queryScheduleList":
			writeNVMSOK(w, `<content><item id="`+schedID+`"><name>24x7</name></item></content>`)
		case "/querySchedule":
			writeNVMSOK(w, `<content><schedule id="`+schedID+`"><name>24x7</name><weekly><day name="Monday"><item start="00:00" end="23:59">00:00-23:59</item></day></weekly></schedule></content>`)
		case "/queryRecordDistributeInfo":
			writeNVMSOK(w, `<content><loopRecSwitch>true</loopRecSwitch><doubleStreamRecSwitch>false</doubleStreamRecSwitch><maxBitrate>160000</maxBitrate><usedBitrate>64000</usedBitrate><remainBitrate>96000</remainBitrate></content>`)
		case "/queryRecStatus":
			writeNVMSOK(w, `<content><item id="`+guidCh1+`"><chlIndex>1</chlIndex><recStatus>on</recStatus><resolution>2880x1620</resolution><frameRate>30</frameRate><quality>4096</quality><bitType>VBR</bitType><recTypes><item>schedule</item></recTypes></item></content>`)
		case "/queryChlStatus":
			writeNVMSOK(w, `<content><item id="`+guidCh1+`"><chlIndex>1</chlIndex><name>Table 1</name><online>true</online><motionStatus>false</motionStatus><intelligentStatus>true</intelligentStatus><recStatus>on</recStatus></item></content>`)
		case "/queryPoePower":
			writeNVMSOK(w, `<content><totalPower>120.5</totalPower><remainPower>74.2</remainPower><poePort><item index="1"><switch>true</switch><power>4.6</power><status>on</status></item></poePort></content>`)
		case "/queryOnlineChlList":
			writeNVMSOK(w, `<content><item id="`+guidCh1+`"><chlIndex>1</chlIndex><name>Table 1</name></item></content>`)
		case "/queryLanFreeDeviceList":
			writeNVMSOK(w, `<content><item><ip>192.168.1.55</ip><port>80</port><httpPort>80</httpPort><rtspPort>554</rtspPort><protocolType>ONVIF</protocolType><manufacturer>TVT</manufacturer><productModel>TD-9441S4</productModel><mac>11:22:33:44:55:66</mac><sn>IPC-SN-55</sn><activated>true</activated></item></content>`)
		case "/createDevList":
			mu.Lock()
			addDevPayload = txt
			mu.Unlock()
			writeNVMSOK(w, "")
		case "/queryLog":
			writeNVMSOK(w, `<content total="1"><item><logType>LOG_OPERATE</logType><time>2026-12-07 06:00:00</time><userName>admin</userName><clientType>WEB</clientType><content>Login Success</content><chl>1</chl><ip>192.168.1.10</ip></item></content>`)
		case "/queryUserList":
			writeNVMSOK(w, `<content><item id="`+userID1+`"><userName>admin</userName><password>SHOULD_NEVER_BE_READ</password><authGroupId>`+groupID+`</authGroupId><email>ops@example.com</email><userType>admin</userType></item></content>`)
		case "/queryAuthGroupList":
			writeNVMSOK(w, `<content><item id="`+groupID+`"><name>Administrator</name><authorities><item>ALL</item></authorities></item></content>`)
		case "/createUser":
			mu.Lock()
			createUserPayload = txt
			mu.Unlock()
			writeNVMSOK(w, "")
		case "/queryOnlineUserInfo":
			writeNVMSOK(w, `<content><item id="1"><userName>admin</userName><loginType>WEB</loginType><ip>192.168.1.10</ip><time>2026-12-07 06:10:00</time><previewChlCount>4</previewChlCount><playbackChlCount>1</playbackChlCount></item></content>`)
		case "/editUserPassword":
			mu.Lock()
			editPassPayload = txt
			mu.Unlock()
			writeNVMSOK(w, "")
		case "/restoreDefaults":
			mu.Lock()
			restorePayload = txt
			mu.Unlock()
			writeNVMSOK(w, "")
		case "/editNetCfgV2", "/editNetPortCfg", "/editRTSPServer", "/editApiServer",
			"/editUPnPCfg", "/editP2PCfg", "/editSecurityAccess", "/editOnvifCfg",
			"/editPasswordSecurity", "/editBlackAndWhiteList", "/editArpCfg",
			"/editTimeCfg", "/editAutoMaintenance", "/editRecordScheduleList",
			"/editSchedule", "/editRecordDistributeInfo", "/editDev", "/delDevList",
			"/delUser", "/doLogout":
			writeNVMSOK(w, "")
		default:
			http.NotFound(w, r)
		}
	})

	ctx := context.Background()

	// Network & Ports & Security
	netCfg, err := cl.GetNetCfgV2(ctx)
	if err != nil || netCfg.DefaultNIC != "eth0" || len(netCfg.NICs) != 1 || netCfg.NICs[0].IP != "192.168.1.253" {
		t.Fatalf("GetNetCfgV2=%+v err=%v", netCfg, err)
	}
	if err := cl.SetNetCfgV2(ctx, *netCfg); err != nil {
		t.Fatalf("SetNetCfgV2: %v", err)
	}
	badNet := *netCfg
	badNet.NICs = []NICConfigXML{{ID: "eth0", IP: "999.1.2.3", DHCPSwitch: false}}
	if err := cl.SetNetCfgV2(ctx, badNet); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("SetNetCfgV2 bad IP want ErrInvalidParam, got %v", err)
	}

	ns, err := cl.GetNetStatus(ctx)
	if err != nil || len(ns) != 1 || ns[0].RxKbps != 12000 {
		t.Fatalf("GetNetStatus=%+v err=%v", ns, err)
	}
	ports, err := cl.GetNetPortCfg(ctx)
	if err != nil || ports.NetPort != 6036 || !ports.VirtualHostEnabled {
		t.Fatalf("GetNetPortCfg=%+v err=%v", ports, err)
	}
	if err := cl.SetNetPortCfg(ctx, *ports); err != nil {
		t.Fatalf("SetNetPortCfg: %v", err)
	}
	rtspCfg, err := cl.GetRTSPServer(ctx)
	if err != nil || rtspCfg.Port != 554 || rtspCfg.AuthType != "digest" {
		t.Fatalf("GetRTSPServer=%+v err=%v", rtspCfg, err)
	}
	if err := cl.SetRTSPServer(ctx, *rtspCfg); err != nil {
		t.Fatalf("SetRTSPServer: %v", err)
	}
	apiCfg, err := cl.GetApiServer(ctx)
	if err != nil || !apiCfg.Switch {
		t.Fatalf("GetApiServer=%+v err=%v", apiCfg, err)
	}
	if err := cl.SetApiServer(ctx, *apiCfg); err != nil {
		t.Fatalf("SetApiServer: %v", err)
	}
	upnp, err := cl.GetUPnPCfg(ctx)
	if err != nil || !upnp.Switch || len(upnp.Ports) != 1 || upnp.Ports[0].ExternalPort != 8080 {
		t.Fatalf("GetUPnPCfg=%+v err=%v", upnp, err)
	}
	if err := cl.SetUPnPCfg(ctx, *upnp); err != nil {
		t.Fatalf("SetUPnPCfg: %v", err)
	}
	p2p, err := cl.GetP2PCfg(ctx)
	if err != nil || !p2p.Switch || p2p.NATServerType != "NAT2_0" || p2p.SerialNumber != "NF020086R54E" {
		t.Fatalf("GetP2PCfg=%+v err=%v", p2p, err)
	}
	if calledSecCode.Load() {
		t.Fatalf("querySecurityCode must NEVER be called!")
	}
	if err := cl.SetP2PCfg(ctx, *p2p); err != nil {
		t.Fatalf("SetP2PCfg: %v", err)
	}

	// SecurityAccess MUST NOT leak raw security code in JSON
	sa, err := cl.GetSecurityAccess(ctx)
	if err != nil || !sa.Switch || !sa.HasSecurityCode {
		t.Fatalf("GetSecurityAccess=%+v err=%v", sa, err)
	}
	saJSON, _ := json.Marshal(sa)
	if strings.Contains(string(saJSON), xmlTestFixtureSecCode) {
		t.Fatalf("GetSecurityAccess leaked security code in JSON: %s", saJSON)
	}
	if err := cl.SetSecurityAccess(ctx, *sa); err != nil {
		t.Fatalf("SetSecurityAccess: %v", err)
	}

	onvifCfg, err := cl.GetOnvifCfg(ctx)
	if err != nil || !onvifCfg.Switch || onvifCfg.Version != "19.6" {
		t.Fatalf("GetOnvifCfg=%+v err=%v", onvifCfg, err)
	}
	if err := cl.SetOnvifCfg(ctx, *onvifCfg); err != nil {
		t.Fatalf("SetOnvifCfg: %v", err)
	}
	pwdSec, err := cl.GetPasswordSecurity(ctx)
	if err != nil || pwdSec.PwdSecLevel != "strong" || pwdSec.LockTimes != 5 {
		t.Fatalf("GetPasswordSecurity=%+v err=%v", pwdSec, err)
	}
	if err := cl.SetPasswordSecurity(ctx, *pwdSec); err != nil {
		t.Fatalf("SetPasswordSecurity: %v", err)
	}
	bwl, err := cl.GetBlackAndWhiteList(ctx)
	if err != nil || !bwl.Switch || bwl.FilterType != "allow" || len(bwl.FilterList) != 1 {
		t.Fatalf("GetBlackAndWhiteList=%+v err=%v", bwl, err)
	}
	if err := cl.SetBlackAndWhiteList(ctx, *bwl); err != nil {
		t.Fatalf("SetBlackAndWhiteList: %v", err)
	}
	arp, err := cl.GetArpCfg(ctx)
	if err != nil || !arp.Switch || arp.GatewayIP != "192.168.1.1" {
		t.Fatalf("GetArpCfg=%+v err=%v", arp, err)
	}
	if err := cl.SetArpCfg(ctx, *arp); err != nil {
		t.Fatalf("SetArpCfg: %v", err)
	}

	// Time, AutoMaintain, SystemCaps, BasicCfg
	tc, err := cl.GetTimeCfgXML(ctx)
	if err != nil || !tc.DaylightSwitch || tc.NTPServer != "time.windows.com" {
		t.Fatalf("GetTimeCfgXML=%+v err=%v", tc, err)
	}
	if err := cl.SetTimeCfgXML(ctx, *tc); err != nil {
		t.Fatalf("SetTimeCfgXML: %v", err)
	}
	am, err := cl.GetAutoMaintenance(ctx)
	if err != nil || !am.Switch || am.Interval != 7 || am.Time != "03:30" {
		t.Fatalf("GetAutoMaintenance=%+v err=%v", am, err)
	}
	if err := cl.SetAutoMaintenance(ctx, *am); err != nil {
		t.Fatalf("SetAutoMaintenance: %v", err)
	}
	caps, err := cl.GetSystemCaps(ctx)
	if err != nil || caps.ChlMaxCount != 16 || caps.PoeChlMaxCount != 16 || !caps.SupportFaceMatch {
		t.Fatalf("GetSystemCaps=%+v err=%v", caps, err)
	}
	bc, err := cl.GetBasicCfg(ctx)
	if err != nil || bc.KernelVersion != "4.9.84" || bc.SerialNumber != "NF020086R54E" {
		t.Fatalf("GetBasicCfg=%+v err=%v", bc, err)
	}

	// Record Schedule, Distribute & RecStatus
	rs, err := cl.GetRecordScheduleXML(ctx)
	if err != nil || len(rs.Channels) != 1 || rs.Channels[0].ScheduleRecID != schedID || len(rs.Templates) != 1 || len(rs.Templates[0].Days) != 1 {
		t.Fatalf("GetRecordScheduleXML=%+v err=%v", rs, err)
	}
	if err := cl.SetRecordScheduleXML(ctx, rs.Channels, rs.Templates); err != nil {
		t.Fatalf("SetRecordScheduleXML: %v", err)
	}
	rd, err := cl.GetRecordDistributeInfo(ctx)
	if err != nil || !rd.LoopRecSwitch || rd.MaxBitrateKbps != 160000 {
		t.Fatalf("GetRecordDistributeInfo=%+v err=%v", rd, err)
	}
	if err := cl.SetRecordDistributeInfo(ctx, *rd); err != nil {
		t.Fatalf("SetRecordDistributeInfo: %v", err)
	}
	recSt, err := cl.GetRecStatus(ctx)
	if err != nil || len(recSt) != 1 || recSt[0].RecStatus != "on" || recSt[0].FrameRate != 30 {
		t.Fatalf("GetRecStatus=%+v err=%v", recSt, err)
	}

	// NVR Channels, PoE, Discovery, Add/Edit/Delete (with AES-ECB encrypted IPC cred!)
	cs, err := cl.GetChlStatus(ctx)
	if err != nil || len(cs) != 1 || !cs[0].Online || !cs[0].IntelligentStatus {
		t.Fatalf("GetChlStatus=%+v err=%v", cs, err)
	}
	poe, err := cl.GetPoePower(ctx)
	if err != nil || poe.TotalPowerW != 120.5 || len(poe.Ports) != 1 || poe.Ports[0].PowerW != 4.6 {
		t.Fatalf("GetPoePower=%+v err=%v", poe, err)
	}
	onl, err := cl.GetOnlineChlList(ctx)
	if err != nil || len(onl) != 1 || onl[0].ChannelID != guidCh1 {
		t.Fatalf("GetOnlineChlList=%+v err=%v", onl, err)
	}
	disc, err := cl.DiscoverLanFreeDevices(ctx)
	if err != nil || len(disc) != 1 || disc[0].IP != "192.168.1.55" {
		t.Fatalf("DiscoverLanFreeDevices=%+v err=%v", disc, err)
	}
	enTrue := true
	if err := cl.AddDevList(ctx, []DevManageItem{{
		Channel:  5,
		Name:     "New Cam",
		IP:       "192.168.1.55",
		Port:     80,
		Protocol: "ONVIF",
		Username: "admin",
		Password: xmlTestFixtureIPCCred,
		Enable:   &enTrue,
	}}); err != nil {
		t.Fatalf("AddDevList: %v", err)
	}
	wantEncIPC := EncryptECBZeroPad(xmlTestFixtureIPCCred, []byte(xmlTestFixtureAESKey16))
	mu.Lock()
	gotAddDev := addDevPayload
	mu.Unlock()
	if strings.Contains(gotAddDev, xmlTestFixtureIPCCred) || !strings.Contains(gotAddDev, wantEncIPC) || !strings.Contains(gotAddDev, `securityVer="1"`) {
		t.Fatalf("AddDevList must AES-ECB encrypt IPC secret with securityVer=1: %s", gotAddDev)
	}
	if err := cl.EditDev(ctx, DevManageItem{ID: guidCh1, Name: "Renamed", Password: xmlTestFixtureIPCCred}); err != nil {
		t.Fatalf("EditDev: %v", err)
	}
	if err := cl.DeleteDevList(ctx, []string{guidCh1}); err != nil {
		t.Fatalf("DeleteDevList: %v", err)
	}

	// Logs, Users (zero password hashes!), Sessions, Password Change
	logs, total, err := cl.QueryLogsXML(ctx, time.Now().Add(-time.Hour), time.Now(), "LOG_ALL", 1, 50)
	if err != nil || total != 1 || len(logs) != 1 || logs[0].UserName != "admin" {
		t.Fatalf("QueryLogsXML logs=%+v total=%d err=%v", logs, total, err)
	}
	users, groups, err := cl.GetUserListXML(ctx)
	if err != nil || len(users) != 1 || len(groups) != 1 || users[0].AuthGroupName != "Administrator" || !users[0].IsAdmin {
		t.Fatalf("GetUserListXML users=%+v groups=%+v err=%v", users, groups, err)
	}
	usersJSON, _ := json.Marshal(users)
	if strings.Contains(string(usersJSON), "SHOULD_NEVER_BE_READ") || strings.Contains(strings.ToLower(string(usersJSON)), "password") {
		t.Fatalf("GetUserListXML leaked password field/hash in JSON: %s", usersJSON)
	}
	if err := cl.CreateUserXML(ctx, CreateUserReqXML{
		UserName:    "operator1",
		Password:    xmlTestFixtureNewCred,
		AuthGroupID: groupID,
	}); err != nil {
		t.Fatalf("CreateUserXML: %v", err)
	}
	wantAuthSha, _ := ComputePasswordDigest(xmlTestFixtureCred, nonceVal)
	mu.Lock()
	gotCreateUser := createUserPayload
	mu.Unlock()
	if !strings.Contains(gotCreateUser, wantAuthSha) || strings.Contains(gotCreateUser, xmlTestFixtureNewCred) || !strings.Contains(gotCreateUser, PasswordMD5Base64(xmlTestFixtureNewCred)) {
		t.Fatalf("CreateUserXML missing AuthBlockXML or MD5Base64 hash: %s", gotCreateUser)
	}
	if err := cl.DeleteUserXML(ctx, userID1); err != nil {
		t.Fatalf("DeleteUserXML: %v", err)
	}
	sessions, err := cl.GetOnlineUsersXML(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].PreviewChlCount != 4 {
		t.Fatalf("GetOnlineUsersXML=%+v err=%v", sessions, err)
	}
	if err := cl.EditUserPasswordXML(ctx, xmlTestFixtureUser, xmlTestFixtureCred, xmlTestFixtureNewCred); err != nil {
		t.Fatalf("EditUserPasswordXML: %v", err)
	}
	mu.Lock()
	gotEditPass := editPassPayload
	mu.Unlock()
	if strings.Contains(gotEditPass, xmlTestFixtureCred) || strings.Contains(gotEditPass, xmlTestFixtureNewCred) ||
		!strings.Contains(gotEditPass, PasswordMD5Base64(xmlTestFixtureCred)) || !strings.Contains(gotEditPass, PasswordMD5Base64(xmlTestFixtureNewCred)) {
		t.Fatalf("EditUserPasswordXML must send PasswordMD5Base64 only: %s", gotEditPass)
	}

	// Safe Restore (must preserve network + carry AuthBlockXML with updated cred!)
	if err := cl.RestoreDefaultsExceptNetworkXML(ctx); err != nil {
		t.Fatalf("RestoreDefaultsExceptNetworkXML: %v", err)
	}
	wantUpdatedSha, _ := ComputePasswordDigest(xmlTestFixtureNewCred, nonceVal)
	mu.Lock()
	gotRestore := restorePayload
	mu.Unlock()
	if !strings.Contains(gotRestore, "<exceptNetworkConfigSwitch>true</exceptNetworkConfigSwitch>") || !strings.Contains(gotRestore, wantUpdatedSha) {
		t.Fatalf("RestoreDefaultsExceptNetworkXML missing exceptNetworkConfigSwitch or AuthBlockXML: %s", gotRestore)
	}
}

func TestExportConfigBackupXMLWebSocket(t *testing.T) {
	part1 := []byte("TVT-CONFIG-PART-ONE-BINARY-DATA\x00\x01\x02")
	part2 := []byte("TVT-CONFIG-PART-TWO-END-BLOCK\xff\xfe")
	fullPayload := append(append([]byte(nil), part1...), part2...)
	wantSum := sha256.Sum256(fullPayload)
	wantSHA := hex.EncodeToString(wantSum[:])

	var (
		gotStartFileID atomic.Value
		gotConfirmSeq  atomic.Int64
	)

	cl, _ := newMockNVMSClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			writeNVMSOK(w, `<content><nonce>ws-n1</nonce><sessionId>{`+xmlTestFixtureSessionID+`}</sessionId><token>tws</token></content>`)
		case "/doLogin":
			writeNVMSOK(w, `<content><securityVer>1</securityVer></content>`)
		case "/exportConfig":
			writeNVMSOK(w, `<content><fileId>config_file</fileId><fileName>nvr_backup_2026.cfg</fileName></content>`)
		case "/requestWebsocketConnection":
			if r.URL.Query().Get("sessionID") != xmlTestFixtureSessionID {
				http.Error(w, "bad sessionID", http.StatusUnauthorized)
				return
			}
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "ok")

			ctx := r.Context()
			_, rawStart, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var startReq struct {
				URL  string `json:"url"`
				Data struct {
					FileID string `json:"file_id"`
				} `json:"data"`
			}
			_ = json.Unmarshal(rawStart, &startReq)
			if startReq.URL == "/device/file/download/start" {
				gotStartFileID.Store(startReq.Data.FileID)
			}

			// Frame 1: TVT "1111" magic 16-byte binary header + JSON header + part1
			hdr1 := []byte(`{"url":"/device/file/download/data","seq":1}`)
			var f1 bytes.Buffer
			f1.WriteString("1111")
			_ = binary.Write(&f1, binary.LittleEndian, uint32(1))
			_ = binary.Write(&f1, binary.LittleEndian, uint32(len(hdr1)))
			_ = binary.Write(&f1, binary.LittleEndian, uint32(len(part1)))
			f1.Write(hdr1)
			f1.Write(part1)
			if err := conn.Write(ctx, websocket.MessageBinary, f1.Bytes()); err != nil {
				return
			}

			// Read confirm frame for seq=1
			_, rawAck, err := conn.Read(ctx)
			if err == nil {
				var ack struct {
					Data struct {
						Seq int64 `json:"seq"`
					} `json:"data"`
				}
				if json.Unmarshal(rawAck, &ack) == nil {
					gotConfirmSeq.Store(ack.Data.Seq)
				}
			}

			// Frame 2: 4-byte LE length-prefixed JSON header + part2
			hdr2 := []byte(`{"url":"/device/file/download/data","seq":2,"end":true}`)
			var f2 bytes.Buffer
			_ = binary.Write(&f2, binary.LittleEndian, uint32(len(hdr2)))
			f2.Write(hdr2)
			f2.Write(part2)
			_ = conn.Write(ctx, websocket.MessageBinary, f2.Bytes())
		case "/doLogout":
			writeNVMSOK(w, "")
		default:
			http.NotFound(w, r)
		}
	})

	res, err := cl.ExportConfigBackupXML(context.Background())
	if err != nil {
		t.Fatalf("ExportConfigBackupXML: %v", err)
	}
	if gotStartFileID.Load() != "config_file" {
		t.Fatalf("WS start file_id = %v, want config_file", gotStartFileID.Load())
	}
	if gotConfirmSeq.Load() != 1 {
		t.Fatalf("WS confirm seq = %d, want 1", gotConfirmSeq.Load())
	}
	if res.FileName != "nvr_backup_2026.cfg" || res.SizeBytes != len(fullPayload) || res.SHA256 != wantSHA {
		t.Fatalf("unexpected backup metadata: %+v (want size=%d sha=%s)", res, len(fullPayload), wantSHA)
	}
	if !bytes.Equal(res.OpaquePayload, fullPayload) {
		t.Fatalf("OpaquePayload mismatch: got %q, want %q", res.OpaquePayload, fullPayload)
	}
	// Security invariant: raw backup bytes MUST NEVER serialize into JSON!
	js, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal backup result: %v", err)
	}
	if strings.Contains(string(js), "TVT-CONFIG-PART-ONE") || strings.Contains(strings.ToLower(string(js)), "opaquepayload") {
		t.Fatalf("ConfigBackupResult leaked raw backup bytes in JSON: %s", js)
	}
}

func TestConcurrentXMLAccessRaceFree(t *testing.T) {
	cl, _ := newMockNVMSClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			writeNVMSOK(w, `<content><nonce>rc1</nonce><sessionId>{SID-RC}</sessionId><token>trc</token></content>`)
		case "/doLogin":
			writeNVMSOK(w, `<content><securityVer>1</securityVer></content>`)
		case "/queryDevList":
			writeNVMSOK(w, `<content><item id="{GUID-R1}"><chlIndex>1</chlIndex><name>Cam1</name></item></content>`)
		case "/queryBasicCfg":
			writeNVMSOK(w, `<content><name>NVR</name><productModel>NVR-0816B2-16P</productModel><sn>SN-RACE</sn></content>`)
		case "/doLogout":
			writeNVMSOK(w, "")
		default:
			http.NotFound(w, r)
		}
	})

	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if id := cl.ChannelID(ctx, 0); id != "{GUID-R1}" {
				t.Errorf("ChannelID(0)=%q, want {GUID-R1}", id)
			}
			if bc, err := cl.GetBasicCfg(ctx); err != nil || bc.SerialNumber != "SN-RACE" {
				t.Errorf("GetBasicCfg=%+v err=%v", bc, err)
			}
		}()
	}
	wg.Wait()
}

func TestTVTPrivacyMaskXML_VariantsAndBounds(t *testing.T) {
	ctx := context.Background()

	// Variant 1: <itemType> declares 0..10000 bounds on <rectangle>.
	cl1, _ := newMockNVMSClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			writeNVMSOK(w, `<content><nonce>pm1</nonce><sessionId>{SID-PM1}</sessionId><token>tpm1</token></content>`)
		case "/doLogin":
			writeNVMSOK(w, `<content><securityVer>1</securityVer></content>`)
		case "/queryDevList":
			writeNVMSOK(w, `<content><item id="{GUID-PM1}"><chlIndex>1</chlIndex><name>Cam1</name></item></content>`)
		case "/queryPrivacyMask":
			writeNVMSOK(w, `<content><chl id="{GUID-PM1}"><privacyMask type="list" count="2" maxCount="4"><itemType><rectangle><X min="0" max="10000"/><Y min="0" max="10000"/><width min="0" max="10000"/><height min="0" max="10000"/></rectangle></itemType><item id="1"><switch>true</switch><rectangle><X>1000</X><Y>2000</Y><width>3000</width><height>2500</height></rectangle><color>gray</color></item><item id="2"><switch>false</switch><rectangle><X>0</X><Y>0</Y><width>0</width><height>0</height></rectangle><color>black</color></item></privacyMask></chl></content>`)
		case "/doLogout":
			writeNVMSOK(w, "")
		default:
			http.NotFound(w, r)
		}
	})
	pm1, err := cl1.GetPrivacyMask(ctx, 0)
	if err != nil || pm1.CanvasW != 10000 || pm1.CanvasH != 10000 || pm1.MaxCount != 4 || len(pm1.Zones) != 2 || pm1.Zones[0].X != 1000 || pm1.Zones[0].Color != "gray" {
		t.Fatalf("GetPrivacyMask(10000) = (%+v, %v)", pm1, err)
	}

	// Variant 2: <videoMask> + <maskArea> with lowercase <x>/<y> and 640x480 max attrs.
	cl2, _ := newMockNVMSClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reqLogin":
			writeNVMSOK(w, `<content><nonce>pm2</nonce><sessionId>{SID-PM2}</sessionId><token>tpm2</token></content>`)
		case "/doLogin":
			writeNVMSOK(w, `<content><securityVer>1</securityVer></content>`)
		case "/queryDevList":
			writeNVMSOK(w, `<content><item id="{GUID-PM2}"><chlIndex>1</chlIndex><name>Cam2</name></item></content>`)
		case "/queryPrivacyMask":
			writeNVMSOK(w, `<content><chl id="{GUID-PM2}"><videoMask type="list" count="1" maxCount="4"><item id="1"><enabled>true</enabled><maskArea><x max="640">64</x><y max="480">48</y><Width>160</Width><Height>120</Height></maskArea><color>white</color></item></videoMask></chl></content>`)
		case "/doLogout":
			writeNVMSOK(w, "")
		default:
			http.NotFound(w, r)
		}
	})
	pm2, err := cl2.GetPrivacyMask(ctx, 0)
	if err != nil || pm2.CanvasW != 640 || pm2.CanvasH != 480 || len(pm2.Zones) != 1 || !pm2.Zones[0].Switch || pm2.Zones[0].X != 64 || pm2.Zones[0].Y != 48 || pm2.Zones[0].Width != 160 || pm2.Zones[0].Height != 120 || pm2.Zones[0].Color != "white" {
		t.Fatalf("GetPrivacyMask(videoMask/640x480) = (%+v, %v)", pm2, err)
	}
}
