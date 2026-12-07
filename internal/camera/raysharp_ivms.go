package camera

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
)

// Compile-time interface conformance checks for all 12 shared camera_ivms_types.go
// interfaces on *raysharpCamera.
var (
	_ RecordScheduleManager  = (*raysharpCamera)(nil)
	_ StorageWorkModeManager = (*raysharpCamera)(nil)
	_ HikAudioManager        = (*raysharpCamera)(nil)
	_ OSDConfigManager       = (*raysharpCamera)(nil)
	_ PrivacyMaskManager     = (*raysharpCamera)(nil)
	_ MotionManager          = (*raysharpCamera)(nil)
	_ ExceptionManager       = (*raysharpCamera)(nil)
	_ EzvizCloudManager      = (*raysharpCamera)(nil)
	_ NetworkAdvancedManager = (*raysharpCamera)(nil)
	_ SecurityManager        = (*raysharpCamera)(nil)
	_ ZoneDSTManager         = (*raysharpCamera)(nil)
	_ CapabilitiesManager    = (*raysharpCamera)(nil)
)

var rsExceptionLabels = map[string]string{
	"diskError":   "Lỗi ổ cứng / thẻ nhớ",
	"diskFull":    "Ổ đầy",
	"videoLoss":   "Mất tín hiệu hình ảnh",
	"fanAbnormal": "Lỗi quạt tản nhiệt",
	"nicBroken":   "Mất kết nối mạng",
	"ipConflict":  "Trùng địa chỉ IP",
	"illAccess":   "Truy cập trái phép",
}

// ============================================================================
// 1. Record Schedule & Storage WorkMode / Property
// ============================================================================

// Canonical day index: 0=Monday .. 5=Saturday, 6=Sunday.
var rsCanonDayToWeekday = [7]string{
	"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday",
}

func rsWeekdayToCanonDay(wd string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(wd)) {
	case "monday", "mon":
		return 0, true
	case "tuesday", "tue":
		return 1, true
	case "wednesday", "wed":
		return 2, true
	case "thursday", "thu":
		return 3, true
	case "friday", "fri":
		return 4, true
	case "saturday", "sat":
		return 5, true
	case "sunday", "sun":
		return 6, true
	default:
		return 0, false
	}
}

func rsScheduleToDaysAndMode(recCfg raysharp.RecordChannelConfig, sched raysharp.RecordScheduleChannel) ([]RecordDayInfo, string) {
	days := make([]RecordDayInfo, 7)
	for d := 0; d < 7; d++ {
		days[d] = RecordDayInfo{Day: d, Segments: []RecordSegmentInfo{}}
	}

	dayHasContFull := [7]bool{}
	dayHasEventFull := [7]bool{}
	anyActive := false

	for _, cat := range sched.Category {
		recType := 0 // 0=continuous (Normal), 1=event (Motion/I/O/Intelligent)
		if !strings.EqualFold(strings.TrimSpace(cat.ScheduleType), "Normal") {
			recType = 1
		}
		for _, entry := range cat.ScheduleList {
			if !entry.Enable {
				continue
			}
			st := int(entry.StartTime)
			et := int(entry.EndTime)
			if st < 0 {
				st = 0
			}
			if et > 1440 {
				et = 1440
			}
			seg := RecordSegmentInfo{
				StartH:     st / 60,
				StartM:     st % 60,
				StopH:      et / 60,
				StopM:      et % 60,
				RecordType: recType,
			}
			isFullDay := st == 0 && et >= 1439
			for _, wd := range entry.Weekday {
				canonDay, ok := rsWeekdayToCanonDay(wd)
				if !ok {
					continue
				}
				anyActive = true
				days[canonDay].Segments = append(days[canonDay].Segments, seg)
				if isFullDay {
					days[canonDay].AllDay = true
					if recType == 0 {
						dayHasContFull[canonDay] = true
						days[canonDay].RecordType = 0
					} else if !dayHasContFull[canonDay] {
						dayHasEventFull[canonDay] = true
						days[canonDay].RecordType = 1
					}
				}
			}
		}
	}

	allCont := true
	allEvent := true
	for d := 0; d < 7; d++ {
		if !dayHasContFull[d] {
			allCont = false
		}
		if !dayHasEventFull[d] {
			allEvent = false
		}
	}

	mode := "custom"
	switch {
	case !recCfg.RecordSwitch:
		mode = "off"
	case allCont && anyActive:
		mode = "continuous"
	case allEvent && anyActive:
		mode = "event"
	case !anyActive:
		mode = "off"
	}
	return days, mode
}

func rsBuildUniformSchedule(schedType string, enabled bool) raysharp.RecordScheduleChannel {
	allDays := []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
	if !enabled {
		return raysharp.RecordScheduleChannel{
			Category: []raysharp.RecordScheduleCategory{
				{ScheduleType: "Normal", ScheduleList: []raysharp.RecordScheduleEntry{}},
				{ScheduleType: "Motion", ScheduleList: []raysharp.RecordScheduleEntry{}},
			},
		}
	}
	return raysharp.RecordScheduleChannel{
		Category: []raysharp.RecordScheduleCategory{
			{
				ScheduleType: schedType,
				ScheduleList: []raysharp.RecordScheduleEntry{
					{
						Enable:    true,
						Weekday:   allDays,
						StartTime: 0,
						EndTime:   1440,
					},
				},
			},
		},
	}
}

func validateRSRecordSegment(day, idx int, seg RecordSegmentInfo) error {
	if seg.StartH < 0 || seg.StartH > 24 || seg.StopH < 0 || seg.StopH > 24 ||
		seg.StartM < 0 || seg.StartM > 59 || seg.StopM < 0 || seg.StopM > 59 {
		return fmt.Errorf("day %d segment %d invalid time %02d:%02d-%02d:%02d: %w",
			day, idx, seg.StartH, seg.StartM, seg.StopH, seg.StopM, ErrInvalidParam)
	}
	startMin := seg.StartH*60 + seg.StartM
	stopMin := seg.StopH*60 + seg.StopM
	if stopMin > 24*60 || startMin > stopMin {
		return fmt.Errorf("day %d segment %d start exceeds stop: %w", day, idx, ErrInvalidParam)
	}
	return nil
}

func (r *raysharpCamera) GetRecordSchedule(ctx context.Context, channel int) (RecordScheduleInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}
	recCfg, err := r.client.GetRecordConfig(ctx, ch)
	if err != nil {
		return RecordScheduleInfo{}, wrapRaysharpErr("GetRecordConfig", err)
	}
	sched, sErr := r.client.GetRecordSchedule(ctx, ch)
	if sErr != nil && !errors.Is(sErr, raysharp.ErrUnsupported) {
		return RecordScheduleInfo{}, wrapRaysharpErr("GetRecordSchedule", sErr)
	}

	days, mode := rsScheduleToDaysAndMode(recCfg, sched)

	recycle := true
	var ws RecordWorkStateInfo
	ws.SignalOK = true
	ws.Recording = recCfg.RecordSwitch && mode != "off"

	if dl, dErr := r.client.GetStorageDisks(ctx); dErr == nil {
		ow := strings.ToLower(strings.TrimSpace(dl.OverWrite))
		if ow != "" {
			recycle = ow != "off" && ow != "close" && ow != "false"
		}
		if len(dl.Disks) > 0 {
			d0 := dl.Disks[0]
			ws.DiskVolumeMB = int(d0.TotalSizeMB)
			ws.DiskFreeMB = int(d0.FreeSizeMB)
			st := strings.ToLower(d0.Status)
			if strings.Contains(st, "err") || strings.Contains(st, "bad") {
				ws.DiskStatus = 2
			} else if strings.Contains(st, "unformat") {
				ws.DiskStatus = 1
			}
		}
	}

	if sysRec, rErr := r.client.GetSystemRecordInfo(ctx); rErr == nil {
		if st, ok := sysRec[ch]; ok {
			ws.Recording = st.Recording
			if st.BitrateKbps > 0 {
				ws.BitrateKbps = st.BitrateKbps
			}
		}
	}

	devName := r.device.Name
	if devName == "" {
		if base, bErr := r.client.GetSystemBase(ctx); bErr == nil && strings.TrimSpace(base.DeviceName) != "" {
			devName = strings.TrimSpace(base.DeviceName)
		}
	}
	if devName == "" {
		devName = r.device.Host
	}

	streamType := 0
	if strings.EqualFold(recCfg.StreamMode, "Substream") {
		streamType = 1
	}
	preRec := 0
	if recCfg.PreRecord {
		preRec = 1
	}

	return RecordScheduleInfo{
		Enabled:       recCfg.RecordSwitch && mode != "off",
		Mode:          mode,
		AudioRec:      true,
		RedundancyRec: recCfg.Redundancy,
		PreRecord:     preRec,
		RecordDelay:   0,
		StreamType:    streamType,
		RecycleRecord: recycle,
		DeviceName:    devName,
		Quota:         RecordQuotaInfo{Supported: false},
		WorkState:     ws,
		Days:          days,
		PacketLength:  recCfg.PackTime,
	}, nil
}

func (r *raysharpCamera) SetRecordSchedule(ctx context.Context, channel int, req RecordScheduleUpdate) (RecordScheduleInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}

	var cfgUpd raysharp.RecordChannelUpdate
	var schedUpd *raysharp.RecordScheduleChannel

	if req.Mode != nil {
		switch strings.ToLower(strings.TrimSpace(*req.Mode)) {
		case "continuous":
			on := true
			cfgUpd.RecordSwitch = &on
			s := rsBuildUniformSchedule("Normal", true)
			schedUpd = &s
		case "event":
			on := true
			cfgUpd.RecordSwitch = &on
			s := rsBuildUniformSchedule("Motion", true)
			schedUpd = &s
		case "off":
			off := false
			cfgUpd.RecordSwitch = &off
			s := rsBuildUniformSchedule("Normal", false)
			schedUpd = &s
		default:
			return RecordScheduleInfo{}, fmt.Errorf("record mode %q must be continuous, event, or off: %w", *req.Mode, ErrInvalidParam)
		}
	}
	if req.Enabled != nil && cfgUpd.RecordSwitch == nil {
		cfgUpd.RecordSwitch = req.Enabled
	}
	if req.PreRecord != nil {
		if *req.PreRecord < 0 || *req.PreRecord > 7 {
			return RecordScheduleInfo{}, fmt.Errorf("preRecord %d out of range [0..7]: %w", *req.PreRecord, ErrInvalidParam)
		}
		pr := *req.PreRecord > 0
		cfgUpd.PreRecord = &pr
	}
	if req.RecordDelay != nil && (*req.RecordDelay < 0 || *req.RecordDelay > 6) {
		return RecordScheduleInfo{}, fmt.Errorf("recordDelay %d out of range [0..6]: %w", *req.RecordDelay, ErrInvalidParam)
	}
	if req.StreamType != nil {
		switch *req.StreamType {
		case 0:
			sm := "Mainstream"
			cfgUpd.StreamMode = &sm
		case 1:
			sm := "Substream"
			cfgUpd.StreamMode = &sm
		case 2:
			sm := "DualStream"
			cfgUpd.StreamMode = &sm
		default:
			return RecordScheduleInfo{}, fmt.Errorf("streamType %d out of range [0..2]: %w", *req.StreamType, ErrInvalidParam)
		}
	}
	if req.RedundancyRec != nil {
		cfgUpd.Redundancy = req.RedundancyRec
	}
	if req.PacketLength != nil {
		if *req.PacketLength < 1 || *req.PacketLength > 120 {
			return RecordScheduleInfo{}, fmt.Errorf("packetLength %d out of range [1..120]: %w", *req.PacketLength, ErrInvalidParam)
		}
		cfgUpd.PackTime = req.PacketLength
	}
	if req.PicRatio != nil && (*req.PicRatio < 0 || *req.PicRatio > 100) {
		return RecordScheduleInfo{}, fmt.Errorf("picRatio %d out of range [0..100]: %w", *req.PicRatio, ErrInvalidParam)
	}
	if req.RecRatio != nil && (*req.RecRatio < 0 || *req.RecRatio > 100) {
		return RecordScheduleInfo{}, fmt.Errorf("recRatio %d out of range [0..100]: %w", *req.RecRatio, ErrInvalidParam)
	}

	if len(req.Days) > 0 {
		var normalList, motionList []raysharp.RecordScheduleEntry
		for _, day := range req.Days {
			if day.Day < 0 || day.Day > 6 {
				return RecordScheduleInfo{}, fmt.Errorf("day %d out of range [0..6]: %w", day.Day, ErrInvalidParam)
			}
			wd := rsCanonDayToWeekday[day.Day]
			if day.AllDay {
				entry := raysharp.RecordScheduleEntry{
					Enable:    true,
					Weekday:   []string{wd},
					StartTime: 0,
					EndTime:   1440,
				}
				if day.RecordType == 0 {
					normalList = append(normalList, entry)
				} else {
					motionList = append(motionList, entry)
				}
				continue
			}
			for i, seg := range day.Segments {
				if err := validateRSRecordSegment(day.Day, i, seg); err != nil {
					return RecordScheduleInfo{}, err
				}
				entry := raysharp.RecordScheduleEntry{
					Enable:    true,
					Weekday:   []string{wd},
					StartTime: raysharp.FlexMinutes(seg.StartH*60 + seg.StartM),
					EndTime:   raysharp.FlexMinutes(seg.StopH*60 + seg.StopM),
				}
				if seg.RecordType == 0 {
					normalList = append(normalList, entry)
				} else {
					motionList = append(motionList, entry)
				}
			}
		}
		var cats []raysharp.RecordScheduleCategory
		if len(normalList) > 0 {
			cats = append(cats, raysharp.RecordScheduleCategory{ScheduleType: "Normal", ScheduleList: normalList})
		}
		if len(motionList) > 0 {
			cats = append(cats, raysharp.RecordScheduleCategory{ScheduleType: "Motion", ScheduleList: motionList})
		}
		if len(cats) == 0 {
			cats = []raysharp.RecordScheduleCategory{{ScheduleType: "Normal", ScheduleList: []raysharp.RecordScheduleEntry{}}}
		}
		s := raysharp.RecordScheduleChannel{Category: cats}
		schedUpd = &s
		if cfgUpd.RecordSwitch == nil {
			on := true
			cfgUpd.RecordSwitch = &on
		}
	}

	if cfgUpd.RecordSwitch != nil || cfgUpd.StreamMode != nil || cfgUpd.PreRecord != nil || cfgUpd.Redundancy != nil || cfgUpd.PackTime != nil {
		if err := r.client.SetRecordConfig(ctx, ch, cfgUpd); err != nil {
			return RecordScheduleInfo{}, wrapRaysharpErr("SetRecordConfig", err)
		}
	}
	if schedUpd != nil {
		if err := r.client.SetRecordSchedule(ctx, ch, *schedUpd); err != nil {
			return RecordScheduleInfo{}, wrapRaysharpErr("SetRecordSchedule", err)
		}
	}
	if req.RecycleRecord != nil {
		if err := r.client.SetDiskOverwrite(ctx, *req.RecycleRecord); err != nil {
			return RecordScheduleInfo{}, wrapRaysharpErr("SetDiskOverwrite", err)
		}
	}
	return r.GetRecordSchedule(ctx, channel)
}

func (r *raysharpCamera) SetStorageProperty(ctx context.Context, hdNo int, attr int, recycle *bool) error {
	if hdNo < 0 {
		return fmt.Errorf("hdNo %d must be >= 0: %w", hdNo, ErrInvalidParam)
	}
	var workMode string
	switch attr {
	case 0:
		workMode = "ReadWrite"
	case 1:
		workMode = "Redundant"
	case 2:
		workMode = "ReadOnly"
	default:
		return fmt.Errorf("attr %d must be 0 (ReadWrite), 1 (Redundant), or 2 (ReadOnly): %w", attr, ErrInvalidParam)
	}

	diskID := hdNo + 1
	if dl, err := r.client.GetStorageDisks(ctx); err == nil && hdNo < len(dl.Disks) && dl.Disks[hdNo].ID > 0 {
		diskID = dl.Disks[hdNo].ID
	}
	if err := r.client.SetDiskWorkMode(ctx, diskID, workMode); err != nil {
		return wrapRaysharpErr("SetDiskWorkMode", err)
	}
	if recycle != nil {
		if err := r.client.SetDiskOverwrite(ctx, *recycle); err != nil {
			return wrapRaysharpErr("SetDiskOverwrite", err)
		}
	}
	return nil
}

func (r *raysharpCamera) SetStorageWorkMode(ctx context.Context, diskName, workMode string) error {
	diskName = strings.TrimSpace(diskName)
	if diskName == "" {
		return fmt.Errorf("raysharp: disk name is required: %w", ErrInvalidParam)
	}
	var canonical string
	switch strings.ToLower(strings.TrimSpace(workMode)) {
	case "readwrite", "rw", "read_write", "readandwritedisk":
		canonical = "ReadWrite"
	case "readonly", "ro", "read_only", "readonlydisk":
		canonical = "ReadOnly"
	case "redundant", "redundancy", "redundantdisk":
		canonical = "Redundant"
	default:
		return fmt.Errorf("raysharp: invalid workMode %q (want ReadWrite, ReadOnly, or Redundant): %w", workMode, ErrInvalidParam)
	}

	diskID := 0
	if dl, err := r.client.GetStorageDisks(ctx); err == nil {
		for _, d := range dl.Disks {
			if strings.EqualFold(d.Name, diskName) ||
				(d.DisplayID != "" && strings.EqualFold(d.DisplayID, diskName)) ||
				(d.SerialNo != "" && strings.EqualFold(d.SerialNo, diskName)) ||
				strconv.Itoa(d.ID) == diskName {
				diskID = d.ID
				break
			}
		}
	}
	if diskID <= 0 {
		if parsed, ok := raysharp.ParseDiskID(diskName); ok {
			diskID = parsed
		}
	}
	if diskID <= 0 {
		return fmt.Errorf("raysharp: invalid disk name %q: %w", diskName, ErrInvalidParam)
	}
	return wrapRaysharpErr("SetDiskWorkMode", r.client.SetDiskWorkMode(ctx, diskID, canonical))
}

// ============================================================================
// 2. Audio Configuration (Shared /api/audio)
// ============================================================================

func mapRaysharpAudioToConfig(cfg raysharp.AudioConfigFull) HikAudioConfig {
	micType := 0
	inputType := "Mic"
	if strings.Contains(strings.ToLower(cfg.AudioIn), "line") {
		micType = 1
		inputType = "LineIn"
	}
	alarmMode := -1
	if cfg.SirenSwitch != nil {
		if *cfg.SirenSwitch {
			alarmMode = 1 // Siren
		} else {
			alarmMode = 2 // Mute
		}
	}
	nf := false
	if cfg.NoiseReduction != nil {
		nf = *cfg.NoiseReduction
	}
	codecs := nonNilStrings(cfg.SupportedCodecs)
	if len(codecs) == 0 {
		codecs = []string{"G.711A", "G.711U"}
	}
	return HikAudioConfig{
		Vendor:               "raysharp",
		MainAudioEnabled:     cfg.MainAudioEnable,
		MainAudioCodec:       cfg.AudioType,
		SubAudioEnabled:      cfg.SubAudioEnable,
		SubAudioCodec:        cfg.AudioType,
		MicInputType:         micType,
		MicVolume:            clampIntRange(cfg.InVolume*10, 0, 100),
		NoiseFilter:          nf,
		SpeakerVolume:        clampIntRange(cfg.OutVolume*10, 0, 100),
		TalkCodec:            cfg.AudioType,
		AlarmSoundMode:       alarmMode,
		SupportedAudioCodecs: codecs,
		NoiseReduction:       cfg.NoiseReduction,
		InputType:            inputType,
	}
}

func validateRaysharpAudioCodec(field string, codec *string) error {
	if codec == nil {
		return nil
	}
	switch strings.ToUpper(strings.TrimSpace(*codec)) {
	case "G.711A", "G711A", "G711_ALAW", "G.711U", "G711U", "G711_ULAW", "G.711MU", "G711MU", "AAC":
		return nil
	default:
		return fmt.Errorf("raysharp: unsupported %s %q: %w", field, *codec, ErrInvalidParam)
	}
}

func (r *raysharpCamera) GetHikAudio(ctx context.Context, channel int) (HikAudioConfig, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	cfg, err := r.client.GetAudioConfigFull(ctx, ch)
	if err != nil {
		return HikAudioConfig{}, wrapRaysharpErr("GetAudioConfigFull", err)
	}
	return mapRaysharpAudioToConfig(cfg), nil
}

func (r *raysharpCamera) SetHikAudio(ctx context.Context, channel int, req HikAudioUpdate) (HikAudioConfig, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	if err := validateRaysharpAudioCodec("mainAudioCodec", req.MainAudioCodec); err != nil {
		return HikAudioConfig{}, err
	}
	if err := validateRaysharpAudioCodec("subAudioCodec", req.SubAudioCodec); err != nil {
		return HikAudioConfig{}, err
	}
	if err := validateRaysharpAudioCodec("talkCodec", req.TalkCodec); err != nil {
		return HikAudioConfig{}, err
	}
	if req.MicInputType != nil && (*req.MicInputType < 0 || *req.MicInputType > 1) {
		return HikAudioConfig{}, fmt.Errorf("micInputType %d out of range [0..1]: %w", *req.MicInputType, ErrInvalidParam)
	}
	if req.MicVolume != nil && (*req.MicVolume < 0 || *req.MicVolume > 100) {
		return HikAudioConfig{}, fmt.Errorf("micVolume %d out of range [0..100]: %w", *req.MicVolume, ErrInvalidParam)
	}
	if req.SpeakerVolume != nil && (*req.SpeakerVolume < 0 || *req.SpeakerVolume > 100) {
		return HikAudioConfig{}, fmt.Errorf("speakerVolume %d out of range [0..100]: %w", *req.SpeakerVolume, ErrInvalidParam)
	}
	if req.AlarmSoundMode != nil && (*req.AlarmSoundMode < 0 || *req.AlarmSoundMode > 2) {
		return HikAudioConfig{}, fmt.Errorf("alarmSoundMode %d out of range [0..2]: %w", *req.AlarmSoundMode, ErrInvalidParam)
	}

	upd := raysharp.AudioConfigFullUpdate{
		MainAudioEnable: req.MainAudioEnabled,
		SubAudioEnable:  req.SubAudioEnabled,
	}
	if req.MainAudioCodec != nil {
		upd.AudioType = req.MainAudioCodec
	} else if req.TalkCodec != nil {
		upd.AudioType = req.TalkCodec
	} else if req.SubAudioCodec != nil {
		upd.AudioType = req.SubAudioCodec
	}
	if req.MicVolume != nil {
		v := clampIntRange((*req.MicVolume+5)/10, 0, 10)
		upd.InVolume = &v
	}
	if req.SpeakerVolume != nil {
		v := clampIntRange((*req.SpeakerVolume+5)/10, 0, 10)
		upd.OutVolume = &v
	}
	if req.InputType != nil {
		if strings.Contains(strings.ToLower(*req.InputType), "line") {
			s := "Line In"
			upd.AudioIn = &s
		} else {
			s := "Mic By Camera"
			upd.AudioIn = &s
		}
	} else if req.MicInputType != nil {
		if *req.MicInputType == 1 {
			s := "Line In"
			upd.AudioIn = &s
		} else {
			s := "Mic By Camera"
			upd.AudioIn = &s
		}
	}
	if req.NoiseReduction != nil {
		upd.NoiseReduction = req.NoiseReduction
	} else if req.NoiseFilter != nil {
		upd.NoiseReduction = req.NoiseFilter
	}
	if req.AlarmSoundMode != nil {
		sirenOn := *req.AlarmSoundMode != 2
		upd.SirenSwitch = &sirenOn
	}

	after, err := r.client.SetAudioConfigFull(ctx, ch, upd)
	if err != nil {
		return HikAudioConfig{}, wrapRaysharpErr("SetAudioConfigFull", err)
	}
	return mapRaysharpAudioToConfig(after), nil
}

// ============================================================================
// 3. Full OSD Configuration (Shared /api/osd-config — native 704x576 coords)
// ============================================================================

func rsDateFormatToOSDType(df string) int {
	switch strings.ToUpper(strings.TrimSpace(df)) {
	case "MM-DD-YYYY":
		return 1
	case "DD-MM-YYYY":
		return 4
	case "DD/MM/YYYY":
		return 5
	case "MM/DD/YYYY":
		return 6
	case "YYYY/MM/DD":
		return 7
	default: // YYYY-MM-DD
		return 0
	}
}

func rsOSDTypeToDateFormat(osdType int) string {
	switch osdType {
	case 1, 6:
		return "MM/DD/YYYY"
	case 4, 5:
		return "DD/MM/YYYY"
	default:
		return "YYYY-MM-DD"
	}
}

func rsFormatCanonicalTimeFormat(df string, tf int) string {
	datePart := "yyyy-MM-dd"
	switch strings.ToUpper(strings.TrimSpace(df)) {
	case "MM/DD/YYYY":
		datePart = "MM/dd/yyyy"
	case "DD/MM/YYYY":
		datePart = "dd/MM/yyyy"
	case "YYYY/MM/DD":
		datePart = "yyyy/MM/dd"
	}
	if tf == 12 {
		return datePart + " hh:mm:ss tt"
	}
	return datePart + " HH:mm:ss"
}

func mapRaysharpOSDToConfig(full raysharp.FullOSDConfig) OSDConfigInfo {
	return OSDConfigInfo{
		ChannelName:  full.NameText,
		ShowName:     full.NameShow,
		NameX:        full.NamePos.X,
		NameY:        full.NamePos.Y,
		ShowDateTime: full.DateTimeShow,
		OSDX:         full.DateTimePos.X,
		OSDY:         full.DateTimePos.Y,
		OSDType:      rsDateFormatToOSDType(full.DateFormat),
		ShowWeek:     full.ShowWeek,
		Hour12:       full.TimeFormat == 12,
		OSDAttrib:    4,
		LogoOverlay:  LogoOverlayInfo{Supported: false},
		TimeFormat:   rsFormatCanonicalTimeFormat(full.DateFormat, full.TimeFormat),
	}
}

func (r *raysharpCamera) GetOSDConfig(ctx context.Context, channel int) (OSDConfigInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	full, err := r.client.GetFullOSD(ctx, ch)
	if err != nil {
		return OSDConfigInfo{}, wrapRaysharpErr("GetFullOSD", err)
	}
	return mapRaysharpOSDToConfig(full), nil
}

func (r *raysharpCamera) SetOSDConfig(ctx context.Context, channel int, req OSDConfigUpdate) (OSDConfigInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	if req.NameX != nil && (*req.NameX < 0 || *req.NameX > raysharp.CanonicalPALWidth) {
		return OSDConfigInfo{}, fmt.Errorf("nameX %d out of range [0..%d]: %w", *req.NameX, raysharp.CanonicalPALWidth, ErrInvalidParam)
	}
	if req.NameY != nil && (*req.NameY < 0 || *req.NameY > raysharp.CanonicalPALHeight) {
		return OSDConfigInfo{}, fmt.Errorf("nameY %d out of range [0..%d]: %w", *req.NameY, raysharp.CanonicalPALHeight, ErrInvalidParam)
	}
	if req.OSDX != nil && (*req.OSDX < 0 || *req.OSDX > raysharp.CanonicalPALWidth) {
		return OSDConfigInfo{}, fmt.Errorf("osdX %d out of range [0..%d]: %w", *req.OSDX, raysharp.CanonicalPALWidth, ErrInvalidParam)
	}
	if req.OSDY != nil && (*req.OSDY < 0 || *req.OSDY > raysharp.CanonicalPALHeight) {
		return OSDConfigInfo{}, fmt.Errorf("osdY %d out of range [0..%d]: %w", *req.OSDY, raysharp.CanonicalPALHeight, ErrInvalidParam)
	}
	if req.OSDType != nil && (*req.OSDType < 0 || *req.OSDType > 7) {
		return OSDConfigInfo{}, fmt.Errorf("osdType %d out of range [0..7]: %w", *req.OSDType, ErrInvalidParam)
	}

	upd := raysharp.FullOSDUpdate{
		NameShow:     req.ShowName,
		NameText:     req.ChannelName,
		NameX:        req.NameX,
		NameY:        req.NameY,
		DateTimeShow: req.ShowDateTime,
		DateTimeX:    req.OSDX,
		DateTimeY:    req.OSDY,
		ShowWeek:     req.ShowWeek,
	}
	if req.TimeFormat != nil {
		low := strings.ToLower(strings.TrimSpace(*req.TimeFormat))
		switch {
		case strings.HasPrefix(low, "mm/dd/yyyy"), strings.HasPrefix(low, "mm-dd-yyyy"):
			df := "MM/DD/YYYY"
			upd.DateFormat = &df
		case strings.HasPrefix(low, "dd/mm/yyyy"), strings.HasPrefix(low, "dd-mm-yyyy"):
			df := "DD/MM/YYYY"
			upd.DateFormat = &df
		case strings.HasPrefix(low, "yyyy-mm-dd"), strings.HasPrefix(low, "yyyy/mm/dd"):
			df := "YYYY-MM-DD"
			upd.DateFormat = &df
		}
		if strings.Contains(*req.TimeFormat, "hh:") || strings.Contains(low, "tt") || low == "12" {
			tf := 12
			upd.TimeFormat = &tf
		} else if strings.Contains(*req.TimeFormat, "HH:") || low == "24" {
			tf := 24
			upd.TimeFormat = &tf
		}
	}
	if req.OSDType != nil {
		df := rsOSDTypeToDateFormat(*req.OSDType)
		upd.DateFormat = &df
	}
	if req.Hour12 != nil {
		tf := 24
		if *req.Hour12 {
			tf = 12
		}
		upd.TimeFormat = &tf
	}

	after, err := r.client.SetFullOSD(ctx, ch, upd)
	if err != nil {
		return OSDConfigInfo{}, wrapRaysharpErr("SetFullOSD", err)
	}
	return mapRaysharpOSDToConfig(after), nil
}

// ============================================================================
// 4. Privacy Mask (Shared /api/privacy-mask — native 704x576 VideoCover)
// ============================================================================

func mapRaysharpPrivacyMaskToConfig(pm raysharp.PrivacyMaskConfig) PrivacyMaskConfig {
	zones := make([]PrivacyMaskZone, 0, len(pm.Zones))
	for _, z := range pm.Zones {
		zones = append(zones, PrivacyMaskZone{
			X: z.Rect.Left,
			Y: z.Rect.Top,
			W: z.Rect.Width,
			H: z.Rect.Height,
		})
	}
	maxZones := pm.MaxZones
	if maxZones <= 0 {
		maxZones = 4
	}
	return PrivacyMaskConfig{
		Enabled:  pm.Enabled,
		MaxZones: maxZones,
		CanvasW:  raysharp.CanonicalPALWidth,
		CanvasH:  raysharp.CanonicalPALHeight,
		Zones:    zones,
	}
}

func (r *raysharpCamera) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	pm, err := r.client.GetPrivacyMask(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapRaysharpErr("GetPrivacyMask", err)
	}
	return mapRaysharpPrivacyMaskToConfig(pm), nil
}

func (r *raysharpCamera) SetPrivacyMask(ctx context.Context, channel int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	var rects *[]raysharp.PrivacyMaskRect
	if req.Zones != nil {
		in := *req.Zones
		converted := make([]raysharp.PrivacyMaskRect, 0, len(in))
		for i, z := range in {
			if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 ||
				z.X+z.W > raysharp.CanonicalPALWidth || z.Y+z.H > raysharp.CanonicalPALHeight {
				return PrivacyMaskConfig{}, fmt.Errorf("privacy mask zone[%d] %+v out of 704x576 bounds: %w", i, z, ErrInvalidParam)
			}
			converted = append(converted, raysharp.PrivacyMaskRect{
				Left:   z.X,
				Top:    z.Y,
				Width:  z.W,
				Height: z.H,
			})
		}
		rects = &converted
	}
	after, err := r.client.SetPrivacyMask(ctx, ch, req.Enabled, rects)
	if err != nil {
		return PrivacyMaskConfig{}, wrapRaysharpErr("SetPrivacyMask", err)
	}
	return mapRaysharpPrivacyMaskToConfig(after), nil
}

// ============================================================================
// 5. Motion Detection (Shared /api/motion — 30x44 <-> 18x22 + AlarmLinkage)
// ============================================================================

func rsMotionSensToCanon(raw1To8 int) int {
	if raw1To8 <= 1 {
		return 0
	}
	if raw1To8 >= 8 {
		return 5
	}
	return clampIntRange(((raw1To8-1)*5+3)/7, 0, 5)
}

func rsCanonSensToMotion(canon0To5 int) int {
	return clampIntRange(1+(canon0To5*7+2)/5, 1, 8)
}

func mapRaysharpMotionToConfig(m raysharp.MotionConfig) MotionConfigInfo {
	sup := true
	return MotionConfigInfo{
		Enabled:        m.Enabled,
		Sensitivity:    rsMotionSensToCanon(m.SensitivityRaw),
		FullScreen:     m.FullScreen,
		Grid:           m.Grid,
		CellCount:      m.CellCount,
		RecordTrigger:  m.RecordTrigger,
		NotifyCenter:   m.NotifyCenter,
		AudibleWarning: m.AudibleWarning,
		MonitorWarning: m.MonitorWarning,
		EmailWarning:   m.EmailWarning,
		Schedule24x7:   m.Schedule24x7,
		Supported:      &sup,
	}
}

func (r *raysharpCamera) GetMotionConfig(ctx context.Context, channel int) (MotionConfigInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	m, err := r.client.GetMotionConfig(ctx, ch)
	if err != nil {
		return MotionConfigInfo{}, wrapRaysharpErr("GetMotionConfig", err)
	}
	return mapRaysharpMotionToConfig(m), nil
}

func (r *raysharpCamera) SetMotionConfig(ctx context.Context, channel int, req MotionConfigUpdate) (MotionConfigInfo, error) {
	ch, err := r.raysharpChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	upd := raysharp.MotionConfigUpdate{
		Enabled:        req.Enabled,
		FullScreen:     req.FullScreen,
		RecordTrigger:  req.RecordTrigger,
		NotifyCenter:   req.NotifyCenter,
		AudibleWarning: req.AudibleWarning,
		MonitorWarning: req.MonitorWarning,
		EmailWarning:   req.EmailWarning,
		Schedule24x7:   req.Schedule24x7,
	}
	if req.Sensitivity != nil {
		if *req.Sensitivity < 0 || *req.Sensitivity > 5 {
			return MotionConfigInfo{}, fmt.Errorf("sensitivity %d out of range [0..5]: %w", *req.Sensitivity, ErrInvalidParam)
		}
		raw := rsCanonSensToMotion(*req.Sensitivity)
		upd.SensitivityRaw = &raw
	}
	if req.Grid != nil {
		rows := len(req.Grid)
		if rows == 0 {
			return MotionConfigInfo{}, fmt.Errorf("motion grid cannot be empty: %w", ErrInvalidParam)
		}
		cols := len(req.Grid[0])
		if cols == 0 {
			return MotionConfigInfo{}, fmt.Errorf("motion grid columns cannot be empty: %w", ErrInvalidParam)
		}
		for i, row := range req.Grid {
			if len(row) != cols {
				return MotionConfigInfo{}, fmt.Errorf("motion grid row %d len %d != %d: %w", i, len(row), cols, ErrInvalidParam)
			}
		}
		upd.Grid = req.Grid
	}

	after, err := r.client.SetMotionConfig(ctx, ch, upd)
	if err != nil {
		return MotionConfigInfo{}, wrapRaysharpErr("SetMotionConfig", err)
	}
	return mapRaysharpMotionToConfig(after), nil
}

// ============================================================================
// 6. System Exceptions (AlarmConfig/Exception — 200 on NVR, 404 ErrUnsupported on IPC)
// ============================================================================

func mapRaysharpExceptionsToConfig(entries []raysharp.ExceptionEntry) ExceptionsConfig {
	items := make([]ExceptionItem, 0, len(entries))
	for _, e := range entries {
		label := rsExceptionLabels[e.CanonicalKey]
		if label == "" {
			label = e.CanonicalKey
		}
		items = append(items, ExceptionItem{
			Key:            e.CanonicalKey,
			Label:          label,
			MonitorWarning: e.MonitorWarning,
			AudibleWarning: e.AudibleWarning,
			NotifyCenter:   e.NotifyCenter,
			AlarmOut:       e.AlarmOut,
			Email:          e.Email,
		})
	}
	return ExceptionsConfig{Items: items}
}

func (r *raysharpCamera) GetExceptions(ctx context.Context) (ExceptionsConfig, error) {
	entries, err := r.client.GetExceptions(ctx)
	if err != nil {
		return ExceptionsConfig{}, wrapRaysharpErr("GetExceptions", err)
	}
	return mapRaysharpExceptionsToConfig(entries), nil
}

func (r *raysharpCamera) SetExceptions(ctx context.Context, req ExceptionsUpdate) (ExceptionsConfig, error) {
	updates := make([]raysharp.ExceptionEntry, 0, len(req.Items))
	for i, it := range req.Items {
		if _, ok := rsExceptionLabels[it.Key]; !ok {
			return ExceptionsConfig{}, fmt.Errorf("exceptions item %d unknown key %q: %w", i, it.Key, ErrInvalidParam)
		}
		updates = append(updates, raysharp.ExceptionEntry{
			CanonicalKey:   it.Key,
			Switch:         it.MonitorWarning || it.AudibleWarning || it.NotifyCenter || it.AlarmOut || it.Email,
			MonitorWarning: it.MonitorWarning,
			AudibleWarning: it.AudibleWarning,
			NotifyCenter:   it.NotifyCenter,
			AlarmOut:       it.AlarmOut,
			Email:          it.Email,
		})
	}
	after, err := r.client.SetExceptions(ctx, updates)
	if err != nil {
		return ExceptionsConfig{}, wrapRaysharpErr("SetExceptions", err)
	}
	return mapRaysharpExceptionsToConfig(after), nil
}

// ============================================================================
// 7. Cloud / P2P (Raysharp P2P via NetworkConfig/NetBase + SystemInfo/Base)
// ============================================================================

func mapRaysharpCloudToInfo(p raysharp.CloudP2PConfig) EzvizCloudInfo {
	devStatus := 0
	if p.Online {
		devStatus = 1
	}
	return EzvizCloudInfo{
		Enabled:      p.Enabled,
		Online:       p.Online,
		DevStatus:    devStatus,
		Domain:       p.P2PID,
		NetMode:      1,
		EnableTiming: false,
		HasVerifCode: false,
		CloudType:    "raysharp_p2p",
	}
}

func (r *raysharpCamera) GetEzvizCloud(ctx context.Context) (EzvizCloudInfo, error) {
	p, err := r.client.GetCloudP2P(ctx)
	if err != nil {
		return EzvizCloudInfo{}, wrapRaysharpErr("GetCloudP2P", err)
	}
	return mapRaysharpCloudToInfo(p), nil
}

func (r *raysharpCamera) SetEzvizCloud(ctx context.Context, req EzvizCloudUpdate) (EzvizCloudInfo, error) {
	if req.CloudType != nil {
		ct := strings.ToLower(strings.TrimSpace(*req.CloudType))
		if ct != "" && ct != "raysharp_p2p" && ct != "raysharp" {
			return EzvizCloudInfo{}, fmt.Errorf("cloudType %q unsupported on Raysharp (want raysharp_p2p): %w", *req.CloudType, ErrInvalidParam)
		}
	}
	if req.Enabled == nil {
		return r.GetEzvizCloud(ctx)
	}
	after, err := r.client.SetCloudP2P(ctx, *req.Enabled)
	if err != nil {
		return EzvizCloudInfo{}, wrapRaysharpErr("SetCloudP2P", err)
	}
	return mapRaysharpCloudToInfo(after), nil
}

// ============================================================================
// 8. Network Advanced (NetBase ports/UPnP + https + Rtsp)
// ============================================================================

func mapRaysharpNetAdvToInfo(n raysharp.NetworkAdvancedConfig) NetworkAdvancedInfo {
	mappings := make([]UPnPPortMapping, 0, len(n.Ports))
	for _, p := range n.Ports {
		mappings = append(mappings, UPnPPortMapping{
			ServiceName: p.Service,
			Protocol:    p.Protocol,
			InnerPort:   p.InternalPort,
			OuterPort:   p.ExternalPort,
			Status:      p.UPnPStatus,
		})
	}
	return NetworkAdvancedInfo{
		RTSPPort:                   n.RTSPPort,
		HTTPPort:                   n.HTTPPort,
		SDKPort:                    n.ClientPort,
		MTU:                        1500,
		UPnPEnabled:                n.UPnPEnabled,
		NATEnabled:                 n.UPnPEnabled,
		RebootRequiredOnPortChange: true,
		HTTPSPort:                  n.HTTPSPort,
		HTTPSEnabled:               n.HTTPSEnabled,
		RTSPEnabled:                n.RTSPEnabled,
		DefaultInterface:           n.DefaultInterface,
		UPnPWorking:                n.UPnPWorking,
		UPnPInnerIP:                n.UPnPInnerIP,
		UPnPOuterIP:                n.UPnPOuterIP,
		UPnPMappings:               mappings,
	}
}

func (r *raysharpCamera) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedInfo, error) {
	n, err := r.client.GetNetworkAdvanced(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, wrapRaysharpErr("GetNetworkAdvanced", err)
	}
	return mapRaysharpNetAdvToInfo(n), nil
}

func (r *raysharpCamera) SetNetworkAdvanced(ctx context.Context, req NetworkAdvancedUpdate) (NetworkAdvancedInfo, bool, error) {
	checkPort := func(name string, p *int) error {
		if p != nil && (*p < 1 || *p > 65535) {
			return fmt.Errorf("%s %d must be 1..65535: %w", name, *p, ErrInvalidParam)
		}
		return nil
	}
	for _, item := range []struct {
		name string
		port *int
	}{
		{"rtspPort", req.RTSPPort},
		{"httpPort", req.HTTPPort},
		{"sdkPort", req.SDKPort},
		{"dvripPort", req.DVRIPPort},
		{"httpsPort", req.HTTPSPort},
	} {
		if err := checkPort(item.name, item.port); err != nil {
			return NetworkAdvancedInfo{}, false, err
		}
	}
	if req.MTU != nil && (*req.MTU < 576 || *req.MTU > 1500) {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("mtu %d must be 576..1500: %w", *req.MTU, ErrInvalidParam)
	}

	clientPort := req.SDKPort
	if clientPort == nil {
		clientPort = req.DVRIPPort
	}
	upnp := req.UPnPEnabled
	if upnp == nil {
		upnp = req.NATEnabled
	}
	after, rebootRec, err := r.client.SetNetworkAdvanced(ctx, raysharp.NetworkAdvancedUpdate{
		HTTPPort:     req.HTTPPort,
		RTSPPort:     req.RTSPPort,
		HTTPSPort:    req.HTTPSPort,
		ClientPort:   clientPort,
		UPnPEnabled:  upnp,
		HTTPSEnabled: req.HTTPSEnabled,
		RTSPEnabled:  req.RTSPEnabled,
	})
	if err != nil {
		return NetworkAdvancedInfo{}, false, wrapRaysharpErr("SetNetworkAdvanced", err)
	}
	return mapRaysharpNetAdvToInfo(after), rebootRec, nil
}

// ============================================================================
// 9. Security Configuration
// ============================================================================

func mapRaysharpSecurityToInfo(s raysharp.SecurityConfig) SecurityConfigInfo {
	return SecurityConfigInfo{
		DeviceName:           s.DeviceName,
		RecycleRecord:        s.RecycleRecord,
		WebAuth:              1, // Raysharp enforces HTTP Digest + Cookie + CSRF
		RTSPAuth:             s.RTSPAuthMode,
		StreamEncryptEnabled: s.StreamEncryptEnabled,
		ONVIFEnabled:         s.ONVIFEnabled,
		AccessFilterEnabled:  s.IPFilterEnabled,
		AccessFilterType:     s.IPFilterType,
		AuthorityLimited:     s.AuthorityLimited,
		DeniedTables:         s.DeniedTables,
	}
}

func (r *raysharpCamera) GetSecurityConfig(ctx context.Context) (SecurityConfigInfo, error) {
	s, err := r.client.GetSecurity(ctx)
	if err != nil {
		return SecurityConfigInfo{}, wrapRaysharpErr("GetSecurity", err)
	}
	return mapRaysharpSecurityToInfo(s), nil
}

func (r *raysharpCamera) SetSecurityConfig(ctx context.Context, req SecurityConfigUpdate) (SecurityConfigInfo, error) {
	if req.DeviceName != nil && len(*req.DeviceName) > 64 {
		return SecurityConfigInfo{}, fmt.Errorf("deviceName length %d exceeds 64 bytes: %w", len(*req.DeviceName), ErrInvalidParam)
	}
	if req.RTSPAuth != nil && (*req.RTSPAuth < 0 || *req.RTSPAuth > 2) {
		return SecurityConfigInfo{}, fmt.Errorf("rtspAuth %d out of range [0..2]: %w", *req.RTSPAuth, ErrInvalidParam)
	}

	upd := raysharp.SecurityUpdate{
		DeviceName:           req.DeviceName,
		RecycleRecord:        req.RecycleRecord,
		StreamEncryptEnabled: req.StreamEncryptEnabled,
		IPFilterEnabled:      req.AccessFilterEnabled,
		ONVIFEnabled:         req.ONVIFEnabled,
		RTSPAuthMode:         req.RTSPAuth,
	}
	hasWrite := upd.DeviceName != nil || upd.RecycleRecord != nil || upd.StreamEncryptEnabled != nil ||
		upd.IPFilterEnabled != nil || upd.ONVIFEnabled != nil || upd.RTSPAuthMode != nil
	if !hasWrite {
		return r.GetSecurityConfig(ctx)
	}
	after, err := r.client.SetSecurity(ctx, upd)
	if err != nil {
		return SecurityConfigInfo{}, wrapRaysharpErr("SetSecurity", err)
	}
	return mapRaysharpSecurityToInfo(after), nil
}

// ============================================================================
// 10. Zone & DST (SystemConfig/DateTime + SystemConfig/DST)
// ============================================================================

func rsDSTPointToInfo(pt *raysharp.DSTPoint) *DSTTimePointInfo {
	if pt == nil {
		return nil
	}
	return &DSTTimePointInfo{
		Month:    pt.Month,
		WeekNo:   pt.WeekNo,
		WeekDate: pt.WeekDate,
		Hour:     pt.Hour,
		Minute:   pt.Minute,
	}
}

func infoDSTPointToRS(pt *DSTTimePointInfo) *raysharp.DSTPoint {
	if pt == nil {
		return nil
	}
	return &raysharp.DSTPoint{
		Month:    pt.Month,
		WeekNo:   pt.WeekNo,
		WeekDate: pt.WeekDate,
		Hour:     pt.Hour,
		Minute:   pt.Minute,
	}
}

func validateRSDSTPoint(name string, pt *DSTTimePointInfo) error {
	if pt == nil {
		return nil
	}
	if pt.Month < 1 || pt.Month > 12 {
		return fmt.Errorf("%s.month %d out of range [1..12]: %w", name, pt.Month, ErrInvalidParam)
	}
	if pt.WeekNo < 1 || pt.WeekNo > 5 {
		return fmt.Errorf("%s.weekNo %d out of range [1..5]: %w", name, pt.WeekNo, ErrInvalidParam)
	}
	if pt.WeekDate < 0 || pt.WeekDate > 6 {
		return fmt.Errorf("%s.weekDate %d out of range [0..6]: %w", name, pt.WeekDate, ErrInvalidParam)
	}
	if pt.Hour < 0 || pt.Hour > 23 {
		return fmt.Errorf("%s.hour %d out of range [0..23]: %w", name, pt.Hour, ErrInvalidParam)
	}
	if pt.Minute < 0 || pt.Minute > 59 {
		return fmt.Errorf("%s.minute %d out of range [0..59]: %w", name, pt.Minute, ErrInvalidParam)
	}
	return nil
}

func mapRaysharpZoneToInfo(z raysharp.ZoneAndDSTConfig) ZoneAndDSTInfo {
	return ZoneAndDSTInfo{
		TimezoneIndex: z.OffsetHour,
		DSTEnabled:    z.DSTEnabled,
		DSTBiasMin:    z.DSTBiasMin,
		BeginPoint:    rsDSTPointToInfo(z.BeginPoint),
		EndPoint:      rsDSTPointToInfo(z.EndPoint),
	}
}

func (r *raysharpCamera) GetZoneAndDST(ctx context.Context) (ZoneAndDSTInfo, error) {
	z, err := r.client.GetZoneAndDST(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapRaysharpErr("GetZoneAndDST", err)
	}
	return mapRaysharpZoneToInfo(z), nil
}

func (r *raysharpCamera) SetZoneAndDST(ctx context.Context, req ZoneAndDSTUpdate) (ZoneAndDSTInfo, error) {
	if req.TimezoneIndex != nil && (*req.TimezoneIndex < -12 || *req.TimezoneIndex > 13) {
		return ZoneAndDSTInfo{}, fmt.Errorf("timezoneIndex %d out of range [-12..13]: %w", *req.TimezoneIndex, ErrInvalidParam)
	}
	if req.DSTBiasMin != nil && (*req.DSTBiasMin < 0 || *req.DSTBiasMin > 255) {
		return ZoneAndDSTInfo{}, fmt.Errorf("dstBiasMin %d out of range [0..255]: %w", *req.DSTBiasMin, ErrInvalidParam)
	}
	if err := validateRSDSTPoint("beginPoint", req.BeginPoint); err != nil {
		return ZoneAndDSTInfo{}, err
	}
	if err := validateRSDSTPoint("endPoint", req.EndPoint); err != nil {
		return ZoneAndDSTInfo{}, err
	}

	after, err := r.client.SetZoneAndDST(ctx, raysharp.ZoneAndDSTUpdate{
		OffsetHour: req.TimezoneIndex,
		DSTEnabled: req.DSTEnabled,
		DSTBiasMin: req.DSTBiasMin,
		BeginPoint: infoDSTPointToRS(req.BeginPoint),
		EndPoint:   infoDSTPointToRS(req.EndPoint),
	})
	if err != nil {
		return ZoneAndDSTInfo{}, wrapRaysharpErr("SetZoneAndDST", err)
	}
	return mapRaysharpZoneToInfo(after), nil
}

// ============================================================================
// 11. Dynamic Capabilities (Shared /api/capabilities)
// ============================================================================

func (r *raysharpCamera) GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error) {
	caps, err := r.client.GetCapabilities(ctx)
	if err != nil {
		return DeviceCapabilitiesInfo{}, wrapRaysharpErr("GetCapabilities", err)
	}
	supportsNVR := caps.SupportsNVRChannels || r.device.IsNVR
	audioCodecs := nonNilStrings(caps.AudioCodecs)
	voiceTalk := append([]string(nil), audioCodecs...)
	return DeviceCapabilitiesInfo{
		Resolutions:               nonNilStrings(caps.Resolutions),
		VideoCodecs:               nonNilStrings(caps.VideoCodecs),
		AudioCodecs:               audioCodecs,
		VoiceTalkCodecs:           voiceTalk,
		HasWDR:                    caps.HasWDR,
		HasHLC:                    caps.HasHLC,
		HasSmartIR:                caps.HasSmartIR,
		HasPrivacyMask:            caps.HasPrivacyMask,
		HasLogoOverlay:            false,
		ShowStringNumber:          2,
		PTZSupported:              caps.PTZSupported,
		MaxPresets:                255,
		EventTypes:                nonNilStrings(caps.EventTypes),
		QuotaRatioSupported:       false,
		Vendor:                    "raysharp",
		MaxPTZSpeed:               8,
		SupportsDeterrenceLight:   caps.SupportsDeterrenceLight,
		SupportsDeterrenceSpeaker: caps.SupportsDeterrenceSpeaker,
		SupportsSMD:               caps.SupportsSMD,
		SupportsImouSmartTrack:    caps.SupportsSmartTrack,
		SupportsImouLensMask:      !supportsNVR && caps.SupportsLensMask,
		SupportsSMART:             false, // Raysharp HTTP API exposes no raw S.M.A.R.T. attributes
		SupportsNVRChannels:       supportsNVR,
		SupportsAuditLogs:         true,
		SupportsUsersSessions:     true,
		SupportsRecordSchedule:    true,
		SupportsSecurity:          true,
		SupportsExceptions:        caps.SupportsExceptions || supportsNVR,
	}, nil
}
