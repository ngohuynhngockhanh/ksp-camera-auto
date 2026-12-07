package raysharp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	// CanonicalPALWidth and CanonicalPALHeight are Raysharp's native OSD and
	// VideoCover coordinate dimensions (704x576 PAL).
	CanonicalPALWidth  = 704
	CanonicalPALHeight = 576

	// CanonicalMotionRows and CanonicalMotionCols match the kspcam 18x22 motion grid.
	CanonicalMotionRows = 18
	CanonicalMotionCols = 22
)

// ============================================================================
// 1. Recording Config, Schedules & Live Record State
// ============================================================================

// RecordChannelConfig holds per-channel settings from /API/RecordConfig/Get.
type RecordChannelConfig struct {
	RecordSwitch bool   `json:"record_switch"`
	StreamMode   string `json:"stream_mode"` // "Mainstream" | "DualStream" | "Substream"
	PreRecord    bool   `json:"prerecord"`
	Redundancy   bool   `json:"redundancy"`
	PackTime     int    `json:"pack_time"`
}

// RecordChannelUpdate carries partial updates for /API/RecordConfig/Set.
type RecordChannelUpdate struct {
	RecordSwitch *bool
	StreamMode   *string
	PreRecord    *bool
	Redundancy   *bool
	PackTime     *int
}

// FlexMinutes decodes Raysharp schedule start_time/end_time from either integer
// minutes (0..1440) or "HH:MM" / "HH:MM:SS" strings and marshals back as int.
type FlexMinutes int

func (m *FlexMinutes) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*m = 0
		return nil
	}
	if n, err := strconv.Atoi(s); err == nil {
		*m = FlexMinutes(n)
		return nil
	}
	var str string
	if err := json.Unmarshal(b, &str); err != nil {
		return err
	}
	str = strings.TrimSpace(str)
	if n, err := strconv.Atoi(str); err == nil {
		*m = FlexMinutes(n)
		return nil
	}
	parts := strings.Split(str, ":")
	if len(parts) >= 2 {
		h, err1 := strconv.Atoi(parts[0])
		min, err2 := strconv.Atoi(parts[1])
		if err1 == nil && err2 == nil {
			*m = FlexMinutes(h*60 + min)
			return nil
		}
	}
	return fmt.Errorf("raysharp: invalid schedule minutes %q", str)
}

func (m FlexMinutes) MarshalJSON() ([]byte, error) {
	return []byte(strconv.Itoa(int(m))), nil
}

// RecordScheduleEntry is one time slot in /API/Schedules/Record/{Get,Set}.
type RecordScheduleEntry struct {
	Enable    bool        `json:"enable"`
	Weekday   []string    `json:"weekday"` // "Sunday".."Saturday"
	StartTime FlexMinutes `json:"start_time"`
	EndTime   FlexMinutes `json:"end_time"`
}

// RecordScheduleCategory groups schedule slots by type ("Normal", "Motion", "I/O").
type RecordScheduleCategory struct {
	ScheduleType string                `json:"schedule_type"`
	ScheduleList []RecordScheduleEntry `json:"schedule_list"`
}

// RecordScheduleChannel holds the categories for one channel from /API/Schedules/Record/Get.
type RecordScheduleChannel struct {
	Category []RecordScheduleCategory `json:"category"`
}

// SystemRecordChannelState represents one channel's live record state from /API/SystemInfo/Record/Get.
type SystemRecordChannelState struct {
	Channel     int
	ChannelKey  string
	Recording   bool
	RecordState string
	StreamMode  string
	BitrateKbps int
}

// GetRecordConfig reads /API/RecordConfig/Get for a 0-based channel.
func (c *Client) GetRecordConfig(ctx context.Context, channel int) (RecordChannelConfig, error) {
	env, err := c.Call(ctx, "RecordConfig/Get", map[string]any{})
	if err != nil {
		return RecordChannelConfig{}, err
	}
	var payload struct {
		ChannelInfo map[string]map[string]any `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return RecordChannelConfig{}, fmt.Errorf("raysharp RecordConfig/Get decode: %w", err)
	}
	chKey := ChannelKey(channel)
	chMap, ok := payload.ChannelInfo[chKey]
	if !ok {
		return RecordChannelConfig{}, fmt.Errorf("raysharp RecordConfig/Get: channel %s not found: %w", chKey, ErrUnsupported)
	}
	if reason, _ := chMap["reason"].(string); reason != "" && chMap["record_switch"] == nil && chMap["stream_mode"] == nil {
		return RecordChannelConfig{}, &APIError{Path: "RecordConfig/Get", Reason: reason}
	}
	return parseRecordChannelMap(chMap), nil
}

// GetAllRecordConfigs reads /API/RecordConfig/Get across all channels.
func (c *Client) GetAllRecordConfigs(ctx context.Context) (map[int]RecordChannelConfig, error) {
	env, err := c.Call(ctx, "RecordConfig/Get", map[string]any{})
	if err != nil {
		return nil, err
	}
	var payload struct {
		ChannelInfo map[string]map[string]any `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return nil, fmt.Errorf("raysharp RecordConfig/Get decode: %w", err)
	}
	out := make(map[int]RecordChannelConfig, len(payload.ChannelInfo))
	for k, v := range payload.ChannelInfo {
		if chIdx, ok := ParseChannelKey(k); ok {
			out[chIdx] = parseRecordChannelMap(v)
		}
	}
	return out, nil
}

func parseRecordChannelMap(m map[string]any) RecordChannelConfig {
	cfg := RecordChannelConfig{
		StreamMode: "Mainstream",
	}
	if b, ok := m["record_switch"].(bool); ok {
		cfg.RecordSwitch = b
	}
	if sm, ok := m["stream_mode"].(string); ok && strings.TrimSpace(sm) != "" {
		cfg.StreamMode = strings.TrimSpace(sm)
	}
	if b, ok := m["prerecord"].(bool); ok {
		cfg.PreRecord = b
	} else if n := flexAnyInt(m["prerecord"]); n > 0 {
		cfg.PreRecord = true
	}
	if b, ok := m["redundancy"].(bool); ok {
		cfg.Redundancy = b
	} else if b, ok := m["redundancy_record"].(bool); ok {
		cfg.Redundancy = b
	}
	if n := flexAnyInt(m["pack_time"]); n > 0 {
		cfg.PackTime = n
	} else if n := flexAnyInt(m["packet_time"]); n > 0 {
		cfg.PackTime = n
	}
	return cfg
}

// SetRecordConfig applies a GET-Modify-SET update to /API/RecordConfig/Set for one channel.
func (c *Client) SetRecordConfig(ctx context.Context, channel int, upd RecordChannelUpdate) error {
	env, err := c.Call(ctx, "RecordConfig/Get", map[string]any{})
	if err != nil {
		return err
	}
	var payload struct {
		ChannelInfo map[string]map[string]any `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return fmt.Errorf("raysharp RecordConfig/Get decode: %w", err)
	}
	chKey := ChannelKey(channel)
	chMap := payload.ChannelInfo[chKey]
	if chMap == nil {
		chMap = map[string]any{}
	}
	if upd.RecordSwitch != nil {
		chMap["record_switch"] = *upd.RecordSwitch
	}
	if upd.StreamMode != nil && strings.TrimSpace(*upd.StreamMode) != "" {
		chMap["stream_mode"] = strings.TrimSpace(*upd.StreamMode)
	}
	if upd.PreRecord != nil {
		chMap["prerecord"] = *upd.PreRecord
	}
	if upd.Redundancy != nil {
		if _, hasRedRec := chMap["redundancy_record"]; hasRedRec {
			chMap["redundancy_record"] = *upd.Redundancy
		} else {
			chMap["redundancy"] = *upd.Redundancy
		}
	}
	if upd.PackTime != nil {
		if _, hasPT := chMap["packet_time"]; hasPT {
			chMap["packet_time"] = *upd.PackTime
		} else {
			chMap["pack_time"] = *upd.PackTime
		}
	}
	_, err = c.Call(ctx, "RecordConfig/Set", map[string]any{
		"channel_info": map[string]any{chKey: chMap},
	})
	return err
}

// GetRecordSchedule reads /API/Schedules/Record/Get for a 0-based channel.
func (c *Client) GetRecordSchedule(ctx context.Context, channel int) (RecordScheduleChannel, error) {
	env, err := c.Call(ctx, "Schedules/Record/Get", map[string]any{})
	if err != nil {
		return RecordScheduleChannel{}, err
	}
	var payload struct {
		ChannelInfo map[string]RecordScheduleChannel `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return RecordScheduleChannel{}, fmt.Errorf("raysharp Schedules/Record/Get decode: %w", err)
	}
	chKey := ChannelKey(channel)
	if chSched, ok := payload.ChannelInfo[chKey]; ok {
		return chSched, nil
	}
	// Some IPC firmware returns top-level category[] directly.
	var top RecordScheduleChannel
	if json.Unmarshal(env.Data, &top) == nil && len(top.Category) > 0 {
		return top, nil
	}
	return RecordScheduleChannel{}, nil
}

// SetRecordSchedule writes one channel's schedule categories via /API/Schedules/Record/Set.
func (c *Client) SetRecordSchedule(ctx context.Context, channel int, sched RecordScheduleChannel) error {
	chKey := ChannelKey(channel)
	_, err := c.Call(ctx, "Schedules/Record/Set", map[string]any{
		"channel_info": map[string]any{
			chKey: sched,
		},
	})
	return err
}

// GetSystemRecordInfo reads live recording state from /API/SystemInfo/Record/Get.
func (c *Client) GetSystemRecordInfo(ctx context.Context) (map[int]SystemRecordChannelState, error) {
	env, err := c.Call(ctx, "SystemInfo/Record/Get", map[string]any{})
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	if err := json.Unmarshal(env.Data, &raw); err != nil {
		return nil, fmt.Errorf("raysharp SystemInfo/Record/Get decode: %w", err)
	}
	out := make(map[int]SystemRecordChannelState)

	parseEntry := func(chKey string, m map[string]any) {
		chIdx, ok := ParseChannelKey(chKey)
		if !ok {
			return
		}
		stateStr := flexAnyString(m["record_state"])
		if stateStr == "" {
			stateStr = flexAnyString(m["state"])
		}
		if stateStr == "" {
			stateStr = flexAnyString(m["status"])
		}
		low := strings.ToLower(stateStr)
		recording := false
		if b, ok := m["recording"].(bool); ok {
			recording = b
		} else if b, ok := m["record_switch"].(bool); ok {
			recording = b
		} else if low != "" && low != "off" && low != "norecord" && low != "no_record" && low != "none" && low != "stop" && low != "stopped" && low != "notconfigured" && low != "offline" {
			recording = true
		}
		out[chIdx] = SystemRecordChannelState{
			Channel:     chIdx,
			ChannelKey:  chKey,
			Recording:   recording,
			RecordState: stateStr,
			StreamMode:  flexAnyString(m["stream_mode"]),
			BitrateKbps: flexAnyInt(m["bitrate"]),
		}
	}

	if ci, ok := raw["channel_info"].(map[string]any); ok {
		for k, v := range ci {
			if m, ok := v.(map[string]any); ok {
				parseEntry(k, m)
			}
		}
	}
	if ri, ok := raw["record_info"].([]any); ok {
		for _, item := range ri {
			if m, ok := item.(map[string]any); ok {
				if chKey := flexAnyString(m["channel"]); chKey != "" {
					parseEntry(chKey, m)
				}
			}
		}
	}
	return out, nil
}

// ============================================================================
// 2. Full Audio Configuration (/API/DeviceConfig/Audio/{Range,Get,Set})
// ============================================================================

// AudioConfigFull aggregates DeviceConfig/Audio, stream audio flags, and siren state.
type AudioConfigFull struct {
	AudioType       string   `json:"audio_type"`
	InVolume        int      `json:"in_volume"`  // 0..10
	OutVolume       int      `json:"out_volume"` // 0..10
	AudioIn         string   `json:"audio_in"`   // "Mic By Camera" | "Line In"
	NoiseReduction  *bool    `json:"noise_reduction,omitempty"`
	SupportedCodecs []string `json:"supported_codecs"`
	MainAudioEnable bool     `json:"main_audio_enable"`
	SubAudioEnable  bool     `json:"sub_audio_enable"`
	SirenSwitch     *bool    `json:"siren_switch,omitempty"`
}

// AudioConfigFullUpdate carries partial updates for SetAudioConfigFull.
type AudioConfigFullUpdate struct {
	AudioType       *string
	InVolume        *int // 0..10
	OutVolume       *int // 0..10
	AudioIn         *string
	NoiseReduction  *bool
	MainAudioEnable *bool
	SubAudioEnable  *bool
	SirenSwitch     *bool
}

func normalizeRaysharpAudioCodec(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "G711A", "G.711A", "G711_ALAW":
		return "G.711A"
	case "G711U", "G.711U", "G711_ULAW", "G.711MU", "G711MU":
		return "G.711U"
	case "AAC":
		return "AAC"
	default:
		return strings.TrimSpace(raw)
	}
}

func formatRaysharpAudioCodecWire(canon string) string {
	switch strings.ToUpper(strings.TrimSpace(canon)) {
	case "G.711A", "G711A", "G711_ALAW":
		return "G711A"
	case "G.711U", "G711U", "G711_ULAW", "G.711MU", "G711MU":
		return "G711U"
	case "AAC":
		return "AAC"
	default:
		return strings.TrimSpace(canon)
	}
}

// GetAudioConfigFull reads DeviceConfig/Audio/{Get,Range}, MainStream/SubStream audio
// toggles, and AlarmConfig/Siren/Get (best-effort) for a channel.
func (c *Client) GetAudioConfigFull(ctx context.Context, channel int) (AudioConfigFull, error) {
	chKey := ChannelKey(channel)
	env, err := c.Call(ctx, "DeviceConfig/Audio/Get", map[string]any{})
	if err != nil {
		return AudioConfigFull{}, err
	}
	var payload struct {
		ChannelInfo map[string]map[string]any `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return AudioConfigFull{}, fmt.Errorf("raysharp DeviceConfig/Audio/Get decode: %w", err)
	}
	chMap, ok := payload.ChannelInfo[chKey]
	if !ok {
		return AudioConfigFull{}, fmt.Errorf("raysharp DeviceConfig/Audio/Get: channel %s not found: %w", chKey, ErrUnsupported)
	}
	if reason, _ := chMap["reason"].(string); reason != "" && chMap["audio_type"] == nil && chMap["in_volume"] == nil {
		return AudioConfigFull{}, &APIError{Path: "DeviceConfig/Audio/Get", Reason: reason}
	}

	out := AudioConfigFull{
		AudioType: normalizeRaysharpAudioCodec(flexAnyString(chMap["audio_type"])),
		InVolume:  flexAnyInt(chMap["in_volume"]),
		OutVolume: flexAnyInt(chMap["out_volume"]),
		AudioIn:   flexAnyString(chMap["audio_in"]),
	}
	if out.AudioType == "" {
		out.AudioType = "G.711A"
	}
	if nr, ok := chMap["noise_reduction"].(bool); ok {
		out.NoiseReduction = &nr
	} else if dn, ok := chMap["denoise"].(bool); ok {
		out.NoiseReduction = &dn
	}

	// Best-effort Range for supported codecs.
	if rngEnv, rErr := c.Call(ctx, "DeviceConfig/Audio/Range", map[string]any{}); rErr == nil {
		var rng struct {
			ChannelInfo struct {
				Items map[string]struct {
					Items struct {
						AudioType struct {
							Items []string `json:"items"`
						} `json:"audio_type"`
					} `json:"items"`
				} `json:"items"`
			} `json:"channel_info"`
		}
		if json.Unmarshal(rngEnv.Data, &rng) == nil {
			if ci, ok := rng.ChannelInfo.Items[chKey]; ok {
				for _, item := range ci.Items.AudioType.Items {
					out.SupportedCodecs = append(out.SupportedCodecs, normalizeRaysharpAudioCodec(item))
				}
			}
		}
	}
	if len(out.SupportedCodecs) == 0 {
		out.SupportedCodecs = []string{"G.711A", "G.711U"}
	}

	// Best-effort MainStream & SubStream audio enable flags.
	if ms, mErr := c.GetStreamInfo(ctx, channel, StreamMain); mErr == nil {
		out.MainAudioEnable = ms.AudioEnable
	}
	if ss, sErr := c.GetStreamInfo(ctx, channel, StreamSub1); sErr == nil {
		out.SubAudioEnable = ss.AudioEnable
	}

	// Best-effort AlarmConfig/Siren/Get.
	if sirenEnv, sErr := c.Call(ctx, "AlarmConfig/Siren/Get", map[string]any{}); sErr == nil {
		var sp struct {
			ChannelInfo map[string]map[string]any `json:"channel_info"`
			SirenSwitch *bool                     `json:"siren_switch"`
		}
		if json.Unmarshal(sirenEnv.Data, &sp) == nil {
			if cm, ok := sp.ChannelInfo[chKey]; ok {
				if b, ok := cm["siren_switch"].(bool); ok {
					out.SirenSwitch = &b
				}
			} else if sp.SirenSwitch != nil {
				out.SirenSwitch = sp.SirenSwitch
			}
		}
	}
	return out, nil
}

// SetAudioConfigFull applies partial updates across DeviceConfig/Audio/Set,
// MainStream/SubStream audio toggles, and optional AlarmConfig/Siren/Set.
func (c *Client) SetAudioConfigFull(ctx context.Context, channel int, upd AudioConfigFullUpdate) (AudioConfigFull, error) {
	chKey := ChannelKey(channel)
	needAudioSet := upd.AudioType != nil || upd.InVolume != nil || upd.OutVolume != nil || upd.AudioIn != nil || upd.NoiseReduction != nil
	if needAudioSet {
		env, err := c.Call(ctx, "DeviceConfig/Audio/Get", map[string]any{})
		if err != nil {
			return AudioConfigFull{}, err
		}
		var payload struct {
			ChannelInfo map[string]map[string]any `json:"channel_info"`
		}
		if err := json.Unmarshal(env.Data, &payload); err != nil {
			return AudioConfigFull{}, fmt.Errorf("raysharp DeviceConfig/Audio/Get decode: %w", err)
		}
		chMap, ok := payload.ChannelInfo[chKey]
		if !ok {
			return AudioConfigFull{}, fmt.Errorf("raysharp DeviceConfig/Audio/Get: channel %s not found: %w", chKey, ErrUnsupported)
		}
		if upd.AudioType != nil {
			chMap["audio_type"] = formatRaysharpAudioCodecWire(*upd.AudioType)
		}
		if upd.InVolume != nil {
			chMap["in_volume"] = *upd.InVolume
		}
		if upd.OutVolume != nil {
			chMap["out_volume"] = *upd.OutVolume
		}
		if upd.AudioIn != nil {
			chMap["audio_in"] = *upd.AudioIn
		}
		if upd.NoiseReduction != nil {
			if _, hasDN := chMap["denoise"]; hasDN {
				chMap["denoise"] = *upd.NoiseReduction
			} else {
				chMap["noise_reduction"] = *upd.NoiseReduction
			}
		}
		if _, err := c.Call(ctx, "DeviceConfig/Audio/Set", map[string]any{
			"channel_info": map[string]any{chKey: chMap},
		}); err != nil {
			return AudioConfigFull{}, err
		}
	}

	if upd.MainAudioEnable != nil {
		if err := c.mutateStreamChannel(ctx, channel, StreamMain, func(chMap map[string]any) error {
			chMap["audio"] = *upd.MainAudioEnable
			if _, hasEtr := chMap["etr_audio"]; hasEtr {
				chMap["etr_audio"] = *upd.MainAudioEnable
			}
			return nil
		}); err != nil {
			return AudioConfigFull{}, err
		}
	}
	if upd.SubAudioEnable != nil {
		if err := c.mutateStreamChannel(ctx, channel, StreamSub1, func(chMap map[string]any) error {
			chMap["audio"] = *upd.SubAudioEnable
			if _, hasEtr := chMap["etr_audio"]; hasEtr {
				chMap["etr_audio"] = *upd.SubAudioEnable
			}
			return nil
		}); err != nil {
			return AudioConfigFull{}, err
		}
	}
	if upd.SirenSwitch != nil {
		if sirenEnv, err := c.Call(ctx, "AlarmConfig/Siren/Get", map[string]any{}); err == nil {
			var sp struct {
				ChannelInfo map[string]map[string]any `json:"channel_info"`
			}
			if json.Unmarshal(sirenEnv.Data, &sp) == nil && sp.ChannelInfo[chKey] != nil {
				cm := sp.ChannelInfo[chKey]
				cm["siren_switch"] = *upd.SirenSwitch
				_, _ = c.Call(ctx, "AlarmConfig/Siren/Set", map[string]any{
					"channel_info": map[string]any{chKey: cm},
				})
			}
		}
	}
	return c.GetAudioConfigFull(ctx, channel)
}

// ============================================================================
// 3. Full OSD Configuration (/API/ChannelConfig/OSD/{Get,Set})
// ============================================================================

// OSDPos represents a 704x576 coordinate pair on Raysharp OSD elements.
type OSDPos struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// FullOSDConfig holds the full ChannelConfig/OSD/Get channel entry.
type FullOSDConfig struct {
	NameShow          bool   `json:"name_show"`
	NameText          string `json:"name_text"`
	NamePos           OSDPos `json:"name_pos"`
	DateTimeShow      bool   `json:"datetime_show"`
	DateFormat        string `json:"date_format"` // "YYYY-MM-DD" | "MM/DD/YYYY" | "DD/MM/YYYY"
	TimeFormat        int    `json:"time_format"` // 24 | 12
	DateTimePos       OSDPos `json:"datetime_pos"`
	AlarmShow         bool   `json:"alarm_show"`
	AlarmText         string `json:"alarm_text"`
	AlarmPos          OSDPos `json:"alarm_pos"`
	ShowWeek          bool   `json:"show_week"`
	RefreshRate       string `json:"refresh_rate"`
	PrivacyProtection bool   `json:"privacy_protection"`
}

// FullOSDUpdate carries partial updates for SetFullOSD.
type FullOSDUpdate struct {
	NameShow     *bool
	NameText     *string
	NameX        *int
	NameY        *int
	DateTimeShow *bool
	DateFormat   *string
	TimeFormat   *int // 12 or 24
	DateTimeX    *int
	DateTimeY    *int
	ShowWeek     *bool
	AlarmShow    *bool
	AlarmText    *string
}

func parseOSDPos(v any) OSDPos {
	m, ok := v.(map[string]any)
	if !ok {
		return OSDPos{}
	}
	return OSDPos{X: flexAnyInt(m["x"]), Y: flexAnyInt(m["y"])}
}

// GetFullOSD reads the full OSD configuration from /API/ChannelConfig/OSD/Get.
func (c *Client) GetFullOSD(ctx context.Context, channel int) (FullOSDConfig, error) {
	chKey := ChannelKey(channel)
	env, err := c.Call(ctx, "ChannelConfig/OSD/Get", map[string]any{})
	if err != nil {
		return FullOSDConfig{}, err
	}
	var payload struct {
		ChannelInfo map[string]map[string]any `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return FullOSDConfig{}, fmt.Errorf("raysharp ChannelConfig/OSD/Get decode: %w", err)
	}
	chMap, ok := payload.ChannelInfo[chKey]
	if !ok {
		return FullOSDConfig{}, fmt.Errorf("raysharp ChannelConfig/OSD/Get: channel %s not found: %w", chKey, ErrUnsupported)
	}
	if reason, _ := chMap["reason"].(string); reason != "" && chMap["name"] == nil && chMap["datetime"] == nil {
		return FullOSDConfig{}, &APIError{Path: "ChannelConfig/OSD/Get", Reason: reason}
	}

	out := FullOSDConfig{
		DateFormat:  "YYYY-MM-DD",
		TimeFormat:  24,
		RefreshRate: flexAnyString(chMap["refresh_rate"]),
	}
	if pp, ok := chMap["privacy_protection"].(bool); ok {
		out.PrivacyProtection = pp
	}
	if nm, ok := chMap["name"].(map[string]any); ok {
		out.NameShow, _ = nm["show"].(bool)
		out.NameText = flexAnyString(nm["text"])
		out.NamePos = parseOSDPos(nm["pos"])
	}
	if dt, ok := chMap["datetime"].(map[string]any); ok {
		out.DateTimeShow, _ = dt["show"].(bool)
		if df := flexAnyString(dt["date_format"]); df != "" {
			out.DateFormat = df
		}
		if tf := flexAnyInt(dt["time_format"]); tf == 12 || tf == 24 {
			out.TimeFormat = tf
		}
		out.DateTimePos = parseOSDPos(dt["pos"])
		if wk, ok := dt["show_week"].(bool); ok {
			out.ShowWeek = wk
		} else if wk, ok := dt["week_show"].(bool); ok {
			out.ShowWeek = wk
		}
	}
	if al, ok := chMap["alarm"].(map[string]any); ok {
		out.AlarmShow, _ = al["show"].(bool)
		out.AlarmText = flexAnyString(al["text"])
		out.AlarmPos = parseOSDPos(al["pos"])
	}
	return out, nil
}

// SetFullOSD performs a GET-Modify-SET on /API/ChannelConfig/OSD/Set for one channel.
func (c *Client) SetFullOSD(ctx context.Context, channel int, upd FullOSDUpdate) (FullOSDConfig, error) {
	chKey := ChannelKey(channel)
	env, err := c.Call(ctx, "ChannelConfig/OSD/Get", map[string]any{})
	if err != nil {
		return FullOSDConfig{}, err
	}
	var payload struct {
		ChannelInfo map[string]map[string]any `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return FullOSDConfig{}, fmt.Errorf("raysharp ChannelConfig/OSD/Get decode: %w", err)
	}
	chMap, ok := payload.ChannelInfo[chKey]
	if !ok {
		return FullOSDConfig{}, fmt.Errorf("raysharp ChannelConfig/OSD/Get: channel %s not found: %w", chKey, ErrUnsupported)
	}

	if upd.NameShow != nil || upd.NameText != nil || upd.NameX != nil || upd.NameY != nil {
		nm, _ := chMap["name"].(map[string]any)
		if nm == nil {
			nm = map[string]any{"pos": map[string]any{"x": 290, "y": 0}}
		}
		if upd.NameShow != nil {
			nm["show"] = *upd.NameShow
		}
		if upd.NameText != nil {
			nm["text"] = *upd.NameText
		}
		if upd.NameX != nil || upd.NameY != nil {
			pos, _ := nm["pos"].(map[string]any)
			if pos == nil {
				pos = map[string]any{"x": 0, "y": 0}
			}
			if upd.NameX != nil {
				pos["x"] = *upd.NameX
			}
			if upd.NameY != nil {
				pos["y"] = *upd.NameY
			}
			nm["pos"] = pos
		}
		chMap["name"] = nm
	}

	if upd.DateTimeShow != nil || upd.DateFormat != nil || upd.TimeFormat != nil || upd.DateTimeX != nil || upd.DateTimeY != nil || upd.ShowWeek != nil {
		dt, _ := chMap["datetime"].(map[string]any)
		if dt == nil {
			dt = map[string]any{"date_format": "YYYY-MM-DD", "time_format": 24, "pos": map[string]any{"x": 390, "y": 0}}
		}
		if upd.DateTimeShow != nil {
			dt["show"] = *upd.DateTimeShow
		}
		if upd.DateFormat != nil {
			dt["date_format"] = *upd.DateFormat
		}
		if upd.TimeFormat != nil {
			dt["time_format"] = *upd.TimeFormat
		}
		if upd.ShowWeek != nil {
			if _, hasWS := dt["week_show"]; hasWS {
				dt["week_show"] = *upd.ShowWeek
			} else if _, hasSW := dt["show_week"]; hasSW {
				dt["show_week"] = *upd.ShowWeek
			}
		}
		if upd.DateTimeX != nil || upd.DateTimeY != nil {
			pos, _ := dt["pos"].(map[string]any)
			if pos == nil {
				pos = map[string]any{"x": 0, "y": 0}
			}
			if upd.DateTimeX != nil {
				pos["x"] = *upd.DateTimeX
			}
			if upd.DateTimeY != nil {
				pos["y"] = *upd.DateTimeY
			}
			dt["pos"] = pos
		}
		chMap["datetime"] = dt
	}

	if upd.AlarmShow != nil || upd.AlarmText != nil {
		al, _ := chMap["alarm"].(map[string]any)
		if al == nil {
			al = map[string]any{"pos": map[string]any{"x": 0, "y": 50}}
		}
		if upd.AlarmShow != nil {
			al["show"] = *upd.AlarmShow
		}
		if upd.AlarmText != nil {
			al["text"] = *upd.AlarmText
		}
		chMap["alarm"] = al
	}

	if _, err := c.Call(ctx, "ChannelConfig/OSD/Set", map[string]any{
		"channel_info": map[string]any{chKey: chMap},
	}); err != nil {
		return FullOSDConfig{}, err
	}
	return c.GetFullOSD(ctx, channel)
}

// ============================================================================
// 4. Privacy Mask (/API/ChannelConfig/VideoCover/{Range,Get,Set}, 704x576 PAL)
// ============================================================================

// PrivacyMaskRect is a canonical 704x576 PAL rectangle in VideoCover.
type PrivacyMaskRect struct {
	Left   int `json:"left"`
	Top    int `json:"top"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// PrivacyMaskZoneItem matches one slot in VideoCover.zone_info[].
type PrivacyMaskZoneItem struct {
	ZoneNo     int             `json:"zone_no"`
	ZoneEnable bool            `json:"zone_enable"`
	Rect       PrivacyMaskRect `json:"rect"`
}

// PrivacyMaskConfig holds /API/ChannelConfig/VideoCover/Get state for one channel.
type PrivacyMaskConfig struct {
	Enabled  bool                  `json:"enabled"`
	MaxZones int                   `json:"max_zones"`
	CanvasW  int                   `json:"canvas_w"`
	CanvasH  int                   `json:"canvas_h"`
	Zones    []PrivacyMaskZoneItem `json:"zones"`
}

type videoCoverRangeInfo struct {
	maxZones int
	canvasW  int
	canvasH  int
}

func rsClampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func rsNormalizeCanvasDim(v, fallback int) int {
	if v <= 0 {
		return fallback
	}
	switch v {
	case 703, 704:
		return CanonicalPALWidth
	case 575, 576:
		return CanonicalPALHeight
	case 9999, 10000:
		return 10000
	case 99, 100:
		return 100
	default:
		return v
	}
}

func rsScalePrivacyRect(r PrivacyMaskRect, srcW, srcH, dstW, dstH int) PrivacyMaskRect {
	if r.Width <= 0 || r.Height <= 0 || srcW <= 0 || srcH <= 0 || dstW <= 0 || dstH <= 0 {
		return PrivacyMaskRect{}
	}
	if srcW == dstW && srcH == dstH {
		l := rsClampInt(r.Left, 0, dstW)
		t := rsClampInt(r.Top, 0, dstH)
		w := rsClampInt(r.Width, 0, dstW-l)
		h := rsClampInt(r.Height, 0, dstH-t)
		return PrivacyMaskRect{Left: l, Top: t, Width: w, Height: h}
	}
	sx1 := rsClampInt(r.Left, 0, srcW)
	sy1 := rsClampInt(r.Top, 0, srcH)
	sx2 := rsClampInt(r.Left+r.Width, sx1, srcW)
	sy2 := rsClampInt(r.Top+r.Height, sy1, srcH)

	x1 := rsClampInt(int(math.Round(float64(sx1)*float64(dstW)/float64(srcW))), 0, dstW)
	y1 := rsClampInt(int(math.Round(float64(sy1)*float64(dstH)/float64(srcH))), 0, dstH)
	x2 := rsClampInt(int(math.Round(float64(sx2)*float64(dstW)/float64(srcW))), x1, dstW)
	y2 := rsClampInt(int(math.Round(float64(sy2)*float64(dstH)/float64(srcH))), y1, dstH)

	if sx2 > sx1 && x2 <= x1 {
		if x1 < dstW {
			x2 = x1 + 1
		} else {
			x1 = dstW - 1
			x2 = dstW
		}
	}
	if sy2 > sy1 && y2 <= y1 {
		if y1 < dstH {
			y2 = y1 + 1
		} else {
			y1 = dstH - 1
			y2 = dstH
		}
	}
	return PrivacyMaskRect{Left: x1, Top: y1, Width: x2 - x1, Height: y2 - y1}
}

func (c *Client) callVideoCoverGet(ctx context.Context) (string, *APIEnvelope, error) {
	env, err := c.Call(ctx, "ChannelConfig/VideoCover/Get", map[string]any{})
	if err == nil {
		return "ChannelConfig/VideoCover", env, nil
	}
	if errors.Is(err, ErrUnsupported) {
		if env2, err2 := c.Call(ctx, "Display/VideoCover/Get", map[string]any{}); err2 == nil {
			return "Display/VideoCover", env2, nil
		}
	}
	return "ChannelConfig/VideoCover", nil, err
}

func rsExtractVideoCoverChannelMap(raw json.RawMessage, channel int, chKey string) (chMap map[string]any, wrapped bool, err error) {
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, false, err
	}
	if ci, ok := top["channel_info"].(map[string]any); ok {
		cm, exists := ci[chKey].(map[string]any)
		if !exists {
			return nil, true, fmt.Errorf("raysharp VideoCover/Get: channel %s not found: %w", chKey, ErrUnsupported)
		}
		return cm, true, nil
	}
	// Single-channel flat IPC fallback (when channel_info wrapper is absent).
	if channel == 0 {
		if _, hasZI := top["zone_info"]; hasZI {
			return top, false, nil
		}
		if _, hasEn := top["privacy_zone_enable"]; hasEn {
			return top, false, nil
		}
	}
	return nil, false, fmt.Errorf("raysharp VideoCover/Get: channel %s not found: %w", chKey, ErrUnsupported)
}

func rsVideoCoverEnableKey(chMap map[string]any) (string, bool) {
	for _, k := range []string{"privacy_zone_enable", "video_cover_enable", "switch", "enable"} {
		if v, ok := chMap[k]; ok {
			b, _ := v.(bool)
			return k, b
		}
	}
	return "privacy_zone_enable", false
}

func rsVideoCoverZoneEnableKey(zm map[string]any) (string, bool) {
	for _, k := range []string{"zone_enable", "enable", "switch"} {
		if v, ok := zm[k]; ok {
			b, _ := v.(bool)
			return k, b
		}
	}
	return "zone_enable", false
}

func rsParseVideoCoverRectMap(rm map[string]any) (PrivacyMaskRect, bool) {
	if rm == nil {
		return PrivacyMaskRect{}, false
	}
	_, hasLeft := rm["left"]
	_, hasTop := rm["top"]
	_, hasWidth := rm["width"]
	_, hasHeight := rm["height"]
	if hasLeft || hasTop || hasWidth || hasHeight {
		return PrivacyMaskRect{
			Left:   flexAnyInt(rm["left"]),
			Top:    flexAnyInt(rm["top"]),
			Width:  flexAnyInt(rm["width"]),
			Height: flexAnyInt(rm["height"]),
		}, false
	}
	_, hasX := rm["x"]
	_, hasY := rm["y"]
	_, hasW := rm["w"]
	_, hasH := rm["h"]
	if hasX || hasY || hasW || hasH {
		return PrivacyMaskRect{
			Left:   flexAnyInt(rm["x"]),
			Top:    flexAnyInt(rm["y"]),
			Width:  flexAnyInt(rm["w"]),
			Height: flexAnyInt(rm["h"]),
		}, true
	}
	return PrivacyMaskRect{}, false
}

func rsWriteVideoCoverRectMap(existing map[string]any, r PrivacyMaskRect) map[string]any {
	out := make(map[string]any, 4)
	for k, v := range existing {
		out[k] = v
	}
	_, useXYWH := rsParseVideoCoverRectMap(existing)
	if useXYWH {
		out["x"] = r.Left
		out["y"] = r.Top
		out["w"] = r.Width
		out["h"] = r.Height
		return out
	}
	out["left"] = r.Left
	out["top"] = r.Top
	out["width"] = r.Width
	out["height"] = r.Height
	return out
}

func (c *Client) getVideoCoverRange(ctx context.Context, prefix, chKey string) videoCoverRangeInfo {
	info := videoCoverRangeInfo{
		canvasW: CanonicalPALWidth,
		canvasH: CanonicalPALHeight,
	}
	rngEnv, err := c.Call(ctx, prefix+"/Range", map[string]any{})
	if err != nil {
		return info
	}
	var root map[string]any
	if json.Unmarshal(rngEnv.Data, &root) != nil {
		return info
	}

	var zi map[string]any
	if ci, ok := root["channel_info"].(map[string]any); ok {
		if items, ok := ci["items"].(map[string]any); ok {
			chNode, ok := items[chKey].(map[string]any)
			if !ok {
				chNode, _ = items["CH1"].(map[string]any)
			}
			if chNode != nil {
				if sub, ok := chNode["items"].(map[string]any); ok {
					zi, _ = sub["zone_info"].(map[string]any)
				}
				if zi == nil {
					zi, _ = chNode["zone_info"].(map[string]any)
				}
			}
		} else if chNode, ok := ci[chKey].(map[string]any); ok {
			zi, _ = chNode["zone_info"].(map[string]any)
		}
	}
	if zi == nil {
		zi, _ = root["zone_info"].(map[string]any)
	}
	if zi == nil {
		return info
	}

	for _, k := range []string{"max_size", "max_len", "max_num", "max"} {
		if v := flexAnyInt(zi[k]); v > info.maxZones {
			info.maxZones = v
		}
	}

	// Optional native coordinate bounds from zone_info.items.rect.items.{left,top,width,height}.max
	var rectItems map[string]any
	if zItems, ok := zi["items"].(map[string]any); ok {
		if rNode, ok := zItems["rect"].(map[string]any); ok {
			if rSub, ok := rNode["items"].(map[string]any); ok {
				rectItems = rSub
			} else {
				rectItems = rNode
			}
		}
	}
	if rectItems != nil {
		var maxW, maxH int
		for _, k := range []string{"left", "width", "x", "w"} {
			if m, ok := rectItems[k].(map[string]any); ok {
				if v := flexAnyInt(m["max"]); v > maxW {
					maxW = v
				}
			}
		}
		for _, k := range []string{"top", "height", "y", "h"} {
			if m, ok := rectItems[k].(map[string]any); ok {
				if v := flexAnyInt(m["max"]); v > maxH {
					maxH = v
				}
			}
		}
		if maxW > 0 && maxH > 0 {
			info.canvasW = rsNormalizeCanvasDim(maxW, CanonicalPALWidth)
			info.canvasH = rsNormalizeCanvasDim(maxH, CanonicalPALHeight)
		}
	}
	return info
}

// GetPrivacyMask reads /API/ChannelConfig/VideoCover/Get (with Display/VideoCover
// fallback) and /Range for maxZones and native coordinate bounds, returning zones
// on the canonical 704x576 PAL canvas.
func (c *Client) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	chKey := ChannelKey(channel)
	prefix, env, err := c.callVideoCoverGet(ctx)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	chMap, _, err := rsExtractVideoCoverChannelMap(env.Data, channel, chKey)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	rawSlots, _ := chMap["zone_info"].([]any)
	if reason, _ := chMap["reason"].(string); reason != "" && len(rawSlots) == 0 {
		return PrivacyMaskConfig{}, &APIError{Path: prefix + "/Get", Reason: reason}
	}

	rng := c.getVideoCoverRange(ctx, prefix, chKey)
	maxZones := len(rawSlots)
	if rng.maxZones > maxZones {
		maxZones = rng.maxZones
	}
	if maxZones <= 0 {
		maxZones = 4
	}

	_, enabled := rsVideoCoverEnableKey(chMap)
	active := make([]PrivacyMaskZoneItem, 0, len(rawSlots))
	for i, rawSlot := range rawSlots {
		zm, ok := rawSlot.(map[string]any)
		if !ok {
			continue
		}
		_, zEn := rsVideoCoverZoneEnableKey(zm)
		rm, _ := zm["rect"].(map[string]any)
		rawRect, _ := rsParseVideoCoverRectMap(rm)
		if !zEn || rawRect.Width <= 0 || rawRect.Height <= 0 {
			continue
		}
		canonRect := rsScalePrivacyRect(rawRect, rng.canvasW, rng.canvasH, CanonicalPALWidth, CanonicalPALHeight)
		if canonRect.Width <= 0 || canonRect.Height <= 0 {
			continue
		}
		zNo := flexAnyInt(zm["zone_no"])
		if zNo == 0 {
			zNo = i + 1
		}
		active = append(active, PrivacyMaskZoneItem{
			ZoneNo:     zNo,
			ZoneEnable: true,
			Rect:       canonRect,
		})
	}
	return PrivacyMaskConfig{
		Enabled:  enabled,
		MaxZones: maxZones,
		CanvasW:  CanonicalPALWidth,
		CanvasH:  CanonicalPALHeight,
		Zones:    active,
	}, nil
}

// SetPrivacyMask writes /API/ChannelConfig/VideoCover/Set (or Display/VideoCover/Set)
// using lossless GET-Modify-SET, respecting /Range max_size (e.g. 4 on IPC, 6-8 on NVR),
// preserving fixed slot count and unknown sibling slot fields, zeroing/disabling unused
// trailing slots, and returning live read-back state. Passing zones == nil preserves
// existing rectangles; passing an empty non-nil slice clears all slots.
func (c *Client) SetPrivacyMask(ctx context.Context, channel int, enabled *bool, zones *[]PrivacyMaskRect) (PrivacyMaskConfig, error) {
	if enabled == nil && zones == nil {
		return c.GetPrivacyMask(ctx, channel)
	}
	chKey := ChannelKey(channel)
	prefix, env, err := c.callVideoCoverGet(ctx)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	chMap, wrapped, err := rsExtractVideoCoverChannelMap(env.Data, channel, chKey)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	existingSlots, _ := chMap["zone_info"].([]any)
	if reason, _ := chMap["reason"].(string); reason != "" && chMap["zone_info"] == nil {
		return PrivacyMaskConfig{}, &APIError{Path: prefix + "/Get", Reason: reason}
	}

	rng := c.getVideoCoverRange(ctx, prefix, chKey)
	maxZones := 4
	if len(existingSlots) > maxZones {
		maxZones = len(existingSlots)
	}
	if rng.maxZones > maxZones {
		maxZones = rng.maxZones
	}

	enKey, _ := rsVideoCoverEnableKey(chMap)
	if enabled != nil {
		chMap[enKey] = *enabled
	}
	if zones != nil {
		in := *zones
		if len(in) > maxZones {
			return PrivacyMaskConfig{}, fmt.Errorf("raysharp VideoCover: %d zones exceed max %d: %w", len(in), maxZones, ErrInvalidParam)
		}
		for i, r := range in {
			if r.Left < 0 || r.Top < 0 || r.Width <= 0 || r.Height <= 0 ||
				r.Left+r.Width > CanonicalPALWidth || r.Top+r.Height > CanonicalPALHeight {
				return PrivacyMaskConfig{}, fmt.Errorf("raysharp VideoCover: zone[%d] out of 704x576 bounds: %w", i, ErrInvalidParam)
			}
		}

		// Preserve device's zone_no base (1-based standard, or 0-based if existing[0].zone_no==0).
		zoneNoBase := 1
		if len(existingSlots) > 0 {
			if sm0, ok := existingSlots[0].(map[string]any); ok {
				if _, hasZN := sm0["zone_no"]; hasZN && flexAnyInt(sm0["zone_no"]) == 0 {
					zoneNoBase = 0
				}
			}
		}

		targetSlots := len(existingSlots)
		if targetSlots < maxZones {
			targetSlots = maxZones
		}
		slots := make([]map[string]any, 0, targetSlots)
		for i := 0; i < targetSlots; i++ {
			slot := make(map[string]any)
			var existingRect map[string]any
			if i < len(existingSlots) {
				if sm, ok := existingSlots[i].(map[string]any); ok {
					for k, v := range sm {
						slot[k] = v
					}
					existingRect, _ = sm["rect"].(map[string]any)
				}
			}
			if _, hasZN := slot["zone_no"]; !hasZN {
				slot["zone_no"] = i + zoneNoBase
			}
			zEnKey, _ := rsVideoCoverZoneEnableKey(slot)
			if i < len(in) {
				wireRect := rsScalePrivacyRect(in[i], CanonicalPALWidth, CanonicalPALHeight, rng.canvasW, rng.canvasH)
				slot[zEnKey] = true
				slot["rect"] = rsWriteVideoCoverRectMap(existingRect, wireRect)
			} else {
				slot[zEnKey] = false
				slot["rect"] = rsWriteVideoCoverRectMap(existingRect, PrivacyMaskRect{})
			}
			slots = append(slots, slot)
		}
		chMap["zone_info"] = slots
	}
	delete(chMap, "reason")

	var setBody map[string]any
	if wrapped {
		setBody = map[string]any{"channel_info": map[string]any{chKey: chMap}}
	} else {
		setBody = chMap
	}
	if _, err := c.Call(ctx, prefix+"/Set", setBody); err != nil {
		return PrivacyMaskConfig{}, err
	}
	return c.GetPrivacyMask(ctx, channel)
}

// ============================================================================
// 5. Motion Detection (/API/Event/SettingConfig + AlarmLinkage + Plan)
// ============================================================================

// MotionConfig holds MotionDetection settings, resampled 18x22 grid, and linkages.
type MotionConfig struct {
	Enabled        bool
	SensitivityRaw int // Raysharp 1..8
	MBRow          int
	MBCol          int
	RegionLen      int
	FullScreen     bool
	Grid           [][]bool // canonical 18x22
	CellCount      int
	RecordTrigger  bool
	NotifyCenter   bool
	AudibleWarning bool
	MonitorWarning bool
	EmailWarning   bool
	Schedule24x7   bool
}

// MotionConfigUpdate carries partial updates for SetMotionConfig.
type MotionConfigUpdate struct {
	Enabled        *bool
	SensitivityRaw *int // 1..8
	FullScreen     *bool
	Grid           [][]bool // canonical 18x22
	RecordTrigger  *bool
	NotifyCenter   *bool
	AudibleWarning *bool
	MonitorWarning *bool
	EmailWarning   *bool
	Schedule24x7   *bool
}

// RegionSettingToGrid18x22 resamples a flat Raysharp region_setting[] (e.g.
// 30x44 padded to 1600 ints) into the canonical 18x22 boolean grid.
func RegionSettingToGrid18x22(region []int, mbRow, mbCol int) ([][]bool, int, bool) {
	if mbRow <= 0 {
		mbRow = CanonicalMotionRows
	}
	if mbCol <= 0 {
		mbCol = CanonicalMotionCols
	}
	grid := make([][]bool, CanonicalMotionRows)
	count := 0
	for r := 0; r < CanonicalMotionRows; r++ {
		grid[r] = make([]bool, CanonicalMotionCols)
		srcR := (r*mbRow + mbRow/2) / CanonicalMotionRows
		if srcR >= mbRow {
			srcR = mbRow - 1
		}
		for c := 0; c < CanonicalMotionCols; c++ {
			srcC := (c*mbCol + mbCol/2) / CanonicalMotionCols
			if srcC >= mbCol {
				srcC = mbCol - 1
			}
			idx := srcR*mbCol + srcC
			if idx >= 0 && idx < len(region) && region[idx] != 0 {
				grid[r][c] = true
				count++
			}
		}
	}
	return grid, count, count == CanonicalMotionRows*CanonicalMotionCols
}

// Grid18x22ToRegionSetting resamples a canonical 18x22 boolean grid into a flat
// Raysharp region_setting[] of dimension mbRow x mbCol (padded to totalLen).
// Round-tripping 18x22 -> 30x44 -> 18x22 via RegionSettingToGrid18x22 is exact.
func Grid18x22ToRegionSetting(grid [][]bool, mbRow, mbCol, totalLen int) []int {
	if mbRow <= 0 {
		mbRow = 30
	}
	if mbCol <= 0 {
		mbCol = 44
	}
	if totalLen < mbRow*mbCol {
		totalLen = mbRow * mbCol
	}
	out := make([]int, totalLen)
	rows := len(grid)
	if rows == 0 {
		return out
	}
	cols := len(grid[0])
	if cols == 0 {
		return out
	}
	for r := 0; r < mbRow; r++ {
		srcR := r * rows / mbRow
		if srcR >= rows {
			srcR = rows - 1
		}
		for c := 0; c < mbCol; c++ {
			srcC := c * cols / mbCol
			if srcC >= cols {
				srcC = cols - 1
			}
			if grid[srcR][srcC] {
				out[r*mbCol+c] = 1
			}
		}
	}
	return out
}

func isRaysharpBuzzerActive(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s != "" && s != "0" && s != "off" && s != "false" && s != "close"
	case float64:
		return x > 0
	case int:
		return x > 0
	default:
		return false
	}
}

func parseIntSliceAny(v any) []int {
	arr, ok := v.([]any)
	if !ok {
		if ints, ok := v.([]int); ok {
			return ints
		}
		return nil
	}
	out := make([]int, len(arr))
	for i, item := range arr {
		out[i] = flexAnyInt(item)
	}
	return out
}

func parseStringSliceAny(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		if ss, ok := v.([]string); ok {
			return ss
		}
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s := flexAnyString(item); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// GetMotionConfig reads MotionDetection settings via /API/Event/SettingConfig/Get
// plus linkages via /API/Event/AlarmLinkage/Get and schedule via /API/Event/Plan/Get.
// (Never calls /API/AlarmConfig/Motion which is 404 on NVR / 400 on IPC.)
func (c *Client) GetMotionConfig(ctx context.Context, channel int) (MotionConfig, error) {
	data, _, err := c.GetAISetting(ctx, channel, "MotionDetection")
	if err != nil {
		return MotionConfig{}, err
	}
	if reason, _ := data["reason"].(string); reason != "" && data["switch"] == nil && data["sensitivity"] == nil {
		return MotionConfig{}, &APIError{Path: "Event/SettingConfig/Get", Reason: reason}
	}

	mbRow := flexAnyInt(data["mbrow"])
	if mbRow <= 0 {
		mbRow = 30
	}
	mbCol := flexAnyInt(data["mbcol"])
	if mbCol <= 0 {
		mbCol = 44
	}
	region := parseIntSliceAny(data["region_setting"])
	regionLen := len(region)
	if regionLen == 0 {
		regionLen = mbRow * mbCol
	}
	grid, count, full := RegionSettingToGrid18x22(region, mbRow, mbCol)

	sens := flexAnyInt(data["sensitivity"])
	if sens <= 0 {
		sens = 4
	}
	sw, _ := data["switch"].(bool)

	out := MotionConfig{
		Enabled:        sw,
		SensitivityRaw: sens,
		MBRow:          mbRow,
		MBCol:          mbCol,
		RegionLen:      regionLen,
		FullScreen:     full,
		Grid:           grid,
		CellCount:      count,
		Schedule24x7:   true,
	}

	if lnk, lErr := c.GetAIAlarmLinkage(ctx, channel, "MotionDetection"); lErr == nil && lnk != nil {
		out.RecordTrigger, _ = lnk["record_enable"].(bool)
		out.MonitorWarning, _ = lnk["show_message"].(bool)
		out.EmailWarning, _ = lnk["send_email"].(bool)
		httpL, _ := lnk["http_listening"].(bool)
		ftpUp, _ := lnk["ftp_picture_upload"].(bool)
		out.NotifyCenter = httpL || ftpUp
		sirenOn, _ := lnk["siren"].(bool)
		out.AudibleWarning = isRaysharpBuzzerActive(lnk["buzzer"]) || sirenOn
	}

	// Best-effort schedule check from Event/Plan/Get.
	chKey := ChannelKey(channel)
	if planEnv, pErr := c.Call(ctx, "Event/Plan/Get", map[string]any{
		"channel": chKey,
		"ability": "MotionDetection",
	}); pErr == nil {
		var planPayload struct {
			ChannelInfo map[string]struct {
				ScheduleList []RecordScheduleEntry `json:"schedule_list"`
				Category     []RecordScheduleCategory `json:"category"`
			} `json:"channel_info"`
		}
		if json.Unmarshal(planEnv.Data, &planPayload) == nil {
			if cp, ok := planPayload.ChannelInfo[chKey]; ok {
				entries := cp.ScheduleList
				if len(entries) == 0 && len(cp.Category) > 0 {
					entries = cp.Category[0].ScheduleList
				}
				if len(entries) > 0 {
					out.Schedule24x7 = isScheduleEntries24x7(entries)
				}
			}
		}
	}
	return out, nil
}

func isScheduleEntries24x7(entries []RecordScheduleEntry) bool {
	days := map[string]bool{}
	for _, e := range entries {
		if !e.Enable {
			continue
		}
		if e.StartTime <= 0 && e.EndTime >= 1439 {
			for _, wd := range e.Weekday {
				days[strings.ToLower(strings.TrimSpace(wd))] = true
			}
		}
	}
	return len(days) >= 7
}

// SetMotionConfig updates MotionDetection via /API/Event/SettingConfig/Set,
// /API/Event/AlarmLinkage/Set, and optional /API/Event/Plan/Set.
func (c *Client) SetMotionConfig(ctx context.Context, channel int, upd MotionConfigUpdate) (MotionConfig, error) {
	needSetting := upd.Enabled != nil || upd.SensitivityRaw != nil || upd.FullScreen != nil || upd.Grid != nil
	if needSetting {
		cur, _, err := c.GetAISetting(ctx, channel, "MotionDetection")
		if err != nil {
			return MotionConfig{}, err
		}
		mbRow := flexAnyInt(cur["mbrow"])
		if mbRow <= 0 {
			mbRow = 30
		}
		mbCol := flexAnyInt(cur["mbcol"])
		if mbCol <= 0 {
			mbCol = 44
		}
		origRegion := parseIntSliceAny(cur["region_setting"])
		totalLen := len(origRegion)
		if totalLen < mbRow*mbCol {
			totalLen = mbRow * mbCol
		}

		changes := map[string]any{}
		if upd.Enabled != nil {
			changes["switch"] = *upd.Enabled
		}
		if upd.SensitivityRaw != nil {
			changes["sensitivity"] = *upd.SensitivityRaw
		}
		if upd.FullScreen != nil {
			reg := make([]int, totalLen)
			if *upd.FullScreen {
				for i := 0; i < mbRow*mbCol; i++ {
					reg[i] = 1
				}
			}
			changes["region_setting"] = reg
		} else if upd.Grid != nil {
			changes["region_setting"] = Grid18x22ToRegionSetting(upd.Grid, mbRow, mbCol, totalLen)
		}
		if _, err := c.SetAISetting(ctx, channel, "MotionDetection", changes); err != nil {
			return MotionConfig{}, err
		}
	}

	needLinkage := upd.RecordTrigger != nil || upd.NotifyCenter != nil || upd.AudibleWarning != nil ||
		upd.MonitorWarning != nil || upd.EmailWarning != nil
	if needLinkage {
		curLnk, lErr := c.GetAIAlarmLinkage(ctx, channel, "MotionDetection")
		if lErr != nil {
			return MotionConfig{}, lErr
		}
		changes := map[string]any{}
		if upd.RecordTrigger != nil {
			changes["record_enable"] = *upd.RecordTrigger
		}
		if upd.NotifyCenter != nil {
			changes["http_listening"] = *upd.NotifyCenter
		}
		if upd.MonitorWarning != nil {
			changes["show_message"] = *upd.MonitorWarning
		}
		if upd.EmailWarning != nil {
			changes["send_email"] = *upd.EmailWarning
		}
		if upd.AudibleWarning != nil {
			// Preserve buzzer wire type (bool vs string seconds "0"|"10")
			if curLnk != nil {
				if _, isStr := curLnk["buzzer"].(string); isStr {
					if *upd.AudibleWarning {
						changes["buzzer"] = "10"
					} else {
						changes["buzzer"] = "0"
					}
				} else {
					changes["buzzer"] = *upd.AudibleWarning
				}
				if _, hasSiren := curLnk["siren"]; hasSiren {
					changes["siren"] = *upd.AudibleWarning
				}
			} else {
				changes["buzzer"] = *upd.AudibleWarning
			}
		}
		if _, err := c.SetAIAlarmLinkage(ctx, channel, "MotionDetection", changes); err != nil {
			return MotionConfig{}, err
		}
	}

	if upd.Schedule24x7 != nil {
		chKey := ChannelKey(channel)
		entry := RecordScheduleEntry{
			Enable:    *upd.Schedule24x7,
			Weekday:   []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
			StartTime: 0,
			EndTime:   1440,
		}
		_, _ = c.Call(ctx, "Event/Plan/Set", map[string]any{
			"channel": chKey,
			"ability": "MotionDetection",
			"channel_info": map[string]any{
				chKey: map[string]any{
					"schedule_list": []RecordScheduleEntry{entry},
				},
			},
		})
	}
	return c.GetMotionConfig(ctx, channel)
}

// ============================================================================
// 6. Smart Motion Detection (Dual-Path: MotionDetection SMD + HumanVehicle PVD)
// ============================================================================

// SMDConfig represents live Raysharp Smart Motion Detection (Human/Vehicle).
type SMDConfig struct {
	Enabled     bool
	Sensitivity string // "Low" | "Middle" | "High"
	Human       bool
	Vehicle     bool
	Supported   bool
	TableName   string // "MotionDetection:SMD" | "HumanVehicle"
}

// SMDUpdate carries partial updates for SetSMD.
type SMDUpdate struct {
	Enabled     *bool
	Sensitivity *string
	Human       *bool
	Vehicle     *bool
}

func smdSensFrom1To8(v int) string {
	switch {
	case v <= 2:
		return "Low"
	case v >= 6:
		return "High"
	default:
		return "Middle"
	}
}

func smdSensTo1To8(label string) int {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "low":
		return 2
	case "high":
		return 7
	default:
		return 5
	}
}

func smdSensFrom1To100(v int) string {
	switch {
	case v <= 33:
		return "Low"
	case v >= 67:
		return "High"
	default:
		return "Middle"
	}
}

func smdSensTo1To100(label string) int {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "low":
		return 25
	case "high":
		return 80
	default:
		return 50
	}
}

func hasSMDTarget(targets []string, want string) bool {
	for _, t := range targets {
		low := strings.ToLower(strings.TrimSpace(t))
		switch want {
		case "human":
			if strings.Contains(low, "pedestrian") || strings.Contains(low, "human") || strings.Contains(low, "person") {
				return true
			}
		case "vehicle":
			if strings.Contains(low, "vehicle") || strings.Contains(low, "car") || strings.Contains(low, "motor") {
				return true
			}
		}
	}
	return false
}

// GetSMD reads Smart Motion Detection using live-verified dual paths:
//  1. Primary: Event/SettingConfig/Get (ability:"MotionDetection") when
//     smart_motion_detection or target_type is present.
//  2. Fallback: Event/SettingConfig/Get (ability:"HumanVehicle").
func (c *Client) GetSMD(ctx context.Context, channel int) (SMDConfig, error) {
	md, _, mdErr := c.GetAISetting(ctx, channel, "MotionDetection")
	if mdErr == nil && md != nil {
		_, hasSMD := md["smart_motion_detection"]
		_, hasTargets := md["target_type"]
		if hasSMD || hasTargets {
			smdOn, _ := md["smart_motion_detection"].(bool)
			targets := parseStringSliceAny(md["target_type"])
			sens := flexAnyInt(md["sensitivity"])
			return SMDConfig{
				Enabled:     smdOn,
				Sensitivity: smdSensFrom1To8(sens),
				Human:       hasSMDTarget(targets, "human"),
				Vehicle:     hasSMDTarget(targets, "vehicle"),
				Supported:   true,
				TableName:   "MotionDetection:SMD",
			}, nil
		}
	}

	hv, _, hvErr := c.GetAISetting(ctx, channel, "HumanVehicle")
	if hvErr == nil && hv != nil && (hv["switch"] != nil || hv["detection_type"] != nil) {
		sw, _ := hv["switch"].(bool)
		targets := parseStringSliceAny(hv["detection_type"])
		sens := flexAnyInt(hv["sensitivity"])
		return SMDConfig{
			Enabled:     sw,
			Sensitivity: smdSensFrom1To100(sens),
			Human:       hasSMDTarget(targets, "human"),
			Vehicle:     hasSMDTarget(targets, "vehicle"),
			Supported:   true,
			TableName:   "HumanVehicle",
		}, nil
	}

	if mdErr != nil && !errors.Is(mdErr, ErrUnsupported) {
		return SMDConfig{}, mdErr
	}
	if hvErr != nil && !errors.Is(hvErr, ErrUnsupported) {
		return SMDConfig{}, hvErr
	}
	return SMDConfig{
		Sensitivity: "Middle",
		Supported:   false,
	}, nil
}

// SetSMD updates Smart Motion Detection on whichever path the channel supports.
func (c *Client) SetSMD(ctx context.Context, channel int, upd SMDUpdate) (SMDConfig, error) {
	md, _, mdErr := c.GetAISetting(ctx, channel, "MotionDetection")
	if mdErr == nil && md != nil {
		_, hasSMD := md["smart_motion_detection"]
		_, hasTargets := md["target_type"]
		if hasSMD || hasTargets {
			changes := map[string]any{}
			if upd.Enabled != nil {
				changes["smart_motion_detection"] = *upd.Enabled
				if *upd.Enabled {
					changes["switch"] = true
				}
			}
			if upd.Sensitivity != nil {
				changes["sensitivity"] = smdSensTo1To8(*upd.Sensitivity)
			}
			if upd.Human != nil || upd.Vehicle != nil {
				curTargets := parseStringSliceAny(md["target_type"])
				human := hasSMDTarget(curTargets, "human")
				vehicle := hasSMDTarget(curTargets, "vehicle")
				if upd.Human != nil {
					human = *upd.Human
				}
				if upd.Vehicle != nil {
					vehicle = *upd.Vehicle
				}
				next := make([]string, 0, 2)
				if human {
					next = append(next, "Pedestrian")
				}
				if vehicle {
					next = append(next, "Vehicle")
				}
				changes["target_type"] = next
			}
			if _, err := c.SetAISetting(ctx, channel, "MotionDetection", changes); err != nil {
				return SMDConfig{}, err
			}
			return c.GetSMD(ctx, channel)
		}
	}

	hv, _, hvErr := c.GetAISetting(ctx, channel, "HumanVehicle")
	if hvErr == nil && hv != nil && (hv["switch"] != nil || hv["detection_type"] != nil) {
		changes := map[string]any{}
		if upd.Enabled != nil {
			changes["switch"] = *upd.Enabled
		}
		if upd.Sensitivity != nil {
			changes["sensitivity"] = smdSensTo1To100(*upd.Sensitivity)
		}
		if upd.Human != nil || upd.Vehicle != nil {
			curTargets := parseStringSliceAny(hv["detection_type"])
			human := hasSMDTarget(curTargets, "human")
			vehicle := hasSMDTarget(curTargets, "vehicle")
			if upd.Human != nil {
				human = *upd.Human
			}
			if upd.Vehicle != nil {
				vehicle = *upd.Vehicle
			}
			next := make([]string, 0, 3)
			if human {
				next = append(next, "Pedestrian")
			}
			if vehicle {
				next = append(next, "Motor Vehicle", "Non-motorized Vehicle")
			}
			changes["detection_type"] = next
		}
		if _, err := c.SetAISetting(ctx, channel, "HumanVehicle", changes); err != nil {
			return SMDConfig{}, err
		}
		return c.GetSMD(ctx, channel)
	}

	return SMDConfig{}, fmt.Errorf("raysharp channel %d does not support SMD/HumanVehicle: %w", channel+1, ErrUnsupported)
}

// ============================================================================
// 7. System Exceptions (/API/AlarmConfig/Exception/{Get,Set})
// ============================================================================

// ExceptionEntry describes one item under /API/AlarmConfig/Exception/Get exception_info.
type ExceptionEntry struct {
	RawKey         string
	CanonicalKey   string
	Switch         bool
	MonitorWarning bool
	AudibleWarning bool
	NotifyCenter   bool
	AlarmOut       bool
	Email          bool
}

var raysharpExceptionRawToCanon = map[string]string{
	"disk_error":           "diskError",
	"no_space_on_disk":     "diskFull",
	"video_loss":           "videoLoss",
	"fan_abnormal":         "fanAbnormal",
	"net_broken":           "nicBroken",
	"network_disconnected": "nicBroken",
	"ip_conflict":          "ipConflict",
	"illegal_access":       "illAccess",
}

var raysharpExceptionCanonToRaw = map[string]string{
	"diskError":   "disk_error",
	"diskFull":    "no_space_on_disk",
	"videoLoss":   "video_loss",
	"fanAbnormal": "fan_abnormal",
	"nicBroken":   "net_broken",
	"ipConflict":  "ip_conflict",
	"illAccess":   "illegal_access",
}

func isAlarmOutActive(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case []any:
		return len(x) > 0
	case []string:
		return len(x) > 0
	default:
		return false
	}
}

// GetExceptions reads /API/AlarmConfig/Exception/Get (200 OK on NVR, 404 ErrUnsupported on IPC).
func (c *Client) GetExceptions(ctx context.Context) ([]ExceptionEntry, error) {
	env, err := c.Call(ctx, "AlarmConfig/Exception/Get", map[string]any{})
	if err != nil {
		return nil, err
	}
	var payload struct {
		ExceptionInfo map[string]map[string]any `json:"exception_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return nil, fmt.Errorf("raysharp AlarmConfig/Exception/Get decode: %w", err)
	}
	order := []string{"disk_error", "no_space_on_disk", "video_loss", "fan_abnormal", "net_broken", "network_disconnected", "ip_conflict", "illegal_access"}
	seen := make(map[string]bool)
	keys := make([]string, 0, len(payload.ExceptionInfo))
	for _, k := range order {
		if _, ok := payload.ExceptionInfo[k]; ok {
			keys = append(keys, k)
			seen[k] = true
		}
	}
	var extra []string
	for k := range payload.ExceptionInfo {
		if !seen[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	keys = append(keys, extra...)

	out := make([]ExceptionEntry, 0, len(keys))
	for _, rk := range keys {
		m := payload.ExceptionInfo[rk]
		ck := raysharpExceptionRawToCanon[rk]
		if ck == "" {
			ck = rk
		}
		sw, _ := m["switch"].(bool)
		showMsg, _ := m["show_message"].(bool)
		email, _ := m["send_email"].(bool)
		notify, _ := m["http_listening"].(bool)
		if !notify {
			notify, _ = m["push"].(bool)
		}
		out = append(out, ExceptionEntry{
			RawKey:         rk,
			CanonicalKey:   ck,
			Switch:         sw,
			MonitorWarning: showMsg,
			AudibleWarning: isRaysharpBuzzerActive(m["buzzer"]),
			NotifyCenter:   notify,
			AlarmOut:       isAlarmOutActive(m["alarm_out"]),
			Email:          email,
		})
	}
	return out, nil
}

// SetExceptions writes /API/AlarmConfig/Exception/Set using GET-Modify-SET.
func (c *Client) SetExceptions(ctx context.Context, updates []ExceptionEntry) ([]ExceptionEntry, error) {
	env, err := c.Call(ctx, "AlarmConfig/Exception/Get", map[string]any{})
	if err != nil {
		return nil, err
	}
	var payload struct {
		ExceptionInfo map[string]map[string]any `json:"exception_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return nil, fmt.Errorf("raysharp AlarmConfig/Exception/Get decode: %w", err)
	}
	if payload.ExceptionInfo == nil {
		payload.ExceptionInfo = map[string]map[string]any{}
	}

	for _, upd := range updates {
		rawKey := upd.RawKey
		if rawKey == "" {
			rawKey = raysharpExceptionCanonToRaw[upd.CanonicalKey]
		}
		if rawKey == "" {
			return nil, fmt.Errorf("raysharp Exception: unknown key %q: %w", upd.CanonicalKey, ErrInvalidParam)
		}
		m, exists := payload.ExceptionInfo[rawKey]
		if !exists {
			if rawKey == "net_broken" {
				if alt, ok := payload.ExceptionInfo["network_disconnected"]; ok {
					rawKey = "network_disconnected"
					m = alt
					exists = true
				}
			}
			if !exists {
				m = map[string]any{}
			}
		}
		anyOn := upd.Switch || upd.MonitorWarning || upd.AudibleWarning || upd.NotifyCenter || upd.AlarmOut || upd.Email
		m["switch"] = anyOn
		m["show_message"] = upd.MonitorWarning
		m["send_email"] = upd.Email
		if _, hasBuzStr := m["buzzer"].(string); hasBuzStr || m["buzzer"] == nil {
			if upd.AudibleWarning {
				m["buzzer"] = "10"
			} else {
				m["buzzer"] = "0"
			}
		} else {
			m["buzzer"] = upd.AudibleWarning
		}
		if _, hasAO := m["alarm_out"]; hasAO || upd.AlarmOut {
			if upd.AlarmOut {
				if curArr := parseStringSliceAny(m["alarm_out"]); len(curArr) > 0 {
					m["alarm_out"] = curArr
				} else {
					m["alarm_out"] = []string{"Local->1"}
				}
			} else {
				m["alarm_out"] = []string{}
			}
		}
		if _, hasHTTP := m["http_listening"]; hasHTTP {
			m["http_listening"] = upd.NotifyCenter
		} else if _, hasPush := m["push"]; hasPush {
			m["push"] = upd.NotifyCenter
		}
		payload.ExceptionInfo[rawKey] = m
	}

	if _, err := c.Call(ctx, "AlarmConfig/Exception/Set", map[string]any{
		"exception_info": payload.ExceptionInfo,
	}); err != nil {
		return nil, err
	}
	return c.GetExceptions(ctx)
}

// ============================================================================
// 8. Active Deterrence (/API/PreviewChannel/Floodlight2AudioAlarm/{Get,Set})
// ============================================================================

// DeterrenceState holds live Active Deterrence capabilities and switch states.
type DeterrenceState struct {
	Supported        bool
	SupportedLight   bool
	SupportedSpeaker bool
	SupportedRedBlue bool
	LightOn          bool
	SpeakerOn        bool
	RedBlueOn        bool
	AudioAlarmValue  int
}

// GetDeterrence reads live Floodlight / RedBlueLight / AudioAlarm status and
// detects per-channel abilities via Login/ChannelInfo/Get and AlarmConfig.
func (c *Client) GetDeterrence(ctx context.Context, channel int) (DeterrenceState, error) {
	chKey := ChannelKey(channel)
	var st DeterrenceState

	// 1. Inspect channel abilities (Floodlight / AudioAlarm / RedBlueLight).
	if chs, err := c.GetLoginChannelInfo(ctx); err == nil {
		for _, item := range chs {
			if strings.EqualFold(item.Channel, chKey) {
				for _, ab := range item.Ability {
					switch strings.ToLower(strings.TrimSpace(ab)) {
					case "floodlight", "whitelight", "deterrence":
						st.SupportedLight = true
					case "redbluelight":
						st.SupportedLight = true
						st.SupportedRedBlue = true
					case "audioalarm", "siren", "speaker":
						st.SupportedSpeaker = true
					}
				}
			}
		}
	}

	// 2. Live state from PreviewChannel/Floodlight2AudioAlarm/Get.
	env, err := c.Call(ctx, "PreviewChannel/Floodlight2AudioAlarm/Get", map[string]any{
		"channel": chKey,
	})
	if err == nil {
		var raw map[string]any
		if json.Unmarshal(env.Data, &raw) == nil {
			target := raw
			if ci, ok := raw["channel_info"].(map[string]any); ok {
				if cm, ok := ci[chKey].(map[string]any); ok {
					target = cm
				}
			}
			if v, ok := target["floodlight_switch"].(bool); ok {
				st.SupportedLight = true
				st.LightOn = v
			}
			if v, ok := target["redBlueLight_switch"].(bool); ok {
				st.SupportedLight = true
				st.SupportedRedBlue = true
				st.RedBlueOn = v
				if v {
					st.LightOn = true
				}
			}
			if v, ok := target["audioAlarm_switch"].(bool); ok {
				st.SupportedSpeaker = true
				st.SpeakerOn = v
			}
			if v := flexAnyInt(target["audioAlarm_value"]); v > 0 {
				st.AudioAlarmValue = v
			}
		}
	} else if !errors.Is(err, ErrUnsupported) {
		return DeterrenceState{}, err
	}

	// 3. Fallback capability probes (AlarmConfig/Deterrence/Get + AlarmConfig/Siren/Get).
	if !st.SupportedLight {
		if detEnv, dErr := c.Call(ctx, "AlarmConfig/Deterrence/Get", map[string]any{}); dErr == nil {
			var dp struct {
				ChannelInfo map[string]map[string]any `json:"channel_info"`
			}
			if json.Unmarshal(detEnv.Data, &dp) == nil {
				if cm, ok := dp.ChannelInfo[chKey]; ok {
					if reason, _ := cm["reason"].(string); reason == "" {
						st.SupportedLight = true
					}
				}
			}
		}
	}
	if !st.SupportedSpeaker {
		if srEnv, sErr := c.Call(ctx, "AlarmConfig/Siren/Get", map[string]any{}); sErr == nil {
			var sp struct {
				ChannelInfo map[string]map[string]any `json:"channel_info"`
			}
			if json.Unmarshal(srEnv.Data, &sp) == nil {
				if cm, ok := sp.ChannelInfo[chKey]; ok {
					if reason, _ := cm["reason"].(string); reason == "" {
						st.SupportedSpeaker = true
					}
				}
			}
		}
	}

	st.Supported = st.SupportedLight || st.SupportedSpeaker
	return st, nil
}

// TriggerDeterrence activates or deactivates Floodlight, AudioAlarm, RedBlueLight,
// or both via /API/PreviewChannel/Floodlight2AudioAlarm/Set.
func (c *Client) TriggerDeterrence(ctx context.Context, channel int, target string, enable bool) (DeterrenceState, error) {
	chKey := ChannelKey(channel)
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "white_light", "whitelight", "light", "floodlight", "spotlight", "led":
		if _, err := c.Call(ctx, "PreviewChannel/Floodlight2AudioAlarm/Set", map[string]any{
			"channel":           chKey,
			"operation_type":    "Floodlight",
			"floodlight_switch": enable,
		}); err != nil {
			return DeterrenceState{}, err
		}
	case "red_blue_light", "redbluelight", "strobe":
		if _, err := c.Call(ctx, "PreviewChannel/Floodlight2AudioAlarm/Set", map[string]any{
			"channel":             chKey,
			"operation_type":      "RedBlueLight",
			"redBlueLight_switch": enable,
		}); err != nil {
			return DeterrenceState{}, err
		}
	case "speaker", "siren", "audio", "voice", "alarm":
		if _, err := c.Call(ctx, "PreviewChannel/Floodlight2AudioAlarm/Set", map[string]any{
			"channel":           chKey,
			"operation_type":    "AudioAlarm",
			"audioAlarm_switch": enable,
		}); err != nil {
			return DeterrenceState{}, err
		}
	case "all", "both":
		if _, err := c.Call(ctx, "PreviewChannel/Floodlight2AudioAlarm/Set", map[string]any{
			"channel":           chKey,
			"operation_type":    "Floodlight",
			"floodlight_switch": enable,
		}); err != nil && !errors.Is(err, ErrUnsupported) {
			return DeterrenceState{}, err
		}
		if _, err := c.Call(ctx, "PreviewChannel/Floodlight2AudioAlarm/Set", map[string]any{
			"channel":           chKey,
			"operation_type":    "AudioAlarm",
			"audioAlarm_switch": enable,
		}); err != nil && !errors.Is(err, ErrUnsupported) {
			return DeterrenceState{}, err
		}
	default:
		return DeterrenceState{}, fmt.Errorf("raysharp deterrence target %q invalid: %w", target, ErrInvalidParam)
	}
	return c.GetDeterrence(ctx, channel)
}

// ============================================================================
// 9. PTZ Presets (/API/PreviewChannel/PTZ/{Get,Range})
// ============================================================================

// PTZPreset represents a saved PTZ preset point (1..255).
type PTZPreset struct {
	Index    int    `json:"no"`
	Name     string `json:"name"`
	Added    bool   `json:"add"`
	StayTime int    `json:"time"`
}

// GetPTZPresets queries /API/PreviewChannel/PTZ/Get for a channel and decodes
// either preset_point_obj[] (modern firmware) or legacy preset_point[] dwell arrays.
func (c *Client) GetPTZPresets(ctx context.Context, channel int) ([]PTZPreset, error) {
	chKey := ChannelKey(channel)
	env, err := c.Call(ctx, "PreviewChannel/PTZ/Get", map[string]any{
		"channel": chKey,
	})
	if err != nil {
		return nil, err
	}

	type ptzBody struct {
		PresetPointObj []PTZPreset `json:"preset_point_obj"`
		PresetPoint    []int       `json:"preset_point"`
		ChannelInfo    map[string]struct {
			PresetPointObj []PTZPreset `json:"preset_point_obj"`
			PresetPoint    []int       `json:"preset_point"`
		} `json:"channel_info"`
	}
	var body ptzBody
	if err := json.Unmarshal(env.Data, &body); err != nil {
		return nil, fmt.Errorf("raysharp PreviewChannel/PTZ/Get decode: %w", err)
	}

	objs := body.PresetPointObj
	legacy := body.PresetPoint
	if len(objs) == 0 && len(legacy) == 0 && body.ChannelInfo != nil {
		if ch, ok := body.ChannelInfo[chKey]; ok {
			objs = ch.PresetPointObj
			legacy = ch.PresetPoint
		}
	}

	if len(objs) > 0 {
		out := make([]PTZPreset, 0, len(objs))
		for _, p := range objs {
			if !p.Added || p.Index <= 0 {
				continue
			}
			if strings.TrimSpace(p.Name) == "" {
				p.Name = fmt.Sprintf("Preset %d", p.Index)
			}
			out = append(out, p)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
		return out, nil
	}

	out := make([]PTZPreset, 0)
	for i, dwell := range legacy {
		if dwell > 0 {
			out = append(out, PTZPreset{
				Index:    i + 1,
				Name:     fmt.Sprintf("Preset %d", i+1),
				Added:    true,
				StayTime: dwell,
			})
		}
	}
	return out, nil
}

// ============================================================================
// 10. PTZ Extras: Privacy Protection (LensMask) & AutoHumanTrace (SmartTrack)
// ============================================================================

// PTZExtrasState holds LensMask (privacy_protection) and SmartTrack state.
type PTZExtrasState struct {
	SupportedSmartTrack bool
	SupportedLensMask   bool
	SmartTrack          bool
	LensMask            bool
}

// GetPTZExtras probes PreviewChannel/ControlBtn/Get (privacy_protection),
// PreviewChannel/PTZ/Range (Ptz_QuickUse_AutoHumanTrace), and AI/Setup/Tracking/Get.
func (c *Client) GetPTZExtras(ctx context.Context, channel int) (PTZExtrasState, error) {
	chKey := ChannelKey(channel)
	var st PTZExtrasState

	// Check Login/ChannelInfo ability[] for PrivacyProtection.
	if chs, err := c.GetLoginChannelInfo(ctx); err == nil {
		for _, item := range chs {
			if strings.EqualFold(item.Channel, chKey) {
				for _, ab := range item.Ability {
					if strings.EqualFold(strings.TrimSpace(ab), "PrivacyProtection") {
						st.SupportedLensMask = true
					}
				}
			}
		}
	}

	// Probe PreviewChannel/ControlBtn/Get for privacy_protection live toggle.
	if env, err := c.Call(ctx, "PreviewChannel/ControlBtn/Get", map[string]any{
		"channel": chKey,
	}); err == nil {
		var raw map[string]any
		if json.Unmarshal(env.Data, &raw) == nil {
			target := raw
			if ci, ok := raw["channel_info"].(map[string]any); ok {
				if cm, ok := ci[chKey].(map[string]any); ok {
					target = cm
				}
			}
			if v, ok := target["privacy_protection"].(bool); ok {
				st.SupportedLensMask = true
				st.LensMask = v
			}
		}
	} else if !errors.Is(err, ErrUnsupported) {
		return PTZExtrasState{}, err
	}

	// Probe PreviewChannel/PTZ/Range for Ptz_QuickUse_AutoHumanTrace.
	if rngEnv, rErr := c.Call(ctx, "PreviewChannel/PTZ/Range", map[string]any{
		"channel": chKey,
	}); rErr == nil {
		if strings.Contains(string(rngEnv.Data), "Ptz_QuickUse_AutoHumanTrace") {
			st.SupportedSmartTrack = true
		}
	}

	// Probe AI/Setup/Tracking/Get ({page_type:"AlarmConfig"}).
	if trEnv, tErr := c.Call(ctx, "AI/Setup/Tracking/Get", map[string]any{
		"page_type": "AlarmConfig",
		"channel":   chKey,
	}); tErr == nil {
		var raw map[string]any
		if json.Unmarshal(trEnv.Data, &raw) == nil {
			target := raw
			if ci, ok := raw["channel_info"].(map[string]any); ok {
				if cm, ok := ci[chKey].(map[string]any); ok {
					target = cm
				}
			}
			if reason, _ := target["reason"].(string); reason == "" {
				if v, ok := target["switch"].(bool); ok {
					st.SupportedSmartTrack = true
					st.SmartTrack = v
				} else if v, ok := target["auto_track"].(bool); ok {
					st.SupportedSmartTrack = true
					st.SmartTrack = v
				} else if v, ok := target["tracking_switch"].(bool); ok {
					st.SupportedSmartTrack = true
					st.SmartTrack = v
				}
			}
		}
	}

	return st, nil
}

// SetPTZExtras updates PrivacyProtection (LensMask) and/or AutoHumanTrace (SmartTrack).
func (c *Client) SetPTZExtras(ctx context.Context, channel int, smartTrack, lensMask *bool) (PTZExtrasState, error) {
	chKey := ChannelKey(channel)
	cur, err := c.GetPTZExtras(ctx, channel)
	if err != nil {
		return PTZExtrasState{}, err
	}

	if lensMask != nil {
		if !cur.SupportedLensMask {
			return PTZExtrasState{}, fmt.Errorf("raysharp channel %s does not support PrivacyProtection lens mask: %w", chKey, ErrUnsupported)
		}
		if _, err := c.Call(ctx, "PreviewChannel/ControlBtn/Set", map[string]any{
			"channel":            chKey,
			"operation_type":     "privacy_protection",
			"privacy_protection": *lensMask,
		}); err != nil {
			return PTZExtrasState{}, err
		}
	}

	if smartTrack != nil {
		if !cur.SupportedSmartTrack {
			return PTZExtrasState{}, fmt.Errorf("raysharp channel %s does not support AutoHumanTrace SmartTrack: %w", chKey, ErrUnsupported)
		}
		// Prefer AI/Setup/Tracking/Set if supported, otherwise PTZ/Control quick_use.
		trEnv, gErr := c.Call(ctx, "AI/Setup/Tracking/Get", map[string]any{
			"page_type": "AlarmConfig",
			"channel":   chKey,
		})
		if gErr == nil {
			var raw map[string]any
			_ = json.Unmarshal(trEnv.Data, &raw)
			if ci, ok := raw["channel_info"].(map[string]any); ok && ci[chKey] != nil {
				if cm, ok := ci[chKey].(map[string]any); ok {
					if _, hasAT := cm["auto_track"]; hasAT {
						cm["auto_track"] = *smartTrack
					} else if _, hasTS := cm["tracking_switch"]; hasTS {
						cm["tracking_switch"] = *smartTrack
					} else {
						cm["switch"] = *smartTrack
					}
					if _, err := c.Call(ctx, "AI/Setup/Tracking/Set", map[string]any{
						"page_type":    "AlarmConfig",
						"channel_info": map[string]any{chKey: cm},
					}); err != nil {
						return PTZExtrasState{}, err
					}
				}
			} else {
				if _, err := c.Call(ctx, "AI/Setup/Tracking/Set", map[string]any{
					"page_type": "AlarmConfig",
					"channel":   chKey,
					"switch":    *smartTrack,
				}); err != nil {
					return PTZExtrasState{}, err
				}
			}
		} else {
			state := "Stop"
			if *smartTrack {
				state = "Start"
			}
			if _, err := c.Call(ctx, "PreviewChannel/PTZ/Control", map[string]any{
				"channel": chKey,
				"cmd":     "Ptz_QuickUse_AutoHumanTrace",
				"state":   state,
			}); err != nil {
				return PTZExtrasState{}, err
			}
		}
	}

	return c.GetPTZExtras(ctx, channel)
}
