package camera

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
)

const (
	testRSFixtureUser = "admin"
	testRSFixtureAuth = "RsFixtureAuth#2026"
	testRSNewAuth     = "RsRotatedAuth#2026"
	testRSUserAuth    = "RsOperatorAuth#2026"
	testRSIPCAuth     = "RsIpcChanAuth#2026"
)

type raysharpMockProfile struct {
	mu                sync.Mutex
	isIPC             bool
	server            *httptest.Server
	host              string
	port              int
	saltB64URL        string
	serverPubPrefixed string

	// Mutable state
	recordCfg           map[string]map[string]any
	recordSched         map[string]map[string]any
	diskOverwrite       string
	diskTypeByID        map[int]string
	audioCfg            map[string]map[string]any
	mainAudio           bool
	subAudio            bool
	sirenSwitch         bool
	osdCfg              map[string]map[string]any
	videoCover          map[string]map[string]any
	motionCfg           map[string]any
	motionLinkage       map[string]any
	hvCfg               map[string]any
	exceptions          map[string]map[string]any
	p2pSwitch           bool
	netPorts            []map[string]any
	httpsEnable         bool
	rtspEnable          bool
	rtspCheckFlag       bool
	deviceName          string
	streamEncrypt       []string
	ipFilterEnable      bool
	onvifEnable         bool
	timeZone            string
	dstCfg              map[string]any
	floodlightOn        bool
	audioAlarmOn        bool
	privacyProtection   bool
	smartTrackOn        bool
	hasSmartTrack       bool
	ipChannels          map[string]map[string]any
	users               map[string]map[string]any
	backupBytes         []byte
	lastResetFactory    string
	lastFormatReq       map[string]any
	userRangeTouched    bool
	ipChannelGetTouched bool
}

func startRaysharpMockServer(t *testing.T, isIPC bool) *raysharpMockProfile {
	t.Helper()
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("x25519 keygen: %v", err)
	}
	salt := make([]byte, 32)
	for i := range salt {
		salt[i] = byte(0x30 + i)
	}

	reg := make([]int, 1600)
	for i := 0; i < 30*44; i++ {
		reg[i] = 1
	}

	motionData := map[string]any{
		"switch":         true,
		"sensitivity":    5,
		"mbrow":          30,
		"mbcol":          44,
		"region_setting": reg,
	}
	if !isIPC {
		// NVR exposes SMD inside MotionDetection
		motionData["smart_motion_detection"] = true
		motionData["target_type"] = []string{"Pedestrian", "Vehicle"}
	}

	m := &raysharpMockProfile{
		isIPC:             isIPC,
		saltB64URL:        base64.URLEncoding.EncodeToString(salt),
		serverPubPrefixed: "0" + base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
		recordCfg: map[string]map[string]any{
			"CH1": {"record_switch": true, "stream_mode": "Mainstream", "prerecord": true, "redundancy": false, "pack_time": 30},
			"CH2": {"record_switch": false, "stream_mode": "Mainstream", "prerecord": false, "redundancy": false, "pack_time": 30},
		},
		recordSched: map[string]map[string]any{
			"CH1": {
				"category": []map[string]any{
					{
						"schedule_type": "Normal",
						"schedule_list": []map[string]any{
							{"enable": true, "weekday": []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}, "start_time": 0, "end_time": 1440},
						},
					},
				},
			},
			"CH2": {"category": []map[string]any{}},
		},
		diskOverwrite: "Auto",
		diskTypeByID:  map[int]string{1: "ReadAndWriteDisk"},
		audioCfg: map[string]map[string]any{
			"CH1": {"audio_type": "G711A", "in_volume": 8, "out_volume": 7, "audio_in": "Mic By Camera", "noise_reduction": true},
		},
		mainAudio:   true,
		subAudio:    false,
		sirenSwitch: true,
		osdCfg: map[string]map[string]any{
			"CH1": {
				"status": "Online",
				"name":   map[string]any{"show": true, "text": "Gate 01", "pos": map[string]any{"x": 290, "y": 10}},
				"alarm":  map[string]any{"show": false, "text": "", "pos": map[string]any{"x": 0, "y": 50}},
				"datetime": map[string]any{
					"show":        true,
					"date_format": "YYYY-MM-DD",
					"time_format": 24,
					"pos":         map[string]any{"x": 390, "y": 10},
				},
			},
		},
		videoCover: map[string]map[string]any{
			"CH1": {
				"privacy_zone_enable": true,
				"zone_info": []map[string]any{
					{"zone_no": 1, "zone_enable": true, "rect": map[string]any{"left": 10, "top": 20, "width": 100, "height": 80}},
					{"zone_no": 2, "zone_enable": false, "rect": map[string]any{"left": 0, "top": 0, "width": 0, "height": 0}},
					{"zone_no": 3, "zone_enable": false, "rect": map[string]any{"left": 0, "top": 0, "width": 0, "height": 0}},
					{"zone_no": 4, "zone_enable": false, "rect": map[string]any{"left": 0, "top": 0, "width": 0, "height": 0}},
				},
			},
		},
		motionCfg: motionData,
		motionLinkage: map[string]any{
			"record_enable":  true,
			"show_message":   true,
			"buzzer":         "10",
			"send_email":     false,
			"http_listening": true,
			"siren":          false,
		},
		hvCfg: map[string]any{
			"switch":         true,
			"sensitivity":    70,
			"detection_type": []string{"Pedestrian", "Motor Vehicle"},
		},
		exceptions: map[string]map[string]any{
			"disk_error":       {"switch": true, "buzzer": "10", "alarm_out": []string{"Local->1"}, "show_message": true, "send_email": false},
			"no_space_on_disk": {"switch": true, "buzzer": "0", "alarm_out": []string{}, "show_message": true, "send_email": true},
			"video_loss":       {"switch": false, "buzzer": "0", "alarm_out": []string{}, "show_message": false, "send_email": false},
			"fan_abnormal":     {"switch": true, "buzzer": "20", "alarm_out": []string{}, "show_message": true, "send_email": false},
		},
		p2pSwitch: true,
		netPorts: []map[string]any{
			{"service": "Web", "protocol": "TCP", "internal_port": 80, "external_port": 8080, "upnp_status": "Active", "maping_strategy": "Auto", "upnp": true},
			{"service": "Rtsp", "protocol": "TCP", "internal_port": 554, "external_port": 554, "upnp_status": "Active", "maping_strategy": "Auto", "upnp": true},
			{"service": "Https", "protocol": "TCP", "internal_port": 443, "external_port": 443, "upnp_status": "Inactive", "maping_strategy": "Auto", "upnp": false},
			{"service": "Client", "protocol": "TCP", "internal_port": 19102, "external_port": 19102, "upnp_status": "Inactive", "maping_strategy": "Auto", "upnp": false},
		},
		httpsEnable:       true,
		rtspEnable:        true,
		rtspCheckFlag:     true,
		deviceName:        "Raysharp-N10256N",
		streamEncrypt:     []string{"RTSP"},
		ipFilterEnable:    false,
		onvifEnable:       false,
		timeZone:          "GMT+07:00",
		dstCfg:            map[string]any{"dst_enable": false, "time_offset": 1, "dst_mode": "Week", "start_month": "Mar", "start_week": "2nd", "start_weekday": "Sun", "start_hour": "02:00:00", "end_month": "Nov", "end_week": "1st", "end_weekday": "Sun", "end_hour": "02:00:00"},
		floodlightOn:      false,
		audioAlarmOn:      false,
		privacyProtection: false,
		smartTrackOn:      false,
		hasSmartTrack:     !isIPC,
		ipChannels: map[string]map[string]any{
			"CH1": {"state": "Online", "ip_address": "192.168.001.010", "port": 80, "forward_port": 65001, "protocol": "Private", "channel_name": "AI IPC 3K", "username": "admin", "device_type": "6M019A", "poe": true},
			"CH2": {"state": "Offline", "ip_address": "192.168.001.012", "port": 80, "forward_port": 65002, "protocol": "Onvif", "channel_name": "Gate Cam", "username": "admin", "device_type": "IPC"},
			"CH3": {"state": "NotConfigured", "ip_address": "000.000.000.000", "port": 80},
		},
		users: map[string]map[string]any{
			"ADMIN": {"user_name": "admin", "user_enable": true, "show_user": true, "user_type": "Admin"},
			"USER1": {"user_name": "", "user_enable": false, "show_user": false, "user_type": "User"},
			"USER2": {"user_name": "guard01", "user_enable": true, "show_user": true, "user_type": "User"},
		},
		backupBytes: []byte("RAYSHARP-CONFIG-BACKUP-RAW-BYTES-DO-NOT-EXPOSE"),
	}
	if isIPC {
		m.deviceName = "Raysharp-IPC-3K"
	}

	m.server = httptest.NewServer(http.HandlerFunc(m.serveHTTP))
	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(m.server.URL, "http://"))
	port, _ := strconv.Atoi(portStr)
	m.host = host
	m.port = port
	return m
}

func (m *raysharpMockProfile) Close() { m.server.Close() }

func (m *raysharpMockProfile) openCamera() *raysharpCamera {
	dev := config.Device{
		ID:       "rs-test",
		Name:     m.deviceName,
		Vendor:   config.VendorRaysharp,
		Host:     m.host,
		Port:     m.port,
		Username: testRSFixtureUser,
		Password: testRSFixtureAuth,
		IsNVR:    !m.isIPC,
	}
	cl := raysharp.New(m.host, m.port, testRSFixtureUser, testRSFixtureAuth, 5*time.Second)
	return &raysharpCamera{client: cl, device: dev, timeout: 5 * time.Second}
}

func (m *raysharpMockProfile) serveHTTP(w http.ResponseWriter, r *http.Request) {
	var env struct {
		Version string         `json:"version"`
		Data    map[string]any `json:"data"`
	}
	_ = json.NewDecoder(r.Body).Decode(&env)

	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/API/Web/Login" {
		w.Header().Set("Set-Cookie", "session_80=mock-rs-cookie;HttpOnly;path=/")
		w.Header().Set("X-csrftoken", "mock-rs-csrf")
		devType := "N10256-16HDD"
		if m.isIPC {
			devType = "IPC"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "device_type": devType, "data": map[string]any{}})
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	notFound := func() {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"version":"1.0","error_code":"not_found"}`))
	}

	switch r.URL.Path {
	case "/API/Web/Logout":
		_, _ = w.Write([]byte(`{"result":"success"}`))

	case "/API/Maintenance/TransKey/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"Key_lists": []map[string]any{
					{"type": "base_salt", "seq": 101, "iter": 10086, "key": m.saltB64URL},
					{"type": "base_x_public", "seq": 102, "key": m.serverPubPrefixed},
				},
			},
		})

	case "/API/SystemInfo/Base/Get":
		p2p := "9EHTWW5RGGNJL76Z111A"
		devType := "N10256N"
		hw := "2M023"
		sw := "VC1.3.0-260212"
		if m.isIPC {
			p2p = "4H3GSGDS6M7HPYPT111A"
			devType = "IP Camera"
			hw = "6M019A"
			sw = "VC31.35.1.3.6-260302"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"device_name":      m.deviceName,
				"device_type":      devType,
				"hardware_version": hw,
				"software_version": sw,
				"mac_address":      "38-24-F1-15-D0-16",
				"p2p_id":           p2p,
				"qrcode_str":       "SECRET-QR-DO-NOT-LEAK",
				"network_state":    "Online",
			},
		})

	case "/API/SystemInfo/Network/Get":
		if m.isIPC {
			notFound()
			return
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{"bandwidth":{"total_bandwidth":512,"used_bandwidth":48}}}`))

	case "/API/SystemInfo/Channel/Get":
		_, _ = w.Write([]byte(`{"result":"success","data":{"channel_info":{"CH1":{"bitrate":3072,"status":"Online","video_standard":"PAL"},"CH2":{"bitrate":0,"status":"Offline"}}}}`))

	case "/API/SystemInfo/Record/Get":
		_, _ = w.Write([]byte(`{"result":"success","data":{"channel_info":{"CH1":{"record_state":"Normal","recording":true,"bitrate":3072},"CH2":{"record_state":"Off","recording":false}}}}`))

	case "/API/Login/DeviceInfo/Get":
		chNum := 256
		devType := "N10256N"
		if m.isIPC {
			chNum = 1
			devType = "IPC"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"device_type":         devType,
				"channel_num":         chNum,
				"encode_type_ability": []string{"H.264", "H.265", "H.265+"},
				"ptz_ability":         true,
				"password_enc":        true,
			},
		})

	case "/API/Login/ChannelInfo/Get":
		items := []map[string]any{
			{
				"channel":             "CH1",
				"connect_status":      "Online",
				"channel_name":        "AI IPC 3K",
				"ability":             []string{"Ptz", "Floodlight", "AudioAlarm", "Cover", "PrivacyProtection"},
				"intelligent_ability": []string{"FD", "PVD", "LCD", "Intrusion"},
			},
		}
		if !m.isIPC {
			items = append(items, map[string]any{
				"channel":        "CH2",
				"connect_status": "Offline",
				"channel_name":   "Gate Cam",
				"ability":        []string{"Cover"},
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data":   map[string]any{"channel_param": map[string]any{"items": items}},
		})

	case "/API/Login/DevicePage/Get":
		dp := map[string]any{"videocover": true}
		if !m.isIPC {
			dp["exception"] = true
			dp["ipchannel"] = true
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": dp})

	case "/API/RecordConfig/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"channel_info": m.recordCfg}})

	case "/API/RecordConfig/Set":
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			for k, v := range ci {
				if vm, ok := v.(map[string]any); ok {
					m.recordCfg[k] = vm
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/Schedules/Record/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"channel_info": m.recordSched}})

	case "/API/Schedules/Record/Set":
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			for k, v := range ci {
				if vm, ok := v.(map[string]any); ok {
					m.recordSched[k] = vm
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/StorageConfig/Disk/Get":
		devType := "Normal"
		model := "ST4000VX016"
		total := 3815447
		free := 2000000
		if m.isIPC {
			devType = "Sd"
			model = "SanDisk-64G"
			total = 61440
			free = 30000
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"over_write":      m.diskOverwrite,
				"hdd_format_type": "AllHddData",
				"disk_info": []map[string]any{
					{
						"id": 1, "display_id": "1", "slot_no": 1,
						"model": model, "serial_no": "SN-DISK-01", "firmware": "FW01",
						"device_type": devType, "status": "Normal",
						"total_size": total, "free_size": free,
						"disk_type": m.diskTypeByID[1], "format_enable": true,
					},
				},
			},
		})

	case "/API/StorageConfig/Disk/Set":
		if ow, ok := env.Data["over_write"].(string); ok {
			m.diskOverwrite = ow
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/StorageConfig/Disk/Control":
		if info, ok := env.Data["Info"].(map[string]any); ok {
			id := int(info["id"].(float64))
			dt, _ := info["disk_type"].(string)
			m.diskTypeByID[id] = dt
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/StorageConfig/Disk/Format":
		m.lastFormatReq = env.Data
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/StreamConfig/MainStream/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"channel_info": map[string]any{
					"CH1": map[string]any{"resolution": "2880 x 1620", "fps": 25, "bitrate": 3072, "video_encode_type": "H.265", "audio": m.mainAudio},
				},
			},
		})

	case "/API/StreamConfig/MainStream/Set":
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			if ch1, ok := ci["CH1"].(map[string]any); ok {
				if a, ok := ch1["audio"].(bool); ok {
					m.mainAudio = a
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/StreamConfig/MainStream/Range":
		_, _ = w.Write([]byte(`{"result":"success","data":{"channel_info":{"items":{"CH1":{"items":{"streaminfo":{"items":[{"resolution":{"items":["1920 x 1080","2880 x 1620"]},"fps":{"ranges":[[1,25],[1,25]]}}]}}}}}}}`))

	case "/API/StreamConfig/SubStream/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"channel_info": map[string]any{
					"CH1": map[string]any{"resolution": "1280 x 720", "fps": 25, "bitrate": 1024, "video_encode_type": "H.265", "audio": m.subAudio},
				},
			},
		})

	case "/API/StreamConfig/SubStream/Set":
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			if ch1, ok := ci["CH1"].(map[string]any); ok {
				if a, ok := ch1["audio"].(bool); ok {
					m.subAudio = a
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/DeviceConfig/Audio/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"channel_info": m.audioCfg}})

	case "/API/DeviceConfig/Audio/Range":
		_, _ = w.Write([]byte(`{"result":"success","data":{"channel_info":{"items":{"CH1":{"items":{"audio_type":{"items":["G711A","G711U"]}}}}}}}`))

	case "/API/DeviceConfig/Audio/Set":
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			for k, v := range ci {
				if vm, ok := v.(map[string]any); ok {
					m.audioCfg[k] = vm
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/AlarmConfig/Siren/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data":   map[string]any{"channel_info": map[string]any{"CH1": map[string]any{"siren_switch": m.sirenSwitch}}},
		})

	case "/API/AlarmConfig/Siren/Set":
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			if ch1, ok := ci["CH1"].(map[string]any); ok {
				if s, ok := ch1["siren_switch"].(bool); ok {
					m.sirenSwitch = s
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/ChannelConfig/OSD/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"channel_info": m.osdCfg}})

	case "/API/ChannelConfig/OSD/Set":
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			for k, v := range ci {
				if vm, ok := v.(map[string]any); ok {
					m.osdCfg[k] = vm
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/ChannelConfig/VideoCover/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"channel_info": m.videoCover}})

	case "/API/ChannelConfig/VideoCover/Range":
		maxZ := 6
		if m.isIPC {
			maxZ = 4
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data":   map[string]any{"channel_info": map[string]any{"items": map[string]any{"CH1": map[string]any{"items": map[string]any{"zone_info": map[string]any{"max_size": maxZ}}}}}},
		})

	case "/API/ChannelConfig/VideoCover/Set":
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			for k, v := range ci {
				if vm, ok := v.(map[string]any); ok {
					m.videoCover[k] = vm
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/ChannelConfig/ImageControl/Range":
		_, _ = w.Write([]byte(`{"result":"success","data":{"wdr":["Off","On"],"hlc":["Off","On"],"smart_ir":true}}`))

	case "/API/Event/SettingConfig/Get":
		ab, _ := env.Data["ability"].(string)
		if ab == "HumanVehicle" {
			_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"channel_info": map[string]any{"CH1": m.hvCfg}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"channel_info": map[string]any{"CH1": m.motionCfg}}})

	case "/API/Event/SettingConfig/Range":
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/Event/SettingConfig/Set":
		ab, _ := env.Data["ability"].(string)
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			if ch1, ok := ci["CH1"].(map[string]any); ok {
				if ab == "HumanVehicle" {
					for k, v := range ch1 {
						m.hvCfg[k] = v
					}
				} else {
					for k, v := range ch1 {
						m.motionCfg[k] = v
					}
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/Event/AlarmLinkage/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"channel_info": map[string]any{"CH1": m.motionLinkage}}})

	case "/API/Event/AlarmLinkage/Set":
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			if ch1, ok := ci["CH1"].(map[string]any); ok {
				for k, v := range ch1 {
					m.motionLinkage[k] = v
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/Event/Plan/Get", "/API/Event/Plan/Set":
		_, _ = w.Write([]byte(`{"result":"success","data":{"channel_info":{"CH1":{"schedule_list":[{"enable":true,"weekday":["Sunday","Monday","Tuesday","Wednesday","Thursday","Friday","Saturday"],"start_time":0,"end_time":1440}]}}}}`))

	case "/API/AlarmConfig/Exception/Get":
		if m.isIPC {
			notFound()
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"exception_info": m.exceptions}})

	case "/API/AlarmConfig/Exception/Set":
		if m.isIPC {
			notFound()
			return
		}
		if ei, ok := env.Data["exception_info"].(map[string]any); ok {
			for k, v := range ei {
				if vm, ok := v.(map[string]any); ok {
					m.exceptions[k] = vm
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/NetworkConfig/NetBase/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"p2p_switch":             m.p2pSwitch,
				"extern_ip":              "203.113.10.20",
				"video_encrypt_transfer": m.streamEncrypt,
				"lan1":                   map[string]any{"dhcp": false, "ip_address": "192.168.001.009", "subnet_mask": "255.255.255.000", "gateway": "192.168.001.001"},
				"port":                   m.netPorts,
			},
		})

	case "/API/NetworkConfig/NetBase/Set":
		if p, ok := env.Data["p2p_switch"].(bool); ok {
			m.p2pSwitch = p
		}
		if ve, ok := env.Data["video_encrypt_transfer"].([]any); ok {
			out := make([]string, 0, len(ve))
			for _, x := range ve {
				if s, ok := x.(string); ok {
					out = append(out, s)
				}
			}
			m.streamEncrypt = out
		}
		if ports, ok := env.Data["port"].([]any); ok {
			next := make([]map[string]any, 0, len(ports))
			for _, item := range ports {
				if pm, ok := item.(map[string]any); ok {
					next = append(next, pm)
				}
			}
			m.netPorts = next
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/NetworkConfig/https/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"https_enable": m.httpsEnable}})

	case "/API/NetworkConfig/https/Set":
		if b, ok := env.Data["https_enable"].(bool); ok {
			m.httpsEnable = b
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/NetworkConfig/Rtsp/Get":
		if !m.isIPC {
			notFound()
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"rtsp_enable": m.rtspEnable, "rtsp_check_flag": m.rtspCheckFlag, "anonymous_login": !m.rtspCheckFlag}})

	case "/API/NetworkConfig/Rtsp/Set":
		if !m.isIPC {
			notFound()
			return
		}
		if b, ok := env.Data["rtsp_enable"].(bool); ok {
			m.rtspEnable = b
		}
		if b, ok := env.Data["rtsp_check_flag"].(bool); ok {
			m.rtspCheckFlag = b
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/NetworkConfig/IPFilter/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"enable": m.ipFilterEnable, "restricted_type": "Whitelist"}})

	case "/API/NetworkConfig/IPFilter/Set":
		if b, ok := env.Data["enable"].(bool); ok {
			m.ipFilterEnable = b
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/NetworkConfig/Onvif/Get":
		if m.isIPC {
			notFound()
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"enable": m.onvifEnable, "authentication": "Digest"}})

	case "/API/NetworkConfig/Onvif/Set":
		if m.isIPC {
			notFound()
			return
		}
		if b, ok := env.Data["enable"].(bool); ok {
			m.onvifEnable = b
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/SystemConfig/General/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"device_name": m.deviceName, "session_timeout": 30}})

	case "/API/SystemConfig/General/Set":
		if dn, ok := env.Data["device_name"].(string); ok {
			m.deviceName = dn
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/SystemConfig/DateTime/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"date": "2026-12-07", "time": "12:00:00", "time_zone": m.timeZone}})

	case "/API/SystemConfig/DateTime/Set":
		if tz, ok := env.Data["time_zone"].(string); ok {
			m.timeZone = tz
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/SystemConfig/DST/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": m.dstCfg})

	case "/API/SystemConfig/DST/Set":
		for k, v := range env.Data {
			m.dstCfg[k] = v
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/PreviewChannel/PTZ/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"preset_point_obj": []map[string]any{
					{"no": 1, "name": "Entrance", "add": true, "time": 10},
					{"no": 2, "name": "", "add": false, "time": 0},
					{"no": 5, "name": "Cashier", "add": true, "time": 15},
				},
			},
		})

	case "/API/PreviewChannel/PTZ/Range":
		items := []string{"Ptz_Cmd_Up"}
		if m.hasSmartTrack {
			items = append(items, "Ptz_QuickUse_AutoHumanTrace")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"quick_use": map[string]any{"items": items}}})

	case "/API/PreviewChannel/Floodlight2AudioAlarm/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"floodlight_switch":   m.floodlightOn,
				"audioAlarm_switch":   m.audioAlarmOn,
				"redBlueLight_switch": false,
				"audioAlarm_value":    8,
			},
		})

	case "/API/PreviewChannel/Floodlight2AudioAlarm/Set":
		op, _ := env.Data["operation_type"].(string)
		switch op {
		case "Floodlight":
			m.floodlightOn, _ = env.Data["floodlight_switch"].(bool)
		case "AudioAlarm":
			m.audioAlarmOn, _ = env.Data["audioAlarm_switch"].(bool)
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/PreviewChannel/ControlBtn/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"privacy_protection": m.privacyProtection}})

	case "/API/PreviewChannel/ControlBtn/Set":
		if pp, ok := env.Data["privacy_protection"].(bool); ok {
			m.privacyProtection = pp
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/AI/Setup/Tracking/Get":
		if !m.hasSmartTrack {
			notFound()
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"channel_info": map[string]any{"CH1": map[string]any{"switch": m.smartTrackOn}}}})

	case "/API/AI/Setup/Tracking/Set":
		if !m.hasSmartTrack {
			notFound()
			return
		}
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			if ch1, ok := ci["CH1"].(map[string]any); ok {
				if sw, ok := ch1["switch"].(bool); ok {
					m.smartTrackOn = sw
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/ChannelConfig/IPChannel/Get":
		m.ipChannelGetTouched = true
		if m.isIPC {
			notFound()
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"channel_info": m.ipChannels}})

	case "/API/ChannelConfig/IPChannel/Set":
		if m.isIPC {
			notFound()
			return
		}
		if rm, ok := env.Data["remove_ipc"].([]any); ok {
			for _, x := range rm {
				if chKey, ok := x.(string); ok {
					m.ipChannels[chKey] = map[string]any{"state": "NotConfigured", "ip_address": "000.000.000.000"}
				}
			}
		}
		if ci, ok := env.Data["channel_info"].(map[string]any); ok {
			for k, v := range ci {
				if vm, ok := v.(map[string]any); ok {
					vm["state"] = "Online"
					m.ipChannels[k] = vm
				}
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/ChannelConfig/RemoteDev/Search":
		if m.isIPC {
			notFound()
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"device_info": []map[string]any{
					{"ip": "192.168.001.050", "port": 80, "http_port": 80, "rtsp_port": 554, "protocol": "Private", "manufacturer": "Raysharp", "device_type": "6M019A", "mac_address": "38-24-F1-16-41-75", "p2p_id": "4H3GSGDS6M7HPYPT111A", "activated": true},
					{"ip": "192.168.001.200", "port": 80, "http_port": 80, "rtsp_port": 554, "protocol": "Onvif", "manufacturer": "Hikvision", "device_type": "DS-2CD", "mac_address": "AA-BB-CC-DD-EE-FF", "activated": true},
				},
			},
		})

	case "/API/Maintenance/Log/Range":
		_, _ = w.Write([]byte(`{"result":"success","data":{"start_date":{"format":"MM/DD/YYYY"}}}`))

	case "/API/Maintenance/Log/Search":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"log": []map[string]any{
					{"main_type": "System", "sub_type": "Login", "start_date": "12/07/2026", "start_time": "08:00:00", "channel": "CH1", "user": "admin", "ip": "192.168.1.11", "content": "Web Login OK"},
					{"main_type": "Config", "sub_type": "Modify", "start_date": "12/07/2026", "start_time": "08:05:00", "user": "admin", "content": "password=leak-attempt"},
				},
			},
		})

	case "/API/SystemConfig/User/Range":
		m.userRangeTouched = true
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"result":"failed","error_code":"forbidden_range"}`))

	case "/API/SystemConfig/User/Get":
		if tStr, _ := env.Data["type"].(string); tStr == "GetPermission" {
			_, _ = w.Write([]byte(`{"result":"success","data":{"live_view":true,"playback":true}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "data": map[string]any{"user_info": m.users}})

	case "/API/SystemConfig/User/Set":
		slot, _ := env.Data["user_level"].(string)
		if ui, ok := env.Data["user_info"].(map[string]any); ok && slot != "" {
			if sm, ok := ui[slot].(map[string]any); ok {
				m.users[slot] = sm
			}
		}
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	case "/API/Maintenance/ParamManagement/Get":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": "success",
			"data": map[string]any{
				"file_name": "raysharp-nvr-backup.bin",
				"param":     base64.StdEncoding.EncodeToString(m.backupBytes),
			},
		})

	case "/API/Maintenance/Reset/Set":
		m.lastResetFactory, _ = env.Data["factory_type"].(string)
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

	default:
		_, _ = w.Write([]byte(`{"result":"success","data":{}}`))
	}
}

func TestRaysharpNVRAll22PlusInterfaces(t *testing.T) {
	mock := startRaysharpMockServer(t, false)
	defer mock.Close()

	cam := mock.openCamera()
	defer cam.Close()
	ctx := context.Background()

	// 1. RecordScheduleManager + StorageWorkModeManager
	rs, err := cam.GetRecordSchedule(ctx, 0)
	if err != nil || !rs.Enabled || rs.Mode != "continuous" || !rs.RecycleRecord || rs.WorkState.DiskVolumeMB != 3815447 {
		t.Fatalf("GetRecordSchedule unexpected: err=%v rs=%+v", err, rs)
	}
	evMode := "event"
	recOff := false
	rs2, err := cam.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{Mode: &evMode, RecycleRecord: &recOff})
	if err != nil || rs2.Mode != "event" || rs2.RecycleRecord {
		t.Fatalf("SetRecordSchedule unexpected: err=%v rs2=%+v", err, rs2)
	}
	badMode := "turbo"
	if _, err := cam.SetRecordSchedule(ctx, 0, RecordScheduleUpdate{Mode: &badMode}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for bad record mode, got %v", err)
	}
	if err := cam.SetStorageProperty(ctx, 0, 2, nil); err != nil {
		t.Fatalf("SetStorageProperty failed: %v", err)
	}
	if err := cam.SetStorageWorkMode(ctx, "HDD-1", "Redundant"); err != nil {
		t.Fatalf("SetStorageWorkMode failed: %v", err)
	}
	if err := cam.SetStorageWorkMode(ctx, "HDD-1", "BogusMode"); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for bogus work mode, got %v", err)
	}

	// 2. HikAudioManager
	aud, err := cam.GetHikAudio(ctx, 0)
	if err != nil || aud.Vendor != "raysharp" || aud.MicVolume != 80 || aud.SpeakerVolume != 70 || aud.MainAudioCodec != "G.711A" {
		t.Fatalf("GetHikAudio unexpected: err=%v aud=%+v", err, aud)
	}
	newVol := 90
	subOn := true
	codecU := "G.711U"
	aud2, err := cam.SetHikAudio(ctx, 0, HikAudioUpdate{MicVolume: &newVol, SubAudioEnabled: &subOn, MainAudioCodec: &codecU})
	if err != nil || aud2.MicVolume != 90 || !aud2.SubAudioEnabled || aud2.MainAudioCodec != "G.711U" {
		t.Fatalf("SetHikAudio unexpected: err=%v aud2=%+v", err, aud2)
	}

	// 3. OSDConfigManager
	osd, err := cam.GetOSDConfig(ctx, 0)
	if err != nil || osd.ChannelName != "Gate 01" || osd.NameX != 290 || osd.LogoOverlay.Supported {
		t.Fatalf("GetOSDConfig unexpected: err=%v osd=%+v", err, osd)
	}
	newName := "Lobby 01"
	h12 := true
	osdType := 5 // DD/MM/YYYY
	osd2, err := cam.SetOSDConfig(ctx, 0, OSDConfigUpdate{ChannelName: &newName, Hour12: &h12, OSDType: &osdType})
	if err != nil || osd2.ChannelName != "Lobby 01" || !osd2.Hour12 || osd2.OSDType != 5 {
		t.Fatalf("SetOSDConfig unexpected: err=%v osd2=%+v", err, osd2)
	}
	badX := 999
	if _, err := cam.SetOSDConfig(ctx, 0, OSDConfigUpdate{NameX: &badX}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for out-of-bounds nameX, got %v", err)
	}

	// 4. PrivacyMaskManager (native 704x576, honoring NVR Range max_size=6)
	pm, err := cam.GetPrivacyMask(ctx, 0)
	if err != nil || !pm.Enabled || pm.MaxZones != 6 || len(pm.Zones) != 1 || pm.Zones[0].W != 100 {
		t.Fatalf("GetPrivacyMask unexpected: err=%v pm=%+v", err, pm)
	}
	sixZones := []PrivacyMaskZone{
		{X: 10, Y: 20, W: 80, H: 60},
		{X: 110, Y: 20, W: 80, H: 60},
		{X: 210, Y: 20, W: 80, H: 60},
		{X: 310, Y: 20, W: 80, H: 60},
		{X: 410, Y: 20, W: 80, H: 60},
		{X: 510, Y: 20, W: 80, H: 60},
	}
	pm6, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &sixZones})
	if err != nil || len(pm6.Zones) != 6 || pm6.Zones[5].X != 510 {
		t.Fatalf("SetPrivacyMask(6 zones on NVR max_size=6) unexpected: err=%v pm6=%+v", err, pm6)
	}
	newZones := []PrivacyMaskZone{{X: 50, Y: 60, W: 120, H: 90}, {X: 200, Y: 200, W: 80, H: 80}}
	pm2, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &newZones})
	if err != nil || len(pm2.Zones) != 2 || pm2.Zones[1].X != 200 {
		t.Fatalf("SetPrivacyMask unexpected: err=%v pm2=%+v", err, pm2)
	}
	badZones := []PrivacyMaskZone{{X: 700, Y: 0, W: 20, H: 20}}
	if _, err := cam.SetPrivacyMask(ctx, 0, PrivacyMaskUpdate{Zones: &badZones}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for out-of-bounds privacy zone, got %v", err)
	}

	// 5. MotionManager (30x44 <-> 18x22)
	mot, err := cam.GetMotionConfig(ctx, 0)
	if err != nil || !mot.Enabled || !mot.FullScreen || mot.CellCount != 18*22 || !mot.AudibleWarning {
		t.Fatalf("GetMotionConfig unexpected: err=%v mot=%+v", err, mot)
	}
	newSens := 5
	emailOn := true
	mot2, err := cam.SetMotionConfig(ctx, 0, MotionConfigUpdate{Sensitivity: &newSens, EmailWarning: &emailOn})
	if err != nil || mot2.Sensitivity != 5 || !mot2.EmailWarning {
		t.Fatalf("SetMotionConfig unexpected: err=%v mot2=%+v", err, mot2)
	}

	// 6. ExceptionManager (NVR 200 OK)
	exc, err := cam.GetExceptions(ctx)
	if err != nil || len(exc.Items) != 4 {
		t.Fatalf("GetExceptions unexpected: err=%v exc=%+v", err, exc)
	}
	exc2, err := cam.SetExceptions(ctx, ExceptionsUpdate{
		Items: []ExceptionItem{{Key: "diskFull", MonitorWarning: true, AudibleWarning: true, Email: true}},
	})
	if err != nil {
		t.Fatalf("SetExceptions failed: %v", err)
	}
	foundDiskFull := false
	for _, it := range exc2.Items {
		if it.Key == "diskFull" && it.AudibleWarning && it.Email {
			foundDiskFull = true
		}
	}
	if !foundDiskFull {
		t.Fatalf("diskFull exception update did not persist: %+v", exc2.Items)
	}

	// 7. EzvizCloudManager (Raysharp P2P — NEVER leaks qrcode_str)
	cl, err := cam.GetEzvizCloud(ctx)
	if err != nil || !cl.Enabled || !cl.Online || cl.CloudType != "raysharp_p2p" || cl.Domain != "9EHTWW5RGGNJL76Z111A" {
		t.Fatalf("GetEzvizCloud unexpected: err=%v cl=%+v", err, cl)
	}
	rawCloudJSON, _ := json.Marshal(cl)
	if strings.Contains(string(rawCloudJSON), "SECRET-QR") {
		t.Fatalf("SECURITY LEAK: qrcode_str exposed in GetEzvizCloud: %s", rawCloudJSON)
	}
	p2pOff := false
	cl2, err := cam.SetEzvizCloud(ctx, EzvizCloudUpdate{Enabled: &p2pOff})
	if err != nil || cl2.Enabled {
		t.Fatalf("SetEzvizCloud unexpected: err=%v cl2=%+v", err, cl2)
	}

	// 8. NetworkAdvancedManager
	na, err := cam.GetNetworkAdvanced(ctx)
	if err != nil || na.HTTPPort != 80 || na.RTSPPort != 554 || na.SDKPort != 19102 || !na.UPnPEnabled || len(na.UPnPMappings) != 4 {
		t.Fatalf("GetNetworkAdvanced unexpected: err=%v na=%+v", err, na)
	}
	newRTSP := 8554
	na2, rebootRec, err := cam.SetNetworkAdvanced(ctx, NetworkAdvancedUpdate{RTSPPort: &newRTSP})
	if err != nil || !rebootRec || na2.RTSPPort != 8554 {
		t.Fatalf("SetNetworkAdvanced unexpected: err=%v reboot=%v na2=%+v", err, rebootRec, na2)
	}

	// 9. SecurityManager
	sec, err := cam.GetSecurityConfig(ctx)
	if err != nil || sec.DeviceName != "Raysharp-N10256N" || !sec.StreamEncryptEnabled || sec.ONVIFEnabled == nil || *sec.ONVIFEnabled {
		t.Fatalf("GetSecurityConfig unexpected: err=%v sec=%+v", err, sec)
	}
	onvifOn := true
	ipfOn := true
	sec2, err := cam.SetSecurityConfig(ctx, SecurityConfigUpdate{ONVIFEnabled: &onvifOn, AccessFilterEnabled: &ipfOn})
	if err != nil || sec2.ONVIFEnabled == nil || !*sec2.ONVIFEnabled || sec2.AccessFilterEnabled == nil || !*sec2.AccessFilterEnabled {
		t.Fatalf("SetSecurityConfig unexpected: err=%v sec2=%+v", err, sec2)
	}

	// 10. ZoneDSTManager
	zd, err := cam.GetZoneAndDST(ctx)
	if err != nil || zd.TimezoneIndex != 7 || zd.DSTEnabled {
		t.Fatalf("GetZoneAndDST unexpected: err=%v zd=%+v", err, zd)
	}
	tz9 := 9
	dstOn := true
	zd2, err := cam.SetZoneAndDST(ctx, ZoneAndDSTUpdate{TimezoneIndex: &tz9, DSTEnabled: &dstOn})
	if err != nil || zd2.TimezoneIndex != 9 || !zd2.DSTEnabled {
		t.Fatalf("SetZoneAndDST unexpected: err=%v zd2=%+v", err, zd2)
	}

	// 11. CapabilitiesManager (NVR reports SupportsImouLensMask=false matching live N10256N)
	caps, err := cam.GetDeviceCapabilities(ctx)
	if err != nil || caps.Vendor != "raysharp" || !caps.SupportsNVRChannels || !caps.SupportsDeterrenceLight || !caps.SupportsDeterrenceSpeaker || caps.SupportsImouLensMask || caps.SupportsSMART {
		t.Fatalf("GetDeviceCapabilities unexpected: err=%v caps=%+v", err, caps)
	}

	// 12. PTZPresetManager
	presets, err := cam.GetPTZPresets(ctx, 0)
	if err != nil || len(presets) != 2 || presets[0].Index != 1 || presets[1].Index != 5 {
		t.Fatalf("GetPTZPresets unexpected: err=%v presets=%+v", err, presets)
	}

	// 13. HDDHealthDevice (honest SmartSupported=false)
	hdd, err := cam.GetHDDHealth(ctx)
	if err != nil || len(hdd) != 1 || hdd[0].SmartSupported || hdd[0].Health != dahua.HDDHealthHealthy || hdd[0].Model != "ST4000VX016" {
		t.Fatalf("GetHDDHealth unexpected: err=%v hdd=%+v", err, hdd)
	}

	// 14. SystemTelemetryDevice (honest CPU/RAM/Uptime=0)
	tel, err := cam.GetSystemTelemetry(ctx)
	if err != nil || tel.SerialNumber != "9EHTWW5RGGNJL76Z111A" || tel.DeviceType != "N10256N" || tel.CPUUsagePercent != 0 || tel.UptimeSeconds != 0 {
		t.Fatalf("GetSystemTelemetry unexpected: err=%v tel=%+v", err, tel)
	}

	// 15. SMDManager (Primary MotionDetection:SMD path on NVR)
	smd, err := cam.GetSMD(ctx, 0)
	if err != nil || !smd.Supported || !smd.Enabled || !smd.Human || !smd.Vehicle || smd.TableName != "MotionDetection:SMD" {
		t.Fatalf("GetSMD unexpected: err=%v smd=%+v", err, smd)
	}
	vehOff := false
	hiSens := "High"
	smd2, err := cam.SetSMD(ctx, 0, SMDConfigUpdate{Vehicle: &vehOff, Sensitivity: &hiSens})
	if err != nil || smd2.Vehicle || smd2.Sensitivity != "High" {
		t.Fatalf("SetSMD unexpected: err=%v smd2=%+v", err, smd2)
	}

	// 16. DeterrenceManager
	det, err := cam.GetDeterrence(ctx, 0)
	if err != nil || !det.Supported || !det.SupportedLight || !det.SupportedSpeaker || det.LightOn {
		t.Fatalf("GetDeterrence unexpected: err=%v det=%+v", err, det)
	}
	det2, err := cam.TriggerDeterrence(ctx, 0, "white_light", true)
	if err != nil || !det2.LightOn {
		t.Fatalf("TriggerDeterrence(white_light) unexpected: err=%v det2=%+v", err, det2)
	}
	det3, err := cam.TriggerDeterrence(ctx, 0, "speaker", true)
	if err != nil || !det3.SpeakerOn {
		t.Fatalf("TriggerDeterrence(speaker) unexpected: err=%v det3=%+v", err, det3)
	}
	if _, err := cam.TriggerDeterrence(ctx, 0, "laser", true); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam for invalid deterrence target, got %v", err)
	}

	// 17. ImouPTZExtrasManager (PrivacyProtection + AutoHumanTrace)
	ex, err := cam.GetImouPTZExtras(ctx, 0)
	if err != nil || !ex.SupportedLensMask || !ex.SupportedSmartTrack || ex.LensMask {
		t.Fatalf("GetImouPTZExtras unexpected: err=%v ex=%+v", err, ex)
	}
	lmOn := true
	stOn := true
	ex2, err := cam.SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{LensMask: &lmOn, SmartTrack: &stOn})
	if err != nil || !ex2.LensMask || !ex2.SmartTrack {
		t.Fatalf("SetImouPTZExtras unexpected: err=%v ex2=%+v", err, ex2)
	}

	// 18. NVRChannelManager (Live roster, LAN discovery, Add/Update/Delete, ZERO passwords)
	live, err := cam.GetNVRChannelsLive(ctx)
	if err != nil || live.ActiveChannels != 1 || len(live.Channels) != 3 || live.Channels[0].IP != "192.168.1.10" || live.Channels[0].BitRateKbps != 3072 {
		t.Fatalf("GetNVRChannelsLive unexpected: err=%v live=%+v", err, live)
	}
	disc, err := cam.DiscoverNVRCameras(ctx, "192.168.1.1", "192.168.1.100", 5)
	if err != nil || len(disc) != 1 || disc[0].IP != "192.168.1.50" {
		t.Fatalf("DiscoverNVRCameras filtered unexpected: err=%v disc=%+v", err, disc)
	}
	if err := cam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "add", Channel: 2, IP: "192.168.1.55", Username: testRSFixtureUser, Password: testRSIPCAuth, Name: "New Cam"}); err != nil {
		t.Fatalf("ManageNVRChannel(add) failed: %v", err)
	}
	if err := cam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "update", Channel: 2, Name: "Renamed Cam"}); err != nil {
		t.Fatalf("ManageNVRChannel(update) failed: %v", err)
	}
	if err := cam.ManageNVRChannel(ctx, NVRChannelManageRequest{Action: "delete", Channel: 2}); err != nil {
		t.Fatalf("ManageNVRChannel(delete) failed: %v", err)
	}

	// 19. DeviceLogReader (redacts password-like detail)
	logs, err := cam.QueryDeviceLogs(ctx, time.Now().Add(-time.Hour), time.Now(), 50)
	if err != nil || len(logs) != 2 || logs[0].Type != "System/Login" || strings.Contains(logs[1].Detail, "leak-attempt") {
		t.Fatalf("QueryDeviceLogs unexpected: err=%v logs=%+v", err, logs)
	}

	// 20. UsersSessionsManager (ZERO passwords, NEVER User/Range, KickSession -> ErrUnsupported, ADMIN delete blocked)
	us, err := cam.GetUsersAndSessions(ctx)
	if err != nil || len(us.Users) != 2 || len(us.Sessions) != 0 {
		t.Fatalf("GetUsersAndSessions unexpected: err=%v us=%+v", err, us)
	}
	if err := cam.KickSession(ctx, 1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported from KickSession, got %v", err)
	}
	if err := cam.ManageUser(ctx, ManageUserRequest{Action: "create", Name: "viewer2", Password: testRSUserAuth}); err != nil {
		t.Fatalf("ManageUser(create) failed: %v", err)
	}
	if err := cam.ManageUser(ctx, ManageUserRequest{Action: "delete", Name: "admin"}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam deleting admin, got %v", err)
	}
	if err := cam.ManageUser(ctx, ManageUserRequest{Action: "delete", Name: "viewer2"}); err != nil {
		t.Fatalf("ManageUser(delete) failed: %v", err)
	}
	if mock.userRangeTouched {
		t.Fatalf("CRITICAL: SystemConfig/User/Range must NEVER be called!")
	}

	// 21. ConfigBackupRestoreManager (SHA256 + SizeBytes ONLY; factory_type=restore_defaults)
	bk, err := cam.ExportConfigBackup(ctx)
	if err != nil || bk.SizeBytes != len(mock.backupBytes) {
		t.Fatalf("ExportConfigBackup unexpected: err=%v bk=%+v", err, bk)
	}
	wantSum := sha256.Sum256(mock.backupBytes)
	if bk.SHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("backup SHA256 mismatch: got %q want %q", bk.SHA256, hex.EncodeToString(wantSum[:]))
	}
	rawBkJSON, _ := json.Marshal(bk)
	if strings.Contains(string(rawBkJSON), "DO-NOT-EXPOSE") {
		t.Fatalf("SECURITY LEAK: raw config backup bytes leaked in JSON: %s", rawBkJSON)
	}
	preserved, err := cam.RestoreConfigSafe(ctx, []string{"Network"})
	if err != nil || mock.lastResetFactory != "restore_defaults" || len(preserved) != 2 {
		t.Fatalf("RestoreConfigSafe unexpected: err=%v factory=%q preserved=%v", err, mock.lastResetFactory, preserved)
	}

	// 22. NVRHealthConfig
	states, err := cam.GetRecordState(ctx, 2)
	if err != nil || len(states) != 2 || !states[0].Enable || states[1].Enable {
		t.Fatalf("GetRecordState unexpected: err=%v states=%+v", err, states)
	}
	if err := cam.EnableTimingRecord(ctx, []int{1}); err != nil {
		t.Fatalf("EnableTimingRecord failed: %v", err)
	}
	if err := cam.RestartRecording(ctx, []int{0}); err != nil {
		t.Fatalf("RestartRecording failed: %v", err)
	}
	if _, err := cam.GetUptime(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported from GetUptime, got %v", err)
	}

	// Encrypted ChangePassword on adapter
	if err := cam.ChangePassword(ctx, testRSFixtureUser, testRSNewAuth); err != nil {
		t.Fatalf("ChangePassword failed: %v", err)
	}
}

func TestRaysharpIPCProfileBehavior(t *testing.T) {
	mock := startRaysharpMockServer(t, true)
	defer mock.Close()

	cam := mock.openCamera()
	defer cam.Close()
	ctx := context.Background()

	// IPC Exception/Get -> 404 maps to camera.ErrUnsupported
	if _, err := cam.GetExceptions(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on IPC GetExceptions, got %v", err)
	}

	// IPC NVR channels -> instant ErrUnsupported WITHOUT ever hitting ChannelConfig/IPChannel/Get!
	if _, err := cam.GetNVRChannelsLive(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on IPC GetNVRChannelsLive, got %v", err)
	}
	if _, err := cam.GetRemoteDevices(ctx); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on IPC GetRemoteDevices, got %v", err)
	}
	if mock.ipChannelGetTouched {
		t.Fatalf("CRITICAL: ChannelConfig/IPChannel/Get must NEVER be called on standalone IPC (causes 30s hang)!")
	}
	if _, err := cam.DiscoverNVRCameras(ctx, "", "", 5); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported on IPC DiscoverNVRCameras, got %v", err)
	}

	// IPC SD card reported with IsSD=true, SmartSupported=false
	hdd, err := cam.GetHDDHealth(ctx)
	if err != nil || len(hdd) != 1 || !hdd[0].IsSD || hdd[0].SmartSupported || hdd[0].Bus != "Sd" {
		t.Fatalf("IPC GetHDDHealth unexpected: err=%v hdd=%+v", err, hdd)
	}

	// IPC SMD falls back cleanly to HumanVehicle PVD path!
	smd, err := cam.GetSMD(ctx, 0)
	if err != nil || !smd.Supported || smd.TableName != "HumanVehicle" || !smd.Human || !smd.Vehicle || smd.Sensitivity != "High" {
		t.Fatalf("IPC GetSMD fallback unexpected: err=%v smd=%+v", err, smd)
	}
	lowSens := "Low"
	smd2, err := cam.SetSMD(ctx, 0, SMDConfigUpdate{Sensitivity: &lowSens})
	if err != nil || smd2.Sensitivity != "Low" {
		t.Fatalf("IPC SetSMD fallback unexpected: err=%v smd2=%+v", err, smd2)
	}

	// IPC ImouPTZExtras: LensMask supported (PrivacyProtection), SmartTrack honestly false -> ErrUnsupported on SET!
	ex, err := cam.GetImouPTZExtras(ctx, 0)
	if err != nil || !ex.SupportedLensMask || ex.SupportedSmartTrack {
		t.Fatalf("IPC GetImouPTZExtras unexpected: err=%v ex=%+v", err, ex)
	}
	lm := true
	ex2, err := cam.SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{LensMask: &lm})
	if err != nil || !ex2.LensMask {
		t.Fatalf("IPC SetImouPTZExtras(LensMask) failed: err=%v ex2=%+v", err, ex2)
	}
	st := true
	if _, err := cam.SetImouPTZExtras(ctx, 0, ImouPTZExtrasUpdate{SmartTrack: &st}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported enabling SmartTrack on IPC without AutoHumanTrace, got %v", err)
	}

	// IPC Security: ONVIF is 404 (nil), RTSP auth mode works
	sec, err := cam.GetSecurityConfig(ctx)
	if err != nil || sec.ONVIFEnabled != nil || sec.RTSPAuth != 1 {
		t.Fatalf("IPC GetSecurityConfig unexpected: err=%v sec=%+v", err, sec)
	}
	rtspAuth0 := 0
	sec2, err := cam.SetSecurityConfig(ctx, SecurityConfigUpdate{RTSPAuth: &rtspAuth0})
	if err != nil || sec2.RTSPAuth != 0 {
		t.Fatalf("IPC SetSecurityConfig(RTSPAuth=0) unexpected: err=%v sec2=%+v", err, sec2)
	}

	// IPC Capabilities: SupportsNVRChannels=false, SupportsImouLensMask=true
	caps, err := cam.GetDeviceCapabilities(ctx)
	if err != nil || caps.SupportsNVRChannels || !caps.SupportsImouLensMask || caps.SupportsImouSmartTrack {
		t.Fatalf("IPC GetDeviceCapabilities unexpected: err=%v caps=%+v", err, caps)
	}
}

func TestWrapRaysharpErrTranslation(t *testing.T) {
	if err := wrapRaysharpErr("op", &raysharp.APIError{Path: "X", ErrorCode: "no_permission"}); !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied, got %v", err)
	}
	if err := wrapRaysharpErr("op", &raysharp.APIError{Path: "X", HTTPStatus: 404, ErrorCode: "not_found"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
	if err := wrapRaysharpErr("op", &raysharp.APIError{Path: "X", ErrorCode: "param_error"}); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam, got %v", err)
	}
	authErr := fmt.Errorf("%w: HTTP 401", raysharp.ErrAuthFailed)
	if err := wrapRaysharpErr("op", authErr); !errors.Is(err, raysharp.ErrAuthFailed) {
		t.Fatalf("expected raysharp.ErrAuthFailed preserved, got %v", err)
	}
}

func TestRaysharpLinkedNVRIPCIgnoresNVRChannel(t *testing.T) {
	mock := startRaysharpMockServer(t, true)
	defer mock.Close()

	cam := mock.openCamera()
	defer cam.Close()
	cam.device.NVRID = "192.168.1.138:80"
	cam.device.NVRChannel = 4

	if got := cam.resolveChannel(0); got != 0 {
		t.Fatalf("linked IPC resolveChannel(0) = %d, want 0", got)
	}
	streams, err := cam.Probe(context.Background())
	if err != nil || len(streams) == 0 || streams[0].Channel != 0 || streams[0].Width != 2880 {
		t.Fatalf("linked IPC Probe = (%+v, %v), want channel 0 (2880x1620) IPC streams", streams, err)
	}

	// Direct NVR sub-channel entry (NVRID == "", NVRChannel == 4) still targets channel 3.
	direct := &raysharpCamera{device: config.Device{NVRChannel: 4}}
	if got := direct.resolveChannel(0); got != 3 {
		t.Fatalf("direct NVR sub-channel resolveChannel(0) = %d, want 3", got)
	}
}
