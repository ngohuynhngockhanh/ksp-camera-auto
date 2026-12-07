package camera

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// Compile-time interface conformance checks for all 12 shared iVMS/SmartPSS
// interfaces plus all new SmartPSS DVRIP capabilities on *dahuaCamera.
var (
	_ RecordScheduleManager      = (*dahuaCamera)(nil)
	_ StorageWorkModeManager     = (*dahuaCamera)(nil)
	_ HikAudioManager            = (*dahuaCamera)(nil)
	_ OSDConfigManager           = (*dahuaCamera)(nil)
	_ PrivacyMaskManager         = (*dahuaCamera)(nil)
	_ MotionManager              = (*dahuaCamera)(nil)
	_ ExceptionManager           = (*dahuaCamera)(nil)
	_ EzvizCloudManager          = (*dahuaCamera)(nil)
	_ NetworkAdvancedManager     = (*dahuaCamera)(nil)
	_ SecurityManager            = (*dahuaCamera)(nil)
	_ ZoneDSTManager             = (*dahuaCamera)(nil)
	_ CapabilitiesManager        = (*dahuaCamera)(nil)
	_ PTZPresetManager           = (*dahuaCamera)(nil)
	_ HDDHealthDevice            = (*dahuaCamera)(nil)
	_ SystemTelemetryDevice      = (*dahuaCamera)(nil)
	_ SMDManager                 = (*dahuaCamera)(nil)
	_ DeterrenceManager          = (*dahuaCamera)(nil)
	_ ImouPTZExtrasManager       = (*dahuaCamera)(nil)
	_ NVRChannelManager          = (*dahuaCamera)(nil)
	_ DeviceLogReader            = (*dahuaCamera)(nil)
	_ UsersSessionsManager       = (*dahuaCamera)(nil)
	_ ConfigBackupRestoreManager = (*dahuaCamera)(nil)
)

const (
	dahuaCanonCanvasW = 704
	dahuaCanonCanvasH = 576
)

var dahuaDefaultAudioCodecs = []string{"AAC", "G.711A", "G.711Mu", "PCM"}

var dahuaExceptionLabels = map[string]string{
	"diskFull":   "Ổ đầy",
	"diskError":  "Lỗi thẻ nhớ / ổ cứng",
	"nicBroken":  "Mất kết nối mạng",
	"ipConflict": "Trùng địa chỉ IP",
	"illAccess":  "Đăng nhập trái phép",
}

func (d *dahuaCamera) dahuaChannel(ch int) (int, error) {
	if ch < 0 {
		return 0, fmt.Errorf("channel %d must be >= 0: %w", ch, ErrInvalidParam)
	}
	if ch == 0 && d.device.NVRChannel > 0 && d.device.NVRID == "" {
		return d.device.NVRChannel - 1, nil
	}
	return ch, nil
}

func wrapDahuaSmartPSSErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalidParam) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrAuthorityDenied) {
		return err
	}
	if errors.Is(err, dahua.ErrDVRIPAuthorityDenied) {
		return fmt.Errorf("dahua %s: %w: %v", op, ErrAuthorityDenied, err)
	}
	if errors.Is(err, dahua.ErrDeterrenceUnsupported) ||
		errors.Is(err, dahua.ErrImouExtraUnsupported) ||
		errors.Is(err, dahua.ErrMotionUnsupported) ||
		errors.Is(err, dahua.ErrSMDUnsupported) {
		return fmt.Errorf("dahua %s: %w: %v", op, ErrUnsupported, err)
	}
	return fmt.Errorf("dahua %s: %w", op, err)
}

func validDahuaIPv4(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() != nil
}

func clampIntRange(v, minVal, maxVal int) int {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

// ============================================================================
// 1. Record Schedule & Storage WorkMode / Property
// ============================================================================

func dahuaPreRecordSecToIdx(sec int) int {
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

func dahuaPreRecordIdxToSec(val int) int {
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

func parseDahuaTimeSlot(slot string) (mask int, seg RecordSegmentInfo, ok bool) {
	fields := strings.Fields(strings.TrimSpace(slot))
	if len(fields) < 2 {
		return 0, RecordSegmentInfo{}, false
	}
	m, err := strconv.Atoi(fields[0])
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
	recType := 0 // continuous/timing
	if (m&1) == 0 && (m&6) != 0 {
		recType = 1 // motion/event
	}
	return m, RecordSegmentInfo{
		StartH:     sh,
		StartM:     sm,
		StopH:      eh,
		StopM:      em,
		RecordType: recType,
	}, true
}

func formatDahuaTimeSlot(mask int, seg RecordSegmentInfo) string {
	return fmt.Sprintf("%d %02d:%02d:00-%02d:%02d:00", mask, seg.StartH, seg.StartM, seg.StopH, seg.StopM)
}

func buildDahuaUniformTimeSection(mask int) [][]string {
	out := make([][]string, 7)
	for d := 0; d < 7; d++ {
		slots := make([]string, 6)
		slots[0] = fmt.Sprintf("%d 00:00:00-24:00:00", mask)
		for s := 1; s < 6; s++ {
			slots[s] = "0 00:00:00-24:00:00"
		}
		out[d] = slots
	}
	return out
}

func dahuaScheduleToDaysAndMode(rec dahua.RecordScheduleDVRIP) ([]RecordDayInfo, string) {
	days := make([]RecordDayInfo, 7)
	allCont := true
	allEvent := true
	anyActive := false

	for canonDay := 0; canonDay < 7; canonDay++ {
		// Canon: 0=Mon..5=Sat, 6=Sun; Dahua: 0=Sun, 1=Mon..6=Sat.
		dahuaDay := (canonDay + 1) % 7
		dayInfo := RecordDayInfo{
			Day:      canonDay,
			Segments: []RecordSegmentInfo{},
		}
		dayHasContFull := false
		dayHasEventFull := false

		if dahuaDay < len(rec.TimeSection) {
			for _, slot := range rec.TimeSection[dahuaDay] {
				mask, seg, ok := parseDahuaTimeSlot(slot)
				if !ok || mask == 0 {
					continue
				}
				anyActive = true
				dayInfo.Segments = append(dayInfo.Segments, seg)
				isFullDay := seg.StartH == 0 && seg.StartM == 0 && (seg.StopH == 24 || (seg.StopH == 23 && seg.StopM == 59))
				if isFullDay {
					if (mask & 1) != 0 {
						dayHasContFull = true
						dayInfo.AllDay = true
						dayInfo.RecordType = 0
					} else if (mask & 6) != 0 {
						dayHasEventFull = true
						dayInfo.AllDay = true
						dayInfo.RecordType = 1
					}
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
	case !rec.Enable || rec.Mode == dahua.RecordModeOff:
		mode = "off"
	case rec.Mode == dahua.RecordModeManual:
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

func (d *dahuaCamera) GetRecordSchedule(ctx context.Context, channel int) (RecordScheduleInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}
	rec, err := d.client.GetRecordScheduleDVRIP(ctx, ch)
	if err != nil {
		return RecordScheduleInfo{}, wrapDahuaSmartPSSErr("GetRecordScheduleDVRIP", err)
	}
	days, mode := dahuaScheduleToDaysAndMode(rec)
	ws := RecordWorkStateInfo{
		Recording: rec.WorkState.Recording,
		SignalOK:  true,
	}
	if devs, serr := d.client.GetStorageInfo(); serr == nil && len(devs) > 0 {
		var totalBytes, usedBytes int64
		hasErr := false
		for _, sd := range devs {
			if strings.EqualFold(sd.State, "Error") {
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

	devName := d.device.Name
	if devName == "" {
		devName = d.device.Host
	}

	return RecordScheduleInfo{
		Enabled:       rec.Enable && rec.Mode != dahua.RecordModeOff,
		Mode:          mode,
		AudioRec:      true,
		RedundancyRec: rec.Redundancy,
		PreRecord:     dahuaPreRecordSecToIdx(rec.PreRecord),
		RecordDelay:   0,
		StreamType:    rec.Stream,
		RecycleRecord: rec.OverWrite,
		DeviceName:    devName,
		Quota: RecordQuotaInfo{
			Supported: rec.Quota.Supported,
			PicRatio:  rec.Quota.PicRatio,
			RecRatio:  rec.Quota.RecRatio,
		},
		WorkState:    ws,
		Days:         days,
		PacketLength: rec.PacketLength,
	}, nil
}

func (d *dahuaCamera) SetRecordSchedule(ctx context.Context, channel int, req RecordScheduleUpdate) (RecordScheduleInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}
	var upd dahua.RecordScheduleDVRIPUpdate

	if req.Mode != nil {
		switch strings.ToLower(strings.TrimSpace(*req.Mode)) {
		case "continuous":
			en := true
			mode := dahua.RecordModeManual
			upd.Enable = &en
			upd.Mode = &mode
			upd.TimeSection = buildDahuaUniformTimeSection(1)
		case "event":
			en := true
			mode := dahua.RecordModeAuto
			upd.Enable = &en
			upd.Mode = &mode
			upd.TimeSection = buildDahuaUniformTimeSection(6)
		case "off":
			en := false
			mode := dahua.RecordModeOff
			upd.Enable = &en
			upd.Mode = &mode
		default:
			return RecordScheduleInfo{}, fmt.Errorf("record mode %q must be continuous, event, or off: %w", *req.Mode, ErrInvalidParam)
		}
	}
	if req.Enabled != nil {
		en := *req.Enabled
		upd.Enable = &en
		if !en && upd.Mode == nil {
			mode := dahua.RecordModeOff
			upd.Mode = &mode
		} else if en && upd.Mode == nil {
			mode := dahua.RecordModeAuto
			upd.Mode = &mode
		}
	}
	if req.RedundancyRec != nil {
		upd.Redundancy = req.RedundancyRec
	}
	if req.PreRecord != nil {
		if *req.PreRecord < 0 || *req.PreRecord > 300 {
			return RecordScheduleInfo{}, fmt.Errorf("preRecord %d out of range: %w", *req.PreRecord, ErrInvalidParam)
		}
		sec := dahuaPreRecordIdxToSec(*req.PreRecord)
		upd.PreRecord = &sec
	}
	if req.StreamType != nil {
		if *req.StreamType < 0 || *req.StreamType > 2 {
			return RecordScheduleInfo{}, fmt.Errorf("streamType %d out of range [0..2]: %w", *req.StreamType, ErrInvalidParam)
		}
		upd.Stream = req.StreamType
	}
	if req.RecycleRecord != nil {
		upd.OverWrite = req.RecycleRecord
	}
	if req.PacketLength != nil {
		if *req.PacketLength < 1 || *req.PacketLength > 60 {
			return RecordScheduleInfo{}, fmt.Errorf("packetLength %d out of range [1..60]: %w", *req.PacketLength, ErrInvalidParam)
		}
		upd.PacketLength = req.PacketLength
	}
	if req.PicRatio != nil && (*req.PicRatio < 0 || *req.PicRatio > 100) {
		return RecordScheduleInfo{}, fmt.Errorf("picRatio %d out of range [0..100]: %w", *req.PicRatio, ErrInvalidParam)
	}
	if req.RecRatio != nil && (*req.RecRatio < 0 || *req.RecRatio > 100) {
		return RecordScheduleInfo{}, fmt.Errorf("recRatio %d out of range [0..100]: %w", *req.RecRatio, ErrInvalidParam)
	}
	if len(req.Days) > 0 {
		ts := buildDahuaUniformTimeSection(0)
		for _, day := range req.Days {
			if day.Day < 0 || day.Day > 6 {
				return RecordScheduleInfo{}, fmt.Errorf("day %d out of range [0..6]: %w", day.Day, ErrInvalidParam)
			}
			dahuaDay := (day.Day + 1) % 7
			if day.AllDay {
				mask := 1
				if day.RecordType != 0 {
					mask = 6
				}
				ts[dahuaDay][0] = fmt.Sprintf("%d 00:00:00-24:00:00", mask)
				continue
			}
			for i, seg := range day.Segments {
				if i >= 6 {
					break
				}
				mask := 1
				if seg.RecordType != 0 {
					mask = 6
				}
				ts[dahuaDay][i] = formatDahuaTimeSlot(mask, seg)
			}
		}
		upd.TimeSection = ts
		if upd.Mode == nil {
			mode := dahua.RecordModeAuto
			upd.Mode = &mode
		}
	}

	if _, err := d.client.SetRecordScheduleDVRIP(ctx, ch, upd); err != nil {
		return RecordScheduleInfo{}, wrapDahuaSmartPSSErr("SetRecordScheduleDVRIP", err)
	}
	return d.GetRecordSchedule(ctx, channel)
}

func (d *dahuaCamera) SetStorageProperty(ctx context.Context, hdNo int, attr int, recycle *bool) error {
	if hdNo < 0 {
		return fmt.Errorf("hdNo %d must be >= 0: %w", hdNo, ErrInvalidParam)
	}
	var workMode string
	switch attr {
	case 0:
		workMode = dahua.StorageWorkModeReadWrite
	case 1:
		workMode = dahua.StorageWorkModeRedundant
	case 2:
		workMode = dahua.StorageWorkModeReadOnly
	default:
		return fmt.Errorf("attr %d must be 0 (ReadWrite), 1 (Redundant), or 2 (ReadOnly): %w", attr, ErrInvalidParam)
	}

	diskName := ""
	if devs, err := d.client.GetStorageInfo(); err == nil && len(devs) > 0 {
		if hdNo < len(devs) {
			diskName = devs[hdNo].Name
		} else {
			diskName = devs[0].Name
		}
	}
	if diskName == "" {
		if health, err := d.client.GetHDDHealth(ctx); err == nil && len(health) > 0 {
			if hdNo < len(health) {
				diskName = health[hdNo].Name
			} else {
				diskName = health[0].Name
			}
		}
	}
	if diskName == "" {
		diskName = fmt.Sprintf("/dev/sd%c", 'a'+byte(hdNo%26))
	}

	if err := d.client.SetStorageWorkMode(ctx, diskName, workMode); err != nil {
		return wrapDahuaSmartPSSErr("SetStorageWorkMode", err)
	}
	if recycle != nil {
		if _, err := d.client.SetRecordScheduleDVRIP(ctx, 0, dahua.RecordScheduleDVRIPUpdate{OverWrite: recycle}); err != nil {
			return wrapDahuaSmartPSSErr("SetRecordScheduleDVRIP(OverWrite)", err)
		}
	}
	return nil
}

func (d *dahuaCamera) SetStorageWorkMode(ctx context.Context, diskName, workMode string) error {
	diskName = strings.TrimSpace(diskName)
	if diskName == "" {
		return fmt.Errorf("disk name is required: %w", ErrInvalidParam)
	}
	var canonical string
	switch strings.ToLower(strings.TrimSpace(workMode)) {
	case "readwrite", "rw":
		canonical = dahua.StorageWorkModeReadWrite
	case "readonly", "ro":
		canonical = dahua.StorageWorkModeReadOnly
	case "redundant", "redundancy":
		canonical = dahua.StorageWorkModeRedundant
	default:
		return fmt.Errorf("invalid workMode %q (want ReadWrite, ReadOnly, or Redundant): %w", workMode, ErrInvalidParam)
	}
	if err := d.client.SetStorageWorkMode(ctx, diskName, canonical); err != nil {
		return wrapDahuaSmartPSSErr("SetStorageWorkMode", err)
	}
	return nil
}

// ============================================================================
// 2. Audio Full Control (Shared /api/audio + Dahua Extensions)
// ============================================================================

func mapDahuaAudioFullToConfig(full dahua.AudioFullDVRIP) HikAudioConfig {
	codecs := full.SupportedCodecs
	if len(codecs) == 0 {
		codecs = append([]string(nil), dahuaDefaultAudioCodecs...)
	}
	inputType := full.AudioSource
	micInputType := 0
	if strings.EqualFold(inputType, "LineIn") {
		micInputType = 1
	} else if inputType == "" && full.AudioSourceSupported {
		inputType = "Mic"
	}
	denoise := full.DenoiseEnable
	cfg := HikAudioConfig{
		Vendor:               "dahua",
		MainAudioEnabled:     full.Main.Enable,
		MainAudioCodec:       full.Main.Compression,
		SubAudioEnabled:      full.Sub.Enable,
		SubAudioCodec:        full.Sub.Compression,
		MicInputType:         micInputType,
		MicVolume:            full.InputVolume,
		NoiseFilter:          full.DenoiseEnable,
		SpeakerVolume:        full.OutputVolume,
		TalkCodec:            full.Main.Compression,
		AlarmSoundMode:       -1,
		SupportedAudioCodecs: codecs,
		NoiseReduction:       &denoise,
		InputType:            inputType,
		AudioDetectSupported: full.AudioDetect.Supported,
	}
	if full.AudioDetect.Supported {
		en := full.AudioDetect.Enable
		an := full.AudioDetect.AnomalyDetect
		sens := full.AudioDetect.AnomalySensitive
		cfg.AudioDetectEnabled = &en
		cfg.AnomalyDetect = &an
		cfg.AnomalySensitive = &sens
	}
	return cfg
}

func (d *dahuaCamera) GetHikAudio(ctx context.Context, channel int) (HikAudioConfig, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	full, err := d.client.GetAudioFullDVRIP(ctx, ch)
	if err != nil {
		return HikAudioConfig{}, wrapDahuaSmartPSSErr("GetAudioFullDVRIP", err)
	}
	return mapDahuaAudioFullToConfig(full), nil
}

func (d *dahuaCamera) SetHikAudio(ctx context.Context, channel int, req HikAudioUpdate) (HikAudioConfig, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	var upd dahua.AudioFullDVRIPUpdate

	if req.MainAudioEnabled != nil || req.MainAudioCodec != nil {
		upd.Main = &dahua.AudioStreamDVRIPUpdate{
			Enable:      req.MainAudioEnabled,
			Compression: req.MainAudioCodec,
		}
	}
	if req.SubAudioEnabled != nil || req.SubAudioCodec != nil {
		upd.Sub = &dahua.AudioStreamDVRIPUpdate{
			Enable:      req.SubAudioEnabled,
			Compression: req.SubAudioCodec,
		}
	}
	if req.MicVolume != nil {
		if *req.MicVolume < 0 || *req.MicVolume > 100 {
			return HikAudioConfig{}, fmt.Errorf("micVolume %d out of range [0..100]: %w", *req.MicVolume, ErrInvalidParam)
		}
		upd.InputVolume = req.MicVolume
	}
	if req.SpeakerVolume != nil {
		if *req.SpeakerVolume < 0 || *req.SpeakerVolume > 100 {
			return HikAudioConfig{}, fmt.Errorf("speakerVolume %d out of range [0..100]: %w", *req.SpeakerVolume, ErrInvalidParam)
		}
		upd.OutputVolume = req.SpeakerVolume
	}
	if req.NoiseReduction != nil {
		upd.DenoiseEnable = req.NoiseReduction
	} else if req.NoiseFilter != nil {
		upd.DenoiseEnable = req.NoiseFilter
	}
	if req.InputType != nil {
		src := strings.TrimSpace(*req.InputType)
		switch strings.ToLower(src) {
		case "mic", "micin", "mic-in":
			norm := "Mic"
			upd.AudioSource = &norm
		case "linein", "line-in", "line":
			norm := "LineIn"
			upd.AudioSource = &norm
		default:
			return HikAudioConfig{}, fmt.Errorf("inputType %q must be Mic or LineIn: %w", src, ErrInvalidParam)
		}
	} else if req.MicInputType != nil {
		switch *req.MicInputType {
		case 0:
			norm := "Mic"
			upd.AudioSource = &norm
		case 1:
			norm := "LineIn"
			upd.AudioSource = &norm
		default:
			return HikAudioConfig{}, fmt.Errorf("micInputType %d must be 0 (Mic) or 1 (LineIn): %w", *req.MicInputType, ErrInvalidParam)
		}
	}
	if req.AudioDetectEnabled != nil || req.AnomalyDetect != nil || req.AnomalySensitive != nil {
		if req.AnomalySensitive != nil && (*req.AnomalySensitive < 0 || *req.AnomalySensitive > 100) {
			return HikAudioConfig{}, fmt.Errorf("anomalySensitive %d out of range [0..100]: %w", *req.AnomalySensitive, ErrInvalidParam)
		}
		upd.AudioDetect = &dahua.AudioDetectDVRIPUpdate{
			Enable:           req.AudioDetectEnabled,
			AnomalyDetect:    req.AnomalyDetect,
			AnomalySensitive: req.AnomalySensitive,
		}
	}

	full, err := d.client.SetAudioFullDVRIP(ctx, ch, upd)
	if err != nil {
		if strings.Contains(err.Error(), "invalid") || strings.Contains(err.Error(), "unsupported audio codec") {
			return HikAudioConfig{}, fmt.Errorf("%v: %w", err, ErrInvalidParam)
		}
		return HikAudioConfig{}, wrapDahuaSmartPSSErr("SetAudioFullDVRIP", err)
	}
	return mapDahuaAudioFullToConfig(full), nil
}

// ============================================================================
// 3. Full OSD & Watermark (Shared /api/osd-config + Dahua Watermark/FontSize)
// ============================================================================

func scaleDahuaToCanon(val, canonMax int) int {
	if val <= 0 {
		return 0
	}
	scaled := int(math.Round(float64(val) * float64(canonMax) / float64(dahua.OSDCanvasMax)))
	return clampIntRange(scaled, 0, canonMax)
}

func scaleCanonToDahua(val, canonMax int) int {
	if val <= 0 {
		return 0
	}
	if val > canonMax {
		return clampIntRange(val, 0, dahua.OSDCanvasMax)
	}
	scaled := int(math.Round(float64(val) * float64(dahua.OSDCanvasMax) / float64(canonMax)))
	return clampIntRange(scaled, 0, dahua.OSDCanvasMax)
}

func parseDahuaTimeFormatMeta(tf string) (osdType int, hour12 bool) {
	s := strings.TrimSpace(tf)
	low := strings.ToLower(s)
	if strings.Contains(s, "hh:") || strings.Contains(low, "tt") || strings.Contains(low, "am") {
		hour12 = true
	}
	switch {
	case strings.HasPrefix(low, "mm-dd-yyyy"):
		osdType = 1
	case strings.HasPrefix(low, "dd-mm-yyyy"):
		osdType = 4
	case strings.HasPrefix(low, "dd/mm/yyyy"):
		osdType = 5
	case strings.HasPrefix(low, "mm/dd/yyyy"):
		osdType = 6
	case strings.HasPrefix(low, "yyyy/mm/dd"):
		osdType = 7
	default:
		osdType = 0
	}
	return osdType, hour12
}

func formatDahuaTimeFormat(osdType int, hour12 bool) string {
	datePart := "yyyy-MM-dd"
	switch osdType {
	case 1:
		datePart = "MM-dd-yyyy"
	case 4:
		datePart = "dd-MM-yyyy"
	case 5:
		datePart = "dd/MM/yyyy"
	case 6:
		datePart = "MM/dd/yyyy"
	case 7:
		datePart = "yyyy/MM/dd"
	}
	if hour12 {
		return datePart + " hh:mm:ss tt"
	}
	return datePart + " HH:mm:ss"
}

func mapDahuaOSDFullToConfig(full dahua.OSDFullDVRIP) OSDConfigInfo {
	osdType, hour12 := parseDahuaTimeFormatMeta(full.TimeFormat)
	wmEn := full.WaterMark.Enable
	info := OSDConfigInfo{
		ChannelName:        full.ChannelName,
		ShowName:           full.ChannelTitle.EncodeBlend,
		NameX:              scaleDahuaToCanon(full.ChannelTitle.Rect[0], dahuaCanonCanvasW),
		NameY:              scaleDahuaToCanon(full.ChannelTitle.Rect[1], dahuaCanonCanvasH),
		ShowDateTime:       full.TimeTitle.EncodeBlend,
		OSDX:               scaleDahuaToCanon(full.TimeTitle.Rect[0], dahuaCanonCanvasW),
		OSDY:               scaleDahuaToCanon(full.TimeTitle.Rect[1], dahuaCanonCanvasH),
		OSDType:            osdType,
		ShowWeek:           full.TimeTitle.ShowWeek,
		Hour12:             hour12,
		OSDAttrib:          4,
		LogoOverlay:        LogoOverlayInfo{Supported: false},
		WatermarkSupported: full.WaterMark.Supported,
		WatermarkEnabled:   &wmEn,
		WatermarkText:      full.WaterMark.String,
		FontSize:           full.FontSize,
		TimeFormat:         full.TimeFormat,
	}
	return info
}

func shiftDahuaRect(cur [4]int, newX, newY *int, defaultW, defaultH int) [4]int {
	w := cur[2] - cur[0]
	h := cur[3] - cur[1]
	if w <= 0 {
		w = defaultW
	}
	if h <= 0 {
		h = defaultH
	}
	x1 := cur[0]
	y1 := cur[1]
	if newX != nil {
		x1 = scaleCanonToDahua(*newX, dahuaCanonCanvasW)
	}
	if newY != nil {
		y1 = scaleCanonToDahua(*newY, dahuaCanonCanvasH)
	}
	x2 := x1 + w
	if x2 > dahua.OSDCanvasMax {
		x2 = dahua.OSDCanvasMax
	}
	y2 := y1 + h
	if y2 > dahua.OSDCanvasMax {
		y2 = dahua.OSDCanvasMax
	}
	return [4]int{x1, y1, x2, y2}
}

func (d *dahuaCamera) GetOSDConfig(ctx context.Context, channel int) (OSDConfigInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	full, err := d.client.GetOSDFullDVRIP(ctx, ch)
	if err != nil {
		return OSDConfigInfo{}, wrapDahuaSmartPSSErr("GetOSDFullDVRIP", err)
	}
	return mapDahuaOSDFullToConfig(full), nil
}

func (d *dahuaCamera) SetOSDConfig(ctx context.Context, channel int, req OSDConfigUpdate) (OSDConfigInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	for _, pair := range []struct {
		name string
		val  *int
	}{
		{"nameX", req.NameX}, {"nameY", req.NameY}, {"osdX", req.OSDX}, {"osdY", req.OSDY},
	} {
		if pair.val != nil && (*pair.val < 0 || *pair.val > dahua.OSDCanvasMax) {
			return OSDConfigInfo{}, fmt.Errorf("%s %d out of range: %w", pair.name, *pair.val, ErrInvalidParam)
		}
	}
	if req.FontSize != nil && (*req.FontSize < 0 || *req.FontSize > 128) {
		return OSDConfigInfo{}, fmt.Errorf("fontSize %d out of range [0..128]: %w", *req.FontSize, ErrInvalidParam)
	}

	var cur dahua.OSDFullDVRIP
	needCur := req.NameX != nil || req.NameY != nil || req.OSDX != nil || req.OSDY != nil ||
		(req.TimeFormat == nil && (req.OSDType != nil || req.Hour12 != nil))
	if needCur {
		cur, err = d.client.GetOSDFullDVRIP(ctx, ch)
		if err != nil {
			return OSDConfigInfo{}, wrapDahuaSmartPSSErr("GetOSDFullDVRIP", err)
		}
	}

	upd := dahua.OSDFullDVRIPUpdate{
		ChannelName:      req.ChannelName,
		ChannelTitleShow: req.ShowName,
		TimeTitleShow:    req.ShowDateTime,
		ShowWeek:         req.ShowWeek,
		FontSize:         req.FontSize,
		WaterMarkEnable:  req.WatermarkEnabled,
		WaterMarkString:  req.WatermarkText,
	}
	if req.NameX != nil || req.NameY != nil {
		r := shiftDahuaRect(cur.ChannelTitle.Rect, req.NameX, req.NameY, 2000, 500)
		upd.ChannelTitleRect = &r
	}
	if req.OSDX != nil || req.OSDY != nil {
		r := shiftDahuaRect(cur.TimeTitle.Rect, req.OSDX, req.OSDY, 2400, 500)
		upd.TimeTitleRect = &r
	}
	if req.TimeFormat != nil {
		upd.TimeFormat = req.TimeFormat
	} else if req.OSDType != nil || req.Hour12 != nil {
		curType, cur12 := parseDahuaTimeFormatMeta(cur.TimeFormat)
		if req.OSDType != nil {
			curType = *req.OSDType
		}
		if req.Hour12 != nil {
			cur12 = *req.Hour12
		}
		tf := formatDahuaTimeFormat(curType, cur12)
		upd.TimeFormat = &tf
	}

	full, err := d.client.SetOSDFullDVRIP(ctx, ch, upd)
	if err != nil {
		return OSDConfigInfo{}, wrapDahuaSmartPSSErr("SetOSDFullDVRIP", err)
	}
	return mapDahuaOSDFullToConfig(full), nil
}

// ============================================================================
// 4. Privacy Mask (Shared /api/privacy-mask, 704x576 <-> 8192x8192)
// ============================================================================

func mapDahuaPrivacyMaskToConfig(pm dahua.PrivacyMaskDVRIP) PrivacyMaskConfig {
	zones := make([]PrivacyMaskZone, 0, len(pm.Zones))
	for _, z := range pm.Zones {
		x1 := scaleDahuaToCanon(z.X, dahuaCanonCanvasW)
		x2 := scaleDahuaToCanon(z.X+z.W, dahuaCanonCanvasW)
		y1 := scaleDahuaToCanon(z.Y, dahuaCanonCanvasH)
		y2 := scaleDahuaToCanon(z.Y+z.H, dahuaCanonCanvasH)
		if z.W > 0 && x1 >= dahuaCanonCanvasW {
			x1 = dahuaCanonCanvasW - 1
		}
		if z.H > 0 && y1 >= dahuaCanonCanvasH {
			y1 = dahuaCanonCanvasH - 1
		}
		w := x2 - x1
		h := y2 - y1
		if w <= 0 {
			w = 1
		}
		if h <= 0 {
			h = 1
		}
		if x1+w > dahuaCanonCanvasW {
			w = dahuaCanonCanvasW - x1
		}
		if y1+h > dahuaCanonCanvasH {
			h = dahuaCanonCanvasH - y1
		}
		if w > 0 && h > 0 {
			zones = append(zones, PrivacyMaskZone{X: x1, Y: y1, W: w, H: h})
		}
	}
	maxZones := pm.MaxZones
	if maxZones <= 0 {
		maxZones = dahua.DefaultPrivacyMaskMaxZones
	}
	return PrivacyMaskConfig{
		Enabled:  pm.Enabled,
		MaxZones: maxZones,
		CanvasW:  dahuaCanonCanvasW,
		CanvasH:  dahuaCanonCanvasH,
		Zones:    zones,
	}
}

func (d *dahuaCamera) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	pm, err := d.client.GetPrivacyMaskDVRIP(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapDahuaSmartPSSErr("GetPrivacyMaskDVRIP", err)
	}
	return mapDahuaPrivacyMaskToConfig(pm), nil
}

func (d *dahuaCamera) SetPrivacyMask(ctx context.Context, channel int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	cur, err := d.client.GetPrivacyMaskDVRIP(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapDahuaSmartPSSErr("GetPrivacyMaskDVRIP", err)
	}
	if req.Enabled == nil && req.Zones == nil {
		return mapDahuaPrivacyMaskToConfig(cur), nil
	}
	maxZones := cur.MaxZones
	if maxZones <= 0 {
		maxZones = dahua.DefaultPrivacyMaskMaxZones
	}
	enabled := cur.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	// Pass nil rects when req.Zones == nil so SetPrivacyMaskDVRIP toggles
	// EncodeBlend & PreviewBlend on stored cover slots without clobbering
	// previously saved rectangles (including when toggling OFF -> ON).
	var rects []dahua.PrivacyMaskRect
	if req.Zones != nil {
		inZones := *req.Zones
		if len(inZones) > maxZones {
			return PrivacyMaskConfig{}, fmt.Errorf("too many privacy mask zones (%d > max %d): %w", len(inZones), maxZones, ErrInvalidParam)
		}
		native8192 := false
		for _, z := range inZones {
			if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 {
				return PrivacyMaskConfig{}, fmt.Errorf("invalid privacy mask zone %+v: %w", z, ErrInvalidParam)
			}
			if z.X+z.W > dahua.OSDCanvasMax || z.Y+z.H > dahua.OSDCanvasMax {
				return PrivacyMaskConfig{}, fmt.Errorf("privacy mask zone %+v exceeds 8192 canvas: %w", z, ErrInvalidParam)
			}
			if z.X+z.W > dahuaCanonCanvasW || z.Y+z.H > dahuaCanonCanvasH {
				native8192 = true
			}
		}
		rects = make([]dahua.PrivacyMaskRect, 0, len(inZones))
		for _, z := range inZones {
			if native8192 {
				rects = append(rects, dahua.PrivacyMaskRect{X: z.X, Y: z.Y, W: z.W, H: z.H})
				continue
			}
			x1 := scaleCanonToDahua(z.X, dahuaCanonCanvasW)
			y1 := scaleCanonToDahua(z.Y, dahuaCanonCanvasH)
			x2 := scaleCanonToDahua(z.X+z.W, dahuaCanonCanvasW)
			y2 := scaleCanonToDahua(z.Y+z.H, dahuaCanonCanvasH)
			if x2 <= x1 {
				x2 = clampIntRange(x1+1, 1, dahua.OSDCanvasMax)
			}
			if y2 <= y1 {
				y2 = clampIntRange(y1+1, 1, dahua.OSDCanvasMax)
			}
			rects = append(rects, dahua.PrivacyMaskRect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1})
		}
	}

	updated, err := d.client.SetPrivacyMaskDVRIP(ctx, ch, enabled, rects)
	if err != nil {
		return PrivacyMaskConfig{}, wrapDahuaSmartPSSErr("SetPrivacyMaskDVRIP", err)
	}
	return mapDahuaPrivacyMaskToConfig(updated), nil
}

// ============================================================================
// 5. Motion Detection 18x22 Grid (Shared /api/motion)
// ============================================================================

func mapDahuaMotionToConfig(m dahua.MotionDVRIP) MotionConfigInfo {
	sup := m.Supported
	sens := m.Level
	if sens == 0 && m.Sensitive > 0 {
		sens = clampIntRange(int(math.Round(float64(m.Sensitive)/20.0)), 0, 5)
	}
	sens = clampIntRange(sens, 0, 5)
	grid := dahua.MotionRegionToGridSlice(m.Region)
	return MotionConfigInfo{
		Enabled:        m.Enable,
		Sensitivity:    sens,
		FullScreen:     m.FullScreen,
		Grid:           grid,
		CellCount:      m.CellCount,
		RecordTrigger:  m.EventHandler.RecordEnable,
		NotifyCenter:   m.EventHandler.LogEnable,
		AudibleWarning: m.EventHandler.BeepEnable,
		MonitorWarning: m.EventHandler.VoiceEnable || m.EventHandler.LightingLink,
		EmailWarning:   m.EventHandler.MailEnable,
		Schedule24x7:   m.EventHandler.Schedule24x7,
		Supported:      &sup,
	}
}

func (d *dahuaCamera) GetMotionConfig(ctx context.Context, channel int) (MotionConfigInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	m, err := d.client.GetMotionDVRIP(ctx, ch)
	if err != nil {
		return MotionConfigInfo{}, wrapDahuaSmartPSSErr("GetMotionDVRIP", err)
	}
	return mapDahuaMotionToConfig(m), nil
}

func (d *dahuaCamera) SetMotionConfig(ctx context.Context, channel int, req MotionConfigUpdate) (MotionConfigInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	upd := dahua.MotionDVRIPUpdate{
		Enable:     req.Enabled,
		FullScreen: req.FullScreen,
	}
	if req.Sensitivity != nil {
		if *req.Sensitivity < 0 || *req.Sensitivity > 5 {
			return MotionConfigInfo{}, fmt.Errorf("sensitivity %d out of range [0..5]: %w", *req.Sensitivity, ErrInvalidParam)
		}
		lvl := *req.Sensitivity
		sens := clampIntRange(lvl*20, 0, 100)
		upd.Level = &lvl
		upd.Sensitive = &sens
	}
	if req.Grid != nil {
		region, gerr := dahua.GridSliceToMotionRegion(req.Grid)
		if gerr != nil {
			return MotionConfigInfo{}, fmt.Errorf("%v: %w", gerr, ErrInvalidParam)
		}
		upd.Region = &region
	}
	if req.RecordTrigger != nil || req.NotifyCenter != nil || req.AudibleWarning != nil ||
		req.MonitorWarning != nil || req.EmailWarning != nil || req.Schedule24x7 != nil {
		upd.EventHandler = &dahua.MotionEventHandlerUpdate{
			RecordEnable: req.RecordTrigger,
			LogEnable:    req.NotifyCenter,
			BeepEnable:   req.AudibleWarning,
			VoiceEnable:  req.MonitorWarning,
			MailEnable:   req.EmailWarning,
			Schedule24x7: req.Schedule24x7,
		}
	}

	updated, err := d.client.SetMotionDVRIP(ctx, ch, upd)
	if err != nil {
		return MotionConfigInfo{}, wrapDahuaSmartPSSErr("SetMotionDVRIP", err)
	}
	return mapDahuaMotionToConfig(updated), nil
}

// ============================================================================
// 6. System Exceptions (Shared /api/exceptions)
// ============================================================================

func mapDahuaExceptionsToConfig(ex dahua.ExceptionsDVRIP) ExceptionsConfig {
	items := make([]ExceptionItem, 0, len(ex.Items))
	for _, it := range ex.Items {
		label := dahuaExceptionLabels[it.Key]
		if label == "" {
			label = it.Label
		}
		items = append(items, ExceptionItem{
			Key:            it.Key,
			Label:          label,
			MonitorWarning: it.TipEnable,
			AudibleWarning: it.BeepEnable,
			NotifyCenter:   it.LogEnable,
			AlarmOut:       it.AlarmOutEnable,
			Email:          it.MailEnable,
		})
	}
	return ExceptionsConfig{Items: items}
}

func (d *dahuaCamera) GetExceptions(ctx context.Context) (ExceptionsConfig, error) {
	ex, err := d.client.GetExceptionsDVRIP(ctx)
	if err != nil {
		return ExceptionsConfig{}, wrapDahuaSmartPSSErr("GetExceptionsDVRIP", err)
	}
	return mapDahuaExceptionsToConfig(ex), nil
}

func (d *dahuaCamera) SetExceptions(ctx context.Context, req ExceptionsUpdate) (ExceptionsConfig, error) {
	items := make([]dahua.ExceptionItemDVRIPUpdate, 0, len(req.Items))
	for i, it := range req.Items {
		if _, ok := dahuaExceptionLabels[it.Key]; !ok {
			return ExceptionsConfig{}, fmt.Errorf("exceptions item %d unknown key %q: %w", i, it.Key, ErrInvalidParam)
		}
		en := it.MonitorWarning || it.AudibleWarning || it.NotifyCenter || it.AlarmOut || it.Email
		items = append(items, dahua.ExceptionItemDVRIPUpdate{
			Key:            it.Key,
			Enable:         &en,
			TipEnable:      it.MonitorWarning,
			BeepEnable:     it.AudibleWarning,
			LogEnable:      it.NotifyCenter,
			AlarmOutEnable: it.AlarmOut,
			MailEnable:     it.Email,
		})
	}
	ex, err := d.client.SetExceptionsDVRIP(ctx, dahua.ExceptionsDVRIPUpdate{Items: items})
	if err != nil {
		return ExceptionsConfig{}, wrapDahuaSmartPSSErr("SetExceptionsDVRIP", err)
	}
	return mapDahuaExceptionsToConfig(ex), nil
}

// ============================================================================
// 7. Cloud / P2P (Shared /api/ezviz-cloud + alias /api/cloud-p2p)
// ============================================================================

func mapDahuaCloudToInfo(p dahua.CloudP2PDVRIP) EzvizCloudInfo {
	status := 0
	if p.Online {
		status = 1
	}
	info := EzvizCloudInfo{
		Enabled:          p.Enable,
		Online:           p.Online,
		DevStatus:        status,
		Domain:           p.RsServerIP,
		NetMode:          1,
		EnableTiming:     p.TimeSync,
		HasVerifCode:     false,
		CloudType:        p.Type,
		DevBind:          p.DevBind,
		AuthorityLimited: p.AuthorityLimited,
	}
	if p.HasT2UServer {
		t2u := p.T2UEnable
		info.T2UEnabled = &t2u
	}
	return info
}

func (d *dahuaCamera) GetEzvizCloud(ctx context.Context) (EzvizCloudInfo, error) {
	p, err := d.client.GetCloudP2P(ctx)
	if err != nil {
		return EzvizCloudInfo{}, wrapDahuaSmartPSSErr("GetCloudP2P", err)
	}
	return mapDahuaCloudToInfo(p), nil
}

func (d *dahuaCamera) SetEzvizCloud(ctx context.Context, req EzvizCloudUpdate) (EzvizCloudInfo, error) {
	if req.CloudType != nil {
		t := strings.ToLower(strings.TrimSpace(*req.CloudType))
		if t != "easy4ip" && t != "lechange" {
			return EzvizCloudInfo{}, fmt.Errorf("cloudType %q must be easy4ip or lechange: %w", *req.CloudType, ErrInvalidParam)
		}
	}
	upd := dahua.CloudP2PUpdate{
		Enable:     req.Enabled,
		Type:       req.CloudType,
		RsServerIP: req.Domain,
		TimeSync:   req.EnableTiming,
		T2UEnable:  req.T2UEnabled,
	}
	p, err := d.client.SetCloudP2P(ctx, upd)
	if err != nil {
		return EzvizCloudInfo{}, wrapDahuaSmartPSSErr("SetCloudP2P", err)
	}
	return mapDahuaCloudToInfo(p), nil
}

// ============================================================================
// 8. Network Advanced (Shared /api/network-advanced)
// ============================================================================

func mapDahuaNetAdvToInfo(n dahua.NetworkAdvancedDVRIP) NetworkAdvancedInfo {
	var mappings []UPnPPortMapping
	if len(n.UPnPMappings) > 0 {
		mappings = make([]UPnPPortMapping, 0, len(n.UPnPMappings))
		for _, m := range n.UPnPMappings {
			mappings = append(mappings, UPnPPortMapping{
				ServiceName: m.ServiceName,
				Protocol:    m.Protocol,
				InnerPort:   m.InnerPort,
				OuterPort:   m.OuterPort,
				Status:      m.Status,
			})
		}
	}
	httpsEn := n.HTTPSEnable
	webEn := n.WebEnable
	rtspEn := n.RTSPEnable
	return NetworkAdvancedInfo{
		RTSPPort:                   n.RTSPPort,
		HTTPPort:                   n.WebPort,
		SDKPort:                    n.TCPPort,
		MTU:                        n.MTU,
		UPnPEnabled:                n.UPnPEnable,
		NATEnabled:                 n.UPnPWorking,
		RebootRequiredOnPortChange: true,
		DVRIPPort:                  n.TCPPort,
		HTTPSPort:                  n.HTTPSPort,
		HTTPSEnabled:               &httpsEn,
		WebEnabled:                 &webEn,
		RTSPEnabled:                &rtspEn,
		DefaultInterface:           n.DefaultInterface,
		UPnPWorking:                n.UPnPWorking,
		UPnPInnerIP:                n.UPnPInnerIP,
		UPnPOuterIP:                n.UPnPOuterIP,
		UPnPMappings:               mappings,
		AuthorityLimited:           n.AuthorityLimited,
	}
}

func (d *dahuaCamera) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedInfo, error) {
	n, err := d.client.GetNetworkAdvancedDVRIP(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, wrapDahuaSmartPSSErr("GetNetworkAdvancedDVRIP", err)
	}
	return mapDahuaNetAdvToInfo(n), nil
}

func (d *dahuaCamera) SetNetworkAdvanced(ctx context.Context, req NetworkAdvancedUpdate) (NetworkAdvancedInfo, bool, error) {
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

	tcpPort := req.DVRIPPort
	if tcpPort == nil {
		tcpPort = req.SDKPort
	}
	upd := dahua.NetworkAdvancedDVRIPUpdate{
		TCPPort:     tcpPort,
		WebPort:     req.HTTPPort,
		WebEnable:   req.WebEnabled,
		HTTPSPort:   req.HTTPSPort,
		HTTPSEnable: req.HTTPSEnabled,
		RTSPPort:    req.RTSPPort,
		RTSPEnable:  req.RTSPEnabled,
		MTU:         req.MTU,
		UPnPEnable:  req.UPnPEnabled,
	}
	res, err := d.client.SetNetworkAdvancedDVRIP(ctx, upd)
	if err != nil {
		return NetworkAdvancedInfo{}, false, wrapDahuaSmartPSSErr("SetNetworkAdvancedDVRIP", err)
	}
	return mapDahuaNetAdvToInfo(res), res.RebootRecommended, nil
}

// ============================================================================
// 9. Security Config (Shared /api/security)
// ============================================================================

func mapDahuaSecurityToInfo(s dahua.SecurityDVRIP, recycle bool) SecurityConfigInfo {
	onvif := s.ONVIFEnable
	cgi := s.CGIEnable
	af := s.AccessFilterEnable
	return SecurityConfigInfo{
		DeviceName:          s.MachineName,
		RecycleRecord:       recycle,
		TelnetEnabled:       s.TelnetEnable,
		SSHEnabled:          s.SSHEnable,
		LoginLockEnabled:    s.LockLoginEnable,
		ONVIFEnabled:        &onvif,
		CGIEnabled:          &cgi,
		AccessFilterEnabled: &af,
		AccessFilterType:    s.AccessFilterType,
		LockLoginTimes:      s.LockLoginTimes,
		LoginFailLockTime:   s.LoginFailLockTime,
		AuthorityLimited:    s.AuthorityLimited,
		DeniedTables:        s.DeniedTables,
	}
}

func (d *dahuaCamera) GetSecurityConfig(ctx context.Context) (SecurityConfigInfo, error) {
	sec, err := d.client.GetSecurityDVRIP(ctx)
	if err != nil {
		return SecurityConfigInfo{}, wrapDahuaSmartPSSErr("GetSecurityDVRIP", err)
	}
	recycle := false
	if rec, rerr := d.client.GetRecordScheduleDVRIP(ctx, 0); rerr == nil {
		recycle = rec.OverWrite
	}
	return mapDahuaSecurityToInfo(sec, recycle), nil
}

func (d *dahuaCamera) SetSecurityConfig(ctx context.Context, req SecurityConfigUpdate) (SecurityConfigInfo, error) {
	if req.LockLoginTimes != nil && (*req.LockLoginTimes < 1 || *req.LockLoginTimes > 100) {
		return SecurityConfigInfo{}, fmt.Errorf("lockLoginTimes %d must be 1..100: %w", *req.LockLoginTimes, ErrInvalidParam)
	}
	if req.LoginFailLockTime != nil && (*req.LoginFailLockTime < 10 || *req.LoginFailLockTime > 86400) {
		return SecurityConfigInfo{}, fmt.Errorf("loginFailLockTime %d must be 10..86400: %w", *req.LoginFailLockTime, ErrInvalidParam)
	}

	upd := dahua.SecurityDVRIPUpdate{
		MachineName:        req.DeviceName,
		LockLoginEnable:    req.LoginLockEnabled,
		LockLoginTimes:     req.LockLoginTimes,
		LoginFailLockTime:  req.LoginFailLockTime,
		ONVIFEnable:        req.ONVIFEnabled,
		CGIEnable:          req.CGIEnabled,
		SSHEnable:          req.SSHEnabled,
		TelnetEnable:       req.TelnetEnabled,
		AccessFilterEnable: req.AccessFilterEnabled,
	}
	hasSecFields := upd.MachineName != nil || upd.LockLoginEnable != nil || upd.LockLoginTimes != nil ||
		upd.LoginFailLockTime != nil || upd.ONVIFEnable != nil || upd.CGIEnable != nil ||
		upd.SSHEnable != nil || upd.TelnetEnable != nil || upd.AccessFilterEnable != nil

	var sec dahua.SecurityDVRIP
	var err error
	if hasSecFields {
		sec, err = d.client.SetSecurityDVRIP(ctx, upd)
		if err != nil {
			return SecurityConfigInfo{}, wrapDahuaSmartPSSErr("SetSecurityDVRIP", err)
		}
	} else {
		sec, err = d.client.GetSecurityDVRIP(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapDahuaSmartPSSErr("GetSecurityDVRIP", err)
		}
	}

	recycle := false
	if req.RecycleRecord != nil {
		if rec, rerr := d.client.SetRecordScheduleDVRIP(ctx, 0, dahua.RecordScheduleDVRIPUpdate{OverWrite: req.RecycleRecord}); rerr != nil {
			return SecurityConfigInfo{}, wrapDahuaSmartPSSErr("SetRecordScheduleDVRIP(OverWrite)", rerr)
		} else {
			recycle = rec.OverWrite
		}
	} else if rec, rerr := d.client.GetRecordScheduleDVRIP(ctx, 0); rerr == nil {
		recycle = rec.OverWrite
	}

	return mapDahuaSecurityToInfo(sec, recycle), nil
}

// ============================================================================
// 10. Zone & DST (Shared /api/device-time)
// ============================================================================

func dahuaDSTPointToInfo(pt *dahua.DSTTimePoint) *DSTTimePointInfo {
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

func infoDSTPointToDahua(pt *DSTTimePointInfo) *dahua.DSTTimePoint {
	if pt == nil {
		return nil
	}
	return &dahua.DSTTimePoint{
		Month:  pt.Month,
		Week:   pt.WeekNo,
		Day:    pt.WeekDate,
		Hour:   pt.Hour,
		Minute: pt.Minute,
	}
}

func (d *dahuaCamera) GetZoneAndDST(ctx context.Context) (ZoneAndDSTInfo, error) {
	z, err := d.client.GetZoneAndDST(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapDahuaSmartPSSErr("GetZoneAndDST", err)
	}
	return ZoneAndDSTInfo{
		TimezoneIndex: z.TimeZoneIndex,
		DSTEnabled:    z.DSTEnable,
		DSTBiasMin:    z.DSTBiasMin,
		BeginPoint:    dahuaDSTPointToInfo(z.DSTStart),
		EndPoint:      dahuaDSTPointToInfo(z.DSTEnd),
	}, nil
}

func (d *dahuaCamera) SetZoneAndDST(ctx context.Context, req ZoneAndDSTUpdate) (ZoneAndDSTInfo, error) {
	if req.DSTBiasMin != nil && (*req.DSTBiasMin < 0 || *req.DSTBiasMin > 255) {
		return ZoneAndDSTInfo{}, fmt.Errorf("dstBiasMin %d must be 0..255: %w", *req.DSTBiasMin, ErrInvalidParam)
	}
	cur, err := d.client.GetZoneAndDST(ctx)
	if err != nil {
		cur = dahua.ZoneAndDST{}
	}
	if req.TimezoneIndex != nil {
		cur.TimeZoneIndex = *req.TimezoneIndex
	}
	if req.DSTEnabled != nil {
		cur.DSTEnable = *req.DSTEnabled
	}
	if req.DSTBiasMin != nil {
		cur.DSTBiasMin = *req.DSTBiasMin
	}
	if req.BeginPoint != nil {
		cur.DSTStart = infoDSTPointToDahua(req.BeginPoint)
	}
	if req.EndPoint != nil {
		cur.DSTEnd = infoDSTPointToDahua(req.EndPoint)
	}
	updated, err := d.client.SetZoneAndDST(ctx, cur)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapDahuaSmartPSSErr("SetZoneAndDST", err)
	}
	return ZoneAndDSTInfo{
		TimezoneIndex: updated.TimeZoneIndex,
		DSTEnabled:    updated.DSTEnable,
		DSTBiasMin:    updated.DSTBiasMin,
		BeginPoint:    dahuaDSTPointToInfo(updated.DSTStart),
		EndPoint:      dahuaDSTPointToInfo(updated.DSTEnd),
	}, nil
}

// ============================================================================
// 11. Dynamic Capabilities (Shared /api/capabilities)
// ============================================================================

func (d *dahuaCamera) GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error) {
	caps, err := d.client.GetDeviceCapabilitiesDVRIP(ctx, 0)
	if err != nil && ctx != nil && ctx.Err() != nil {
		return DeviceCapabilitiesInfo{}, err
	}

	resolutions := caps.Resolutions
	if resolutions == nil {
		resolutions = []string{}
	}
	videoCodecs := caps.VideoCodecs
	if videoCodecs == nil {
		videoCodecs = []string{}
	}
	audioCodecs := caps.AudioCodecs
	if len(audioCodecs) == 0 {
		audioCodecs = append([]string(nil), dahuaDefaultAudioCodecs...)
	}
	voiceTalk := append([]string(nil), audioCodecs...)

	info := DeviceCapabilitiesInfo{
		Resolutions:           resolutions,
		VideoCodecs:           videoCodecs,
		AudioCodecs:           audioCodecs,
		VoiceTalkCodecs:       voiceTalk,
		HasWDR:                caps.HasWDR,
		HasHLC:                caps.HasHLC,
		HasSmartIR:            caps.HasSmartIR,
		HasPrivacyMask:        true,
		HasLogoOverlay:        false,
		ShowStringNumber:      4,
		PTZSupported:          true,
		MaxPresets:            300,
		EventTypes:            []string{"MotionDetect", "AudioDetect", "StorageFailure", "NetAbort", "IPConflict", "LoginFailureAlarm"},
		QuotaRatioSupported:   caps.QuotaSupported,
		Vendor:                "dahua",
		MaxPTZSpeed:           8,
		SupportsSMART:          true,
		SupportsNVRChannels:    d.device.IsNVR,
		SupportsAuditLogs:      true,
		SupportsUsersSessions:  true,
		SupportsRecordSchedule: true,
		SupportsSecurity:       true,
		SupportsExceptions:     true,
	}

	// Best-effort SmartPSS feature discovery over the active DVRIP session.
	if det, derr := d.client.GetDeterrenceStatus(ctx, 0); derr == nil {
		info.SupportsDeterrenceLight = det.SupportControlLight
		info.SupportsDeterrenceSpeaker = det.SupportControlSpeaker
	}
	if smd, serr := d.client.GetSMDDVRIP(ctx, 0); serr == nil && smd.Supported {
		info.SupportsSMD = true
		info.EventTypes = append(info.EventTypes, "SmartMotionDetect")
	}
	if ex, eerr := d.client.GetImouPTZExtras(ctx, 0); eerr == nil {
		info.SupportsImouSmartTrack = ex.SmartTrackSupported
		info.SupportsImouLensMask = ex.LensMaskSupported
	}
	if !info.SupportsNVRChannels {
		if cnt, cerr := d.client.GetNVRChannelCount(ctx); cerr == nil && (cnt.MaxTotal > 1 || cnt.CurRemote > 0) {
			info.SupportsNVRChannels = true
		}
	}

	return info, nil
}

// ============================================================================
// 12. PTZ Presets List (/api/ptz/presets)
// ============================================================================

func (d *dahuaCamera) GetPTZPresets(ctx context.Context, channel int) ([]PTZPresetInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return nil, err
	}
	presets, err := d.client.GetPTZPresets(ctx, ch)
	if err != nil {
		return nil, wrapDahuaSmartPSSErr("GetPTZPresets", err)
	}
	out := make([]PTZPresetInfo, 0, len(presets))
	for _, p := range presets {
		out = append(out, PTZPresetInfo{
			Index:    p.Index,
			Name:     p.Name,
			Pan:      p.Pan,
			Tilt:     p.Tilt,
			Zoom:     p.Zoom,
			StayTime: p.StayTime,
			Speed:    p.Speed,
			Enabled:  p.Enabled,
		})
	}
	return out, nil
}

// ============================================================================
// 13. HDD S.M.A.R.T. & SD CID Health (/api/storage/smart + nvr_health.go)
// ============================================================================

func (d *dahuaCamera) GetHDDHealth(ctx context.Context) ([]HDDHealthInfo, error) {
	raw, err := d.client.GetHDDHealth(ctx)
	if err != nil {
		return nil, wrapDahuaSmartPSSErr("GetHDDHealth", err)
	}
	out := make([]HDDHealthInfo, 0, len(raw))
	for _, h := range raw {
		attrs := h.Attributes
		if attrs == nil {
			attrs = []dahua.SMARTAttribute{}
		}
		health := h.HealthStatus
		if health == "" {
			health = dahua.HDDHealthHealthy
		}
		warnings := append([]string(nil), h.Warnings...)
		if h.TemperatureC >= 60 {
			health = dahua.HDDHealthCritical
			if !strings.Contains(strings.Join(warnings, ";"), "critical_temperature") {
				warnings = append(warnings, fmt.Sprintf("critical_temperature:%dC", h.TemperatureC))
			}
		} else if h.TemperatureC >= 55 && health == dahua.HDDHealthHealthy {
			health = dahua.HDDHealthWarning
			if !strings.Contains(strings.Join(warnings, ";"), "high_temperature") {
				warnings = append(warnings, fmt.Sprintf("high_temperature:%dC", h.TemperatureC))
			}
		}
		lowerName := strings.ToLower(h.Name)
		isSD := h.CIDInfo != nil ||
			strings.EqualFold(h.Bus, "MMC") ||
			strings.EqualFold(h.Bus, "SD") ||
			strings.Contains(lowerName, "mmc") ||
			strings.HasPrefix(lowerName, "sd-") ||
			strings.HasPrefix(lowerName, "sd_")
		out = append(out, HDDHealthInfo{
			Name:                 h.Name,
			Model:                h.Model,
			Serial:               h.SerialNo,
			Firmware:             h.Firmware,
			Bus:                  h.Bus,
			WorkGroup:            h.WorkGroup,
			CapacityMB:           h.CapacityBytes / (1024 * 1024),
			UsedMB:               h.UsedBytes / (1024 * 1024),
			TemperatureC:         h.TemperatureC,
			PowerOnHours:         h.PowerOnHours,
			ReallocatedSectors:   h.ReallocatedSectors,
			PendingSectors:       h.PendingSectors,
			UncorrectableSectors: h.UncorrectableSectors,
			CRCErrors:            h.CRCErrors,
			Health:               health,
			HealthReason:         strings.Join(warnings, "; "),
			SmartSupported:       h.SmartSupported,
			IsSD:                 isSD,
			SDCID:                h.CIDInfo,
			Attributes:           attrs,
		})
	}
	return out, nil
}

// ============================================================================
// 14. System Telemetry (/api/system/telemetry)
// ============================================================================

func (d *dahuaCamera) GetSystemTelemetry(ctx context.Context) (SystemTelemetryInfo, error) {
	tel, err := d.client.GetSystemTelemetry(ctx)
	if err != nil {
		return SystemTelemetryInfo{}, wrapDahuaSmartPSSErr("GetSystemTelemetry", err)
	}
	usedMB := tel.MemoryUsedMB
	if usedMB == 0 && tel.MemoryTotalMB > 0 && tel.MemoryFreeMB <= tel.MemoryTotalMB {
		usedMB = tel.MemoryTotalMB - tel.MemoryFreeMB
	}
	var usedPct float64
	if tel.MemoryTotalMB > 0 {
		usedPct = math.Round(float64(usedMB)*1000.0/float64(tel.MemoryTotalMB)) / 10.0
	}

	var uptimeSec int64
	if up, uerr := d.client.Uptime(); uerr == nil && up > 0 {
		uptimeSec = up
	}

	serial := tel.SerialNumber
	if serial == "" {
		if sn, serr := d.client.GetSerialNumber(); serr == nil {
			serial = sn
		}
	}

	fwVersion := ""
	if swResp, swErr := d.client.Call("magicBox.getSoftwareVersion", nil); swErr == nil && len(swResp.Params) > 0 {
		var wrap struct {
			Version dahua.SoftwareVersionInfo `json:"version"`
		}
		if json.Unmarshal(swResp.Params, &wrap) == nil && wrap.Version.Version != "" {
			fwVersion = wrap.Version.Version
		} else {
			var sw dahua.SoftwareVersionInfo
			if json.Unmarshal(swResp.Params, &sw) == nil && sw.Version != "" {
				fwVersion = sw.Version
			}
		}
	}
	if fwVersion == "" {
		fwVersion = tel.HardwareVersion
	}

	return SystemTelemetryInfo{
		CPUUsagePercent:   tel.CPUUsagePercent,
		MemoryTotalMB:     tel.MemoryTotalMB,
		MemoryFreeMB:      tel.MemoryFreeMB,
		MemoryUsedMB:      usedMB,
		MemoryUsedPercent: usedPct,
		UptimeSeconds:     uptimeSec,
		SerialNumber:      serial,
		DeviceType:        tel.DeviceType,
		FirmwareVersion:   fwVersion,
		Processor:         tel.Processor,
		HasRTC:            tel.HasRTC,
		AuthorityLimited:  tel.AuthorityLimited,
	}, nil
}

// ============================================================================
// 15. Smart Motion Detection (/api/smd)
// ============================================================================

func mapDahuaSMDToInfo(s dahua.SMDDVRIP) SMDConfigInfo {
	return SMDConfigInfo{
		Enabled:     s.Enable,
		Sensitivity: s.Sensitivity,
		Human:       s.Human,
		Vehicle:     s.Vehicle,
		Animal:      s.Animal,
		Supported:   s.Supported,
		TableName:   s.TableName,
	}
}

func (d *dahuaCamera) GetSMD(ctx context.Context, channel int) (SMDConfigInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	s, err := d.client.GetSMDDVRIP(ctx, ch)
	if err != nil {
		return SMDConfigInfo{}, wrapDahuaSmartPSSErr("GetSMDDVRIP", err)
	}
	return mapDahuaSMDToInfo(s), nil
}

func (d *dahuaCamera) SetSMD(ctx context.Context, channel int, req SMDConfigUpdate) (SMDConfigInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return SMDConfigInfo{}, err
	}
	if req.Sensitivity != nil {
		switch strings.ToLower(strings.TrimSpace(*req.Sensitivity)) {
		case "low", "middle", "medium", "high":
		default:
			return SMDConfigInfo{}, fmt.Errorf("sensitivity %q must be Low, Middle, or High: %w", *req.Sensitivity, ErrInvalidParam)
		}
	}
	s, err := d.client.SetSMDDVRIP(ctx, ch, dahua.SMDDVRIPUpdate{
		Enable:      req.Enabled,
		Sensitivity: req.Sensitivity,
		Human:       req.Human,
		Vehicle:     req.Vehicle,
		Animal:      req.Animal,
	})
	if err != nil {
		return SMDConfigInfo{}, wrapDahuaSmartPSSErr("SetSMDDVRIP", err)
	}
	return mapDahuaSMDToInfo(s), nil
}

// ============================================================================
// 16. Active Deterrence (/api/deterrence)
// ============================================================================

func mapDahuaDeterrenceToInfo(st dahua.DeterrenceStatus) DeterrenceInfo {
	return DeterrenceInfo{
		Supported:        st.Supported,
		SupportedLight:   st.SupportControlLight,
		SupportedSpeaker: st.SupportControlSpeaker,
		LightOn:          strings.EqualFold(strings.TrimSpace(st.WhiteLight), "on"),
		SpeakerOn:        strings.EqualFold(strings.TrimSpace(st.Speaker), "on"),
	}
}

func (d *dahuaCamera) GetDeterrence(ctx context.Context, channel int) (DeterrenceInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	st, err := d.client.GetDeterrenceStatus(ctx, ch)
	if err != nil {
		return DeterrenceInfo{}, wrapDahuaSmartPSSErr("GetDeterrenceStatus", err)
	}
	return mapDahuaDeterrenceToInfo(st), nil
}

func (d *dahuaCamera) TriggerDeterrence(ctx context.Context, channel int, target string, enable bool) (DeterrenceInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return DeterrenceInfo{}, err
	}
	var dt dahua.DeterrenceTarget
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "white_light", "whitelight", "light", "spotlight":
		dt = dahua.DeterrenceWhiteLight
	case "speaker", "siren", "alarm":
		dt = dahua.DeterrenceSpeaker
	default:
		return DeterrenceInfo{}, fmt.Errorf("deterrence target %q must be white_light or speaker: %w", target, ErrInvalidParam)
	}
	st, err := d.client.TriggerDeterrence(ctx, ch, dt, enable)
	if err != nil {
		return DeterrenceInfo{}, wrapDahuaSmartPSSErr("TriggerDeterrence", err)
	}
	return mapDahuaDeterrenceToInfo(st), nil
}

// ============================================================================
// 17. Imou PTZ Extras (/api/ptz/imou-extras)
// ============================================================================

func mapDahuaImouExtrasToInfo(ex dahua.ImouPTZExtras) ImouPTZExtrasInfo {
	return ImouPTZExtrasInfo{
		SupportedSmartTrack: ex.SmartTrackSupported,
		SupportedLensMask:   ex.LensMaskSupported,
		SmartTrack:          ex.SmartTrack,
		LensMask:            ex.LensMask,
	}
}

func (d *dahuaCamera) GetImouPTZExtras(ctx context.Context, channel int) (ImouPTZExtrasInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	ex, err := d.client.GetImouPTZExtras(ctx, ch)
	if err != nil {
		return ImouPTZExtrasInfo{}, wrapDahuaSmartPSSErr("GetImouPTZExtras", err)
	}
	return mapDahuaImouExtrasToInfo(ex), nil
}

func (d *dahuaCamera) SetImouPTZExtras(ctx context.Context, channel int, req ImouPTZExtrasUpdate) (ImouPTZExtrasInfo, error) {
	ch, err := d.dahuaChannel(channel)
	if err != nil {
		return ImouPTZExtrasInfo{}, err
	}
	if req.SmartTrack == nil && req.LensMask == nil {
		return ImouPTZExtrasInfo{}, fmt.Errorf("at least one of smartTrack or lensMask is required: %w", ErrInvalidParam)
	}
	ex, err := d.client.SetImouPTZExtras(ctx, ch, req.SmartTrack, req.LensMask)
	if err != nil {
		return ImouPTZExtrasInfo{}, wrapDahuaSmartPSSErr("SetImouPTZExtras", err)
	}
	return mapDahuaImouExtrasToInfo(ex), nil
}

// ============================================================================
// 18. NVR Live Channels, LAN Discovery & Channel Management
// ============================================================================

func (d *dahuaCamera) GetNVRChannelsLive(ctx context.Context) (NVRChannelsLiveInfo, error) {
	states, err := d.client.GetNVRChannelsLive(ctx)
	if err != nil {
		return NVRChannelsLiveInfo{}, wrapDahuaSmartPSSErr("GetNVRChannelsLive", err)
	}
	out := NVRChannelsLiveInfo{
		Channels: make([]NVRChannelLiveInfo, 0, len(states)),
	}
	maxTotal := 0
	for _, st := range states {
		online := strings.EqualFold(st.ConnectionState, "Connected")
		if online {
			out.ActiveChannels++
		}
		if st.MaxTotal > maxTotal {
			maxTotal = st.MaxTotal
		}
		if st.CurLocal > out.CurLocal {
			out.CurLocal = st.CurLocal
		}
		if st.CurRemote > out.CurRemote {
			out.CurRemote = st.CurRemote
		}
		out.Channels = append(out.Channels, NVRChannelLiveInfo{
			Channel:    st.Channel,
			DeviceID:   st.DeviceID,
			Name:       st.Name,
			IP:         st.Address,
			Port:       st.Port,
			HTTPPort:   st.HttpPort,
			RTSPPort:   st.RtspPort,
			Protocol:   st.ProtocolType,
			Vendor:     st.Vendor,
			DeviceType: st.DeviceType,
			Username:   st.UserName,
			Enable:     st.Enable,
			PoE:        st.PoE,
			Status:     st.ConnectionState,
			Online:     online,
		})
	}
	if maxTotal > len(out.Channels) {
		out.TotalChannels = maxTotal
	} else {
		out.TotalChannels = len(out.Channels)
	}
	return out, nil
}

func (d *dahuaCamera) DiscoverNVRCameras(ctx context.Context, ipBegin, ipEnd string, timeoutSeconds int) ([]NVRDiscoveredCamera, error) {
	ipBegin = strings.TrimSpace(ipBegin)
	ipEnd = strings.TrimSpace(ipEnd)
	if (ipBegin != "" || ipEnd != "") && (!validDahuaIPv4(ipBegin) || !validDahuaIPv4(ipEnd)) {
		return nil, fmt.Errorf("invalid IPv4 scan range %q..%q: %w", ipBegin, ipEnd, ErrInvalidParam)
	}
	var devs []dahua.NVRDiscoveredDevice
	var err error
	if ipBegin == "" && ipEnd == "" {
		devs, err = d.client.ScanNVRNetwork(ctx)
	} else {
		scanSec := timeoutSeconds
		if scanSec <= 0 {
			scanSec = 5
		}
		devs, err = d.client.ScanNVRNetworkRange(ctx, ipBegin, ipEnd, scanSec)
	}
	if err != nil {
		return nil, wrapDahuaSmartPSSErr("ScanNVRNetwork", err)
	}
	out := make([]NVRDiscoveredCamera, 0, len(devs))
	for _, dev := range devs {
		out = append(out, NVRDiscoveredCamera{
			IP:          dev.Address,
			Port:        dev.Port,
			HTTPPort:    dev.HttpPort,
			RTSPPort:    dev.RtspPort,
			Vendor:      dev.Vendor,
			Model:       dev.DeviceType,
			MAC:         dev.MAC,
			Serial:      dev.SerialNo,
			Protocol:    dev.ProtocolType,
			Initialized: dev.Initialized,
		})
	}
	return out, nil
}

func (d *dahuaCamera) ManageNVRChannel(ctx context.Context, req NVRChannelManageRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if req.Channel < 0 {
		return fmt.Errorf("channel %d must be >= 0: %w", req.Channel, ErrInvalidParam)
	}
	switch action {
	case "add":
		if !validDahuaIPv4(req.IP) {
			return fmt.Errorf("valid IPv4 ip is required for add action (got %q): %w", req.IP, ErrInvalidParam)
		}
		en := true
		if req.Enable != nil {
			en = *req.Enable
		}
		spec := dahua.NVRCameraSpec{
			Channel:       req.Channel,
			Address:       strings.TrimSpace(req.IP),
			Port:          req.Port,
			HttpPort:      req.HTTPPort,
			RtspPort:      req.RTSPPort,
			ProtocolType:  req.Protocol,
			Vendor:        req.Vendor,
			Name:          req.Name,
			UserName:      req.Username,
			Password:      req.Password,
			RemoteChannel: req.RemoteChannel,
			Enable:        en,
		}
		if err := d.client.AddNVRCamera(ctx, spec); err != nil {
			return wrapDahuaSmartPSSErr("AddNVRCamera", err)
		}
		return nil

	case "update":
		if req.IP != "" && !validDahuaIPv4(req.IP) {
			return fmt.Errorf("invalid IPv4 ip %q: %w", req.IP, ErrInvalidParam)
		}
		en := true
		if req.Enable != nil {
			en = *req.Enable
		}
		spec := dahua.NVRCameraSpec{
			Channel:       req.Channel,
			Address:       strings.TrimSpace(req.IP),
			Port:          req.Port,
			HttpPort:      req.HTTPPort,
			RtspPort:      req.RTSPPort,
			ProtocolType:  req.Protocol,
			Vendor:        req.Vendor,
			Name:          req.Name,
			UserName:      req.Username,
			Password:      req.Password,
			RemoteChannel: req.RemoteChannel,
			Enable:        en,
		}
		if err := d.client.UpdateNVRCamera(ctx, req.Channel, spec); err != nil {
			return wrapDahuaSmartPSSErr("UpdateNVRCamera", err)
		}
		return nil

	case "delete":
		if err := d.client.DeleteNVRCamera(ctx, req.Channel); err != nil {
			return wrapDahuaSmartPSSErr("DeleteNVRCamera", err)
		}
		return nil

	default:
		return fmt.Errorf("action %q must be add, update, or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 19. Device Audit Logs (/api/device-logs)
// ============================================================================

func formatSanitizedLogDetail(entry dahua.DeviceLogEntry) string {
	if s := strings.TrimSpace(entry.DetailText); s != "" {
		return s
	}
	if len(entry.Detail) == 0 {
		return ""
	}
	keys := make([]string, 0, len(entry.Detail))
	for k := range entry.Detail {
		low := strings.ToLower(strings.TrimSpace(k))
		if strings.Contains(low, "pass") || strings.Contains(low, "pwd") ||
			strings.Contains(low, "secret") || strings.Contains(low, "token") {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%v", k, entry.Detail[k]))
	}
	return strings.Join(parts, ", ")
}

func (d *dahuaCamera) QueryDeviceLogs(ctx context.Context, start, end time.Time, limit int) ([]DeviceLogItem, error) {
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return nil, fmt.Errorf("end time cannot be before start time: %w", ErrInvalidParam)
	}
	entries, err := d.client.QueryDeviceLogs(ctx, start, end, limit)
	if err != nil {
		return nil, wrapDahuaSmartPSSErr("QueryDeviceLogs", err)
	}
	out := make([]DeviceLogItem, 0, len(entries))
	for _, e := range entries {
		out = append(out, DeviceLogItem{
			ID:     e.ID,
			Time:   e.Time,
			Type:   e.Type,
			User:   e.User,
			Detail: formatSanitizedLogDetail(e),
		})
	}
	return out, nil
}

// ============================================================================
// 20. Users, Groups & Active Sessions (/api/users-sessions*)
// ============================================================================

func (d *dahuaCamera) GetUsersAndSessions(ctx context.Context) (UsersSessionsInfo, error) {
	snap, err := d.client.GetUsersAndSessions(ctx)
	if err != nil {
		return UsersSessionsInfo{}, wrapDahuaSmartPSSErr("GetUsersAndSessions", err)
	}
	users := snap.Users
	if users == nil {
		users = []dahua.DeviceUserInfo{}
	}
	groups := snap.Groups
	if groups == nil {
		groups = []dahua.DeviceUserGroup{}
	}
	sessions := snap.ActiveSessions
	if sessions == nil {
		sessions = []dahua.ActiveUserSession{}
	}
	return UsersSessionsInfo{
		AuthorityLimited: snap.AuthorityLimited,
		DeniedMethods:    snap.DeniedMethods,
		Users:            users,
		Groups:           groups,
		Sessions:         sessions,
	}, nil
}

func (d *dahuaCamera) KickSession(ctx context.Context, sessionID int64) error {
	if sessionID <= 0 {
		return fmt.Errorf("sessionId %d must be > 0: %w", sessionID, ErrInvalidParam)
	}
	if err := d.client.KickActiveSession(ctx, sessionID); err != nil {
		return wrapDahuaSmartPSSErr("KickActiveSession", err)
	}
	return nil
}

func (d *dahuaCamera) ManageUser(ctx context.Context, req ManageUserRequest) error {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return fmt.Errorf("username is required: %w", ErrInvalidParam)
	}
	switch action {
	case "create":
		if req.Password == "" {
			return fmt.Errorf("password is required to create a user: %w", ErrInvalidParam)
		}
		if err := d.client.CreateUser(ctx, dahua.CreateUserRequest{
			Name:          name,
			Password:      req.Password,
			Group:         req.Group,
			Memo:          req.Memo,
			AuthorityList: req.AuthorityList,
			Sharable:      req.Sharable,
		}); err != nil {
			return wrapDahuaSmartPSSErr("CreateUser", err)
		}
		return nil
	case "delete":
		if err := d.client.DeleteUser(ctx, name); err != nil {
			return wrapDahuaSmartPSSErr("DeleteUser", err)
		}
		return nil
	default:
		return fmt.Errorf("action %q must be create or delete: %w", req.Action, ErrInvalidParam)
	}
}

// ============================================================================
// 21. Config Backup Export & Safe Selective Restore (/api/config/*)
// ============================================================================

func (d *dahuaCamera) ExportConfigBackup(ctx context.Context) (ConfigBackupInfo, error) {
	meta, err := d.client.ExportConfigBackup(ctx)
	if err != nil {
		return ConfigBackupInfo{}, wrapDahuaSmartPSSErr("ExportConfigBackup", err)
	}
	sections := meta.Sections
	if sections == nil {
		sections = []string{}
	}
	return ConfigBackupInfo{
		Format:     meta.Format,
		FileName:   meta.FileName,
		SizeBytes:  meta.SizeBytes,
		SHA256:     meta.SHA256,
		Sections:   sections,
		ExportedAt: meta.ExportedAt,
	}, nil
}

func (d *dahuaCamera) RestoreConfigSafe(ctx context.Context, preserveTables []string) ([]string, error) {
	tables := preserveTables
	if len(tables) == 0 {
		tables = append([]string(nil), dahua.DefaultRestorePreserveTables...)
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(tables))
	for _, t := range tables {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		clean = append(clean, t)
	}
	if len(clean) == 0 {
		return nil, fmt.Errorf("preserveTables must contain at least one table: %w", ErrInvalidParam)
	}
	if err := d.client.RestoreConfigExcept(ctx, clean); err != nil {
		return nil, wrapDahuaSmartPSSErr("RestoreConfigExcept", err)
	}
	return clean, nil
}
