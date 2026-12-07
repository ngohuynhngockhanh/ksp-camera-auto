package camera

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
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
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
)

// Compile-time assertions verifying *tplinkCamera satisfies ALL 35 interfaces
// (12 core + 13 shared camera_ivms_types.go incl. WiFiDisabler + 10 SmartPSS/NVR superpowers).
var (
	_ Camera                     = (*tplinkCamera)(nil)
	_ FPSSettings                = (*tplinkCamera)(nil)
	_ DeviceIdentity             = (*tplinkCamera)(nil)
	_ Rebooter                   = (*tplinkCamera)(nil)
	_ StorageManager             = (*tplinkCamera)(nil)
	_ RemoteDeviceLister         = (*tplinkCamera)(nil)
	_ Recorder                   = (*tplinkCamera)(nil)
	_ PictureSettings            = (*tplinkCamera)(nil)
	_ NetworkSettings            = (*tplinkCamera)(nil)
	_ AutoRebootConfig           = (*tplinkCamera)(nil)
	_ DeviceTimeConfig           = (*tplinkCamera)(nil)
	_ PTZControl                 = (*tplinkCamera)(nil)
	_ RecordScheduleManager      = (*tplinkCamera)(nil)
	_ StorageWorkModeManager     = (*tplinkCamera)(nil)
	_ HikAudioManager            = (*tplinkCamera)(nil)
	_ OSDConfigManager           = (*tplinkCamera)(nil)
	_ PrivacyMaskManager         = (*tplinkCamera)(nil)
	_ MotionManager              = (*tplinkCamera)(nil)
	_ ExceptionManager           = (*tplinkCamera)(nil)
	_ EzvizCloudManager          = (*tplinkCamera)(nil)
	_ NetworkAdvancedManager     = (*tplinkCamera)(nil)
	_ WiFiDisabler               = (*tplinkCamera)(nil)
	_ SecurityManager            = (*tplinkCamera)(nil)
	_ ZoneDSTManager             = (*tplinkCamera)(nil)
	_ CapabilitiesManager        = (*tplinkCamera)(nil)
	_ PTZPresetManager           = (*tplinkCamera)(nil)
	_ HDDHealthDevice            = (*tplinkCamera)(nil)
	_ SystemTelemetryDevice      = (*tplinkCamera)(nil)
	_ SMDManager                 = (*tplinkCamera)(nil)
	_ DeterrenceManager          = (*tplinkCamera)(nil)
	_ ImouPTZExtrasManager       = (*tplinkCamera)(nil)
	_ NVRChannelManager          = (*tplinkCamera)(nil)
	_ DeviceLogReader            = (*tplinkCamera)(nil)
	_ UsersSessionsManager       = (*tplinkCamera)(nil)
	_ ConfigBackupRestoreManager = (*tplinkCamera)(nil)
)

const (
	tpTestAdminUser        = "admin"
	tpTestONVIFUser        = "camacct"
	tpTestFixtureCred      = "TapoMockFixture!2026"
	tpTestRotatedCred      = "TapoMockRotated!2027"
	tpTestWiFiCred         = "FixtureWiFiKey!88"
	tpTestIPCCred          = "FixtureNVRIPC!99"
	tpTestSessionTok       = "STOK-ADAPTER-V3-001"
	tpTestRedactedWiFiVal  = "FIXTURE_WIFI_NEVER_EXPOSED"
	tpTestRedactedCloudVal = "FIXTURE_CLOUD_NEVER_EXPOSED"
)

func tpHostPort(t *testing.T, srv *httptest.Server) (string, int) {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	h, pStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatalf("split host:port: %v", err)
	}
	p, err := strconv.Atoi(pStr)
	if err != nil {
		t.Fatalf("atoi port: %v", err)
	}
	return h, p
}

func makeTPTestJPEG() []byte {
	b := make([]byte, 256)
	b[0], b[1], b[2], b[3] = 0xff, 0xd8, 0xff, 0xe0
	for i := 4; i < len(b)-2; i++ {
		b[i] = byte((i * 17) & 0xff)
	}
	b[len(b)-2], b[len(b)-1] = 0xff, 0xd9
	return b
}

func openTPTestCam(t *testing.T, srv *httptest.Server, user, cred string, isNVR bool) *tplinkCamera {
	t.Helper()
	h, p := tpHostPort(t, srv)
	dev := config.Device{
		ID:       "tplink-test-dev",
		Name:     "Tapo-C520WS",
		Host:     h,
		Port:     p,
		Username: user,
		Password: cred,
		IsNVR:    isNVR,
	}
	cam, err := openTPLink(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openTPLink failed: %v", err)
	}
	t.Cleanup(func() { _ = cam.Close() })
	tc, ok := cam.(*tplinkCamera)
	if !ok {
		t.Fatalf("openTPLink returned %T, want *tplinkCamera", cam)
	}
	return tc
}

// statefulTapoV3Mock emulates a full TP-Link Tapo/VIGI Gen v3 HTTPS server across
// every stok module exercised by the 35 camera interfaces.
type statefulTapoV3Mock struct {
	mu     sync.Mutex
	cred   string
	nonce  string
	cnonce string
	hp     string
	lsk    []byte
	ivb    []byte
	isNVR  bool
	model  string
	serial string

	// Mutable device state.
	mainStream  map[string]any
	minorStream map[string]any
	imageCommon map[string]any
	imageSwitch map[string]any
	osdState    map[string]any
	coverEn     string
	coverRegs   []map[string]any
	lensMask    string
	targetTrack string
	micCfg      map[string]any
	spkCfg      map[string]any
	motionDet   map[string]any
	motionRegs  []map[string]any
	peopleEn    string
	vehicleEn   string
	petEn       string
	smdSens     string
	sirenOn     string
	lightOn     string
	exceptions  []map[string]any
	wanCfg      map[string]any
	rtspCfg     map[string]any
	onvifCfg    map[string]any
	httpCfg     map[string]any
	httpsCfg    map[string]any
	upnpCfg     map[string]any
	wifiSta     map[string]any
	cloudInfo   map[string]any
	timeBasic   map[string]any
	timeDST     map[string]any
	autoReboot  map[string]any
	secLock     map[string]any
	secIPF      map[string]any
	secAccess   map[string]any
	hdLoop      string
	hdRWAttr    string
	recPlan     map[string]any
	presets     []map[string]any
	users       []map[string]any
	nvrChannels []map[string]any
	rebooted    bool
	formattedID string
	lastPTZ     string
}

func newStatefulTapoV3Mock(isNVR bool) *statefulTapoV3Mock {
	model := "Tapo C520WS"
	serial := "TP-C520WS-0001"
	if isNVR {
		model = "VIGI NVR1008H"
		serial = "VIGI-NVR1008H-01"
	}
	return &statefulTapoV3Mock{
		cred:   tpTestFixtureCred,
		nonce:  "1122334455667788",
		isNVR:  isNVR,
		model:  model,
		serial: serial,
		mainStream: map[string]any{
			"resolution":   "2560*1440",
			"frame_rate":   "65536/20",
			"bitrate":      "2048",
			"bitrate_type": "cbr",
			"encode_type":  "H265",
			"smart_codec":  "off",
			"gop":          "40",
		},
		minorStream: map[string]any{
			"resolution":   "640*360",
			"frame_rate":   "15",
			"bitrate":      "256",
			"bitrate_type": "vbr",
			"encode_type":  "H264",
			"smart_codec":  "off",
			"gop":          "30",
		},
		imageCommon: map[string]any{
			"luma": "50", "contrast": "50", "chroma": "50", "sharpness": "50", "hue": "50",
			"wb_type": "auto", "exp_type": "auto", "antiflicker": "50Hz", "dnr_type": "on", "dnr_level": "40",
		},
		imageSwitch: map[string]any{
			"flip_type": "off", "mirror_type": "off", "rotate_type": "off",
			"wdr": "on", "wdr_level": "50", "hlc": "off", "blc": "off",
			"day_night_mode": "auto", "night_vision_mode": "inf_night_vision",
			"smart_ir": "on", "smart_ir_level": "60", "defog": "off",
		},
		osdState: map[string]any{
			"logo": map[string]any{"enabled": "on", "x_coor": "0", "y_coor": "0"},
			"date": map[string]any{"enabled": "on", "x_coor": "100", "y_coor": "100", "date_format": "YYYY-MM-DD", "time_format": "24"},
			"week": map[string]any{"enabled": "off"},
			"font": map[string]any{"size": "auto"},
			"label_info": []any{
				map[string]any{"label_info_1": map[string]any{"enabled": "on", "text": "Front Yard", "x_coor": "500", "y_coor": "9000"}},
				map[string]any{"label_info_2": map[string]any{"enabled": "off", "text": "", "x_coor": "500", "y_coor": "8500"}},
				map[string]any{"label_info_3": map[string]any{"enabled": "off", "text": "", "x_coor": "500", "y_coor": "8000"}},
			},
		},
		coverEn: "on",
		coverRegs: []map[string]any{
			{"id": "1", "x_coor": "1000", "y_coor": "2000", "width": "2500", "height": "2500"},
		},
		lensMask:    "off",
		targetTrack: "on",
		micCfg: map[string]any{
			"enabled": "on", "mute": "off", "volume": "70", "noise_cancelling": "on",
			"encode_type": "G711alaw", "sampling_rate": "8", "input_type": "Mic",
		},
		spkCfg: map[string]any{"volume": "80", "mute": "off"},
		motionDet: map[string]any{
			"enabled": "on", "sensitivity": "medium", "digital_sensitivity": "60",
			"record_trigger": "on", "push_notify": "on", "sound_alarm": "off", "email_notify": "off",
		},
		motionRegs: []map[string]any{
			{"x_coor": "0", "y_coor": "0", "width": "10000", "height": "10000"},
		},
		peopleEn:  "on",
		vehicleEn: "off",
		petEn:     "on",
		smdSens:   "high",
		sirenOn:   "off",
		lightOn:   "off",
		exceptions: []map[string]any{
			{"type": "disk_full", "enabled": "on", "audible_warning": "on", "notify_center": "on", "monitor_warning": "off", "alarm_out": "off", "email": "off"},
			{"type": "net_broken", "enabled": "on", "audible_warning": "off", "notify_center": "on", "monitor_warning": "off", "alarm_out": "off", "email": "on"},
		},
		wanCfg: map[string]any{
			"interface": "eth0", "wan_type": "static", "dhcp": "off",
			"ipaddr": "192.168.1.50", "netmask": "255.255.255.0", "gateway": "192.168.1.1",
			"pri_dns": "8.8.8.8", "snd_dns": "1.1.1.1", "mac": "B0:BE:76:AA:BB:CC", "mtu": "1500",
		},
		rtspCfg:  map[string]any{"port": "554", "enabled": "on", "auth_type": "digest"},
		onvifCfg: map[string]any{"port": "2020", "enabled": "on"},
		httpCfg:  map[string]any{"port": "80", "enabled": "on"},
		httpsCfg: map[string]any{"port": "443", "enabled": "on"},
		upnpCfg: map[string]any{
			"enabled": "on",
			"mappings": []map[string]any{
				{"service": "RTSP", "protocol": "TCP", "inner_port": 554, "outer_port": 554, "status": "active"},
			},
		},
		wifiSta: map[string]any{
			"enabled": "on", "connected": "on", "ssid": "Office-WiFi", "bssid": "11:22:33:44:55:66",
			"auth": "WPA2-PSK", "encryption": "AES", "rssi": -55, "ipaddr": "192.168.1.55",
			"password": tpTestRedactedWiFiVal,
		},
		cloudInfo: map[string]any{
			"enabled": "on", "cloud_server": "n-devs.tplinkcloud.com", "has_verif_code": "on",
			"cloud_secret": tpTestRedactedCloudVal,
		},
		timeBasic: map[string]any{
			"timing_mode": "ntp", "ntp_svr": "pool.ntp.org", "ntp_port": "123",
			"timezone": "UTC+07:00", "zone_id": "Asia/Ho_Chi_Minh",
		},
		timeDST: map[string]any{"enabled": "off", "offset": "60"},
		autoReboot: map[string]any{
			"enabled": "on", "day": "Mon", "time": "03:30", "random_range": "30",
		},
		secLock:   map[string]any{"enabled": "on", "max_attempts": "5", "lock_time": "1800"},
		secIPF:    map[string]any{"enabled": "off", "mode": "allow"},
		secAccess: map[string]any{"ssh": "off", "telnet": "off", "stream_encrypt": "on"},
		hdLoop:    "on",
		hdRWAttr:  "rw",
		recPlan: map[string]any{
			"enabled": "on", "audio_record": "on",
			"monday":    []string{"0000-2400,1"},
			"tuesday":   []string{"0000-2400,1"},
			"wednesday": []string{"0000-2400,1"},
			"thursday":  []string{"0000-2400,1"},
			"friday":    []string{"0000-2400,1"},
			"saturday":  []string{"0000-2400,1"},
			"sunday":    []string{"0000-2400,1"},
		},
		presets: []map[string]any{
			{"id": "1", "name": "Gate", "pan": "0.1", "tilt": "0.0"},
			{"id": "2", "name": "Parking", "pan": "-0.5", "tilt": "0.2"},
		},
		users: []map[string]any{
			{"username": "admin", "group": "Administrator", "enabled": "on"},
			{"username": "viewer1", "group": "User", "enabled": "on"},
		},
		nvrChannels: []map[string]any{
			{"channel": 1, "dev_id": "ch1", "name": "Gate", "ip": "192.168.1.101", "port": 443, "http_port": 80, "rtsp_port": 554, "protocol": "VIGI", "vendor": "TP-Link", "model": "VIGI C340", "username": "admin", "enabled": "on", "status": "online", "poe": "on", "bitrate": 2048},
			{"channel": 2, "dev_id": "ch2", "name": "Lobby", "ip": "192.168.1.102", "port": 443, "http_port": 80, "rtsp_port": 554, "protocol": "ONVIF", "vendor": "TP-Link", "model": "Tapo C210", "username": "camacct", "enabled": "on", "status": "offline", "poe": "off", "bitrate": 1024},
		},
	}
}

func (m *statefulTapoV3Mock) start(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(m.serveHTTP))
	t.Cleanup(srv.Close)
	return srv
}

func (m *statefulTapoV3Mock) serveHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)

	m.mu.Lock()
	defer m.mu.Unlock()

	if r.URL.Path == "/" {
		params, _ := body["params"].(map[string]any)
		cnonce, _ := params["cnonce"].(string)
		digest, _ := params["digest_passwd"].(string)
		if digest == "" {
			m.cnonce = cnonce
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error_code": -40413,
				"result": map[string]any{
					"data": map[string]any{"nonce": m.nonce, "encrypt_type": []string{"3"}},
				},
			})
			return
		}
		hp := tplink.HashPasswordSHA256(m.cred)
		if digest != tplink.ComputeDigestPasswdV3(hp, cnonce, m.nonce) {
			_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40401})
			return
		}
		m.cnonce = cnonce
		m.hp = hp
		m.lsk, m.ivb = tplink.DeriveSessionKeysV3(hp, cnonce, m.nonce)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error_code": 0,
			"result":     map[string]any{"stok": tpTestSessionTok, "start_seq": 100},
		})
		return
	}

	if r.URL.Path != "/stok="+tpTestSessionTok+"/ds" {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40401})
		return
	}
	params, _ := body["params"].(map[string]any)
	encReq, _ := params["request"].(string)
	plain, err := tplink.DecryptAES128CBCBase64(m.lsk, m.ivb, encReq)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40101})
		return
	}
	var req map[string]any
	_ = json.Unmarshal(plain, &req)
	resp := m.dispatchLocked(req)
	respPlain, _ := json.Marshal(resp)
	encResp, _ := tplink.EncryptAES128CBCBase64(m.lsk, m.ivb, respPlain)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error_code": 0,
		"result":     map[string]any{"response": encResp},
	})
}

func (m *statefulTapoV3Mock) dispatchLocked(req map[string]any) map[string]any {
	method, _ := req["method"].(string)
	switch {
	case req["device_info"] != nil:
		devType := "SMART.IPCAMERA"
		if m.isNVR {
			devType = "NVR"
		}
		return map[string]any{
			"error_code": 0,
			"device_info": map[string]any{
				"basic_info": map[string]any{
					"device_model": m.model, "device_name": m.model, "device_alias": "Front Yard",
					"device_type": devType, "sw_version": "1.3.15", "hw_version": "2.0",
					"serial_number": m.serial, "mac": "B0:BE:76:AA:BB:CC",
				},
			},
		}
	case req["video_capability"] != nil:
		return map[string]any{
			"error_code": 0,
			"video_capability": map[string]any{
				"main":  map[string]any{"resolutions": []string{"2560*1440", "1920*1080"}, "frame_rates": []string{"15", "20", "25"}, "encode_types": []string{"H265", "H264"}, "smart_codec": []string{"on", "off"}},
				"minor": map[string]any{"resolutions": []string{"640*360"}, "frame_rates": []string{"15", "20"}, "encode_types": []string{"H264"}},
			},
		}
	case req["video"] != nil:
		if method == "set" {
			vm := req["video"].(map[string]any)
			if sub, ok := vm["main"].(map[string]any); ok {
				for k, v := range sub {
					m.mainStream[k] = v
				}
			}
			if sub, ok := vm["minor"].(map[string]any); ok {
				for k, v := range sub {
					m.minorStream[k] = v
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{
			"error_code": 0,
			"video":      map[string]any{"main": m.mainStream, "minor": m.minorStream},
		}
	case req["image"] != nil:
		if method == "set" {
			im := req["image"].(map[string]any)
			if cm, ok := im["common"].(map[string]any); ok {
				for k, v := range cm {
					m.imageCommon[k] = v
				}
			}
			if sw, ok := im["switch"].(map[string]any); ok {
				for k, v := range sw {
					m.imageSwitch[k] = v
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{
			"error_code": 0,
			"image":      map[string]any{"common": m.imageCommon, "switch": m.imageSwitch},
		}
	case req["osd"] != nil:
		if method == "set" {
			om := req["osd"].(map[string]any)
			for _, k := range []string{"logo", "date", "week", "font"} {
				if v, ok := om[k]; ok {
					m.osdState[k] = v
				}
			}
			var newTbl []any
			for _, lk := range []string{"label_info_1", "label_info_2", "label_info_3"} {
				if v, ok := om[lk]; ok {
					newTbl = append(newTbl, map[string]any{lk: v})
				}
			}
			if len(newTbl) > 0 {
				m.osdState["label_info"] = newTbl
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "osd": m.osdState}
	case req["cover"] != nil:
		if method == "set" {
			cm := req["cover"].(map[string]any)
			if cov, ok := cm["cover"].(map[string]any); ok {
				if en, ok := cov["enabled"].(string); ok {
					m.coverEn = en
				}
			}
			if regs, ok := cm["region_info"].([]any); ok {
				m.coverRegs = nil
				for _, r := range regs {
					if rm, ok := r.(map[string]any); ok {
						m.coverRegs = append(m.coverRegs, rm)
					}
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{
			"error_code": 0,
			"cover":      map[string]any{"cover": map[string]any{"enabled": m.coverEn}, "region_info": m.coverRegs},
		}
	case req["lens_mask"] != nil:
		if method == "set" {
			lm := req["lens_mask"].(map[string]any)
			if info, ok := lm["lens_mask_info"].(map[string]any); ok {
				m.lensMask, _ = info["enabled"].(string)
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "lens_mask": map[string]any{"lens_mask_info": map[string]any{"enabled": m.lensMask}}}
	case req["target_track"] != nil:
		if method == "set" {
			tt := req["target_track"].(map[string]any)
			if info, ok := tt["target_track_info"].(map[string]any); ok {
				m.targetTrack, _ = info["enabled"].(string)
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "target_track": map[string]any{"target_track_info": map[string]any{"enabled": m.targetTrack}}}
	case req["audio_config"] != nil:
		if method == "set" {
			am := req["audio_config"].(map[string]any)
			if mic, ok := am["microphone"].(map[string]any); ok {
				for k, v := range mic {
					m.micCfg[k] = v
				}
				if mv, ok := mic["mute"].(string); ok {
					if mv == "on" {
						m.micCfg["enabled"] = "off"
					} else {
						m.micCfg["enabled"] = "on"
					}
				}
			}
			if spk, ok := am["speaker"].(map[string]any); ok {
				for k, v := range spk {
					m.spkCfg[k] = v
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "audio_config": map[string]any{"microphone": m.micCfg, "speaker": m.spkCfg}}
	case req["motion_detection"] != nil:
		if method == "set" {
			mm := req["motion_detection"].(map[string]any)
			if md, ok := mm["motion_det"].(map[string]any); ok {
				for k, v := range md {
					m.motionDet[k] = v
				}
			}
			if regs, ok := mm["region_info"].([]any); ok {
				m.motionRegs = nil
				for _, r := range regs {
					if rm, ok := r.(map[string]any); ok {
						m.motionRegs = append(m.motionRegs, rm)
					}
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "motion_detection": map[string]any{"motion_det": m.motionDet, "region_info": m.motionRegs}}
	case req["people_detection"] != nil:
		if method == "set" {
			det := req["people_detection"].(map[string]any)["detection"].(map[string]any)
			m.peopleEn, _ = det["enabled"].(string)
			if s, ok := det["sensitivity"].(string); ok {
				m.smdSens = s
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "people_detection": map[string]any{"detection": map[string]any{"enabled": m.peopleEn, "sensitivity": m.smdSens}}}
	case req["vehicle_detection"] != nil:
		if method == "set" {
			det := req["vehicle_detection"].(map[string]any)["detection"].(map[string]any)
			m.vehicleEn, _ = det["enabled"].(string)
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "vehicle_detection": map[string]any{"detection": map[string]any{"enabled": m.vehicleEn, "sensitivity": m.smdSens}}}
	case req["pet_detection"] != nil:
		if method == "set" {
			det := req["pet_detection"].(map[string]any)["detection"].(map[string]any)
			m.petEn, _ = det["enabled"].(string)
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "pet_detection": map[string]any{"detection": map[string]any{"enabled": m.petEn, "sensitivity": m.smdSens}}}
	case req["msg_alarm"] != nil:
		if method == "do" {
			ma := req["msg_alarm"].(map[string]any)["manual_msg_alarm"].(map[string]any)
			if ma["action"] == "start" {
				m.sirenOn = "on"
			} else {
				m.sirenOn = "off"
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "msg_alarm": map[string]any{"chn1_msg_alarm_info": map[string]any{"enabled": m.sirenOn, "alarm_mode": []string{"sound", "light"}}}}
	case req["white_lamp_config"] != nil:
		if method == "set" {
			wl := req["white_lamp_config"].(map[string]any)["white_lamp_config"].(map[string]any)
			m.lightOn, _ = wl["status"].(string)
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "white_lamp_config": map[string]any{"white_lamp_config": map[string]any{"status": m.lightOn, "duration": 30}}}
	case req["exception_detection"] != nil:
		if method == "set" {
			el := req["exception_detection"].(map[string]any)["exception_list"].([]any)
			m.exceptions = nil
			for _, it := range el {
				if im, ok := it.(map[string]any); ok {
					m.exceptions = append(m.exceptions, im)
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "exception_detection": map[string]any{"exception_list": m.exceptions}}
	case req["network"] != nil:
		if method == "set" {
			nm := req["network"].(map[string]any)
			if w, ok := nm["wan"].(map[string]any); ok {
				for k, v := range w {
					m.wanCfg[k] = v
				}
			}
			if r, ok := nm["rtsp"].(map[string]any); ok {
				for k, v := range r {
					m.rtspCfg[k] = v
				}
			}
			if o, ok := nm["onvif"].(map[string]any); ok {
				for k, v := range o {
					m.onvifCfg[k] = v
				}
			}
			if h, ok := nm["http"].(map[string]any); ok {
				for k, v := range h {
					m.httpCfg[k] = v
				}
			}
			if hs, ok := nm["https"].(map[string]any); ok {
				for k, v := range hs {
					m.httpsCfg[k] = v
				}
			}
			if u, ok := nm["upnp"].(map[string]any); ok {
				for k, v := range u {
					m.upnpCfg[k] = v
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{
			"error_code": 0,
			"network": map[string]any{
				"wan": m.wanCfg, "rtsp": m.rtspCfg, "onvif": m.onvifCfg,
				"http": m.httpCfg, "https": m.httpsCfg, "upnp": m.upnpCfg,
			},
		}
	case req["wlan"] != nil:
		if method == "set" {
			sta := req["wlan"].(map[string]any)["sta_info"].(map[string]any)
			for k, v := range sta {
				m.wifiSta[k] = v
			}
			return map[string]any{"error_code": 0}
		}
		if method == "do" {
			return map[string]any{
				"error_code": 0,
				"wlan": map[string]any{
					"ap_list": []map[string]any{
						{"ssid": "Office-WiFi", "bssid": "11:22:33:44:55:66", "auth": "WPA2-PSK", "rssi": -48},
						{"ssid": "Guest-WiFi", "bssid": "AA:BB:CC:11:22:33", "auth": "WPA2-PSK", "rssi": -72},
					},
				},
			}
		}
		return map[string]any{"error_code": 0, "wlan": map[string]any{"sta_info": m.wifiSta}}
	case req["cloud_config"] != nil:
		if method == "set" {
			ci := req["cloud_config"].(map[string]any)["cloud_info"].(map[string]any)
			for k, v := range ci {
				m.cloudInfo[k] = v
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{
			"error_code": 0,
			"cloud_config": map[string]any{
				"device_status": map[string]any{"bind_status": "bound", "connect_status": "on", "enabled": m.cloudInfo["enabled"]},
				"cloud_info":    m.cloudInfo,
			},
		}
	case req["system"] != nil:
		sm := req["system"].(map[string]any)
		if method == "do" {
			if _, ok := sm["reboot"]; ok {
				m.rebooted = true
				return map[string]any{"error_code": 0}
			}
			if _, ok := sm["get_snapshot"]; ok {
				return map[string]any{
					"error_code": 0,
					"system":     map[string]any{"get_snapshot": map[string]any{"image": base64.StdEncoding.EncodeToString(makeTPTestJPEG())}},
				}
			}
			if _, ok := sm["backup"]; ok {
				return map[string]any{"error_code": 0, "system": map[string]any{"archive": "non-secret-backup-blob"}}
			}
			if _, ok := sm["soft_reset"]; ok {
				return map[string]any{"error_code": 0}
			}
			return map[string]any{"error_code": 0}
		}
		if method == "set" {
			if b, ok := sm["basic"].(map[string]any); ok {
				for k, v := range b {
					m.timeBasic[k] = v
				}
			}
			if d, ok := sm["dst"].(map[string]any); ok {
				for k, v := range d {
					m.timeDST[k] = v
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{
			"error_code": 0,
			"system": map[string]any{
				"sys":          map[string]any{"cpu_usage": 18, "mem_total_mb": 256, "mem_free_mb": 128, "uptime": 86400},
				"clock_status": map[string]any{"seconds_from_1970": 1780291200, "local_time": "2026-06-01 07:00:00"},
				"basic":        m.timeBasic,
				"dst":          m.timeDST,
			},
		}
	case req["auto_reboot"] != nil:
		if method == "set" {
			cm := req["auto_reboot"].(map[string]any)["common"].(map[string]any)
			for k, v := range cm {
				m.autoReboot[k] = v
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "auto_reboot": map[string]any{"common": m.autoReboot}}
	case req["security"] != nil:
		if method == "set" {
			sm := req["security"].(map[string]any)
			if ll, ok := sm["login_lock"].(map[string]any); ok {
				for k, v := range ll {
					m.secLock[k] = v
				}
			}
			if ipf, ok := sm["ip_filter"].(map[string]any); ok {
				for k, v := range ipf {
					m.secIPF[k] = v
				}
			}
			if ac, ok := sm["access_control"].(map[string]any); ok {
				for k, v := range ac {
					m.secAccess[k] = v
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{
			"error_code": 0,
			"security":   map[string]any{"login_lock": m.secLock, "ip_filter": m.secIPF, "access_control": m.secAccess},
		}
	case req["harddisk_manage"] != nil:
		hm := req["harddisk_manage"].(map[string]any)
		if method == "do" {
			if fh, ok := hm["format_hd"].(map[string]any); ok {
				m.formattedID, _ = fh["disk_id"].(string)
			}
			return map[string]any{"error_code": 0}
		}
		if method == "set" {
			if hd, ok := hm["harddisk"].(map[string]any); ok {
				if l, ok := hd["loop"].(string); ok {
					m.hdLoop = l
				}
			}
			if hi, ok := hm["hd_info"].(map[string]any); ok {
				if rw, ok := hi["rw_attr"].(string); ok {
					m.hdRWAttr = rw
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{
			"error_code": 0,
			"harddisk_manage": map[string]any{
				"harddisk": map[string]any{"loop": m.hdLoop},
				"hd_info": []map[string]any{
					{"disk_id": "1", "name": "hdd1", "type": "sata", "status": "normal", "rw_attr": m.hdRWAttr, "total_space": "1000 GB", "free_space": "400 GB", "model": "WD Purple 1TB", "serial": "WD-001"},
					{"disk_id": "2", "name": "hdd2", "type": "sata", "status": "normal", "rw_attr": "rw", "total_space": "1000 GB", "free_space": "500 GB", "model": "WD Purple Hot", "serial": "WD-002"},
				},
				"smart_info": []map[string]any{
					{"disk_id": "1", "temperature": 42, "power_on_hours": 1200, "reallocated_sectors": 0, "pending_sectors": 0, "uncorrectable_sectors": 0},
					{"disk_id": "2", "temperature": 62, "power_on_hours": 9500, "reallocated_sectors": 4, "pending_sectors": 1, "uncorrectable_sectors": 2},
				},
			},
		}
	case req["record_plan"] != nil:
		if method == "set" {
			rm := req["record_plan"].(map[string]any)
			for _, v := range rm {
				if sec, ok := v.(map[string]any); ok {
					m.recPlan = sec
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "record_plan": map[string]any{"chn1_channel": m.recPlan}}
	case req["playback"] != nil:
		return map[string]any{
			"error_code": 0,
			"playback": map[string]any{
				"search_video_results": []map[string]any{
					{"start_time": 1780291200, "end_time": 1780294800, "type": "continuous"},
				},
			},
		}
	case req["motor"] != nil:
		mm := req["motor"].(map[string]any)
		for k := range mm {
			m.lastPTZ = k
		}
		return map[string]any{"error_code": 0}
	case req["preset"] != nil:
		pm := req["preset"].(map[string]any)
		if method == "do" {
			if sp, ok := pm["set_preset"].(map[string]any); ok {
				m.presets = append(m.presets, map[string]any{"id": sp["id"], "name": sp["name"]})
			}
			if rp, ok := pm["remove_preset"].(map[string]any); ok {
				if ids, ok := rp["id"].([]any); ok && len(ids) > 0 {
					rmID, _ := ids[0].(string)
					var kept []map[string]any
					for _, p := range m.presets {
						if p["id"] != rmID {
							kept = append(kept, p)
						}
					}
					m.presets = kept
				}
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "preset": map[string]any{"preset": map[string]any{"preset_list": m.presets}}}
	case req["syslog"] != nil:
		return map[string]any{
			"error_code": 0,
			"syslog": map[string]any{
				"log_list": []map[string]any{
					{"time": "2026-06-01 07:05:00", "type": "system", "user": "admin", "ip": "192.168.1.10", "content": "login success"},
				},
			},
		}
	case req["user_management"] != nil:
		um := req["user_management"].(map[string]any)
		if method == "do" {
			if add, ok := um["add_user"].(map[string]any); ok {
				m.users = append(m.users, map[string]any{"username": add["username"], "group": add["group"], "enabled": "on"})
			}
			if del, ok := um["del_user"].(map[string]any); ok {
				uname, _ := del["username"].(string)
				var kept []map[string]any
				for _, u := range m.users {
					if u["username"] != uname {
						kept = append(kept, u)
					}
				}
				m.users = kept
			}
			if _, ok := um["change_admin_password"]; ok {
				m.cred = tpTestRotatedCred
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "user_management": map[string]any{"user_list": m.users}}
	case req["chmng"] != nil:
		if !m.isNVR {
			return map[string]any{"error_code": -40210}
		}
		cm := req["chmng"].(map[string]any)
		if method == "do" {
			if _, ok := cm["discover_device"]; ok {
				return map[string]any{
					"error_code": 0,
					"chmng": map[string]any{
						"discover_device": map[string]any{
							"device_list": []map[string]any{
								{"ip": "192.168.1.120", "port": 443, "vendor": "TP-Link", "model": "VIGI C440", "mac": "AA:BB:CC:00:00:01", "initialized": "on"},
								{"ip": "192.168.1.220", "port": 443, "vendor": "TP-Link", "model": "VIGI C340", "mac": "AA:BB:CC:00:00:02", "initialized": "on"},
							},
						},
					},
				}
			}
			if add, ok := cm["add_channel"].(map[string]any); ok {
				m.nvrChannels = append(m.nvrChannels, map[string]any{
					"channel": add["channel"], "name": add["name"], "ip": add["ip"], "port": add["port"],
					"protocol": add["protocol"], "username": add["username"], "enabled": "on", "status": "online",
				})
			}
			if del, ok := cm["delete_channel"].(map[string]any); ok {
				ch := int(del["channel"].(float64))
				var kept []map[string]any
				for _, c := range m.nvrChannels {
					if c["channel"] != ch && c["channel"] != float64(ch) {
						kept = append(kept, c)
					}
				}
				m.nvrChannels = kept
			}
			return map[string]any{"error_code": 0}
		}
		return map[string]any{"error_code": 0, "chmng": map[string]any{"channel_list": m.nvrChannels}}
	}
	return map[string]any{"error_code": -40210}
}

func TestTPLinkAdapterPlane1FullSuite(t *testing.T) {
	mock := newStatefulTapoV3Mock(false)
	srv := mock.start(t)
	cam := openTPTestCam(t, srv, tpTestAdminUser, tpTestFixtureCred, false)
	ctx := context.Background()

	// 1. Identity & Probe & FPS Capability & Apply.
	sn, err := cam.GetSerialNumber(ctx)
	if err != nil || sn != "TP-C520WS-0001" {
		t.Fatalf("GetSerialNumber = (%q, %v)", sn, err)
	}
	streams, err := cam.Probe(ctx)
	if err != nil || len(streams) != 2 || streams[0].Width != 2560 || streams[0].FPS != 20 {
		t.Fatalf("Probe = (%+v, %v)", streams, err)
	}
	fpsCap, err := cam.GetFPSCapability(ctx, 0, 0, 2560, 1440, "H.265")
	if err != nil || fpsCap.MaxFPS != 25 || fpsCap.Source != "capability" {
		t.Fatalf("GetFPSCapability = (%+v, %v)", fpsCap, err)
	}
	steps := cam.Apply(ctx, Profile{
		SetCodec: true, Codec: "H.264",
		SetResolution: true, Width: 1920, Height: 1080,
		SetFPS: true, FPS: 25,
		SetGOP: true, GOP: 50,
		SetBitrate: true, Bitrate: 1536, BitrateMode: "VBR",
		SetSmartCodec: true, SmartCodec: true,
		SetAudioAAC: true,
		SetOSD:      true, OSDLines: []string{"{name} Entrance"},
	}, nil)
	for _, st := range steps {
		if !st.OK {
			t.Fatalf("Apply step %q failed: %s", st.Step, st.Err)
		}
	}

	// 2. Snapshot & ChannelInfo / OSD.
	jpg, err := cam.Snapshot(ctx, 0, 0)
	if err != nil || len(jpg) != 256 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		t.Fatalf("Snapshot: len=%d err=%v", len(jpg), err)
	}
	chName, lines, _, osdOK, err := cam.ChannelInfo(ctx, 0)
	if err != nil || !osdOK || !strings.Contains(chName, "Tapo-C520WS") || len(lines) == 0 {
		t.Fatalf("ChannelInfo = (%q, %v, %v, %v)", chName, lines, osdOK, err)
	}
	if err := cam.SetChannelName(ctx, 0, "Main Gate"); err != nil {
		t.Fatalf("SetChannelName: %v", err)
	}
	osdCfg, err := cam.SetOSDConfig(ctx, 0, OSDConfigUpdate{ShowWeek: tpBoolPtr(true), Hour12: tpBoolPtr(true), LogoOverlayEnabled: tpBoolPtr(false)})
	if err != nil || !osdCfg.ShowWeek || !osdCfg.Hour12 || osdCfg.LogoOverlay.Enabled {
		t.Fatalf("SetOSDConfig = (%+v, %v)", osdCfg, err)
	}

	// 3. PictureSettings.
	col, opts, err := cam.SetPicture(ctx, 0, map[string]any{"Brightness": 65, "Contrast": 55}, map[string]any{"Flip": true, "WDREnable": 0, "DayNightColor": 2})
	if err != nil || col["Brightness"] != 65 || opts["Flip"] != true || opts["WDREnable"] != 0 || opts["DayNightColor"] != 2 {
		t.Fatalf("SetPicture = (col=%v, opts=%v, err=%v)", col, opts, err)
	}
	pcaps, err := cam.GetPictureCaps(ctx, 0)
	if err != nil || pcaps["colorMax"] != 100 {
		t.Fatalf("GetPictureCaps = (%v, %v)", pcaps, err)
	}

	// 4. NetworkSettings + WiFi + WiFiDisabler + NetworkAdvanced.
	netCfg, err := cam.GetNetworkConfig(ctx)
	if err != nil || netCfg.Interfaces["eth0"]["IPAddress"] != "192.168.1.50" {
		t.Fatalf("GetNetworkConfig = (%+v, %v)", netCfg, err)
	}
	if err := cam.SetStaticIP(ctx, "eth0", false, "not-an-ip", "255.255.255.0", "", nil); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on bad IPv4, got %v", err)
	}
	if err := cam.SetStaticIP(ctx, "eth0", false, "192.168.1.60", "255.255.255.0", "192.168.1.1", []string{"8.8.4.4"}); err != nil {
		t.Fatalf("SetStaticIP: %v", err)
	}
	wifiCfg, err := cam.GetWiFiConfig(ctx)
	if err != nil || wifiCfg["wlan0"]["SSID"] != "Office-WiFi" {
		t.Fatalf("GetWiFiConfig = (%v, %v)", wifiCfg, err)
	}
	wifiJSON, _ := json.Marshal(wifiCfg)
	if strings.Contains(string(wifiJSON), tpTestRedactedWiFiVal) {
		t.Fatal("Wi-Fi secret leaked in GetWiFiConfig!")
	}
	if err := cam.SetWiFiConfig(ctx, "wlan0", "Lab-WiFi", tpTestWiFiCred, "WPA2-PSK"); err != nil {
		t.Fatalf("SetWiFiConfig: %v", err)
	}
	aps, err := cam.ScanWiFi(ctx)
	if err != nil || len(aps) != 2 {
		t.Fatalf("ScanWiFi = (%+v, %v)", aps, err)
	}
	if err := cam.DisableWiFi(ctx); err != nil {
		t.Fatalf("DisableWiFi: %v", err)
	}
	newRTSP := 8554
	adv, rebootRec, err := cam.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{RTSPPort: &newRTSP, UPnPEnabled: tpBoolPtr(false)})
	if err != nil || !rebootRec || adv.RTSPPort != 8554 || adv.UPnPEnabled {
		t.Fatalf("SetNetworkAdvanced = (%+v, rb=%v, err=%v)", adv, rebootRec, err)
	}

	// 5. Time, Zone/DST & AutoReboot.
	tc, err := cam.GetTimeConfig(ctx)
	if err != nil || !tc.NTPEnable || tc.TimeZone != 7 {
		t.Fatalf("GetTimeConfig = (%+v, %v)", tc, err)
	}
	tz8 := 8
	zdst, err := cam.SetZoneAndDST(ctx, ZoneAndDSTUpdate{TimezoneIndex: &tz8, DSTEnabled: tpBoolPtr(true)})
	if err != nil || zdst.TimezoneIndex != 8 || !zdst.DSTEnabled {
		t.Fatalf("SetZoneAndDST = (%+v, %v)", zdst, err)
	}
	if err := cam.SetAutoReboot(ctx, dahua.AutoReboot{Enable: true, Day: 2, Hour: 4, Minute: 15}); err != nil {
		t.Fatalf("SetAutoReboot: %v", err)
	}
	ar, err := cam.GetAutoReboot(ctx)
	if err != nil || !ar.Enable || ar.Day != 2 || ar.Hour != 4 || ar.Minute != 15 {
		t.Fatalf("GetAutoReboot = (%+v, %v)", ar, err)
	}

	// 6. PTZ + Presets + ImouPTZExtras (Tapo lens_mask & target_track!).
	if err := cam.PTZMove(ctx, 0, "RightUp", 6, true); err != nil {
		t.Fatalf("PTZMove RightUp: %v", err)
	}
	if err := cam.PTZMove(ctx, 0, "RightUp", 6, false); err != nil {
		t.Fatalf("PTZMove Stop: %v", err)
	}
	if err := cam.PTZMove(ctx, 0, "SetPreset:3", 0, true); err != nil {
		t.Fatalf("PTZMove SetPreset:3: %v", err)
	}
	presets, err := cam.GetPTZPresets(ctx, 0)
	if err != nil || len(presets) != 3 {
		t.Fatalf("GetPTZPresets = (%+v, %v)", presets, err)
	}
	if err := cam.PTZMove(ctx, 0, "ClearPreset:3", 0, true); err != nil {
		t.Fatalf("PTZMove ClearPreset:3: %v", err)
	}
	if err := cam.PTZMove(ctx, 0, "BogusCmd", 4, true); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for bogus PTZ code, got %v", err)
	}

	extras, err := cam.GetImouPTZExtras(ctx, 0)
	if err != nil || !extras.SupportedLensMask || !extras.SupportedSmartTrack || extras.LensMask || !extras.SmartTrack {
		t.Fatalf("GetImouPTZExtras = (%+v, %v)", extras, err)
	}
	extras2, err := cam.SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{LensMask: tpBoolPtr(true), SmartTrack: tpBoolPtr(false)})
	if err != nil || !extras2.LensMask || extras2.SmartTrack {
		t.Fatalf("SetImouPTZExtras = (%+v, %v)", extras2, err)
	}

	// 7. SMD (People/Vehicle/Pet) & Active Deterrence (Siren/Spotlight).
	smd, err := cam.SetSMD(ctx, 0, SMDConfigUpdate{Human: tpBoolPtr(true), Vehicle: tpBoolPtr(true), Animal: tpBoolPtr(false), Sensitivity: tpStrPtr("Low")})
	if err != nil || !smd.Supported || !smd.Human || !smd.Vehicle || smd.Animal || smd.Sensitivity != "Low" {
		t.Fatalf("SetSMD = (%+v, %v)", smd, err)
	}
	det, err := cam.TriggerDeterrence(ctx, 0, "speaker", true)
	if err != nil || !det.SpeakerOn {
		t.Fatalf("TriggerDeterrence speaker = (%+v, %v)", det, err)
	}
	det2, err := cam.TriggerDeterrence(ctx, 0, "white_light", true)
	if err != nil || !det2.LightOn {
		t.Fatalf("TriggerDeterrence light = (%+v, %v)", det2, err)
	}

	// 8. Motion (18x22 grid) & Privacy Mask (704x576 <-> 0..10000) & Audio & Exceptions & Cloud & Security.
	partialGrid := makeUniformMotionGrid(18, 22, false)
	for r := 0; r < 9; r++ {
		for c := 0; c < 11; c++ {
			partialGrid[r][c] = true
		}
	}
	sens4 := 4
	mcfg, err := cam.SetMotionConfig(ctx, 0, MotionConfigUpdate{Sensitivity: &sens4, Grid: partialGrid})
	if err != nil || mcfg.Sensitivity != 4 || mcfg.FullScreen || mcfg.CellCount == 0 {
		t.Fatalf("SetMotionConfig = (%+v, %v)", mcfg, err)
	}
	if _, err := cam.SetMotionConfig(ctx, 0, MotionConfigUpdate{Grid: [][]bool{{true}, {true, false}}}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on jagged motion grid, got %v", err)
	}

	zones := []PrivacyMaskZone{{X: 70, Y: 58, W: 176, H: 144}}
	pm, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: tpBoolPtr(true), Zones: &zones})
	if err != nil || !pm.Enabled || len(pm.Zones) != 1 {
		t.Fatalf("SetPrivacyMask = (%+v, %v)", pm, err)
	}
	vol := 85
	aud, err := cam.SetHikAudio(ctx, 0, HikAudioUpdate{MainAudioCodec: tpStrPtr("G.711U"), MicVolume: &vol, SpeakerVolume: &vol})
	if err != nil || aud.MainAudioCodec != "G.711U" || aud.MicVolume != 85 || aud.SpeakerVolume != 85 {
		t.Fatalf("SetHikAudio = (%+v, %v)", aud, err)
	}
	exCfg, err := cam.SetExceptions(ctx, ExceptionsUpdate{Items: []ExceptionItem{{Key: "diskFull", AudibleWarning: true, NotifyCenter: true}}})
	if err != nil || len(exCfg.Items) != 1 || exCfg.Items[0].Key != "diskFull" {
		t.Fatalf("SetExceptions = (%+v, %v)", exCfg, err)
	}
	cloud, err := cam.GetEzvizCloud(ctx)
	if err != nil || cloud.CloudType != "tplink-cloud" || !cloud.Online || !cloud.DevBind {
		t.Fatalf("GetEzvizCloud = (%+v, %v)", cloud, err)
	}
	cloudJSON, _ := json.Marshal(cloud)
	if strings.Contains(string(cloudJSON), tpTestRedactedCloudVal) {
		t.Fatal("Cloud secret leaked in GetEzvizCloud!")
	}
	sec, err := cam.SetSecurityConfig(ctx, SecurityConfigUpdate{LoginLockEnabled: tpBoolPtr(true), SSHEnabled: tpBoolPtr(false), ONVIFEnabled: tpBoolPtr(true)})
	if err != nil || !sec.LoginLockEnabled || sec.SSHEnabled {
		t.Fatalf("SetSecurityConfig = (%+v, %v)", sec, err)
	}

	// 9. Storage, WorkMode, SMART HDD Health, RecordSchedule & FindRecordings.
	devs, err := cam.GetStorageInfo(ctx)
	if err != nil || len(devs) != 2 {
		t.Fatalf("GetStorageInfo = (%+v, %v)", devs, err)
	}
	if err := cam.SetStorageWorkMode(ctx, "hdd1", "ReadOnly"); err != nil {
		t.Fatalf("SetStorageWorkMode: %v", err)
	}
	if err := cam.FormatStorage(ctx, "1"); err != nil {
		t.Fatalf("FormatStorage: %v", err)
	}
	hdd, err := cam.GetHDDHealth(ctx)
	if err != nil || len(hdd) != 2 || hdd[0].Health != dahua.HDDHealthHealthy || hdd[1].Health != dahua.HDDHealthCritical {
		t.Fatalf("GetHDDHealth = (%+v, %v)", hdd, err)
	}
	sched, err := cam.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{Mode: tpStrPtr("event"), RecycleRecord: tpBoolPtr(false)})
	if err != nil || sched.Mode != "event" || sched.RecycleRecord {
		t.Fatalf("SetRecordSchedule = (%+v, %v)", sched, err)
	}
	recs, err := cam.FindRecordings(ctx, 0, time.Unix(1780290000, 0), time.Unix(1780299000, 0))
	if err != nil || len(recs) != 1 || recs[0].Duration != 3600 {
		t.Fatalf("FindRecordings = (%+v, %v)", recs, err)
	}

	// 10. Telemetry, Logs, Users, Backup/SafeRestore, Capabilities, Password Rotate & Reboot.
	tel, err := cam.GetSystemTelemetry(ctx)
	if err != nil || tel.CPUUsagePercent != 18 || tel.MemoryTotalMB != 256 || tel.UptimeSeconds != 86400 {
		t.Fatalf("GetSystemTelemetry = (%+v, %v)", tel, err)
	}
	logs, err := cam.QueryDeviceLogs(ctx, time.Time{}, time.Time{}, 50)
	if err != nil || len(logs) != 1 || logs[0].User != "admin" {
		t.Fatalf("QueryDeviceLogs = (%+v, %v)", logs, err)
	}
	us, err := cam.GetUsersAndSessions(ctx)
	if err != nil || len(us.Users) != 2 {
		t.Fatalf("GetUsersAndSessions = (%+v, %v)", us, err)
	}
	if err := cam.KickSession(ctx, 1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported from KickSession, got %v", err)
	}
	createReq := ManageUserRequest{Action: "create", Name: "op2", Group: "User"}
	createReq.Password = tpTestFixtureCred
	if err := cam.ManageUser(ctx, createReq); err != nil {
		t.Fatalf("ManageUser create: %v", err)
	}
	if err := cam.ManageUser(ctx, ManageUserRequest{Action: "delete", Name: "op2"}); err != nil {
		t.Fatalf("ManageUser delete: %v", err)
	}
	bkp, err := cam.ExportConfigBackup(ctx)
	if err != nil || bkp.SizeBytes == 0 || len(bkp.SHA256) != 64 {
		t.Fatalf("ExportConfigBackup = (%+v, %v)", bkp, err)
	}
	preserved, err := cam.RestoreConfigSafe(ctx, []string{"Users"})
	if err != nil || len(preserved) != 2 {
		t.Fatalf("RestoreConfigSafe = (%v, %v)", preserved, err)
	}
	caps, err := cam.GetDeviceCapabilities(ctx)
	if err != nil || caps.Vendor != "tplink" || !caps.SupportsImouLensMask || !caps.SupportsImouSmartTrack || !caps.SupportsSMD {
		t.Fatalf("GetDeviceCapabilities = (%+v, %v)", caps, err)
	}
	if err := cam.ChangePassword(ctx, tpTestAdminUser, tpTestRotatedCred); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if err := cam.Reboot(ctx); err != nil {
		t.Fatalf("Reboot after password rotate: %v", err)
	}
}

func TestTPLinkAdapterVIGINVRChmng(t *testing.T) {
	mock := newStatefulTapoV3Mock(true)
	srv := mock.start(t)
	cam := openTPTestCam(t, srv, tpTestAdminUser, tpTestFixtureCred, true)
	ctx := context.Background()

	live, err := cam.GetNVRChannelsLive(ctx)
	if err != nil || live.TotalChannels != 2 || live.ActiveChannels != 1 {
		t.Fatalf("GetNVRChannelsLive = (%+v, %v)", live, err)
	}
	rcs, err := cam.GetRemoteDevices(ctx)
	if err != nil || len(rcs) != 2 || rcs[0].Name != "Gate" {
		t.Fatalf("GetRemoteDevices = (%+v, %v)", rcs, err)
	}
	disc, err := cam.DiscoverNVRCameras(ctx, "192.168.1.100", "192.168.1.150", 5)
	if err != nil || len(disc) != 1 || disc[0].IP != "192.168.1.120" {
		t.Fatalf("DiscoverNVRCameras filtered = (%+v, %v)", disc, err)
	}
	addReq := NVRChannelManageRequest{Action: "add", Channel: 2, Name: "Garage", IP: "192.168.1.120", Port: 443, Protocol: "VIGI", Username: "admin"}
	addReq.Password = tpTestIPCCred
	if err := cam.ManageNVRChannel(ctx, addReq); err != nil {
		t.Fatalf("ManageNVRChannel add: %v", err)
	}
	if err := cam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "delete", Channel: 2}); err != nil {
		t.Fatalf("ManageNVRChannel delete: %v", err)
	}
	if err := cam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "add", Channel: 3, IP: "bad-ip"}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on bad NVR channel IP, got %v", err)
	}
}

func TestTPLinkAdapterPlane2ONVIFFallback(t *testing.T) {
	// Plane 1 rejects credentials with -40401 (Camera Account cannot access Tapo cloud stok).
	stokSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"error_code": -40401})
	}))
	t.Cleanup(stokSrv.Close)

	// Plane 2 built-in ONVIF SOAP server.
	var onvifSrv *httptest.Server
	onvifSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/snap.jpg" {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(makeTPTestJPEG())
			return
		}
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(body, "GetSystemDateAndTime"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>NTP</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings><tt:TimeZone><tt:TZ>ICT-7</tt:TZ></tt:TimeZone><tt:UTCDateTime><tt:Time><tt:Hour>10</tt:Hour><tt:Minute>0</tt:Minute><tt:Second>0</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>6</tt:Month><tt:Day>1</tt:Day></tt:Date></tt:UTCDateTime><tt:LocalDateTime><tt:Time><tt:Hour>17</tt:Hour><tt:Minute>0</tt:Minute><tt:Second>0</tt:Second></tt:Time><tt:Date><tt:Year>2026</tt:Year><tt:Month>6</tt:Month><tt:Day>1</tt:Day></tt:Date></tt:LocalDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetDeviceInformation"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetDeviceInformationResponse><tds:Manufacturer>TP-Link</tds:Manufacturer><tds:Model>Tapo C200</tds:Model><tds:FirmwareVersion>1.3.12</tds:FirmwareVersion><tds:SerialNumber>TAPO-ONVIF-200</tds:SerialNumber><tds:HardwareId>3.0</tds:HardwareId></tds:GetDeviceInformationResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetServices"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetServicesResponse><tds:Service><tds:Namespace>http://www.onvif.org/ver10/media/wsdl</tds:Namespace><tds:XAddr>` + onvifSrv.URL + `/onvif/service</tds:XAddr></tds:Service><tds:Service><tds:Namespace>http://www.onvif.org/ver20/ptz/wsdl</tds:Namespace><tds:XAddr>` + onvifSrv.URL + `/onvif/service</tds:XAddr></tds:Service></tds:GetServicesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetProfiles"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><trt:GetProfilesResponse><trt:Profiles token="p1"><tt:Name>main</tt:Name><tt:VideoSourceConfiguration><tt:SourceToken>vs1</tt:SourceToken></tt:VideoSourceConfiguration><tt:VideoEncoderConfiguration token="ve1"><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>1920</tt:Width><tt:Height>1080</tt:Height></tt:Resolution><tt:RateControl><tt:FrameRateLimit>15</tt:FrameRateLimit><tt:BitrateLimit>1024</tt:BitrateLimit></tt:RateControl></tt:VideoEncoderConfiguration></trt:Profiles></trt:GetProfilesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetSnapshotUri"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><trt:GetSnapshotUriResponse><trt:MediaUri><tt:Uri>` + onvifSrv.URL + `/snap.jpg</tt:Uri></trt:MediaUri></trt:GetSnapshotUriResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetPresets"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tptz:GetPresetsResponse><tptz:Preset token="1"><tt:Name>Door</tt:Name></tptz:Preset></tptz:GetPresetsResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetUsers"):
			_, _ = w.Write([]byte(`<s:Envelope><s:Body><tds:GetUsersResponse><tds:User><tt:Username>camacct</tt:Username><tt:UserLevel>Administrator</tt:UserLevel></tds:User></tds:GetUsersResponse></s:Body></s:Envelope>`))
		default:
			_, _ = w.Write([]byte(`<s:Envelope><s:Body/></s:Envelope>`))
		}
	}))
	t.Cleanup(onvifSrv.Close)

	_, onvifPort := tpHostPort(t, onvifSrv)
	cam := openTPTestCam(t, stokSrv, tpTestONVIFUser, tpTestFixtureCred, false)
	cam.client.SetONVIFPort(onvifPort)
	ctx := context.Background()

	sn, err := cam.GetSerialNumber(ctx)
	if err != nil || sn != "TAPO-ONVIF-200" {
		t.Fatalf("ONVIF fallback GetSerialNumber = (%q, %v)", sn, err)
	}
	if !cam.client.IsONVIFOnly() {
		t.Fatal("expected IsONVIFOnly() == true after Plane 1 -40401 fallback")
	}
	tel, err := cam.GetSystemTelemetry(ctx)
	if err != nil || !tel.AuthorityLimited || tel.DeviceType != "Tapo C200" {
		t.Fatalf("ONVIF fallback GetSystemTelemetry = (%+v, %v)", tel, err)
	}
	jpg, err := cam.Snapshot(ctx, 0, 0)
	if err != nil || len(jpg) != 256 {
		t.Fatalf("ONVIF fallback Snapshot: len=%d err=%v", len(jpg), err)
	}
	presets, err := cam.GetPTZPresets(ctx, 0)
	if err != nil || len(presets) != 1 || presets[0].Name != "Door" {
		t.Fatalf("ONVIF fallback GetPTZPresets = (%+v, %v)", presets, err)
	}
	if _, err := cam.GetImouPTZExtras(ctx, 0); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for lens_mask/target_track on Plane 2 ONVIF, got %v", err)
	}
	if _, err := cam.GetStorageInfo(ctx); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied for storage on Plane 2 ONVIF, got %v", err)
	}
}

func tpBoolPtr(v bool) *bool    { return &v }
func tpStrPtr(v string) *string { return &v }

func TestTPLinkLinkedNVRIPCIgnoresNVRChannel(t *testing.T) {
	mock := newStatefulTapoV3Mock(false)
	srv := mock.start(t)
	h, p := tpHostPort(t, srv)
	dev := config.Device{
		ID:         "tplink-linked-ipc",
		Name:       "Linked Tapo IPC",
		Vendor:     config.VendorTPLink,
		Host:       h,
		Port:       p,
		Username:   tpTestAdminUser,
		NVRID:      "192.168.1.138:80",
		NVRChannel: 4,
	}
	dev.Password = tpTestFixtureCred

	rawCam, err := openTPLink(context.Background(), dev, 5*time.Second)
	if err != nil {
		t.Fatalf("openTPLink: %v", err)
	}
	defer rawCam.Close()
	cam := rawCam.(*tplinkCamera)
	ctx := context.Background()

	if cam.client.IsNVR() {
		t.Fatal("linked IPC must NOT set IsNVR on tplink client")
	}
	if got := cam.resolveChannel(0); got != 0 {
		t.Fatalf("linked IPC resolveChannel(0) = %d, want 0", got)
	}
	streams, err := cam.Probe(ctx)
	if err != nil || len(streams) == 0 || streams[0].Channel != 1 {
		t.Fatalf("linked IPC Probe = (%+v, %v), want channel 1 streams", streams, err)
	}

	// Direct NVR sub-channel entry (NVRID == "", NVRChannel == 4) still targets channel 3.
	direct := &tplinkCamera{device: config.Device{NVRChannel: 4}}
	if got := direct.resolveChannel(0); got != 3 {
		t.Fatalf("direct NVR sub-channel resolveChannel(0) = %d, want 3", got)
	}
}

func TestTPLinkPrivacyMask_SilentIgnoreRescue_EdgeScaling_And_TapoONVIFPlane2(t *testing.T) {
	ctx := context.Background()

	// 1. Edge scaling: 9995+5=10000 never overflows 704x576 or drops thin edge zones.
	edge := tplinkRectToCanon(9995, 9995, 5, 5)
	if edge.X+edge.W > 704 || edge.Y+edge.H > 576 || edge.W < 1 || edge.H < 1 {
		t.Fatalf("tplinkRectToCanon edge overflow: %+v", edge)
	}

	// 2. Plane 1 stok firmware that returns error_code=0 on method="set" while silently
	// ignoring inline region_info edits -> read-back detects mismatch and runs del_regions + add_regions!
	t.Run("Stok_SilentIgnore_DelAddRescue_And_Native10000", func(t *testing.T) {
		var (
			mu       sync.Mutex
			enabled  = "on"
			regs     = []map[string]any{{"id": "reg_old", "x_coor": "0", "y_coor": "0", "width": "2500", "height": "2500"}}
			delCount int
			addCount int
		)
		srv := newMockTPLinkCoverOnlyV3(t, func(req map[string]any) map[string]any {
			method, _ := req["method"].(string)
			cov, _ := req["cover"].(map[string]any)
			if cov == nil {
				return map[string]any{"error_code": 0}
			}
			mu.Lock()
			defer mu.Unlock()
			switch method {
			case "get":
				cp := append([]map[string]any(nil), regs...)
				return map[string]any{
					"error_code": 0,
					"cover":      map[string]any{"cover": map[string]any{"enabled": enabled}, "region_info": cp},
				}
			case "set":
				// Apply cover.enabled ONLY; silently ignore region_info!
				if c, ok := cov["cover"].(map[string]any); ok {
					if en, ok := c["enabled"].(string); ok {
						enabled = en
					}
				}
				return map[string]any{"error_code": 0}
			case "do":
				if dr, ok := cov["del_regions"].(map[string]any); ok {
					delCount++
					if ids, ok := dr["region_info"].([]any); ok {
						kill := make(map[string]bool)
						for _, v := range ids {
							if s, ok := v.(string); ok {
								kill[s] = true
							}
						}
						var kept []map[string]any
						for _, r := range regs {
							if id, _ := r["id"].(string); !kill[id] {
								kept = append(kept, r)
							}
						}
						regs = kept
					}
				}
				if ar, ok := cov["add_regions"].(map[string]any); ok {
					addCount++
					if list, ok := ar["region_info"].([]any); ok {
						for _, raw := range list {
							if rm, ok := raw.(map[string]any); ok {
								regs = append(regs, rm)
							}
						}
					}
				}
				return map[string]any{"error_code": 0}
			}
			return map[string]any{"error_code": 0}
		})
		cam := openTPTestCam(t, srv, tpTestAdminUser, tpTestFixtureCred, false)

		// Toggle enabled=false without Zones preserves existing region.
		pmOff, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: tpBoolPtr(false)})
		if err != nil || pmOff.Enabled || len(pmOff.Zones) != 1 {
			t.Fatalf("toggle off = (%+v, %v)", pmOff, err)
		}

		// Replace with new native 0..10000 zone -> silent-ignore rescue runs del_regions + add_regions!
		nat := []PrivacyMaskZone{{X: 5000, Y: 5000, W: 2500, H: 2500}}
		pmNew, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: tpBoolPtr(true), Zones: &nat})
		if err != nil || !pmNew.Enabled || len(pmNew.Zones) != 1 || pmNew.Zones[0] != (PrivacyMaskZone{X: 352, Y: 288, W: 176, H: 144}) {
			t.Fatalf("silent-ignore rescue = (%+v, %v)", pmNew, err)
		}
		mu.Lock()
		dc, ac := delCount, addCount
		mu.Unlock()
		if dc != 1 || ac != 1 {
			t.Fatalf("expected delCount=1 addCount=1, got del=%d add=%d", dc, ac)
		}

		// Clear all zones -> del_regions removes remaining zone!
		empty := []PrivacyMaskZone{}
		pmCleared, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: tpBoolPtr(false), Zones: &empty})
		if err != nil || pmCleared.Enabled || len(pmCleared.Zones) != 0 {
			t.Fatalf("clear zones = (%+v, %v)", pmCleared, err)
		}
	})

	// 3. Plane 2 Tapo :2020 ONVIF Media2 fallback (shared Y-axis top-left <-> [-1..1] math!).
	t.Run("Tapo_ONVIF_Plane2_Media2_YAxis", func(t *testing.T) {
		stokReject := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"error_code":-40401}`))
		}))
		t.Cleanup(stokReject.Close)

		type wireMask struct {
			tok, cfg, typ string
			en            bool
			pts           []struct {
				X float64 `xml:"x,attr"`
				Y float64 `xml:"y,attr"`
			}
		}
		var (
			mu    sync.Mutex
			masks []wireMask
			seq   = 1
		)
		onvifSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			txt := string(raw)
			w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case strings.Contains(txt, "GetSystemDateAndTime"):
				now := time.Now().UTC()
				fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime><tt:DateTimeType>Manual</tt:DateTimeType><tt:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tt:UTCDateTime></tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse></s:Body></s:Envelope>`,
					now.Hour(), now.Minute(), now.Second(), now.Year(), int(now.Month()), now.Day())
			case strings.Contains(txt, "GetServices"):
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetServicesResponse>` +
					`<tds:Service><tds:Namespace>http://www.onvif.org/ver10/device/wsdl</tds:Namespace><tds:XAddr>http://192.168.1.90:2020/onvif/device_service</tds:XAddr></tds:Service>` +
					`<tds:Service><tds:Namespace>http://www.onvif.org/ver20/media/wsdl</tds:Namespace><tds:XAddr>http://192.168.1.90:2020/onvif/Media2</tds:XAddr><tds:Capabilities><tr2:Capabilities Mask="true" MaxMasks="4"/></tds:Capabilities></tds:Service>` +
					`</tds:GetServicesResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetDeviceInformation"):
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetDeviceInformationResponse><tds:Manufacturer>TP-Link</tds:Manufacturer><tds:Model>Tapo C320WS</tds:Model><tds:SerialNumber>TAPO-PM-320</tds:SerialNumber></tds:GetDeviceInformationResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetProfiles"):
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:GetProfilesResponse><tr2:Profiles token="p1"><tr2:Configurations><tr2:VideoSource token="vsc1"><tt:SourceToken>vs1</tt:SourceToken></tr2:VideoSource><tr2:VideoEncoder token="ve1"><tt:Encoding>H264</tt:Encoding><tt:Resolution><tt:Width>2560</tt:Width><tt:Height>1440</tt:Height></tt:Resolution></tr2:VideoEncoder></tr2:Configurations></tr2:Profiles></tr2:GetProfilesResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetMaskOptions"):
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:GetMaskOptionsResponse><tr2:Options MaxMasks="4"><tr2:Types>Color</tr2:Types></tr2:Options></tr2:GetMaskOptionsResponse></s:Body></s:Envelope>`))
			case strings.Contains(txt, "GetMasks"):
				var b strings.Builder
				b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:GetMasksResponse>`)
				for _, m := range masks {
					fmt.Fprintf(&b, `<tr2:Masks token="%s"><tr2:ConfigurationToken>%s</tr2:ConfigurationToken><tr2:Polygon>`, m.tok, m.cfg)
					for _, p := range m.pts {
						fmt.Fprintf(&b, `<tt:Point x="%v" y="%v"/>`, p.X, p.Y)
					}
					fmt.Fprintf(&b, `</tr2:Polygon><tr2:Type>%s</tr2:Type><tr2:Enabled>%t</tr2:Enabled></tr2:Masks>`, m.typ, m.en)
				}
				b.WriteString(`</tr2:GetMasksResponse></s:Body></s:Envelope>`)
				_, _ = w.Write([]byte(b.String()))
			case strings.Contains(txt, "CreateMask"):
				var env struct {
					Body struct {
						Create struct {
							Mask struct {
								Cfg     string `xml:"ConfigurationToken"`
								Type    string `xml:"Type"`
								Enabled bool   `xml:"Enabled"`
								Poly    struct {
									Pts []struct {
										X float64 `xml:"x,attr"`
										Y float64 `xml:"y,attr"`
									} `xml:"Point"`
								} `xml:"Polygon"`
							} `xml:"Mask"`
						} `xml:"CreateMask"`
					} `xml:"Body"`
				}
				_ = xml.Unmarshal(raw, &env)
				m := env.Body.Create.Mask
				tok := fmt.Sprintf("tp%d", seq)
				seq++
				masks = append(masks, wireMask{tok: tok, cfg: m.Cfg, typ: m.Type, en: m.Enabled, pts: m.Poly.Pts})
				fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:CreateMaskResponse><tr2:Token>%s</tr2:Token></tr2:CreateMaskResponse></s:Body></s:Envelope>`, tok)
			case strings.Contains(txt, "ModifyMask"):
				var env struct {
					Body struct {
						Mod struct {
							Mask struct {
								Token   string `xml:"token,attr"`
								Cfg     string `xml:"ConfigurationToken"`
								Type    string `xml:"Type"`
								Enabled bool   `xml:"Enabled"`
								Poly    struct {
									Pts []struct {
										X float64 `xml:"x,attr"`
										Y float64 `xml:"y,attr"`
									} `xml:"Point"`
								} `xml:"Polygon"`
							} `xml:"Mask"`
						} `xml:"ModifyMask"`
					} `xml:"Body"`
				}
				_ = xml.Unmarshal(raw, &env)
				m := env.Body.Mod.Mask
				for i := range masks {
					if masks[i].tok == m.Token {
						masks[i].cfg = m.Cfg
						masks[i].typ = m.Type
						masks[i].en = m.Enabled
						masks[i].pts = m.Poly.Pts
					}
				}
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:ModifyMaskResponse/></s:Body></s:Envelope>`))
			case strings.Contains(txt, "DeleteMask"):
				masks = nil
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tr2:DeleteMaskResponse/></s:Body></s:Envelope>`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(onvifSrv.Close)

		_, onvifPort := tpHostPort(t, onvifSrv)
		cam := openTPTestCam(t, stokReject, tpTestONVIFUser, tpTestFixtureCred, false)
		cam.client.SetONVIFPort(onvifPort)

		caps, err := cam.GetDeviceCapabilities(ctx)
		if err != nil || !caps.HasPrivacyMask {
			t.Fatalf("Tapo Plane 2 caps = (%+v, %v), want HasPrivacyMask=true", caps, err)
		}

		// Save bottom-right zone {528, 432, 176, 144} -> ONVIF X=[0.5..1.0], Y=[-0.5..-1.0] (-1 is BOTTOM!).
		br := []PrivacyMaskZone{{X: 528, Y: 432, W: 176, H: 144}}
		pm, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: tpBoolPtr(true), Zones: &br})
		if err != nil || !pm.Enabled || len(pm.Zones) != 1 || pm.Zones[0] != br[0] {
			t.Fatalf("Tapo Plane 2 SetPrivacyMask = (%+v, %v)", pm, err)
		}
		mu.Lock()
		if len(masks) != 1 || math.Abs(masks[0].pts[0].Y-(-0.5)) > 0.002 || math.Abs(masks[0].pts[2].Y-(-1.0)) > 0.002 {
			mu.Unlock()
			t.Fatalf("Tapo Plane 2 ONVIF Y-axis wrong (bottom-right must be -0.5..-1.0): %+v", masks)
		}
		mu.Unlock()

		// Toggle off preserves geometry; clear deletes mask.
		pmOff, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: tpBoolPtr(false)})
		if err != nil || pmOff.Enabled || len(pmOff.Zones) != 1 {
			t.Fatalf("Tapo Plane 2 toggle off = (%+v, %v)", pmOff, err)
		}
		empty := []PrivacyMaskZone{}
		pmClr, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Enabled: tpBoolPtr(false), Zones: &empty})
		if err != nil || pmClr.Enabled || len(pmClr.Zones) != 0 {
			t.Fatalf("Tapo Plane 2 clear = (%+v, %v)", pmClr, err)
		}
	})
}

func newMockTPLinkCoverOnlyV3(t *testing.T, handler func(req map[string]any) map[string]any) *httptest.Server {
	t.Helper()
	var (
		mu    sync.Mutex
		nonce = "cover99"
		stok  = "covstok"
		lsk   []byte
		ivb   []byte
	)
	hashedPwd := tplink.HashPasswordSHA256(tpTestFixtureCred)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		if m, _ := req["method"].(string); m == "login" {
			params, _ := req["params"].(map[string]any)
			cnonce, _ := params["cnonce"].(string)
			if _, ok := params["digest_passwd"]; !ok {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error_code": -40413,
					"result":     map[string]any{"data": map[string]any{"nonce": nonce, "encrypt_type": []string{"3"}}},
				})
				return
			}
			lsk, ivb = tplink.DeriveSessionKeysV3(hashedPwd, cnonce, nonce)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error_code": 0,
				"result":     map[string]any{"stok": stok, "start_seq": 1},
			})
			return
		}
		if m, _ := req["method"].(string); m == "securePassthrough" {
			params, _ := req["params"].(map[string]any)
			encReq, _ := params["request"].(string)
			plain, err := tplink.DecryptAES128CBCBase64(lsk, ivb, encReq)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var inner map[string]any
			_ = json.Unmarshal(plain, &inner)
			respObj := handler(inner)
			respPlain, _ := json.Marshal(respObj)
			encResp, _ := tplink.EncryptAES128CBCBase64(lsk, ivb, respPlain)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error_code": 0,
				"result":     map[string]any{"response": encResp},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(handler(req))
	}))
	t.Cleanup(srv.Close)
	return srv
}
