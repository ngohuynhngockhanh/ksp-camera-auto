package uniview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mediaexport"
)

// ============================================================================
// 1. Storage Containers, Format, Work Mode & S.M.A.R.T.
// ============================================================================

// StorageContainer represents one entry from GET /LAPI/V1.0/Storage/Containers/DetailInfos.
type StorageContainer struct {
	ID              int
	Name            string
	Type            int    // 0=HDD, 7=SDCard
	Status          string // "Normal" | "Unformatted" | "Error" | "Offline"
	Property        int    // 0=ReadWrite, 1=ReadOnly, 2=Redundant
	GroupID         int
	UsageType       int
	TotalBytes      int64
	FreeBytes       int64
	UsedBytes       int64
	IsError         bool
	IsNeedFormat    bool
	Model           string
	SerialNumber    string
	FirmwareVersion string
	Overwrite       bool
}

func containerPropertyToString(prop int) string {
	switch prop {
	case 1:
		return "ReadOnly"
	case 2:
		return "Redundant"
	default:
		return "ReadWrite"
	}
}

func (c *Client) GetStorageContainers(ctx context.Context) ([]StorageContainer, error) {
	var raw struct {
		Num               FlexInt   `json:"Num"`
		Overwrite         *FlexBool `json:"Overwrite"`
		ContainerInfoList []struct {
			ID              FlexInt    `json:"ID"`
			Name            string     `json:"Name"`
			Type            FlexInt    `json:"Type"` // 0=HDD .. 7=SDCard
			Status          FlexString `json:"Status"`
			Property        FlexInt    `json:"Property"` // 0=RW, 1=RO, 2=Redundant
			GroupID         FlexInt    `json:"GroupID"`
			UsageType       FlexInt    `json:"UsageType"`
			TotalCapacity   FlexInt64  `json:"TotalCapacity"`   // MB on LAPI
			FreeCapacity    FlexInt64  `json:"FreeCapacity"`    // MB on LAPI
			TotalCapacityMB FlexInt64  `json:"TotalCapacityMB"` // alt MB
			FreeCapacityMB  FlexInt64  `json:"FreeCapacityMB"`  // alt MB
			TotalBytes      FlexInt64  `json:"TotalBytes"`
			FreeBytes       FlexInt64  `json:"FreeBytes"`
			UsedBytes       FlexInt64  `json:"UsedBytes"`
			IsError         FlexBool   `json:"IsError"`
			IsNeedFormat    FlexBool   `json:"IsNeedFormat"`
			Model           string     `json:"Model"`
			SerialNumber    string     `json:"SerialNumber"`
			FirmwareVersion string     `json:"FirmwareVersion"`
		} `json:"ContainerInfoList"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/Storage/Containers/DetailInfos", nil, &raw); err != nil {
		return nil, err
	}
	overwrite := true
	if raw.Overwrite != nil {
		overwrite = bool(*raw.Overwrite)
	}
	out := make([]StorageContainer, 0, len(raw.ContainerInfoList))
	for i, it := range raw.ContainerInfoList {
		id := int(it.ID)
		if id == 0 {
			id = i + 1
		}
		totalBytes := int64(it.TotalBytes)
		if totalBytes == 0 {
			mb := int64(it.TotalCapacityMB)
			if mb == 0 {
				mb = int64(it.TotalCapacity)
			}
			totalBytes = mb * 1024 * 1024
		}
		freeBytes := int64(it.FreeBytes)
		if freeBytes == 0 {
			mb := int64(it.FreeCapacityMB)
			if mb == 0 {
				mb = int64(it.FreeCapacity)
			}
			freeBytes = mb * 1024 * 1024
		}
		usedBytes := int64(it.UsedBytes)
		if usedBytes == 0 && totalBytes >= freeBytes {
			usedBytes = totalBytes - freeBytes
		}
		status := normalizeStorageStatus(string(it.Status))
		lowSt := strings.ToLower(status)
		isErr := bool(it.IsError) || strings.Contains(lowSt, "error") || strings.Contains(lowSt, "fault") || strings.Contains(lowSt, "bad")
		needFmt := bool(it.IsNeedFormat) || strings.Contains(lowSt, "unformat")
		name := strings.TrimSpace(it.Name)
		if name == "" {
			if int(it.Type) == 7 {
				name = fmt.Sprintf("SD%d", id)
			} else {
				name = fmt.Sprintf("HDD%d", id)
			}
		}
		out = append(out, StorageContainer{
			ID:              id,
			Name:            name,
			Type:            int(it.Type),
			Status:          status,
			Property:        int(it.Property),
			GroupID:         int(it.GroupID),
			UsageType:       int(it.UsageType),
			TotalBytes:      totalBytes,
			FreeBytes:       freeBytes,
			UsedBytes:       usedBytes,
			IsError:         isErr,
			IsNeedFormat:    needFmt,
			Model:           strings.TrimSpace(it.Model),
			SerialNumber:    strings.TrimSpace(it.SerialNumber),
			FirmwareVersion: strings.TrimSpace(it.FirmwareVersion),
			Overwrite:       overwrite,
		})
	}
	return out, nil
}

func normalizeStorageStatus(raw string) string {
	s := strings.TrimSpace(raw)
	switch strings.ToLower(s) {
	case "", "0", "normal", "ok", "success", "working":
		return "Normal"
	case "1", "unformatted", "unformat":
		return "Unformatted"
	case "2", "error", "fault", "bad":
		return "Error"
	case "3", "offline", "notexist", "none":
		return "Offline"
	default:
		return s
	}
}

// GetStorageInfo returns storage containers normalized as []dahua.StorageDevice.
func (c *Client) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	list, err := c.GetStorageContainers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dahua.StorageDevice, 0, len(list))
	for _, ct := range list {
		state := "Success"
		if ct.IsError {
			state = "Error"
		} else if ct.IsNeedFormat {
			state = "Unformatted"
		} else if strings.EqualFold(ct.Status, "Offline") {
			state = "Offline"
		}
		path := fmt.Sprintf("/storage/container/%d", ct.ID)
		if ct.Type == 7 {
			path = "/mnt/sd"
		}
		out = append(out, dahua.StorageDevice{
			Name:  ct.Name,
			State: state,
			Details: []dahua.StorageDetail{
				{
					Path:         path,
					Type:         containerPropertyToString(ct.Property),
					TotalBytes:   ct.TotalBytes,
					UsedBytes:    ct.UsedBytes,
					IsError:      ct.IsError,
					IsNeedFormat: ct.IsNeedFormat,
				},
			},
		})
	}
	return out, nil
}

// SetStorageContainerProperty updates a disk container's Property (0=RW, 1=RO, 2=Redundant)
// and optional Overwrite flag via PUT /LAPI/V1.0/Storage/Containers/DetailInfos.
func (c *Client) SetStorageContainerProperty(ctx context.Context, containerID, property int, overwrite *bool) error {
	if containerID <= 0 {
		return fmt.Errorf("uniview SetStorageContainerProperty: invalid container id %d: %w", containerID, ErrInvalidParam)
	}
	if property < 0 || property > 2 {
		return fmt.Errorf("uniview SetStorageContainerProperty: invalid property %d: %w", property, ErrInvalidParam)
	}
	cur, err := c.GetStorageContainers(ctx)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(cur))
	found := false
	ow := true
	for _, ct := range cur {
		ow = ct.Overwrite
		prop := ct.Property
		if ct.ID == containerID {
			prop = property
			found = true
		}
		items = append(items, map[string]any{
			"ID":        ct.ID,
			"Name":      ct.Name,
			"Type":      ct.Type,
			"Property":  prop,
			"GroupID":   ct.GroupID,
			"UsageType": ct.UsageType,
		})
	}
	if !found {
		items = append(items, map[string]any{
			"ID":       containerID,
			"Property": property,
		})
	}
	if overwrite != nil {
		ow = *overwrite
	}
	payload := map[string]any{
		"Num":               len(items),
		"Overwrite":         ow,
		"ContainerInfoList": items,
	}
	_, err = c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/Storage/Containers/DetailInfos", payload, nil)
	return err
}

// FormatStorage formats the container matching nameOrID via PUT /LAPI/V1.0/Storage/Containers/<id>/Format.
func (c *Client) FormatStorage(ctx context.Context, nameOrID string) error {
	nameOrID = strings.TrimSpace(nameOrID)
	if nameOrID == "" {
		return fmt.Errorf("uniview FormatStorage: container name or id is required: %w", ErrInvalidParam)
	}
	containerID := 0
	if n, err := strconv.Atoi(nameOrID); err == nil && n > 0 {
		containerID = n
	} else if list, err := c.GetStorageContainers(ctx); err == nil {
		for _, ct := range list {
			if strings.EqualFold(ct.Name, nameOrID) || strconv.Itoa(ct.ID) == nameOrID {
				containerID = ct.ID
				break
			}
		}
	}
	if containerID <= 0 {
		return fmt.Errorf("uniview FormatStorage: container %q not found: %w", nameOrID, ErrInvalidParam)
	}
	path := fmt.Sprintf("/LAPI/V1.0/Storage/Containers/%d/Format", containerID)
	_, err := c.doJSON(ctx, http.MethodPut, path, map[string]any{}, nil)
	return err
}

// SMARTDisk describes one disk's S.M.A.R.T. health counters from GET /LAPI/V1.0/Storage/SMART.
type SMARTDisk struct {
	ID                   int
	Name                 string
	Model                string
	Serial               string
	Firmware             string
	Bus                  string
	WorkGroup            string
	CapacityMB           int64
	UsedMB               int64
	TemperatureC         int
	PowerOnHours         int64
	ReallocatedSectors   int64
	PendingSectors       int64
	UncorrectableSectors int64
	CRCErrors            int64
	Health               string // "healthy" | "warning" | "critical"
	HealthReason         string
	SmartSupported       bool
	IsSD                 bool
	Attributes           []dahua.SMARTAttribute
}

// GetStorageSMART queries GET /LAPI/V1.0/Storage/SMART and enriches with container metadata.
func (c *Client) GetStorageSMART(ctx context.Context) ([]SMARTDisk, error) {
	var raw struct {
		SMARTList []struct {
			ID                   FlexInt    `json:"ID"`
			DiskID               FlexInt    `json:"DiskID"`
			Name                 string     `json:"Name"`
			Model                string     `json:"Model"`
			Serial               string     `json:"Serial"`
			SerialNumber         string     `json:"SerialNumber"`
			Firmware             string     `json:"Firmware"`
			FirmwareVersion      string     `json:"FirmwareVersion"`
			Bus                  string     `json:"Bus"`
			CapacityMB           FlexInt64  `json:"CapacityMB"`
			Temperature          FlexInt    `json:"Temperature"`
			TemperatureC         FlexInt    `json:"TemperatureC"`
			PowerOnHours         FlexInt64  `json:"PowerOnHours"`
			ReallocatedSectors   FlexInt64  `json:"ReallocatedSectors"`
			PendingSectors       FlexInt64  `json:"PendingSectors"`
			UncorrectableSectors FlexInt64  `json:"UncorrectableSectors"`
			CRCErrors            FlexInt64  `json:"CRCErrors"`
			SelfTestStatus       FlexString `json:"SelfTestStatus"`
			SmartSupported       *FlexBool  `json:"SmartSupported"`
			Attributes           []struct {
				ID        FlexInt    `json:"ID"`
				Name      string     `json:"Name"`
				Value     FlexInt    `json:"Value"`
				Worst     FlexInt    `json:"Worst"`
				Threshold FlexInt    `json:"Threshold"`
				Raw       FlexInt64  `json:"Raw"`
				Status    FlexString `json:"Status"`
			} `json:"Attributes"`
		} `json:"SMARTList"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/Storage/SMART", nil, &raw); err != nil {
		return nil, err
	}

	byID := map[int]StorageContainer{}
	if cts, cerr := c.GetStorageContainers(ctx); cerr == nil {
		for _, ct := range cts {
			byID[ct.ID] = ct
		}
	}

	out := make([]SMARTDisk, 0, len(raw.SMARTList))
	for i, d := range raw.SMARTList {
		id := firstPositive(int(d.ID), int(d.DiskID), i+1)
		ct, hasCT := byID[id]
		temp := int(d.TemperatureC)
		if temp == 0 {
			temp = int(d.Temperature)
		}
		attrs := make([]dahua.SMARTAttribute, 0, len(d.Attributes))
		reallocated := int64(d.ReallocatedSectors)
		pending := int64(d.PendingSectors)
		uncorrectable := int64(d.UncorrectableSectors)
		crcErrs := int64(d.CRCErrors)
		poh := int64(d.PowerOnHours)

		for _, a := range d.Attributes {
			sa := dahua.SMARTAttribute{
				ID:        int(a.ID),
				Name:      strings.TrimSpace(a.Name),
				Value:     int(a.Value),
				Worst:     int(a.Worst),
				Threshold: int(a.Threshold),
				Raw:       int64(a.Raw),
				Status:    strings.TrimSpace(string(a.Status)),
			}
			attrs = append(attrs, sa)
			switch sa.ID {
			case 5:
				if reallocated == 0 {
					reallocated = sa.Raw
				}
			case 9:
				if poh == 0 {
					poh = sa.Raw
				}
			case 194:
				if temp == 0 && sa.Raw > 0 && sa.Raw < 150 {
					temp = int(sa.Raw)
				}
			case 197:
				if pending == 0 {
					pending = sa.Raw
				}
			case 198:
				if uncorrectable == 0 {
					uncorrectable = sa.Raw
				}
			case 199:
				if crcErrs == 0 {
					crcErrs = sa.Raw
				}
			}
		}

		name := firstNonEmpty(d.Name, ct.Name, fmt.Sprintf("HDD%d", id))
		model := firstNonEmpty(d.Model, ct.Model)
		serial := firstNonEmpty(d.Serial, d.SerialNumber, ct.SerialNumber)
		fw := firstNonEmpty(d.Firmware, d.FirmwareVersion, ct.FirmwareVersion)
		capMB := int64(d.CapacityMB)
		usedMB := int64(0)
		if hasCT {
			if capMB == 0 {
				capMB = ct.TotalBytes / (1024 * 1024)
			}
			usedMB = ct.UsedBytes / (1024 * 1024)
		}
		bus := firstNonEmpty(d.Bus, "SATA")
		isSD := (hasCT && ct.Type == 7) || strings.EqualFold(bus, "SD") || strings.EqualFold(bus, "MMC") || strings.HasPrefix(strings.ToLower(name), "sd")
		if isSD && d.Bus == "" {
			bus = "SD"
		}
		smartSup := true
		if d.SmartSupported != nil {
			smartSup = bool(*d.SmartSupported)
		}

		health, reason := classifySMARTHealth(temp, reallocated, pending, uncorrectable, crcErrs, hasCT && ct.IsError, hasCT && ct.IsNeedFormat, attrs)
		out = append(out, SMARTDisk{
			ID:                   id,
			Name:                 name,
			Model:                model,
			Serial:               serial,
			Firmware:             fw,
			Bus:                  bus,
			WorkGroup:            fmt.Sprintf("Group%d", ct.GroupID),
			CapacityMB:           capMB,
			UsedMB:               usedMB,
			TemperatureC:         temp,
			PowerOnHours:         poh,
			ReallocatedSectors:   reallocated,
			PendingSectors:       pending,
			UncorrectableSectors: uncorrectable,
			CRCErrors:            crcErrs,
			Health:               health,
			HealthReason:         reason,
			SmartSupported:       smartSup,
			IsSD:                 isSD,
			Attributes:           attrs,
		})
	}
	return out, nil
}

func classifySMARTHealth(temp int, reallocated, pending, uncorrectable, crc int64, diskErr, needFormat bool, attrs []dahua.SMARTAttribute) (string, string) {
	status := dahua.HDDHealthHealthy
	var reasons []string
	elevate := func(lvl, msg string) {
		reasons = append(reasons, msg)
		if lvl == dahua.HDDHealthCritical {
			status = dahua.HDDHealthCritical
		} else if lvl == dahua.HDDHealthWarning && status == dahua.HDDHealthHealthy {
			status = dahua.HDDHealthWarning
		}
	}
	if diskErr {
		elevate(dahua.HDDHealthCritical, "disk_error_state")
	}
	if needFormat {
		elevate(dahua.HDDHealthWarning, "disk_needs_format")
	}
	if temp >= 60 {
		elevate(dahua.HDDHealthCritical, fmt.Sprintf("critical_temperature:%dC", temp))
	} else if temp >= 55 {
		elevate(dahua.HDDHealthWarning, fmt.Sprintf("high_temperature:%dC", temp))
	}
	if uncorrectable > 0 {
		elevate(dahua.HDDHealthCritical, fmt.Sprintf("uncorrectable_sectors:%d", uncorrectable))
	}
	if reallocated >= 50 {
		elevate(dahua.HDDHealthCritical, fmt.Sprintf("reallocated_sectors:%d", reallocated))
	} else if reallocated > 0 {
		elevate(dahua.HDDHealthWarning, fmt.Sprintf("reallocated_sectors:%d", reallocated))
	}
	if pending >= 10 {
		elevate(dahua.HDDHealthCritical, fmt.Sprintf("pending_sectors:%d", pending))
	} else if pending > 0 {
		elevate(dahua.HDDHealthWarning, fmt.Sprintf("pending_sectors:%d", pending))
	}
	if crc > 0 {
		elevate(dahua.HDDHealthWarning, fmt.Sprintf("crc_errors:%d", crc))
	}
	for _, a := range attrs {
		if a.Threshold > 0 && a.Value > 0 && a.Value <= a.Threshold {
			elevate(dahua.HDDHealthCritical, fmt.Sprintf("smart_threshold_breach:id%d", a.ID))
		}
	}
	return status, strings.Join(reasons, "; ")
}

// ============================================================================
// 2. Record Schedule & VOD Query / RTSP Playback
// ============================================================================

// RecordScheduleSegment is one daily recording interval.
type RecordScheduleSegment struct {
	StartH     int
	StartM     int
	StopH      int
	StopM      int
	RecordType int // 0=Continuous, 1=Event/Motion
}

// RecordScheduleDay describes one weekday (0=Monday..6=Sunday).
type RecordScheduleDay struct {
	Day      int
	Segments []RecordScheduleSegment
}

// RecordScheduleConfig maps /Record/Schedule (or fallback /Storage/Schedule/Record).
type RecordScheduleConfig struct {
	Enabled       bool
	AudioRec      bool
	RedundancyRec bool
	PreRecord     int
	RecordDelay   int
	StreamType    int // 0=Main, 1=Sub
	RecycleRecord bool
	PacketLength  int
	Days          []RecordScheduleDay
}

func (c *Client) recordScheduleSuffix() string {
	c.mu.Lock()
	p := c.recSchedPath
	c.mu.Unlock()
	if p != "" {
		return p
	}
	return "/Record/Schedule"
}

func (c *Client) setRecordScheduleSuffix(p string) {
	c.mu.Lock()
	c.recSchedPath = p
	c.mu.Unlock()
}

func (c *Client) GetRecordSchedule(ctx context.Context, ch0 int) (RecordScheduleConfig, error) {
	type rawSeg struct {
		BeginTime  string  `json:"BeginTime"`
		EndTime    string  `json:"EndTime"`
		StartTime  string  `json:"StartTime"`
		StopTime   string  `json:"StopTime"`
		RecordType FlexInt `json:"RecordType"`
	}
	type rawDay struct {
		Day        FlexInt  `json:"Day"`
		DayOfWeek  FlexInt  `json:"DayOfWeek"`
		TimeList   []rawSeg `json:"TimeList"`
		Segments   []rawSeg `json:"Segments"`
		PeriodList []rawSeg `json:"PeriodList"`
	}
	var raw struct {
		Enabled       *FlexBool `json:"Enabled"`
		AudioRec      *FlexBool `json:"AudioRec"`
		RedundancyRec FlexBool  `json:"RedundancyRec"`
		PreRecord     FlexInt   `json:"PreRecord"`
		RecordDelay   FlexInt   `json:"RecordDelay"`
		StreamType    FlexInt   `json:"StreamType"`
		RecycleRecord *FlexBool `json:"RecycleRecord"`
		Overwrite     *FlexBool `json:"Overwrite"`
		PacketLength  FlexInt   `json:"PacketLength"`
		DayList       []rawDay  `json:"DayList"`
		WeekPlan      []rawDay  `json:"WeekPlan"`
	}

	suffix := c.recordScheduleSuffix()
	_, err := c.doChannelJSON(ctx, http.MethodGet, ch0, suffix, nil, &raw)
	if err != nil && errors.Is(err, ErrUnsupported) && suffix == "/Record/Schedule" {
		alt := "/Storage/Schedule/Record"
		if _, err2 := c.doChannelJSON(ctx, http.MethodGet, ch0, alt, nil, &raw); err2 == nil {
			c.setRecordScheduleSuffix(alt)
			err = nil
		}
	}
	if err != nil {
		return RecordScheduleConfig{}, err
	}

	days := make([]RecordScheduleDay, 7)
	for i := 0; i < 7; i++ {
		days[i] = RecordScheduleDay{Day: i, Segments: []RecordScheduleSegment{}}
	}
	srcDays := raw.DayList
	if len(srcDays) == 0 {
		srcDays = raw.WeekPlan
	}
	for i, d := range srcDays {
		idx := int(d.Day)
		if idx == 0 && int(d.DayOfWeek) > 0 {
			idx = int(d.DayOfWeek)
		}
		if idx < 0 || idx > 6 {
			idx = i % 7
		}
		segs := d.TimeList
		if len(segs) == 0 {
			segs = d.Segments
		}
		if len(segs) == 0 {
			segs = d.PeriodList
		}
		for _, s := range segs {
			sh, sm, ok1 := parseClockHM(firstNonEmpty(s.BeginTime, s.StartTime))
			eh, em, ok2 := parseClockHM(firstNonEmpty(s.EndTime, s.StopTime))
			if !ok1 || !ok2 {
				continue
			}
			days[idx].Segments = append(days[idx].Segments, RecordScheduleSegment{
				StartH:     sh,
				StartM:     sm,
				StopH:      eh,
				StopM:      em,
				RecordType: int(s.RecordType),
			})
		}
	}

	en := true
	if raw.Enabled != nil {
		en = bool(*raw.Enabled)
	}
	aud := true
	if raw.AudioRec != nil {
		aud = bool(*raw.AudioRec)
	}
	recyc := true
	if raw.RecycleRecord != nil {
		recyc = bool(*raw.RecycleRecord)
	} else if raw.Overwrite != nil {
		recyc = bool(*raw.Overwrite)
	}
	return RecordScheduleConfig{
		Enabled:       en,
		AudioRec:      aud,
		RedundancyRec: bool(raw.RedundancyRec),
		PreRecord:     int(raw.PreRecord),
		RecordDelay:   int(raw.RecordDelay),
		StreamType:    int(raw.StreamType),
		RecycleRecord: recyc,
		PacketLength:  int(raw.PacketLength),
		Days:          days,
	}, nil
}

func (c *Client) SetRecordSchedule(ctx context.Context, ch0 int, cfg RecordScheduleConfig) error {
	dayList := make([]map[string]any, 0, len(cfg.Days))
	for _, d := range cfg.Days {
		segs := make([]map[string]any, 0, len(d.Segments))
		for _, s := range d.Segments {
			segs = append(segs, map[string]any{
				"BeginTime":  fmt.Sprintf("%02d:%02d:00", s.StartH, s.StartM),
				"EndTime":    fmt.Sprintf("%02d:%02d:00", s.StopH, s.StopM),
				"RecordType": s.RecordType,
			})
		}
		dayList = append(dayList, map[string]any{
			"Day":      d.Day,
			"TimeList": segs,
		})
	}
	payload := map[string]any{
		"Enabled":       cfg.Enabled,
		"AudioRec":      cfg.AudioRec,
		"RedundancyRec": cfg.RedundancyRec,
		"PreRecord":     cfg.PreRecord,
		"RecordDelay":   cfg.RecordDelay,
		"StreamType":    cfg.StreamType,
		"RecycleRecord": cfg.RecycleRecord,
		"Overwrite":     cfg.RecycleRecord,
		"PacketLength":  cfg.PacketLength,
		"DayList":       dayList,
	}
	suffix := c.recordScheduleSuffix()
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, suffix, payload, nil)
	if err != nil && errors.Is(err, ErrUnsupported) && suffix == "/Record/Schedule" {
		alt := "/Storage/Schedule/Record"
		if _, err2 := c.doChannelJSON(ctx, http.MethodPut, ch0, alt, payload, nil); err2 == nil {
			c.setRecordScheduleSuffix(alt)
			return nil
		}
	}
	return err
}

// FindRecordings queries POST /LAPI/V1.0/Channels/<id>/Record/Query over [start, end].
func (c *Client) FindRecordings(ctx context.Context, ch0 int, start, end time.Time) ([]dahua.Recording, error) {
	if !end.After(start) {
		return []dahua.Recording{}, nil
	}
	payload := map[string]any{
		"BeginTime":  start.Unix(),
		"EndTime":    end.Unix(),
		"RecordType": 0, // 0=All
		"Offset":     0,
		"Limit":      500,
	}
	var raw struct {
		Num        FlexInt `json:"Num"`
		RecordList []struct {
			BeginTime  FlexString `json:"BeginTime"`
			EndTime    FlexString `json:"EndTime"`
			StartTime  FlexString `json:"StartTime"`
			StopTime   FlexString `json:"StopTime"`
			RecordType FlexString `json:"RecordType"`
			StreamType FlexInt    `json:"StreamType"`
			FileSize   FlexInt64  `json:"FileSize"`
			FilePath   string     `json:"FilePath"`
		} `json:"RecordList"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodPost, ch0, "/Record/Query", payload, &raw); err != nil {
		return nil, err
	}
	out := make([]dahua.Recording, 0, len(raw.RecordList))
	for _, r := range raw.RecordList {
		st, ok1 := parseLAPIRecordTime(firstNonEmpty(string(r.BeginTime), string(r.StartTime)))
		et, ok2 := parseLAPIRecordTime(firstNonEmpty(string(r.EndTime), string(r.StopTime)))
		dur := 0
		stStr := firstNonEmpty(string(r.BeginTime), string(r.StartTime))
		etStr := firstNonEmpty(string(r.EndTime), string(r.StopTime))
		if ok1 {
			stStr = st.Format("2006-01-02 15:04:05")
		}
		if ok2 {
			etStr = et.Format("2006-01-02 15:04:05")
		}
		if ok1 && ok2 && et.After(st) {
			dur = int(et.Sub(st).Seconds())
		}
		vs := "Main"
		if int(r.StreamType) > 0 {
			vs = "Sub"
		}
		var evts []string
		if rt := strings.TrimSpace(string(r.RecordType)); rt != "" && rt != "0" {
			evts = []string{rt}
		}
		out = append(out, dahua.Recording{
			Channel:     ch0,
			StartTime:   stStr,
			EndTime:     etStr,
			Duration:    dur,
			Type:        "mp4",
			VideoStream: vs,
			Length:      int64(r.FileSize),
			FilePath:    strings.TrimSpace(r.FilePath),
			Events:      evts,
		})
	}
	return out, nil
}

// StreamPlaybackFast exports [start, end] on 0-based channel to w as a +faststart
// MP4 via parallel Uniview RTSP replay sessions (internal/mediaexport).
func (c *Client) StreamPlaybackFast(ctx context.Context, w io.Writer, ch0 int, start, end time.Time) error {
	lapiCh := c.LAPIChannel(ctx, ch0)
	user, secret := c.credentials()
	rtspPort := c.RTSPPort()
	durSec := end.Sub(start).Seconds()
	parallel := 2
	chunkSec := 60
	switch {
	case durSec <= 65:
		parallel = 1
		chunkSec = int(durSec) + 1
	case durSec <= 185:
		parallel = 2
		chunkSec = 60
	default:
		parallel = 3
		chunkSec = 75
	}
	return mediaexport.FastMP4Range(ctx, w, start, end, chunkSec, func(cs, ce time.Time) string {
		return BuildRTSPPlaybackURL(c.host, rtspPort, user, secret, lapiCh, cs, ce)
	}, true, parallel)
}

// StreamNative exports [start, end] on 0-based channel as MKV with video + G.711
// audio copied untouched (0% CPU).
func (c *Client) StreamNative(ctx context.Context, w io.Writer, ch0 int, start, end time.Time) error {
	lapiCh := c.LAPIChannel(ctx, ch0)
	user, secret := c.credentials()
	rtspPort := c.RTSPPort()
	durSec := end.Sub(start).Seconds()
	parallel := 2
	chunkSec := 60
	if durSec <= 65 {
		parallel = 1
		chunkSec = int(durSec) + 1
	}
	return mediaexport.FastNativeRange(ctx, w, start, end, chunkSec, func(cs, ce time.Time) string {
		return BuildRTSPPlaybackURL(c.host, rtspPort, user, secret, lapiCh, cs, ce)
	}, parallel)
}

// ============================================================================
// 3. NVR Channels CRUD & LAN Search (ZERO passwords in read structs!)
// ============================================================================

// NVRChannelDetail is the sanitized read view of one NVR channel from
// GET /LAPI/V1.0/Channels/System/ChannelDetailInfos.
type NVRChannelDetail struct {
	ID            int
	Name          string
	Address       string
	Port          int
	HTTPPort      int
	RTSPPort      int
	Protocol      string
	Vendor        string
	DeviceModel   string
	Username      string
	Enabled       bool
	PoE           bool
	Online        bool
	Status        string // "Connected" | "Disconnected" | "Unconfigured"
	RemoteChannel int
	BitRateKbps   int
}

// NVRChannelWriteReq carries write-only credentials for NVR channel add/update.
type NVRChannelWriteReq struct {
	ID            int
	Name          string
	Address       string
	Port          int
	HTTPPort      int
	RTSPPort      int
	Protocol      string
	Vendor        string
	Username      string
	Secret        string // write-only; never logged or serialized on GET
	RemoteChannel int
	Enabled       *bool
}

// NVRDiscoveredDevice represents one camera discovered on the NVR's LAN via
// POST /LAPI/V1.0/Channels/System/SearchDevices.
type NVRDiscoveredDevice struct {
	IP          string
	Port        int
	HTTPPort    int
	RTSPPort    int
	Vendor      string
	Model       string
	MAC         string
	Serial      string
	Protocol    string
	Initialized bool
}

func (c *Client) GetChannelDetailInfos(ctx context.Context) ([]NVRChannelDetail, error) {
	var raw struct {
		Num       FlexInt `json:"Num"`
		DetailInfos []struct {
			ID            FlexInt    `json:"ID"`
			Name          string     `json:"Name"`
			Address       string     `json:"Address"`
			IP            string     `json:"IP"`
			Port          FlexInt    `json:"Port"`
			HTTPPort      FlexInt    `json:"HTTPPort"`
			RTSPPort      FlexInt    `json:"RTSPPort"`
			Protocol      string     `json:"Protocol"`
			Vendor        string     `json:"Vendor"`
			Manufacturer  string     `json:"Manufacturer"`
			DeviceModel   string     `json:"DeviceModel"`
			Model         string     `json:"Model"`
			Username      string     `json:"Username"`
			UserName      string     `json:"UserName"`
			Enabled       *FlexBool  `json:"Enabled"`
			PoE           FlexBool   `json:"PoE"`
			Status        FlexString `json:"Status"`
			Online        *FlexBool  `json:"Online"`
			RemoteChannel FlexInt    `json:"RemoteChannel"`
			BitRate       FlexInt    `json:"BitRate"`
		} `json:"DetailInfos"`
		ChannelList []struct {
			ID            FlexInt    `json:"ID"`
			Name          string     `json:"Name"`
			Address       string     `json:"Address"`
			IP            string     `json:"IP"`
			Port          FlexInt    `json:"Port"`
			HTTPPort      FlexInt    `json:"HTTPPort"`
			RTSPPort      FlexInt    `json:"RTSPPort"`
			Protocol      string     `json:"Protocol"`
			Vendor        string     `json:"Vendor"`
			DeviceModel   string     `json:"DeviceModel"`
			Username      string     `json:"Username"`
			Enabled       *FlexBool  `json:"Enabled"`
			PoE           FlexBool   `json:"PoE"`
			Status        FlexString `json:"Status"`
			Online        *FlexBool  `json:"Online"`
			RemoteChannel FlexInt    `json:"RemoteChannel"`
			BitRate       FlexInt    `json:"BitRate"`
		} `json:"ChannelList"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/Channels/System/ChannelDetailInfos", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]NVRChannelDetail, 0, len(raw.DetailInfos)+len(raw.ChannelList))
	build := func(id int, name, addr string, port, httpPort, rtspPort int, proto, vendor, model, user string, enPtr, onPtr *FlexBool, poe bool, stRaw string, remCh, br int) NVRChannelDetail {
		en := true
		if enPtr != nil {
			en = bool(*enPtr)
		}
		online := false
		if onPtr != nil {
			online = bool(*onPtr)
		} else {
			low := strings.ToLower(strings.TrimSpace(stRaw))
			online = low == "1" || low == "online" || low == "connected"
		}
		st := "Disconnected"
		switch {
		case online:
			st = "Connected"
		case addr == "" && !en:
			st = "Unconfigured"
		}
		return NVRChannelDetail{
			ID:            id,
			Name:          strings.TrimSpace(name),
			Address:       strings.TrimSpace(addr),
			Port:          port,
			HTTPPort:      httpPort,
			RTSPPort:      rtspPort,
			Protocol:      firstNonEmpty(proto, "UNIVIEW"),
			Vendor:        firstNonEmpty(vendor, "Uniview"),
			DeviceModel:   strings.TrimSpace(model),
			Username:      strings.TrimSpace(user),
			Enabled:       en,
			PoE:           poe,
			Online:        online,
			Status:        st,
			RemoteChannel: remCh,
			BitRateKbps:   br,
		}
	}
	for i, d := range raw.DetailInfos {
		id := int(d.ID)
		if id <= 0 {
			id = i + 1
		}
		out = append(out, build(id, d.Name, firstNonEmpty(d.Address, d.IP), int(d.Port), int(d.HTTPPort), int(d.RTSPPort),
			d.Protocol, firstNonEmpty(d.Vendor, d.Manufacturer), firstNonEmpty(d.DeviceModel, d.Model),
			firstNonEmpty(d.Username, d.UserName), d.Enabled, d.Online, bool(d.PoE), string(d.Status), int(d.RemoteChannel), int(d.BitRate)))
	}
	if len(out) == 0 {
		for i, d := range raw.ChannelList {
			id := int(d.ID)
			if id <= 0 {
				id = i + 1
			}
			out = append(out, build(id, d.Name, firstNonEmpty(d.Address, d.IP), int(d.Port), int(d.HTTPPort), int(d.RTSPPort),
				d.Protocol, d.Vendor, d.DeviceModel, d.Username, d.Enabled, d.Online, bool(d.PoE), string(d.Status), int(d.RemoteChannel), int(d.BitRate)))
		}
	}
	return out, nil
}

// GetRemoteDevices maps NVR ChannelDetailInfos onto []dahua.RemoteChannel (0-based Channel).
func (c *Client) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	list, err := c.GetChannelDetailInfos(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dahua.RemoteChannel, 0, len(list))
	for _, ch := range list {
		ch0 := ch.ID - 1
		if ch0 < 0 {
			ch0 = 0
		}
		port := ch.Port
		if port <= 0 {
			port = ch.HTTPPort
		}
		if port <= 0 {
			port = DefaultHTTPPort
		}
		out = append(out, dahua.RemoteChannel{
			Channel: ch0,
			Address: ch.Address,
			Port:    port,
			Name:    ch.Name,
			Enable:  ch.Enabled,
		})
	}
	return out, nil
}

func (c *Client) AddNVRChannel(ctx context.Context, req NVRChannelWriteReq) error {
	if !ValidIPv4(req.Address) {
		return fmt.Errorf("uniview AddNVRChannel: valid IPv4 address is required (got %q): %w", req.Address, ErrInvalidParam)
	}
	en := true
	if req.Enabled != nil {
		en = *req.Enabled
	}
	port := req.Port
	if port <= 0 {
		port = DefaultHTTPPort
	}
	payload := map[string]any{
		"ID":            req.ID,
		"Name":          strings.TrimSpace(req.Name),
		"Address":       strings.TrimSpace(req.Address),
		"Port":          port,
		"HTTPPort":      firstPositive(req.HTTPPort, port),
		"RTSPPort":      firstPositive(req.RTSPPort, DefaultRTSPPort),
		"Protocol":      firstNonEmpty(req.Protocol, "UNIVIEW"),
		"Vendor":        firstNonEmpty(req.Vendor, "Uniview"),
		"Username":      strings.TrimSpace(req.Username),
		"Password":      req.Secret,
		"RemoteChannel": req.RemoteChannel,
		"Enabled":       en,
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/LAPI/V1.0/Channels/System/ChannelDetailInfos", payload, nil)
	return err
}

func (c *Client) UpdateNVRChannel(ctx context.Context, id int, req NVRChannelWriteReq) error {
	if id <= 0 {
		return fmt.Errorf("uniview UpdateNVRChannel: channel id %d must be > 0: %w", id, ErrInvalidParam)
	}
	if strings.TrimSpace(req.Address) != "" && !ValidIPv4(req.Address) {
		return fmt.Errorf("uniview UpdateNVRChannel: invalid IPv4 address %q: %w", req.Address, ErrInvalidParam)
	}
	payload := map[string]any{
		"ID": id,
	}
	if strings.TrimSpace(req.Name) != "" {
		payload["Name"] = strings.TrimSpace(req.Name)
	}
	if strings.TrimSpace(req.Address) != "" {
		payload["Address"] = strings.TrimSpace(req.Address)
	}
	if req.Port > 0 {
		payload["Port"] = req.Port
	}
	if req.HTTPPort > 0 {
		payload["HTTPPort"] = req.HTTPPort
	}
	if req.RTSPPort > 0 {
		payload["RTSPPort"] = req.RTSPPort
	}
	if strings.TrimSpace(req.Protocol) != "" {
		payload["Protocol"] = strings.TrimSpace(req.Protocol)
	}
	if strings.TrimSpace(req.Username) != "" {
		payload["Username"] = strings.TrimSpace(req.Username)
	}
	if req.Secret != "" {
		payload["Password"] = req.Secret
	}
	if req.Enabled != nil {
		payload["Enabled"] = *req.Enabled
	}
	path := fmt.Sprintf("/LAPI/V1.0/Channels/System/ChannelDetailInfos/%d", id)
	_, err := c.doJSON(ctx, http.MethodPut, path, payload, nil)
	return err
}

func (c *Client) DeleteNVRChannel(ctx context.Context, id int) error {
	if id <= 0 {
		return fmt.Errorf("uniview DeleteNVRChannel: channel id %d must be > 0: %w", id, ErrInvalidParam)
	}
	path := fmt.Sprintf("/LAPI/V1.0/Channels/System/ChannelDetailInfos/%d", id)
	_, err := c.doJSON(ctx, http.MethodDelete, path, nil, nil)
	return err
}

func (c *Client) SearchNVRDevices(ctx context.Context, ipBegin, ipEnd string, timeoutSec int) ([]NVRDiscoveredDevice, error) {
	if timeoutSec <= 0 {
		timeoutSec = 5
	}
	payload := map[string]any{
		"Timeout": timeoutSec,
	}
	if strings.TrimSpace(ipBegin) != "" {
		payload["BeginIP"] = strings.TrimSpace(ipBegin)
	}
	if strings.TrimSpace(ipEnd) != "" {
		payload["EndIP"] = strings.TrimSpace(ipEnd)
	}
	var raw struct {
		DeviceList []struct {
			IP          string   `json:"IP"`
			Address     string   `json:"Address"`
			Port        FlexInt  `json:"Port"`
			HTTPPort    FlexInt  `json:"HTTPPort"`
			RTSPPort    FlexInt  `json:"RTSPPort"`
			Vendor      string   `json:"Vendor"`
			Model       string   `json:"Model"`
			DeviceModel string   `json:"DeviceModel"`
			MAC         string   `json:"MAC"`
			Serial      string   `json:"SerialNumber"`
			Protocol    string   `json:"Protocol"`
			Initialized FlexBool `json:"Initialized"`
		} `json:"DeviceList"`
	}
	if _, err := c.doJSON(ctx, http.MethodPost, "/LAPI/V1.0/Channels/System/SearchDevices", payload, &raw); err != nil {
		return nil, err
	}
	out := make([]NVRDiscoveredDevice, 0, len(raw.DeviceList))
	for _, d := range raw.DeviceList {
		out = append(out, NVRDiscoveredDevice{
			IP:          firstNonEmpty(d.IP, d.Address),
			Port:        int(d.Port),
			HTTPPort:    int(d.HTTPPort),
			RTSPPort:    int(d.RTSPPort),
			Vendor:      firstNonEmpty(d.Vendor, "Uniview"),
			Model:       firstNonEmpty(d.DeviceModel, d.Model),
			MAC:         strings.TrimSpace(d.MAC),
			Serial:      strings.TrimSpace(d.Serial),
			Protocol:    firstNonEmpty(d.Protocol, "UNIVIEW"),
			Initialized: bool(d.Initialized),
		})
	}
	return out, nil
}

// ============================================================================
// 4. PTZ Control, Presets & AutoTracking
// ============================================================================

// Verified Uniview LAPI V1.0 PTZCtrl opcodes.
const (
	PTZCmdIrisOpen   = 0x0102
	PTZCmdIrisClose  = 0x0104
	PTZCmdFocusNear  = 0x0202
	PTZCmdFocusFar   = 0x0204
	PTZCmdZoomIn     = 0x0302
	PTZCmdZoomOut    = 0x0304
	PTZCmdUp         = 0x0402
	PTZCmdDown       = 0x0404
	PTZCmdRight      = 0x0502
	PTZCmdLeft       = 0x0504
	PTZCmdGotoPreset = 0x0602
	PTZCmdUpLeft     = 0x0702
	PTZCmdDownLeft   = 0x0704
	PTZCmdUpRight    = 0x0802
	PTZCmdDownRight  = 0x0804
	PTZCmdStop       = 0x0901
)

// PTZCtrl sends PUT /LAPI/V1.0/Channels/<id>/PTZ/PTZCtrl.
func (c *Client) PTZCtrl(ctx context.Context, ch0, cmd, para1, para2, para3 int) error {
	payload := map[string]any{
		"PTZCmd": cmd,
		"Para1":  para1,
		"Para2":  para2,
		"Para3":  para3,
	}
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/PTZ/PTZCtrl", payload, nil)
	return err
}

// PTZPreset represents one saved PTZ preset from GET /LAPI/V1.0/Channels/<id>/PTZ/Presets.
type PTZPreset struct {
	ID      int
	Name    string
	Pan     float64
	Tilt    float64
	Zoom    float64
	Enabled bool
}

func (c *Client) GetPTZPresets(ctx context.Context, ch0 int) ([]PTZPreset, error) {
	var raw struct {
		Num        FlexInt `json:"Num"`
		PresetList []struct {
			ID      FlexInt   `json:"ID"`
			Name    string    `json:"Name"`
			Pan     float64   `json:"Pan"`
			Tilt    float64   `json:"Tilt"`
			Zoom    float64   `json:"Zoom"`
			Enabled *FlexBool `json:"Enabled"`
		} `json:"PresetList"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/PTZ/Presets", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]PTZPreset, 0, len(raw.PresetList))
	for i, p := range raw.PresetList {
		id := int(p.ID)
		if id <= 0 {
			id = i + 1
		}
		en := true
		if p.Enabled != nil {
			en = bool(*p.Enabled)
		}
		out = append(out, PTZPreset{
			ID:      id,
			Name:    strings.TrimSpace(p.Name),
			Pan:     p.Pan,
			Tilt:    p.Tilt,
			Zoom:    p.Zoom,
			Enabled: en,
		})
	}
	return out, nil
}

func (c *Client) SetPTZPreset(ctx context.Context, ch0, presetID int, name string) error {
	if presetID < 1 || presetID > 255 {
		return fmt.Errorf("uniview SetPTZPreset: preset id %d out of range [1..255]: %w", presetID, ErrInvalidParam)
	}
	if strings.TrimSpace(name) == "" {
		name = fmt.Sprintf("Preset %d", presetID)
	}
	payload := map[string]any{
		"ID":   presetID,
		"Name": strings.TrimSpace(name),
	}
	suffix := fmt.Sprintf("/PTZ/Presets/%d", presetID)
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, suffix, payload, nil)
	if err != nil && errors.Is(err, ErrUnsupported) {
		_, err = c.doChannelJSON(ctx, http.MethodPut, ch0, "/PTZ/Presets", payload, nil)
	}
	return err
}

func (c *Client) DeletePTZPreset(ctx context.Context, ch0, presetID int) error {
	if presetID < 1 || presetID > 255 {
		return fmt.Errorf("uniview DeletePTZPreset: preset id %d out of range [1..255]: %w", presetID, ErrInvalidParam)
	}
	suffix := fmt.Sprintf("/PTZ/Presets/%d", presetID)
	_, err := c.doChannelJSON(ctx, http.MethodDelete, ch0, suffix, nil, nil)
	return err
}

// GetAutoTracking queries GET /LAPI/V1.0/Channels/<id>/PTZ/AutoTracking (PTZ domes only).
func (c *Client) GetAutoTracking(ctx context.Context, ch0 int) (bool, error) {
	var raw struct {
		Enabled FlexBool `json:"Enabled"`
	}
	if _, err := c.doChannelJSON(ctx, http.MethodGet, ch0, "/PTZ/AutoTracking", nil, &raw); err != nil {
		return false, err
	}
	return bool(raw.Enabled), nil
}

// SetAutoTracking writes PUT /LAPI/V1.0/Channels/<id>/PTZ/AutoTracking.
func (c *Client) SetAutoTracking(ctx context.Context, ch0 int, enabled bool) error {
	_, err := c.doChannelJSON(ctx, http.MethodPut, ch0, "/PTZ/AutoTracking", map[string]any{"Enabled": enabled}, nil)
	return err
}

// ============================================================================
// Parsing helpers
// ============================================================================

func parseClockHM(s string) (int, int, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) < 2 {
		return 0, 0, false
	}
	h, e1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	m, e2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if e1 != nil || e2 != nil || h < 0 || h > 24 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

func parseLAPIRecordTime(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 100000000 {
		return time.Unix(n, 0).UTC(), true
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006/01/02 15:04:05",
	} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
