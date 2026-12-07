package dahua

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const (
	// MotionGridRows is the vertical resolution of Dahua's motion detection grid.
	MotionGridRows = 18
	// MotionGridCols is the horizontal resolution of Dahua's motion detection grid.
	MotionGridCols = 22
	// MotionRowFullMask has all 22 horizontal cells enabled (0x3FFFFF = 4194303).
	MotionRowFullMask uint32 = (1 << MotionGridCols) - 1
)

// Sentinel errors returned when MotionDetect or SmartMotionDetect tables are
// not directly exposed by a device (e.g. Dahua NVR4232-4KS3 delegates
// MotionDetect to IPCs rather than exposing a local MotionDetect table).
var (
	ErrMotionUnsupported = errors.New("dahua: MotionDetect config not exposed on this device/channel")
	ErrSMDUnsupported    = errors.New("dahua: SmartMotionDetect config not exposed on this device/channel")
)

// --- 18x22 Motion Region Bitmask Helpers ---

// FullScreenMotionRegion returns a 18-row region bitmask with all 22x18 cells active.
func FullScreenMotionRegion() [MotionGridRows]uint32 {
	var r [MotionGridRows]uint32
	for i := range r {
		r[i] = MotionRowFullMask
	}
	return r
}

// DecodeMotionRegion unpacks Dahua's 18-row x 22-bit Region bitmask (bit c = col c)
// into a [18][22]bool grid.
func DecodeMotionRegion(region [MotionGridRows]uint32) [MotionGridRows][MotionGridCols]bool {
	var grid [MotionGridRows][MotionGridCols]bool
	for row := 0; row < MotionGridRows; row++ {
		mask := region[row] & MotionRowFullMask
		for col := 0; col < MotionGridCols; col++ {
			if (mask & (uint32(1) << col)) != 0 {
				grid[row][col] = true
			}
		}
	}
	return grid
}

// EncodeMotionRegion packs a [18][22]bool grid into Dahua's 18-row x 22-bit
// Region bitmask (masked to 0x3FFFFF per row).
func EncodeMotionRegion(grid [MotionGridRows][MotionGridCols]bool) [MotionGridRows]uint32 {
	var region [MotionGridRows]uint32
	for row := 0; row < MotionGridRows; row++ {
		var mask uint32
		for col := 0; col < MotionGridCols; col++ {
			if grid[row][col] {
				mask |= uint32(1) << col
			}
		}
		region[row] = mask & MotionRowFullMask
	}
	return region
}

// MotionRegionToGridSlice converts Dahua's [18]uint32 region bitmask into a
// [][]bool slice (18 rows x 22 cols) matching camera.MotionConfigInfo.Grid.
func MotionRegionToGridSlice(region [MotionGridRows]uint32) [][]bool {
	arr := DecodeMotionRegion(region)
	out := make([][]bool, MotionGridRows)
	for r := 0; r < MotionGridRows; r++ {
		row := make([]bool, MotionGridCols)
		copy(row, arr[r][:])
		out[r] = row
	}
	return out
}

// GridSliceToMotionRegion converts a 18x22 [][]bool slice into Dahua's [18]uint32
// bitmask, validating exact 18x22 dimensions.
func GridSliceToMotionRegion(grid [][]bool) ([MotionGridRows]uint32, error) {
	if len(grid) != MotionGridRows {
		return [MotionGridRows]uint32{}, fmt.Errorf("dahua: motion grid must have %d rows (got %d)", MotionGridRows, len(grid))
	}
	var fixed [MotionGridRows][MotionGridCols]bool
	for r := 0; r < MotionGridRows; r++ {
		if len(grid[r]) != MotionGridCols {
			return [MotionGridRows]uint32{}, fmt.Errorf("dahua: motion grid row %d must have %d cols (got %d)", r, MotionGridCols, len(grid[r]))
		}
		copy(fixed[r][:], grid[r])
	}
	return EncodeMotionRegion(fixed), nil
}

// CountMotionGridCells returns the number of enabled cells in a [18][22]bool grid.
func CountMotionGridCells(grid [MotionGridRows][MotionGridCols]bool) int {
	n := 0
	for r := 0; r < MotionGridRows; r++ {
		for c := 0; c < MotionGridCols; c++ {
			if grid[r][c] {
				n++
			}
		}
	}
	return n
}

func parseMotionRegionArray(v any) ([MotionGridRows]uint32, bool) {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return [MotionGridRows]uint32{}, false
	}
	var region [MotionGridRows]uint32
	n := len(arr)
	if n > MotionGridRows {
		n = MotionGridRows
	}
	for i := 0; i < n; i++ {
		region[i] = mediaUint32(arr[i]) & MotionRowFullMask
	}
	return region, true
}

func regionToAnySlice(region [MotionGridRows]uint32) []any {
	out := make([]any, MotionGridRows)
	for i := 0; i < MotionGridRows; i++ {
		out[i] = uint32(region[i] & MotionRowFullMask)
	}
	return out
}

func parseTimeSectionStrings(v any) [][]string {
	days, ok := v.([]any)
	if !ok || len(days) == 0 {
		return nil
	}
	out := make([][]string, len(days))
	for d, dayRaw := range days {
		periods, ok := dayRaw.([]any)
		if !ok {
			continue
		}
		row := make([]string, len(periods))
		for p, slotRaw := range periods {
			row[p] = mediaString(slotRaw)
		}
		out[d] = row
	}
	return out
}

func timeSectionStringsToAny(ts [][]string) []any {
	out := make([]any, len(ts))
	for d, row := range ts {
		periods := make([]any, len(row))
		for p, s := range row {
			periods[p] = s
		}
		out[d] = periods
	}
	return out
}

func mediaDisabledSchedule() []any {
	out := make([]any, 7)
	for d := range out {
		periods := make([]any, 6)
		for p := range periods {
			periods[p] = "0 00:00:00-24:00:00"
		}
		out[d] = periods
	}
	return out
}

func parseLightingLink(v any) bool {
	if m, ok := v.(map[string]any); ok {
		return mediaBoolKey(m, "Enable", "enable")
	}
	return mediaBool(v)
}

func setLightingLinkPreserve(eh map[string]any, enable bool) {
	if m, ok := eh["LightingLink"].(map[string]any); ok {
		mediaSetBoolKeyPreserve(m, enable, "Enable", "enable")
		return
	}
	eh["LightingLink"] = enable
}

// --- 1. Motion Detection (MotionDetect[ch], 18x22 Grid + EventHandler) ---

// MotionEventHandlerDVRIP models MotionDetect[ch].EventHandler linkages.
type MotionEventHandlerDVRIP struct {
	RecordEnable   bool       `json:"recordEnable"`
	LogEnable      bool       `json:"logEnable"`
	BeepEnable     bool       `json:"beepEnable"`
	MailEnable     bool       `json:"mailEnable"`
	SnapshotEnable bool       `json:"snapshotEnable"`
	AlarmOutEnable bool       `json:"alarmOutEnable"`
	VoiceEnable    bool       `json:"voiceEnable"`
	LightingLink   bool       `json:"lightingLink"`
	TimeSection    [][]string `json:"timeSection,omitempty"`
	Schedule24x7   bool       `json:"schedule24x7"`
}

// MotionDVRIP is the full read-back state of MotionDetect[ch].
type MotionDVRIP struct {
	Channel       int                                  `json:"channel"`
	Supported     bool                                 `json:"supported"`
	DetectVersion string                               `json:"detectVersion,omitempty"`
	Enable        bool                                 `json:"enable"`
	Level         int                                  `json:"level"`     // coarse level 0..6
	Sensitive     int                                  `json:"sensitive"` // MotionDetectWindow[0].Sensitive (0..100)
	Threshold     int                                  `json:"threshold"` // MotionDetectWindow[0].Threshold (0..100)
	Region        [MotionGridRows]uint32               `json:"region"`    // 18 rows of 22-bit masks (0x3FFFFF)
	Grid          [MotionGridRows][MotionGridCols]bool `json:"grid"`
	FullScreen    bool                                 `json:"fullScreen"`
	CellCount     int                                  `json:"cellCount"`
	EventHandler  MotionEventHandlerDVRIP              `json:"eventHandler"`
}

// MotionEventHandlerUpdate carries partial EventHandler updates for SetMotionDVRIP.
type MotionEventHandlerUpdate struct {
	RecordEnable   *bool      `json:"recordEnable,omitempty"`
	LogEnable      *bool      `json:"logEnable,omitempty"`
	BeepEnable     *bool      `json:"beepEnable,omitempty"`
	MailEnable     *bool      `json:"mailEnable,omitempty"`
	SnapshotEnable *bool      `json:"snapshotEnable,omitempty"`
	AlarmOutEnable *bool      `json:"alarmOutEnable,omitempty"`
	VoiceEnable    *bool      `json:"voiceEnable,omitempty"`
	LightingLink   *bool      `json:"lightingLink,omitempty"`
	TimeSection    [][]string `json:"timeSection,omitempty"`
	Schedule24x7   *bool      `json:"schedule24x7,omitempty"`
}

// MotionDVRIPUpdate carries partial updates for SetMotionDVRIP.
// Region update precedence: Grid > Region > FullScreen (nil leaves existing Region intact).
type MotionDVRIPUpdate struct {
	Enable       *bool                                 `json:"enable,omitempty"`
	Level        *int                                  `json:"level,omitempty"`      // 0..6
	Sensitive    *int                                  `json:"sensitive,omitempty"`  // 0..100
	Threshold    *int                                  `json:"threshold,omitempty"`  // 0..100
	FullScreen   *bool                                 `json:"fullScreen,omitempty"` // true => all 0x3FFFFF, false => all 0
	Region       *[MotionGridRows]uint32               `json:"region,omitempty"`
	Grid         *[MotionGridRows][MotionGridCols]bool `json:"grid,omitempty"`
	EventHandler *MotionEventHandlerUpdate             `json:"eventHandler,omitempty"`
}

// GetMotionDVRIP reads MotionDetect[ch] (18x22 region bitmask, sensitivity,
// threshold, and EventHandler linkages). On NVRs where MotionDetect is not
// directly exposed via configManager (e.g. DHI-NVR4232-4KS3), it degrades
// gracefully returning MotionDVRIP{Channel: ch, Supported: false}, nil.
func (c *Client) GetMotionDVRIP(ctx context.Context, ch int) (MotionDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return MotionDVRIP{}, err
	}
	if ch < 0 {
		return MotionDVRIP{}, fmt.Errorf("dahua: invalid motion channel %d", ch)
	}
	out := MotionDVRIP{Channel: ch}

	md, err := c.mediaGetChannelMap("MotionDetect", ch)
	if err != nil {
		if mediaIsRPCError(err) {
			return out, nil
		}
		return out, err
	}

	out.Supported = true
	out.DetectVersion = mediaString(md["DetectVersion"])
	out.Enable = mediaBool(md["Enable"])
	out.Level = mediaInt(md["Level"])

	// V3.0 firmware stores Sensitive/Threshold/Region in MotionDetectWindow[0];
	// older V2 firmware stores Region (and optionally Sensitive/Threshold) at top level.
	var regionFound bool
	if winArr, ok := md["MotionDetectWindow"].([]any); ok && len(winArr) > 0 {
		if win0, ok := winArr[0].(map[string]any); ok {
			out.Sensitive = mediaInt(win0["Sensitive"])
			out.Threshold = mediaInt(win0["Threshold"])
			if r, ok := parseMotionRegionArray(win0["Region"]); ok {
				out.Region = r
				regionFound = true
			}
		}
	}
	if !regionFound {
		if r, ok := parseMotionRegionArray(md["Region"]); ok {
			out.Region = r
		}
		if out.Sensitive == 0 {
			out.Sensitive = mediaInt(md["Sensitive"])
		}
		if out.Threshold == 0 {
			out.Threshold = mediaInt(md["Threshold"])
		}
	}

	out.Grid = DecodeMotionRegion(out.Region)
	out.CellCount = CountMotionGridCells(out.Grid)
	out.FullScreen = out.CellCount == MotionGridRows*MotionGridCols

	if eh, ok := md["EventHandler"].(map[string]any); ok {
		out.EventHandler = MotionEventHandlerDVRIP{
			RecordEnable:   mediaBool(eh["RecordEnable"]),
			LogEnable:      mediaBool(eh["LogEnable"]),
			BeepEnable:     mediaBool(eh["BeepEnable"]),
			MailEnable:     mediaBool(eh["MailEnable"]),
			SnapshotEnable: mediaBool(eh["SnapshotEnable"]),
			AlarmOutEnable: mediaBool(eh["AlarmOutEnable"]),
			VoiceEnable:    mediaBool(eh["VoiceEnable"]),
			LightingLink:   parseLightingLink(eh["LightingLink"]),
			TimeSection:    parseTimeSectionStrings(eh["TimeSection"]),
			Schedule24x7:   isTiming24x7(eh["TimeSection"]),
		}
	}

	return out, nil
}

// SetMotionDVRIP performs a lossless RMW update on MotionDetect[ch] and returns
// the read-back MotionDVRIP state. Returns ErrMotionUnsupported if the device
// does not expose MotionDetect on this channel.
func (c *Client) SetMotionDVRIP(ctx context.Context, ch int, upd MotionDVRIPUpdate) (MotionDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return MotionDVRIP{}, err
	}
	if ch < 0 {
		return MotionDVRIP{}, fmt.Errorf("dahua: invalid motion channel %d", ch)
	}
	if upd.Level != nil && (*upd.Level < 0 || *upd.Level > 6) {
		return MotionDVRIP{}, fmt.Errorf("dahua: motion Level %d out of range [0..6]", *upd.Level)
	}
	if upd.Sensitive != nil && (*upd.Sensitive < 0 || *upd.Sensitive > 100) {
		return MotionDVRIP{}, fmt.Errorf("dahua: motion Sensitive %d out of range [0..100]", *upd.Sensitive)
	}
	if upd.Threshold != nil && (*upd.Threshold < 0 || *upd.Threshold > 100) {
		return MotionDVRIP{}, fmt.Errorf("dahua: motion Threshold %d out of range [0..100]", *upd.Threshold)
	}

	// Resolve requested region update (if any).
	var newRegion *[MotionGridRows]uint32
	if upd.Grid != nil {
		r := EncodeMotionRegion(*upd.Grid)
		newRegion = &r
	} else if upd.Region != nil {
		var r [MotionGridRows]uint32
		for i := 0; i < MotionGridRows; i++ {
			r[i] = upd.Region[i] & MotionRowFullMask
		}
		newRegion = &r
	} else if upd.FullScreen != nil {
		var r [MotionGridRows]uint32
		if *upd.FullScreen {
			r = FullScreenMotionRegion()
		}
		newRegion = &r
	}

	err := c.mediaMutateChannelMap("MotionDetect", ch, func(md map[string]any) error {
		if upd.Enable != nil {
			md["Enable"] = *upd.Enable
		}
		if upd.Level != nil {
			md["Level"] = *upd.Level
		}

		// Update V3.0 MotionDetectWindow[0] if present; otherwise top-level V2 fields.
		hasWindow := false
		if winArr, ok := md["MotionDetectWindow"].([]any); ok && len(winArr) > 0 {
			if win0, ok := winArr[0].(map[string]any); ok {
				hasWindow = true
				if upd.Sensitive != nil {
					win0["Sensitive"] = *upd.Sensitive
				}
				if upd.Threshold != nil {
					win0["Threshold"] = *upd.Threshold
				}
				if newRegion != nil {
					win0["Region"] = regionToAnySlice(*newRegion)
				}
			}
		}
		if !hasWindow {
			if upd.Sensitive != nil {
				md["Sensitive"] = *upd.Sensitive
			}
			if upd.Threshold != nil {
				md["Threshold"] = *upd.Threshold
			}
			if newRegion != nil {
				md["Region"] = regionToAnySlice(*newRegion)
			}
		} else if newRegion != nil {
			// If firmware also keeps a mirrored top-level Region array alongside V3 window, keep it synced.
			if _, hasTopRegion := md["Region"]; hasTopRegion {
				md["Region"] = regionToAnySlice(*newRegion)
			}
		}

		if upd.EventHandler != nil {
			eh := subMap(md, "EventHandler")
			u := upd.EventHandler
			if u.RecordEnable != nil {
				eh["RecordEnable"] = *u.RecordEnable
			}
			if u.LogEnable != nil {
				eh["LogEnable"] = *u.LogEnable
			}
			if u.BeepEnable != nil {
				eh["BeepEnable"] = *u.BeepEnable
			}
			if u.MailEnable != nil {
				eh["MailEnable"] = *u.MailEnable
			}
			if u.SnapshotEnable != nil {
				eh["SnapshotEnable"] = *u.SnapshotEnable
			}
			if u.AlarmOutEnable != nil {
				eh["AlarmOutEnable"] = *u.AlarmOutEnable
			}
			if u.VoiceEnable != nil {
				eh["VoiceEnable"] = *u.VoiceEnable
			}
			if u.LightingLink != nil {
				setLightingLinkPreserve(eh, *u.LightingLink)
			}
			if u.TimeSection != nil {
				eh["TimeSection"] = timeSectionStringsToAny(u.TimeSection)
			} else if u.Schedule24x7 != nil {
				if *u.Schedule24x7 {
					eh["TimeSection"] = timingSchedule()
				} else {
					eh["TimeSection"] = mediaDisabledSchedule()
				}
			}
		}
		return nil
	})
	if err != nil {
		if mediaIsRPCError(err) {
			return MotionDVRIP{Channel: ch, Supported: false}, fmt.Errorf("%w: %v", ErrMotionUnsupported, err)
		}
		return MotionDVRIP{}, err
	}

	return c.GetMotionDVRIP(ctx, ch)
}

// --- 2. Smart Motion Detection (SmartMotionDetect[ch] / LocalSmartMotionDetect[ch]) ---

// SMDDVRIP holds Smart Motion Detection (Human / Vehicle / Animal) settings.
type SMDDVRIP struct {
	Channel     int    `json:"channel"`
	Supported   bool   `json:"supported"`
	TableName   string `json:"tableName,omitempty"` // "SmartMotionDetect" or "LocalSmartMotionDetect"
	Enable      bool   `json:"enable"`
	Sensitivity string `json:"sensitivity"` // "Low" | "Middle" | "High"
	Human       bool   `json:"human"`
	Vehicle     bool   `json:"vehicle"`
	Animal      bool   `json:"animal"`
}

// SMDDVRIPUpdate carries partial updates for SetSMDDVRIP.
type SMDDVRIPUpdate struct {
	Enable      *bool   `json:"enable,omitempty"`
	Sensitivity *string `json:"sensitivity,omitempty"` // "Low" | "Middle" | "High"
	Human       *bool   `json:"human,omitempty"`
	Vehicle     *bool   `json:"vehicle,omitempty"`
	Animal      *bool   `json:"animal,omitempty"`
}

var smdTableCandidates = []string{"SmartMotionDetect", "LocalSmartMotionDetect"}

func normalizeSMDSensitivity(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "low":
		return "Low", nil
	case "middle", "medium":
		return "Middle", nil
	case "high":
		return "High", nil
	default:
		return "", fmt.Errorf("dahua: invalid SMD sensitivity %q (must be Low, Middle, or High)", raw)
	}
}

func parseSMDObj(ch int, tableName string, m map[string]any) SMDDVRIP {
	out := SMDDVRIP{
		Channel:     ch,
		Supported:   true,
		TableName:   tableName,
		Enable:      mediaBool(m["Enable"]),
		Sensitivity: mediaString(m["Sensitivity"]),
	}
	if ot, ok := m["ObjectTypes"].(map[string]any); ok {
		out.Human = mediaBool(ot["Human"])
		out.Vehicle = mediaBool(ot["Vehicle"])
		out.Animal = mediaBool(ot["Animal"])
	} else {
		out.Human = mediaBool(m["Human"])
		out.Vehicle = mediaBool(m["Vehicle"])
		out.Animal = mediaBool(m["Animal"])
	}
	return out
}

// GetSMDDVRIP reads Smart Motion Detection settings from SmartMotionDetect[ch],
// falling back to LocalSmartMotionDetect[ch] (Dahua NVRs). If neither table is
// exposed by the device, it degrades gracefully with Supported=false.
func (c *Client) GetSMDDVRIP(ctx context.Context, ch int) (SMDDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return SMDDVRIP{}, err
	}
	if ch < 0 {
		return SMDDVRIP{}, fmt.Errorf("dahua: invalid SMD channel %d", ch)
	}

	for _, tableName := range smdTableCandidates {
		if err := mediaCtxErr(ctx); err != nil {
			return SMDDVRIP{}, err
		}
		m, err := c.mediaGetChannelMap(tableName, ch)
		if err == nil {
			return parseSMDObj(ch, tableName, m), nil
		}
		if !mediaIsRPCError(err) {
			return SMDDVRIP{}, err
		}
	}
	return SMDDVRIP{Channel: ch, Supported: false}, nil
}

// SetSMDDVRIP updates SmartMotionDetect[ch] (falling back to
// LocalSmartMotionDetect[ch] on Dahua NVRs) via lossless RMW, preserving
// EventHandler and all untouched keys. Returns ErrSMDUnsupported if neither
// table is exposed.
func (c *Client) SetSMDDVRIP(ctx context.Context, ch int, upd SMDDVRIPUpdate) (SMDDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return SMDDVRIP{}, err
	}
	if ch < 0 {
		return SMDDVRIP{}, fmt.Errorf("dahua: invalid SMD channel %d", ch)
	}

	var normSens string
	if upd.Sensitivity != nil {
		var err error
		if normSens, err = normalizeSMDSensitivity(*upd.Sensitivity); err != nil {
			return SMDDVRIP{}, err
		}
	}

	mutate := func(m map[string]any) error {
		if upd.Enable != nil {
			m["Enable"] = *upd.Enable
		}
		if upd.Sensitivity != nil {
			m["Sensitivity"] = normSens
		}
		if upd.Human != nil || upd.Vehicle != nil || upd.Animal != nil {
			// Preserve firmware layout: use ObjectTypes when present (or default),
			// or flat top-level keys if the device exposed them without ObjectTypes.
			var target map[string]any
			if ot, ok := m["ObjectTypes"].(map[string]any); ok {
				target = ot
			} else if _, hasFlatH := m["Human"]; hasFlatH {
				target = m
			} else if _, hasFlatV := m["Vehicle"]; hasFlatV {
				target = m
			} else {
				target = subMap(m, "ObjectTypes")
			}
			if upd.Human != nil {
				target["Human"] = *upd.Human
			}
			if upd.Vehicle != nil {
				target["Vehicle"] = *upd.Vehicle
			}
			if upd.Animal != nil {
				target["Animal"] = *upd.Animal
			}
		}
		return nil
	}

	var lastRPCErr error
	written := false
	for _, tableName := range smdTableCandidates {
		if err := mediaCtxErr(ctx); err != nil {
			return SMDDVRIP{}, err
		}
		err := c.mediaMutateChannelMap(tableName, ch, mutate)
		if err == nil {
			written = true
			break
		}
		if !mediaIsRPCError(err) {
			return SMDDVRIP{}, err
		}
		lastRPCErr = err
	}
	if !written {
		return SMDDVRIP{Channel: ch, Supported: false}, fmt.Errorf("%w: %v", ErrSMDUnsupported, lastRPCErr)
	}

	return c.GetSMDDVRIP(ctx, ch)
}

// --- 3. System Exceptions (5 Standard Exception Tables) ---

type exceptionTableSpec struct {
	key    string
	label  string
	tables []string // primary table first, optional fallback second
}

var dahuaExceptionSpecs = []exceptionTableSpec{
	{key: "diskFull", label: "HDD Full", tables: []string{"StorageLowSpace", "StorageNotExist"}},
	{key: "diskError", label: "HDD Error", tables: []string{"StorageFailure"}},
	{key: "nicBroken", label: "Network Disconnected", tables: []string{"NetAbort"}},
	{key: "ipConflict", label: "IP Address Conflict", tables: []string{"IPConflict"}},
	{key: "illAccess", label: "Illegal Login", tables: []string{"LoginFailureAlarm"}},
}

func lookupExceptionSpec(key string) (exceptionTableSpec, bool) {
	for _, s := range dahuaExceptionSpecs {
		if s.key == key {
			return s, true
		}
	}
	return exceptionTableSpec{}, false
}

// ExceptionItemDVRIP holds one Dahua system exception table's EventHandler linkages.
type ExceptionItemDVRIP struct {
	Key            string `json:"key"` // "diskFull" | "diskError" | "nicBroken" | "ipConflict" | "illAccess"
	Label          string `json:"label,omitempty"`
	TableName      string `json:"tableName,omitempty"` // actual Dahua table used
	Supported      bool   `json:"supported"`
	Enable         bool   `json:"enable"`
	BeepEnable     bool   `json:"beepEnable"`     // AudibleWarning
	LogEnable      bool   `json:"logEnable"`      // NotifyCenter
	MailEnable     bool   `json:"mailEnable"`     // Email
	AlarmOutEnable bool   `json:"alarmOutEnable"` // AlarmOut
	TipEnable      bool   `json:"tipEnable"`      // MonitorWarning
}

// ExceptionsDVRIP holds all 5 standard system exception configurations.
type ExceptionsDVRIP struct {
	Items []ExceptionItemDVRIP `json:"items"`
}

// ExceptionItemDVRIPUpdate carries updates for one system exception key.
type ExceptionItemDVRIPUpdate struct {
	Key            string `json:"key"`
	Enable         *bool  `json:"enable,omitempty"`
	BeepEnable     bool   `json:"beepEnable"`
	LogEnable      bool   `json:"logEnable"`
	MailEnable     bool   `json:"mailEnable"`
	AlarmOutEnable bool   `json:"alarmOutEnable"`
	TipEnable      bool   `json:"tipEnable"`
}

// ExceptionsDVRIPUpdate carries updates for SetExceptionsDVRIP.
type ExceptionsDVRIPUpdate struct {
	Items []ExceptionItemDVRIPUpdate `json:"items"`
}

func (c *Client) readExceptionRoot(tableName string) (map[string]any, error) {
	raw, err := c.mediaGetConfigRaw(tableName)
	if err != nil {
		return nil, err
	}
	switch t := raw.(type) {
	case map[string]any:
		return t, nil
	case []any:
		if len(t) == 0 {
			return nil, &mediaRPCError{method: "getConfig " + tableName, detail: "empty array"}
		}
		m, ok := t[0].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("dahua: %s[0]: unexpected shape %T", tableName, t[0])
		}
		return m, nil
	default:
		return nil, fmt.Errorf("dahua: %s: unexpected table shape %T", tableName, raw)
	}
}

func (c *Client) mutateExceptionTable(tableName string, mutate func(map[string]any)) error {
	raw, err := c.mediaGetConfigRaw(tableName)
	if err != nil {
		return err
	}
	switch t := raw.(type) {
	case map[string]any:
		mutate(t)
		return c.mediaSetConfigRaw(tableName, t)
	case []any:
		if len(t) == 0 {
			return &mediaRPCError{method: "setConfig " + tableName, detail: "empty array"}
		}
		m, ok := t[0].(map[string]any)
		if !ok {
			return fmt.Errorf("dahua: %s[0]: unexpected shape %T", tableName, t[0])
		}
		mutate(m)
		t[0] = m
		return c.mediaSetConfigRaw(tableName, t)
	default:
		return fmt.Errorf("dahua: %s: unexpected table shape %T", tableName, raw)
	}
}

// GetExceptionsDVRIP reads the 5 standard system exception tables
// (StorageLowSpace/StorageNotExist -> diskFull, StorageFailure -> diskError,
// NetAbort -> nicBroken, IPConflict -> ipConflict, LoginFailureAlarm -> illAccess).
// Individual missing or authority-gated tables degrade cleanly with Supported=false.
func (c *Client) GetExceptionsDVRIP(ctx context.Context) (ExceptionsDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return ExceptionsDVRIP{}, err
	}
	out := ExceptionsDVRIP{
		Items: make([]ExceptionItemDVRIP, 0, len(dahuaExceptionSpecs)),
	}
	for _, spec := range dahuaExceptionSpecs {
		if err := mediaCtxErr(ctx); err != nil {
			return out, err
		}
		item := ExceptionItemDVRIP{
			Key:   spec.key,
			Label: spec.label,
		}
		for _, tbl := range spec.tables {
			root, err := c.readExceptionRoot(tbl)
			if err != nil {
				if mediaIsRPCError(err) {
					continue
				}
				return out, err
			}
			item.Supported = true
			item.TableName = tbl
			if eh, ok := root["EventHandler"].(map[string]any); ok {
				item.BeepEnable = mediaBool(eh["BeepEnable"])
				item.LogEnable = mediaBool(eh["LogEnable"])
				item.MailEnable = mediaBool(eh["MailEnable"])
				item.AlarmOutEnable = mediaBool(eh["AlarmOutEnable"])
				item.TipEnable = mediaBool(eh["TipEnable"])
			}
			if v, has := root["Enable"]; has {
				item.Enable = mediaBool(v)
			} else {
				item.Enable = item.BeepEnable || item.LogEnable || item.MailEnable || item.AlarmOutEnable || item.TipEnable
			}
			break
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

// SetExceptionsDVRIP updates the requested system exception tables via lossless
// RMW (preserving all untouched keys in each table and its EventHandler), then
// returns the read-back ExceptionsDVRIP snapshot.
func (c *Client) SetExceptionsDVRIP(ctx context.Context, upd ExceptionsDVRIPUpdate) (ExceptionsDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return ExceptionsDVRIP{}, err
	}
	for _, item := range upd.Items {
		if _, ok := lookupExceptionSpec(item.Key); !ok {
			return ExceptionsDVRIP{}, fmt.Errorf("dahua: unknown exception key %q", item.Key)
		}
	}

	for _, item := range upd.Items {
		if err := mediaCtxErr(ctx); err != nil {
			return ExceptionsDVRIP{}, err
		}
		spec, _ := lookupExceptionSpec(item.Key)
		anyLink := item.BeepEnable || item.LogEnable || item.MailEnable || item.AlarmOutEnable || item.TipEnable

		mutate := func(root map[string]any) {
			eh := subMap(root, "EventHandler")
			eh["BeepEnable"] = item.BeepEnable
			eh["LogEnable"] = item.LogEnable
			eh["MailEnable"] = item.MailEnable
			eh["AlarmOutEnable"] = item.AlarmOutEnable
			eh["TipEnable"] = item.TipEnable
			if item.Enable != nil {
				root["Enable"] = *item.Enable
			} else if _, hasEnable := root["Enable"]; hasEnable {
				root["Enable"] = anyLink
			}
		}

		var lastRPCErr error
		written := false
		for _, tbl := range spec.tables {
			err := c.mutateExceptionTable(tbl, mutate)
			if err == nil {
				written = true
				break
			}
			if !mediaIsRPCError(err) {
				return ExceptionsDVRIP{}, err
			}
			lastRPCErr = err
		}
		if !written {
			return ExceptionsDVRIP{}, fmt.Errorf("dahua: SetExceptionsDVRIP %s: %w", item.Key, lastRPCErr)
		}
	}

	return c.GetExceptionsDVRIP(ctx)
}
