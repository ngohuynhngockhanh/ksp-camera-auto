package mcp

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

func callMCPTool(t *testing.T, srv *Server, name string, args map[string]any) ToolResult {
	t.Helper()
	var raw json.RawMessage
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			t.Fatalf("marshal args: %v", err)
		}
		raw = b
	}
	res, err := srv.Registry().Call(context.Background(), name, raw)
	if err != nil && len(res.Content) == 0 {
		t.Fatalf("Call(%s) returned error with empty content: %v", name, err)
	}
	return res
}

func TestAIAndEventsMCPToolsRegistration(t *testing.T) {
	cfg := config.Default()
	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(&cfg, inv, nil)

	want := map[string]bool{
		"kspcam_ai_get_capabilities": false,
		"kspcam_ai_get_setting":      false,
		"kspcam_ai_set_setting":      false,
		"kspcam_ai_get_linkage":      false,
		"kspcam_ai_set_linkage":      false,
		"kspcam_raysharp_raw":        false,
		"kspcam_events_list":         false,
		"kspcam_events_status":       false,
		"kspcam_events_config":       false,
		"kspcam_events_provision":    false,
	}
	for _, tool := range srv.Registry().List() {
		if _, ok := want[tool.Name]; ok {
			want[tool.Name] = true
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("expected MCP tool %q to be registered", name)
		}
	}
}

func TestMCPEventsStatusConfigMaskingAndProvision(t *testing.T) {
	cfg := config.Default()
	cfg.Events.Enabled = false
	cfg.Events.BoxID = "box-mcp-test"

	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_ = inv.Upsert(config.Device{
		ID:     "cam-hik-1",
		Name:   "Hik Entrance",
		Vendor: config.VendorHikvision,
		Host:   "192.168.1.50",
		Port:   80,
	})

	bus := eventbus.New(cfg.Events, inv)
	defer bus.Close()

	var (
		saveMu    sync.Mutex
		saveCalls int
	)
	bus.SetOnConfigSave(func(evCfg config.EventsConfig) error {
		saveMu.Lock()
		saveCalls++
		saveMu.Unlock()
		return nil
	})
	bus.Publish(eventbus.Event{
		DeviceID:  "cam-hik-1",
		Vendor:    "hikvision",
		Channel:   1,
		EventType: eventbus.EventHuman,
		State:     eventbus.StateStart,
		Source:    "stream",
	})

	srv := NewServer(&cfg, inv, nil)
	srv.SetEventBus(bus)

	// 1. kspcam_events_status
	stRes := callMCPTool(t, srv, "kspcam_events_status", nil)
	if stRes.IsError {
		t.Fatalf("kspcam_events_status failed: %+v", stRes)
	}
	var st eventbus.Status
	if err := json.Unmarshal([]byte(stRes.Content[0].Text), &st); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if st.BoxID != "box-mcp-test" || st.TotalEvents != 1 {
		t.Fatalf("unexpected status: %+v", st)
	}

	// 2. kspcam_events_list backward compatibility
	listRes := callMCPTool(t, srv, "kspcam_events_list", map[string]any{
		"device_id":  "cam-hik-1",
		"event_type": "human",
		"limit":      10,
	})
	if listRes.IsError {
		t.Fatalf("kspcam_events_list failed: %+v", listRes)
	}
	var listPayload struct {
		Status eventbus.Status  `json:"status"`
		Events []eventbus.Event `json:"events"`
	}
	if err := json.Unmarshal([]byte(listRes.Content[0].Text), &listPayload); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listPayload.Events) != 1 || listPayload.Events[0].EventType != eventbus.EventHuman {
		t.Fatalf("unexpected events list: %+v", listPayload.Events)
	}

	// 3. kspcam_events_config write + strict secret masking + persistence callback
	const (
		tgToken  = "999888:AAH_mcp_secret_token"
		whSecret = "whsec_mcp_secret_123"
		hubSec   = "hub_mcp_secret_456"
		mqttPw   = "mqtt_mcp_pass_789"
	)
	setRes := callMCPTool(t, srv, "kspcam_events_config", map[string]any{
		"action":                 "set",
		"enabled":                true,
		"cooldown_seconds":       8,
		"telegram_enabled":       true,
		"telegram_bot_token":     tgToken,
		"telegram_chat_id":       "-100777",
		"telegram_include_photo": true,
		"webhook_enabled":        true,
		"webhook_url":            "https://hook.example.invalid/events",
		"webhook_secret":         whSecret,
		"hub_secret":             hubSec,
		"mqtt_password":          mqttPw,
	})
	if setRes.IsError {
		t.Fatalf("kspcam_events_config set failed: %+v", setRes)
	}
	setText := setRes.Content[0].Text
	for _, sec := range []string{tgToken, whSecret, hubSec, mqttPw} {
		if strings.Contains(setText, sec) {
			t.Fatalf("kspcam_events_config leaked secret %q: %s", sec, setText)
		}
	}
	var setOut struct {
		OK     bool                `json:"ok"`
		Config mcpEventsConfigView `json:"config"`
	}
	if err := json.Unmarshal([]byte(setText), &setOut); err != nil {
		t.Fatalf("unmarshal set config result: %v", err)
	}
	if !setOut.OK || !setOut.Config.TelegramBotTokenSet || !setOut.Config.WebhookSecretSet ||
		!setOut.Config.HubSecretSet || !setOut.Config.MQTTPasswordSet {
		t.Fatalf("expected all *_set flags true, got %+v", setOut.Config)
	}
	if setOut.Config.TelegramBotToken != "" || setOut.Config.WebhookSecret != "" ||
		setOut.Config.HubSecret != "" || setOut.Config.MQTTPassword != "" {
		t.Fatalf("expected masked empty secrets in response, got %+v", setOut.Config)
	}

	// Read-only kspcam_events_config (no mutating fields) must not save and must mask secrets.
	getRes := callMCPTool(t, srv, "kspcam_events_config", map[string]any{})
	if getRes.IsError {
		t.Fatalf("kspcam_events_config get failed: %+v", getRes)
	}
	for _, sec := range []string{tgToken, whSecret, hubSec, mqttPw} {
		if strings.Contains(getRes.Content[0].Text, sec) {
			t.Fatalf("kspcam_events_config get leaked secret %q", sec)
		}
	}

	// Subsequent update with "***" / "" preserves secrets!
	updRes := callMCPTool(t, srv, "kspcam_events_config", map[string]any{
		"cooldown_seconds":   12,
		"telegram_bot_token": "***",
		"webhook_secret":     "",
	})
	if updRes.IsError {
		t.Fatalf("kspcam_events_config preserve update failed: %+v", updRes)
	}
	live := bus.GetConfig()
	if live.CooldownSeconds != 12 || live.TelegramBotToken != tgToken || live.WebhookSecret != whSecret ||
		live.HubSecret != hubSec || live.MQTTPassword != mqttPw {
		t.Fatalf("expected secrets preserved and cooldown=12, got cooldown=%d", live.CooldownSeconds)
	}
	saveMu.Lock()
	if saveCalls != 2 {
		t.Fatalf("expected 2 onConfigSave calls (set + update, not get), got %d", saveCalls)
	}
	saveMu.Unlock()

	// 4. kspcam_events_provision unbound -> clear error; bound -> delegates cleanly!
	unbRes := callMCPTool(t, srv, "kspcam_events_provision", map[string]any{"id": "cam-hik-1"})
	if !unbRes.IsError {
		t.Fatalf("expected error when provisioner is unbound, got %+v", unbRes)
	}

	var gotProvArgs struct {
		id, host, proto string
		port            int
	}
	srv.SetEventProvisioner(func(ctx context.Context, deviceID, callbackHost string, callbackPort int, protocol string) (EventProvisionResult, error) {
		gotProvArgs.id = deviceID
		gotProvArgs.host = callbackHost
		gotProvArgs.port = callbackPort
		gotProvArgs.proto = protocol
		return EventProvisionResult{
			OK:             true,
			ID:             deviceID,
			Vendor:         "hikvision",
			WebhookURL:     "http://192.168.1.10:2028/api/events/webhook/hikvision?device_id=cam-hik-1&token=abcdef",
			SubscriptionID: "1",
			Message:        "ok",
		}, nil
	})
	provRes := callMCPTool(t, srv, "kspcam_events_provision", map[string]any{
		"id":            "cam-hik-1",
		"callback_host": "192.168.1.10",
		"callback_port": 2028,
		"protocol":      "HTTP",
	})
	if provRes.IsError {
		t.Fatalf("kspcam_events_provision failed: %+v", provRes)
	}
	if gotProvArgs.id != "cam-hik-1" || gotProvArgs.host != "192.168.1.10" || gotProvArgs.port != 2028 {
		t.Fatalf("unexpected provisioner args: %+v", gotProvArgs)
	}
	var provOut EventProvisionResult
	if err := json.Unmarshal([]byte(provRes.Content[0].Text), &provOut); err != nil {
		t.Fatalf("unmarshal provision result: %v", err)
	}
	if !provOut.OK || provOut.Vendor != "hikvision" || !strings.Contains(provOut.WebhookURL, "token=abcdef") {
		t.Fatalf("unexpected provision result: %+v", provOut)
	}
}

func TestMCPAIGetAndSetLinkageSeetong(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var (
		mu       sync.Mutex
		perimXML = `<SmartConfig>` +
			`<RegionDetection Enable="1" DetectionAttr="0" DetectionSens="45" DefDetectionSensRange="1,100" ShowAlarmCount="0" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="4" LineCoordinatesNum="4" LineCoordinates="[100,100],[1500,100],[1500,800],[100,800]," LightAlarmEnable="1" Lightduration="20" LightScheduleMode="1" LightAlarmPeriodNum="1" LightAlarmPeriod="[00:00:00-23:59:59]" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="1" AudioAlarmTimes="2" AudioScheduleMode="1" AudioAlarmPeriodNum="1" AudioAlarmPeriod="[00:00:00-23:59:59]"/>` +
			`<CrossBoundaryDetection Enable="0" DetectionAttr="0" DetectionSens="45" DefDetectionSensRange="1,100" ShowAlarmCount="0" ShowAlarmLine="1" VideoResolution="1600*900" MaxCoordinateCapability="2" LineCoordinatesNum="2" LineCoordinates="[800,10],[800,890]," LightAlarmEnable="0" Lightduration="10" LightScheduleMode="0" LightAlarmPeriodNum="0" LightAlarmPeriod="" EmailAlarmEnable="0" Emailduration="0" EmailScheduleMode="0" EmailAlarmPeriodNum="0" EmailAlarmPeriod="" AudioAlarmEnable="0" AudioAlarmTimes="1" AudioScheduleMode="0" AudioAlarmPeriodNum="0" AudioAlarmPeriod=""/>` +
			`</SmartConfig>`
	)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				const sid = "SID-MCP-1"
				for {
					raw, err := seetong.ReadFrame(c)
					if err != nil {
						return
					}
					env, err := seetong.DecodeEnvelope(raw)
					if err != nil {
						return
					}
					switch env.Header.MsgType {
					case seetong.MsgTypeUserAuth:
						_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeUserAuth, seetong.CodeUserAuth, 0, 0, sid,
							`<USER_AUTH_RESPONSE Sessionid="`+sid+`" Group="Administrator"/>`))
					case seetong.MsgTypeConfigGet:
						if env.Header.MsgCode == seetong.CodeGetSmartPerimeter {
							mu.Lock()
							cur := perimXML
							mu.Unlock()
							_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeConfigGet, env.Header.MsgCode, 0, 0, sid, cur))
						} else {
							_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeConfigGet, env.Header.MsgCode, 0, -1, sid, `<Error/>`))
						}
					case seetong.MsgTypeConfigSet:
						if env.Header.MsgCode == seetong.CodeSetSmartPerimeter {
							mu.Lock()
							perimXML = string(env.Body.InnerXML)
							mu.Unlock()
						}
						_ = seetong.WriteFrame(c, seetong.BuildEnvelope(seetong.MsgTypeConfigSet, env.Header.MsgCode, 0, 0, sid, `<RESULT flag="0"/>`))
					}
				}
			}(conn)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	cfg := config.Default()
	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_ = inv.Upsert(config.Device{
		ID:       "st-mcp-1",
		Name:     "Seetong MCP",
		Vendor:   config.VendorSeetong,
		Host:     host,
		Port:     port,
		Username: "admin",
		Password: "pw1",
	})
	srv := NewServer(&cfg, inv, nil)

	getRes := callMCPTool(t, srv, "kspcam_ai_get_linkage", map[string]any{
		"id":      "st-mcp-1",
		"channel": 0,
		"ability": "region_detection",
	})
	if getRes.IsError {
		t.Fatalf("kspcam_ai_get_linkage failed: %+v", getRes)
	}
	var getOut struct {
		ID      string         `json:"id"`
		Ability string         `json:"ability"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(getRes.Content[0].Text), &getOut); err != nil {
		t.Fatalf("unmarshal get linkage: %v", err)
	}
	if getOut.Data["lightDuration"] != float64(20) {
		t.Fatalf("expected lightDuration=20, got %+v", getOut.Data)
	}

	setRes := callMCPTool(t, srv, "kspcam_ai_set_linkage", map[string]any{
		"id":      "st-mcp-1",
		"channel": 0,
		"ability": "region_detection",
		"changes": map[string]any{
			"lightDuration":   45,
			"audioAlarmTimes": 5,
		},
	})
	if setRes.IsError {
		t.Fatalf("kspcam_ai_set_linkage failed: %+v", setRes)
	}
	var setOut struct {
		OK   bool           `json:"ok"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(setRes.Content[0].Text), &setOut); err != nil {
		t.Fatalf("unmarshal set linkage: %v", err)
	}
	if !setOut.OK || setOut.Data["lightDuration"] != float64(45) || setOut.Data["audioAlarmTimes"] != float64(5) {
		t.Fatalf("unexpected set linkage result: %+v", setOut)
	}
}
