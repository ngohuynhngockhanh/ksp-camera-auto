package seetong

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Smart AI virtual coordinate canvas dimensions used by GET/SET 1402/1403
// (RegionDetection/CrossBoundaryDetection) and 1412/1413 (VehicleRegion/VehicleCrossBoundary).
const (
	SmartCanvasW = 1600
	SmartCanvasH = 900

	SmartNormalizedMax = 1000

	MaxSmartPushSlots = 4
)

// SmartPoint represents a vertex in Seetong's virtual 1600x900 Smart AI canvas.
type SmartPoint struct {
	X int `json:"x"`
	Y int `json:"y"`
}

var (
	reSmartPoint  = regexp.MustCompile(`\[\s*(-?\d+)\s*,\s*(-?\d+)\s*\]`)
	reSmartPeriod = regexp.MustCompile(`\[([^\[\]]+)\]`)
)

// ParseLineCoordinates parses Seetong's LineCoordinates string such as
// "[5,4],[1594,4],[1594,895],[5,895]," or "[800,4],[800,900]," (tolerating
// optional trailing commas/whitespace) and clamps points into [0..1600]x[0..900].
func ParseLineCoordinates(raw string) []SmartPoint {
	matches := reSmartPoint.FindAllStringSubmatch(strings.TrimSpace(raw), -1)
	if len(matches) == 0 {
		return nil
	}
	pts := make([]SmartPoint, 0, len(matches))
	for _, m := range matches {
		x, errX := strconv.Atoi(m[1])
		y, errY := strconv.Atoi(m[2])
		if errX != nil || errY != nil {
			continue
		}
		pts = append(pts, SmartPoint{
			X: clampInt(x, 0, SmartCanvasW),
			Y: clampInt(y, 0, SmartCanvasH),
		})
	}
	return pts
}

// FormatLineCoordinates serializes SmartPoint vertices into Seetong's wire
// format "[x1,y1],[x2,y2],..." with a trailing comma matching live TR38Y22 &
// TR38Y51 firmware, clamping every coordinate into [0..1600]x[0..900].
func FormatLineCoordinates(pts []SmartPoint) string {
	if len(pts) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(pts) * 12)
	for _, pt := range pts {
		x := clampInt(pt.X, 0, SmartCanvasW)
		y := clampInt(pt.Y, 0, SmartCanvasH)
		b.WriteByte('[')
		b.WriteString(strconv.Itoa(x))
		b.WriteByte(',')
		b.WriteString(strconv.Itoa(y))
		b.WriteString("],")
	}
	return b.String()
}

// NormalizeSmartPoint converts a 1600x900 SmartPoint into normalized 0..1000 space.
func NormalizeSmartPoint(pt SmartPoint) (x, y int) {
	px := clampInt(pt.X, 0, SmartCanvasW)
	py := clampInt(pt.Y, 0, SmartCanvasH)
	x = clampInt(int(math.Round(float64(px)*float64(SmartNormalizedMax)/float64(SmartCanvasW))), 0, SmartNormalizedMax)
	y = clampInt(int(math.Round(float64(py)*float64(SmartNormalizedMax)/float64(SmartCanvasH))), 0, SmartNormalizedMax)
	return x, y
}

// DenormalizeSmartPoint converts normalized 0..1000 coordinates into Seetong's
// 1600x900 SmartPoint virtual canvas.
func DenormalizeSmartPoint(x, y int) SmartPoint {
	nx := clampInt(x, 0, SmartNormalizedMax)
	ny := clampInt(y, 0, SmartNormalizedMax)
	px := clampInt(int(math.Round(float64(nx)*float64(SmartCanvasW)/float64(SmartNormalizedMax))), 0, SmartCanvasW)
	py := clampInt(int(math.Round(float64(ny)*float64(SmartCanvasH)/float64(SmartNormalizedMax))), 0, SmartCanvasH)
	return SmartPoint{X: px, Y: py}
}

// ParsePeriodList parses Seetong's bracketed schedule period string
// ("[00:00:00-23:59:59]," or "[00:00:00-23:59:59]") into clean "HH:MM:SS-HH:MM:SS" strings.
func ParsePeriodList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	matches := reSmartPeriod.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		trimmed := strings.Trim(raw, ", ")
		if trimmed == "" {
			return nil
		}
		return []string{trimmed}
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		s := strings.TrimSpace(m[1])
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// FormatPeriodList serializes schedule periods back into Seetong's bracketed
// wire format. Set trailingComma=true for 1415/1417 and false for 1402/1412.
func FormatPeriodList(periods []string, trailingComma bool) string {
	cleaned := make([]string, 0, len(periods))
	for _, p := range periods {
		p = strings.TrimSpace(p)
		p = strings.Trim(p, "[] ,")
		if p != "" {
			cleaned = append(cleaned, "["+p+"]")
		}
	}
	if len(cleaned) == 0 {
		return ""
	}
	joined := strings.Join(cleaned, ",")
	if trailingComma {
		return joined + ","
	}
	return joined
}

// PushTimeSlot is one start/end push window inside <HumanDetectAlarmPushTime>
// or <VehicleShapeAlarmPushTime>.
type PushTimeSlot struct {
	StartTime string `json:"startTime"`
	EndTime   string `json:"endTime"`
}

// AlarmPushSchedule represents <HumanDetectAlarmPushTime> (1417) or
// <VehicleShapeAlarmPushTime> (1415) with 4 time slots + OfflinePush.
type AlarmPushSchedule struct {
	OfflinePush  bool           `json:"offlinePush"`
	ScheduleMode int            `json:"scheduleMode"`
	Slots        []PushTimeSlot `json:"slots"`
}

// SmartObjectDetectConfig represents GET 1417 / SET 1416 (<HumanFormDetection>)
// or GET 1415 / SET 1414 (<VehicleDetection>).
type SmartObjectDetectConfig struct {
	Enable             bool              `json:"enable"`
	ShowAlarmCount     bool              `json:"showAlarmCount"`
	DetectionSens      int               `json:"detectionSens"` // 1..100
	LightAlarmEnable   bool              `json:"lightAlarmEnable"`
	LightDuration      int               `json:"lightDuration"` // 1..60
	LightScheduleMode  int               `json:"lightScheduleMode"`
	LightAlarmPeriods  []string          `json:"lightAlarmPeriods,omitempty"`
	AudioAlarmEnable   bool              `json:"audioAlarmEnable"`
	AudioAlarmTimes    int               `json:"audioAlarmTimes"` // 1..10
	AudioScheduleMode  int               `json:"audioScheduleMode"`
	AudioAlarmPeriods  []string          `json:"audioAlarmPeriods,omitempty"`
	AudioAlarmFileSize int               `json:"audioAlarmFileSize,omitempty"`
	PushTime           AlarmPushSchedule `json:"pushTime"`
}

// SmartObjectDetectUpdate carries partial lossless RMW updates for
// SetHumanFormDetection (1416) or SetVehicleDetection (1414).
type SmartObjectDetectUpdate struct {
	Enable            *bool              `json:"enable,omitempty"`
	ShowAlarmCount    *bool              `json:"showAlarmCount,omitempty"`
	DetectionSens     *int               `json:"detectionSens,omitempty"` // 1..100
	LightAlarmEnable  *bool              `json:"lightAlarmEnable,omitempty"`
	LightDuration     *int               `json:"lightDuration,omitempty"` // 1..60
	LightScheduleMode *int               `json:"lightScheduleMode,omitempty"`
	LightAlarmPeriods *[]string          `json:"lightAlarmPeriods,omitempty"`
	AudioAlarmEnable  *bool              `json:"audioAlarmEnable,omitempty"`
	AudioAlarmTimes   *int               `json:"audioAlarmTimes,omitempty"` // 1..10
	AudioScheduleMode *int               `json:"audioScheduleMode,omitempty"`
	AudioAlarmPeriods *[]string          `json:"audioAlarmPeriods,omitempty"`
	OfflinePush       *bool              `json:"offlinePush,omitempty"`
	PushScheduleMode  *int               `json:"pushScheduleMode,omitempty"`
	PushSlots         *[]PushTimeSlot    `json:"pushSlots,omitempty"`
	PushTime          *AlarmPushSchedule `json:"pushTime,omitempty"`
}

// PerimeterRuleConfig represents one smart analytics rule inside GET/SET 1402/1403
// (<RegionDetection> / <CrossBoundaryDetection>) or GET/SET 1412/1413
// (<VehicleRegion> / <VehicleCrossBoundary>).
type PerimeterRuleConfig struct {
	Enable                  bool         `json:"enable"`
	DetectionAttr           int          `json:"detectionAttr"`
	DetectionSens           int          `json:"detectionSens"` // 1..100
	ShowAlarmCount          bool         `json:"showAlarmCount"`
	ShowAlarmLine           bool         `json:"showAlarmLine"`
	VideoResolution         string       `json:"videoResolution"` // "1600*900"
	MaxCoordinateCapability int          `json:"maxCoordinateCapability"`
	Points                  []SmartPoint `json:"points"` // 4-pt polygon or 2-pt line in 1600x900
	LightAlarmEnable        bool         `json:"lightAlarmEnable"`
	LightDuration           int          `json:"lightDuration"` // 1..60
	LightScheduleMode       int          `json:"lightScheduleMode"`
	LightAlarmPeriods       []string     `json:"lightAlarmPeriods,omitempty"`
	EmailAlarmEnable        bool         `json:"emailAlarmEnable"`
	EmailDuration           int          `json:"emailDuration"` // 0..240
	EmailScheduleMode       int          `json:"emailScheduleMode"`
	EmailAlarmPeriods       []string     `json:"emailAlarmPeriods,omitempty"`
	AudioAlarmEnable        bool         `json:"audioAlarmEnable"`
	AudioAlarmTimes         int          `json:"audioAlarmTimes"` // 1..10
	AudioScheduleMode       int          `json:"audioScheduleMode"`
	AudioAlarmPeriods       []string     `json:"audioAlarmPeriods,omitempty"`
	HasTrackEnable          bool         `json:"hasTrackEnable"` // true on TR38Y51
	TrackEnable             bool         `json:"trackEnable"`
}

// PerimeterRuleUpdate carries partial lossless RMW updates for one perimeter rule.
type PerimeterRuleUpdate struct {
	Enable            *bool         `json:"enable,omitempty"`
	DetectionAttr     *int          `json:"detectionAttr,omitempty"`
	DetectionSens     *int          `json:"detectionSens,omitempty"` // 1..100
	ShowAlarmCount    *bool         `json:"showAlarmCount,omitempty"`
	ShowAlarmLine     *bool         `json:"showAlarmLine,omitempty"`
	Points            *[]SmartPoint `json:"points,omitempty"`
	LightAlarmEnable  *bool         `json:"lightAlarmEnable,omitempty"`
	LightDuration     *int          `json:"lightDuration,omitempty"` // 1..60
	LightScheduleMode *int          `json:"lightScheduleMode,omitempty"`
	LightAlarmPeriods *[]string     `json:"lightAlarmPeriods,omitempty"`
	EmailAlarmEnable  *bool         `json:"emailAlarmEnable,omitempty"`
	EmailDuration     *int          `json:"emailDuration,omitempty"` // 0..240
	EmailScheduleMode *int          `json:"emailScheduleMode,omitempty"`
	EmailAlarmPeriods *[]string     `json:"emailAlarmPeriods,omitempty"`
	AudioAlarmEnable  *bool         `json:"audioAlarmEnable,omitempty"`
	AudioAlarmTimes   *int          `json:"audioAlarmTimes,omitempty"` // 1..10
	AudioScheduleMode *int          `json:"audioScheduleMode,omitempty"`
	AudioAlarmPeriods *[]string     `json:"audioAlarmPeriods,omitempty"`
	TrackEnable       *bool         `json:"trackEnable,omitempty"`
}

// SmartPerimeterConfig aggregates Region + CrossBoundary rules returned by
// GET 1402 (human) or GET 1412 (vehicle).
type SmartPerimeterConfig struct {
	Region        PerimeterRuleConfig `json:"region"`
	CrossBoundary PerimeterRuleConfig `json:"crossBoundary"`
}

// SmartPerimeterUpdate carries partial updates for SET 1403 (human) or SET 1413 (vehicle).
type SmartPerimeterUpdate struct {
	Region        *PerimeterRuleUpdate `json:"region,omitempty"`
	CrossBoundary *PerimeterRuleUpdate `json:"crossBoundary,omitempty"`
}

// SmartDetectionSummary represents GET 1498 / SET 1499 (<SmartDetection>).
type SmartDetectionSummary struct {
	RegionDetectionEnable        bool `json:"regionDetectionEnable"`
	CrossBoundaryDetectionEnable bool `json:"crossBoundaryDetectionEnable"`
}

// --- HumanFormDetection (GET 1417 / SET 1416) & VehicleDetection (GET 1415 / SET 1414) ---

// GetHumanFormDetection queries GET 1417 (<SmartConfig><HumanFormDetection/> +
// <HumanDetectAlarmPushTime/>). Returns ErrUnsupported if rejected by firmware.
func (c *Client) GetHumanFormDetection(ctx context.Context) (*SmartObjectDetectConfig, error) {
	return c.getSmartObjectDetect(ctx, CodeGetHumanFormDetect, "HumanFormDetection", "HumanDetectAlarmPushTime")
}

// SetHumanFormDetection performs a lossless RMW (GET 1417 -> SET 1416) on
// <HumanFormDetection> and <HumanDetectAlarmPushTime>, preserving all unknown
// and Def* firmware attributes unchanged.
func (c *Client) SetHumanFormDetection(ctx context.Context, upd SmartObjectDetectUpdate) (*SmartObjectDetectConfig, error) {
	return c.setSmartObjectDetect(ctx, CodeGetHumanFormDetect, CodeSetHumanFormDetect, "HumanFormDetection", "HumanDetectAlarmPushTime", upd)
}

// GetVehicleDetection queries GET 1415 (<SmartConfig><VehicleDetection/> +
// <VehicleShapeAlarmPushTime/>). Cleanly returns ErrUnsupported on TR38Y51.
func (c *Client) GetVehicleDetection(ctx context.Context) (*SmartObjectDetectConfig, error) {
	return c.getSmartObjectDetect(ctx, CodeGetVehicleDetect, "VehicleDetection", "VehicleShapeAlarmPushTime")
}

// SetVehicleDetection performs a lossless RMW (GET 1415 -> SET 1414) on
// <VehicleDetection> and <VehicleShapeAlarmPushTime>. Cleanly returns
// ErrUnsupported on TR38Y51.
func (c *Client) SetVehicleDetection(ctx context.Context, upd SmartObjectDetectUpdate) (*SmartObjectDetectConfig, error) {
	return c.setSmartObjectDetect(ctx, CodeGetVehicleDetect, CodeSetVehicleDetect, "VehicleDetection", "VehicleShapeAlarmPushTime", upd)
}

func (c *Client) getSmartObjectDetect(ctx context.Context, getCode, detTag, pushTag string) (*SmartObjectDetectConfig, error) {
	root, detEl, pushEl, err := c.fetchSmartObjectElems(ctx, getCode, detTag, pushTag)
	if err != nil {
		return nil, err
	}
	_ = root
	return parseSmartObjectElems(detEl, pushEl), nil
}

func (c *Client) fetchSmartObjectElems(ctx context.Context, getCode, detTag, pushTag string) (*xmlElem, *xmlElem, *xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, getCode, 0, "")
	if err != nil {
		if errors.Is(err, ErrDeviceRejected) {
			return nil, nil, nil, fmt.Errorf("%w: GET %s (%s) rejected: %v", ErrUnsupported, getCode, detTag, err)
		}
		return nil, nil, nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, nil, nil, err
	}
	root := findElem(nodes, "SmartConfig")
	var detEl, pushEl *xmlElem
	if root != nil {
		detEl = root.Child(detTag)
		pushEl = root.Child(pushTag)
	} else {
		detEl = findElem(nodes, detTag)
		pushEl = findElem(nodes, pushTag)
	}
	if detEl == nil {
		return nil, nil, nil, fmt.Errorf("%w: GET %s response missing <%s>", ErrUnsupported, getCode, detTag)
	}
	if root == nil {
		root = &xmlElem{Name: "SmartConfig", Children: []*xmlElem{detEl}}
		if pushEl != nil {
			root.Children = append(root.Children, pushEl)
		}
	}
	return root, detEl, pushEl, nil
}

func parseSmartObjectElems(detEl, pushEl *xmlElem) *SmartObjectDetectConfig {
	cfg := &SmartObjectDetectConfig{
		Enable:             detEl.AttrBool("Enable"),
		ShowAlarmCount:     detEl.AttrBool("ShowAlarmCount"),
		DetectionSens:      detEl.AttrInt("DetectionSens", 25),
		LightAlarmEnable:   detEl.AttrBool("LightAlarmEnable"),
		LightDuration:      detEl.AttrInt("Lightduration", 5),
		LightScheduleMode:  detEl.AttrInt("LightScheduleMode", 0),
		LightAlarmPeriods:  ParsePeriodList(detEl.AttrOr("LightAlarmPeriod", "")),
		AudioAlarmEnable:   detEl.AttrBool("AudioAlarmEnable"),
		AudioAlarmTimes:    detEl.AttrInt("AudioAlarmTimes", 5),
		AudioScheduleMode:  detEl.AttrInt("AudioScheduleMode", 0),
		AudioAlarmPeriods:  ParsePeriodList(detEl.AttrOr("AudioAlarmPeriod", "")),
		AudioAlarmFileSize: detEl.AttrInt("AudioAlarmFileSize", 0),
	}
	if pushEl != nil {
		cfg.PushTime = parsePushTimeElem(pushEl)
	}
	return cfg
}

func parsePushTimeElem(el *xmlElem) AlarmPushSchedule {
	sched := AlarmPushSchedule{
		OfflinePush:  el.AttrBool("OfflinePush"),
		ScheduleMode: el.AttrInt("ScheduleMode", 0),
		Slots:        make([]PushTimeSlot, 0, MaxSmartPushSlots),
	}
	for i := 0; i < MaxSmartPushSlots; i++ {
		sk, ek := pushSlotAttrNames(i)
		start, okS := el.Attr(sk)
		end, okE := el.Attr(ek)
		if !okS && !okE {
			continue
		}
		sched.Slots = append(sched.Slots, PushTimeSlot{
			StartTime: strings.TrimSpace(start),
			EndTime:   strings.TrimSpace(end),
		})
	}
	return sched
}

func pushSlotAttrNames(idx int) (string, string) {
	if idx == 0 {
		return "AlarmStartTime", "AlarmEndTime"
	}
	return fmt.Sprintf("AlarmStartTime%d", idx), fmt.Sprintf("AlarmEndTime%d", idx)
}

func validateSmartObjectUpdate(upd SmartObjectDetectUpdate) error {
	if upd.DetectionSens != nil && (*upd.DetectionSens < 1 || *upd.DetectionSens > 100) {
		return fmt.Errorf("%w: detectionSens must be in 1..100, got %d", ErrInvalidParam, *upd.DetectionSens)
	}
	if upd.LightDuration != nil && (*upd.LightDuration < 1 || *upd.LightDuration > 60) {
		return fmt.Errorf("%w: lightDuration must be in 1..60, got %d", ErrInvalidParam, *upd.LightDuration)
	}
	if upd.AudioAlarmTimes != nil && (*upd.AudioAlarmTimes < 1 || *upd.AudioAlarmTimes > 10) {
		return fmt.Errorf("%w: audioAlarmTimes must be in 1..10, got %d", ErrInvalidParam, *upd.AudioAlarmTimes)
	}
	if upd.PushSlots != nil && len(*upd.PushSlots) > MaxSmartPushSlots {
		return fmt.Errorf("%w: pushSlots length %d exceeds max %d", ErrInvalidParam, len(*upd.PushSlots), MaxSmartPushSlots)
	}
	if upd.PushTime != nil && len(upd.PushTime.Slots) > MaxSmartPushSlots {
		return fmt.Errorf("%w: pushTime.slots length %d exceeds max %d", ErrInvalidParam, len(upd.PushTime.Slots), MaxSmartPushSlots)
	}
	return nil
}

func (c *Client) setSmartObjectDetect(ctx context.Context, getCode, setCode, detTag, pushTag string, upd SmartObjectDetectUpdate) (*SmartObjectDetectConfig, error) {
	if err := validateSmartObjectUpdate(upd); err != nil {
		return nil, err
	}

	root, detEl, pushEl, err := c.fetchSmartObjectElems(ctx, getCode, detTag, pushTag)
	if err != nil {
		return nil, err
	}

	if upd.Enable != nil {
		detEl.SetAttrBool("Enable", *upd.Enable)
	}
	if upd.ShowAlarmCount != nil {
		detEl.SetAttrBool("ShowAlarmCount", *upd.ShowAlarmCount)
	}
	if upd.DetectionSens != nil {
		detEl.SetAttrInt("DetectionSens", *upd.DetectionSens)
	}
	if upd.LightAlarmEnable != nil {
		detEl.SetAttrBool("LightAlarmEnable", *upd.LightAlarmEnable)
	}
	if upd.LightDuration != nil {
		detEl.SetAttrInt("Lightduration", *upd.LightDuration)
	}
	if upd.LightScheduleMode != nil {
		detEl.SetAttrInt("LightScheduleMode", *upd.LightScheduleMode)
	}
	if upd.LightAlarmPeriods != nil {
		detEl.SetAttrInt("LightAlarmPeriodNum", len(*upd.LightAlarmPeriods))
		detEl.SetAttr("LightAlarmPeriod", FormatPeriodList(*upd.LightAlarmPeriods, true))
	}
	if upd.AudioAlarmEnable != nil {
		detEl.SetAttrBool("AudioAlarmEnable", *upd.AudioAlarmEnable)
	}
	if upd.AudioAlarmTimes != nil {
		detEl.SetAttrInt("AudioAlarmTimes", *upd.AudioAlarmTimes)
	}
	if upd.AudioScheduleMode != nil {
		detEl.SetAttrInt("AudioScheduleMode", *upd.AudioScheduleMode)
	}
	if upd.AudioAlarmPeriods != nil {
		detEl.SetAttrInt("AudioAlarmPeriodNum", len(*upd.AudioAlarmPeriods))
		detEl.SetAttr("AudioAlarmPeriod", FormatPeriodList(*upd.AudioAlarmPeriods, true))
	}

	if upd.PushTime != nil || upd.OfflinePush != nil || upd.PushScheduleMode != nil || upd.PushSlots != nil {
		if pushEl == nil {
			pushEl = root.EnsureChild(pushTag)
		}
		if upd.PushTime != nil {
			pushEl.SetAttrBool("OfflinePush", upd.PushTime.OfflinePush)
			pushEl.SetAttrInt("ScheduleMode", upd.PushTime.ScheduleMode)
			applyPushSlots(pushEl, upd.PushTime.Slots)
		}
		if upd.OfflinePush != nil {
			pushEl.SetAttrBool("OfflinePush", *upd.OfflinePush)
		}
		if upd.PushScheduleMode != nil {
			pushEl.SetAttrInt("ScheduleMode", *upd.PushScheduleMode)
		}
		if upd.PushSlots != nil {
			applyPushSlots(pushEl, *upd.PushSlots)
		}
	}

	if _, err := c.doOK(ctx, MsgTypeConfigSet, setCode, 0, root.Serialize()); err != nil {
		return nil, err
	}
	return parseSmartObjectElems(detEl, pushEl), nil
}

func applyPushSlots(el *xmlElem, slots []PushTimeSlot) {
	for i := 0; i < MaxSmartPushSlots; i++ {
		sk, ek := pushSlotAttrNames(i)
		if i < len(slots) {
			el.SetAttr(sk, strings.TrimSpace(slots[i].StartTime))
			el.SetAttr(ek, strings.TrimSpace(slots[i].EndTime))
		} else {
			el.SetAttr(sk, "00:00:00")
			el.SetAttr(ek, "00:00:00")
		}
	}
}

// --- SmartPerimeter (GET 1402 / SET 1403) & VehiclePerimeter (GET 1412 / SET 1413) ---

// GetSmartPerimeter queries GET 1402 (<SmartConfig><RegionDetection/> +
// <CrossBoundaryDetection/>) with 1600x900 coordinates and optional TR38Y51
// TrackEnable.
func (c *Client) GetSmartPerimeter(ctx context.Context) (*SmartPerimeterConfig, error) {
	return c.getPerimeterPair(ctx, CodeGetSmartPerimeter, "RegionDetection", "CrossBoundaryDetection")
}

// SetSmartPerimeter performs a lossless RMW (GET 1402 -> SET 1403) on
// <RegionDetection> and/or <CrossBoundaryDetection>, clamping points into
// [0..1600]x[0..900] and preserving all unknown/Def* attributes.
func (c *Client) SetSmartPerimeter(ctx context.Context, upd SmartPerimeterUpdate) (*SmartPerimeterConfig, error) {
	return c.setPerimeterPair(ctx, CodeGetSmartPerimeter, CodeSetSmartPerimeter, "RegionDetection", "CrossBoundaryDetection", upd)
}

// GetVehiclePerimeter queries GET 1412 (<SmartConfig><VehicleRegion/> +
// <VehicleCrossBoundary/>). Cleanly returns ErrUnsupported on TR38Y51 (where
// firmware returns an empty <SmartConfig/>).
func (c *Client) GetVehiclePerimeter(ctx context.Context) (*SmartPerimeterConfig, error) {
	return c.getPerimeterPair(ctx, CodeGetVehiclePerimeter, "VehicleRegion", "VehicleCrossBoundary")
}

// SetVehiclePerimeter performs a lossless RMW (GET 1412 -> SET 1413) on
// <VehicleRegion> and/or <VehicleCrossBoundary>. Cleanly returns
// ErrUnsupported on TR38Y51.
func (c *Client) SetVehiclePerimeter(ctx context.Context, upd SmartPerimeterUpdate) (*SmartPerimeterConfig, error) {
	return c.setPerimeterPair(ctx, CodeGetVehiclePerimeter, CodeSetVehiclePerimeter, "VehicleRegion", "VehicleCrossBoundary", upd)
}

func (c *Client) getPerimeterPair(ctx context.Context, getCode, regionTag, crossTag string) (*SmartPerimeterConfig, error) {
	_, regEl, crossEl, err := c.fetchPerimeterElems(ctx, getCode, regionTag, crossTag)
	if err != nil {
		return nil, err
	}
	return &SmartPerimeterConfig{
		Region:        parsePerimeterRuleElem(regEl, 4),
		CrossBoundary: parsePerimeterRuleElem(crossEl, 2),
	}, nil
}

func (c *Client) fetchPerimeterElems(ctx context.Context, getCode, regionTag, crossTag string) (*xmlElem, *xmlElem, *xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, getCode, 0, "")
	if err != nil {
		if errors.Is(err, ErrDeviceRejected) {
			return nil, nil, nil, fmt.Errorf("%w: GET %s rejected: %v", ErrUnsupported, getCode, err)
		}
		return nil, nil, nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, nil, nil, err
	}
	root := findElem(nodes, "SmartConfig")
	var regEl, crossEl *xmlElem
	if root != nil {
		regEl = root.Child(regionTag)
		crossEl = root.Child(crossTag)
	} else {
		regEl = findElem(nodes, regionTag)
		crossEl = findElem(nodes, crossTag)
	}
	if regEl == nil && crossEl == nil {
		return nil, nil, nil, fmt.Errorf("%w: GET %s response missing <%s>/<%s>", ErrUnsupported, getCode, regionTag, crossTag)
	}
	if root == nil {
		root = &xmlElem{Name: "SmartConfig"}
		if regEl != nil {
			root.Children = append(root.Children, regEl)
		}
		if crossEl != nil {
			root.Children = append(root.Children, crossEl)
		}
	}
	return root, regEl, crossEl, nil
}

func parsePerimeterRuleElem(el *xmlElem, defaultMaxCap int) PerimeterRuleConfig {
	if el == nil {
		return PerimeterRuleConfig{MaxCoordinateCapability: defaultMaxCap}
	}
	_, hasTrack := el.Attr("TrackEnable")
	maxCap := el.AttrInt("MaxCoordinateCapability", defaultMaxCap)
	if maxCap <= 0 {
		maxCap = defaultMaxCap
	}
	return PerimeterRuleConfig{
		Enable:                  el.AttrBool("Enable"),
		DetectionAttr:           el.AttrInt("DetectionAttr", 0),
		DetectionSens:           el.AttrInt("DetectionSens", 25),
		ShowAlarmCount:          el.AttrBool("ShowAlarmCount"),
		ShowAlarmLine:           el.AttrBool("ShowAlarmLine"),
		VideoResolution:         strings.TrimSpace(el.AttrOr("VideoResolution", "")),
		MaxCoordinateCapability: maxCap,
		Points:                  ParseLineCoordinates(el.AttrOr("LineCoordinates", "")),
		LightAlarmEnable:        el.AttrBool("LightAlarmEnable"),
		LightDuration:           el.AttrInt("Lightduration", 30),
		LightScheduleMode:       el.AttrInt("LightScheduleMode", 0),
		LightAlarmPeriods:       ParsePeriodList(el.AttrOr("LightAlarmPeriod", "")),
		EmailAlarmEnable:        el.AttrBool("EmailAlarmEnable"),
		EmailDuration:           el.AttrInt("Emailduration", 0),
		EmailScheduleMode:       el.AttrInt("EmailScheduleMode", 0),
		EmailAlarmPeriods:       ParsePeriodList(el.AttrOr("EmailAlarmPeriod", "")),
		AudioAlarmEnable:        el.AttrBool("AudioAlarmEnable"),
		AudioAlarmTimes:         el.AttrInt("AudioAlarmTimes", 5),
		AudioScheduleMode:       el.AttrInt("AudioScheduleMode", 0),
		AudioAlarmPeriods:       ParsePeriodList(el.AttrOr("AudioAlarmPeriod", "")),
		HasTrackEnable:          hasTrack,
		TrackEnable:             el.AttrBool("TrackEnable"),
	}
}

func validatePerimeterRuleUpdate(upd *PerimeterRuleUpdate, maxCap int, isLine bool) error {
	if upd == nil {
		return nil
	}
	if upd.DetectionSens != nil && (*upd.DetectionSens < 1 || *upd.DetectionSens > 100) {
		return fmt.Errorf("%w: detectionSens must be in 1..100, got %d", ErrInvalidParam, *upd.DetectionSens)
	}
	if upd.LightDuration != nil && (*upd.LightDuration < 1 || *upd.LightDuration > 60) {
		return fmt.Errorf("%w: lightDuration must be in 1..60, got %d", ErrInvalidParam, *upd.LightDuration)
	}
	if upd.EmailDuration != nil && (*upd.EmailDuration < 0 || *upd.EmailDuration > 240) {
		return fmt.Errorf("%w: emailDuration must be in 0..240, got %d", ErrInvalidParam, *upd.EmailDuration)
	}
	if upd.AudioAlarmTimes != nil && (*upd.AudioAlarmTimes < 1 || *upd.AudioAlarmTimes > 10) {
		return fmt.Errorf("%w: audioAlarmTimes must be in 1..10, got %d", ErrInvalidParam, *upd.AudioAlarmTimes)
	}
	if upd.Points != nil {
		n := len(*upd.Points)
		if n > maxCap {
			return fmt.Errorf("%w: points count %d exceeds MaxCoordinateCapability %d", ErrInvalidParam, n, maxCap)
		}
		if n > 0 {
			if isLine && n != 2 {
				return fmt.Errorf("%w: cross-boundary line requires exactly 2 points, got %d", ErrInvalidParam, n)
			}
			if !isLine && n < 3 {
				return fmt.Errorf("%w: region polygon requires at least 3 points, got %d", ErrInvalidParam, n)
			}
		}
	}
	return nil
}

func applyPerimeterRuleUpdate(el *xmlElem, upd *PerimeterRuleUpdate) {
	if el == nil || upd == nil {
		return
	}
	if upd.Enable != nil {
		el.SetAttrBool("Enable", *upd.Enable)
	}
	if upd.DetectionAttr != nil {
		el.SetAttrInt("DetectionAttr", *upd.DetectionAttr)
	}
	if upd.DetectionSens != nil {
		el.SetAttrInt("DetectionSens", *upd.DetectionSens)
	}
	if upd.ShowAlarmCount != nil {
		el.SetAttrBool("ShowAlarmCount", *upd.ShowAlarmCount)
	}
	if upd.ShowAlarmLine != nil {
		el.SetAttrBool("ShowAlarmLine", *upd.ShowAlarmLine)
	}
	if upd.Points != nil {
		pts := *upd.Points
		if len(pts) == 0 {
			el.SetAttr("VideoResolution", "")
			el.SetAttrInt("LineCoordinatesNum", 0)
			el.SetAttr("LineCoordinates", "")
		} else {
			el.SetAttr("VideoResolution", fmt.Sprintf("%d*%d", SmartCanvasW, SmartCanvasH))
			el.SetAttrInt("LineCoordinatesNum", len(pts))
			el.SetAttr("LineCoordinates", FormatLineCoordinates(pts))
		}
	}
	if upd.LightAlarmEnable != nil {
		el.SetAttrBool("LightAlarmEnable", *upd.LightAlarmEnable)
	}
	if upd.LightDuration != nil {
		el.SetAttrInt("Lightduration", *upd.LightDuration)
	}
	if upd.LightScheduleMode != nil {
		el.SetAttrInt("LightScheduleMode", *upd.LightScheduleMode)
	}
	if upd.LightAlarmPeriods != nil {
		el.SetAttrInt("LightAlarmPeriodNum", len(*upd.LightAlarmPeriods))
		el.SetAttr("LightAlarmPeriod", FormatPeriodList(*upd.LightAlarmPeriods, false))
	}
	if upd.EmailAlarmEnable != nil {
		el.SetAttrBool("EmailAlarmEnable", *upd.EmailAlarmEnable)
	}
	if upd.EmailDuration != nil {
		el.SetAttrInt("Emailduration", *upd.EmailDuration)
	}
	if upd.EmailScheduleMode != nil {
		el.SetAttrInt("EmailScheduleMode", *upd.EmailScheduleMode)
	}
	if upd.EmailAlarmPeriods != nil {
		el.SetAttrInt("EmailAlarmPeriodNum", len(*upd.EmailAlarmPeriods))
		el.SetAttr("EmailAlarmPeriod", FormatPeriodList(*upd.EmailAlarmPeriods, false))
	}
	if upd.AudioAlarmEnable != nil {
		el.SetAttrBool("AudioAlarmEnable", *upd.AudioAlarmEnable)
	}
	if upd.AudioAlarmTimes != nil {
		el.SetAttrInt("AudioAlarmTimes", *upd.AudioAlarmTimes)
	}
	if upd.AudioScheduleMode != nil {
		el.SetAttrInt("AudioScheduleMode", *upd.AudioScheduleMode)
	}
	if upd.AudioAlarmPeriods != nil {
		el.SetAttrInt("AudioAlarmPeriodNum", len(*upd.AudioAlarmPeriods))
		el.SetAttr("AudioAlarmPeriod", FormatPeriodList(*upd.AudioAlarmPeriods, false))
	}
	if upd.TrackEnable != nil {
		el.SetAttrBool("TrackEnable", *upd.TrackEnable)
	}
}

func (c *Client) setPerimeterPair(ctx context.Context, getCode, setCode, regionTag, crossTag string, upd SmartPerimeterUpdate) (*SmartPerimeterConfig, error) {
	root, regEl, crossEl, err := c.fetchPerimeterElems(ctx, getCode, regionTag, crossTag)
	if err != nil {
		return nil, err
	}

	regCap := 4
	if regEl != nil {
		regCap = regEl.AttrInt("MaxCoordinateCapability", 4)
		if regCap <= 0 {
			regCap = 4
		}
	}
	crossCap := 2
	if crossEl != nil {
		crossCap = crossEl.AttrInt("MaxCoordinateCapability", 2)
		if crossCap <= 0 {
			crossCap = 2
		}
	}

	if err := validatePerimeterRuleUpdate(upd.Region, regCap, false); err != nil {
		return nil, err
	}
	if err := validatePerimeterRuleUpdate(upd.CrossBoundary, crossCap, true); err != nil {
		return nil, err
	}

	if upd.Region != nil && regEl == nil {
		return nil, fmt.Errorf("%w: <%s> absent on device", ErrUnsupported, regionTag)
	}
	if upd.CrossBoundary != nil && crossEl == nil {
		return nil, fmt.Errorf("%w: <%s> absent on device", ErrUnsupported, crossTag)
	}

	applyPerimeterRuleUpdate(regEl, upd.Region)
	applyPerimeterRuleUpdate(crossEl, upd.CrossBoundary)

	if _, err := c.doOK(ctx, MsgTypeConfigSet, setCode, 0, root.Serialize()); err != nil {
		return nil, err
	}
	return &SmartPerimeterConfig{
		Region:        parsePerimeterRuleElem(regEl, 4),
		CrossBoundary: parsePerimeterRuleElem(crossEl, 2),
	}, nil
}

// --- SmartDetection Summary (GET 1498 / SET 1499) ---

// GetSmartDetection queries GET 1498 (<SmartDetection>).
func (c *Client) GetSmartDetection(ctx context.Context) (*SmartDetectionSummary, error) {
	el, err := c.getSmartDetectionElem(ctx)
	if err != nil {
		return nil, err
	}
	return &SmartDetectionSummary{
		RegionDetectionEnable:        el.AttrBool("RegionDetectionEnable"),
		CrossBoundaryDetectionEnable: el.AttrBool("CrossBoundaryDetectionEnable"),
	}, nil
}

func (c *Client) getSmartDetectionElem(ctx context.Context) (*xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetSmartDetection, 0, "")
	if err != nil {
		if errors.Is(err, ErrDeviceRejected) {
			return nil, fmt.Errorf("%w: GET 1498 SmartDetection rejected: %v", ErrUnsupported, err)
		}
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	el := findElem(nodes, "SmartDetection")
	if el == nil {
		return nil, fmt.Errorf("%w: GET 1498 response missing <SmartDetection>", ErrUnsupported)
	}
	return el, nil
}

// SetSmartDetection performs a lossless RMW (GET 1498 -> SET 1499) on
// <SmartDetection RegionDetectionEnable="0|1" CrossBoundaryDetectionEnable="0|1"/>.
func (c *Client) SetSmartDetection(ctx context.Context, regionEnable, crossBoundaryEnable *bool) (*SmartDetectionSummary, error) {
	el, err := c.getSmartDetectionElem(ctx)
	if err != nil {
		return nil, err
	}
	if regionEnable != nil {
		el.SetAttrBool("RegionDetectionEnable", *regionEnable)
	}
	if crossBoundaryEnable != nil {
		el.SetAttrBool("CrossBoundaryDetectionEnable", *crossBoundaryEnable)
	}
	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetSmartDetection, 0, el.Serialize()); err != nil {
		return nil, err
	}
	return &SmartDetectionSummary{
		RegionDetectionEnable:        el.AttrBool("RegionDetectionEnable"),
		CrossBoundaryDetectionEnable: el.AttrBool("CrossBoundaryDetectionEnable"),
	}, nil
}
