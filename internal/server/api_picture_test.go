package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func TestHandlePicture_HikvisionISAPI_GetAndPostContract(t *testing.T) {
	t.Setenv("KSPCAM_KEY", "picture-api-test-key")

	var mu sync.Mutex
	doc := `<?xml version="1.0" encoding="UTF-8"?>
<ImageChannel version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">
  <id>1</id>
  <Color>
    <brightnessLevel>50</brightnessLevel>
    <contrastLevel>50</contrastLevel>
    <saturationLevel>50</saturationLevel>
    <hueLevel>50</hueLevel>
  </Color>
  <Sharpness><SharpnessLevel>50</SharpnessLevel></Sharpness>
  <WDR><mode>close</mode><WDRLevel>50</WDRLevel></WDR>
  <IrcutFilter><IrcutFilterType>auto</IrcutFilterType><nightToDayFilterLevel>4</nightToDayFilterLevel><nightToDayFilterTime>5</nightToDayFilterTime></IrcutFilter>
  <ImageFlip><enabled>true</enabled><ImageFlipStyle>CENTER</ImageFlipStyle></ImageFlip>
  <PowerLineFrequency><powerLineFrequencyMode>50hz</powerLineFrequencyMode></PowerLineFrequency>
  <WhiteBalance><WhiteBalanceStyle>auto1</WhiteBalanceStyle></WhiteBalance>
  <BLC><enabled>false</enabled><BLCMode>OFF</BLCMode><BLCLevel>0</BLCLevel></BLC>
  <HLC><enabled>false</enabled></HLC>
  <NoiseReduce><mode>general</mode><GeneralMode><generalLevel>50</generalLevel></GeneralMode></NoiseReduce>
  <Exposure><ExposureType>auto</ExposureType><OverexposeSuppress><enabled>true</enabled></OverexposeSuppress></Exposure>
  <Gain><GainLevel>100</GainLevel></Gain>
</ImageChannel>`

	mockCam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ISAPI/System/deviceInfo":
			_, _ = w.Write([]byte(`<DeviceInfo><model>DS-2CD2143G0-I</model><serialNumber>HIK-API-PIC-1</serialNumber></DeviceInfo>`))
		case "/ISAPI/Image/channels/1":
			mu.Lock()
			defer mu.Unlock()
			if r.Method == http.MethodPut {
				b, _ := io.ReadAll(r.Body)
				doc = string(b)
				_, _ = w.Write([]byte(`<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>`))
				return
			}
			_, _ = w.Write([]byte(doc))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockCam.Close()
	_, portStr, _ := net.SplitHostPort(mockCam.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)

	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	if err := inv.Upsert(config.Device{
		ID: "hik-api-1", Name: "Hik API Cam", Host: "127.0.0.1", Port: port,
		Vendor: config.VendorHikvision, Username: "admin", Password: "pw",
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	cfg := config.Default()
	cfg.CamerasFile = filepath.Join(t.TempDir(), "server-cameras.yaml")
	srv, err := New(cfg, inv)
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	defer srv.Close()

	// 1. GET /api/picture
	getReq := httptest.NewRequest(http.MethodGet, "/api/picture?id=hik-api-1&channel=0", nil)
	getRec := httptest.NewRecorder()
	srv.handlePicture(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/picture status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	var getBody struct {
		Color   map[string]any `json:"color"`
		Options map[string]any `json:"options"`
		Caps    map[string]any `json:"caps"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &getBody); err != nil {
		t.Fatalf("unmarshal GET: %v", err)
	}
	if getBody.Color["Brightness"] != float64(50) || getBody.Color["Sharpness"] != float64(50) {
		t.Fatalf("GET color mismatch: %+v", getBody.Color)
	}
	if getBody.Options["Flip"] != true || getBody.Options["Mirror"] != true ||
		getBody.Options["DayNightColor"] != float64(1) || getBody.Options["WDREnable"] != float64(0) {
		t.Fatalf("GET options mismatch: %+v", getBody.Options)
	}
	if getBody.Caps["colorMax"] != float64(100) || getBody.Caps["Flip"] != "true" {
		t.Fatalf("GET caps mismatch: %+v", getBody.Caps)
	}

	// 2. POST /api/picture (with config, color, and Hikvision/EZVIZ options)
	postPayload := map[string]any{
		"id":      "hik-api-1",
		"channel": 0,
		"config":  0,
		"color": map[string]any{
			"Brightness": 25,
			"Contrast":   52,
			"Sharpness":  55,
		},
		"options": map[string]any{
			"WDREnable":           1,
			"WideDynamicRange":    50,
			"HLC":                 true,
			"DayNightColor":       0,
			"DayNightSensitivity": 6,
			"AntiFlicker":         1,
			"WhiteBalance":        13,
			"NoiseReduceMode":     2,
			"NoiseReduceLevel":    65,
			"ExposureMode":        0,
			"GainLevel":           40,
		},
	}
	rawBody, _ := json.Marshal(postPayload)
	postReq := httptest.NewRequest(http.MethodPost, "/api/picture", bytes.NewReader(rawBody))
	postRec := httptest.NewRecorder()
	srv.handlePicture(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST /api/picture status=%d body=%s", postRec.Code, postRec.Body.String())
	}
	var postBody struct {
		OK      bool           `json:"ok"`
		Color   map[string]any `json:"color"`
		Options map[string]any `json:"options"`
	}
	if err := json.Unmarshal(postRec.Body.Bytes(), &postBody); err != nil {
		t.Fatalf("unmarshal POST: %v", err)
	}
	if !postBody.OK {
		t.Fatalf("expected ok=true, got %+v", postBody)
	}
	if postBody.Color["Brightness"] != float64(25) || postBody.Color["Contrast"] != float64(52) || postBody.Color["Sharpness"] != float64(55) {
		t.Fatalf("POST color read-back mismatch: %+v", postBody.Color)
	}
	if postBody.Options["WDREnable"] != float64(1) || postBody.Options["HLC"] != true ||
		postBody.Options["DayNightColor"] != float64(0) || postBody.Options["DayNightSensitivity"] != float64(6) ||
		postBody.Options["AntiFlicker"] != float64(1) || postBody.Options["WhiteBalance"] != float64(13) ||
		postBody.Options["NoiseReduceMode"] != float64(2) || postBody.Options["NoiseReduceLevel"] != float64(65) ||
		postBody.Options["ExposureMode"] != float64(0) || postBody.Options["GainLevel"] != float64(40) ||
		postBody.Options["Flip"] != true || postBody.Options["Mirror"] != true {
		t.Fatalf("POST options read-back mismatch: %+v", postBody.Options)
	}
}
