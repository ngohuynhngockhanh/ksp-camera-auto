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
// event (e.g. Alarm_code="14" Alarm_flag="1|0" Alarm_data="motion detect" or
// Alarm_code="40" Alarm_data="HumanFormAlarmOn").
type AlarmReport struct {
	Channel      int    `json:"channel"`
	AlarmCode    string `json:"alarmCode"`
	AlarmFlag    string `json:"alarmFlag,omitempty"`
	AlarmLevel   string `json:"alarmLevel,omitempty"`
	AlarmData    string `json:"alarmData"`
	AlarmAbsTime string `json:"alarmAbsTime,omitempty"`
	AlarmTime    string `json:"alarmTime,omitempty"`
	State        string `json:"state,omitempty"` // "start" or "end"
	Timestamp    string `json:"timestamp,omitempty"`
	RawXML       string `json:"rawXml,omitempty"`
}

// AlarmEvent is an alias for AlarmReport used by the shared :8091 mux
// subscriber API (SubscribeAlarmsShared).
type AlarmEvent = AlarmReport

// IsHumanForm reports whether this alarm is a human-detection event (Alarm_code="40"
// or HumanFormAlarmOn/Off).
func (a AlarmReport) IsHumanForm() bool {
	if strings.TrimSpace(a.AlarmCode) == "40" {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(a.AlarmData))
	return strings.Contains(low, "humanform") || strings.Contains(low, "human") || strings.Contains(low, "person")
}

// IsMotion reports whether this alarm is a motion-detection event (Alarm_code="14"
// or "motion detect").
func (a AlarmReport) IsMotion() bool {
	if strings.TrimSpace(a.AlarmCode) == "14" {
		return true
	}
	return strings.Contains(strings.ToLower(a.AlarmData), "motion")
}

// IsVehicle reports whether this alarm is a vehicle-detection event.
func (a AlarmReport) IsVehicle() bool {
	low := strings.ToLower(strings.TrimSpace(a.AlarmData))
	return strings.Contains(low, "vehicle") || strings.Contains(low, "car")
}

// IsRegionDetection reports whether this alarm is a perimeter/region intrusion event.
func (a AlarmReport) IsRegionDetection() bool {
	low := strings.ToLower(strings.TrimSpace(a.AlarmData))
	return strings.Contains(low, "region") || strings.Contains(low, "intrusion") || strings.Contains(low, "perimeter")
}

// IsCrossBoundary reports whether this alarm is a line-crossing / tripwire event.
func (a AlarmReport) IsCrossBoundary() bool {
	low := strings.ToLower(strings.TrimSpace(a.AlarmData))
	return strings.Contains(low, "crossboundary") || strings.Contains(low, "cross_boundary") ||
		strings.Contains(low, "linecross") || strings.Contains(low, "tripwire")
}

// IsActive reports whether this alarm indicates an active/start edge rather than
// a clear/end edge. Alarm_flag="0" ALWAYS indicates a clear/end transition
// (fixing false active states on motion detect clear frames). Explicit "...Off" /
// "stop" / "end" tokens in Alarm_data also report inactive.
func (a AlarmReport) IsActive() bool {
	flag := strings.ToLower(strings.TrimSpace(a.AlarmFlag))
	low := strings.ToLower(strings.TrimSpace(a.AlarmData))
	if flag == "0" || flag == "false" || flag == "off" || flag == "end" || flag == "stop" {
		return false
	}
	if strings.HasSuffix(low, "off") || low == "0" || low == "stop" || low == "end" || low == "clear" {
		return false
	}
	if flag == "1" || flag == "true" || flag == "on" || flag == "start" {
		return true
	}
	return low != "" || strings.TrimSpace(a.AlarmCode) != ""
}

// NormalizedState returns "start" for active alarms and "end" for clear edges.
func (a AlarmReport) NormalizedState() string {
	if a.IsActive() {
		return "start"
	}
	return "end"
}

// CanonicalEventType maps Seetong's Alarm_code and Alarm_data to a canonical
// vendor-neutral event category ("human", "vehicle", "intrusion", "line_cross",
// "motion", "tamper", "audio", "io_alarm", or fallback lowercased token).
func (a AlarmReport) CanonicalEventType() string {
	low := strings.ToLower(strings.TrimSpace(a.AlarmData))
	switch {
	case a.IsCrossBoundary():
		return "line_cross"
	case a.IsRegionDetection():
		return "intrusion"
	case a.IsVehicle():
		return "vehicle"
	case a.IsHumanForm():
		return "human"
	case a.IsMotion():
		return "motion"
	case strings.Contains(low, "tamper") || strings.Contains(low, "shelter") || strings.Contains(low, "blind"):
		return "tamper"
	case strings.Contains(low, "audio") || strings.Contains(low, "sound"):
		return "audio"
	case strings.Contains(low, "io") || strings.Contains(low, "input"):
		return "io_alarm"
	case strings.Contains(low, "videoloss") || strings.Contains(low, "video_loss"):
		return "videoloss"
	default:
		if low != "" {
			return low
		}
		if code := strings.TrimSpace(a.AlarmCode); code != "" {
			return "alarm_" + code
		}
		return "unknown"
	}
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
	flag := strings.TrimSpace(info.AttrOr("Alarm_flag", info.AttrOr("AlarmFlag", "")))
	level := strings.TrimSpace(info.AttrOr("Alarm_level", info.AttrOr("AlarmLevel", "")))
	data := strings.TrimSpace(info.AttrOr("Alarm_data", info.AttrOr("AlarmData", "")))
	absTime := strings.TrimSpace(info.AttrOr("Alarm_absTime", info.AttrOr("AlarmAbsTime", "")))
	ts := strings.TrimSpace(info.AttrOr("Time", info.AttrOr("Alarm_time", "")))

	alarmTime := ""
	if timeEl := findElem(nodes, "ALARM_TIME", "AlarmTime"); timeEl != nil {
		alarmTime = parseAlarmTimeElem(timeEl)
	}
	if ts == "" {
		if alarmTime != "" {
			ts = alarmTime
		} else if absTime != "" {
			ts = absTime
		}
	}

	if chStr, ok := info.Attr("Channel"); ok {
		if n := info.AttrInt("Channel", channel); chStr != "" {
			channel = n
		}
	}
	rep := &AlarmReport{
		Channel:      channel,
		AlarmCode:    code,
		AlarmFlag:    flag,
		AlarmLevel:   level,
		AlarmData:    data,
		AlarmAbsTime: absTime,
		AlarmTime:    alarmTime,
		Timestamp:    ts,
		RawXML:       raw,
	}
	rep.State = rep.NormalizedState()
	return rep, nil
}

func parseAlarmTimeElem(el *xmlElem) string {
	if el == nil {
		return ""
	}
	for _, k := range []string{"Time", "DateTime", "Alarm_time", "AbsTime"} {
		if v := strings.TrimSpace(el.AttrOr(k, "")); v != "" {
			return v
		}
	}
	year := el.AttrInt("Year", el.AttrInt("year", 0))
	month := el.AttrInt("Month", el.AttrInt("month", 0))
	day := el.AttrInt("Day", el.AttrInt("day", 0))
	if year > 0 && month >= 1 && month <= 12 && day >= 1 && day <= 31 {
		hour := el.AttrInt("Hour", el.AttrInt("hour", 0))
		minute := el.AttrInt("Minute", el.AttrInt("Min", el.AttrInt("minute", 0)))
		second := el.AttrInt("Second", el.AttrInt("Sec", el.AttrInt("second", 0)))
		if hour < 0 || hour > 23 {
			hour = 0
		}
		if minute < 0 || minute > 59 {
			minute = 0
		}
		if second < 0 || second > 59 {
			second = 0
		}
		return fmt.Sprintf("%04d-%02d-%02d %02d:%02d:%02d", year, month, day, hour, minute, second)
	}
	return strings.TrimSpace(el.Text)
}
