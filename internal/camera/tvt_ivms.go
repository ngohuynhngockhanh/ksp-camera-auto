package camera

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
)

// Compile-time interface conformance checks for all 12 shared iVMS/SmartPSS
// interfaces from camera_ivms_types.go on *tvtCamera.
var (
	_ RecordScheduleManager  = (*tvtCamera)(nil)
	_ StorageWorkModeManager = (*tvtCamera)(nil)
	_ HikAudioManager        = (*tvtCamera)(nil)
	_ OSDConfigManager       = (*tvtCamera)(nil)
	_ PrivacyMaskManager     = (*tvtCamera)(nil)
	_ MotionManager          = (*tvtCamera)(nil)
	_ ExceptionManager       = (*tvtCamera)(nil)
	_ EzvizCloudManager      = (*tvtCamera)(nil)
	_ NetworkAdvancedManager = (*tvtCamera)(nil)
	_ SecurityManager        = (*tvtCamera)(nil)
	_ ZoneDSTManager         = (*tvtCamera)(nil)
	_ CapabilitiesManager    = (*tvtCamera)(nil)
)

const (
	tvtCanonCanvasW    = 704
	tvtCanonCanvasH    = 576
	tvtCanonMotionRows = 18
	tvtCanonMotionCols = 22
	tvtMaxPrivacyZones = 4
)

var tvtDefaultAudioCodecs = []string{"G.711U", "G.711A", "AAC"}

var tvtWeekDayNames = [7]string{
	"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday",
}

// ============================================================================
// 1. RecordScheduleManager & 2. StorageWorkModeManager
// ============================================================================

func parseTVTWeekdayIndex(day string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(day)) {
	case "monday", "mon", "0":
		return 0, true
	case "tuesday", "tue", "1":
		return 1, true
	case "wednesday", "wed", "2":
		return 2, true
	case "thursday", "thu", "3":
		return 3, true
	case "friday", "fri", "4":
		return 4, true
	case "saturday", "sat", "5":
		return 5, true
	case "sunday", "sun", "6":
		return 6, true
	default:
		return 0, false
	}
}

func parseTVTHM(s string) (h, m int, ok bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) < 2 {
		return 0, 0, false
	}
	hh, e1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	mm, e2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if e1 != nil || e2 != nil || hh < 0 || hh > 24 || mm < 0 || mm > 59 {
		return 0, 0, false
	}
	return hh, mm, true
}

func isTVTFullDaySeg(seg RecordSegmentInfo) bool {
	return seg.StartH == 0 && seg.StartM == 0 && (seg.StopH == 24 || (seg.StopH == 23 && seg.StopM == 59))
}

func tvtScheduleToDaysAndMode(chCfg *tvt.RecordScheduleChannelXML, tmplByID map[string]tvt.ScheduleTemplateXML) (days []RecordDayInfo, mode string, enabled bool) {
	days = make([]RecordDayInfo, 7)
	for d := 0; d < 7; d++ {
		days[d] = RecordDayInfo{Day: d, Segments: []RecordSegmentInfo{}}
	}
	if chCfg == nil {
		return days, "off", false
	}

	hasContID := strings.TrimSpace(chCfg.ScheduleRecID) != "" && !strings.EqualFold(chCfg.ScheduleRecID, "none") && chCfg.ScheduleRecID != "0"
	eventID := strings.TrimSpace(chCfg.MotionRecID)
	if eventID == "" || strings.EqualFold(eventID, "none") || eventID == "0" {
		eventID = strings.TrimSpace(chCfg.IntelligentRecID)
	}
	if eventID == "" || strings.EqualFold(eventID, "none") || eventID == "0" {
		eventID = strings.TrimSpace(chCfg.AlarmRecID)
	}
	hasEventID := eventID != "" && !strings.EqualFold(eventID, "none") && eventID != "0"

	addTemplate := func(id string, recType int) bool {
		tmpl, ok := tmplByID[id]
		if !ok || len(tmpl.Days) == 0 {
			return false
		}
		added := false
		for _, td := range tmpl.Days {
			idx, valid := parseTVTWeekdayIndex(td.Day)
			if !valid {
				continue
			}
			for _, seg := range td.Segments {
				sh, sm, ok1 := parseTVTHM(seg.Start)
				eh, em, ok2 := parseTVTHM(seg.End)
				if !ok1 || !ok2 {
					continue
				}
				rseg := RecordSegmentInfo{StartH: sh, StartM: sm, StopH: eh, StopM: em, RecordType: recType}
				days[idx].Segments = append(days[idx].Segments, rseg)
				if isTVTFullDaySeg(rseg) {
					days[idx].AllDay = true
					days[idx].RecordType = recType
				}
				added = true
			}
		}
		return added
	}

	contAdded := false
	if hasContID {
		contAdded = addTemplate(chCfg.ScheduleRecID, 0)
		if !contAdded {
			// Template details unavailable, represent active continuous link as 24x7.
			for d := 0; d < 7; d++ {
				days[d].AllDay = true
				days[d].RecordType = 0
				days[d].Segments = append(days[d].Segments, RecordSegmentInfo{StartH: 0, StartM: 0, StopH: 24, StopM: 0, RecordType: 0})
			}
			contAdded = true
		}
	}
	eventAdded := false
	if hasEventID {
		eventAdded = addTemplate(eventID, 1)
		if !eventAdded && !contAdded {
			for d := 0; d < 7; d++ {
				days[d].AllDay = true
				days[d].RecordType = 1
				days[d].Segments = append(days[d].Segments, RecordSegmentInfo{StartH: 0, StartM: 0, StopH: 24, StopM: 0, RecordType: 1})
			}
			eventAdded = true
		}
	}

	allCont := true
	allEvent := true
	anyActive := false
	for _, d := range days {
		if len(d.Segments) > 0 {
			anyActive = true
		}
		hasC, hasE := false, false
		for _, seg := range d.Segments {
			if isTVTFullDaySeg(seg) {
				if seg.RecordType == 0 {
					hasC = true
				} else {
					hasE = true
				}
			}
		}
		if !hasC {
			allCont = false
		}
		if !hasE {
			allEvent = false
		}
	}

	switch {
	case !anyActive:
		return days, "off", false
	case allCont:
		return days, "continuous", true
	case allEvent:
		return days, "event", true
	default:
		return days, "custom", true
	}
}

func (t *tvtCamera) GetRecordSchedule(ctx context.Context, channel int) (RecordScheduleInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}
	bundle, err := t.client.GetRecordScheduleXML(ctx)
	if err != nil {
		return RecordScheduleInfo{}, wrapTVTErr("GetRecordScheduleXML", err)
	}

	ch1 := ch + 1
	var chCfg *tvt.RecordScheduleChannelXML
	for i := range bundle.Channels {
		if bundle.Channels[i].Channel == ch1 {
			cp := bundle.Channels[i]
			chCfg = &cp
			break
		}
	}
	if chCfg == nil && len(bundle.Channels) > 0 && ch == 0 {
		cp := bundle.Channels[0]
		chCfg = &cp
	}

	tmplMap := make(map[string]tvt.ScheduleTemplateXML, len(bundle.Templates))
	for _, tmpl := range bundle.Templates {
		tmplMap[tmpl.ID] = tmpl
	}
	days, mode, enabled := tvtScheduleToDaysAndMode(chCfg, tmplMap)

	recycle := true
	streamType := 0
	var ws RecordWorkStateInfo
	ws.SignalOK = true

	if dist, derr := t.client.GetRecordDistributeInfo(ctx); derr == nil && dist != nil {
		recycle = dist.LoopRecSwitch
		ws.BitrateKbps = dist.UsedBitrateKbps
	}
	if statuses, serr := t.client.GetRecStatus(ctx); serr == nil {
		for _, st := range statuses {
			if st.Channel == ch1 {
				ws.Recording = strings.EqualFold(st.RecStatus, "on") || strings.EqualFold(st.RecStatus, "recording")
				if st.Quality > 0 {
					ws.BitrateKbps = st.Quality
				}
				break
			}
		}
	}
	if devs, serr := t.client.GetStorageInfo(ctx); serr == nil && len(devs) > 0 {
		var totalBytes, usedBytes int64
		hasErr := false
		for _, sd := range devs {
			if strings.Contains(strings.ToLower(sd.State), "error") || strings.Contains(strings.ToLower(sd.State), "bad") {
				hasErr = true
			}
			for _, p := range sd.Details {
				totalBytes += p.TotalBytes
				usedBytes += p.UsedBytes
				if p.IsError || p.IsNeedFormat {
					hasErr = true
				}
			}
		}
		ws.DiskVolumeMB = int(totalBytes / (1024 * 1024))
		if totalBytes >= usedBytes {
			ws.DiskFreeMB = int((totalBytes - usedBytes) / (1024 * 1024))
		}
		if hasErr {
			ws.DiskStatus = 2
		}
	}

	devName := t.device.Name
	if devName == "" {
		devName = t.device.Host
	}

	return RecordScheduleInfo{
		Enabled:       enabled,
		Mode:          mode,
		AudioRec:      true,
		RedundancyRec: false,
		PreRecord:     0,
		RecordDelay:   0,
		StreamType:    streamType,
		RecycleRecord: recycle,
		DeviceName:    devName,
		Quota:         RecordQuotaInfo{Supported: false},
		WorkState:     ws,
		Days:          days,
	}, nil
}

func (t *tvtCamera) SetRecordSchedule(ctx context.Context, channel int, req RecordScheduleUpdate) (RecordScheduleInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}
	if req.PreRecord != nil && (*req.PreRecord < 0 || *req.PreRecord > 300) {
		return RecordScheduleInfo{}, fmt.Errorf("preRecord %d out of range: %w", *req.PreRecord, ErrInvalidParam)
	}
	if req.RecordDelay != nil && (*req.RecordDelay < 0 || *req.RecordDelay > 6) {
		return RecordScheduleInfo{}, fmt.Errorf("recordDelay %d out of range [0..6]: %w", *req.RecordDelay, ErrInvalidParam)
	}
	if req.StreamType != nil && (*req.StreamType < 0 || *req.StreamType > 1) {
		return RecordScheduleInfo{}, fmt.Errorf("streamType %d out of range [0..1]: %w", *req.StreamType, ErrInvalidParam)
	}
	if req.PicRatio != nil && (*req.PicRatio < 0 || *req.PicRatio > 100) {
		return RecordScheduleInfo{}, fmt.Errorf("picRatio %d out of range [0..100]: %w", *req.PicRatio, ErrInvalidParam)
	}
	if req.RecRatio != nil && (*req.RecRatio < 0 || *req.RecRatio > 100) {
		return RecordScheduleInfo{}, fmt.Errorf("recRatio %d out of range [0..100]: %w", *req.RecRatio, ErrInvalidParam)
	}
	if req.Mode != nil {
		switch strings.ToLower(strings.TrimSpace(*req.Mode)) {
		case "continuous", "event", "off":
		default:
			return RecordScheduleInfo{}, fmt.Errorf("record mode %q must be continuous, event, or off: %w", *req.Mode, ErrInvalidParam)
		}
	}
	for _, day := range req.Days {
		if day.Day < 0 || day.Day > 6 {
			return RecordScheduleInfo{}, fmt.Errorf("day %d out of range [0..6]: %w", day.Day, ErrInvalidParam)
		}
	}

	bundle, err := t.client.GetRecordScheduleXML(ctx)
	if err != nil {
		return RecordScheduleInfo{}, wrapTVTErr("GetRecordScheduleXML", err)
	}
	ch1 := ch + 1
	chEntry := tvt.RecordScheduleChannelXML{
		ChannelID: t.client.ChannelID(ctx, ch),
		Channel:   ch1,
	}
	for _, c := range bundle.Channels {
		if c.Channel == ch1 {
			chEntry = c
			break
		}
	}

	// Select a template ID for 24x7 continuous / event / custom schedule edits.
	defaultTmplID := "24x7"
	if len(bundle.Templates) > 0 && bundle.Templates[0].ID != "" {
		defaultTmplID = bundle.Templates[0].ID
	}
	for _, tmpl := range bundle.Templates {
		if strings.Contains(strings.ToLower(tmpl.Name), "24") {
			defaultTmplID = tmpl.ID
			break
		}
	}

	var updatedChannels []tvt.RecordScheduleChannelXML
	var updatedTemplates []tvt.ScheduleTemplateXML

	if req.Mode != nil {
		switch strings.ToLower(strings.TrimSpace(*req.Mode)) {
		case "continuous":
			chEntry.ScheduleRecID = defaultTmplID
			chEntry.MotionRecID = ""
			chEntry.AlarmRecID = ""
		case "event":
			chEntry.ScheduleRecID = ""
			chEntry.MotionRecID = defaultTmplID
			chEntry.IntelligentRecID = defaultTmplID
		case "off":
			chEntry.ScheduleRecID = "none"
			chEntry.MotionRecID = "none"
			chEntry.AlarmRecID = "none"
			chEntry.IntelligentRecID = "none"
		}
		updatedChannels = []tvt.RecordScheduleChannelXML{chEntry}
	} else if req.Enabled != nil {
		if !*req.Enabled {
			chEntry.ScheduleRecID = "none"
			chEntry.MotionRecID = "none"
			chEntry.AlarmRecID = "none"
			chEntry.IntelligentRecID = "none"
		} else if chEntry.ScheduleRecID == "" || strings.EqualFold(chEntry.ScheduleRecID, "none") {
			chEntry.ScheduleRecID = defaultTmplID
		}
		updatedChannels = []tvt.RecordScheduleChannelXML{chEntry}
	}

	if len(req.Days) > 0 {
		tmplID := chEntry.ScheduleRecID
		if tmplID == "" || strings.EqualFold(tmplID, "none") {
			tmplID = defaultTmplID
			chEntry.ScheduleRecID = tmplID
			updatedChannels = []tvt.RecordScheduleChannelXML{chEntry}
		}
		xmlDays := make([]tvt.ScheduleDayXML, 0, len(req.Days))
		for _, d := range req.Days {
			dayXML := tvt.ScheduleDayXML{Day: tvtWeekDayNames[d.Day]}
			if d.AllDay {
				dayXML.Segments = []tvt.ScheduleSegmentXML{{Start: "00:00", End: "24:00"}}
			} else {
				for _, seg := range d.Segments {
					dayXML.Segments = append(dayXML.Segments, tvt.ScheduleSegmentXML{
						Start: fmt.Sprintf("%02d:%02d", seg.StartH, seg.StartM),
						End:   fmt.Sprintf("%02d:%02d", seg.StopH, seg.StopM),
					})
				}
			}
			xmlDays = append(xmlDays, dayXML)
		}
		updatedTemplates = []tvt.ScheduleTemplateXML{{ID: tmplID, Days: xmlDays}}
	}

	if len(updatedChannels) > 0 || len(updatedTemplates) > 0 {
		if err := t.client.SetRecordScheduleXML(ctx, updatedChannels, updatedTemplates); err != nil {
			return RecordScheduleInfo{}, wrapTVTErr("SetRecordScheduleXML", err)
		}
	}

	if req.RecycleRecord != nil || req.StreamType != nil {
		dist, derr := t.client.GetRecordDistributeInfo(ctx)
		if derr != nil {
			return RecordScheduleInfo{}, wrapTVTErr("GetRecordDistributeInfo", derr)
		}
		if req.RecycleRecord != nil {
			dist.LoopRecSwitch = *req.RecycleRecord
		}
		if req.StreamType != nil {
			dist.DoubleStreamRecSwitch = *req.StreamType == 1
		}
		if err := t.client.SetRecordDistributeInfo(ctx, *dist); err != nil {
			return RecordScheduleInfo{}, wrapTVTErr("SetRecordDistributeInfo", err)
		}
	}

	return t.GetRecordSchedule(ctx, channel)
}

func (t *tvtCamera) SetStorageProperty(ctx context.Context, hdNo int, attr int, recycle *bool) error {
	if hdNo < 0 {
		return fmt.Errorf("hdNo %d must be >= 0: %w", hdNo, ErrInvalidParam)
	}
	var prop string
	switch attr {
	case 0:
		prop = "read/write"
	case 1:
		prop = "redundant"
	case 2:
		prop = "read"
	default:
		return fmt.Errorf("attr %d must be 0 (ReadWrite), 1 (Redundant), or 2 (ReadOnly): %w", attr, ErrInvalidParam)
	}

	storage, err := t.client.GetStorageDevInfo(ctx)
	if err != nil {
		return wrapTVTErr("GetStorageDevInfo", err)
	}
	diskID := strconv.Itoa(hdNo + 1)
	if len(storage.Disks) > 0 {
		if hdNo < len(storage.Disks) {
			diskID = storage.Disks[hdNo].ID
		} else {
			diskID = storage.Disks[0].ID
		}
	}

	modeCfg, merr := t.client.GetDiskMode(ctx)
	if merr != nil {
		if errors.Is(merr, tvt.ErrAuthorityDenied) {
			return wrapTVTErr("GetDiskMode", merr)
		}
		modeCfg = &tvt.DiskModeConfig{DiskMode: "normal"}
	}
	found := false
	for i := range modeCfg.Disks {
		if modeCfg.Disks[i].ID == diskID {
			modeCfg.Disks[i].Property = prop
			found = true
			break
		}
	}
	if !found {
		modeCfg.Disks = append(modeCfg.Disks, tvt.DiskModeItem{ID: diskID, Property: prop})
	}
	if err := t.client.SetDiskMode(ctx, *modeCfg); err != nil {
		return wrapTVTErr("SetDiskMode", err)
	}
	if recycle != nil {
		dist, derr := t.client.GetRecordDistributeInfo(ctx)
		if derr != nil {
			return wrapTVTErr("GetRecordDistributeInfo", derr)
		}
		dist.LoopRecSwitch = *recycle
		if err := t.client.SetRecordDistributeInfo(ctx, *dist); err != nil {
			return wrapTVTErr("SetRecordDistributeInfo", err)
		}
	}
	return nil
}

func (t *tvtCamera) SetStorageWorkMode(ctx context.Context, diskName, workMode string) error {
	diskName = strings.TrimSpace(diskName)
	if diskName == "" {
		return fmt.Errorf("disk name is required: %w", ErrInvalidParam)
	}
	var prop string
	switch strings.ToLower(strings.TrimSpace(workMode)) {
	case "readwrite", "read/write", "rw":
		prop = "read/write"
	case "readonly", "read", "ro":
		prop = "read"
	case "redundant", "redundancy":
		prop = "redundant"
	default:
		return fmt.Errorf("invalid workMode %q (want ReadWrite, ReadOnly, or Redundant): %w", workMode, ErrInvalidParam)
	}

	storage, err := t.client.GetStorageDevInfo(ctx)
	if err != nil {
		return wrapTVTErr("GetStorageDevInfo", err)
	}
	diskID := diskName
	for _, d := range storage.Disks {
		if d.ID == diskName || strings.EqualFold(d.Name, diskName) {
			diskID = d.ID
			break
		}
	}

	modeCfg, merr := t.client.GetDiskMode(ctx)
	if merr != nil {
		if errors.Is(merr, tvt.ErrAuthorityDenied) {
			return wrapTVTErr("GetDiskMode", merr)
		}
		modeCfg = &tvt.DiskModeConfig{DiskMode: "normal"}
	}
	found := false
	for i := range modeCfg.Disks {
		if modeCfg.Disks[i].ID == diskID {
			modeCfg.Disks[i].Property = prop
			found = true
			break
		}
	}
	if !found {
		modeCfg.Disks = append(modeCfg.Disks, tvt.DiskModeItem{ID: diskID, Property: prop})
	}
	return wrapTVTErr("SetDiskMode", t.client.SetDiskMode(ctx, *modeCfg))
}

// ============================================================================
// 3. HikAudioManager (Dual-Plane: XML AudioStreamConfig / ONVIF AudioEncoder)
// ============================================================================

func normalizeTVTAudioCodecDisplay(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "G711A", "G.711A", "PCMA":
		return "G.711A"
	case "G711U", "G.711U", "PCMU", "G711", "G.711":
		return "G.711U"
	case "AAC", "MPEG4-GENERIC":
		return "AAC"
	default:
		return strings.TrimSpace(raw)
	}
}

func denormTVTAudioCodecXML(raw string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "G711A", "G.711A", "PCMA":
		return "G711A", true
	case "G711U", "G.711U", "PCMU", "G711", "G.711":
		return "G711U", true
	case "AAC", "MPEG4-GENERIC":
		return "AAC", true
	default:
		return "", false
	}
}

func (t *tvtCamera) GetHikAudio(ctx context.Context, channel int) (HikAudioConfig, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	if !t.client.IsONVIFOnly() {
		aud, xerr := t.client.GetAudioStreamConfig(ctx, ch)
		if xerr == nil {
			codec := normalizeTVTAudioCodecDisplay(aud.AudioEncode)
			if codec == "" {
				codec = "G.711U"
			}
			micType := 0
			inputType := "Mic"
			micVol := aud.MicInVolume
			if strings.EqualFold(aud.AudioInput, "LIN") || strings.EqualFold(aud.AudioInput, "LineIn") {
				micType = 1
				inputType = "LineIn"
				if aud.LinInVolume > 0 {
					micVol = aud.LinInVolume
				}
			}
			denoise := aud.DenoiseSwitch
			return HikAudioConfig{
				Vendor:               "tvt",
				MainAudioEnabled:     aud.AudioInSwitch,
				MainAudioCodec:       codec,
				SubAudioEnabled:      aud.AudioInSwitch,
				SubAudioCodec:        codec,
				MicInputType:         micType,
				MicVolume:            micVol,
				NoiseFilter:          aud.DenoiseSwitch,
				SpeakerVolume:        aud.AudioOutVolume,
				TalkCodec:            codec,
				AlarmSoundMode:       -1,
				SupportedAudioCodecs: append([]string(nil), tvtDefaultAudioCodecs...),
				NoiseReduction:       &denoise,
				InputType:            inputType,
			}, nil
		}
		if !t.client.IsONVIFOnly() {
			return HikAudioConfig{}, wrapTVTErr("GetAudioStreamConfig", xerr)
		}
	}

	// Plane 2: ONVIF Media2 AudioEncoderConfiguration + Options.
	acfg, oerr := t.client.GetAudioEncoderONVIF(ctx, ch)
	if oerr != nil {
		return HikAudioConfig{}, wrapTVTErr("GetAudioEncoderONVIF", oerr)
	}
	codec := normalizeTVTAudioCodecDisplay(acfg.Encoding)
	if codec == "" {
		codec = "G.711U"
	}
	supported := make([]string, 0, 3)
	seen := make(map[string]bool)
	if opts, err := t.client.GetAudioEncoderOptionsONVIF(ctx, ch); err == nil {
		for _, o := range opts {
			c := normalizeTVTAudioCodecDisplay(o.Encoding)
			if c != "" && !seen[c] {
				seen[c] = true
				supported = append(supported, c)
			}
		}
	}
	if len(supported) == 0 {
		supported = []string{"G.711U", "G.711A"}
	}
	return HikAudioConfig{
		Vendor:               "tvt",
		MainAudioEnabled:     acfg.Encoding != "",
		MainAudioCodec:       codec,
		SubAudioEnabled:      acfg.Encoding != "",
		SubAudioCodec:        codec,
		MicInputType:         0,
		MicVolume:            0,
		SpeakerVolume:        0,
		TalkCodec:            codec,
		AlarmSoundMode:       -1,
		SupportedAudioCodecs: supported,
	}, nil
}

func (t *tvtCamera) SetHikAudio(ctx context.Context, channel int, req HikAudioUpdate) (HikAudioConfig, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	if req.MicVolume != nil && (*req.MicVolume < 0 || *req.MicVolume > 100) {
		return HikAudioConfig{}, fmt.Errorf("micVolume %d out of range [0..100]: %w", *req.MicVolume, ErrInvalidParam)
	}
	if req.SpeakerVolume != nil && (*req.SpeakerVolume < 0 || *req.SpeakerVolume > 100) {
		return HikAudioConfig{}, fmt.Errorf("speakerVolume %d out of range [0..100]: %w", *req.SpeakerVolume, ErrInvalidParam)
	}
	if req.MicInputType != nil && *req.MicInputType != 0 && *req.MicInputType != 1 {
		return HikAudioConfig{}, fmt.Errorf("micInputType %d must be 0 (Mic) or 1 (LineIn): %w", *req.MicInputType, ErrInvalidParam)
	}
	var wantCodecXML string
	var wantCodecDisplay string
	if req.MainAudioCodec != nil && strings.TrimSpace(*req.MainAudioCodec) != "" {
		c, ok := denormTVTAudioCodecXML(*req.MainAudioCodec)
		if !ok {
			return HikAudioConfig{}, fmt.Errorf("unsupported audio codec %q: %w", *req.MainAudioCodec, ErrInvalidParam)
		}
		wantCodecXML = c
		wantCodecDisplay = normalizeTVTAudioCodecDisplay(c)
	} else if req.SubAudioCodec != nil && strings.TrimSpace(*req.SubAudioCodec) != "" {
		c, ok := denormTVTAudioCodecXML(*req.SubAudioCodec)
		if !ok {
			return HikAudioConfig{}, fmt.Errorf("unsupported audio codec %q: %w", *req.SubAudioCodec, ErrInvalidParam)
		}
		wantCodecXML = c
		wantCodecDisplay = normalizeTVTAudioCodecDisplay(c)
	}
	var wantInputXML string
	if req.InputType != nil {
		switch strings.ToLower(strings.TrimSpace(*req.InputType)) {
		case "mic", "micin", "mic-in":
			wantInputXML = "MIC"
		case "lin", "linein", "line-in", "line":
			wantInputXML = "LIN"
		default:
			return HikAudioConfig{}, fmt.Errorf("inputType %q must be Mic or LineIn: %w", *req.InputType, ErrInvalidParam)
		}
	} else if req.MicInputType != nil {
		if *req.MicInputType == 1 {
			wantInputXML = "LIN"
		} else {
			wantInputXML = "MIC"
		}
	}

	if !t.client.IsONVIFOnly() {
		cur, xerr := t.client.GetAudioStreamConfig(ctx, ch)
		if xerr == nil {
			if req.MainAudioEnabled != nil {
				cur.AudioInSwitch = *req.MainAudioEnabled
			} else if req.SubAudioEnabled != nil {
				cur.AudioInSwitch = *req.SubAudioEnabled
			}
			if wantCodecXML != "" {
				cur.AudioEncode = wantCodecXML
			}
			if wantInputXML != "" {
				cur.AudioInput = wantInputXML
			}
			if req.MicVolume != nil {
				if strings.EqualFold(cur.AudioInput, "LIN") {
					cur.LinInVolume = *req.MicVolume
				} else {
					cur.MicInVolume = *req.MicVolume
				}
			}
			if req.SpeakerVolume != nil {
				cur.AudioOutVolume = *req.SpeakerVolume
			}
			if req.NoiseReduction != nil {
				cur.DenoiseSwitch = *req.NoiseReduction
			} else if req.NoiseFilter != nil {
				cur.DenoiseSwitch = *req.NoiseFilter
			}
			if err := t.client.SetAudioStreamConfig(ctx, ch, *cur); err != nil {
				return HikAudioConfig{}, wrapTVTErr("SetAudioStreamConfig", err)
			}
			return t.GetHikAudio(ctx, channel)
		}
		if !t.client.IsONVIFOnly() {
			return HikAudioConfig{}, wrapTVTErr("GetAudioStreamConfig", xerr)
		}
	}

	// Plane 2: ONVIF Media2 SetAudioEncoderConfiguration supports codec updates.
	if wantCodecDisplay == "" {
		return HikAudioConfig{}, fmt.Errorf("tvt SetHikAudio: mic/speaker/volume controls require NVMS-9000 XML admin access: %w", ErrAuthorityDenied)
	}
	if err := t.client.SetAudioEncoderONVIF(ctx, ch, tvt.ONVIFAudioEncoderUpdate{
		Encoding: &wantCodecDisplay,
	}); err != nil {
		return HikAudioConfig{}, wrapTVTErr("SetAudioEncoderONVIF", err)
	}
	return t.GetHikAudio(ctx, channel)
}

// ============================================================================
// 4. OSDConfigManager (Dual-Plane: XML OSD+WaterMark+Logo / ONVIF OSD incl. Ch16/Ch04)
// ============================================================================

func parseTVTDateFormatCode(df string) int {
	low := strings.ToLower(strings.TrimSpace(df))
	switch {
	case strings.Contains(low, "month-day-year") || strings.HasPrefix(low, "mm-dd-yyyy"):
		return 1
	case strings.Contains(low, "day-month-year") || strings.HasPrefix(low, "dd-mm-yyyy"):
		return 4
	case strings.Contains(low, "day/month/year") || strings.HasPrefix(low, "dd/mm/yyyy"):
		return 5
	case strings.Contains(low, "month/day/year") || strings.HasPrefix(low, "mm/dd/yyyy"):
		return 6
	case strings.Contains(low, "year/month/day") || strings.HasPrefix(low, "yyyy/mm/dd"):
		return 7
	default:
		return 0
	}
}

func formatTVTDateFormatString(osdType int) string {
	switch osdType {
	case 1:
		return "MM-dd-yyyy"
	case 4:
		return "dd-MM-yyyy"
	case 5:
		return "dd/MM/yyyy"
	case 6:
		return "MM/dd/yyyy"
	case 7:
		return "yyyy/MM/dd"
	default:
		return "yyyy-MM-dd"
	}
}

func onvifPosToCanon(x, y float64) (int, int) {
	cx := int(math.Round((x + 1.0) * 0.5 * float64(tvtCanonCanvasW)))
	cy := int(math.Round((1.0 - y) * 0.5 * float64(tvtCanonCanvasH)))
	return clampIntRange(cx, 0, tvtCanonCanvasW), clampIntRange(cy, 0, tvtCanonCanvasH)
}

func canonPosToONVIF(x, y int) (float64, float64) {
	ox := (float64(clampIntRange(x, 0, tvtCanonCanvasW))/float64(tvtCanonCanvasW))*2.0 - 1.0
	oy := 1.0 - (float64(clampIntRange(y, 0, tvtCanonCanvasH))/float64(tvtCanonCanvasH))*2.0
	return math.Round(ox*1000) / 1000, math.Round(oy*1000) / 1000
}

func (t *tvtCamera) GetOSDConfig(ctx context.Context, channel int) (OSDConfigInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	if !t.client.IsONVIFOnly() {
		osd, xerr := t.client.GetChlOSD(ctx, ch)
		if xerr == nil {
			wmOn := osd.WatermarkSwitch
			wmText := osd.WatermarkText
			if wm, werr := t.client.GetChlWaterMark(ctx, ch); werr == nil && wm != nil {
				wmOn = wm.Switch
				wmText = wm.Text
			}
			logoInfo := LogoOverlayInfo{Supported: false}
			if logo, lerr := t.client.GetChlLogo(ctx, ch); lerr == nil && logo != nil {
				logoInfo = LogoOverlayInfo{
					Supported: true,
					Enabled:   logo.Switch,
					X:         logo.X,
					Y:         logo.Y,
				}
			}
			hour12 := strings.Contains(strings.ToLower(osd.TimeFormat), "12") || strings.Contains(osd.TimeFormat, "hh:")
			return OSDConfigInfo{
				ChannelName:        osd.Name,
				ShowName:           osd.NameSwitch,
				NameX:              osd.NameX,
				NameY:              osd.NameY,
				ShowDateTime:       osd.TimeSwitch,
				OSDX:               osd.TimeX,
				OSDY:               osd.TimeY,
				OSDType:            parseTVTDateFormatCode(osd.DateFormat),
				Hour12:             hour12,
				OSDAttrib:          4,
				LogoOverlay:        logoInfo,
				WatermarkSupported: true,
				WatermarkEnabled:   &wmOn,
				WatermarkText:      wmText,
				TimeFormat:         strings.TrimSpace(osd.DateFormat + " " + osd.TimeFormat),
			}, nil
		}
		if !t.client.IsONVIFOnly() {
			return OSDConfigInfo{}, wrapTVTErr("GetChlOSD", xerr)
		}
	}

	// Plane 2: ONVIF Media2 GetChannelOSDONVIF (works across ALL channels 1..N incl. Ch16 & Ch04).
	chOSD, oerr := t.client.GetChannelOSDONVIF(ctx, ch)
	if oerr != nil {
		return OSDConfigInfo{}, wrapTVTErr("GetChannelOSDONVIF", oerr)
	}
	info := OSDConfigInfo{
		OSDAttrib:          4,
		LogoOverlay:        LogoOverlayInfo{Supported: false},
		WatermarkSupported: false,
	}
	if chOSD.Plain != nil {
		info.ChannelName = chOSD.Plain.PlainText
		info.ShowName = true
		info.NameX, info.NameY = onvifPosToCanon(chOSD.Plain.PosX, chOSD.Plain.PosY)
		info.FontSize = chOSD.Plain.FontSize
	}
	if chOSD.DateTime != nil {
		info.ShowDateTime = true
		info.OSDX, info.OSDY = onvifPosToCanon(chOSD.DateTime.PosX, chOSD.DateTime.PosY)
		info.OSDType = parseTVTDateFormatCode(chOSD.DateTime.DateFormat)
		info.Hour12 = strings.Contains(chOSD.DateTime.TimeFormat, "hh:") || strings.Contains(strings.ToLower(chOSD.DateTime.TimeFormat), "tt")
		info.TimeFormat = strings.TrimSpace(chOSD.DateTime.DateFormat + " " + chOSD.DateTime.TimeFormat)
		if info.FontSize == 0 {
			info.FontSize = chOSD.DateTime.FontSize
		}
	}
	return info, nil
}

func (t *tvtCamera) SetOSDConfig(ctx context.Context, channel int, req OSDConfigUpdate) (OSDConfigInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	for _, pair := range []struct {
		name string
		val  *int
	}{
		{"nameX", req.NameX}, {"nameY", req.NameY}, {"osdX", req.OSDX}, {"osdY", req.OSDY},
	} {
		if pair.val != nil && *pair.val < 0 {
			return OSDConfigInfo{}, fmt.Errorf("%s %d must be >= 0: %w", pair.name, *pair.val, ErrInvalidParam)
		}
	}
	if req.OSDType != nil && (*req.OSDType < 0 || *req.OSDType > 7) {
		return OSDConfigInfo{}, fmt.Errorf("osdType %d out of range [0..7]: %w", *req.OSDType, ErrInvalidParam)
	}
	if req.OSDAttrib != nil && (*req.OSDAttrib < 1 || *req.OSDAttrib > 4) {
		return OSDConfigInfo{}, fmt.Errorf("osdAttrib %d out of range [1..4]: %w", *req.OSDAttrib, ErrInvalidParam)
	}

	if !t.client.IsONVIFOnly() {
		cur, xerr := t.client.GetChlOSD(ctx, ch)
		if xerr == nil {
			osdDirty := req.ChannelName != nil || req.ShowName != nil || req.NameX != nil || req.NameY != nil ||
				req.ShowDateTime != nil || req.OSDX != nil || req.OSDY != nil || req.OSDType != nil || req.Hour12 != nil || req.TimeFormat != nil
			if osdDirty {
				if req.ChannelName != nil {
					cur.Name = *req.ChannelName
				}
				if req.ShowName != nil {
					cur.NameSwitch = *req.ShowName
				}
				if req.NameX != nil {
					cur.NameX = *req.NameX
				}
				if req.NameY != nil {
					cur.NameY = *req.NameY
				}
				if req.ShowDateTime != nil {
					cur.TimeSwitch = *req.ShowDateTime
				}
				if req.OSDX != nil {
					cur.TimeX = *req.OSDX
				}
				if req.OSDY != nil {
					cur.TimeY = *req.OSDY
				}
				if req.OSDType != nil {
					cur.DateFormat = formatTVTDateFormatString(*req.OSDType)
				}
				if req.Hour12 != nil {
					if *req.Hour12 {
						cur.TimeFormat = "12"
					} else {
						cur.TimeFormat = "24"
					}
				}
				if req.TimeFormat != nil && strings.TrimSpace(*req.TimeFormat) != "" {
					parts := strings.Fields(strings.TrimSpace(*req.TimeFormat))
					if len(parts) >= 1 {
						cur.DateFormat = parts[0]
					}
					if len(parts) >= 2 {
						cur.TimeFormat = parts[1]
					}
				}
				if err := t.client.SetChlOSD(ctx, ch, *cur); err != nil {
					return OSDConfigInfo{}, wrapTVTErr("SetChlOSD", err)
				}
			}
			if req.WatermarkEnabled != nil || req.WatermarkText != nil {
				wm, werr := t.client.GetChlWaterMark(ctx, ch)
				if werr != nil || wm == nil {
					wm = &tvt.ChlWaterMarkConfig{Switch: cur.WatermarkSwitch, Text: cur.WatermarkText}
				}
				if req.WatermarkEnabled != nil {
					wm.Switch = *req.WatermarkEnabled
				}
				if req.WatermarkText != nil {
					wm.Text = *req.WatermarkText
				}
				if err := t.client.SetChlWaterMark(ctx, ch, *wm); err != nil {
					return OSDConfigInfo{}, wrapTVTErr("SetChlWaterMark", err)
				}
			}
			if req.LogoOverlayEnabled != nil {
				logo, lerr := t.client.GetChlLogo(ctx, ch)
				if lerr != nil || logo == nil {
					logo = &tvt.ChlLogoConfig{Opacity: 50}
				}
				logo.Switch = *req.LogoOverlayEnabled
				if err := t.client.SetChlLogo(ctx, ch, *logo); err != nil {
					return OSDConfigInfo{}, wrapTVTErr("SetChlLogo", err)
				}
			}
			return t.GetOSDConfig(ctx, channel)
		}
		if !t.client.IsONVIFOnly() {
			return OSDConfigInfo{}, wrapTVTErr("GetChlOSD", xerr)
		}
	}

	// Plane 2: ONVIF Media2 SetOSDONVIF (works across ALL channels incl. Ch16 & Ch04).
	hasONVIFFields := req.ChannelName != nil || req.NameX != nil || req.NameY != nil ||
		req.OSDX != nil || req.OSDY != nil || req.OSDType != nil || req.Hour12 != nil ||
		req.TimeFormat != nil || req.FontSize != nil
	if !hasONVIFFields && (req.WatermarkEnabled != nil || req.WatermarkText != nil || req.LogoOverlayEnabled != nil) {
		return OSDConfigInfo{}, fmt.Errorf("tvt SetOSDConfig: watermark/logo requires NVMS-9000 XML admin access: %w", ErrAuthorityDenied)
	}
	var upd tvt.ONVIFOSDUpdate
	if req.ChannelName != nil {
		upd.PlainText = req.ChannelName
	}
	if req.NameX != nil || req.NameY != nil {
		custom := "Custom"
		upd.PlainPosType = &custom
		if req.NameX != nil {
			ox, _ := canonPosToONVIF(*req.NameX, 0)
			upd.PlainPosX = &ox
		}
		if req.NameY != nil {
			_, oy := canonPosToONVIF(0, *req.NameY)
			upd.PlainPosY = &oy
		}
	}
	if req.FontSize != nil && *req.FontSize > 0 {
		upd.PlainFontSize = req.FontSize
		upd.DateFontSize = req.FontSize
	}
	if req.OSDType != nil {
		df := formatTVTDateFormatString(*req.OSDType)
		upd.DateFormat = &df
	}
	if req.Hour12 != nil {
		tf := "HH:mm:ss"
		if *req.Hour12 {
			tf = "hh:mm:ss tt"
		}
		upd.TimeFormat = &tf
	}
	if req.TimeFormat != nil && strings.TrimSpace(*req.TimeFormat) != "" {
		parts := strings.Fields(strings.TrimSpace(*req.TimeFormat))
		if len(parts) >= 1 {
			df := parts[0]
			upd.DateFormat = &df
		}
		if len(parts) >= 2 {
			tf := strings.Join(parts[1:], " ")
			upd.TimeFormat = &tf
		}
	}
	if req.OSDX != nil || req.OSDY != nil {
		custom := "Custom"
		upd.DatePosType = &custom
		if req.OSDX != nil {
			fx, _ := canonPosToONVIF(*req.OSDX, 0)
			upd.DatePosX = &fx
		}
		if req.OSDY != nil {
			_, fy := canonPosToONVIF(0, *req.OSDY)
			upd.DatePosY = &fy
		}
	}
	if hasONVIFFields {
		if err := t.client.SetOSDONVIF(ctx, ch, upd); err != nil {
			return OSDConfigInfo{}, wrapTVTErr("SetOSDONVIF", err)
		}
	}
	return t.GetOSDConfig(ctx, channel)
}

// ============================================================================
// 5. PrivacyMaskManager (Plane 1 XML queryPrivacyMask/editPrivacyMask +
//    Plane 2 ONVIF Media2 GetMasks/CreateMask/ModifyMask/DeleteMask fallback)
// ============================================================================

const tvtNormPrivacyScale = 10000

func tvtDetectPrivacyCanvas(pm *tvt.PrivacyMaskXML) (int, int) {
	if pm != nil {
		if pm.CanvasW > 0 && pm.CanvasH > 0 {
			return pm.CanvasW, pm.CanvasH
		}
		for _, z := range pm.Zones {
			if z.X+z.Width > tvtCanonCanvasW || z.Y+z.Height > tvtCanonCanvasH {
				return tvtNormPrivacyScale, tvtNormPrivacyScale
			}
		}
	}
	return tvtCanonCanvasW, tvtCanonCanvasH
}

func scaleTVTRect(x, y, w, h, srcW, srcH, dstW, dstH int) (int, int, int, int) {
	if srcW <= 0 || srcH <= 0 || dstW <= 0 || dstH <= 0 {
		return x, y, w, h
	}
	if srcW == dstW && srcH == dstH {
		return x, y, w, h
	}
	scaleCoord := func(v, sMax, dMax int) int {
		return clampIntRange(int(math.Round(float64(clampIntRange(v, 0, sMax))*float64(dMax)/float64(sMax))), 0, dMax)
	}
	x1 := scaleCoord(x, srcW, dstW)
	y1 := scaleCoord(y, srcH, dstH)
	x2 := scaleCoord(x+w, srcW, dstW)
	y2 := scaleCoord(y+h, srcH, dstH)
	rw := x2 - x1
	rh := y2 - y1
	if rw <= 0 {
		rw = 1
		if x1+rw > dstW {
			x1 = dstW - 1
		}
	}
	if rh <= 0 {
		rh = 1
		if y1+rh > dstH {
			y1 = dstH - 1
		}
	}
	return x1, y1, rw, rh
}

func tvtONVIFMasksToConfig(masks []tvt.ONVIFMask, maxZones int) PrivacyMaskConfig {
	if maxZones <= 0 {
		maxZones = tvtMaxPrivacyZones
	}
	enabled := false
	for _, m := range masks {
		if m.Enabled {
			enabled = true
			break
		}
	}
	zones := make([]PrivacyMaskZone, 0, len(masks))
	for _, m := range masks {
		if enabled && !m.Enabled {
			continue
		}
		if len(m.Polygon) < 3 {
			continue
		}
		minX, maxX := m.Polygon[0].X, m.Polygon[0].X
		minY, maxY := m.Polygon[0].Y, m.Polygon[0].Y
		for _, pt := range m.Polygon[1:] {
			if pt.X < minX {
				minX = pt.X
			}
			if pt.X > maxX {
				maxX = pt.X
			}
			if pt.Y < minY {
				minY = pt.Y
			}
			if pt.Y > maxY {
				maxY = pt.Y
			}
		}
		if maxX <= minX || maxY <= minY {
			continue
		}
		// ONVIF Media2: X runs -1..+1 (left->right), Y runs +1..-1 (TOP->BOTTOM).
		x1, y1 := onvifPosToCanon(minX, maxY) // top-left
		x2, y2 := onvifPosToCanon(maxX, minY) // bottom-right
		w, h := x2-x1, y2-y1
		if w <= 0 {
			w = 1
			if x1+w > tvtCanonCanvasW {
				x1 = tvtCanonCanvasW - 1
			}
		}
		if h <= 0 {
			h = 1
			if y1+h > tvtCanonCanvasH {
				y1 = tvtCanonCanvasH - 1
			}
		}
		zones = append(zones, PrivacyMaskZone{X: x1, Y: y1, W: w, H: h})
	}
	return PrivacyMaskConfig{
		Enabled:  enabled,
		MaxZones: maxZones,
		CanvasW:  tvtCanonCanvasW,
		CanvasH:  tvtCanonCanvasH,
		Zones:    zones,
	}
}

func tvtZoneToONVIFPolygon(z PrivacyMaskZone) []tvt.ONVIFMaskPoint {
	x1, yTop := canonPosToONVIF(z.X, z.Y)
	x2, yBot := canonPosToONVIF(z.X+z.W, z.Y+z.H)
	return []tvt.ONVIFMaskPoint{
		{X: x1, Y: yTop},
		{X: x2, Y: yTop},
		{X: x2, Y: yBot},
		{X: x1, Y: yBot},
	}
}

func (t *tvtCamera) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return PrivacyMaskConfig{}, wrapTVTErr("GetPrivacyMask", err)
	}
	if t.client.IsONVIFOnly() {
		if supported, maxMasks := t.client.Media2MaskSupportedONVIF(ctx); supported {
			masks, merr := t.client.GetMasksONVIF(ctx, ch)
			if merr != nil {
				return PrivacyMaskConfig{}, wrapTVTErr("GetMasksONVIF", merr)
			}
			return tvtONVIFMasksToConfig(masks, maxMasks), nil
		}
	}
	pm, err := t.client.GetPrivacyMask(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapTVTErr("GetPrivacyMask", err)
	}
	maxZones := pm.MaxCount
	if maxZones <= 0 {
		maxZones = tvtMaxPrivacyZones
	}
	devW, devH := tvtDetectPrivacyCanvas(pm)
	enabled := false
	for _, z := range pm.Zones {
		if z.Switch {
			enabled = true
			break
		}
	}
	zones := make([]PrivacyMaskZone, 0, len(pm.Zones))
	for _, z := range pm.Zones {
		if z.Width <= 0 || z.Height <= 0 {
			continue
		}
		if enabled && !z.Switch {
			continue
		}
		cx, cy, cw, chH := scaleTVTRect(z.X, z.Y, z.Width, z.Height, devW, devH, tvtCanonCanvasW, tvtCanonCanvasH)
		zones = append(zones, PrivacyMaskZone{X: cx, Y: cy, W: cw, H: chH})
	}
	return PrivacyMaskConfig{
		Enabled:  enabled,
		MaxZones: maxZones,
		CanvasW:  tvtCanonCanvasW,
		CanvasH:  tvtCanonCanvasH,
		Zones:    zones,
	}, nil
}

func (t *tvtCamera) SetPrivacyMask(ctx context.Context, channel int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return PrivacyMaskConfig{}, wrapTVTErr("SetPrivacyMask", err)
	}
	if t.client.IsONVIFOnly() {
		if supported, maxMasks := t.client.Media2MaskSupportedONVIF(ctx); supported {
			return t.setPrivacyMaskONVIF(ctx, channel, ch, maxMasks, req)
		}
	}
	cur, err := t.client.GetPrivacyMask(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapTVTErr("GetPrivacyMask", err)
	}
	maxZones := cur.MaxCount
	if maxZones <= 0 {
		maxZones = tvtMaxPrivacyZones
	}
	devW, devH := tvtDetectPrivacyCanvas(cur)
	nativeDevCoords := false
	if req.Zones != nil {
		if len(*req.Zones) > maxZones {
			return PrivacyMaskConfig{}, fmt.Errorf("too many privacy mask zones (%d > max %d): %w", len(*req.Zones), maxZones, ErrInvalidParam)
		}
		maxBoundW, maxBoundH := tvtCanonCanvasW, tvtCanonCanvasH
		if devW > maxBoundW {
			maxBoundW = devW
		}
		if devH > maxBoundH {
			maxBoundH = devH
		}
		for i, z := range *req.Zones {
			if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 || z.X+z.W > maxBoundW || z.Y+z.H > maxBoundH {
				return PrivacyMaskConfig{}, fmt.Errorf("invalid privacy mask zone %d (%+v): %w", i, z, ErrInvalidParam)
			}
			if z.X+z.W > tvtCanonCanvasW || z.Y+z.H > tvtCanonCanvasH {
				nativeDevCoords = true
			}
		}
	}

	curEnabled := false
	for _, z := range cur.Zones {
		if z.Switch {
			curEnabled = true
			break
		}
	}
	enabled := curEnabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	nextZones := make([]tvt.PrivacyMaskZoneXML, maxZones)
	for i := 0; i < maxZones; i++ {
		color := "black"
		if i < len(cur.Zones) && strings.TrimSpace(cur.Zones[i].Color) != "" {
			color = strings.TrimSpace(cur.Zones[i].Color)
		}
		nextZones[i] = tvt.PrivacyMaskZoneXML{Index: i + 1, Color: color}
	}
	if req.Zones != nil {
		for i, z := range *req.Zones {
			dx, dy, dw, dh := z.X, z.Y, z.W, z.H
			if !nativeDevCoords {
				dx, dy, dw, dh = scaleTVTRect(z.X, z.Y, z.W, z.H, tvtCanonCanvasW, tvtCanonCanvasH, devW, devH)
			}
			nextZones[i] = tvt.PrivacyMaskZoneXML{
				Index:  i + 1,
				Switch: enabled,
				X:      dx,
				Y:      dy,
				Width:  dw,
				Height: dh,
				Color:  nextZones[i].Color,
			}
		}
	} else {
		for i, z := range cur.Zones {
			if i >= maxZones {
				break
			}
			z.Index = i + 1
			if strings.TrimSpace(z.Color) == "" {
				z.Color = "black"
			}
			if z.Width > 0 && z.Height > 0 {
				z.Switch = enabled
			}
			nextZones[i] = z
		}
	}

	if err := t.client.SetPrivacyMask(ctx, ch, tvt.PrivacyMaskXML{
		ChannelID: cur.ChannelID,
		MaxCount:  maxZones,
		CanvasW:   devW,
		CanvasH:   devH,
		Zones:     nextZones,
	}); err != nil {
		return PrivacyMaskConfig{}, wrapTVTErr("SetPrivacyMask", err)
	}
	return t.GetPrivacyMask(ctx, channel)
}

func (t *tvtCamera) setPrivacyMaskONVIF(ctx context.Context, channel, ch, maxMasks int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	cur, err := t.client.GetMasksONVIF(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapTVTErr("GetMasksONVIF", err)
	}
	maxZones := maxMasks
	if maxZones <= 0 {
		maxZones = tvtMaxPrivacyZones
	}
	if req.Zones != nil {
		if len(*req.Zones) > maxZones {
			return PrivacyMaskConfig{}, fmt.Errorf("too many privacy mask zones (%d > max %d): %w", len(*req.Zones), maxZones, ErrInvalidParam)
		}
		for i, z := range *req.Zones {
			if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 || z.X+z.W > tvtCanonCanvasW || z.Y+z.H > tvtCanonCanvasH {
				return PrivacyMaskConfig{}, fmt.Errorf("invalid privacy mask zone %d (%+v): %w", i, z, ErrInvalidParam)
			}
		}
	}
	vscTok := t.client.ResolveVideoSourceConfigTokenONVIF(ctx, ch)
	enabled := false
	defaultType := "Color"
	for _, m := range cur {
		if m.Enabled {
			enabled = true
		}
		if defaultType == "Color" && strings.TrimSpace(m.Type) != "" {
			defaultType = strings.TrimSpace(m.Type)
		}
	}
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if req.Zones != nil {
		target := *req.Zones
		for i, z := range target {
			mType := defaultType
			if i < len(cur) && strings.TrimSpace(cur[i].Type) != "" {
				mType = strings.TrimSpace(cur[i].Type)
			}
			mask := tvt.ONVIFMask{
				ConfigurationToken: vscTok,
				Polygon:            tvtZoneToONVIFPolygon(z),
				Type:               mType,
				Enabled:            enabled,
			}
			if i < len(cur) {
				mask.Token = cur[i].Token
				if err := t.client.ModifyMaskONVIF(ctx, mask); err != nil {
					return PrivacyMaskConfig{}, wrapTVTErr("ModifyMaskONVIF", err)
				}
			} else {
				if _, err := t.client.CreateMaskONVIF(ctx, mask); err != nil {
					return PrivacyMaskConfig{}, wrapTVTErr("CreateMaskONVIF", err)
				}
			}
		}
		for i := len(target); i < len(cur); i++ {
			if err := t.client.DeleteMaskONVIF(ctx, cur[i].Token); err != nil {
				return PrivacyMaskConfig{}, wrapTVTErr("DeleteMaskONVIF", err)
			}
		}
	} else {
		for _, m := range cur {
			m.Enabled = enabled
			if strings.TrimSpace(m.ConfigurationToken) == "" {
				m.ConfigurationToken = vscTok
			}
			if strings.TrimSpace(m.Type) == "" {
				m.Type = defaultType
			}
			if err := t.client.ModifyMaskONVIF(ctx, m); err != nil {
				return PrivacyMaskConfig{}, wrapTVTErr("ModifyMaskONVIF", err)
			}
		}
	}
	return t.GetPrivacyMask(ctx, channel)
}

// ============================================================================
// 6. MotionManager (XML-only: queryMotion / editMotion)
// ============================================================================

func scaleTVTMotionGrid(src [][]bool, dstRows, dstCols int) [][]bool {
	dst := make([][]bool, dstRows)
	srcRows := len(src)
	if srcRows == 0 || len(src[0]) == 0 {
		for r := 0; r < dstRows; r++ {
			dst[r] = make([]bool, dstCols)
		}
		return dst
	}
	srcCols := len(src[0])
	for r := 0; r < dstRows; r++ {
		row := make([]bool, dstCols)
		sr := r * srcRows / dstRows
		if sr >= srcRows {
			sr = srcRows - 1
		}
		for c := 0; c < dstCols; c++ {
			sc := c * srcCols / dstCols
			if sc >= len(src[sr]) {
				sc = len(src[sr]) - 1
			}
			if sc >= 0 {
				row[c] = src[sr][sc]
			}
		}
		dst[r] = row
	}
	return dst
}

func parseTVTAreaRows(rows []string) [][]bool {
	if len(rows) == 0 {
		return nil
	}
	maxCols := 0
	for _, r := range rows {
		r = strings.TrimSpace(r)
		if len(r) > maxCols {
			maxCols = len(r)
		}
	}
	if maxCols == 0 {
		return nil
	}
	out := make([][]bool, len(rows))
	for i, r := range rows {
		r = strings.TrimSpace(r)
		row := make([]bool, maxCols)
		for j := 0; j < len(r) && j < maxCols; j++ {
			row[j] = r[j] == '1'
		}
		out[i] = row
	}
	return out
}

func formatTVTAreaRows(grid [][]bool) []string {
	out := make([]string, len(grid))
	for r, row := range grid {
		var b strings.Builder
		b.Grow(len(row))
		for _, cell := range row {
			if cell {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		out[r] = b.String()
	}
	return out
}

func (t *tvtCamera) GetMotionConfig(ctx context.Context, channel int) (MotionConfigInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	m, err := t.client.GetMotionXML(ctx, ch)
	if err != nil {
		return MotionConfigInfo{}, wrapTVTErr("GetMotionXML", err)
	}
	maxS := m.SensitivityMax
	if maxS <= 0 {
		maxS = 8
	}
	sens := clampIntRange(int(math.Round(float64(m.Sensitivity)*5.0/float64(maxS))), 0, 5)

	rawGrid := parseTVTAreaRows(m.AreaRows)
	var grid [][]bool
	if len(rawGrid) == 0 {
		grid = makeUniformMotionGrid(tvtCanonMotionRows, tvtCanonMotionCols, m.Switch)
	} else if len(rawGrid) == tvtCanonMotionRows && len(rawGrid[0]) == tvtCanonMotionCols {
		grid = rawGrid
	} else {
		grid = scaleTVTMotionGrid(rawGrid, tvtCanonMotionRows, tvtCanonMotionCols)
	}

	cellCount := 0
	for _, row := range grid {
		for _, cell := range row {
			if cell {
				cellCount++
			}
		}
	}
	sup := true
	return MotionConfigInfo{
		Enabled:        m.Switch,
		Sensitivity:    sens,
		FullScreen:     cellCount == tvtCanonMotionRows*tvtCanonMotionCols,
		Grid:           grid,
		CellCount:      cellCount,
		RecordTrigger:  len(m.Trigger.SysRec) > 0,
		NotifyCenter:   m.Trigger.PushSwitch,
		AudibleWarning: m.Trigger.BuzzerSwitch || m.Trigger.SysAudioSwitch,
		MonitorWarning: m.Trigger.PopVideoSwitch,
		EmailWarning:   m.Trigger.EmailSwitch,
		Schedule24x7:   true,
		Supported:      &sup,
	}, nil
}

func (t *tvtCamera) SetMotionConfig(ctx context.Context, channel int, req MotionConfigUpdate) (MotionConfigInfo, error) {
	ch, err := t.tvtChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	if req.Sensitivity != nil && (*req.Sensitivity < 0 || *req.Sensitivity > 5) {
		return MotionConfigInfo{}, fmt.Errorf("sensitivity %d out of range [0..5]: %w", *req.Sensitivity, ErrInvalidParam)
	}

	cur, err := t.client.GetMotionXML(ctx, ch)
	if err != nil {
		return MotionConfigInfo{}, wrapTVTErr("GetMotionXML", err)
	}
	maxS := cur.SensitivityMax
	if maxS <= 0 {
		maxS = 8
	}
	nativeRows, nativeCols := tvtCanonMotionRows, tvtCanonMotionCols
	if parsed := parseTVTAreaRows(cur.AreaRows); len(parsed) > 0 && len(parsed[0]) > 0 {
		nativeRows, nativeCols = len(parsed), len(parsed[0])
	}

	if req.Enabled != nil {
		cur.Switch = *req.Enabled
	}
	if req.Sensitivity != nil {
		rawSens := clampIntRange(int(math.Round(float64(*req.Sensitivity)*float64(maxS)/5.0)), 1, maxS)
		if *req.Sensitivity == 0 {
			rawSens = 1
		}
		cur.Sensitivity = rawSens
	}

	switch {
	case req.FullScreen != nil && *req.FullScreen:
		cur.AreaRows = formatTVTAreaRows(makeUniformMotionGrid(nativeRows, nativeCols, true))
	case req.Grid != nil:
		rows := len(req.Grid)
		if rows == 0 || len(req.Grid[0]) == 0 {
			return MotionConfigInfo{}, fmt.Errorf("motion grid must be non-empty: %w", ErrInvalidParam)
		}
		cols := len(req.Grid[0])
		for r, row := range req.Grid {
			if len(row) != cols {
				return MotionConfigInfo{}, fmt.Errorf("motion grid row %d has %d cols (want %d): %w", r, len(row), cols, ErrInvalidParam)
			}
		}
		if rows == nativeRows && cols == nativeCols {
			cur.AreaRows = formatTVTAreaRows(req.Grid)
		} else {
			cur.AreaRows = formatTVTAreaRows(scaleTVTMotionGrid(req.Grid, nativeRows, nativeCols))
		}
	case req.FullScreen != nil && !*req.FullScreen:
		cur.AreaRows = formatTVTAreaRows(makeUniformMotionGrid(nativeRows, nativeCols, false))
	}

	updateTrigger := req.RecordTrigger != nil || req.NotifyCenter != nil ||
		req.AudibleWarning != nil || req.MonitorWarning != nil || req.EmailWarning != nil
	if updateTrigger {
		if req.RecordTrigger != nil {
			if *req.RecordTrigger {
				if len(cur.Trigger.SysRec) == 0 {
					cur.Trigger.SysRec = []string{cur.ChannelID}
				}
			} else {
				cur.Trigger.SysRec = nil
			}
		}
		if req.NotifyCenter != nil {
			cur.Trigger.PushSwitch = *req.NotifyCenter
		}
		if req.AudibleWarning != nil {
			cur.Trigger.BuzzerSwitch = *req.AudibleWarning
		}
		if req.MonitorWarning != nil {
			cur.Trigger.PopVideoSwitch = *req.MonitorWarning
		}
		if req.EmailWarning != nil {
			cur.Trigger.EmailSwitch = *req.EmailWarning
		}
	}

	if err := t.client.SetMotionXML(ctx, ch, *cur, updateTrigger); err != nil {
		return MotionConfigInfo{}, wrapTVTErr("SetMotionXML", err)
	}
	return t.GetMotionConfig(ctx, channel)
}

// ============================================================================
// 7. ExceptionManager (XML-only: queryAbnormalTrigger / editAbnormalTrigger)
// ============================================================================

var tvtAbnormalToCanon = map[string]struct {
	key   string
	label string
}{
	"diskfull":      {key: "diskFull", label: "Ổ đầy"},
	"diskrwerror":   {key: "diskError", label: "Lỗi thẻ nhớ / ổ cứng"},
	"diskerror":     {key: "diskError", label: "Lỗi thẻ nhớ / ổ cứng"},
	"networkbreak":  {key: "nicBroken", label: "Mất kết nối mạng"},
	"nicbroken":     {key: "nicBroken", label: "Mất kết nối mạng"},
	"ipconflict":    {key: "ipConflict", label: "Trùng địa chỉ IP"},
	"illegalaccess": {key: "illAccess", label: "Đăng nhập trái phép"},
	"illaccess":     {key: "illAccess", label: "Đăng nhập trái phép"},
	"nodisk":        {key: "noDisk", label: "Không có ổ cứng"},
	"raidexception": {key: "raidException", label: "Lỗi RAID"},
}

var tvtCanonToAbnormal = map[string]string{
	"diskFull":      "diskFull",
	"diskError":     "diskRWError",
	"nicBroken":     "networkBreak",
	"ipConflict":    "ipConflict",
	"illAccess":     "illegalAccess",
	"noDisk":        "noDisk",
	"raidException": "raidException",
}

func (t *tvtCamera) GetExceptions(ctx context.Context) (ExceptionsConfig, error) {
	items, err := t.client.GetAbnormalTrigger(ctx)
	if err != nil {
		return ExceptionsConfig{}, wrapTVTErr("GetAbnormalTrigger", err)
	}
	out := make([]ExceptionItem, 0, len(items))
	for _, it := range items {
		key := it.AbnormalType
		label := it.AbnormalType
		if m, ok := tvtAbnormalToCanon[strings.ToLower(strings.TrimSpace(it.AbnormalType))]; ok {
			key = m.key
			label = m.label
		}
		out = append(out, ExceptionItem{
			Key:            key,
			Label:          label,
			MonitorWarning: it.PopVideoSwitch,
			AudibleWarning: it.BuzzerSwitch || it.SysAudioSwitch,
			NotifyCenter:   it.PushSwitch,
			AlarmOut:       len(it.TriggerAlarmOut) > 0,
			Email:          it.EmailSwitch,
		})
	}
	return ExceptionsConfig{Items: out}, nil
}

func (t *tvtCamera) SetExceptions(ctx context.Context, req ExceptionsUpdate) (ExceptionsConfig, error) {
	cur, err := t.client.GetAbnormalTrigger(ctx)
	if err != nil {
		return ExceptionsConfig{}, wrapTVTErr("GetAbnormalTrigger", err)
	}
	curByType := make(map[string]tvt.AbnormalTriggerItem, len(cur))
	for _, c := range cur {
		curByType[strings.ToLower(strings.TrimSpace(c.AbnormalType))] = c
	}

	next := make([]tvt.AbnormalTriggerItem, 0, len(req.Items))
	for i, it := range req.Items {
		abType, ok := tvtCanonToAbnormal[strings.TrimSpace(it.Key)]
		if !ok {
			if _, validRaw := tvtAbnormalToCanon[strings.ToLower(strings.TrimSpace(it.Key))]; validRaw {
				abType = strings.TrimSpace(it.Key)
			} else {
				return ExceptionsConfig{}, fmt.Errorf("exceptions item %d unknown key %q: %w", i, it.Key, ErrInvalidParam)
			}
		}
		existing := curByType[strings.ToLower(abType)]
		ao := existing.TriggerAlarmOut
		if it.AlarmOut {
			if len(ao) == 0 {
				ao = []string{"1"}
			}
		} else {
			ao = nil
		}
		next = append(next, tvt.AbnormalTriggerItem{
			AbnormalType:    abType,
			TriggerAlarmOut: ao,
			BuzzerSwitch:    it.AudibleWarning,
			EmailSwitch:     it.Email,
			PopVideoSwitch:  it.MonitorWarning,
			SysAudioSwitch:  existing.SysAudioSwitch && it.AudibleWarning,
			PushSwitch:      it.NotifyCenter,
		})
	}
	if err := t.client.SetAbnormalTrigger(ctx, next); err != nil {
		return ExceptionsConfig{}, wrapTVTErr("SetAbnormalTrigger", err)
	}
	return t.GetExceptions(ctx)
}

// ============================================================================
// 8. EzvizCloudManager (XML-only TVT P2P: CloudType="tvt_p2p", ZERO securityCode leak)
// ============================================================================

func (t *tvtCamera) GetEzvizCloud(ctx context.Context) (EzvizCloudInfo, error) {
	p2p, err := t.client.GetP2PCfg(ctx)
	if err != nil {
		return EzvizCloudInfo{}, wrapTVTErr("GetP2PCfg", err)
	}
	hasCode := false
	if sa, serr := t.client.GetSecurityAccess(ctx); serr == nil && sa != nil {
		hasCode = sa.HasSecurityCode
	}
	stLow := strings.ToLower(strings.TrimSpace(p2p.NATServerState))
	online := p2p.Switch && (stLow == "online" || stLow == "connected" || stLow == "success" || stLow == "ok")
	devStatus := 0
	if online {
		devStatus = 1
	}
	netMode := 1
	if strings.Contains(strings.ToUpper(p2p.NATServerType), "2") {
		netMode = 2
	}
	domain := p2p.NATServerType
	if domain == "" {
		domain = p2p.SerialNumber
	}
	return EzvizCloudInfo{
		Enabled:      p2p.Switch,
		Online:       online,
		DevStatus:    devStatus,
		Domain:       domain,
		NetMode:      netMode,
		EnableTiming: false,
		HasVerifCode: hasCode,
		CloudType:    "tvt_p2p",
	}, nil
}

func (t *tvtCamera) SetEzvizCloud(ctx context.Context, req EzvizCloudUpdate) (EzvizCloudInfo, error) {
	if req.CloudType != nil {
		ct := strings.ToLower(strings.TrimSpace(*req.CloudType))
		if ct != "" && ct != "tvt_p2p" {
			return EzvizCloudInfo{}, fmt.Errorf("cloudType %q unsupported on TVT (want tvt_p2p): %w", *req.CloudType, ErrInvalidParam)
		}
	}
	cur, err := t.client.GetP2PCfg(ctx)
	if err != nil {
		return EzvizCloudInfo{}, wrapTVTErr("GetP2PCfg", err)
	}
	dirtyP2P := false
	if req.Enabled != nil {
		cur.Switch = *req.Enabled
		dirtyP2P = true
	}
	if req.Domain != nil && strings.TrimSpace(*req.Domain) != "" {
		cur.NATServerType = strings.TrimSpace(*req.Domain)
		dirtyP2P = true
	}
	if dirtyP2P {
		if err := t.client.SetP2PCfg(ctx, *cur); err != nil {
			return EzvizCloudInfo{}, wrapTVTErr("SetP2PCfg", err)
		}
	}
	if req.VerifCode != nil && *req.VerifCode != "" {
		sa, serr := t.client.GetSecurityAccess(ctx)
		if serr != nil || sa == nil {
			sa = &tvt.SecurityAccessCfgXML{Switch: true}
		}
		sa.NewSecurityCode = *req.VerifCode
		if err := t.client.SetSecurityAccess(ctx, *sa); err != nil {
			return EzvizCloudInfo{}, wrapTVTErr("SetSecurityAccess", err)
		}
	}
	return t.GetEzvizCloud(ctx)
}

// ============================================================================
// 9. NetworkAdvancedManager (Dual-Plane: XML Ports+RTSP+API+UPnP+MTU / ONVIF Protocols+MTU)
// ============================================================================

func (t *tvtCamera) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedInfo, error) {
	if !t.client.IsONVIFOnly() {
		ports, xerr := t.client.GetNetPortCfg(ctx)
		if xerr == nil {
			info := NetworkAdvancedInfo{
				HTTPPort:                   ports.HTTPPort,
				HTTPSPort:                  ports.HTTPSPort,
				SDKPort:                    ports.NetPort,
				DVRIPPort:                  ports.NetPort,
				RTSPPort:                   tvt.DefaultRTSPPort,
				MTU:                        1500,
				RebootRequiredOnPortChange: true,
			}
			httpsEn := ports.HTTPSPort > 0
			info.HTTPSEnabled = &httpsEn
			webEn := ports.HTTPPort > 0
			info.WebEnabled = &webEn

			if rtspCfg, rerr := t.client.GetRTSPServer(ctx); rerr == nil && rtspCfg != nil {
				if rtspCfg.Port > 0 {
					info.RTSPPort = rtspCfg.Port
				}
				en := rtspCfg.Switch
				info.RTSPEnabled = &en
			}
			if apiCfg, aerr := t.client.GetApiServer(ctx); aerr == nil && apiCfg != nil {
				en := apiCfg.Switch
				info.WebEnabled = &en
			}
			if upnpCfg, uerr := t.client.GetUPnPCfg(ctx); uerr == nil && upnpCfg != nil {
				info.UPnPEnabled = upnpCfg.Switch
				info.NATEnabled = upnpCfg.Switch
				for _, p := range upnpCfg.Ports {
					info.UPnPMappings = append(info.UPnPMappings, UPnPPortMapping{
						ServiceName: p.PortType,
						Protocol:    "TCP",
						InnerPort:   p.InternalPort,
						OuterPort:   p.ExternalPort,
						Status:      p.Status,
					})
					st := strings.ToLower(strings.TrimSpace(p.Status))
					if st == "valid" || st == "active" || st == "success" || st == "ok" || st == "mapped" {
						info.UPnPWorking = true
					}
				}
			}
			if netCfg, nerr := t.client.GetNetCfgV2(ctx); nerr == nil && netCfg != nil {
				info.DefaultInterface = netCfg.DefaultNIC
				for _, n := range netCfg.NICs {
					if n.MTU > 0 && (info.DefaultInterface == "" || strings.EqualFold(n.ID, info.DefaultInterface)) {
						info.MTU = n.MTU
						if info.DefaultInterface == "" {
							info.DefaultInterface = n.ID
						}
						break
					}
				}
			}
			return info, nil
		}
		if !t.client.IsONVIFOnly() {
			return NetworkAdvancedInfo{}, wrapTVTErr("GetNetPortCfg", xerr)
		}
	}

	// Plane 2: ONVIF GetNetworkProtocols + GetNetworkInterfaces (MTU).
	protos, err := t.client.GetNetworkProtocolsONVIF(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, wrapTVTErr("GetNetworkProtocolsONVIF", err)
	}
	info := NetworkAdvancedInfo{
		HTTPPort:                   tvt.DefaultHTTPPort,
		RTSPPort:                   tvt.DefaultRTSPPort,
		MTU:                        1500,
		RebootRequiredOnPortChange: true,
		AuthorityLimited:           true,
	}
	for _, p := range protos {
		en := p.Enabled
		switch strings.ToUpper(strings.TrimSpace(p.Name)) {
		case "HTTP":
			if p.Port > 0 {
				info.HTTPPort = p.Port
			}
			info.WebEnabled = &en
		case "HTTPS":
			if p.Port > 0 {
				info.HTTPSPort = p.Port
			}
			info.HTTPSEnabled = &en
		case "RTSP":
			if p.Port > 0 {
				info.RTSPPort = p.Port
			}
			info.RTSPEnabled = &en
		}
	}
	if ifaces, ierr := t.client.GetNetworkInterfacesONVIF(ctx); ierr == nil && len(ifaces) > 0 {
		info.DefaultInterface = ifaces[0].Token
		if ifaces[0].MTU > 0 {
			info.MTU = ifaces[0].MTU
		}
	}
	return info, nil
}

func (t *tvtCamera) SetNetworkAdvanced(ctx context.Context, req NetworkAdvancedUpdate) (NetworkAdvancedInfo, bool, error) {
	checkPort := func(name string, p *int) error {
		if p != nil && (*p < 1 || *p > 65535) {
			return fmt.Errorf("%s %d must be 1..65535: %w", name, *p, ErrInvalidParam)
		}
		return nil
	}
	if err := checkPort("rtspPort", req.RTSPPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if err := checkPort("httpPort", req.HTTPPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if err := checkPort("sdkPort", req.SDKPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if err := checkPort("dvripPort", req.DVRIPPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if err := checkPort("httpsPort", req.HTTPSPort); err != nil {
		return NetworkAdvancedInfo{}, false, err
	}
	if req.MTU != nil && (*req.MTU < 576 || *req.MTU > 9000) {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("mtu %d must be 576..9000: %w", *req.MTU, ErrInvalidParam)
	}

	rebootRecommended := false
	netPort := req.SDKPort
	if netPort == nil {
		netPort = req.DVRIPPort
	}

	if !t.client.IsONVIFOnly() {
		ports, xerr := t.client.GetNetPortCfg(ctx)
		if xerr == nil {
			if req.HTTPPort != nil || req.HTTPSPort != nil || netPort != nil {
				if req.HTTPPort != nil && *req.HTTPPort != ports.HTTPPort {
					ports.HTTPPort = *req.HTTPPort
					rebootRecommended = true
				}
				if req.HTTPSPort != nil && *req.HTTPSPort != ports.HTTPSPort {
					ports.HTTPSPort = *req.HTTPSPort
					rebootRecommended = true
				}
				if netPort != nil && *netPort != ports.NetPort {
					ports.NetPort = *netPort
					rebootRecommended = true
				}
				if err := t.client.SetNetPortCfg(ctx, *ports); err != nil {
					return NetworkAdvancedInfo{}, rebootRecommended, wrapTVTErr("SetNetPortCfg", err)
				}
			}
			if req.RTSPPort != nil || req.RTSPEnabled != nil {
				rtspCfg, rerr := t.client.GetRTSPServer(ctx)
				if rerr != nil {
					return NetworkAdvancedInfo{}, rebootRecommended, wrapTVTErr("GetRTSPServer", rerr)
				}
				if req.RTSPPort != nil && *req.RTSPPort != rtspCfg.Port {
					rtspCfg.Port = *req.RTSPPort
					rebootRecommended = true
				}
				if req.RTSPEnabled != nil {
					rtspCfg.Switch = *req.RTSPEnabled
				}
				if err := t.client.SetRTSPServer(ctx, *rtspCfg); err != nil {
					return NetworkAdvancedInfo{}, rebootRecommended, wrapTVTErr("SetRTSPServer", err)
				}
			}
			if req.WebEnabled != nil {
				apiCfg, aerr := t.client.GetApiServer(ctx)
				if aerr != nil {
					return NetworkAdvancedInfo{}, rebootRecommended, wrapTVTErr("GetApiServer", aerr)
				}
				apiCfg.Switch = *req.WebEnabled
				if err := t.client.SetApiServer(ctx, *apiCfg); err != nil {
					return NetworkAdvancedInfo{}, rebootRecommended, wrapTVTErr("SetApiServer", err)
				}
			}
			if req.UPnPEnabled != nil || req.NATEnabled != nil {
				upnpCfg, uerr := t.client.GetUPnPCfg(ctx)
				if uerr != nil {
					return NetworkAdvancedInfo{}, rebootRecommended, wrapTVTErr("GetUPnPCfg", uerr)
				}
				if req.UPnPEnabled != nil {
					upnpCfg.Switch = *req.UPnPEnabled
				} else if req.NATEnabled != nil {
					upnpCfg.Switch = *req.NATEnabled
				}
				if err := t.client.SetUPnPCfg(ctx, *upnpCfg); err != nil {
					return NetworkAdvancedInfo{}, rebootRecommended, wrapTVTErr("SetUPnPCfg", err)
				}
			}
			if req.MTU != nil {
				netCfg, nerr := t.client.GetNetCfgV2(ctx)
				if nerr != nil {
					return NetworkAdvancedInfo{}, rebootRecommended, wrapTVTErr("GetNetCfgV2", nerr)
				}
				for i := range netCfg.NICs {
					if i == 0 || strings.EqualFold(netCfg.NICs[i].ID, netCfg.DefaultNIC) {
						netCfg.NICs[i].MTU = *req.MTU
					}
				}
				if err := t.client.SetNetCfgV2(ctx, *netCfg); err != nil {
					return NetworkAdvancedInfo{}, rebootRecommended, wrapTVTErr("SetNetCfgV2(MTU)", err)
				}
			}
			info, err := t.GetNetworkAdvanced(ctx)
			return info, rebootRecommended, err
		}
		if !t.client.IsONVIFOnly() {
			return NetworkAdvancedInfo{}, false, wrapTVTErr("GetNetPortCfg", xerr)
		}
	}

	// Plane 2: ONVIF SetNetworkProtocols + SetNetworkInterfaces(MTU).
	hasXMLOnly := netPort != nil || req.UPnPEnabled != nil || req.NATEnabled != nil
	hasONVIF := req.HTTPPort != nil || req.WebEnabled != nil || req.HTTPSPort != nil ||
		req.HTTPSEnabled != nil || req.RTSPPort != nil || req.RTSPEnabled != nil || req.MTU != nil
	if hasXMLOnly && !hasONVIF {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("tvt SetNetworkAdvanced: SDK/UPnP config requires NVMS-9000 XML admin access: %w", ErrAuthorityDenied)
	}
	if req.HTTPPort != nil || req.WebEnabled != nil || req.HTTPSPort != nil || req.HTTPSEnabled != nil || req.RTSPPort != nil || req.RTSPEnabled != nil {
		curProtos, err := t.client.GetNetworkProtocolsONVIF(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, false, wrapTVTErr("GetNetworkProtocolsONVIF", err)
		}
		byName := make(map[string]tvt.ONVIFNetworkProtocol, len(curProtos))
		for _, p := range curProtos {
			byName[strings.ToUpper(strings.TrimSpace(p.Name))] = p
		}
		var upd []tvt.ONVIFNetworkProtocol
		applyProto := func(name string, port *int, en *bool, defPort int) {
			if port == nil && en == nil {
				return
			}
			p, ok := byName[name]
			if !ok {
				p = tvt.ONVIFNetworkProtocol{Name: name, Enabled: true, Port: defPort}
			}
			if port != nil {
				if *port != p.Port {
					rebootRecommended = true
				}
				p.Port = *port
				p.Ports = []int{*port}
			}
			if en != nil {
				p.Enabled = *en
			}
			upd = append(upd, p)
		}
		applyProto("HTTP", req.HTTPPort, req.WebEnabled, tvt.DefaultHTTPPort)
		applyProto("HTTPS", req.HTTPSPort, req.HTTPSEnabled, 443)
		applyProto("RTSP", req.RTSPPort, req.RTSPEnabled, tvt.DefaultRTSPPort)
		if len(upd) > 0 {
			if err := t.client.SetNetworkProtocolsONVIF(ctx, upd); err != nil {
				return NetworkAdvancedInfo{}, rebootRecommended, wrapTVTErr("SetNetworkProtocolsONVIF", err)
			}
		}
	}
	if req.MTU != nil {
		rb, err := t.client.SetNetworkInterfacesONVIF(ctx, tvt.ONVIFNetworkInterfaceUpdate{MTU: req.MTU})
		if err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapTVTErr("SetNetworkInterfacesONVIF(MTU)", err)
		}
		if rb {
			rebootRecommended = true
		}
	}
	info, err := t.GetNetworkAdvanced(ctx)
	return info, rebootRecommended, err
}

// ============================================================================
// 10. SecurityManager (Dual-Plane: XML full / ONVIF partial read)
// ============================================================================

func tvtAuthStringToRTSPCode(auth string) int {
	switch strings.ToLower(strings.TrimSpace(auth)) {
	case "none", "off", "0":
		return 0
	case "basic", "1":
		return 1
	case "digest/basic", "basic/digest", "both", "3":
		return 3
	default:
		return 2 // digest
	}
}

func tvtRTSPCodeToAuthString(code int) string {
	switch code {
	case 0:
		return "none"
	case 1:
		return "basic"
	case 3:
		return "digest/basic"
	default:
		return "digest"
	}
}

func tvtAuthStringToWebCode(auth string) int {
	switch strings.ToLower(strings.TrimSpace(auth)) {
	case "none", "off", "0":
		return 0
	case "basic", "2":
		return 2
	default:
		return 1 // digest
	}
}

func tvtWebCodeToAuthString(code int) string {
	switch code {
	case 0:
		return "none"
	case 2:
		return "basic"
	default:
		return "digest"
	}
}

func (t *tvtCamera) GetSecurityConfig(ctx context.Context) (SecurityConfigInfo, error) {
	if !t.client.IsONVIFOnly() {
		basic, xerr := t.client.GetBasicCfg(ctx)
		if xerr == nil {
			info := SecurityConfigInfo{
				DeviceName: basic.Name,
			}
			if info.DeviceName == "" {
				info.DeviceName = basic.ProductModel
			}
			var denied []string
			if oc, err := t.client.GetOnvifCfg(ctx); err == nil && oc != nil {
				sw := oc.Switch
				info.ONVIFEnabled = &sw
			} else if errors.Is(err, tvt.ErrAuthorityDenied) {
				denied = append(denied, "OnvifCfg")
			}
			if ps, err := t.client.GetPasswordSecurity(ctx); err == nil && ps != nil {
				info.LoginLockEnabled = ps.LockEnable
				info.LockLoginTimes = ps.LockTimes
				info.LoginFailLockTime = ps.LockDuration * 60
			} else if errors.Is(err, tvt.ErrAuthorityDenied) {
				denied = append(denied, "PasswordSecurity")
			}
			if bw, err := t.client.GetBlackAndWhiteList(ctx); err == nil && bw != nil {
				sw := bw.Switch
				info.AccessFilterEnabled = &sw
				info.AccessFilterType = bw.FilterType
			} else if errors.Is(err, tvt.ErrAuthorityDenied) {
				denied = append(denied, "BlackAndWhiteList")
			}
			if rtspCfg, err := t.client.GetRTSPServer(ctx); err == nil && rtspCfg != nil {
				info.RTSPAuth = tvtAuthStringToRTSPCode(rtspCfg.AuthType)
			} else if errors.Is(err, tvt.ErrAuthorityDenied) {
				denied = append(denied, "RTSPServer")
			}
			if apiCfg, err := t.client.GetApiServer(ctx); err == nil && apiCfg != nil {
				sw := apiCfg.Switch
				info.CGIEnabled = &sw
				info.WebAuth = tvtAuthStringToWebCode(apiCfg.AuthenticationType)
			} else if errors.Is(err, tvt.ErrAuthorityDenied) {
				denied = append(denied, "ApiServer")
			}
			if dist, err := t.client.GetRecordDistributeInfo(ctx); err == nil && dist != nil {
				info.RecycleRecord = dist.LoopRecSwitch
			}
			if len(denied) > 0 {
				info.AuthorityLimited = true
				info.DeniedTables = denied
			}
			return info, nil
		}
		if !t.client.IsONVIFOnly() {
			return SecurityConfigInfo{}, wrapTVTErr("GetBasicCfg", xerr)
		}
	}

	// Plane 2: ONVIF partial read.
	devInfo, err := t.client.GetDeviceInfo(ctx)
	if err != nil {
		return SecurityConfigInfo{}, wrapTVTErr("GetDeviceInfo", err)
	}
	name := devInfo.Name
	if hn, herr := t.client.GetHostnameONVIF(ctx); herr == nil && strings.TrimSpace(hn) != "" {
		name = strings.TrimSpace(hn)
	}
	if name == "" {
		name = devInfo.Model
	}
	onvifEn := true
	return SecurityConfigInfo{
		DeviceName:       name,
		ONVIFEnabled:     &onvifEn,
		AuthorityLimited: true,
		DeniedTables:     []string{"PasswordSecurity", "BlackAndWhiteList", "RTSPServer", "ApiServer"},
	}, nil
}

func (t *tvtCamera) SetSecurityConfig(ctx context.Context, req SecurityConfigUpdate) (SecurityConfigInfo, error) {
	if req.LockLoginTimes != nil && (*req.LockLoginTimes < 1 || *req.LockLoginTimes > 100) {
		return SecurityConfigInfo{}, fmt.Errorf("lockLoginTimes %d must be 1..100: %w", *req.LockLoginTimes, ErrInvalidParam)
	}
	if req.LoginFailLockTime != nil && (*req.LoginFailLockTime < 10 || *req.LoginFailLockTime > 86400) {
		return SecurityConfigInfo{}, fmt.Errorf("loginFailLockTime %d must be 10..86400: %w", *req.LoginFailLockTime, ErrInvalidParam)
	}
	if req.WebAuth != nil && (*req.WebAuth < 0 || *req.WebAuth > 2) {
		return SecurityConfigInfo{}, fmt.Errorf("webAuth %d out of range [0..2]: %w", *req.WebAuth, ErrInvalidParam)
	}
	if req.RTSPAuth != nil && (*req.RTSPAuth < 0 || *req.RTSPAuth > 3) {
		return SecurityConfigInfo{}, fmt.Errorf("rtspAuth %d out of range [0..3]: %w", *req.RTSPAuth, ErrInvalidParam)
	}

	if err := t.ensurePlane(ctx); err != nil {
		return SecurityConfigInfo{}, wrapTVTErr("SetSecurityConfig", err)
	}
	if !t.client.IsXMLAuthed() {
		return SecurityConfigInfo{}, fmt.Errorf("tvt SetSecurityConfig requires NVMS-9000 XML admin access: %w", ErrAuthorityDenied)
	}

	if req.ONVIFEnabled != nil {
		oc, err := t.client.GetOnvifCfg(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("GetOnvifCfg", err)
		}
		oc.Switch = *req.ONVIFEnabled
		if err := t.client.SetOnvifCfg(ctx, *oc); err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("SetOnvifCfg", err)
		}
	}
	if req.LoginLockEnabled != nil || req.LockLoginTimes != nil || req.LoginFailLockTime != nil {
		ps, err := t.client.GetPasswordSecurity(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("GetPasswordSecurity", err)
		}
		if req.LoginLockEnabled != nil {
			ps.LockEnable = *req.LoginLockEnabled
		}
		if req.LockLoginTimes != nil {
			ps.LockTimes = *req.LockLoginTimes
		}
		if req.LoginFailLockTime != nil {
			mins := (*req.LoginFailLockTime + 59) / 60
			if mins < 1 {
				mins = 1
			}
			ps.LockDuration = mins
		}
		if err := t.client.SetPasswordSecurity(ctx, *ps); err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("SetPasswordSecurity", err)
		}
	}
	if req.AccessFilterEnabled != nil {
		bw, err := t.client.GetBlackAndWhiteList(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("GetBlackAndWhiteList", err)
		}
		bw.Switch = *req.AccessFilterEnabled
		if bw.FilterType == "" {
			bw.FilterType = "allow"
		}
		if err := t.client.SetBlackAndWhiteList(ctx, *bw); err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("SetBlackAndWhiteList", err)
		}
	}
	if req.RTSPAuth != nil {
		rtspCfg, err := t.client.GetRTSPServer(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("GetRTSPServer", err)
		}
		rtspCfg.AuthType = tvtRTSPCodeToAuthString(*req.RTSPAuth)
		if err := t.client.SetRTSPServer(ctx, *rtspCfg); err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("SetRTSPServer", err)
		}
	}
	if req.CGIEnabled != nil || req.WebAuth != nil {
		apiCfg, err := t.client.GetApiServer(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("GetApiServer", err)
		}
		if req.CGIEnabled != nil {
			apiCfg.Switch = *req.CGIEnabled
		}
		if req.WebAuth != nil {
			apiCfg.AuthenticationType = tvtWebCodeToAuthString(*req.WebAuth)
		}
		if err := t.client.SetApiServer(ctx, *apiCfg); err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("SetApiServer", err)
		}
	}
	if req.RecycleRecord != nil {
		dist, err := t.client.GetRecordDistributeInfo(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("GetRecordDistributeInfo", err)
		}
		dist.LoopRecSwitch = *req.RecycleRecord
		if err := t.client.SetRecordDistributeInfo(ctx, *dist); err != nil {
			return SecurityConfigInfo{}, wrapTVTErr("SetRecordDistributeInfo", err)
		}
	}
	return t.GetSecurityConfig(ctx)
}

// ============================================================================
// 11. ZoneDSTManager (Dual-Plane: XML TimeCfgXML / ONVIF POSIX TZ + DST)
// ============================================================================

func (t *tvtCamera) GetZoneAndDST(ctx context.Context) (ZoneAndDSTInfo, error) {
	if !t.client.IsONVIFOnly() {
		tc, xerr := t.client.GetTimeCfgXML(ctx)
		if xerr == nil {
			offMin, _ := parseTVTTimezoneOffsetMin(tc.TimeZone)
			bias := 0
			if tc.DaylightSwitch {
				bias = 60
			}
			beg, end := parsePOSIXDSTRule(tc.TimeZone)
			return ZoneAndDSTInfo{
				TimezoneIndex: offMin / 60,
				DSTEnabled:    tc.DaylightSwitch,
				DSTBiasMin:    bias,
				BeginPoint:    beg,
				EndPoint:      end,
			}, nil
		}
		if !t.client.IsONVIFOnly() {
			return ZoneAndDSTInfo{}, wrapTVTErr("GetTimeCfgXML", xerr)
		}
	}

	// Plane 2: ONVIF GetSystemDateAndTime POSIX TZ + DST.
	dt, err := t.client.GetSystemDateAndTimeONVIF(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapTVTErr("GetSystemDateAndTimeONVIF", err)
	}
	offMin := dt.OffsetMinutes
	if parsed, ok := parseTVTTimezoneOffsetMin(dt.POSIXTZ); ok {
		offMin = parsed
	}
	bias := 0
	if dt.DaylightSavings {
		bias = 60
	}
	beg, end := parsePOSIXDSTRule(dt.POSIXTZ)
	return ZoneAndDSTInfo{
		TimezoneIndex: offMin / 60,
		DSTEnabled:    dt.DaylightSavings,
		DSTBiasMin:    bias,
		BeginPoint:    beg,
		EndPoint:      end,
	}, nil
}

func (t *tvtCamera) SetZoneAndDST(ctx context.Context, req ZoneAndDSTUpdate) (ZoneAndDSTInfo, error) {
	if req.TimezoneIndex != nil && (*req.TimezoneIndex < -12 || *req.TimezoneIndex > 14) {
		return ZoneAndDSTInfo{}, fmt.Errorf("timezoneIndex %d out of range [-12..14]: %w", *req.TimezoneIndex, ErrInvalidParam)
	}
	if req.DSTBiasMin != nil && (*req.DSTBiasMin < 0 || *req.DSTBiasMin > 255) {
		return ZoneAndDSTInfo{}, fmt.Errorf("dstBiasMin %d out of range [0..255]: %w", *req.DSTBiasMin, ErrInvalidParam)
	}
	if err := validateDSTPointInfo("beginPoint", req.BeginPoint); err != nil {
		return ZoneAndDSTInfo{}, err
	}
	if err := validateDSTPointInfo("endPoint", req.EndPoint); err != nil {
		return ZoneAndDSTInfo{}, err
	}

	if !t.client.IsONVIFOnly() {
		cur, xerr := t.client.GetTimeCfgXML(ctx)
		if xerr == nil {
			if req.TimezoneIndex != nil {
				cur.TimeZone = formatTVTGMTOffset(*req.TimezoneIndex * 60)
			}
			if req.DSTEnabled != nil {
				cur.DaylightSwitch = *req.DSTEnabled
			}
			if err := t.client.SetTimeCfgXML(ctx, *cur); err != nil {
				return ZoneAndDSTInfo{}, wrapTVTErr("SetTimeCfgXML", err)
			}
			return t.GetZoneAndDST(ctx)
		}
		if !t.client.IsONVIFOnly() {
			return ZoneAndDSTInfo{}, wrapTVTErr("GetTimeCfgXML", xerr)
		}
	}

	// Plane 2: ONVIF SetSystemDateAndTime POSIX TZ + DST.
	cur, err := t.client.GetSystemDateAndTimeONVIF(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapTVTErr("GetSystemDateAndTimeONVIF", err)
	}
	offH := cur.OffsetMinutes / 60
	if parsed, ok := parseTVTTimezoneOffsetMin(cur.POSIXTZ); ok {
		offH = parsed / 60
	}
	if req.TimezoneIndex != nil {
		offH = *req.TimezoneIndex
	}
	dst := cur.DaylightSavings
	if req.DSTEnabled != nil {
		dst = *req.DSTEnabled
	}
	curBeg, curEnd := parsePOSIXDSTRule(cur.POSIXTZ)
	if req.BeginPoint != nil {
		curBeg = req.BeginPoint
	}
	if req.EndPoint != nil {
		curEnd = req.EndPoint
	}
	posixTZ := formatTVTPOSIXTZ(offH, dst, curBeg, curEnd)
	if err := t.client.SetSystemDateAndTimeONVIF(ctx, tvt.ONVIFSystemDateTimeUpdate{
		DateTimeType:    cur.DateTimeType,
		DaylightSavings: &dst,
		POSIXTZ:         &posixTZ,
	}); err != nil {
		return ZoneAndDSTInfo{}, wrapTVTErr("SetSystemDateAndTimeONVIF", err)
	}
	return t.GetZoneAndDST(ctx)
}

// ============================================================================
// 12. CapabilitiesManager (Aggregates SystemCaps + BasicCfg + ONVIF Services/Options)
// ============================================================================

func (t *tvtCamera) GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error) {
	if err := t.ensurePlane(ctx); err != nil {
		return DeviceCapabilitiesInfo{}, wrapTVTErr("GetDeviceCapabilities", err)
	}

	info := DeviceCapabilitiesInfo{
		Resolutions:           []string{},
		VideoCodecs:           []string{},
		AudioCodecs:           []string{},
		VoiceTalkCodecs:       []string{},
		EventTypes:            []string{},
		Vendor:                "tvt",
		MaxPresets:            255,
		MaxPTZSpeed:           8,
		QuotaRatioSupported:   false,
		SupportsUsersSessions: true,
		SupportsSecurity:      true,
		SupportsNVRChannels:   t.device.IsNVR,
	}

	xmlActive := t.client.IsXMLAuthed()
	if xmlActive {
		info.HasWDR = true
		info.HasHLC = true
		info.HasSmartIR = true
		info.HasPrivacyMask = true
		info.HasLogoOverlay = true
		info.ShowStringNumber = 2
		info.PTZSupported = true
		info.SupportsSMART = true
		info.SupportsAuditLogs = true
		info.SupportsRecordSchedule = true
		info.SupportsExceptions = true
		info.EventTypes = []string{"MotionDetect", "DiskFull", "DiskError", "NetAbort", "IPConflict", "IllegalAccess"}

		if caps, cerr := t.client.GetSystemCaps(ctx); cerr == nil && caps != nil {
			if caps.ChlMaxCount > 1 || caps.IPChlMaxCount > 0 {
				info.SupportsNVRChannels = true
			}
			info.SupportsDeterrenceSpeaker = caps.SupportAlarmAudioConfig
			info.SupportsImouSmartTrack = caps.SupportSmartTrack
			if caps.SupportFaceMatch {
				info.EventTypes = append(info.EventTypes, "FaceMatch")
			}
			if caps.SupportPlateMatch {
				info.EventTypes = append(info.EventTypes, "PlateMatch")
			}
		}
		_, _ = t.client.GetBasicCfg(ctx)
		if wl, werr := t.client.GetWhiteLightAlarmOut(ctx, 0); werr == nil && wl != nil {
			info.SupportsDeterrenceLight = true
		}
		if m, merr := t.client.GetMotionXML(ctx, 0); merr == nil && m != nil && m.ObjectFilter.Supported {
			info.SupportsSMD = true
			info.EventTypes = append(info.EventTypes, "SmartMotionDetect")
		}
	} else {
		info.ShowStringNumber = 1
		if sup, _ := t.client.Media2MaskSupportedONVIF(ctx); sup {
			info.HasPrivacyMask = true
		} else {
			info.HasPrivacyMask = false
		}
		info.HasLogoOverlay = false
		info.SupportsSMART = false
		info.SupportsAuditLogs = false
		info.SupportsRecordSchedule = false
		info.SupportsExceptions = false
		info.EventTypes = []string{"RecordingHistory"}
		if !info.SupportsNVRChannels {
			if rcs, rerr := t.client.GetRemoteDevices(ctx); rerr == nil && len(rcs) > 1 {
				info.SupportsNVRChannels = true
			}
		}
	}

	// Best-effort ONVIF enrichment on BOTH Plane 1 and Plane 2.
	if svcs, serr := t.client.GetServicesONVIF(ctx); serr == nil && len(svcs) > 0 {
		for _, s := range svcs {
			ns := strings.ToLower(s.Namespace)
			if strings.Contains(ns, "/ptz/") {
				info.PTZSupported = true
			}
		}
	}
	if vOpts, verr := t.client.GetVideoEncoderOptionsONVIF(ctx, 0, 0); verr == nil {
		seenRes := make(map[string]bool)
		for _, r := range vOpts.Resolutions {
			if r.Width <= 0 || r.Height <= 0 {
				continue
			}
			dim := fmt.Sprintf("%dx%d", r.Width, r.Height)
			if !seenRes[dim] {
				seenRes[dim] = true
				info.Resolutions = append(info.Resolutions, dim)
			}
		}
		seenCodec := make(map[string]bool)
		for _, c := range vOpts.Codecs {
			nc := normalizeTVTCodecLabel(c)
			if nc != "" && !seenCodec[nc] {
				seenCodec[nc] = true
				info.VideoCodecs = append(info.VideoCodecs, nc)
			}
		}
	}
	if !xmlActive {
		if imgOpts, ierr := t.client.GetImagingOptionsONVIF(ctx, 0); ierr == nil {
			info.HasWDR = len(imgOpts.WDRModes) > 0
		}
	}
	if aOpts, aerr := t.client.GetAudioEncoderOptionsONVIF(ctx, 0); aerr == nil {
		seenAud := make(map[string]bool)
		for _, ao := range aOpts {
			c := normalizeTVTAudioCodecDisplay(ao.Encoding)
			if c != "" && !seenAud[c] {
				seenAud[c] = true
				info.AudioCodecs = append(info.AudioCodecs, c)
			}
		}
	}
	if len(info.VideoCodecs) == 0 {
		info.VideoCodecs = []string{"H.265", "H.264"}
	}
	if len(info.AudioCodecs) == 0 {
		info.AudioCodecs = append([]string(nil), tvtDefaultAudioCodecs...)
	}
	info.VoiceTalkCodecs = append([]string(nil), info.AudioCodecs...)
	return info, nil
}
