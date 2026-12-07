package camera

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

// Compile-time interface conformance checks for all 12 shared camera_ivms_types.go
// interfaces on *xiongmaiCamera.
var (
	_ RecordScheduleManager  = (*xiongmaiCamera)(nil)
	_ StorageWorkModeManager = (*xiongmaiCamera)(nil)
	_ HikAudioManager        = (*xiongmaiCamera)(nil)
	_ OSDConfigManager       = (*xiongmaiCamera)(nil)
	_ PrivacyMaskManager     = (*xiongmaiCamera)(nil)
	_ MotionManager          = (*xiongmaiCamera)(nil)
	_ ExceptionManager       = (*xiongmaiCamera)(nil)
	_ EzvizCloudManager      = (*xiongmaiCamera)(nil)
	_ NetworkAdvancedManager = (*xiongmaiCamera)(nil)
	_ SecurityManager        = (*xiongmaiCamera)(nil)
	_ ZoneDSTManager         = (*xiongmaiCamera)(nil)
	_ CapabilitiesManager    = (*xiongmaiCamera)(nil)
)

var xiongmaiDefaultAudioCodecs = []string{"G.711A"}

var xiongmaiExceptionLabels = map[string]string{
	"diskFull":     "Ổ đầy",
	"diskError":    "Lỗi thẻ nhớ / ổ cứng",
	"diskNotExist": "Không có ổ cứng / thẻ nhớ",
	"nicBroken":    "Mất kết nối mạng",
	"ipConflict":   "Trùng địa chỉ IP",
}

// ============================================================================
// 1. Record Schedule & Storage WorkMode / Property
// ============================================================================

func xmPreRecordSecToIdx(sec int) int {
	switch {
	case sec <= 0:
		return 0
	case sec <= 5:
		return 1
	case sec <= 10:
		return 2
	case sec <= 15:
		return 3
	case sec <= 20:
		return 4
	case sec <= 25:
		return 5
	case sec <= 30:
		return 6
	default:
		return 7
	}
}

func xmPreRecordIdxToSec(val int) int {
	switch val {
	case 0:
		return 0
	case 1:
		return 5
	case 2:
		return 10
	case 3:
		return 15
	case 4:
		return 20
	case 5:
		return 25
	case 6, 7:
		return 30
	default:
		return val
	}
}

func parseXMTimeSlot(slot string) (flag int, seg RecordSegmentInfo, ok bool) {
	fields := strings.Fields(strings.TrimSpace(slot))
	if len(fields) < 2 {
		return 0, RecordSegmentInfo{}, false
	}
	f, err := strconv.Atoi(fields[0])
	if err != nil {
		return 0, RecordSegmentInfo{}, false
	}
	startStr, stopStr, hasDash := strings.Cut(fields[1], "-")
	if !hasDash {
		return 0, RecordSegmentInfo{}, false
	}
	sp := strings.Split(startStr, ":")
	ep := strings.Split(stopStr, ":")
	if len(sp) < 2 || len(ep) < 2 {
		return 0, RecordSegmentInfo{}, false
	}
	sh, err1 := strconv.Atoi(sp[0])
	sm, err2 := strconv.Atoi(sp[1])
	eh, err3 := strconv.Atoi(ep[0])
	em, err4 := strconv.Atoi(ep[1])
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return 0, RecordSegmentInfo{}, false
	}
	return f, RecordSegmentInfo{
		StartH: sh,
		StartM: sm,
		StopH:  eh,
		StopM:  em,
	}, true
}

func formatXMTimeSlot(flag int, seg RecordSegmentInfo) string {
	return fmt.Sprintf("%d %02d:%02d:00-%02d:%02d:00", flag, seg.StartH, seg.StartM, seg.StopH, seg.StopM)
}

func buildXMUniformRecordGrid(mask uint32, active bool) ([][]uint32, [][]string) {
	masks := make([][]uint32, 7)
	ts := make([][]string, 7)
	for d := 0; d < 7; d++ {
		masks[d] = make([]uint32, 6)
		ts[d] = make([]string, 6)
		for p := 0; p < 6; p++ {
			if p == 0 && active {
				masks[d][p] = mask
				ts[d][p] = "1 00:00:00-24:00:00"
			} else {
				masks[d][p] = 0
				ts[d][p] = "0 00:00:00-24:00:00"
			}
		}
	}
	return masks, ts
}

func xmScheduleToDaysAndMode(rec xiongmai.RecordSchedule) ([]RecordDayInfo, string) {
	days := make([]RecordDayInfo, 7)
	allCont := true
	allEvent := true
	anyActive := false

	for canonDay := 0; canonDay < 7; canonDay++ {
		// Canon: 0=Mon..5=Sat, 6=Sun; Xiongmai: 0=Sun, 1=Mon..6=Sat.
		xmDay := (canonDay + 1) % 7
		dayInfo := RecordDayInfo{
			Day:      canonDay,
			Segments: []RecordSegmentInfo{},
		}
		dayHasContFull := false
		dayHasEventFull := false

		for p := 0; p < 6; p++ {
			var mask uint32
			if xmDay < len(rec.Mask) && p < len(rec.Mask[xmDay]) {
				mask = rec.Mask[xmDay][p]
			}
			if mask == 0 {
				continue
			}
			var seg RecordSegmentInfo
			if xmDay < len(rec.TimeSection) && p < len(rec.TimeSection[xmDay]) {
				_, parsed, ok := parseXMTimeSlot(rec.TimeSection[xmDay][p])
				if ok {
					seg = parsed
				} else {
					seg = RecordSegmentInfo{StartH: 0, StartM: 0, StopH: 24, StopM: 0}
				}
			} else {
				seg = RecordSegmentInfo{StartH: 0, StartM: 0, StopH: 24, StopM: 0}
			}
			if (mask & xiongmai.RecordMaskRegular) != 0 {
				seg.RecordType = 0
			} else {
				seg.RecordType = 1
			}
			anyActive = true
			dayInfo.Segments = append(dayInfo.Segments, seg)

			isFullDay := seg.StartH == 0 && seg.StartM == 0 && (seg.StopH == 24 || (seg.StopH == 23 && seg.StopM == 59))
			if isFullDay {
				if (mask & xiongmai.RecordMaskRegular) != 0 {
					dayHasContFull = true
					dayInfo.AllDay = true
					dayInfo.RecordType = 0
				} else if (mask & (xiongmai.RecordMaskDetect | xiongmai.RecordMaskAlarm)) != 0 {
					dayHasEventFull = true
					dayInfo.AllDay = true
					dayInfo.RecordType = 1
				}
			}
		}
		if !dayHasContFull {
			allCont = false
		}
		if !dayHasEventFull {
			allEvent = false
		}
		days[canonDay] = dayInfo
	}

	mode := "custom"
	switch {
	case strings.EqualFold(rec.RecordMode, xiongmai.RecordModeClosed):
		mode = "off"
	case strings.EqualFold(rec.RecordMode, xiongmai.RecordModeManual):
		mode = "continuous"
	case allCont && anyActive:
		mode = "continuous"
	case allEvent && anyActive:
		mode = "event"
	case !anyActive:
		mode = "off"
	}
	return days, mode
}

func (x *xiongmaiCamera) GetRecordSchedule(ctx context.Context, channel int) (RecordScheduleInfo, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}
	rec, err := x.client.GetRecordSchedule(ctx, ch)
	if err != nil {
		return RecordScheduleInfo{}, wrapXiongmaiErr("GetRecordSchedule", err)
	}

	days, mode := xmScheduleToDaysAndMode(rec)
	devName := strings.TrimSpace(rec.DeviceName)
	if devName == "" {
		devName = x.device.Name
	}
	if devName == "" {
		devName = x.device.Host
	}

	ws := RecordWorkStateInfo{
		Recording:    rec.WorkState.Recording,
		SignalOK:     true,
		BitrateKbps:  rec.WorkState.BitrateKbps,
		DiskStatus:   rec.WorkState.Storage.Status,
		DiskVolumeMB: int(rec.WorkState.Storage.TotalMB),
		DiskFreeMB:   int(rec.WorkState.Storage.FreeMB),
	}

	enabled := !strings.EqualFold(rec.RecordMode, xiongmai.RecordModeClosed) && mode != "off"
	return RecordScheduleInfo{
		Enabled:       enabled,
		Mode:          mode,
		AudioRec:      true,
		RedundancyRec: rec.Redundancy,
		PreRecord:     xmPreRecordSecToIdx(rec.PreRecord),
		RecordDelay:   0,
		StreamType:    0,
		RecycleRecord: rec.OverWrite,
		DeviceName:    devName,
		Quota:         RecordQuotaInfo{Supported: false},
		WorkState:     ws,
		Days:          days,
		PacketLength:  rec.PacketLength,
	}, nil
}

func validateXMRecordSegment(day, idx int, seg RecordSegmentInfo) error {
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

func (x *xiongmaiCamera) SetRecordSchedule(ctx context.Context, channel int, req RecordScheduleUpdate) (RecordScheduleInfo, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}

	var upd xiongmai.RecordScheduleUpdate

	if req.Mode != nil {
		switch strings.ToLower(strings.TrimSpace(*req.Mode)) {
		case "continuous":
			m := xiongmai.RecordModeConfig
			upd.RecordMode = &m
			upd.Mask, upd.TimeSection = buildXMUniformRecordGrid(xiongmai.RecordMaskAll, true)
		case "event":
			m := xiongmai.RecordModeConfig
			upd.RecordMode = &m
			upd.Mask, upd.TimeSection = buildXMUniformRecordGrid(xiongmai.RecordMaskDetect|xiongmai.RecordMaskAlarm, true)
		case "off":
			m := xiongmai.RecordModeClosed
			upd.RecordMode = &m
		default:
			return RecordScheduleInfo{}, fmt.Errorf("record mode %q must be continuous, event, or off: %w", *req.Mode, ErrInvalidParam)
		}
	}
	if req.Enabled != nil && upd.RecordMode == nil {
		if *req.Enabled {
			m := xiongmai.RecordModeConfig
			upd.RecordMode = &m
		} else {
			m := xiongmai.RecordModeClosed
			upd.RecordMode = &m
		}
	}
	if req.RedundancyRec != nil {
		upd.Redundancy = req.RedundancyRec
	}
	if req.PreRecord != nil {
		if *req.PreRecord < 0 || *req.PreRecord > 60 {
			return RecordScheduleInfo{}, fmt.Errorf("preRecord %d out of range [0..60]: %w", *req.PreRecord, ErrInvalidParam)
		}
		sec := xmPreRecordIdxToSec(*req.PreRecord)
		upd.PreRecord = &sec
	}
	if req.StreamType != nil && (*req.StreamType < 0 || *req.StreamType > 2) {
		return RecordScheduleInfo{}, fmt.Errorf("streamType %d out of range [0..2]: %w", *req.StreamType, ErrInvalidParam)
	}
	if req.PacketLength != nil {
		if *req.PacketLength < 1 || *req.PacketLength > 120 {
			return RecordScheduleInfo{}, fmt.Errorf("packetLength %d out of range [1..120]: %w", *req.PacketLength, ErrInvalidParam)
		}
		upd.PacketLength = req.PacketLength
	}
	if req.PicRatio != nil && (*req.PicRatio < 0 || *req.PicRatio > 100) {
		return RecordScheduleInfo{}, fmt.Errorf("picRatio %d out of range [0..100]: %w", *req.PicRatio, ErrInvalidParam)
	}
	if req.RecRatio != nil && (*req.RecRatio < 0 || *req.RecRatio > 100) {
		return RecordScheduleInfo{}, fmt.Errorf("recRatio %d out of range [0..100]: %w", *req.RecRatio, ErrInvalidParam)
	}
	if req.RecycleRecord != nil {
		upd.OverWrite = req.RecycleRecord
	}

	if len(req.Days) > 0 {
		masks, ts := buildXMUniformRecordGrid(0, false)
		for _, day := range req.Days {
			if day.Day < 0 || day.Day > 6 {
				return RecordScheduleInfo{}, fmt.Errorf("day %d out of range [0..6]: %w", day.Day, ErrInvalidParam)
			}
			xmDay := (day.Day + 1) % 7
			if day.AllDay {
				var mask uint32 = xiongmai.RecordMaskAll
				if day.RecordType != 0 {
					mask = xiongmai.RecordMaskDetect | xiongmai.RecordMaskAlarm
				}
				masks[xmDay][0] = mask
				ts[xmDay][0] = "1 00:00:00-24:00:00"
				continue
			}
			for i, seg := range day.Segments {
				if i >= 6 {
					break
				}
				if verr := validateXMRecordSegment(day.Day, i, seg); verr != nil {
					return RecordScheduleInfo{}, verr
				}
				var mask uint32 = xiongmai.RecordMaskAll
				if seg.RecordType != 0 {
					mask = xiongmai.RecordMaskDetect | xiongmai.RecordMaskAlarm
				}
				masks[xmDay][i] = mask
				ts[xmDay][i] = formatXMTimeSlot(1, seg)
			}
		}
		upd.Mask = masks
		upd.TimeSection = ts
		if upd.RecordMode == nil {
			m := xiongmai.RecordModeConfig
			upd.RecordMode = &m
		}
	}

	if _, err := x.client.SetRecordSchedule(ctx, ch, upd); err != nil {
		return RecordScheduleInfo{}, wrapXiongmaiErr("SetRecordSchedule", err)
	}
	return x.GetRecordSchedule(ctx, channel)
}

func (x *xiongmaiCamera) SetStorageProperty(ctx context.Context, hdNo int, attr int, recycle *bool) error {
	if hdNo < 0 {
		return fmt.Errorf("hdNo %d must be >= 0: %w", hdNo, ErrInvalidParam)
	}
	var mode string
	switch attr {
	case 0:
		mode = "readwrite"
	case 1:
		mode = "redundant"
	case 2:
		mode = "readonly"
	default:
		return fmt.Errorf("attr %d must be 0 (ReadWrite), 1 (Redundant), or 2 (ReadOnly): %w", attr, ErrInvalidParam)
	}
	if err := x.client.SetStorageWorkMode(ctx, hdNo, 0, mode); err != nil {
		return wrapXiongmaiErr("SetStorageWorkMode", err)
	}
	if recycle != nil {
		if _, err := x.client.SetRecordSchedule(ctx, 0, xiongmai.RecordScheduleUpdate{OverWrite: recycle}); err != nil {
			return wrapXiongmaiErr("SetRecordSchedule(OverWrite)", err)
		}
	}
	return nil
}

func parseXiongmaiDiskSelector(diskName string) (physicalNo, partNo int, ok bool) {
	s := strings.ToLower(strings.TrimSpace(diskName))
	if s == "" {
		return 0, 0, false
	}
	// Optional explicit ":partNo" suffix (e.g. "Disk-0:1").
	if base, partStr, hasPart := strings.Cut(s, ":"); hasPart {
		p, err := strconv.Atoi(strings.TrimSpace(partStr))
		if err != nil || p < 0 {
			return 0, 0, false
		}
		partNo = p
		s = strings.TrimSpace(base)
	}
	if strings.HasPrefix(s, "/dev/sd") && len(s) == len("/dev/sd")+1 && s[len(s)-1] >= 'a' && s[len(s)-1] <= 'z' {
		return int(s[len(s)-1] - 'a'), partNo, true
	}
	for _, prefix := range []string{"disk-", "disk_", "hdd-", "hdd_", "sd-", "sd_"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimPrefix(s, prefix)
			break
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, 0, false
	}
	return n, partNo, true
}

func (x *xiongmaiCamera) SetStorageWorkMode(ctx context.Context, diskName, workMode string) error {
	physicalNo, partNo, ok := parseXiongmaiDiskSelector(diskName)
	if !ok {
		return fmt.Errorf("xiongmai: invalid disk name %q: %w", diskName, ErrInvalidParam)
	}
	var canonical string
	switch strings.ToLower(strings.TrimSpace(workMode)) {
	case "readwrite", "rw", "read_write":
		canonical = "readwrite"
	case "readonly", "ro", "read_only":
		canonical = "readonly"
	case "redundant", "redundancy":
		canonical = "redundant"
	default:
		return fmt.Errorf("xiongmai: invalid workMode %q (want readwrite, readonly, or redundant): %w", workMode, ErrInvalidParam)
	}
	if err := x.client.SetStorageWorkMode(ctx, physicalNo, partNo, canonical); err != nil {
		return wrapXiongmaiErr("SetStorageWorkMode", err)
	}
	return nil
}

// ============================================================================
// 2. Audio Configuration (Shared /api/audio)
// ============================================================================

func mapXiongmaiAudioToConfig(cfg xiongmai.AudioConfig) HikAudioConfig {
	codecs := nonNilStrings(cfg.SupportedCodecs)
	if len(codecs) == 0 {
		codecs = append([]string(nil), xiongmaiDefaultAudioCodecs...)
	}
	mainCodec := cfg.MainAudioCodec
	if mainCodec == "" && cfg.AudioInFormatSupported {
		mainCodec = cfg.AudioInFormat.Codec
	}
	subCodec := cfg.ExtraAudioCodec
	if subCodec == "" {
		subCodec = mainCodec
	}
	talkCodec := ""
	if len(cfg.TalkAudioFormats) > 0 {
		talkCodec = cfg.TalkAudioFormats[0].Codec
	}
	if talkCodec == "" && cfg.AudioInFormatSupported {
		talkCodec = cfg.AudioInFormat.Codec
	}
	if talkCodec == "" {
		talkCodec = mainCodec
	}
	return HikAudioConfig{
		Vendor:               "xiongmai",
		MainAudioEnabled:     cfg.MainAudioEnable,
		MainAudioCodec:       mainCodec,
		SubAudioEnabled:      cfg.ExtraAudioEnable,
		SubAudioCodec:        subCodec,
		MicInputType:         0,
		MicVolume:            cfg.LeftVolume,
		NoiseFilter:          false,
		SpeakerVolume:        cfg.RightVolume,
		TalkCodec:            talkCodec,
		AlarmSoundMode:       -1,
		SupportedAudioCodecs: codecs,
		InputType:            "Mic",
	}
}

func validateXiongmaiAudioCodec(field string, codec *string) error {
	if codec == nil {
		return nil
	}
	u := strings.ToUpper(strings.TrimSpace(*codec))
	switch u {
	case "G.711A", "G711A", "G711_ALAW", "G.711U", "G711U", "G711_ULAW", "G.711MU", "G711MU", "AAC":
		return nil
	default:
		return fmt.Errorf("xiongmai: unsupported %s %q: %w", field, *codec, ErrInvalidParam)
	}
}

func (x *xiongmaiCamera) GetHikAudio(ctx context.Context, channel int) (HikAudioConfig, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	cfg, err := x.client.GetAudioConfig(ctx, ch)
	if err != nil {
		return HikAudioConfig{}, wrapXiongmaiErr("GetAudioConfig", err)
	}
	return mapXiongmaiAudioToConfig(cfg), nil
}

func (x *xiongmaiCamera) SetHikAudio(ctx context.Context, channel int, req HikAudioUpdate) (HikAudioConfig, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	if err := validateXiongmaiAudioCodec("mainAudioCodec", req.MainAudioCodec); err != nil {
		return HikAudioConfig{}, err
	}
	if err := validateXiongmaiAudioCodec("subAudioCodec", req.SubAudioCodec); err != nil {
		return HikAudioConfig{}, err
	}
	if err := validateXiongmaiAudioCodec("talkCodec", req.TalkCodec); err != nil {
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

	upd := xiongmai.AudioConfigUpdate{
		LeftVolume:       req.MicVolume,
		RightVolume:      req.SpeakerVolume,
		EncodeType:       req.TalkCodec,
		MainAudioEnable:  req.MainAudioEnabled,
		MainAudioCodec:   req.MainAudioCodec,
		ExtraAudioEnable: req.SubAudioEnabled,
		ExtraAudioCodec:  req.SubAudioCodec,
	}
	updated, err := x.client.SetAudioConfig(ctx, ch, upd)
	if err != nil {
		return HikAudioConfig{}, wrapXiongmaiErr("SetAudioConfig", err)
	}
	return mapXiongmaiAudioToConfig(updated), nil
}

// ============================================================================
// 3. Full OSD Configuration (Shared /api/osd-config)
// ============================================================================

func xmDateFormatToOSDType(dateFmt, sep string) int {
	df := strings.ToUpper(strings.TrimSpace(dateFmt))
	s := strings.TrimSpace(sep)
	isSlash := s == "/"
	switch df {
	case "MMDDYY":
		if isSlash {
			return 6
		}
		return 1
	case "DDMMYY":
		if isSlash {
			return 5
		}
		return 4
	default: // YYMMDD
		if isSlash {
			return 7
		}
		return 0
	}
}

func osdTypeToXMDateFormat(osdType int) (dateFmt, sep string) {
	switch osdType {
	case 1:
		return "MMDDYY", "-"
	case 4:
		return "DDMMYY", "-"
	case 5:
		return "DDMMYY", "/"
	case 6:
		return "MMDDYY", "/"
	case 7:
		return "YYMMDD", "/"
	default:
		return "YYMMDD", "-"
	}
}

func formatXMCanonicalTimeFormat(dateFmt, sep, timeFmt string) string {
	s := strings.TrimSpace(sep)
	if s == "" {
		s = "-"
	}
	datePart := "yyyy" + s + "MM" + s + "dd"
	switch strings.ToUpper(strings.TrimSpace(dateFmt)) {
	case "MMDDYY":
		datePart = "MM" + s + "dd" + s + "yyyy"
	case "DDMMYY":
		datePart = "dd" + s + "MM" + s + "yyyy"
	}
	if strings.EqualFold(strings.TrimSpace(timeFmt), "12") {
		return datePart + " hh:mm:ss tt"
	}
	return datePart + " HH:mm:ss"
}

func parseCanonicalTimeFormatToXM(tf string) (dateFmt, sep, timeFmt *string) {
	s := strings.TrimSpace(tf)
	if s == "" {
		return nil, nil, nil
	}
	if s == "12" || s == "24" {
		v := s
		return nil, nil, &v
	}
	low := strings.ToLower(s)
	var df, sp string
	switch {
	case strings.HasPrefix(low, "mm-dd-yyyy"):
		df, sp = "MMDDYY", "-"
	case strings.HasPrefix(low, "mm/dd/yyyy"):
		df, sp = "MMDDYY", "/"
	case strings.HasPrefix(low, "dd-mm-yyyy"):
		df, sp = "DDMMYY", "-"
	case strings.HasPrefix(low, "dd/mm/yyyy"):
		df, sp = "DDMMYY", "/"
	case strings.HasPrefix(low, "yyyy/mm/dd"):
		df, sp = "YYMMDD", "/"
	case strings.HasPrefix(low, "yyyy-mm-dd"):
		df, sp = "YYMMDD", "-"
	}
	if df != "" {
		dateFmt = &df
		sep = &sp
	}
	t := "24"
	if strings.Contains(s, "hh:") || strings.Contains(low, "tt") || strings.Contains(low, "am") {
		t = "12"
	}
	timeFmt = &t
	return dateFmt, sep, timeFmt
}

func mapXiongmaiOSDToConfig(full xiongmai.FullOSDConfig) OSDConfigInfo {
	hour12 := strings.EqualFold(strings.TrimSpace(full.TimeFormat), "12")
	return OSDConfigInfo{
		ChannelName:  full.ChannelName,
		ShowName:     full.ChannelTitle.EncodeBlend,
		NameX:        full.ChannelTitle.X,
		NameY:        full.ChannelTitle.Y,
		ShowDateTime: full.TimeTitle.EncodeBlend,
		OSDX:         full.TimeTitle.X,
		OSDY:         full.TimeTitle.Y,
		OSDType:      xmDateFormatToOSDType(full.DateFormat, full.DateSeparator),
		ShowWeek:     false,
		Hour12:       hour12,
		OSDAttrib:    4,
		LogoOverlay:  LogoOverlayInfo{Supported: false},
		FontSize:     full.FontSize,
		TimeFormat:   formatXMCanonicalTimeFormat(full.DateFormat, full.DateSeparator, full.TimeFormat),
	}
}

func (x *xiongmaiCamera) GetOSDConfig(ctx context.Context, channel int) (OSDConfigInfo, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	full, err := x.client.GetFullOSD(ctx, ch)
	if err != nil {
		return OSDConfigInfo{}, wrapXiongmaiErr("GetFullOSD", err)
	}
	return mapXiongmaiOSDToConfig(full), nil
}

func (x *xiongmaiCamera) SetOSDConfig(ctx context.Context, channel int, req OSDConfigUpdate) (OSDConfigInfo, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	for _, pair := range []struct {
		name string
		val  *int
	}{
		{"nameX", req.NameX}, {"nameY", req.NameY}, {"osdX", req.OSDX}, {"osdY", req.OSDY},
	} {
		if pair.val != nil && (*pair.val < 0 || *pair.val > xiongmai.XMWidgetCanvasMax) {
			return OSDConfigInfo{}, fmt.Errorf("%s %d out of range [0..%d]: %w", pair.name, *pair.val, xiongmai.XMWidgetCanvasMax, ErrInvalidParam)
		}
	}
	if req.OSDType != nil && (*req.OSDType < 0 || *req.OSDType > 7) {
		return OSDConfigInfo{}, fmt.Errorf("osdType %d out of range [0..7]: %w", *req.OSDType, ErrInvalidParam)
	}
	if req.FontSize != nil && (*req.FontSize < 0 || *req.FontSize > 128) {
		return OSDConfigInfo{}, fmt.Errorf("fontSize %d out of range [0..128]: %w", *req.FontSize, ErrInvalidParam)
	}

	upd := xiongmai.FullOSDUpdate{
		ChannelName:      req.ChannelName,
		ShowChannelTitle: req.ShowName,
		ChannelTitleX:    req.NameX,
		ChannelTitleY:    req.NameY,
		ShowTimeTitle:    req.ShowDateTime,
		TimeTitleX:       req.OSDX,
		TimeTitleY:       req.OSDY,
		FontSize:         req.FontSize,
	}
	if req.TimeFormat != nil {
		df, sep, tf := parseCanonicalTimeFormatToXM(*req.TimeFormat)
		upd.DateFormat = df
		upd.DateSeparator = sep
		upd.TimeFormat = tf
	}
	if req.OSDType != nil {
		df, sep := osdTypeToXMDateFormat(*req.OSDType)
		upd.DateFormat = &df
		upd.DateSeparator = &sep
	}
	if req.Hour12 != nil {
		tf := "24"
		if *req.Hour12 {
			tf = "12"
		}
		upd.TimeFormat = &tf
	}

	updated, err := x.client.SetFullOSD(ctx, ch, upd)
	if err != nil {
		return OSDConfigInfo{}, wrapXiongmaiErr("SetFullOSD", err)
	}
	return mapXiongmaiOSDToConfig(updated), nil
}

// ============================================================================
// 4. Privacy Mask (Shared /api/privacy-mask, 0..8192 <-> 704x576 PAL)
// ============================================================================

func mapXiongmaiPrivacyMaskToConfig(pm xiongmai.PrivacyMaskConfig) PrivacyMaskConfig {
	zones := make([]PrivacyMaskZone, 0, len(pm.Zones))
	for _, z := range pm.Zones {
		zones = append(zones, PrivacyMaskZone{
			X: z.X,
			Y: z.Y,
			W: z.W,
			H: z.H,
		})
	}
	maxZones := pm.MaxZones
	if maxZones <= 0 {
		maxZones = xiongmai.DefaultBlindCoverNum
	}
	canvasW := pm.CanvasW
	if canvasW <= 0 {
		canvasW = xiongmai.CanonicalPALWidth
	}
	canvasH := pm.CanvasH
	if canvasH <= 0 {
		canvasH = xiongmai.CanonicalPALHeight
	}
	return PrivacyMaskConfig{
		Enabled:  pm.Enabled,
		MaxZones: maxZones,
		CanvasW:  canvasW,
		CanvasH:  canvasH,
		Zones:    zones,
	}
}

func (x *xiongmaiCamera) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	pm, err := x.client.GetPrivacyMask(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapXiongmaiErr("GetPrivacyMask", err)
	}
	return mapXiongmaiPrivacyMaskToConfig(pm), nil
}

func (x *xiongmaiCamera) SetPrivacyMask(ctx context.Context, channel int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	upd := xiongmai.PrivacyMaskUpdate{
		Enabled: req.Enabled,
	}
	if req.Zones != nil {
		inZones := *req.Zones
		xmZones := make([]xiongmai.PrivacyMaskZone, 0, len(inZones))
		for i, z := range inZones {
			if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 ||
				z.X+z.W > xiongmai.CanonicalPALWidth || z.Y+z.H > xiongmai.CanonicalPALHeight {
				return PrivacyMaskConfig{}, fmt.Errorf("privacy mask zone[%d] %+v out of 704x576 bounds: %w", i, z, ErrInvalidParam)
			}
			xmZones = append(xmZones, xiongmai.PrivacyMaskZone{
				X: z.X,
				Y: z.Y,
				W: z.W,
				H: z.H,
			})
		}
		upd.Zones = &xmZones
	}

	updated, err := x.client.SetPrivacyMask(ctx, ch, upd)
	if err != nil {
		if strings.Contains(err.Error(), "exceed max") || strings.Contains(err.Error(), "out of 704x576 bounds") {
			return PrivacyMaskConfig{}, fmt.Errorf("%v: %w", err, ErrInvalidParam)
		}
		return PrivacyMaskConfig{}, wrapXiongmaiErr("SetPrivacyMask", err)
	}
	return mapXiongmaiPrivacyMaskToConfig(updated), nil
}

// ============================================================================
// 5. Motion Detection (16x12 / 22x18 -> 22x18 + EventHandler)
// ============================================================================

func mapXiongmaiMotionToConfig(m xiongmai.MotionConfig) MotionConfigInfo {
	sup := true
	sens := 0
	if m.Level > 0 {
		sens = clampIntRange(m.Level-1, 0, 5)
	}
	return MotionConfigInfo{
		Enabled:        m.Enable,
		Sensitivity:    sens,
		FullScreen:     m.FullScreen,
		Grid:           m.Grid,
		CellCount:      m.CellCount,
		RecordTrigger:  m.EventHandler.RecordEnable,
		NotifyCenter:   m.EventHandler.MessageEnable || m.EventHandler.LogEnable,
		AudibleWarning: m.EventHandler.BeepEnable,
		MonitorWarning: m.EventHandler.TipEnable,
		EmailWarning:   m.EventHandler.MailEnable,
		Schedule24x7:   m.EventHandler.Schedule24x7,
		Supported:      &sup,
	}
}

func (x *xiongmaiCamera) GetMotionConfig(ctx context.Context, channel int) (MotionConfigInfo, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	m, err := x.client.GetMotion(ctx, ch)
	if err != nil {
		return MotionConfigInfo{}, wrapXiongmaiErr("GetMotion", err)
	}
	return mapXiongmaiMotionToConfig(m), nil
}

func (x *xiongmaiCamera) SetMotionConfig(ctx context.Context, channel int, req MotionConfigUpdate) (MotionConfigInfo, error) {
	ch, err := x.xiongmaiChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	upd := xiongmai.MotionConfigUpdate{
		Enable:     req.Enabled,
		FullScreen: req.FullScreen,
	}
	if req.Sensitivity != nil {
		if *req.Sensitivity < 0 || *req.Sensitivity > 5 {
			return MotionConfigInfo{}, fmt.Errorf("sensitivity %d out of range [0..5]: %w", *req.Sensitivity, ErrInvalidParam)
		}
		lvl := *req.Sensitivity + 1 // canonical 0..5 -> Xiongmai 1..6
		upd.Level = &lvl
	}
	if req.Grid != nil {
		rows := len(req.Grid)
		if rows == 0 {
			return MotionConfigInfo{}, fmt.Errorf("motion grid cannot be empty: %w", ErrInvalidParam)
		}
		cols := len(req.Grid[0])
		for r, row := range req.Grid {
			if len(row) != cols {
				return MotionConfigInfo{}, fmt.Errorf("motion grid row %d len %d != %d: %w", r, len(row), cols, ErrInvalidParam)
			}
		}
		valid22x18 := rows == xiongmai.CanonicalMotionRows && cols == xiongmai.CanonicalMotionCols
		valid16x12 := rows == 12 && cols == 16
		if !valid22x18 && !valid16x12 {
			return MotionConfigInfo{}, fmt.Errorf("motion grid %dx%d must be 22x18 or 16x12: %w", cols, rows, ErrInvalidParam)
		}
		upd.Grid = req.Grid
	}
	if req.RecordTrigger != nil || req.NotifyCenter != nil || req.AudibleWarning != nil ||
		req.MonitorWarning != nil || req.EmailWarning != nil || req.Schedule24x7 != nil {
		upd.EventHandler = &xiongmai.MotionEventHandlerUpdate{
			RecordEnable:  req.RecordTrigger,
			MessageEnable: req.NotifyCenter,
			LogEnable:     req.NotifyCenter,
			BeepEnable:    req.AudibleWarning,
			TipEnable:     req.MonitorWarning,
			MailEnable:    req.EmailWarning,
			Schedule24x7:  req.Schedule24x7,
		}
	}

	updated, err := x.client.SetMotion(ctx, ch, upd)
	if err != nil {
		if strings.Contains(err.Error(), "unsupported grid") || strings.Contains(err.Error(), "ragged grid") {
			return MotionConfigInfo{}, fmt.Errorf("%v: %w", err, ErrInvalidParam)
		}
		return MotionConfigInfo{}, wrapXiongmaiErr("SetMotion", err)
	}
	return mapXiongmaiMotionToConfig(updated), nil
}

// ============================================================================
// 6. System Exceptions (All 5 Tables incl. Alarm.NetIPConflict + Partial 107)
// ============================================================================

func mapXiongmaiExceptionsToConfig(ex xiongmai.ExceptionsConfig) ExceptionsConfig {
	items := make([]ExceptionItem, 0, len(ex.Items))
	for _, it := range ex.Items {
		label := xiongmaiExceptionLabels[it.Key]
		if label == "" {
			label = it.Key
		}
		items = append(items, ExceptionItem{
			Key:            it.Key,
			Label:          label,
			MonitorWarning: it.TipEnable,
			AudibleWarning: it.BeepEnable,
			NotifyCenter:   it.MessageEnable || it.LogEnable,
			AlarmOut:       it.AlarmOutEnable,
			Email:          it.MailEnable,
		})
	}
	return ExceptionsConfig{Items: items}
}

func (x *xiongmaiCamera) GetExceptions(ctx context.Context) (ExceptionsConfig, error) {
	ex, err := x.client.GetExceptions(ctx)
	if err != nil {
		return ExceptionsConfig{}, wrapXiongmaiErr("GetExceptions", err)
	}
	return mapXiongmaiExceptionsToConfig(ex), nil
}

func (x *xiongmaiCamera) SetExceptions(ctx context.Context, req ExceptionsUpdate) (ExceptionsConfig, error) {
	items := make([]xiongmai.ExceptionItemUpdate, 0, len(req.Items))
	for i, it := range req.Items {
		if _, ok := xiongmaiExceptionLabels[it.Key]; !ok {
			return ExceptionsConfig{}, fmt.Errorf("exceptions item %d unknown key %q: %w", i, it.Key, ErrInvalidParam)
		}
		en := it.MonitorWarning || it.AudibleWarning || it.NotifyCenter || it.AlarmOut || it.Email
		tip := it.MonitorWarning
		beep := it.AudibleWarning
		notify := it.NotifyCenter
		alarmOut := it.AlarmOut
		mail := it.Email
		items = append(items, xiongmai.ExceptionItemUpdate{
			Key:            it.Key,
			Enable:         &en,
			TipEnable:      &tip,
			BeepEnable:     &beep,
			MessageEnable:  &notify,
			LogEnable:      &notify,
			AlarmOutEnable: &alarmOut,
			MailEnable:     &mail,
		})
	}
	updated, err := x.client.SetExceptions(ctx, xiongmai.ExceptionsUpdate{Items: items})
	if err != nil {
		return ExceptionsConfig{}, wrapXiongmaiErr("SetExceptions", err)
	}
	return mapXiongmaiExceptionsToConfig(updated), nil
}

// ============================================================================
// 7. Cloud / P2P (XMEye P2P — "Conneted" & "Connected")
// ============================================================================

func mapXiongmaiCloudToInfo(p xiongmai.CloudP2PConfig) EzvizCloudInfo {
	status := 0
	if p.Online {
		status = 1
	}
	return EzvizCloudInfo{
		Enabled:          p.Enabled,
		Online:           p.Online,
		DevStatus:        status,
		Domain:           p.Addr,
		NetMode:          1,
		EnableTiming:     false,
		HasVerifCode:     false,
		CloudType:        "xmeye_p2p",
		AuthorityLimited: p.AuthorityLimited,
	}
}

func (x *xiongmaiCamera) GetEzvizCloud(ctx context.Context) (EzvizCloudInfo, error) {
	p, err := x.client.GetCloudP2P(ctx)
	if err != nil {
		return EzvizCloudInfo{}, wrapXiongmaiErr("GetCloudP2P", err)
	}
	return mapXiongmaiCloudToInfo(p), nil
}

func (x *xiongmaiCamera) SetEzvizCloud(ctx context.Context, req EzvizCloudUpdate) (EzvizCloudInfo, error) {
	if req.CloudType != nil {
		ct := strings.ToLower(strings.TrimSpace(*req.CloudType))
		if ct != "" && ct != "xmeye_p2p" && ct != "xmeye" {
			return EzvizCloudInfo{}, fmt.Errorf("cloudType %q unsupported on Xiongmai (want xmeye_p2p): %w", *req.CloudType, ErrInvalidParam)
		}
	}
	upd := xiongmai.CloudP2PUpdate{
		Enabled: req.Enabled,
		Addr:    req.Domain,
	}
	updated, err := x.client.SetCloudP2P(ctx, upd)
	if err != nil {
		return EzvizCloudInfo{}, wrapXiongmaiErr("SetCloudP2P", err)
	}
	return mapXiongmaiCloudToInfo(updated), nil
}

// ============================================================================
// 8. Network Advanced (NetCommon + NetWork.Upnp + NetWork.RTSP + XMeyeMTU)
// ============================================================================

func mapXiongmaiNetAdvToInfo(n xiongmai.NetworkAdvancedConfig) NetworkAdvancedInfo {
	var mappings []UPnPPortMapping
	status := "Inactive"
	if n.UPnPState {
		status = "Active"
	}
	if n.UPnPHTTPPort > 0 {
		mappings = append(mappings, UPnPPortMapping{
			ServiceName: "HTTP",
			Protocol:    "TCP",
			InnerPort:   n.HTTPPort,
			OuterPort:   n.UPnPHTTPPort,
			Status:      status,
		})
	}
	if n.UPnPMediaPort > 0 {
		mappings = append(mappings, UPnPPortMapping{
			ServiceName: "Media",
			Protocol:    "TCP",
			InnerPort:   n.TCPPort,
			OuterPort:   n.UPnPMediaPort,
			Status:      status,
		})
	}
	if n.UPnPMobilePort > 0 {
		mappings = append(mappings, UPnPPortMapping{
			ServiceName: "Mobile",
			Protocol:    "TCP",
			InnerPort:   n.UDPPort,
			OuterPort:   n.UPnPMobilePort,
			Status:      status,
		})
	}
	rtspEn := n.RTSPEnabled
	return NetworkAdvancedInfo{
		RTSPPort:                   n.RTSPPort,
		HTTPPort:                   n.HTTPPort,
		SDKPort:                    n.TCPPort,
		MTU:                        n.MTU,
		UPnPEnabled:                n.UPnPEnabled,
		NATEnabled:                 n.NATEnabled,
		RebootRequiredOnPortChange: true,
		HTTPSPort:                  n.SSLPort,
		RTSPEnabled:                &rtspEn,
		DefaultInterface:           "eth0",
		UPnPWorking:                n.UPnPState,
		UPnPMappings:               mappings,
		AuthorityLimited:           n.AuthorityLimited,
	}
}

func (x *xiongmaiCamera) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedInfo, error) {
	n, err := x.client.GetNetworkAdvanced(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, wrapXiongmaiErr("GetNetworkAdvanced", err)
	}
	return mapXiongmaiNetAdvToInfo(n), nil
}

func (x *xiongmaiCamera) SetNetworkAdvanced(ctx context.Context, req NetworkAdvancedUpdate) (NetworkAdvancedInfo, bool, error) {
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

	tcpPort := req.SDKPort
	if tcpPort == nil {
		tcpPort = req.DVRIPPort
	}
	upd := xiongmai.NetworkAdvancedUpdate{
		HTTPPort:    req.HTTPPort,
		TCPPort:     tcpPort,
		SSLPort:     req.HTTPSPort,
		RTSPPort:    req.RTSPPort,
		RTSPEnabled: req.RTSPEnabled,
		UPnPEnabled: req.UPnPEnabled,
		NATEnabled:  req.NATEnabled,
		MTU:         req.MTU,
	}
	updated, rebootRec, err := x.client.SetNetworkAdvanced(ctx, upd)
	if err != nil {
		return NetworkAdvancedInfo{}, false, wrapXiongmaiErr("SetNetworkAdvanced", err)
	}
	return mapXiongmaiNetAdvToInfo(updated), rebootRec, nil
}

// ============================================================================
// 9. Security Configuration (General.General + NetWork.NetIPFilter)
// ============================================================================

func mapXiongmaiSecurityToInfo(s xiongmai.SecurityConfig) SecurityConfigInfo {
	af := s.IPFilterEnabled
	afType := ""
	switch {
	case len(s.TrustedIPs) > 0 && len(s.BannedIPs) == 0:
		afType = "Trusted"
	case len(s.BannedIPs) > 0:
		afType = "Banned"
	}
	return SecurityConfigInfo{
		DeviceName:          s.MachineName,
		RecycleRecord:       s.RecycleRecord,
		AccessFilterEnabled: &af,
		AccessFilterType:    afType,
		AuthorityLimited:    s.AuthorityLimited,
		DeniedTables:        s.DeniedTables,
	}
}

func (x *xiongmaiCamera) GetSecurityConfig(ctx context.Context) (SecurityConfigInfo, error) {
	sec, err := x.client.GetSecurity(ctx)
	if err != nil {
		return SecurityConfigInfo{}, wrapXiongmaiErr("GetSecurity", err)
	}
	return mapXiongmaiSecurityToInfo(sec), nil
}

func (x *xiongmaiCamera) SetSecurityConfig(ctx context.Context, req SecurityConfigUpdate) (SecurityConfigInfo, error) {
	if req.DeviceName != nil && len(*req.DeviceName) > 64 {
		return SecurityConfigInfo{}, fmt.Errorf("deviceName length %d exceeds 64 bytes: %w", len(*req.DeviceName), ErrInvalidParam)
	}
	upd := xiongmai.SecurityUpdate{
		MachineName:     req.DeviceName,
		RecycleRecord:   req.RecycleRecord,
		IPFilterEnabled: req.AccessFilterEnabled,
	}
	hasWrite := upd.MachineName != nil || upd.RecycleRecord != nil || upd.IPFilterEnabled != nil
	var sec xiongmai.SecurityConfig
	var err error
	if hasWrite {
		sec, err = x.client.SetSecurity(ctx, upd)
		if err != nil {
			return SecurityConfigInfo{}, wrapXiongmaiErr("SetSecurity", err)
		}
	} else {
		sec, err = x.client.GetSecurity(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapXiongmaiErr("GetSecurity", err)
		}
	}
	return mapXiongmaiSecurityToInfo(sec), nil
}

// ============================================================================
// 10. Zone & DST (System.TimeZone.timeMin + General.Location)
// ============================================================================

func xmDSTPointToInfo(pt *xiongmai.DSTPoint) *DSTTimePointInfo {
	if pt == nil {
		return nil
	}
	return &DSTTimePointInfo{
		Month:    pt.Month,
		WeekNo:   pt.Week,
		WeekDate: pt.Day,
		Hour:     pt.Hour,
		Minute:   pt.Minute,
	}
}

func infoDSTPointToXM(pt *DSTTimePointInfo) *xiongmai.DSTPoint {
	if pt == nil {
		return nil
	}
	return &xiongmai.DSTPoint{
		Month:  pt.Month,
		Week:   pt.WeekNo,
		Day:    pt.WeekDate,
		Hour:   pt.Hour,
		Minute: pt.Minute,
	}
}

func validateXiongmaiDSTPoint(name string, pt *DSTTimePointInfo) error {
	if pt == nil {
		return nil
	}
	if pt.Month < 0 || pt.Month > 12 {
		return fmt.Errorf("%s.month %d out of range [0..12]: %w", name, pt.Month, ErrInvalidParam)
	}
	if pt.WeekNo < 0 || pt.WeekNo > 5 {
		return fmt.Errorf("%s.weekNo %d out of range [0..5]: %w", name, pt.WeekNo, ErrInvalidParam)
	}
	if pt.WeekDate < 0 || pt.WeekDate > 31 {
		return fmt.Errorf("%s.weekDate %d out of range [0..31]: %w", name, pt.WeekDate, ErrInvalidParam)
	}
	if pt.Hour < 0 || pt.Hour > 23 {
		return fmt.Errorf("%s.hour %d out of range [0..23]: %w", name, pt.Hour, ErrInvalidParam)
	}
	if pt.Minute < 0 || pt.Minute > 59 {
		return fmt.Errorf("%s.minute %d out of range [0..59]: %w", name, pt.Minute, ErrInvalidParam)
	}
	return nil
}

func mapXiongmaiZoneToInfo(z xiongmai.ZoneAndDSTConfig) ZoneAndDSTInfo {
	bias := 0
	if z.DSTEnabled {
		bias = 60
	}
	return ZoneAndDSTInfo{
		TimezoneIndex: z.TimeMin,
		DSTEnabled:    z.DSTEnabled,
		DSTBiasMin:    bias,
		BeginPoint:    xmDSTPointToInfo(z.DSTStart),
		EndPoint:      xmDSTPointToInfo(z.DSTEnd),
	}
}

func resolveXiongmaiTimeMin(idx int) (int, bool) {
	switch {
	case idx == 0:
		return 0, true
	case idx >= -12 && idx <= 14:
		// Signed hours East of UTC (e.g. +7 -> -420 min West of UTC).
		return -idx * 60, true
	case (idx <= -60 && idx >= -840) || (idx >= 60 && idx <= 840):
		// Native Xiongmai timeMin (minutes West of UTC, e.g. -420 = UTC+07:00).
		return idx, true
	default:
		return 0, false
	}
}

func (x *xiongmaiCamera) GetZoneAndDST(ctx context.Context) (ZoneAndDSTInfo, error) {
	z, err := x.client.GetZoneAndDST(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapXiongmaiErr("GetZoneAndDST", err)
	}
	return mapXiongmaiZoneToInfo(z), nil
}

func (x *xiongmaiCamera) SetZoneAndDST(ctx context.Context, req ZoneAndDSTUpdate) (ZoneAndDSTInfo, error) {
	if req.DSTBiasMin != nil && (*req.DSTBiasMin < 0 || *req.DSTBiasMin > 255) {
		return ZoneAndDSTInfo{}, fmt.Errorf("dstBiasMin %d out of range [0..255]: %w", *req.DSTBiasMin, ErrInvalidParam)
	}
	if err := validateXiongmaiDSTPoint("beginPoint", req.BeginPoint); err != nil {
		return ZoneAndDSTInfo{}, err
	}
	if err := validateXiongmaiDSTPoint("endPoint", req.EndPoint); err != nil {
		return ZoneAndDSTInfo{}, err
	}

	var upd xiongmai.ZoneAndDSTUpdate
	if req.TimezoneIndex != nil {
		timeMin, ok := resolveXiongmaiTimeMin(*req.TimezoneIndex)
		if !ok {
			return ZoneAndDSTInfo{}, fmt.Errorf("timezoneIndex %d out of range [-840..840]: %w", *req.TimezoneIndex, ErrInvalidParam)
		}
		upd.TimeMin = &timeMin
	}
	if req.DSTEnabled != nil {
		upd.DSTEnabled = req.DSTEnabled
	}
	if req.BeginPoint != nil {
		upd.DSTStart = infoDSTPointToXM(req.BeginPoint)
	}
	if req.EndPoint != nil {
		upd.DSTEnd = infoDSTPointToXM(req.EndPoint)
	}

	updated, err := x.client.SetZoneAndDST(ctx, upd)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapXiongmaiErr("SetZoneAndDST", err)
	}
	return mapXiongmaiZoneToInfo(updated), nil
}

// ============================================================================
// 11. Dynamic Capabilities (Shared /api/capabilities)
// ============================================================================

func (x *xiongmaiCamera) GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error) {
	caps, err := x.client.GetCapabilities(ctx)
	if err != nil {
		return DeviceCapabilitiesInfo{}, wrapXiongmaiErr("GetCapabilities", err)
	}

	audioCodecs := nonNilStrings(caps.TalkAudioFormats)
	if len(audioCodecs) == 0 {
		audioCodecs = append([]string(nil), xiongmaiDefaultAudioCodecs...)
	}
	voiceTalk := append([]string(nil), audioCodecs...)

	events := make([]string, 0, 10)
	if caps.HasMotionDetect {
		events = append(events, "MotionDetect")
	}
	if caps.HasBlindDetect {
		events = append(events, "BlindDetect")
	}
	if caps.HasLossDetect {
		events = append(events, "LossDetect")
	}
	if caps.HasHumanDetect {
		events = append(events, "HumanDetection")
	}
	if caps.HasCarDetect {
		events = append(events, "CarShapeDetection")
	}
	if caps.HasFaceDetect {
		events = append(events, "FaceDetection")
	}
	events = append(events, "StorageLowSpace", "StorageFailure", "StorageNotExist", "NetAbort", "NetIPConflict")

	supportsNVR := caps.HasNVR || x.device.IsNVR
	if !supportsNVR {
		if sys, serr := x.client.GetSystemInfo(ctx); serr == nil && (sys.DigChannel > 0 || sys.TotalChannels() > 1) {
			supportsNVR = true
		}
	}

	return DeviceCapabilitiesInfo{
		Resolutions:               nonNilStrings(caps.Resolutions),
		VideoCodecs:               nonNilStrings(caps.VideoCodecs),
		AudioCodecs:               audioCodecs,
		VoiceTalkCodecs:           voiceTalk,
		HasWDR:                    caps.HasWDR,
		HasHLC:                    false,
		HasSmartIR:                false,
		HasPrivacyMask:            caps.HasPrivacyMask || caps.BlindCoverNum > 0,
		HasLogoOverlay:            false,
		ShowStringNumber:          4,
		PTZSupported:              len(caps.PTZProtocols) > 0 || supportsNVR,
		MaxPresets:                255,
		EventTypes:                events,
		QuotaRatioSupported:       false,
		Vendor:                    "xiongmai",
		MaxPTZSpeed:               8,
		SupportsDeterrenceLight:   caps.HasWhiteLight || caps.SupportIntellDoubleLight,
		SupportsDeterrenceSpeaker: caps.HasAlarmVoiceTips,
		SupportsSMD:               caps.HasHumanDetect || caps.HasCarDetect,
		SupportsImouSmartTrack:    false,
		SupportsImouLensMask:      false,
		SupportsSMART:             false,
		SupportsNVRChannels:       supportsNVR,
		SupportsAuditLogs:         true,
		SupportsUsersSessions:     true,
		SupportsRecordSchedule:    true,
		SupportsSecurity:          true,
		SupportsExceptions:        true,
	}, nil
}
