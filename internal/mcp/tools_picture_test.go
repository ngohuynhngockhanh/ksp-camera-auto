package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func TestTools_PictureGetAndSet_HikvisionISAPI(t *testing.T) {
	var mu sync.Mutex
	imageDoc := `<?xml version="1.0" encoding="UTF-8"?>
<ImageChannel version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">
  <id>1</id>
  <Color>
    <brightnessLevel>50</brightnessLevel>
    <contrastLevel>50</contrastLevel>
    <saturationLevel>50</saturationLevel>
    <hueLevel>50</hueLevel>
  </Color>
  <Sharpness>
    <SharpnessLevel>50</SharpnessLevel>
  </Sharpness>
  <WDR>
    <mode>close</mode>
    <WDRLevel>50</WDRLevel>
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
  </WhiteBalance>
  <BLC>
    <enabled>false</enabled>
    <BLCMode>OFF</BLCMode>
    <BLCLevel>0</BLCLevel>
  </BLC>
  <HLC>
    <enabled>false</enabled>
  </HLC>
  <NoiseReduce>
    <mode>general</mode>
    <GeneralMode><generalLevel>50</generalLevel></GeneralMode>
  </NoiseReduce>
  <Exposure>
    <ExposureType>auto</ExposureType>
    <OverexposeSuppress><enabled>true</enabled></OverexposeSuppress>
  </Exposure>
  <Gain>
    <GainLevel>100</GainLevel>
  </Gain>
</ImageChannel>`

	mockCam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ISAPI/System/deviceInfo":
			_, _ = w.Write([]byte(`<DeviceInfo><model>DS-2CD2143G0-I</model><serialNumber>HIK-MCP-PIC-01</serialNumber></DeviceInfo>`))
		case "/ISAPI/Image/channels/1":
			mu.Lock()
			defer mu.Unlock()
			if r.Method == http.MethodPut {
				body, _ := io.ReadAll(r.Body)
				imageDoc = string(body)
				_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
				return
			}
			_, _ = w.Write([]byte(imageDoc))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockCam.Close()

	_, portStr, _ := net.SplitHostPort(mockCam.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)

	_, inv, srv := newTestSetup(t)
	if err := inv.Upsert(config.Device{
		ID:       "hik-pic-1",
		Name:     "Hik Picture Test",
		Host:     "127.0.0.1",
		Port:     port,
		Vendor:   config.VendorHikvision,
		Username: "admin",
		Password: "secret",
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	ctx := context.Background()

	// 1. kspcam_get_picture
	getRes, err := srv.Registry().Call(ctx, "kspcam_get_picture", []byte(`{"id":"hik-pic-1","channel":0}`))
	if err != nil {
		t.Fatalf("kspcam_get_picture failed: %v", err)
	}
	if getRes.IsError || len(getRes.Content) == 0 {
		t.Fatalf("kspcam_get_picture returned error result: %+v", getRes)
	}
	var got struct {
		Status  string         `json:"status"`
		Color   map[string]any `json:"color"`
		Options map[string]any `json:"options"`
		Caps    map[string]any `json:"caps"`
	}
	if err := json.Unmarshal([]byte(getRes.Content[0].Text), &got); err != nil {
		t.Fatalf("unmarshal get result: %v", err)
	}
	if got.Status != "success" || got.Color["Brightness"] != float64(50) || got.Color["Sharpness"] != float64(50) {
		t.Fatalf("unexpected get color: %+v", got)
	}
	if got.Options["Flip"] != true || got.Options["Mirror"] != true || got.Options["DayNightColor"] != float64(1) {
		t.Fatalf("unexpected get options: %+v", got.Options)
	}
	if got.Caps["colorMax"] != float64(100) || got.Caps["Flip"] != "true" {
		t.Fatalf("unexpected get caps: %+v", got.Caps)
	}

	// 2. kspcam_set_picture (partial update + read-back verification)
	setArgs := `{"id":"hik-pic-1","channel":0,"config":0,"color":{"Brightness":25,"Sharpness":60},"options":{"DayNightColor":0,"WDREnable":1,"HLC":true,"Flip":false}}`
	setRes, err := srv.Registry().Call(ctx, "kspcam_set_picture", []byte(setArgs))
	if err != nil {
		t.Fatalf("kspcam_set_picture failed: %v", err)
	}
	if setRes.IsError || len(setRes.Content) == 0 {
		t.Fatalf("kspcam_set_picture returned error result: %+v", setRes)
	}
	var after struct {
		Status  string         `json:"status"`
		Color   map[string]any `json:"color"`
		Options map[string]any `json:"options"`
	}
	if err := json.Unmarshal([]byte(setRes.Content[0].Text), &after); err != nil {
		t.Fatalf("unmarshal set result: %v", err)
	}
	if after.Color["Brightness"] != float64(25) || after.Color["Contrast"] != float64(50) || after.Color["Sharpness"] != float64(60) {
		t.Fatalf("unexpected set read-back color: %+v", after.Color)
	}
	// Flip changed to false while Mirror stayed true!
	if after.Options["Flip"] != false || after.Options["Mirror"] != true ||
		after.Options["DayNightColor"] != float64(0) || after.Options["WDREnable"] != float64(1) || after.Options["HLC"] != true {
		t.Fatalf("unexpected set read-back options: %+v", after.Options)
	}

	// 3. Validation errors
	if res, err := srv.Registry().Call(ctx, "kspcam_get_picture", []byte(`{"id":""}`)); err == nil || !res.IsError {
		t.Fatalf("expected error on blank id")
	}
	if res, err := srv.Registry().Call(ctx, "kspcam_get_picture", []byte(`{"id":"missing"}`)); err == nil || !res.IsError {
		t.Fatalf("expected error on unknown id")
	}
	if res, err := srv.Registry().Call(ctx, "kspcam_get_picture", []byte(`{"id":"hik-pic-1","channel":-1}`)); err == nil || !res.IsError {
		t.Fatalf("expected error on negative channel")
	}
	if res, err := srv.Registry().Call(ctx, "kspcam_set_picture", []byte(`{"id":"hik-pic-1"}`)); err == nil || !res.IsError {
		t.Fatalf("expected error on empty color/options")
	}
}
