package dahua

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Dahua RecordMode[ch].Mode constants verified across Dahua/KBVision/Imou firmware.
const (
	RecordModeAuto   = 0 // Schedule-driven recording
	RecordModeManual = 1 // Manual 24x7 continuous recording
	RecordModeOff    = 2 // Recording disabled / stopped
)

// Canonical storage disk work modes for SetStorageWorkMode.
const (
	StorageWorkModeReadWrite = "ReadWrite"
	StorageWorkModeReadOnly  = "ReadOnly"
	StorageWorkModeRedundant = "Redundant"
)

// Canonical HDD S.M.A.R.T. health classification strings.
const (
	HDDHealthHealthy  = "healthy"
	HDDHealthWarning  = "warning"
	HDDHealthCritical = "critical"
)

// StorageQuotaDVRIP holds optional per-channel or global storage quota
// settings from StorageChannelQuota / StorageQuota.
type StorageQuotaDVRIP struct {
	Supported  bool   `json:"supported"`
	TableName  string `json:"tableName,omitempty"`
	Channel    int    `json:"channel,omitempty"`
	Days       int    `json:"days,omitempty"`
	Bitrate    int    `json:"bitrate,omitempty"`
	StreamMode int    `json:"streamMode,omitempty"`
	PicRatio   int    `json:"picRatio,omitempty"`
	RecRatio   int    `json:"recRatio,omitempty"`
}

// RecordWorkStateDVRIP holds live per-channel recording state reported by
// recordManager.getStateAll.
type RecordWorkStateDVRIP struct {
	Channel     int      `json:"channel"`
	Supported   bool     `json:"supported"`
	Recording   bool     `json:"recording"`
	Flags       []string `json:"flags,omitempty"`
	Extra1State bool     `json:"extra1State,omitempty"`
	Extra1Flags []string `json:"extra1Flags,omitempty"`
}

// RecordScheduleDVRIP aggregates pure-DVRIP recording schedule, mode,
// overwrite, pack length, optional storage quota, and live recording state.
type RecordScheduleDVRIP struct {
	Channel       int                  `json:"channel"`
	Enable        bool                 `json:"enable"`
	Mode          int                  `json:"mode"` // 0=Auto/Schedule, 1=Manual/24x7, 2=Off
	ModeExtra1    int                  `json:"modeExtra1,omitempty"`
	ModeExtra2    int                  `json:"modeExtra2,omitempty"`
	PreRecord     int                  `json:"preRecord"`     // seconds
	MaxRecordTime int                  `json:"maxRecordTime"` // seconds
	Redundancy    bool                 `json:"redundancy"`
	Stream        int                  `json:"stream"` // 0=Main, 1=Sub
	Format        string               `json:"format,omitempty"`
	HolidayEnable bool                 `json:"holidayEnable,omitempty"`
	TimeSection   [][]string           `json:"timeSection,omitempty"`
	OverWrite     bool                 `json:"overWrite"`
	FileHoldTime  int                  `json:"fileHoldTime,omitempty"`
	PacketLength  int                  `json:"packetLength"` // 1..60 min
	PacketSize    int                  `json:"packetSize,omitempty"`
	PacketType    int                  `json:"packetType,omitempty"`
	Quota         StorageQuotaDVRIP    `json:"quota"`
	WorkState     RecordWorkStateDVRIP `json:"workState"`
}

// RecordScheduleDVRIPUpdate carries partial updates for SetRecordScheduleDVRIP.
// Only non-nil fields are written back via GET-modify-SET.
type RecordScheduleDVRIPUpdate struct {
	Enable        *bool      `json:"enable,omitempty"`
	Mode          *int       `json:"mode,omitempty"` // 0=Auto, 1=Manual, 2=Off
	ModeExtra1    *int       `json:"modeExtra1,omitempty"`
	PreRecord     *int       `json:"preRecord,omitempty"`
	MaxRecordTime *int       `json:"maxRecordTime,omitempty"`
	Redundancy    *bool      `json:"redundancy,omitempty"`
	Stream        *int       `json:"stream,omitempty"`
	HolidayEnable *bool      `json:"holidayEnable,omitempty"`
	TimeSection   [][]string `json:"timeSection,omitempty"`
	OverWrite     *bool      `json:"overWrite,omitempty"`
	FileHoldTime  *int       `json:"fileHoldTime,omitempty"`
	PacketLength  *int       `json:"packetLength,omitempty"` // 1..60 min
	QuotaDays     *int       `json:"quotaDays,omitempty"`
	QuotaBitrate  *int       `json:"quotaBitrate,omitempty"`
	QuotaStream   *int       `json:"quotaStreamMode,omitempty"`
}

// SMARTAttribute holds one parsed ATA S.M.A.R.T. attribute from
// devStorage.getSmartValue.
type SMARTAttribute struct {
	ID        int    `json:"id"`
	Name      string `json:"name,omitempty"`
	Value     int    `json:"value,omitempty"`
	Worst     int    `json:"worst,omitempty"`
	Threshold int    `json:"threshold,omitempty"`
	Raw       int64  `json:"raw"`
	Status    string `json:"status,omitempty"`
}

// SDCIDInfo holds SD/MMC card identification metadata reported inside
// storage.getDeviceAllInfo on IPCs (e.g. Imou/Dahua microSD slots).
type SDCIDInfo struct {
	ProductName  string `json:"productName,omitempty"`
	ProductDate  string `json:"productDate,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
	Serial       string `json:"serial,omitempty"`
}

// HDDHealthInfo describes one physical storage device (SATA HDD on NVRs/XVRs
// or microSD/MMC card on IPCs) including metadata, S.M.A.R.T. health counters,
// and derived HealthStatus ("healthy" | "warning" | "critical").
type HDDHealthInfo struct {
	Name                 string           `json:"name"`
	Model                string           `json:"model,omitempty"`
	Firmware             string           `json:"firmware,omitempty"`
	SerialNo             string           `json:"serialNo,omitempty"`
	Bus                  string           `json:"bus,omitempty"`        // SATA, MMC, USB
	WorkGroup            string           `json:"workGroup,omitempty"`  // ReadWrite, ReadOnly, Redundant
	FileSystem           string           `json:"fileSystem,omitempty"` // FAT32, DHFS, ext4
	State                string           `json:"state,omitempty"`
	CapacityBytes        int64            `json:"capacityBytes"`
	UsedBytes            int64            `json:"usedBytes,omitempty"`
	RemainBytes          int64            `json:"remainBytes,omitempty"`
	SmartSupported       bool             `json:"smartSupported"`
	TemperatureC         int              `json:"temperatureC,omitempty"`
	PowerOnHours         int64            `json:"powerOnHours,omitempty"`
	ReallocatedSectors   int64            `json:"reallocatedSectors,omitempty"`
	PendingSectors       int64            `json:"pendingSectors,omitempty"`
	UncorrectableSectors int64            `json:"uncorrectableSectors,omitempty"`
	ReadErrorRate        int64            `json:"readErrorRate,omitempty"`
	CRCErrors            int64            `json:"crcErrors,omitempty"`
	HealthStatus         string           `json:"healthStatus"` // "healthy" | "warning" | "critical"
	Warnings             []string         `json:"warnings,omitempty"`
	CIDInfo              *SDCIDInfo       `json:"cidInfo,omitempty"`
	Attributes           []SMARTAttribute `json:"attributes,omitempty"`
}

// DahuaCapabilities aggregates pure-DVRIP capability RPCs for a device/channel:
// encode.getCaps, encode.getSmartCaps, devVideoInput.getCapsEx/getCaps,
// devAudioEncode.getTypes, devAudioInput.getCaps, storage.getCaps, and
// recordManager.getCaps. Unavailable RPCs are skipped gracefully.
type DahuaCapabilities struct {
	Channel              int            `json:"channel"`
	Resolutions          []string       `json:"resolutions,omitempty"`
	VideoCodecs          []string       `json:"videoCodecs,omitempty"`
	AudioCodecs          []string       `json:"audioCodecs,omitempty"`
	SmartEncodeSupported bool           `json:"smartEncodeSupported"`
	SmartCaps            []int          `json:"smartCaps,omitempty"`
	HasWDR               bool           `json:"hasWDR"`
	HasHLC               bool           `json:"hasHLC"`
	HasSmartIR           bool           `json:"hasSmartIR"`
	HasFlip              bool           `json:"hasFlip"`
	HasMirror            bool           `json:"hasMirror"`
	HasRotate90          bool           `json:"hasRotate90"`
	LightTypes           []string       `json:"lightTypes,omitempty"`
	AudioMicCount        int            `json:"audioMicCount"`
	AudioLineInCount     int            `json:"audioLineInCount"`
	QuotaSupported       bool           `json:"quotaSupported"`
	PacketLengthMin      int            `json:"packetLengthMin,omitempty"`
	PacketLengthMax      int            `json:"packetLengthMax,omitempty"`
	EncodeCaps           map[string]any `json:"encodeCaps,omitempty"`
	VideoInputCaps       map[string]any `json:"videoInputCaps,omitempty"`
	AudioInputCaps       map[string]any `json:"audioInputCaps,omitempty"`
	StorageCaps          map[string]any `json:"storageCaps,omitempty"`
	RecordCaps           map[string]any `json:"recordCaps,omitempty"`
	AvailableRPCs        []string       `json:"availableRPCs,omitempty"`
}

func anyInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n)
		}
		return math.MaxInt64
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0
		}
		return int64(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
		if f, err := n.Float64(); err == nil {
			return int64(f)
		}
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0
		}
		if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
			if i, err := strconv.ParseInt(s[2:], 16, 64); err == nil {
				return i
			}
		}
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

func (c *Client) getRawConfigTable(name string) (any, error) {
	resp, err := c.Call("configManager.getConfig", map[string]any{"name": name})
	if err != nil {
		return nil, err
	}
	if !resp.ok() {
		return nil, fmt.Errorf("getConfig %s failed: %s", name, respErr(resp))
	}
	var p struct {
		Table any `json:"table"`
	}
	if err := json.Unmarshal(resp.Params, &p); err != nil {
		return nil, fmt.Errorf("getConfig %s: decode table: %w", name, err)
	}
	return p.Table, nil
}

func (c *Client) setRawConfigTable(name string, table any) error {
	resp, err := c.Call("configManager.setConfig", map[string]any{"name": name, "table": table})
	if err != nil {
		return err
	}
	if !resp.ok() {
		return fmt.Errorf("setConfig %s failed: %s", name, respErr(resp))
	}
	return nil
}

func parseTimeSection(v any) [][]string {
	days, ok := v.([]any)
	if !ok || len(days) == 0 {
		return nil
	}
	out := make([][]string, 0, len(days))
	for _, d := range days {
		switch row := d.(type) {
		case []any:
			slots := make([]string, 0, len(row))
			for _, s := range row {
				slots = append(slots, anyString(s))
			}
			out = append(out, slots)
		case string:
			out = append(out, []string{row})
		}
	}
	return out
}

func encodeTimeSection(ts [][]string) []any {
	out := make([]any, len(ts))
	for i, day := range ts {
		row := make([]any, len(day))
		for j, slot := range day {
			row[j] = slot
		}
		out[i] = row
	}
	return out
}

func findStorageGroupEntry(raw any) (map[string]any, bool) {
	switch t := raw.(type) {
	case []any:
		var first map[string]any
		for _, item := range t {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if first == nil {
				first = m
			}
			if strings.EqualFold(anyString(m["Name"]), StorageWorkModeReadWrite) {
				return m, true
			}
		}
		if first != nil {
			return first, true
		}
	case map[string]any:
		if len(t) > 0 {
			return t, true
		}
	}
	return nil, false
}

func parseQuotaTable(tableName string, raw any, ch int) (StorageQuotaDVRIP, bool) {
	var row map[string]any
	switch t := raw.(type) {
	case []any:
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				if _, hasCh := m["Channel"]; hasCh && anyInt(m["Channel"]) == ch {
					row = m
					break
				}
			}
		}
		if row == nil && ch >= 0 && ch < len(t) {
			row, _ = t[ch].(map[string]any)
		}
	case map[string]any:
		if arr, ok := t["Channels"].([]any); ok {
			return parseQuotaTable(tableName, arr, ch)
		}
		if len(t) > 0 {
			row = t
		}
	}
	if row == nil {
		return StorageQuotaDVRIP{}, false
	}
	return StorageQuotaDVRIP{
		Supported:  true,
		TableName:  tableName,
		Channel:    ch,
		Days:       anyInt(row["Days"]),
		Bitrate:    anyInt(row["Bitrate"]),
		StreamMode: anyInt(row["StreamMode"]),
		PicRatio:   anyInt(row["PicRatio"]),
		RecRatio:   anyInt(row["RecRatio"]),
	}, true
}

func parseStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s := anyString(item); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// GetRecordStateAll queries recordManager.getStateAll over DVRIP and returns
// per-channel live recording state and flags.
func (c *Client) GetRecordStateAll(ctx context.Context) ([]RecordWorkStateDVRIP, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	resp, err := c.Call("recordManager.getStateAll", nil)
	if err != nil {
		return nil, err
	}
	if !resp.ok() {
		return nil, fmt.Errorf("recordManager.getStateAll failed: %s", respErr(resp))
	}
	return parseRecordStateAllParams(resp.Params, resp.Result)
}

func parseRecordStateAllParams(paramsRaw, resultRaw json.RawMessage) ([]RecordWorkStateDVRIP, error) {
	var list []any
	extractList := func(raw json.RawMessage) bool {
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || string(raw) == "null" {
			return false
		}
		if raw[0] == '[' {
			return json.Unmarshal(raw, &list) == nil
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			return false
		}
		for _, k := range []string{"states", "state", "States", "State", "list", "table", "channels"} {
			if arr, ok := m[k].([]any); ok {
				list = arr
				return true
			}
		}
		for _, v := range m {
			if arr, ok := v.([]any); ok && len(arr) > 0 {
				if _, isObj := arr[0].(map[string]any); isObj {
					list = arr
					return true
				}
			}
		}
		return false
	}
	if !extractList(paramsRaw) && !extractList(resultRaw) {
		return nil, fmt.Errorf("recordManager.getStateAll: unexpected shape")
	}

	out := make([]RecordWorkStateDVRIP, 0, len(list))
	for idx, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ws := RecordWorkStateDVRIP{Channel: idx, Supported: true}
		if mainObj, ok := m["Main"].(map[string]any); ok {
			ws.Recording = parseRecordingBool(mainObj["State"])
			ws.Flags = parseStringSlice(mainObj["Flags"])
		} else if _, hasState := m["State"]; hasState {
			ws.Recording = parseRecordingBool(m["State"])
			ws.Flags = parseStringSlice(m["Flags"])
		}
		if exObj, ok := m["Extra1"].(map[string]any); ok {
			ws.Extra1State = parseRecordingBool(exObj["State"])
			ws.Extra1Flags = parseStringSlice(exObj["Flags"])
		}
		out = append(out, ws)
	}
	return out, nil
}

func parseRecordingBool(v any) bool {
	if s, ok := v.(string); ok {
		ls := strings.ToLower(strings.TrimSpace(s))
		return ls == "true" || ls == "1" || ls == "recording" || ls == "manual" || ls == "timing" || ls == "event"
	}
	return anyBool(v)
}

// GetRecordScheduleDVRIP reads a channel's complete DVRIP recording settings:
// Record[ch], RecordMode[ch], StorageGroup (OverWrite), MediaGlobal
// (PacketLength), optional StorageChannelQuota/StorageQuota, and live
// recordManager.getStateAll work state.
func (c *Client) GetRecordScheduleDVRIP(ctx context.Context, ch int) (RecordScheduleDVRIP, error) {
	if ctx != nil && ctx.Err() != nil {
		return RecordScheduleDVRIP{}, ctx.Err()
	}
	if ch < 0 {
		return RecordScheduleDVRIP{}, fmt.Errorf("dahua: invalid channel %d", ch)
	}
	recObj, err := c.getChannelTable("Record", ch)
	if err != nil {
		return RecordScheduleDVRIP{}, err
	}
	out := RecordScheduleDVRIP{
		Channel:       ch,
		Enable:        anyBool(recObj["Enable"]),
		PreRecord:     anyInt(recObj["PreRecord"]),
		MaxRecordTime: anyInt(recObj["MaxRecordTime"]),
		Redundancy:    anyBool(recObj["Redundancy"]),
		Stream:        anyInt(recObj["Stream"]),
		Format:        anyString(recObj["Format"]),
		HolidayEnable: anyBool(recObj["HolidayEnable"]),
		TimeSection:   parseTimeSection(recObj["TimeSection"]),
	}

	if ctx != nil && ctx.Err() != nil {
		return RecordScheduleDVRIP{}, ctx.Err()
	}
	if modeObj, mErr := c.getChannelTable("RecordMode", ch); mErr == nil {
		out.Mode = anyInt(modeObj["Mode"])
		out.ModeExtra1 = anyInt(modeObj["ModeExtra1"])
		out.ModeExtra2 = anyInt(modeObj["ModeExtra2"])
	}

	if sgRaw, sgErr := c.getRawConfigTable("StorageGroup"); sgErr == nil {
		if grp, ok := findStorageGroupEntry(sgRaw); ok {
			out.OverWrite = anyBool(grp["OverWrite"])
			out.FileHoldTime = anyInt(grp["FileHoldTime"])
		}
	}

	if mgTbl, mgErr := c.getObjectTable("MediaGlobal"); mgErr == nil {
		out.PacketLength = anyInt(mgTbl["PacketLength"])
		out.PacketSize = anyInt(mgTbl["PacketSize"])
		out.PacketType = anyInt(mgTbl["PacketType"])
	}

	for _, quotaTable := range []string{"StorageChannelQuota", "StorageQuota"} {
		if qRaw, qErr := c.getRawConfigTable(quotaTable); qErr == nil {
			if q, ok := parseQuotaTable(quotaTable, qRaw, ch); ok {
				out.Quota = q
				break
			}
		}
	}

	if states, sErr := c.GetRecordStateAll(ctx); sErr == nil && ch < len(states) {
		out.WorkState = states[ch]
	}

	return out, nil
}

// SetRecordScheduleDVRIP applies partial updates to Record[ch], RecordMode[ch],
// StorageGroup (OverWrite/FileHoldTime), MediaGlobal (PacketLength 1..60 min),
// and optional StorageChannelQuota/StorageQuota via GET-modify-SET, then reads
// back the live post-write state.
func (c *Client) SetRecordScheduleDVRIP(ctx context.Context, ch int, upd RecordScheduleDVRIPUpdate) (RecordScheduleDVRIP, error) {
	if ctx != nil && ctx.Err() != nil {
		return RecordScheduleDVRIP{}, ctx.Err()
	}
	if ch < 0 {
		return RecordScheduleDVRIP{}, fmt.Errorf("dahua: invalid channel %d", ch)
	}
	if upd.Mode != nil && (*upd.Mode < RecordModeAuto || *upd.Mode > RecordModeOff) {
		return RecordScheduleDVRIP{}, fmt.Errorf("dahua: invalid record mode %d (want 0..2)", *upd.Mode)
	}
	if upd.PacketLength != nil && (*upd.PacketLength < 1 || *upd.PacketLength > 60) {
		return RecordScheduleDVRIP{}, fmt.Errorf("dahua: invalid packetLength %d (want 1..60 min)", *upd.PacketLength)
	}
	if upd.PreRecord != nil && *upd.PreRecord < 0 {
		return RecordScheduleDVRIP{}, fmt.Errorf("dahua: invalid preRecord %d", *upd.PreRecord)
	}
	if upd.Stream != nil && (*upd.Stream < 0 || *upd.Stream > 2) {
		return RecordScheduleDVRIP{}, fmt.Errorf("dahua: invalid record stream %d (want 0..2)", *upd.Stream)
	}

	// 1. Record[ch]
	if upd.Enable != nil || upd.PreRecord != nil || upd.MaxRecordTime != nil ||
		upd.Redundancy != nil || upd.Stream != nil || upd.HolidayEnable != nil || upd.TimeSection != nil {
		recObj, err := c.getChannelTable("Record", ch)
		if err != nil {
			return RecordScheduleDVRIP{}, err
		}
		if upd.Enable != nil {
			recObj["Enable"] = *upd.Enable
		}
		if upd.PreRecord != nil {
			recObj["PreRecord"] = *upd.PreRecord
		}
		if upd.MaxRecordTime != nil {
			recObj["MaxRecordTime"] = *upd.MaxRecordTime
		}
		if upd.Redundancy != nil {
			recObj["Redundancy"] = *upd.Redundancy
		}
		if upd.Stream != nil {
			recObj["Stream"] = *upd.Stream
		}
		if upd.HolidayEnable != nil {
			recObj["HolidayEnable"] = *upd.HolidayEnable
		}
		if upd.TimeSection != nil {
			recObj["TimeSection"] = encodeTimeSection(upd.TimeSection)
		}
		if err := c.setChannelTable("Record", ch, recObj); err != nil {
			return RecordScheduleDVRIP{}, err
		}
	}

	// 2. RecordMode[ch]
	if upd.Mode != nil || upd.ModeExtra1 != nil {
		modeObj, err := c.getChannelTable("RecordMode", ch)
		if err != nil {
			return RecordScheduleDVRIP{}, err
		}
		if upd.Mode != nil {
			modeObj["Mode"] = *upd.Mode
		}
		if upd.ModeExtra1 != nil {
			modeObj["ModeExtra1"] = *upd.ModeExtra1
		}
		if err := c.setChannelTable("RecordMode", ch, modeObj); err != nil {
			return RecordScheduleDVRIP{}, err
		}
	}

	// 3. StorageGroup (OverWrite / FileHoldTime)
	if upd.OverWrite != nil || upd.FileHoldTime != nil {
		sgRaw, err := c.getRawConfigTable("StorageGroup")
		if err != nil {
			return RecordScheduleDVRIP{}, err
		}
		grp, ok := findStorageGroupEntry(sgRaw)
		if !ok {
			return RecordScheduleDVRIP{}, fmt.Errorf("dahua: StorageGroup table has no writable group")
		}
		if upd.OverWrite != nil {
			grp["OverWrite"] = *upd.OverWrite
		}
		if upd.FileHoldTime != nil {
			grp["FileHoldTime"] = *upd.FileHoldTime
		}
		if err := c.setRawConfigTable("StorageGroup", sgRaw); err != nil {
			return RecordScheduleDVRIP{}, err
		}
	}

	// 4. MediaGlobal (PacketLength 1..60 min)
	if upd.PacketLength != nil {
		mgTbl, err := c.getObjectTable("MediaGlobal")
		if err != nil {
			return RecordScheduleDVRIP{}, err
		}
		mgTbl["PacketLength"] = *upd.PacketLength
		if err := c.setObjectTable("MediaGlobal", mgTbl); err != nil {
			return RecordScheduleDVRIP{}, err
		}
	}

	// 5. Optional StorageChannelQuota / StorageQuota
	if upd.QuotaDays != nil || upd.QuotaBitrate != nil || upd.QuotaStream != nil {
		if err := c.updateStorageQuotaDVRIP(ch, upd); err != nil {
			return RecordScheduleDVRIP{}, err
		}
	}

	return c.GetRecordScheduleDVRIP(ctx, ch)
}

func (c *Client) updateStorageQuotaDVRIP(ch int, upd RecordScheduleDVRIPUpdate) error {
	var lastErr error
	for _, tableName := range []string{"StorageChannelQuota", "StorageQuota"} {
		raw, err := c.getRawConfigTable(tableName)
		if err != nil {
			lastErr = err
			continue
		}
		var target map[string]any
		switch t := raw.(type) {
		case []any:
			for _, item := range t {
				if m, ok := item.(map[string]any); ok {
					if _, hasCh := m["Channel"]; hasCh && anyInt(m["Channel"]) == ch {
						target = m
						break
					}
				}
			}
			if target == nil && ch >= 0 && ch < len(t) {
				target, _ = t[ch].(map[string]any)
			}
		case map[string]any:
			if arr, ok := t["Channels"].([]any); ok {
				for _, item := range arr {
					if m, ok := item.(map[string]any); ok && anyInt(m["Channel"]) == ch {
						target = m
						break
					}
				}
				if target == nil && ch >= 0 && ch < len(arr) {
					target, _ = arr[ch].(map[string]any)
				}
			} else {
				target = t
			}
		}
		if target == nil {
			lastErr = fmt.Errorf("%s: channel %d not found", tableName, ch)
			continue
		}
		if upd.QuotaDays != nil {
			target["Days"] = *upd.QuotaDays
		}
		if upd.QuotaBitrate != nil {
			target["Bitrate"] = *upd.QuotaBitrate
		}
		if upd.QuotaStream != nil {
			target["StreamMode"] = *upd.QuotaStream
		}
		return c.setRawConfigTable(tableName, raw)
	}
	if lastErr != nil {
		return fmt.Errorf("dahua: update storage quota: %w", lastErr)
	}
	return fmt.Errorf("dahua: storage quota unsupported")
}

func normalizeStorageWorkMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "readwrite", "rw":
		return StorageWorkModeReadWrite, nil
	case "readonly", "ro":
		return StorageWorkModeReadOnly, nil
	case "redundant", "redundancy":
		return StorageWorkModeRedundant, nil
	default:
		return "", fmt.Errorf("dahua: invalid storage workMode %q (want ReadWrite, ReadOnly, or Redundant)", mode)
	}
}

func (c *Client) withDevStorageInstance(name string, fn func(objID int64) error) error {
	resp, err := c.Call("devStorage.factory.instance", map[string]any{"name": name})
	if err != nil {
		return err
	}
	if !resp.ok() {
		return fmt.Errorf("devStorage.factory.instance %s failed: %s", name, respErr(resp))
	}
	var objID int64
	if err := json.Unmarshal(resp.Result, &objID); err != nil || objID == 0 {
		return fmt.Errorf("dahua: no devStorage instance for %q (result=%s)", name, string(resp.Result))
	}
	defer func() {
		_, _ = c.CallObject("devStorage.destroy", objID, nil)
	}()
	return fn(objID)
}

// SetStorageWorkMode changes a physical disk's work mode ("ReadWrite",
// "ReadOnly", or "Redundant") via StorageDeviceManager.setWorkMode, falling
// back to devStorage.factory.instance -> devStorage.setDeviceFunc (always
// destroying the devStorage factory instance).
func (c *Client) SetStorageWorkMode(ctx context.Context, diskName, workMode string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	diskName = strings.TrimSpace(diskName)
	if diskName == "" {
		return fmt.Errorf("dahua: SetStorageWorkMode requires a disk name")
	}
	canonical, err := normalizeStorageWorkMode(workMode)
	if err != nil {
		return err
	}

	// Primary path on Dahua NVRs: StorageDeviceManager.setWorkMode.
	resp, err := c.Call("StorageDeviceManager.setWorkMode", map[string]any{
		"name":     diskName,
		"workMode": canonical,
	})
	if err == nil && resp.ok() {
		return nil
	}
	primaryErr := err
	if primaryErr == nil {
		primaryErr = fmt.Errorf("StorageDeviceManager.setWorkMode failed: %s", respErr(resp))
	}

	// Fallback path: devStorage.factory.instance -> devStorage.setDeviceFunc (+ destroy).
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	fbErr := c.withDevStorageInstance(diskName, func(objID int64) error {
		r1, err := c.CallObject("devStorage.setDeviceFunc", objID, map[string]any{
			"name": diskName,
			"type": canonical,
		})
		if err == nil && r1.ok() {
			return nil
		}
		r2, err2 := c.CallObject("devStorage.setDeviceFunc", objID, map[string]any{
			"name": diskName,
			"func": canonical,
		})
		if err2 == nil && r2.ok() {
			return nil
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("devStorage.setDeviceFunc failed: %s", respErr(r1))
	})
	if fbErr == nil {
		return nil
	}
	return fmt.Errorf("dahua: SetStorageWorkMode(%s, %s): %v; fallback: %w", diskName, canonical, primaryErr, fbErr)
}

// --- HDD Health & S.M.A.R.T. Telemetry ---

type rawStorageAllEntry struct {
	Name         string
	State        string
	Model        string
	Firmware     string
	SerialNo     string
	Bus          string
	WorkGroup    string
	TotalBytes   int64
	UsedBytes    int64
	IsError      bool
	IsNeedFormat bool
	CIDInfo      *SDCIDInfo
}

// GetHDDHealth queries StorageDeviceManager.getDeviceInfos (HDD Model, FW,
// Capacity, Bus, WorkGroup) + per-disk devStorage.getSmartValue S.M.A.R.T.
// attributes (always destroying each devStorage factory instance), with
// graceful fallback to storage.getDeviceAllInfo (incl. CIDInfo) and
// devStorage.getDeviceInfo on SD-only IPCs.
func (c *Client) GetHDDHealth(ctx context.Context) ([]HDDHealthInfo, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	mgrDevices, mgrErr := c.getStorageDeviceManagerInfos()
	allDevices, allErr := c.getStorageAllEntries()

	if mgrErr != nil && allErr != nil {
		return nil, fmt.Errorf("dahua: GetHDDHealth: StorageDeviceManager: %v; storage.getDeviceAllInfo: %w", mgrErr, allErr)
	}

	merged, order, errFlags, fmtFlags := mergeStorageMetadata(mgrDevices, allDevices)
	if len(order) == 0 {
		return []HDDHealthInfo{}, nil
	}

	out := make([]HDDHealthInfo, 0, len(order))
	for _, devName := range order {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		info := merged[devName]
		isSATA := strings.HasPrefix(strings.ToLower(info.Name), "/dev/sd") || strings.EqualFold(info.Bus, "SATA")

		if isSATA {
			if attrs, sErr := c.fetchDevStorageSmart(info.Name); sErr == nil && len(attrs) > 0 {
				applySMARTAttributes(info, attrs)
			}
		} else {
			// SD/MMC/eMMC fallback: enrich via devStorage.getDeviceInfo.
			if devMeta, dErr := c.fetchDevStorageDeviceInfo(info.Name); dErr == nil && len(devMeta) > 0 {
				applyDevStorageDeviceInfo(info, devMeta)
			}
		}

		// Compute UsedBytes/RemainBytes symmetry if one is missing.
		if info.CapacityBytes > 0 {
			if info.RemainBytes > 0 && info.UsedBytes == 0 && info.RemainBytes <= info.CapacityBytes {
				info.UsedBytes = info.CapacityBytes - info.RemainBytes
			} else if info.UsedBytes > 0 && info.RemainBytes == 0 && info.UsedBytes <= info.CapacityBytes {
				info.RemainBytes = info.CapacityBytes - info.UsedBytes
			}
		}

		classifyHDDHealth(info, errFlags[devName], fmtFlags[devName])
		out = append(out, *info)
	}
	return out, nil
}

func (c *Client) getStorageDeviceManagerInfos() ([]rawStorageAllEntry, error) {
	resp, err := c.Call("StorageDeviceManager.getDeviceInfos", nil)
	if err != nil {
		return nil, err
	}
	if !resp.ok() {
		return nil, fmt.Errorf("StorageDeviceManager.getDeviceInfos failed: %s", respErr(resp))
	}
	return parseStorageDeviceManagerInfos(resp.Params)
}

func parseStorageDeviceManagerInfos(raw json.RawMessage) ([]rawStorageAllEntry, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, fmt.Errorf("empty StorageDeviceManager.getDeviceInfos params")
	}

	var items []map[string]any
	var itemNames []string

	if raw[0] == '[' {
		var arr []any
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, err
		}
		for _, v := range arr {
			if m, ok := v.(map[string]any); ok {
				items = append(items, m)
				itemNames = append(itemNames, "")
			}
		}
	} else {
		var root map[string]any
		if err := json.Unmarshal(raw, &root); err != nil {
			return nil, err
		}
		foundSlice := false
		for _, key := range []string{"device", "Device", "infos", "info", "list", "devices", "deviceInfos", "Infos", "Info"} {
			if arr, ok := root[key].([]any); ok {
				foundSlice = true
				for _, v := range arr {
					if m, ok := v.(map[string]any); ok {
						items = append(items, m)
						itemNames = append(itemNames, "")
					}
				}
				break
			}
			if obj, ok := root[key].(map[string]any); ok {
				foundSlice = true
				items = append(items, obj)
				itemNames = append(itemNames, "")
				break
			}
		}
		if !foundSlice {
			// Map keyed by device path (e.g. {"/dev/sda": {...}}).
			keys := make([]string, 0, len(root))
			for k := range root {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if m, ok := root[k].(map[string]any); ok {
					items = append(items, m)
					itemNames = append(itemNames, k)
				}
			}
		}
	}

	out := make([]rawStorageAllEntry, 0, len(items))
	for i, m := range items {
		name := firstNonEmptyString(m, "Name", "DeviceName", "DevName", "Path")
		if name == "" && itemNames[i] != "" {
			name = itemNames[i]
		}
		model := firstNonEmptyString(m, "Module", "Model", "ProductName")
		fw := firstNonEmptyString(m, "Firmware", "FWVersion", "FirmwareVersion")
		sn := firstNonEmptyString(m, "SerialNo", "SN", "SerialNumber")
		bus := firstNonEmptyString(m, "BUS", "Bus", "BusType")
		wg := firstNonEmptyString(m, "Parent", "WorkGroup", "WorkMode", "Type")
		state := firstNonEmptyString(m, "State", "Status", "HealthState")
		capBytes := firstPositiveInt64(m, "Capacity", "TotalBytes", "Total")

		out = append(out, rawStorageAllEntry{
			Name:       name,
			State:      state,
			Model:      model,
			Firmware:   fw,
			SerialNo:   sn,
			Bus:        bus,
			WorkGroup:  wg,
			TotalBytes: capBytes,
		})
	}
	return out, nil
}

func (c *Client) getStorageAllEntries() ([]rawStorageAllEntry, error) {
	resp, err := c.Call("storage.getDeviceAllInfo", nil)
	if err != nil {
		return nil, err
	}
	var root struct {
		Info []map[string]any `json:"info"`
	}
	if !resp.ok() {
		// Mirror Imou empty-slot quirk (storage.go:60).
		if resp.errMessage() == "" && len(bytes.TrimSpace(resp.Params)) > 0 {
			if err := json.Unmarshal(resp.Params, &root); err == nil && root.Info != nil && len(root.Info) == 0 {
				return []rawStorageAllEntry{}, nil
			}
		}
		return nil, fmt.Errorf("storage.getDeviceAllInfo failed: %s", respErr(resp))
	}
	if err := json.Unmarshal(resp.Params, &root); err != nil {
		return nil, fmt.Errorf("storage.getDeviceAllInfo: decode: %w", err)
	}
	out := make([]rawStorageAllEntry, 0, len(root.Info))
	for _, m := range root.Info {
		entry := rawStorageAllEntry{
			Name:      firstNonEmptyString(m, "Name", "DeviceName"),
			State:     firstNonEmptyString(m, "State", "Status"),
			Model:     firstNonEmptyString(m, "Module", "Model"),
			Firmware:  firstNonEmptyString(m, "Firmware"),
			SerialNo:  firstNonEmptyString(m, "SerialNo", "SN"),
			Bus:       firstNonEmptyString(m, "BUS", "Bus"),
			WorkGroup: firstNonEmptyString(m, "Parent", "WorkGroup"),
		}
		if cidRaw, ok := m["CIDInfo"].(map[string]any); ok && len(cidRaw) > 0 {
			entry.CIDInfo = &SDCIDInfo{
				ProductName:  firstNonEmptyString(cidRaw, "ProductName", "Name"),
				ProductDate:  firstNonEmptyString(cidRaw, "ProductDate", "Date"),
				Manufacturer: firstNonEmptyString(cidRaw, "Manufacturer", "MID"),
				Serial:       firstNonEmptyString(cidRaw, "Serial", "PSN", "SerialNo"),
			}
			if entry.Model == "" && entry.CIDInfo.ProductName != "" {
				entry.Model = entry.CIDInfo.ProductName
			}
		}
		if details, ok := m["Detail"].([]any); ok {
			for _, d := range details {
				dm, ok := d.(map[string]any)
				if !ok {
					continue
				}
				entry.TotalBytes += anyInt64(dm["TotalBytes"])
				entry.UsedBytes += anyInt64(dm["UsedBytes"])
				if entry.WorkGroup == "" {
					entry.WorkGroup = anyString(dm["Type"])
				}
				if anyBool(dm["IsError"]) {
					entry.IsError = true
				}
				if anyBool(dm["IsNeedFormat"]) {
					entry.IsNeedFormat = true
				}
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

func mergeStorageMetadata(mgrList, allList []rawStorageAllEntry) (map[string]*HDDHealthInfo, []string, map[string]bool, map[string]bool) {
	byName := map[string]*HDDHealthInfo{}
	var order []string
	errFlags := map[string]bool{}
	fmtFlags := map[string]bool{}

	ensure := func(name string) *HDDHealthInfo {
		if info, ok := byName[name]; ok {
			return info
		}
		info := &HDDHealthInfo{Name: name}
		byName[name] = info
		order = append(order, name)
		return info
	}

	// First assign names to any unnamed StorageDeviceManager entries by
	// correlating with storage.getDeviceAllInfo (e.g. /dev/sda, /dev/sdb).
	for i := range mgrList {
		if mgrList[i].Name == "" {
			if i < len(allList) && allList[i].Name != "" {
				mgrList[i].Name = allList[i].Name
			} else {
				mgrList[i].Name = fmt.Sprintf("/dev/sd%c", 'a'+i)
			}
		}
	}

	for _, e := range mgrList {
		info := ensure(e.Name)
		if e.Model != "" {
			info.Model = e.Model
		}
		if e.Firmware != "" {
			info.Firmware = e.Firmware
		}
		if e.SerialNo != "" {
			info.SerialNo = e.SerialNo
		}
		if e.Bus != "" {
			info.Bus = e.Bus
		}
		if e.WorkGroup != "" {
			info.WorkGroup = e.WorkGroup
		}
		if e.State != "" {
			info.State = e.State
		}
		if e.TotalBytes > 0 {
			info.CapacityBytes = e.TotalBytes
		}
	}

	for _, e := range allList {
		if e.Name == "" {
			continue
		}
		info := ensure(e.Name)
		if info.State == "" && e.State != "" {
			info.State = e.State
		}
		if info.Model == "" && e.Model != "" {
			info.Model = e.Model
		}
		if info.Firmware == "" && e.Firmware != "" {
			info.Firmware = e.Firmware
		}
		if info.SerialNo == "" && e.SerialNo != "" {
			info.SerialNo = e.SerialNo
		}
		if info.Bus == "" && e.Bus != "" {
			info.Bus = e.Bus
		}
		if info.WorkGroup == "" && e.WorkGroup != "" {
			info.WorkGroup = e.WorkGroup
		}
		if info.CapacityBytes == 0 && e.TotalBytes > 0 {
			info.CapacityBytes = e.TotalBytes
		}
		if e.UsedBytes > 0 {
			info.UsedBytes = e.UsedBytes
		}
		if e.CIDInfo != nil {
			info.CIDInfo = e.CIDInfo
		}
		if e.IsError {
			errFlags[e.Name] = true
		}
		if e.IsNeedFormat {
			fmtFlags[e.Name] = true
		}
	}

	return byName, order, errFlags, fmtFlags
}

func (c *Client) fetchDevStorageSmart(devName string) ([]SMARTAttribute, error) {
	var attrs []SMARTAttribute
	err := c.withDevStorageInstance(devName, func(objID int64) error {
		resp, err := c.CallObject("devStorage.getSmartValue", objID, map[string]any{"name": devName})
		if err != nil {
			return err
		}
		if !resp.ok() {
			return fmt.Errorf("devStorage.getSmartValue %s failed: %s", devName, respErr(resp))
		}
		parsed, pErr := parseSmartValueParams(resp.Params)
		if pErr != nil {
			return pErr
		}
		attrs = parsed
		return nil
	})
	return attrs, err
}

func parseSmartValueParams(raw json.RawMessage) ([]SMARTAttribute, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, fmt.Errorf("empty getSmartValue params")
	}

	var attrObjs []map[string]any
	var extract func(v any)
	extract = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, item := range x {
				if m, ok := item.(map[string]any); ok {
					if hasAnyKey(m, "ID", "Id", "id", "AttrID", "AttributeID") {
						attrObjs = append(attrObjs, m)
					}
				}
			}
		case map[string]any:
			for _, k := range []string{"values", "Values", "list", "List", "smartInfo", "smartInfos", "smart", "attrs", "attributes", "items", "info"} {
				if sub, ok := x[k]; ok {
					extract(sub)
					if len(attrObjs) > 0 {
						return
					}
				}
			}
			// Keyed map by attribute ID string, e.g. {"194": {"Raw": 43}}
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				id, err := strconv.Atoi(k)
				if err != nil || id <= 0 {
					continue
				}
				if m, ok := x[k].(map[string]any); ok {
					cp := make(map[string]any, len(m)+1)
					for mk, mv := range m {
						cp[mk] = mv
					}
					cp["ID"] = id
					attrObjs = append(attrObjs, cp)
				}
			}
		}
	}

	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, err
	}
	extract(decoded)
	if len(attrObjs) == 0 {
		return nil, fmt.Errorf("no SMART attributes in response")
	}

	out := make([]SMARTAttribute, 0, len(attrObjs))
	for _, m := range attrObjs {
		id := firstPositiveInt(m, "ID", "Id", "id", "AttrID", "AttributeID")
		if id <= 0 {
			continue
		}
		rawVal := parseSmartRawValue(firstPresent(m, "Raw", "RawValue", "raw", "rawValue", "RawData"))
		attr := SMARTAttribute{
			ID:        id,
			Name:      firstNonEmptyString(m, "Name", "AttrName", "name"),
			Value:     firstNonZeroInt(m, "Value", "Current", "CurValue", "value"),
			Worst:     firstNonZeroInt(m, "Worst", "worst"),
			Threshold: firstNonZeroInt(m, "Threshold", "Thresh", "threshold"),
			Raw:       rawVal,
			Status:    firstNonEmptyString(m, "Status", "State", "status"),
		}
		out = append(out, attr)
	}
	return out, nil
}

func parseSmartRawValue(v any) int64 {
	if arr, ok := v.([]any); ok {
		// Little-endian byte slice (up to 6 ATA SMART raw bytes).
		var acc int64
		for i := 0; i < len(arr) && i < 6; i++ {
			b := anyInt64(arr[i]) & 0xFF
			acc |= b << (8 * i)
		}
		return acc
	}
	return anyInt64(v)
}

func decodeSmartTemperatureC(raw int64) int {
	if raw < 0 {
		return 0
	}
	if raw <= 200 {
		return int(raw)
	}
	// Many SATA drives pack min/max temperature in upper bytes of the 48-bit raw
	// word, with the current Celsius reading in the lowest byte.
	low := int(raw & 0xFF)
	if low > 0 && low < 150 {
		return low
	}
	return int(raw)
}

func applySMARTAttributes(info *HDDHealthInfo, attrs []SMARTAttribute) {
	info.SmartSupported = true
	info.Attributes = attrs
	hasTemp194 := false
	for _, a := range attrs {
		switch a.ID {
		case 1: // Raw_Read_Error_Rate
			info.ReadErrorRate = a.Raw
		case 5: // Reallocated_Sector_Ct
			info.ReallocatedSectors = a.Raw
		case 9: // Power_On_Hours
			info.PowerOnHours = a.Raw
		case 190: // Airflow_Temperature_Cel (fallback if ID 194 missing)
			if !hasTemp194 {
				info.TemperatureC = decodeSmartTemperatureC(a.Raw)
			}
		case 194: // Temperature_Celsius
			info.TemperatureC = decodeSmartTemperatureC(a.Raw)
			hasTemp194 = true
		case 197: // Current_Pending_Sector
			info.PendingSectors = a.Raw
		case 198: // Offline_Uncorrectable
			info.UncorrectableSectors = a.Raw
		case 199: // UDMA_CRC_Error_Count
			info.CRCErrors = a.Raw
		}
	}
}

func (c *Client) fetchDevStorageDeviceInfo(devName string) (map[string]any, error) {
	var out map[string]any
	err := c.withDevStorageInstance(devName, func(objID int64) error {
		resp, err := c.CallObject("devStorage.getDeviceInfo", objID, map[string]any{"name": devName})
		if err != nil {
			return err
		}
		if !resp.ok() {
			return fmt.Errorf("devStorage.getDeviceInfo %s failed: %s", devName, respErr(resp))
		}
		var m map[string]any
		if err := json.Unmarshal(resp.Params, &m); err != nil {
			return err
		}
		if sub, ok := m["device"].(map[string]any); ok {
			out = sub
		} else if sub, ok := m["Device"].(map[string]any); ok {
			out = sub
		} else if sub, ok := m["info"].(map[string]any); ok {
			out = sub
		} else if sub, ok := m["deviceInfo"].(map[string]any); ok {
			out = sub
		} else {
			out = m
		}
		return nil
	})
	return out, err
}

func applyDevStorageDeviceInfo(info *HDDHealthInfo, meta map[string]any) {
	if fs := firstNonEmptyString(meta, "FileSystem", "FS", "fileSystem"); fs != "" {
		info.FileSystem = fs
	}
	if bus := firstNonEmptyString(meta, "BUS", "Bus", "BusType"); bus != "" && info.Bus == "" {
		info.Bus = bus
	}
	if model := firstNonEmptyString(meta, "Module", "Model", "ProductName"); model != "" && info.Model == "" {
		info.Model = model
	}
	if fw := firstNonEmptyString(meta, "Firmware", "FWVersion", "FirmwareVersion"); fw != "" && info.Firmware == "" {
		info.Firmware = fw
	}
	if sn := firstNonEmptyString(meta, "SerialNo", "SN", "SerialNumber"); sn != "" && info.SerialNo == "" {
		info.SerialNo = sn
	}
	if total := firstPositiveInt64(meta, "Total", "TotalBytes", "Capacity"); total > 0 && info.CapacityBytes == 0 {
		info.CapacityBytes = total
	}
	if remain := firstPositiveInt64(meta, "Remain", "RemainBytes", "FreeBytes"); remain > 0 {
		info.RemainBytes = remain
	}
}

func classifyHDDHealth(info *HDDHealthInfo, hasPartitionErr, isNeedFormat bool) {
	status := HDDHealthHealthy
	var warnings []string
	elevate := func(level, reason string) {
		warnings = append(warnings, reason)
		if level == HDDHealthCritical {
			status = HDDHealthCritical
		} else if level == HDDHealthWarning && status == HDDHealthHealthy {
			status = HDDHealthWarning
		}
	}

	ls := strings.ToLower(strings.TrimSpace(info.State))
	if hasPartitionErr || strings.Contains(ls, "error") || strings.Contains(ls, "fail") ||
		strings.Contains(ls, "broken") || strings.Contains(ls, "offline") || strings.Contains(ls, "damage") {
		elevate(HDDHealthCritical, "disk_error_state")
	}
	if isNeedFormat {
		elevate(HDDHealthWarning, "disk_needs_format")
	}

	if info.TemperatureC >= 60 {
		elevate(HDDHealthCritical, fmt.Sprintf("critical_temperature:%dC", info.TemperatureC))
	} else if info.TemperatureC >= 55 {
		elevate(HDDHealthWarning, fmt.Sprintf("high_temperature:%dC", info.TemperatureC))
	}

	if info.UncorrectableSectors > 0 {
		elevate(HDDHealthCritical, fmt.Sprintf("uncorrectable_sectors:%d", info.UncorrectableSectors))
	}

	if info.ReallocatedSectors >= 100 {
		elevate(HDDHealthCritical, fmt.Sprintf("reallocated_sectors:%d", info.ReallocatedSectors))
	} else if info.ReallocatedSectors > 0 {
		elevate(HDDHealthWarning, fmt.Sprintf("reallocated_sectors:%d", info.ReallocatedSectors))
	}

	if info.PendingSectors >= 10 {
		elevate(HDDHealthCritical, fmt.Sprintf("pending_sectors:%d", info.PendingSectors))
	} else if info.PendingSectors > 0 {
		elevate(HDDHealthWarning, fmt.Sprintf("pending_sectors:%d", info.PendingSectors))
	}

	for _, a := range info.Attributes {
		if a.Threshold > 0 && a.Value > 0 && a.Value <= a.Threshold {
			elevate(HDDHealthCritical, fmt.Sprintf("smart_threshold_breach:id%d", a.ID))
		}
	}

	info.HealthStatus = status
	info.Warnings = warnings
}

// --- Aggregated DVRIP Device Capabilities ---

// GetDeviceCapabilitiesDVRIP aggregates pure-DVRIP capabilities for channel ch
// across encode.getCaps, encode.getSmartCaps, devVideoInput.getCapsEx/getCaps,
// devAudioEncode.getTypes, devAudioInput.getCaps, storage.getCaps, and
// recordManager.getCaps, gracefully skipping unavailable or permission-gated RPCs.
func (c *Client) GetDeviceCapabilitiesDVRIP(ctx context.Context, ch int) (DahuaCapabilities, error) {
	if ctx != nil && ctx.Err() != nil {
		return DahuaCapabilities{}, ctx.Err()
	}
	if ch < 0 {
		ch = 0
	}
	caps := DahuaCapabilities{Channel: ch}
	var transportErrs int
	var lastTransportErr error
	const totalProbes = 7

	recordTransport := func(err error) {
		if err != nil {
			transportErrs++
			lastTransportErr = err
		}
	}

	// 1. encode.getCaps
	if resp, err := c.Call("encode.getCaps", map[string]any{"channel": ch}); err != nil {
		recordTransport(err)
	} else if resp.ok() {
		if m, decErr := decodeCapsMap(resp.Params); decErr == nil {
			caps.EncodeCaps = m
			caps.Resolutions = extractEncodeResolutions(m)
			caps.VideoCodecs = extractEncodeVideoCodecs(m)
			caps.AvailableRPCs = append(caps.AvailableRPCs, "encode.getCaps")
		}
	}

	if ctx != nil && ctx.Err() != nil {
		return DahuaCapabilities{}, ctx.Err()
	}

	// 2. encode.getSmartCaps
	if resp, err := c.Call("encode.getSmartCaps", map[string]any{"channel": ch}); err != nil {
		recordTransport(err)
	} else if resp.ok() {
		smartInts := extractIntSliceFromRPC(resp.Params, resp.Result)
		if len(smartInts) > 0 {
			caps.SmartCaps = smartInts
			for _, v := range smartInts {
				if v > 0 {
					caps.SmartEncodeSupported = true
					break
				}
			}
			caps.AvailableRPCs = append(caps.AvailableRPCs, "encode.getSmartCaps")
		}
	}

	if ctx != nil && ctx.Err() != nil {
		return DahuaCapabilities{}, ctx.Err()
	}

	// 3. devVideoInput.getCapsEx -> devVideoInput.getCaps
	if viCaps, err := c.GetVideoInputCaps(ch); err == nil && len(viCaps) > 0 {
		caps.VideoInputCaps = viCaps
		applyVideoInputCapFlags(&caps, viCaps)
		caps.AvailableRPCs = append(caps.AvailableRPCs, "devVideoInput.getCaps")
	}

	if ctx != nil && ctx.Err() != nil {
		return DahuaCapabilities{}, ctx.Err()
	}

	// 4. devAudioEncode.getTypes
	if types, tErr := c.fetchAudioEncodeTypes(ch); tErr != nil {
		recordTransport(tErr)
	} else if len(types) > 0 {
		caps.AudioCodecs = types
		caps.AvailableRPCs = append(caps.AvailableRPCs, "devAudioEncode.getTypes")
	}

	if ctx != nil && ctx.Err() != nil {
		return DahuaCapabilities{}, ctx.Err()
	}

	// 5. devAudioInput.getCaps
	if resp, err := c.Call("devAudioInput.getCaps", map[string]any{"channel": ch}); err != nil {
		recordTransport(err)
	} else if resp.ok() {
		if m, decErr := decodeCapsMap(resp.Params); decErr == nil {
			caps.AudioInputCaps = m
			caps.AudioMicCount = firstNonZeroInt(m, "Mic", "MicIn", "mic")
			caps.AudioLineInCount = firstNonZeroInt(m, "LineIn", "lineIn")
			caps.AvailableRPCs = append(caps.AvailableRPCs, "devAudioInput.getCaps")
		}
	}

	if ctx != nil && ctx.Err() != nil {
		return DahuaCapabilities{}, ctx.Err()
	}

	// 6. storage.getCaps
	if resp, err := c.Call("storage.getCaps", nil); err != nil {
		recordTransport(err)
	} else if resp.ok() {
		if m, decErr := decodeCapsMap(resp.Params); decErr == nil {
			caps.StorageCaps = m
			caps.QuotaSupported = anyBoolDeep(m, "Quota", "SupportQuota", "StorageQuota", "ChannelQuota")
			caps.AvailableRPCs = append(caps.AvailableRPCs, "storage.getCaps")
		}
	}

	if ctx != nil && ctx.Err() != nil {
		return DahuaCapabilities{}, ctx.Err()
	}

	// 7. recordManager.getCaps
	if resp, err := c.Call("recordManager.getCaps", nil); err != nil {
		recordTransport(err)
	} else if resp.ok() {
		if m, decErr := decodeCapsMap(resp.Params); decErr == nil {
			caps.RecordCaps = m
			caps.PacketLengthMin, caps.PacketLengthMax = extractPacketLengthRange(m)
			caps.AvailableRPCs = append(caps.AvailableRPCs, "recordManager.getCaps")
		}
	}

	if len(caps.AvailableRPCs) == 0 && transportErrs >= totalProbes-1 && lastTransportErr != nil {
		return DahuaCapabilities{}, fmt.Errorf("dahua: GetDeviceCapabilitiesDVRIP: %w", lastTransportErr)
	}
	return caps, nil
}

func (c *Client) fetchAudioEncodeTypes(ch int) ([]string, error) {
	for _, params := range []any{map[string]any{"channel": ch}, nil} {
		resp, err := c.Call("devAudioEncode.getTypes", params)
		if err != nil {
			return nil, err
		}
		if !resp.ok() {
			continue
		}
		if types := extractStringSliceFromRPC(resp.Params, resp.Result); len(types) > 0 {
			return types, nil
		}
	}
	return nil, nil
}

func decodeCapsMap(raw json.RawMessage) (map[string]any, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, fmt.Errorf("empty params")
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	for _, k := range []string{"caps", "Caps"} {
		if sub, ok := m[k].(map[string]any); ok && len(sub) > 0 {
			return sub, nil
		}
	}
	if len(m) > 0 {
		return m, nil
	}
	return nil, fmt.Errorf("empty caps")
}

func extractIntSliceFromRPC(paramsRaw, resultRaw json.RawMessage) []int {
	var out []int
	tryParse := func(raw json.RawMessage) bool {
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || string(raw) == "null" {
			return false
		}
		if raw[0] == '[' {
			var arr []any
			if json.Unmarshal(raw, &arr) == nil {
				for _, item := range arr {
					out = append(out, anyInt(item))
				}
				return len(out) > 0
			}
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			for _, k := range []string{"caps", "Caps", "list", "support", "smartCaps", "SmartEncode"} {
				if arr, ok := m[k].([]any); ok {
					for _, item := range arr {
						out = append(out, anyInt(item))
					}
					if len(out) > 0 {
						return true
					}
				}
			}
			for _, v := range m {
				if arr, ok := v.([]any); ok && len(arr) > 0 {
					for _, item := range arr {
						out = append(out, anyInt(item))
					}
					return true
				}
			}
		}
		return false
	}
	if !tryParse(paramsRaw) {
		tryParse(resultRaw)
	}
	return out
}

func extractStringSliceFromRPC(paramsRaw, resultRaw json.RawMessage) []string {
	var out []string
	tryParse := func(raw json.RawMessage) bool {
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || string(raw) == "null" {
			return false
		}
		if raw[0] == '[' {
			var arr []any
			if json.Unmarshal(raw, &arr) == nil {
				out = parseStringSlice(arr)
				return len(out) > 0
			}
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			for _, k := range []string{"types", "Types", "list", "caps", "AudioTypes"} {
				if arr, ok := m[k].([]any); ok {
					out = parseStringSlice(arr)
					if len(out) > 0 {
						return true
					}
				}
			}
			for _, v := range m {
				if arr, ok := v.([]any); ok {
					if s := parseStringSlice(arr); len(s) > 0 {
						out = s
						return true
					}
				}
			}
		}
		return false
	}
	if !tryParse(paramsRaw) {
		tryParse(resultRaw)
	}
	return out
}

var namedDahuaResolutions = map[string]string{
	"4K":    "3840x2160",
	"8M":    "3840x2160",
	"6M":    "3072x2048",
	"5M":    "2592x1944",
	"4M":    "2560x1440",
	"3M":    "2048x1536",
	"1080P": "1920x1080",
	"1.3M":  "1280x960",
	"960P":  "1280x960",
	"720P":  "1280x720",
	"D1":    "704x576",
	"VGA":   "640x480",
	"CIF":   "352x288",
	"QCIF":  "176x144",
}

func normalizeResolutionToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if mapped, ok := namedDahuaResolutions[strings.ToUpper(s)]; ok {
		return mapped
	}
	norm := strings.ReplaceAll(strings.ToLower(s), "*", "x")
	parts := strings.Split(norm, "x")
	if len(parts) == 2 {
		w, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		h, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 == nil && err2 == nil && w >= 160 && h >= 120 && w <= 16384 && h <= 16384 {
			return fmt.Sprintf("%dx%d", w, h)
		}
	}
	return ""
}

func extractEncodeResolutions(v any) []string {
	seen := map[string]bool{}
	var out []string
	add := func(res string) {
		if res != "" && !seen[res] {
			seen[res] = true
			out = append(out, res)
		}
	}
	var walk func(node any, inResField bool)
	walk = func(node any, inResField bool) {
		switch x := node.(type) {
		case map[string]any:
			if w, h := anyInt(x["Width"]), anyInt(x["Height"]); w >= 160 && h >= 120 {
				add(fmt.Sprintf("%dx%d", w, h))
			}
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				lk := strings.ToLower(k)
				isRes := inResField || strings.Contains(lk, "resolution") || strings.Contains(lk, "imagesize")
				walk(x[k], isRes)
			}
		case []any:
			for _, item := range x {
				walk(item, inResField)
			}
		case string:
			if inResField {
				add(normalizeResolutionToken(x))
			}
		}
	}
	walk(v, false)
	return out
}

func extractEncodeVideoCodecs(v any) []string {
	known := map[string]bool{
		"H.265": true, "H.264": true, "H.264H": true, "H.264B": true, "H.264M": true,
		"MJPG": true, "MJPEG": true, "MPEG4": true, "SVAC": true,
	}
	seen := map[string]bool{}
	var out []string
	var walk func(node any, inCodecField bool)
	walk = func(node any, inCodecField bool) {
		switch x := node.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				lk := strings.ToLower(k)
				if lk == "audio" {
					continue
				}
				isCodec := inCodecField || strings.Contains(lk, "compression") || strings.Contains(lk, "codec")
				walk(x[k], isCodec)
			}
		case []any:
			for _, item := range x {
				walk(item, inCodecField)
			}
		case string:
			if inCodecField {
				s := strings.TrimSpace(x)
				if known[strings.ToUpper(s)] && !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
		}
	}
	walk(v, false)
	return out
}

func applyVideoInputCapFlags(caps *DahuaCapabilities, vi map[string]any) {
	caps.HasFlip = anyBool(vi["Flip"])
	caps.HasMirror = anyBool(vi["Mirror"])
	caps.HasRotate90 = anyBool(vi["Rotate90"])

	caps.HasWDR = anyBoolDeep(vi, "WDREnable", "WideDynamicRange", "WDR") ||
		containsTokenDeep(vi, "WideDynamicRange", "WDR")
	caps.HasHLC = anyBoolDeep(vi, "HLC", "GlareInhibition") ||
		containsTokenDeep(vi, "HLC", "GlareInhibition")
	caps.HasSmartIR = anyBoolDeep(vi, "SmartIR") ||
		containsTokenDeep(vi, "SmartIR", "InfraredLight")

	if lc, ok := vi["LightingControl"].(map[string]any); ok {
		for _, k := range []string{"LightTypeComplex", "LightType", "SupportList"} {
			if types := parseStringSlice(lc[k]); len(types) > 0 {
				caps.LightTypes = types
				break
			}
		}
	}
}

func extractPacketLengthRange(m map[string]any) (minVal, maxVal int) {
	var walk func(node any)
	walk = func(node any) {
		obj, ok := node.(map[string]any)
		if !ok {
			return
		}
		for k, v := range obj {
			lk := strings.ToLower(k)
			if strings.Contains(lk, "packlength") || strings.Contains(lk, "packetlength") {
				switch val := v.(type) {
				case []any:
					if len(val) >= 2 {
						a, b := anyInt(val[0]), anyInt(val[1])
						if a > 0 && b >= a {
							minVal, maxVal = a, b
							return
						}
					}
				case map[string]any:
					a := firstPositiveInt(val, "Min", "min", "MinValue")
					b := firstPositiveInt(val, "Max", "max", "MaxValue")
					if a > 0 && b >= a {
						minVal, maxVal = a, b
						return
					}
				}
			}
			if lk == "minpacketlength" || lk == "minpacklength" {
				if n := anyInt(v); n > 0 {
					minVal = n
				}
			}
			if lk == "maxpacketlength" || lk == "maxpacklength" {
				if n := anyInt(v); n > 0 {
					maxVal = n
				}
			}
			if sub, ok := v.(map[string]any); ok {
				walk(sub)
			}
		}
	}
	walk(m)
	return minVal, maxVal
}

func anyBoolDeep(v any, keys ...string) bool {
	keySet := make(map[string]bool, len(keys))
	for _, k := range keys {
		keySet[strings.ToLower(k)] = true
	}
	var walk func(node any) bool
	walk = func(node any) bool {
		switch x := node.(type) {
		case map[string]any:
			for k, val := range x {
				if keySet[strings.ToLower(k)] {
					if anyBool(val) {
						return true
					}
					if arr, ok := val.([]any); ok && len(arr) > 0 {
						return true
					}
				}
				if walk(val) {
					return true
				}
			}
		case []any:
			for _, item := range x {
				if walk(item) {
					return true
				}
			}
		}
		return false
	}
	return walk(v)
}

func containsTokenDeep(v any, tokens ...string) bool {
	tokSet := make(map[string]bool, len(tokens))
	for _, t := range tokens {
		tokSet[strings.ToLower(t)] = true
	}
	var walk func(node any) bool
	walk = func(node any) bool {
		switch x := node.(type) {
		case map[string]any:
			for _, val := range x {
				if walk(val) {
					return true
				}
			}
		case []any:
			for _, item := range x {
				if walk(item) {
					return true
				}
			}
		case string:
			if tokSet[strings.ToLower(strings.TrimSpace(x))] {
				return true
			}
		}
		return false
	}
	return walk(v)
}

func firstNonEmptyString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := anyString(m[k]); s != "" {
			return s
		}
	}
	return ""
}

func firstPositiveInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if n := anyInt(m[k]); n > 0 {
			return n
		}
	}
	return 0
}

func firstNonZeroInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return anyInt(m[k])
		}
	}
	return 0
}

func firstPositiveInt64(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		if n := anyInt64(m[k]); n > 0 {
			return n
		}
	}
	return 0
}

func firstPresent(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v
		}
	}
	return nil
}

func hasAnyKey(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}
