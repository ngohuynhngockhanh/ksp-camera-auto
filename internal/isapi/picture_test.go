package isapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const sampleImageChannelXML = `<?xml version="1.0" encoding="UTF-8"?>
<ImageChannel version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">
  <id>1</id>
  <enabled>true</enabled>
  <Color version="2.0">
    <brightnessLevel>45</brightnessLevel>
    <contrastLevel>52</contrastLevel>
    <saturationLevel>48</saturationLevel>
    <hueLevel>50</hueLevel>
  </Color>
  <Sharpness>
    <SharpnessLevel>55</SharpnessLevel>
  </Sharpness>
  <WDR version="2.0">
    <mode>open</mode>
    <WDRLevel>60</WDRLevel>
  </WDR>
  <IrcutFilter>
    <IrcutFilterType>auto</IrcutFilterType>
    <nightToDayFilterLevel>4</nightToDayFilterLevel>
    <nightToDayFilterTime>5</nightToDayFilterTime>
  </IrcutFilter>
  <ImageFlip>
    <enabled>true</enabled>
    <ImageFlipStyle>CENTER</ImageFlipStyle>
  </ImageFlip>
  <PowerLineFrequency>
    <powerLineFrequencyMode>50hz</powerLineFrequencyMode>
  </PowerLineFrequency>
  <WhiteBalance>
    <WhiteBalanceStyle>auto1</WhiteBalanceStyle>
    <WhiteBalanceRed>50</WhiteBalanceRed>
    <WhiteBalanceBlue>50</WhiteBalanceBlue>
  </WhiteBalance>
  <BLC>
    <enabled>true</enabled>
    <BLCMode>CENTER</BLCMode>
    <BLCLevel>8</BLCLevel>
  </BLC>
  <HLC>
    <enabled>true</enabled>
    <HLCLevel>50</HLCLevel>
  </HLC>
  <NoiseReduce>
    <mode>general</mode>
    <GeneralMode>
      <generalLevel>40</generalLevel>
    </GeneralMode>
  </NoiseReduce>
  <Exposure>
    <ExposureType>auto</ExposureType>
    <OverexposeSuppress>
      <enabled>true</enabled>
    </OverexposeSuppress>
  </Exposure>
  <Gain>
    <GainLevel>80</GainLevel>
  </Gain>
  <CustomUntouchedBlock>
    <secretVendorTag>preserve-me-42</secretVendorTag>
  </CustomUntouchedBlock>
</ImageChannel>`

const okRespXML = `<ResponseStatus version="2.0"><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`

type mapTransport struct {
	docs       map[string][]byte
	rejectPut  map[string]bool
	puts       map[string][]byte
	callLog    []string
}

func (m *mapTransport) Do(_ context.Context, method, path string, body []byte) ([]byte, error) {
	m.callLog = append(m.callLog, method+" "+path)
	switch method {
	case http.MethodGet:
		b, ok := m.docs[path]
		if !ok {
			return nil, &HTTPStatusError{Method: method, Path: path, StatusCode: http.StatusNotFound, Detail: "not found"}
		}
		return append([]byte(nil), b...), nil
	case http.MethodPut:
		if m.rejectPut[path] {
			return nil, &HTTPStatusError{Method: method, Path: path, StatusCode: http.StatusForbidden, Detail: "invalidOperation"}
		}
		if _, ok := m.docs[path]; !ok {
			return nil, &HTTPStatusError{Method: method, Path: path, StatusCode: http.StatusNotFound, Detail: "not found"}
		}
		cp := append([]byte(nil), body...)
		m.docs[path] = cp
		if m.puts == nil {
			m.puts = map[string][]byte{}
		}
		m.puts[path] = cp
		return []byte(okRespXML), nil
	default:
		return nil, fmt.Errorf("unexpected method %s", method)
	}
}

func intPtr(v int) *int          { return &v }
func strPtr(v string) *string    { return &v }
func boolPtr(v bool) *bool       { return &v }

func TestGetAndUpdateImageChannel_MonolithicRMW(t *testing.T) {
	tr := &mapTransport{
		docs: map[string][]byte{
			"/ISAPI/Image/channels/1": []byte(sampleImageChannelXML),
		},
	}
	cli := NewWithTransport(tr)
	ctx := context.Background()

	cfg, err := cli.GetImageChannel(ctx, 1)
	if err != nil {
		t.Fatalf("GetImageChannel: %v", err)
	}
	if !cfg.HasColor || cfg.Brightness != 45 || cfg.Contrast != 52 || cfg.Saturation != 48 || !cfg.HasHue || cfg.Hue != 50 {
		t.Fatalf("color mismatch: %+v", cfg)
	}
	if !cfg.HasSharpness || cfg.Sharpness != 55 {
		t.Fatalf("sharpness mismatch: %+v", cfg)
	}
	if !cfg.HasWDR || cfg.WDRMode != "open" || cfg.WDRLevel != 60 {
		t.Fatalf("WDR mismatch: %+v", cfg)
	}
	if !cfg.HasIrcutFilter || cfg.IrcutFilterType != "auto" || cfg.NightToDayLevel != 4 || cfg.NightToDayFilterTime != 5 {
		t.Fatalf("IrcutFilter mismatch: %+v", cfg)
	}
	if !cfg.HasImageFlip || !cfg.FlipEnabled || cfg.FlipStyle != "CENTER" {
		t.Fatalf("ImageFlip mismatch: %+v", cfg)
	}
	if !cfg.HasPowerLine || cfg.PowerLineFreq != "50hz" {
		t.Fatalf("PowerLine mismatch: %+v", cfg)
	}
	if !cfg.HasWhiteBalance || cfg.WhiteBalanceStyle != "auto1" {
		t.Fatalf("WhiteBalance mismatch: %+v", cfg)
	}
	if !cfg.HasBLC || cfg.BLCMode != "CENTER" || !cfg.HasBLCLevel || cfg.BLCLevel != 8 {
		t.Fatalf("BLC mismatch: %+v", cfg)
	}
	if !cfg.HasHLC || !cfg.HLCEnabled || !cfg.HasSmartIR || !cfg.SmartIREnabled {
		t.Fatalf("HLC/SmartIR mismatch: %+v", cfg)
	}
	if !cfg.HasNoiseReduce || cfg.NoiseReduceMode != "general" || cfg.NoiseReduceLevel != 40 {
		t.Fatalf("NoiseReduce mismatch: %+v", cfg)
	}
	if !cfg.HasExposure || cfg.ExposureType != "auto" || !cfg.HasGain || cfg.GainLevel != 80 {
		t.Fatalf("Exposure/Gain mismatch: %+v", cfg)
	}

	err = cli.UpdateImageChannel(ctx, 1, ImageUpdate{
		Brightness:           intPtr(25),
		Sharpness:            intPtr(65),
		WDRMode:              strPtr("auto"),
		WDRLevel:             intPtr(70),
		IrcutFilterType:      strPtr("day"),
		NightToDayLevel:      intPtr(6),
		NightToDayFilterTime: intPtr(10),
		FlipEnabled:          boolPtr(true),
		FlipStyle:            strPtr("UPDOWN"),
		PowerLineFreq:        strPtr("60hz"),
		WhiteBalanceStyle:    strPtr("indoor"),
		BLCMode:              strPtr("OFF"),
		HLCEnabled:           boolPtr(false),
		SmartIREnabled:       boolPtr(false),
		NoiseReduceMode:      strPtr("advanced"),
		NoiseReduceLevel:     intPtr(75),
		ExposureType:         strPtr("manual"),
		GainLevel:            intPtr(35),
	})
	if err != nil {
		t.Fatalf("UpdateImageChannel: %v", err)
	}

	// Verify untouched vendor tags & WhiteBalanceRed survived monolithic PUT verbatim!
	written := string(tr.puts["/ISAPI/Image/channels/1"])
	if !strings.Contains(written, `<secretVendorTag>preserve-me-42</secretVendorTag>`) {
		t.Fatalf("untouched vendor XML tag lost on PUT:\n%s", written)
	}
	if !strings.Contains(written, `<WhiteBalanceRed>50</WhiteBalanceRed>`) {
		t.Fatalf("untouched WhiteBalanceRed lost on PUT:\n%s", written)
	}

	after, err := cli.GetImageChannel(ctx, 1)
	if err != nil {
		t.Fatalf("GetImageChannel read-back: %v", err)
	}
	if after.Brightness != 25 || after.Contrast != 52 || after.Sharpness != 65 ||
		after.WDRMode != "auto" || after.WDRLevel != 70 ||
		after.IrcutFilterType != "day" || after.NightToDayLevel != 6 || after.NightToDayFilterTime != 10 ||
		!after.FlipEnabled || after.FlipStyle != "UPDOWN" ||
		after.PowerLineFreq != "60hz" || after.WhiteBalanceStyle != "indoor" ||
		after.BLCMode != "OFF" || after.HLCEnabled || after.SmartIREnabled ||
		after.NoiseReduceMode != "advanced" || after.NoiseReduceLevel != 75 ||
		after.ExposureType != "manual" || after.GainLevel != 35 {
		t.Fatalf("read-back mismatch: %+v", after)
	}
}

func TestGetAndUpdateImageChannel_SubResourceFallback(t *testing.T) {
	tr := &mapTransport{
		docs: map[string][]byte{
			"/ISAPI/Image/channels/1/color":              []byte(`<Color version="2.0"><brightnessLevel>50</brightnessLevel><contrastLevel>50</contrastLevel><saturationLevel>50</saturationLevel><hueLevel>50</hueLevel></Color>`),
			"/ISAPI/Image/channels/1/sharpness":          []byte(`<Sharpness><SharpnessLevel>50</SharpnessLevel></Sharpness>`),
			"/ISAPI/Image/channels/1/WDR":                []byte(`<WDR><mode>close</mode><WDRLevel>0</WDRLevel></WDR>`),
			"/ISAPI/Image/channels/1/IrcutFilter":        []byte(`<IrcutFilter><IrcutFilterType>auto</IrcutFilterType><nightToDayFilterLevel>4</nightToDayFilterLevel><nightToDayFilterTime>5</nightToDayFilterTime></IrcutFilter>`),
			"/ISAPI/Image/channels/1/imageFlip":          []byte(`<ImageFlip><enabled>false</enabled></ImageFlip>`),
			"/ISAPI/Image/channels/1/powerLineFrequency": []byte(`<PowerLineFrequency><powerLineFrequencyMode>50Hz</powerLineFrequencyMode></PowerLineFrequency>`),
			"/ISAPI/Image/channels/1/whiteBalance":       []byte(`<WhiteBalance><WhiteBalanceStyle>auto</WhiteBalanceStyle></WhiteBalance>`),
			"/ISAPI/Image/channels/1/BLC":                []byte(`<BLC><enabled>false</enabled><BLCMode>OFF</BLCMode></BLC>`),
		},
	}
	cli := NewWithTransport(tr)
	ctx := context.Background()

	// Monolithic GET fails with 404 -> seamlessly fetches sub-resources.
	cfg, err := cli.GetImageChannel(ctx, 1)
	if err != nil {
		t.Fatalf("GetImageChannel sub-resource fallback: %v", err)
	}
	if !cfg.HasColor || cfg.Brightness != 50 || !cfg.HasImageFlip || cfg.FlipEnabled || cfg.PowerLineFreq != "50hz" {
		t.Fatalf("unexpected sub-resource config: %+v", cfg)
	}

	// Update color, imageFlip (inserting missing ImageFlipStyle!), powerLine (preserving 60Hz casing!), IrcutFilter.
	err = cli.UpdateImageChannel(ctx, 1, ImageUpdate{
		Brightness:      intPtr(28),
		FlipEnabled:     boolPtr(true),
		FlipStyle:       strPtr("CENTER"),
		PowerLineFreq:   strPtr("60hz"),
		IrcutFilterType: strPtr("night"),
	})
	if err != nil {
		t.Fatalf("UpdateImageChannel sub-resource fallback: %v", err)
	}
	if !strings.Contains(string(tr.puts["/ISAPI/Image/channels/1/powerLineFrequency"]), "<powerLineFrequencyMode>60Hz</powerLineFrequencyMode>") {
		t.Fatalf("expected 60Hz casing preserved, got: %s", tr.puts["/ISAPI/Image/channels/1/powerLineFrequency"])
	}
	if !strings.Contains(string(tr.puts["/ISAPI/Image/channels/1/imageFlip"]), "<ImageFlipStyle>CENTER</ImageFlipStyle>") {
		t.Fatalf("expected ImageFlipStyle inserted when absent, got: %s", tr.puts["/ISAPI/Image/channels/1/imageFlip"])
	}

	after, err := cli.GetImageChannel(ctx, 1)
	if err != nil {
		t.Fatalf("GetImageChannel after sub-resource PUT: %v", err)
	}
	if after.Brightness != 28 || !after.FlipEnabled || after.FlipStyle != "CENTER" || after.PowerLineFreq != "60hz" || after.IrcutFilterType != "night" {
		t.Fatalf("unexpected read-back: %+v", after)
	}
}

func TestUpdateImageChannel_MonolithicPutRejectedFallsBackToSubResources(t *testing.T) {
	tr := &mapTransport{
		docs: map[string][]byte{
			"/ISAPI/Image/channels/1":       []byte(sampleImageChannelXML),
			"/ISAPI/Image/channels/1/color": []byte(`<Color><brightnessLevel>45</brightnessLevel><contrastLevel>52</contrastLevel><saturationLevel>48</saturationLevel><hueLevel>50</hueLevel></Color>`),
		},
		rejectPut: map[string]bool{
			"/ISAPI/Image/channels/1": true,
		},
	}
	cli := NewWithTransport(tr)
	if err := cli.UpdateImageChannel(context.Background(), 1, ImageUpdate{Brightness: intPtr(61)}); err != nil {
		t.Fatalf("expected fallback to /color PUT, got err: %v", err)
	}
	if !strings.Contains(string(tr.puts["/ISAPI/Image/channels/1/color"]), "<brightnessLevel>61</brightnessLevel>") {
		t.Fatalf("sub-resource /color not updated: %s", tr.puts["/ISAPI/Image/channels/1/color"])
	}
}
