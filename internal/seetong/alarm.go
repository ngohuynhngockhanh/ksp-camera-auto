package seetong

import (
	"context"
	"fmt"
	"strings"
)

// MotionConfig represents GET 802 / SET 822 (<MotionDetectAlarm>).
type MotionConfig struct {
	Enable         bool     `json:"enable"`
	SoundAlarm     bool     `json:"soundAlarm"`
	LightAlarm     bool     `json:"lightAlarm"`
	BlockCount     int      `json:"blockCount"`     // packed (cols<<16)|rows, e.g. 262147=4x3
	GridCols       int      `json:"gridCols"`       // decoded columns (4 or 22)
	GridRows       int      `json:"gridRows"`       // decoded rows (3 or 18)
	BlockConfig    string   `json:"blockConfig"`    // raw '0'/'1' block string
	Grid           [][]bool `json:"grid"`           // [rows][cols] boolean grid
	Sensitivity    int      `json:"sensitivity"`    // device sensitivity level
	AlarmThreshold int      `json:"alarmThreshold"` // trigger threshold
	DayNightSwitch bool     `json:"dayNightSwitch"` // suppress false triggers on IR cut switch
}

// MotionUpdate carries partial updates for SET 822 (<MotionDetectAlarm>).
// Lossless RMW preserves <EnableTimeList>, <AlarmAction>, and sibling children.
type MotionUpdate struct {
	Enable         *bool    `json:"enable,omitempty"`
	SoundAlarm     *bool    `json:"soundAlarm,omitempty"`
	LightAlarm     *bool    `json:"lightAlarm,omitempty"`
	BlockCount     *int     `json:"blockCount,omitempty"`
	BlockConfig    *string  `json:"blockConfig,omitempty"`
	Grid           [][]bool `json:"grid,omitempty"` // if set, overrides BlockConfig (and BlockCount when nil)
	Sensitivity    *int     `json:"sensitivity,omitempty"`
	AlarmThreshold *int     `json:"alarmThreshold,omitempty"`
	DayNightSwitch *bool    `json:"dayNightSwitch,omitempty"`
}

// AlarmReport represents one pushed ALARM_REPORT_MESSAGE / CMD_REPORT_ALARM
// event (e.g. Alarm_code="40" Alarm_data="HumanFormAlarmOn").
type AlarmReport struct {
	Channel   int    `json:"channel"`
	AlarmCode string `json:"alarmCode"`
	AlarmData string `json:"alarmData"`
	Timestamp string `json:"timestamp,omitempty"`
	RawXML    string `json:"rawXml,omitempty"`
}

// IsHumanForm reports whether this alarm is a human-detection event (Alarm_code="40"
// or HumanFormAlarmOn/Off).
func (a AlarmReport) IsHumanForm() bool {
	return a.AlarmCode == "40" || strings.Contains(strings.ToLower(a.AlarmData), "humanform")
}

// IsMotion reports whether this alarm is a motion-detection event.
func (a AlarmReport) IsMotion() bool {
	return strings.Contains(strings.ToLower(a.AlarmData), "motion")
}

// IsActive reports whether this alarm indicates an active/start edge ("...On")
// rather than a clear/end edge ("...Off").
func (a AlarmReport) IsActive() bool {
	low := strings.ToLower(strings.TrimSpace(a.AlarmData))
	if strings.HasSuffix(low, "off") || low == "0" || low == "stop" {
		return false
	}
	return low != ""
}

// GetMotionConfig queries GET 802 and parses <MotionDetectAlarm>.
func (c *Client) GetMotionConfig(ctx context.Context) (*MotionConfig, error) {
	el, err := c.getMotionElem(ctx)
	if err != nil {
		return nil, err
	}
	return parseMotionElem(el), nil
}

func (c *Client) getMotionElem(ctx context.Context) (*xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetMotion, 0, "")
	if err != nil {
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	el := findElem(nodes, "MotionDetectAlarm")
	if el == nil {
		return nil, fmt.Errorf("seetong: GET 802 response missing <MotionDetectAlarm>")
	}
	return el, nil
}

func parseMotionElem(el *xmlElem) *MotionConfig {
	bc := el.AttrInt("BlockCount", EncodeMotionBlockCount(4, 3))
	cols, rows := DecodeMotionBlockCount(bc)
	bcfg := strings.TrimSpace(el.AttrOr("BlockConfig", ""))
	return &MotionConfig{
		Enable:         el.AttrBool("Enable"),
		SoundAlarm:     el.AttrBool("SoundAlarm"),
		LightAlarm:     el.AttrBool("LightAlarm"),
		BlockCount:     bc,
		GridCols:       cols,
		GridRows:       rows,
		BlockConfig:    bcfg,
		Grid:           DecodeMotionGrid(bcfg, cols, rows),
		Sensitivity:    el.AttrInt("Sensitivity", 0),
		AlarmThreshold: el.AttrInt("AlarmThreshold", 0),
		DayNightSwitch: el.AttrBool("DayNightSwitch"),
	}
}

// SetMotionConfig performs a lossless read-modify-write (GET 802 -> SET 822) on
// <MotionDetectAlarm>, preserving <EnableTimeList>, <AlarmAction>, and any
// firmware-specific children unchanged.
func (c *Client) SetMotionConfig(ctx context.Context, update MotionUpdate) (*MotionConfig, error) {
	if update.Sensitivity != nil && (*update.Sensitivity < 0 || *update.Sensitivity > 100) {
		return nil, fmt.Errorf("%w: sensitivity must be in 0..100, got %d", ErrInvalidParam, *update.Sensitivity)
	}
	if update.AlarmThreshold != nil && (*update.AlarmThreshold < 0 || *update.AlarmThreshold > 100) {
		return nil, fmt.Errorf("%w: alarmThreshold must be in 0..100, got %d", ErrInvalidParam, *update.AlarmThreshold)
	}

	el, err := c.getMotionElem(ctx)
	if err != nil {
		return nil, err
	}

	if update.Enable != nil {
		el.SetAttrBool("Enable", *update.Enable)
	}
	if update.SoundAlarm != nil {
		el.SetAttrBool("SoundAlarm", *update.SoundAlarm)
	}
	if update.LightAlarm != nil {
		el.SetAttrBool("LightAlarm", *update.LightAlarm)
	}
	if update.BlockCount != nil {
		el.SetAttrInt("BlockCount", *update.BlockCount)
	}
	if update.Grid != nil {
		rows := len(update.Grid)
		cols := 0
		if rows > 0 {
			cols = len(update.Grid[0])
		}
		if cols == 0 || rows == 0 {
			return nil, fmt.Errorf("%w: motion grid must be non-empty", ErrInvalidParam)
		}
		if update.BlockCount == nil {
			el.SetAttrInt("BlockCount", EncodeMotionBlockCount(cols, rows))
		}
		el.SetAttr("BlockConfig", EncodeMotionGrid(update.Grid))
	} else if update.BlockConfig != nil {
		el.SetAttr("BlockConfig", strings.TrimSpace(*update.BlockConfig))
	}
	if update.Sensitivity != nil {
		el.SetAttrInt("Sensitivity", *update.Sensitivity)
	}
	if update.AlarmThreshold != nil {
		el.SetAttrInt("AlarmThreshold", *update.AlarmThreshold)
	}
	if update.DayNightSwitch != nil {
		el.SetAttrBool("DayNightSwitch", *update.DayNightSwitch)
	}

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetMotion, 0, el.Serialize()); err != nil {
		return nil, err
	}
	return parseMotionElem(el), nil
}

// SubscribeAlarms registers the current TCP 8091 session to receive pushed
// ALARM_REPORT_MESSAGE events (via ALARM_MESSAGE / CMD_ALARM_SUBSCRIBE).
// Incoming alarms are delivered to the callback installed by SetAlarmHandler.
func (c *Client) SubscribeAlarms(ctx context.Context) error {
	_, err := c.doOK(ctx, MsgTypeAlarm, CodeAlarmSubscribe, 0, `<ALARM_SUBSCRIBE Enable="1"/>`)
	return err
}

// ParseAlarmReport parses either a complete <XML_TOPSEE> ALARM_REPORT_MESSAGE
// frame or an inner <MESSAGE_BODY> fragment containing <ALARM_INFO .../>.
func ParseAlarmReport(xmlBody []byte) (*AlarmReport, error) {
	clean := sanitizeXMLBytes(xmlBody)
	if len(clean) == 0 {
		return nil, fmt.Errorf("seetong: empty alarm report XML")
	}
	if strings.Contains(string(clean), "<XML_TOPSEE") {
		env, err := DecodeEnvelope(clean)
		if err != nil {
			return nil, err
		}
		return parseAlarmFromEnvelope(env)
	}
	nodes, err := parseXMLFragment(clean)
	if err != nil {
		return nil, err
	}
	return parseAlarmFromNodes(nodes, 0, string(clean))
}

func parseAlarmFromEnvelope(env *Envelope) (*AlarmReport, error) {
	if env == nil {
		return nil, fmt.Errorf("seetong: nil alarm envelope")
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	return parseAlarmFromNodes(nodes, env.ChannelInt(), string(sanitizeXMLBytes(env.Body.InnerXML)))
}

func parseAlarmFromNodes(nodes []*xmlElem, channel int, raw string) (*AlarmReport, error) {
	info := findElem(nodes, "ALARM_INFO", "AlarmInfo")
	if info == nil {
		return nil, fmt.Errorf("seetong: alarm report missing <ALARM_INFO>")
	}
	code := strings.TrimSpace(info.AttrOr("Alarm_code", info.AttrOr("AlarmCode", "")))
	data := strings.TrimSpace(info.AttrOr("Alarm_data", info.AttrOr("AlarmData", "")))
	ts := strings.TrimSpace(info.AttrOr("Time", info.AttrOr("Alarm_time", "")))
	if chStr, ok := info.Attr("Channel"); ok {
		if n := info.AttrInt("Channel", channel); chStr != "" {
			channel = n
		}
	}
	return &AlarmReport{
		Channel:   channel,
		AlarmCode: code,
		AlarmData: data,
		Timestamp: ts,
		RawXML:    raw,
	}, nil
}
