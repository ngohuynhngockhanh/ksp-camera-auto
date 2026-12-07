package hik8000

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const fixtureBasicCapabilityH6c = `<?xml version="1.0" encoding="utf-8"?>
<BasicCapability version="2.0">
  <HardwareCapability>
    <FlashSize>16</FlashSize>
    <RamSize>128</RamSize>
    <SDSupport>1</SDSupport>
    <WiFiSupport>1</WiFiSupport>
    <IRSupport>1</IRSupport>
  </HardwareCapability>
  <SoftwareCapability>
    <RTSPSupport>1</RTSPSupport>
    <UPnPSupport>1</UPnPSupport>
    <NTPSupport>1</NTPSupport>
    <MotionDetectAlarmSupport>1</MotionDetectAlarmSupport>
    <ShelterSupport>1</ShelterSupport>
    <LogoOverlaySupport>1</LogoOverlaySupport>
    <ShowStringNumber>0</ShowStringNumber>
    <QuotaRatio>1</QuotaRatio>
    <NeedReboot>
      <NetPortChange>1</NetPortChange>
      <RtspPortChange>1</RtspPortChange>
      <DhcpEnableChange>1</DhcpEnableChange>
      <HttpPortChange>1</HttpPortChange>
      <UnchangedFlag>0</UnchangedFlag>
    </NeedReboot>
  </SoftwareCapability>
</BasicCapability>`

const fixtureCompressInfoH6c = `<?xml version="1.0" encoding="utf-8"?>
<AudioVideoCompressInfo version="2.0">
  <AudioChannelNumber>1</AudioChannelNumber>
  <VoiceTalkChannelNumber>1</VoiceTalkChannelNumber>
  <VideoChannelNumber>1</VideoChannelNumber>
  <AudioCompressInfo>
    <ChannelList>
      <ChannelEntry>
        <MainAudioEncodeType><Range>1,2,7</Range></MainAudioEncodeType>
        <VoiceTalkEncodeType opt="1,2"/>
      </ChannelEntry>
    </ChannelList>
  </AudioCompressInfo>
  <VideoCompressInfo>
    <ChannelList>
      <ChannelEntry>
        <MainChannel>
          <VideoEncodeType><Range>1,10</Range></VideoEncodeType>
          <VideoResolutionList>
            <VideoResolutionEntry>
              <Index>169</Index>
              <Name>2880*1616</Name>
              <VideoFrameRate>5,10,14,17</VideoFrameRate>
              <VideoBitrate><Min>256</Min><Max>4096</Max></VideoBitrate>
            </VideoResolutionEntry>
            <VideoResolutionEntry>
              <Index>56</Index>
              <Name>2304*1296</Name>
              <VideoFrameRate opt="5,14,17"/>
              <VideoBitrate min="256" max="3072"/>
            </VideoResolutionEntry>
          </VideoResolutionList>
        </MainChannel>
        <SubChannelList>
          <SubChannelEntry>
            <VideoResolutionList>
              <VideoResolutionEntry>
                <Index>3</Index>
                <Name>768*432</Name>
                <VideoFrameRate><Range>5,10,14</Range></VideoFrameRate>
                <VideoBitrate><Range>11,15,19</Range></VideoBitrate>
              </VideoResolutionEntry>
            </VideoResolutionList>
          </SubChannelEntry>
        </SubChannelList>
      </ChannelEntry>
    </ChannelList>
  </VideoCompressInfo>
</AudioVideoCompressInfo>`

const fixtureCameraParaH6c = `<?xml version="1.0" encoding="utf-8"?>
<CAMERAPARA version="1.0">
  <WDR>
    <WDREnabled><Range>0,1</Range></WDREnabled>
  </WDR>
  <LightInhibit>
    <LightInhibitEnable opt="0,1"/>
  </LightInhibit>
  <SmartIR>
    <ModeType opt="0,1"/>
  </SmartIR>
</CAMERAPARA>`

const fixtureNetAppH6c = `<?xml version="1.0" encoding="utf-8"?>
<NetAppAbility version="2.0">
  <MTU min="500" max="1500"/>
  <UPnP>
    <NAT>
      <enabled>true</enabled>
    </NAT>
  </UPnP>
</NetAppAbility>`

const fixtureEventAbilityH6c = `<?xml version="1.0" encoding="utf-8"?>
<EventAbility version="2.0">
  <MotionDetection/>
  <Exception>
    <ExceptionType opt="diskFull,diskError,nicBroken,ipConflict,illAccess"/>
  </Exception>
</EventAbility>`

const fixturePTZAbilityH6c = `<?xml version="1.0" encoding="utf-8"?>
<PTZAbility version="2.0">
  <PTZChanelCap>
    <PresetNo min="1" max="32"/>
  </PTZChanelCap>
</PTZAbility>`

func TestGetDeviceAbility_BlocksUnsafeType7BeforeNetwork(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{support7: 0x02})
	var calls atomic.Int32
	srv.cmdHandler = func(_ net.Conn, cmd uint32, _ bool, _ []byte) (bool, uint32, []byte) {
		if cmd == CmdGetDeviceAbility {
			calls.Add(1)
			return true, 1000, nil
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	_, err = cli.GetDeviceAbility(ctx, AbilityRAIDUnsafe, nil)
	if !errors.Is(err, ErrUnsafeAbilityType) {
		t.Fatalf("GetDeviceAbility(t=7) err = %v, want ErrUnsafeAbilityType", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("t=7 must be rejected locally before sending any frame (server calls=%d)", calls.Load())
	}
}

func TestGetDeviceAbility_WireFramingAndNulTrim(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{support7: 0x80})
	var mu sync.Mutex
	var gotType uint32
	var gotInput string
	var gotEnc bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		if cmd != CmdGetDeviceAbility {
			return false, 0, nil
		}
		mu.Lock()
		defer mu.Unlock()
		gotEnc = encrypted
		if len(payload) < 4 {
			return true, 14, nil
		}
		gotType = binary.BigEndian.Uint32(payload[0:4])
		gotInput = string(payload[4:])
		return true, 1, append([]byte("<BasicCapability><SDSupport>1</SDSupport></BasicCapability>"), 0, 0, 0)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	xmlBytes, err := cli.GetDeviceAbility(ctx, AbilityEncodeAllV20, []byte(AbilityInputCompressAll))
	if err != nil {
		t.Fatalf("GetDeviceAbility: %v", err)
	}
	if gotEnc {
		t.Fatalf("GetDeviceAbility must be unencrypted even when support7=0x80")
	}
	if gotType != AbilityEncodeAllV20 || gotInput != AbilityInputCompressAll {
		t.Fatalf("wire request mismatch: type=0x%x input=%q", gotType, gotInput)
	}
	if strings.ContainsRune(string(xmlBytes), '\x00') {
		t.Fatalf("trailing NUL bytes were not trimmed")
	}
}

func TestGetEZVIZCapabilities_H6cFullProfile(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{support7: 0x02})
	srv.cmdHandler = func(_ net.Conn, cmd uint32, encrypted bool, payload []byte) (bool, uint32, []byte) {
		if cmd != CmdGetDeviceAbility {
			return false, 0, nil
		}
		if encrypted || len(payload) < 4 {
			return true, 14, nil
		}
		abType := binary.BigEndian.Uint32(payload[0:4])
		inXML := string(payload[4:])
		switch abType {
		case AbilitySoftHardware:
			return true, 1, []byte(fixtureBasicCapabilityH6c)
		case AbilityEncodeAllV20:
			if inXML != AbilityInputCompressAll {
				return true, 14, nil
			}
			return true, 1, []byte(fixtureCompressInfoH6c)
		case AbilityIPCFrontParam:
			return true, 1, []byte(fixtureCameraParaH6c)
		case AbilityNetApp:
			return true, 1, []byte(fixtureNetAppH6c)
		case AbilityDeviceInfo:
			switch {
			case strings.Contains(inXML, "<EventAbility"):
				return true, 1, []byte(fixtureEventAbilityH6c)
			case strings.Contains(inXML, "<PTZAbility"):
				return true, 1, []byte(fixturePTZAbilityH6c)
			}
		case AbilityRAIDUnsafe:
			t.Errorf("GetEZVIZCapabilities must NEVER invoke unsafe t=7")
			return true, 1000, nil
		}
		return true, 13, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	caps, err := cli.GetEZVIZCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetEZVIZCapabilities: %v", err)
	}

	if caps.FlashSizeMB != 16 || caps.RAMSizeMB != 128 || !caps.SDSupport || !caps.WiFiSupport || !caps.IRSupport {
		t.Fatalf("hardware caps mismatch: %+v", caps)
	}
	if !caps.HasPrivacyMask || !caps.HasLogoOverlay || caps.ShowStringNumber != 0 || !caps.QuotaRatioSupported {
		t.Fatalf("software caps mismatch: %+v", caps)
	}
	if !caps.HasWDR || !caps.HasHLC || !caps.HasSmartIR {
		t.Fatalf("ISP caps mismatch: WDR=%v HLC=%v SmartIR=%v", caps.HasWDR, caps.HasHLC, caps.HasSmartIR)
	}
	if !caps.PTZSupported || caps.MaxPresets != 32 {
		t.Fatalf("PTZ caps mismatch: supported=%v maxPresets=%d", caps.PTZSupported, caps.MaxPresets)
	}
	if caps.MinMTU != 500 || caps.MaxMTU != 1500 || !caps.UPnPNATSupported {
		t.Fatalf("NetApp caps mismatch: minMTU=%d maxMTU=%d upnpNAT=%v", caps.MinMTU, caps.MaxMTU, caps.UPnPNATSupported)
	}
	if !slices.Equal(caps.VideoCodecs, []string{"H.264", "H.265"}) {
		t.Fatalf("VideoCodecs = %v, want [H.264 H.265]", caps.VideoCodecs)
	}
	if !slices.Equal(caps.AudioCodecs, []string{"G.711U", "G.711A", "AAC"}) {
		t.Fatalf("AudioCodecs = %v, want [G.711U G.711A AAC]", caps.AudioCodecs)
	}
	if !slices.Equal(caps.VoiceTalkCodecs, []string{"G.711U", "G.711A"}) {
		t.Fatalf("VoiceTalkCodecs = %v, want [G.711U G.711A]", caps.VoiceTalkCodecs)
	}
	if len(caps.Resolutions) != 3 {
		t.Fatalf("Resolutions count = %d, want 3: %+v", len(caps.Resolutions), caps.Resolutions)
	}
	r0, r1, r2 := caps.Resolutions[0], caps.Resolutions[1], caps.Resolutions[2]
	if r0.Stream != "main" || r0.Index != 169 || r0.Width != 2880 || r0.Height != 1616 || r0.MinBitrateKbps != 256 || r0.MaxBitrateKbps != 4096 {
		t.Fatalf("Resolutions[0] mismatch: %+v", r0)
	}
	if r1.Stream != "main" || r1.Index != 56 || r1.Width != 2304 || r1.Height != 1296 || r1.MinBitrateKbps != 256 || r1.MaxBitrateKbps != 3072 {
		t.Fatalf("Resolutions[1] mismatch: %+v", r1)
	}
	if r2.Stream != "sub" || r2.Index != 3 || r2.Width != 768 || r2.Height != 432 || r2.MinBitrateKbps != 256 || r2.MaxBitrateKbps != 1024 {
		t.Fatalf("Resolutions[2] mismatch: %+v", r2)
	}
	for _, wantHint := range []string{"NetPortChange", "RtspPortChange", "DhcpEnableChange", "HttpPortChange"} {
		if !slices.Contains(caps.RebootHints, wantHint) {
			t.Fatalf("RebootHints missing %q: %v", wantHint, caps.RebootHints)
		}
	}
	if slices.Contains(caps.RebootHints, "UnchangedFlag") {
		t.Fatalf("RebootHints should ignore 0 flag: %v", caps.RebootHints)
	}
	for _, wantEv := range []string{"MotionDetection", "diskFull", "diskError", "nicBroken", "ipConflict", "illAccess"} {
		if !slices.Contains(caps.EventTypes, wantEv) {
			t.Fatalf("EventTypes missing %q: %v", wantEv, caps.EventTypes)
		}
	}
	if len(caps.RawXML) != 6 {
		t.Fatalf("RawXML len = %d, want 6 sections", len(caps.RawXML))
	}
}

func TestGetEZVIZCapabilities_TY1FallbackNoWDRMalformedPrologAndNoPTZ(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{support7: 0x02})
	var sawFallbackT3 atomic.Bool
	srv.cmdHandler = func(_ net.Conn, cmd uint32, _ bool, payload []byte) (bool, uint32, []byte) {
		if cmd != CmdGetDeviceAbility || len(payload) < 4 {
			return false, 0, nil
		}
		abType := binary.BigEndian.Uint32(payload[0:4])
		inXML := string(payload[4:])
		switch abType {
		case AbilitySoftHardware:
			// Malformed `<xml ...?>` prolog (missing `?`) seen in some Hikvision firmware/docs.
			return true, 1, []byte(`<xml version="1.0" encoding="utf-8"?>
<BasicCapability>
  <HardwareCapability><FlashSize>8</FlashSize><RamSize>128</RamSize></HardwareCapability>
  <SoftwareCapability>
    <QuotaRatio>1</QuotaRatio>
    <notSupportDiskQuota>1</notSupportDiskQuota>
    <ShowStringNumber>4</ShowStringNumber>
  </SoftwareCapability>
</BasicCapability>`)
		case AbilityEncodeAllV20:
			// Simulate older firmware rejecting t=8 with NET_DVR_NOSUPPORT (13).
			return true, 13, nil
		case AbilityEncodeAll:
			sawFallbackT3.Store(true)
			return true, 1, []byte(`<AudioVideoCompressInfo>
  <VideoEncodeType>0</VideoEncodeType>
  <MainAudioEncodeType>1</MainAudioEncodeType>
  <VideoResolutionEntry><Index>27</Index><Name>1920*1080P</Name></VideoResolutionEntry>
</AudioVideoCompressInfo>`)
		case AbilityIPCFrontParam:
			// TY1 has no WDR (<Range>0</Range>), v2.0 HLC/SmartIR disabled.
			return true, 1, []byte(`<CAMERAPARA>
  <WDR><WDREnabled><Range>0</Range></WDREnabled></WDR>
  <HLC><enabled>false</enabled></HLC>
  <SmartIR><enabled opt="0"/></SmartIR>
</CAMERAPARA>`)
		case AbilityNetApp:
			return true, 13, nil
		case AbilityDeviceInfo:
			if strings.Contains(inXML, "<PTZAbility") {
				return true, 1000, nil // Non-PTZ SKU gracefully skipped
			}
			return true, 1, []byte(`<EventAbility><DetailedExceptionAlarm><diskFull/><illAccess/></DetailedExceptionAlarm></EventAbility>`)
		}
		return true, 13, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	caps, err := cli.GetEZVIZCapabilities(ctx)
	if err != nil {
		t.Fatalf("GetEZVIZCapabilities: %v", err)
	}
	if !sawFallbackT3.Load() {
		t.Fatalf("expected fallback from t=8 to t=3")
	}
	if caps.HasWDR || caps.HasHLC || caps.HasSmartIR {
		t.Fatalf("TY1 should have no WDR/HLC/SmartIR: %+v", caps)
	}
	if caps.QuotaRatioSupported {
		t.Fatalf("notSupportDiskQuota=1 must override QuotaRatio to false")
	}
	if caps.ShowStringNumber != 4 {
		t.Fatalf("ShowStringNumber = %d, want 4", caps.ShowStringNumber)
	}
	if caps.PTZSupported || caps.MaxPresets != 0 {
		t.Fatalf("non-PTZ SKU should have PTZSupported=false, got %v/%d", caps.PTZSupported, caps.MaxPresets)
	}
	if !slices.Equal(caps.VideoCodecs, []string{"H.264"}) || !slices.Equal(caps.AudioCodecs, []string{"G.711U"}) {
		t.Fatalf("TY1 codecs mismatch: video=%v audio=%v", caps.VideoCodecs, caps.AudioCodecs)
	}
	if len(caps.Resolutions) != 1 || caps.Resolutions[0].Width != 1920 || caps.Resolutions[0].Height != 1080 {
		t.Fatalf("TY1 resolutions mismatch: %+v", caps.Resolutions)
	}
	if !slices.Contains(caps.EventTypes, "diskFull") || !slices.Contains(caps.EventTypes, "illAccess") {
		t.Fatalf("DetailedExceptionAlarm events missing: %v", caps.EventTypes)
	}
}

func TestGetEZVIZCapabilities_AllUnsupportedAndContextCancel(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{support7: 0x02})
	srv.cmdHandler = func(_ net.Conn, cmd uint32, _ bool, _ []byte) (bool, uint32, []byte) {
		if cmd == CmdGetDeviceAbility {
			return true, 13, nil // NET_DVR_NOSUPPORT on every section
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	if _, err := cli.GetEZVIZCapabilities(ctx); err == nil {
		t.Fatalf("expected error when every ability query fails")
	}

	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := cli.GetEZVIZCapabilities(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context err = %v, want context.Canceled", err)
	}
}

func TestParseCameraParaXML_V20EnabledVariants(t *testing.T) {
	caps := &DeviceCapabilities{}
	ParseCameraParaXML([]byte(`<CAMERAPARA version="2.0">
  <WDR><enabled opt="true,false"/></WDR>
  <HLC><enabled>true</enabled></HLC>
  <SmartIR><enabled opt="0,1"/></SmartIR>
  <LogoOverlay opt="0,1"/>
</CAMERAPARA>`), caps)
	if !caps.HasWDR || !caps.HasHLC || !caps.HasSmartIR || !caps.HasLogoOverlay {
		t.Fatalf("v2.0 CAMERAPARA flags mismatch: WDR=%v HLC=%v SmartIR=%v Logo=%v",
			caps.HasWDR, caps.HasHLC, caps.HasSmartIR, caps.HasLogoOverlay)
	}
}

func TestPhaseDConcurrentRaceSafety(t *testing.T) {
	srv := startMockHikServer(t, mockHikConfig{support7: 0x02})
	ezvizBuf := seedRealisticEzvizAccessBytes()
	natBuf := seedRealisticNATBytes()
	zoneBuf := seedRealisticZoneAndDSTBytes()
	secBuf := seedRealisticSecurityBytes()
	excBuf := seedRealisticExceptionV30Bytes()
	netBuf := seedSyntheticNetCfgV30()

	var mu sync.Mutex
	srv.cmdHandler = func(_ net.Conn, cmd uint32, _ bool, payload []byte) (bool, uint32, []byte) {
		mu.Lock()
		defer mu.Unlock()
		switch cmd {
		case CmdGetEzvizAccessCfg:
			return true, 1, append([]byte(nil), ezvizBuf[:]...)
		case CmdGetNATCfg:
			return true, 1, append([]byte(nil), natBuf[:]...)
		case CmdGetZoneAndDST:
			return true, 1, append([]byte(nil), zoneBuf[:]...)
		case CmdGetSecurityCfg:
			if len(payload) != 4 {
				return true, 7, nil
			}
			return true, 1, append([]byte(nil), secBuf[:]...)
		case CmdGetExceptionCfgV30:
			return true, 1, append([]byte(nil), excBuf[:]...)
		case CmdGetNetCfgV30:
			return true, 1, append([]byte(nil), netBuf...)
		case CmdGetDeviceAbility:
			if len(payload) < 4 {
				return true, 14, nil
			}
			switch binary.BigEndian.Uint32(payload[0:4]) {
			case AbilitySoftHardware:
				return true, 1, []byte(fixtureBasicCapabilityH6c)
			case AbilityEncodeAllV20:
				return true, 1, []byte(fixtureCompressInfoH6c)
			case AbilityIPCFrontParam:
				return true, 1, []byte(fixtureCameraParaH6c)
			case AbilityNetApp:
				return true, 1, []byte(fixtureNetAppH6c)
			case AbilityDeviceInfo:
				if strings.Contains(string(payload[4:]), "<PTZAbility") {
					return true, 1, []byte(fixturePTZAbilityH6c)
				}
				return true, 1, []byte(fixtureEventAbilityH6c)
			}
		}
		return false, 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := Dial(ctx, Options{Host: "127.0.0.1", Port: srv.port, Username: "admin", Password: srv.cfg.password})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 14)
	run := func(fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(); err != nil {
				errs <- err
			}
		}()
	}

	for range 2 {
		run(func() error { _, err := cli.GetEzvizAccessCfg(ctx, 1); return err })
		run(func() error { _, err := cli.GetNetPortsMTU(ctx); return err })
		run(func() error { _, err := cli.GetNATCfg(ctx); return err })
		run(func() error { _, err := cli.GetZoneAndDSTCfg(ctx); return err })
		run(func() error { _, err := cli.GetSecurityCfg(ctx, 1); return err })
		run(func() error { _, err := cli.GetExceptionCfgV30(ctx); return err })
		run(func() error { _, err := cli.GetEZVIZCapabilities(ctx); return err })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Phase D RPC failed: %v", err)
	}
}
