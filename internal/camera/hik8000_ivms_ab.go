package camera

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

// Compile-time interface conformance checks for Phase A, B, and C iVMS-4200
// capabilities on *hikCamera.
var (
	_ RecordScheduleManager = (*hikCamera)(nil)
	_ HikAudioManager       = (*hikCamera)(nil)
	_ OSDConfigManager      = (*hikCamera)(nil)
	_ PrivacyMaskManager    = (*hikCamera)(nil)
	_ MotionManager         = (*hikCamera)(nil)
)

const (
	hikPrivacyCanvasW = 704
	hikPrivacyCanvasH = 576
)

var hikSupportedAudioCodecs = []string{"AAC", "G.711U", "G.711A"}

// hikIVMSChannel1 converts a 0-based API channel index to a 1-based hik8000
// channel (ch+1 when ch >= 0, honoring NVRChannel when ch == 0, defaulting to 1).
func (h *hikCamera) hikIVMSChannel1(ch int) int {
	if ch < 0 {
		return 1
	}
	c := h.resolveChannel1(ch)
	if c <= 0 {
		return 1
	}
	return c
}

// isHikSoftUnsupported reports whether an error from an optional sub-query
// (such as DiskQuotaCfg, WorkStateV30, LogoOverlayCfg, or optional audio
// sub-commands) should degrade gracefully rather than failing the whole GET.
func isHikSoftUnsupported(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	if errors.Is(err, hik8000.ErrUnsupported) ||
		errors.Is(err, hik8000.ErrNoDisk) ||
		errors.Is(err, hik8000.ErrChannelError) {
		return true
	}
	var se *hik8000.StatusError
	if errors.As(err, &se) {
		switch se.Status {
		case 7, 12, 13, 14, 23:
			return true
		}
	}
	return false
}

func wrapHikIVMSErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalidParam) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrAuthorityDenied) {
		return err
	}
	if errors.Is(err, hik8000.ErrUnsupported) || errors.Is(err, hik.ErrPrivacyMaskUnsupported) {
		return fmt.Errorf("hik %s: %w: %w", op, ErrUnsupported, err)
	}
	if errors.Is(err, hik8000.ErrNoPermission) || errors.Is(err, hik.ErrLowPrivilege) {
		return fmt.Errorf("hik %s: %w: %w", op, ErrAuthorityDenied, err)
	}
	return fmt.Errorf("hik %s: %w", op, err)
}

func clampCoord(v, maxVal int) uint16 {
	if v < 0 {
		return 0
	}
	if v > maxVal {
		return uint16(maxVal)
	}
	return uint16(v)
}

// --- Phase A: Recording Schedule, Storage Property, Disk Quota & WorkState ---

// GetRecordSchedule reads recording schedule, overwrite/recycle flag, optional
// disk quota ratio, and optional live channel/disk work state over Port 8000/8443.
func (h *hikCamera) GetRecordSchedule(ctx context.Context, channel int) (RecordScheduleInfo, error) {
	if h.sdk == nil {
		return RecordScheduleInfo{}, fmt.Errorf("hik: record schedule requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	ch := h.hikIVMSChannel1(channel)

	recCfg, err := h.sdk.GetRecordCfgV30(ctx, ch)
	if err != nil {
		return RecordScheduleInfo{}, wrapHikIVMSErr("GetRecordCfgV30", err)
	}

	mode := recCfg.RecordMode()
	if mode == "motion" {
		mode = "event"
	}

	days := make([]RecordDayInfo, 7)
	for d := 0; d < 7; d++ {
		segs := make([]RecordSegmentInfo, 0, 8)
		for s := 0; s < 8; s++ {
			seg := recCfg.Segments[d][s]
			if seg.StartHour == 0 && seg.StartMin == 0 && seg.StopHour == 0 && seg.StopMin == 0 {
				continue
			}
			segs = append(segs, RecordSegmentInfo{
				StartH:     int(seg.StartHour),
				StartM:     int(seg.StartMin),
				StopH:      int(seg.StopHour),
				StopM:      int(seg.StopMin),
				RecordType: int(seg.RecordType),
			})
		}
		days[d] = RecordDayInfo{
			Day:        d,
			AllDay:     recCfg.AllDay[d].AllDayRecord,
			RecordType: int(recCfg.AllDay[d].RecordType),
			Segments:   segs,
		}
	}

	info := RecordScheduleInfo{
		Enabled:       recCfg.RecordEnabled,
		Mode:          mode,
		AudioRec:      recCfg.AudioRec,
		RedundancyRec: recCfg.RedundancyRec,
		PreRecord:     int(recCfg.PreRecordTime),
		RecordDelay:   int(recCfg.RecordDelay),
		StreamType:    int(recCfg.StreamType),
		Days:          days,
	}

	if devCfg, err := h.sdk.GetDeviceCfgV40Full(ctx); err == nil {
		info.RecycleRecord = devCfg.RecycleRecord != 0
		info.DeviceName = devCfg.DeviceName
	} else if !isHikSoftUnsupported(ctx, err) {
		return RecordScheduleInfo{}, wrapHikIVMSErr("GetDeviceCfgV40Full", err)
	}

	if quotaCfg, err := h.sdk.GetDiskQuotaCfg(ctx, ch); err == nil {
		info.Quota = RecordQuotaInfo{
			Supported: true,
			PicRatio:  int(quotaCfg.PicQuotaRatio()),
			RecRatio:  int(quotaCfg.RecordQuotaRatio()),
		}
	} else if isHikSoftUnsupported(ctx, err) {
		info.Quota = RecordQuotaInfo{Supported: false}
	} else {
		return RecordScheduleInfo{}, wrapHikIVMSErr("GetDiskQuotaCfg", err)
	}

	if ws, err := h.sdk.GetWorkStateV30(ctx); err == nil {
		disk := ws.PrimaryDisk()
		wsInfo := RecordWorkStateInfo{
			DiskStatus:   int(disk.Status),
			DiskVolumeMB: int(disk.VolumeMB),
			DiskFreeMB:   int(disk.FreeSpaceMB),
		}
		if cs, ok := ws.ChannelState(ch); ok {
			wsInfo.Recording = cs.Recording()
			wsInfo.SignalOK = cs.SignalStatic == 0
			wsInfo.BitrateKbps = int(cs.BitRate / 1000)
			wsInfo.ClientLinks = int(cs.ClientLinks)
		}
		info.WorkState = wsInfo
	} else if !isHikSoftUnsupported(ctx, err) {
		return RecordScheduleInfo{}, wrapHikIVMSErr("GetWorkStateV30", err)
	}

	return info, nil
}

// SetRecordSchedule applies partial recording schedule, overwrite/recycle, and
// disk quota ratio updates via lossless RMW and returns the live read-back state.
func (h *hikCamera) SetRecordSchedule(ctx context.Context, channel int, req RecordScheduleUpdate) (RecordScheduleInfo, error) {
	if h.sdk == nil {
		return RecordScheduleInfo{}, fmt.Errorf("hik: record schedule requires Port 8000/8443 session: %w", ErrUnsupported)
	}

	// Validate inputs before mutating device state.
	var modeNorm string
	if req.Mode != nil && strings.TrimSpace(*req.Mode) != "" {
		modeNorm = strings.ToLower(strings.TrimSpace(*req.Mode))
		switch modeNorm {
		case "continuous", "event", "off":
		default:
			return RecordScheduleInfo{}, fmt.Errorf("invalid record mode %q (want continuous|event|off): %w", *req.Mode, ErrInvalidParam)
		}
	}
	if req.PreRecord != nil && (*req.PreRecord < 0 || *req.PreRecord > int(hik8000.PreRecordMax)) {
		return RecordScheduleInfo{}, fmt.Errorf("preRecord %d out of range [0..7]: %w", *req.PreRecord, ErrInvalidParam)
	}
	if req.RecordDelay != nil && (*req.RecordDelay < 0 || *req.RecordDelay > int(hik8000.RecordDelay10m)) {
		return RecordScheduleInfo{}, fmt.Errorf("recordDelay %d out of range [0..6]: %w", *req.RecordDelay, ErrInvalidParam)
	}
	if req.StreamType != nil && (*req.StreamType < 0 || *req.StreamType > int(hik8000.RecordStreamThird)) {
		return RecordScheduleInfo{}, fmt.Errorf("streamType %d out of range [0..3]: %w", *req.StreamType, ErrInvalidParam)
	}
	if req.PicRatio != nil && (*req.PicRatio < 0 || *req.PicRatio > 100) {
		return RecordScheduleInfo{}, fmt.Errorf("picRatio %d out of range [0..100]: %w", *req.PicRatio, ErrInvalidParam)
	}
	if req.RecRatio != nil && (*req.RecRatio < 0 || *req.RecRatio > 100) {
		return RecordScheduleInfo{}, fmt.Errorf("recRatio %d out of range [0..100]: %w", *req.RecRatio, ErrInvalidParam)
	}
	if req.PicRatio != nil && req.RecRatio != nil && (*req.PicRatio+*req.RecRatio > 100) {
		return RecordScheduleInfo{}, fmt.Errorf("picRatio(%d) + recRatio(%d) exceeds 100: %w", *req.PicRatio, *req.RecRatio, ErrInvalidParam)
	}
	for _, d := range req.Days {
		if d.Day < 0 || d.Day > 6 {
			return RecordScheduleInfo{}, fmt.Errorf("day %d out of range [0..6]: %w", d.Day, ErrInvalidParam)
		}
		if d.RecordType < 0 || d.RecordType > 255 {
			return RecordScheduleInfo{}, fmt.Errorf("day %d recordType %d out of range [0..255]: %w", d.Day, d.RecordType, ErrInvalidParam)
		}
		if len(d.Segments) > 8 {
			return RecordScheduleInfo{}, fmt.Errorf("day %d has %d segments (max 8): %w", d.Day, len(d.Segments), ErrInvalidParam)
		}
		for i, seg := range d.Segments {
			if seg.StartH < 0 || seg.StartH > 24 || seg.StopH < 0 || seg.StopH > 24 ||
				seg.StartM < 0 || seg.StartM > 59 || seg.StopM < 0 || seg.StopM > 59 ||
				(seg.StartH == 24 && seg.StartM != 0) || (seg.StopH == 24 && seg.StopM != 0) ||
				seg.RecordType < 0 || seg.RecordType > 255 {
				return RecordScheduleInfo{}, fmt.Errorf("day %d segment %d invalid time/type: %w", d.Day, i, ErrInvalidParam)
			}
		}
	}

	ch := h.hikIVMSChannel1(channel)

	needRecWrite := modeNorm != "" || req.Enabled != nil || req.AudioRec != nil ||
		req.RedundancyRec != nil || req.PreRecord != nil || req.RecordDelay != nil ||
		req.StreamType != nil || len(req.Days) > 0
	if needRecWrite {
		recCfg, err := h.sdk.GetRecordCfgV30(ctx, ch)
		if err != nil {
			return RecordScheduleInfo{}, wrapHikIVMSErr("GetRecordCfgV30", err)
		}
		switch modeNorm {
		case "continuous":
			recCfg.SetMode24x7Continuous()
		case "event":
			recCfg.SetModeEventOnly()
		case "off":
			recCfg.SetModeOff()
		}
		if req.Enabled != nil {
			recCfg.RecordEnabled = *req.Enabled
		}
		if len(req.Days) > 0 {
			for _, d := range req.Days {
				recCfg.AllDay[d.Day] = hik8000.RecordDayCfg{
					AllDayRecord: d.AllDay,
					RecordType:   uint8(d.RecordType),
				}
				recCfg.Segments[d.Day] = [8]hik8000.RecordSchedSegment{}
				for i, seg := range d.Segments {
					recCfg.Segments[d.Day][i] = hik8000.RecordSchedSegment{
						StartHour:  uint8(seg.StartH),
						StartMin:   uint8(seg.StartM),
						StopHour:   uint8(seg.StopH),
						StopMin:    uint8(seg.StopM),
						RecordType: uint8(seg.RecordType),
					}
				}
			}
		}
		if req.AudioRec != nil {
			recCfg.AudioRec = *req.AudioRec
		}
		if req.RedundancyRec != nil {
			recCfg.RedundancyRec = *req.RedundancyRec
		}
		if req.PreRecord != nil {
			recCfg.PreRecordTime = uint32(*req.PreRecord)
		}
		if req.RecordDelay != nil {
			recCfg.RecordDelay = uint32(*req.RecordDelay)
		}
		if req.StreamType != nil {
			recCfg.StreamType = uint8(*req.StreamType)
		}
		if err := h.sdk.SetRecordCfgV30(ctx, ch, recCfg); err != nil {
			return RecordScheduleInfo{}, wrapHikIVMSErr("SetRecordCfgV30", err)
		}
	}

	if req.RecycleRecord != nil {
		if err := h.sdk.SetDeviceCfgV40(ctx, hik8000.DeviceCfgV40Update{
			RecycleRecord: req.RecycleRecord,
		}); err != nil {
			return RecordScheduleInfo{}, wrapHikIVMSErr("SetDeviceCfgV40", err)
		}
	}

	if req.PicRatio != nil || req.RecRatio != nil {
		qCfg, err := h.sdk.GetDiskQuotaCfg(ctx, ch)
		if err != nil {
			return RecordScheduleInfo{}, wrapHikIVMSErr("GetDiskQuotaCfg", err)
		}
		var pic, rec int
		switch {
		case req.PicRatio != nil && req.RecRatio != nil:
			pic = *req.PicRatio
			rec = *req.RecRatio
		case req.PicRatio != nil:
			pic = *req.PicRatio
			rec = 100 - pic
		default:
			rec = *req.RecRatio
			pic = 100 - rec
		}
		if err := qCfg.SetQuotaRatio(uint8(pic), uint8(rec)); err != nil {
			return RecordScheduleInfo{}, fmt.Errorf("%w: %v", ErrInvalidParam, err)
		}
		if err := h.sdk.SetDiskQuotaCfg(ctx, ch, qCfg); err != nil {
			return RecordScheduleInfo{}, wrapHikIVMSErr("SetDiskQuotaCfg", err)
		}
	}

	return h.GetRecordSchedule(ctx, channel)
}

// SetStorageProperty updates one SD card / HDD bay's R/W attribute and optional
// recycle flag via lossless RMW on INTER_HDCFG and performs a read-back check.
func (h *hikCamera) SetStorageProperty(ctx context.Context, hdNo int, attr int, recycle *bool) error {
	if h.sdk == nil {
		return fmt.Errorf("hik: storage property requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	if hdNo < 0 {
		return fmt.Errorf("hdNo %d must be >= 0: %w", hdNo, ErrInvalidParam)
	}
	if attr < 0 || attr > int(hik8000.HDAttrNotRW) {
		return fmt.Errorf("attr %d out of range [0..%d]: %w", attr, hik8000.HDAttrNotRW, ErrInvalidParam)
	}
	attrByte := uint8(attr)
	if err := h.sdk.SetHDCfg(ctx, hik8000.HDCfgUpdate{
		HDNo:      uint32(hdNo),
		Attr:      &attrByte,
		Recycling: recycle,
	}); err != nil {
		return wrapHikIVMSErr("SetHDCfg", err)
	}
	if _, err := h.sdk.GetHDCfgFull(ctx); err != nil {
		return wrapHikIVMSErr("GetHDCfgFull read-back", err)
	}
	return nil
}

// --- Phase B: Hikvision / EZVIZ Audio & Alarm Sound ---

// GetHikAudio reads stream audio settings, microphone input config, speaker
// volume, two-way voice talk codec, and EZVIZ alarm sound mode, tolerating
// NET_DVR_NOSUPPORT on optional sub-commands.
func (h *hikCamera) GetHikAudio(ctx context.Context, channel int) (HikAudioConfig, error) {
	if h.sdk == nil {
		return HikAudioConfig{}, fmt.Errorf("hik: audio config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	ch := h.hikIVMSChannel1(channel)

	out := HikAudioConfig{
		Vendor:               "hikvision",
		SupportedAudioCodecs: append([]string(nil), hikSupportedAudioCodecs...),
	}
	anyOK := false
	var firstUnsupported error

	if sa, err := h.sdk.GetStreamAudioSettings(ctx, ch); err == nil {
		anyOK = true
		out.MainAudioEnabled = sa.Main.AudioEnabled
		out.MainAudioCodec = hik8000.AudioEncTypeToCodec(sa.Main.AudioEncType)
		out.SubAudioEnabled = sa.Sub.AudioEnabled
		out.SubAudioCodec = hik8000.AudioEncTypeToCodec(sa.Sub.AudioEncType)
	} else if isHikSoftUnsupported(ctx, err) {
		firstUnsupported = err
	} else {
		return HikAudioConfig{}, wrapHikIVMSErr("GetStreamAudioSettings", err)
	}

	if mic, err := h.sdk.GetAudioInputCfg(ctx, ch); err == nil {
		anyOK = true
		out.MicInputType = int(mic.InputType)
		out.MicVolume = int(mic.Volume)
		out.NoiseFilter = mic.NoiseFilter
	} else if isHikSoftUnsupported(ctx, err) {
		if firstUnsupported == nil {
			firstUnsupported = err
		}
	} else {
		return HikAudioConfig{}, wrapHikIVMSErr("GetAudioInputCfg", err)
	}

	if spk, err := h.sdk.GetAudioOutVolume(ctx, ch); err == nil {
		anyOK = true
		out.SpeakerVolume = int(spk.Volume)
	} else if isHikSoftUnsupported(ctx, err) {
		if firstUnsupported == nil {
			firstUnsupported = err
		}
	} else {
		return HikAudioConfig{}, wrapHikIVMSErr("GetAudioOutVolume", err)
	}

	if talk, err := h.sdk.GetAudioTalkCodec(ctx); err == nil {
		anyOK = true
		out.TalkCodec = hik8000.AudioEncTypeToCodec(talk.EncType)
	} else if isHikSoftUnsupported(ctx, err) {
		if firstUnsupported == nil {
			firstUnsupported = err
		}
	} else {
		return HikAudioConfig{}, wrapHikIVMSErr("GetAudioTalkCodec", err)
	}

	if alarm, err := h.sdk.GetAlarmSoundMode(ctx, ch); err == nil {
		anyOK = true
		out.AlarmSoundMode = int(alarm.SoundMode)
	} else if isHikSoftUnsupported(ctx, err) {
		if firstUnsupported == nil {
			firstUnsupported = err
		}
	} else {
		return HikAudioConfig{}, wrapHikIVMSErr("GetAlarmSoundMode", err)
	}

	if !anyOK && firstUnsupported != nil {
		return HikAudioConfig{}, wrapHikIVMSErr("GetHikAudio", firstUnsupported)
	}
	return out, nil
}

// SetHikAudio applies partial audio updates via lossless RMW across only the
// targeted sub-configs and returns the live read-back state.
func (h *hikCamera) SetHikAudio(ctx context.Context, channel int, req HikAudioUpdate) (HikAudioConfig, error) {
	if h.sdk == nil {
		return HikAudioConfig{}, fmt.Errorf("hik: audio config requires Port 8000/8443 session: %w", ErrUnsupported)
	}

	// Validate all fields upfront.
	var mainCodecPtr, subCodecPtr, talkCodecPtr *uint8
	if req.MainAudioCodec != nil && strings.TrimSpace(*req.MainAudioCodec) != "" {
		code, ok := hik8000.CodecToAudioEncType(*req.MainAudioCodec)
		if !ok {
			return HikAudioConfig{}, fmt.Errorf("unsupported mainAudioCodec %q: %w", *req.MainAudioCodec, ErrInvalidParam)
		}
		mainCodecPtr = &code
	}
	if req.SubAudioCodec != nil && strings.TrimSpace(*req.SubAudioCodec) != "" {
		code, ok := hik8000.CodecToAudioEncType(*req.SubAudioCodec)
		if !ok {
			return HikAudioConfig{}, fmt.Errorf("unsupported subAudioCodec %q: %w", *req.SubAudioCodec, ErrInvalidParam)
		}
		subCodecPtr = &code
	}
	if req.TalkCodec != nil && strings.TrimSpace(*req.TalkCodec) != "" {
		code, ok := hik8000.CodecToAudioEncType(*req.TalkCodec)
		if !ok {
			return HikAudioConfig{}, fmt.Errorf("unsupported talkCodec %q: %w", *req.TalkCodec, ErrInvalidParam)
		}
		talkCodecPtr = &code
	}
	if req.MicInputType != nil && (*req.MicInputType < 0 || *req.MicInputType > int(hik8000.AudioInputLineIn)) {
		return HikAudioConfig{}, fmt.Errorf("micInputType %d out of range [0..1]: %w", *req.MicInputType, ErrInvalidParam)
	}
	if req.MicVolume != nil && (*req.MicVolume < 0 || *req.MicVolume > 100) {
		return HikAudioConfig{}, fmt.Errorf("micVolume %d out of range [0..100]: %w", *req.MicVolume, ErrInvalidParam)
	}
	if req.SpeakerVolume != nil && (*req.SpeakerVolume < 0 || *req.SpeakerVolume > 100) {
		return HikAudioConfig{}, fmt.Errorf("speakerVolume %d out of range [0..100]: %w", *req.SpeakerVolume, ErrInvalidParam)
	}
	if req.AlarmSoundMode != nil && (*req.AlarmSoundMode < 0 || *req.AlarmSoundMode > int(hik8000.AlarmSoundModeMute)) {
		return HikAudioConfig{}, fmt.Errorf("alarmSoundMode %d out of range [0..2]: %w", *req.AlarmSoundMode, ErrInvalidParam)
	}

	ch := h.hikIVMSChannel1(channel)

	// 1. Stream audio (CompressCfgV30 lossless RMW).
	if req.MainAudioEnabled != nil || mainCodecPtr != nil || req.SubAudioEnabled != nil || subCodecPtr != nil {
		var upd hik8000.StreamAudioUpdate
		if req.MainAudioEnabled != nil || mainCodecPtr != nil {
			upd.Main = &hik8000.StreamAudioTrackUpdate{
				AudioEnabled: req.MainAudioEnabled,
				AudioEncType: mainCodecPtr,
			}
		}
		if req.SubAudioEnabled != nil || subCodecPtr != nil {
			upd.Sub = &hik8000.StreamAudioTrackUpdate{
				AudioEnabled: req.SubAudioEnabled,
				AudioEncType: subCodecPtr,
			}
		}
		if _, err := h.sdk.SetStreamAudioSettings(ctx, ch, upd); err != nil {
			return HikAudioConfig{}, wrapHikIVMSErr("SetStreamAudioSettings", err)
		}
	}

	// 2. Microphone input (0x113201 -> 0x113202 lossless RMW).
	if req.MicInputType != nil || req.MicVolume != nil || req.NoiseFilter != nil {
		mic, err := h.sdk.GetAudioInputCfg(ctx, ch)
		if err != nil {
			return HikAudioConfig{}, wrapHikIVMSErr("GetAudioInputCfg", err)
		}
		if req.MicInputType != nil {
			mic.InputType = uint8(*req.MicInputType)
		}
		if req.MicVolume != nil {
			mic.Volume = uint8(*req.MicVolume)
		}
		if req.NoiseFilter != nil {
			mic.NoiseFilter = *req.NoiseFilter
		}
		if err := h.sdk.SetAudioInputCfg(ctx, ch, mic); err != nil {
			return HikAudioConfig{}, wrapHikIVMSErr("SetAudioInputCfg", err)
		}
	}

	// 3. Speaker volume (0x113026 -> 0x113027 BE16 lossless RMW).
	if req.SpeakerVolume != nil {
		spk, err := h.sdk.GetAudioOutVolume(ctx, ch)
		if err != nil {
			return HikAudioConfig{}, wrapHikIVMSErr("GetAudioOutVolume", err)
		}
		spk.Volume = uint8(*req.SpeakerVolume)
		if err := h.sdk.SetAudioOutVolume(ctx, ch, spk); err != nil {
			return HikAudioConfig{}, wrapHikIVMSErr("SetAudioOutVolume", err)
		}
	}

	// 4. Two-way talk codec (0x110042 -> 0x110043 lossless RMW).
	if talkCodecPtr != nil {
		talk, err := h.sdk.GetAudioTalkCodec(ctx)
		if err != nil {
			return HikAudioConfig{}, wrapHikIVMSErr("GetAudioTalkCodec", err)
		}
		talk.EncType = *talkCodecPtr
		if err := h.sdk.SetAudioTalkCodec(ctx, talk); err != nil {
			return HikAudioConfig{}, wrapHikIVMSErr("SetAudioTalkCodec", err)
		}
	}

	// 5. EZVIZ alarm sound mode (0x120007 -> 0x120006 BE16 lossless RMW).
	if req.AlarmSoundMode != nil {
		alarm, err := h.sdk.GetAlarmSoundMode(ctx, ch)
		if err != nil {
			return HikAudioConfig{}, wrapHikIVMSErr("GetAlarmSoundMode", err)
		}
		alarm.SoundMode = uint32(*req.AlarmSoundMode)
		if err := h.sdk.SetAlarmSoundMode(ctx, ch, alarm); err != nil {
			return HikAudioConfig{}, wrapHikIVMSErr("SetAlarmSoundMode", err)
		}
	}

	return h.GetHikAudio(ctx, channel)
}

// --- Phase C: Full OSD, EZVIZ Logo Watermark, Privacy Mask & Motion Detection ---

// GetOSDConfig reads full channel-name, date/time OSD formatting/position, and
// optional EZVIZ watermark logo overlay settings.
func (h *hikCamera) GetOSDConfig(ctx context.Context, channel int) (OSDConfigInfo, error) {
	if h.sdk == nil {
		return OSDConfigInfo{}, fmt.Errorf("hik: OSD config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	ch := h.hikIVMSChannel1(channel)

	pic, err := h.sdk.GetPicCfgFull(ctx, ch)
	if err != nil {
		return OSDConfigInfo{}, wrapHikIVMSErr("GetPicCfgFull", err)
	}

	info := OSDConfigInfo{
		ChannelName:  pic.ChanName,
		ShowName:     pic.ShowChanName,
		NameX:        int(pic.NameTopLeftX),
		NameY:        int(pic.NameTopLeftY),
		ShowDateTime: pic.ShowOSD,
		OSDX:         int(pic.OSDTopLeftX),
		OSDY:         int(pic.OSDTopLeftY),
		OSDType:      int(pic.OSDType),
		ShowWeek:     pic.DispWeek,
		Hour12:       pic.HourOSDType != 0,
		OSDAttrib:    int(pic.OSDAttrib),
	}

	if logo, err := h.sdk.GetLogoOverlayCfg(ctx, ch); err == nil {
		info.LogoOverlay = LogoOverlayInfo{
			Supported: true,
			Enabled:   logo.Enable,
			X:         int(logo.X),
			Y:         int(logo.Y),
			Width:     int(logo.Width),
			Height:    int(logo.Height),
		}
	} else if isHikSoftUnsupported(ctx, err) {
		info.LogoOverlay = LogoOverlayInfo{Supported: false}
	} else {
		return OSDConfigInfo{}, wrapHikIVMSErr("GetLogoOverlayCfg", err)
	}

	return info, nil
}

// SetOSDConfig applies partial OSD and optional logo watermark updates via
// lossless RMW and returns the live read-back state.
func (h *hikCamera) SetOSDConfig(ctx context.Context, channel int, req OSDConfigUpdate) (OSDConfigInfo, error) {
	if h.sdk == nil {
		return OSDConfigInfo{}, fmt.Errorf("hik: OSD config requires Port 8000/8443 session: %w", ErrUnsupported)
	}

	if req.NameX != nil && *req.NameX < 0 {
		return OSDConfigInfo{}, fmt.Errorf("nameX %d must be >= 0: %w", *req.NameX, ErrInvalidParam)
	}
	if req.NameY != nil && *req.NameY < 0 {
		return OSDConfigInfo{}, fmt.Errorf("nameY %d must be >= 0: %w", *req.NameY, ErrInvalidParam)
	}
	if req.OSDX != nil && *req.OSDX < 0 {
		return OSDConfigInfo{}, fmt.Errorf("osdX %d must be >= 0: %w", *req.OSDX, ErrInvalidParam)
	}
	if req.OSDY != nil && *req.OSDY < 0 {
		return OSDConfigInfo{}, fmt.Errorf("osdY %d must be >= 0: %w", *req.OSDY, ErrInvalidParam)
	}
	if req.OSDType != nil && (*req.OSDType < 0 || *req.OSDType > 7) {
		return OSDConfigInfo{}, fmt.Errorf("osdType %d out of range [0..7]: %w", *req.OSDType, ErrInvalidParam)
	}
	if req.OSDAttrib != nil && (*req.OSDAttrib < 1 || *req.OSDAttrib > 4) {
		return OSDConfigInfo{}, fmt.Errorf("osdAttrib %d out of range [1..4]: %w", *req.OSDAttrib, ErrInvalidParam)
	}

	ch := h.hikIVMSChannel1(channel)

	needPicWrite := req.ChannelName != nil || req.ShowName != nil ||
		req.NameX != nil || req.NameY != nil || req.ShowDateTime != nil ||
		req.OSDX != nil || req.OSDY != nil || req.OSDType != nil ||
		req.ShowWeek != nil || req.Hour12 != nil || req.OSDAttrib != nil
	if needPicWrite {
		pic, err := h.sdk.GetPicCfgFull(ctx, ch)
		if err != nil {
			return OSDConfigInfo{}, wrapHikIVMSErr("GetPicCfgFull", err)
		}
		if req.ChannelName != nil {
			pic.ChanName = *req.ChannelName
		}
		if req.ShowName != nil {
			pic.ShowChanName = *req.ShowName
		}
		if req.NameX != nil {
			pic.NameTopLeftX = clampCoord(*req.NameX, hikPrivacyCanvasW)
		}
		if req.NameY != nil {
			pic.NameTopLeftY = clampCoord(*req.NameY, hikPrivacyCanvasH)
		}
		if req.ShowDateTime != nil {
			pic.ShowOSD = *req.ShowDateTime
		}
		if req.OSDX != nil {
			pic.OSDTopLeftX = clampCoord(*req.OSDX, hikPrivacyCanvasW)
		}
		if req.OSDY != nil {
			pic.OSDTopLeftY = clampCoord(*req.OSDY, hikPrivacyCanvasH)
		}
		if req.OSDType != nil {
			pic.OSDType = uint8(*req.OSDType)
		}
		if req.ShowWeek != nil {
			pic.DispWeek = *req.ShowWeek
		}
		if req.Hour12 != nil {
			if *req.Hour12 {
				pic.HourOSDType = 1
			} else {
				pic.HourOSDType = 0
			}
		}
		if req.OSDAttrib != nil {
			pic.OSDAttrib = uint8(*req.OSDAttrib)
		}
		if err := h.sdk.SetPicCfgFull(ctx, ch, pic); err != nil {
			return OSDConfigInfo{}, wrapHikIVMSErr("SetPicCfgFull", err)
		}
	}

	if req.LogoOverlayEnabled != nil {
		logo, err := h.sdk.GetLogoOverlayCfg(ctx, ch)
		if err != nil {
			return OSDConfigInfo{}, wrapHikIVMSErr("GetLogoOverlayCfg", err)
		}
		logo.Enable = *req.LogoOverlayEnabled
		if err := h.sdk.SetLogoOverlayCfg(ctx, ch, logo); err != nil {
			return OSDConfigInfo{}, wrapHikIVMSErr("SetLogoOverlayCfg", err)
		}
	}

	return h.GetOSDConfig(ctx, channel)
}

func scaleHikCoord(val, srcMax, dstMax int) int {
	if val <= 0 || srcMax <= 0 || dstMax <= 0 {
		return 0
	}
	if srcMax == dstMax {
		return clampIntRange(val, 0, dstMax)
	}
	scaled := int(math.Round(float64(val) * float64(dstMax) / float64(srcMax)))
	return clampIntRange(scaled, 0, dstMax)
}

func mapISAPIPrivacyMaskToConfig(pm hik.PrivacyMask) PrivacyMaskConfig {
	srcW := pm.CanvasW
	if srcW <= 0 {
		srcW = hikPrivacyCanvasW
	}
	srcH := pm.CanvasH
	if srcH <= 0 {
		srcH = hikPrivacyCanvasH
	}
	maxZones := pm.MaxZones
	if maxZones <= 0 {
		maxZones = hik8000.PrivacyMaskMaxZones
	}

	zones := make([]PrivacyMaskZone, 0, len(pm.Zones))
	for _, z := range pm.Zones {
		x1 := scaleHikCoord(z.X, srcW, hikPrivacyCanvasW)
		x2 := scaleHikCoord(z.X+z.W, srcW, hikPrivacyCanvasW)
		y1 := scaleHikCoord(z.Y, srcH, hikPrivacyCanvasH)
		y2 := scaleHikCoord(z.Y+z.H, srcH, hikPrivacyCanvasH)
		if z.W > 0 && x1 >= hikPrivacyCanvasW {
			x1 = hikPrivacyCanvasW - 1
		}
		if z.H > 0 && y1 >= hikPrivacyCanvasH {
			y1 = hikPrivacyCanvasH - 1
		}
		w := x2 - x1
		ht := y2 - y1
		if w <= 0 && z.W > 0 {
			w = 1
		}
		if ht <= 0 && z.H > 0 {
			ht = 1
		}
		if x1+w > hikPrivacyCanvasW {
			w = hikPrivacyCanvasW - x1
		}
		if y1+ht > hikPrivacyCanvasH {
			ht = hikPrivacyCanvasH - y1
		}
		if w > 0 && ht > 0 {
			zones = append(zones, PrivacyMaskZone{X: x1, Y: y1, W: w, H: ht})
		}
	}
	return PrivacyMaskConfig{
		Enabled:  pm.Enabled,
		MaxZones: maxZones,
		CanvasW:  hikPrivacyCanvasW,
		CanvasH:  hikPrivacyCanvasH,
		Zones:    zones,
	}
}

func (h *hikCamera) getPrivacyMaskBinary(ctx context.Context, ch int) (PrivacyMaskConfig, error) {
	pic, err := h.sdk.GetPicCfgFull(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapHikIVMSErr("GetPicCfgFull", err)
	}

	zones := make([]PrivacyMaskZone, 0, hik8000.PrivacyMaskMaxZones)
	for i := 0; i < hik8000.PrivacyMaskMaxZones; i++ {
		z := pic.PrivacyMasks[i]
		if z.Width == 0 || z.Height == 0 {
			continue
		}
		zones = append(zones, PrivacyMaskZone{
			X: int(z.X),
			Y: int(z.Y),
			W: int(z.Width),
			H: int(z.Height),
		})
	}
	return PrivacyMaskConfig{
		Enabled:  pic.EnableHide,
		MaxZones: hik8000.PrivacyMaskMaxZones,
		CanvasW:  hikPrivacyCanvasW,
		CanvasH:  hikPrivacyCanvasH,
		Zones:    zones,
	}, nil
}

func (h *hikCamera) setPrivacyMaskBinary(ctx context.Context, ch int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	if req.Zones != nil {
		if len(*req.Zones) > hik8000.PrivacyMaskMaxZones {
			return PrivacyMaskConfig{}, fmt.Errorf("too many privacy mask zones (%d > max %d): %w", len(*req.Zones), hik8000.PrivacyMaskMaxZones, ErrInvalidParam)
		}
		for i, z := range *req.Zones {
			if z.X < 0 || z.Y < 0 || z.W < 0 || z.H < 0 {
				return PrivacyMaskConfig{}, fmt.Errorf("privacy mask zone %d has negative coordinate/size: %w", i, ErrInvalidParam)
			}
		}
	}

	if req.Enabled != nil || req.Zones != nil {
		pic, err := h.sdk.GetPicCfgFull(ctx, ch)
		if err != nil {
			return PrivacyMaskConfig{}, wrapHikIVMSErr("GetPicCfgFull", err)
		}
		if req.Enabled != nil {
			pic.EnableHide = *req.Enabled
		}
		if req.Zones != nil {
			pic.PrivacyMasks = [hik8000.PrivacyMaskMaxZones]hik8000.PrivacyMaskZone{}
			slot := 0
			for _, z := range *req.Zones {
				x := clampCoord(z.X, hikPrivacyCanvasW)
				y := clampCoord(z.Y, hikPrivacyCanvasH)
				w := clampCoord(z.W, hikPrivacyCanvasW-int(x))
				ht := clampCoord(z.H, hikPrivacyCanvasH-int(y))
				if w == 0 || ht == 0 {
					continue
				}
				pic.PrivacyMasks[slot] = hik8000.PrivacyMaskZone{
					X:      x,
					Y:      y,
					Width:  w,
					Height: ht,
				}
				slot++
			}
		}
		if err := h.sdk.SetPicCfgFull(ctx, ch, pic); err != nil {
			return PrivacyMaskConfig{}, wrapHikIVMSErr("SetPicCfgFull", err)
		}
	}

	return h.getPrivacyMaskBinary(ctx, ch)
}

func (h *hikCamera) getPrivacyMaskISAPI(ctx context.Context, ch int) (PrivacyMaskConfig, error) {
	pm, err := h.client.GetPrivacyMask(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapHikIVMSErr("ISAPI.GetPrivacyMask", err)
	}
	return mapISAPIPrivacyMaskToConfig(pm), nil
}

func (h *hikCamera) setPrivacyMaskISAPI(ctx context.Context, ch int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	if req.Zones != nil {
		for i, z := range *req.Zones {
			if z.X < 0 || z.Y < 0 || z.W < 0 || z.H < 0 {
				return PrivacyMaskConfig{}, fmt.Errorf("privacy mask zone %d has negative coordinate/size: %w", i, ErrInvalidParam)
			}
		}
	}

	var scaledPtr *[]hik.PrivacyMaskZone
	if req.Zones != nil {
		cur, err := h.client.GetPrivacyMask(ctx, ch)
		if err != nil {
			return PrivacyMaskConfig{}, wrapHikIVMSErr("ISAPI.GetPrivacyMask", err)
		}
		maxZones := cur.MaxZones
		if maxZones <= 0 {
			maxZones = hik8000.PrivacyMaskMaxZones
		}
		if len(*req.Zones) > maxZones {
			return PrivacyMaskConfig{}, fmt.Errorf("too many privacy mask zones (%d > max %d): %w", len(*req.Zones), maxZones, ErrInvalidParam)
		}
		dstW := cur.CanvasW
		if dstW <= 0 {
			dstW = hikPrivacyCanvasW
		}
		dstH := cur.CanvasH
		if dstH <= 0 {
			dstH = hikPrivacyCanvasH
		}

		scaled := make([]hik.PrivacyMaskZone, 0, len(*req.Zones))
		for _, z := range *req.Zones {
			cx := int(clampCoord(z.X, hikPrivacyCanvasW))
			cy := int(clampCoord(z.Y, hikPrivacyCanvasH))
			cw := int(clampCoord(z.W, hikPrivacyCanvasW-cx))
			ch2 := int(clampCoord(z.H, hikPrivacyCanvasH-cy))
			if cw <= 0 || ch2 <= 0 {
				continue
			}
			x1 := scaleHikCoord(cx, hikPrivacyCanvasW, dstW)
			x2 := scaleHikCoord(cx+cw, hikPrivacyCanvasW, dstW)
			y1 := scaleHikCoord(cy, hikPrivacyCanvasH, dstH)
			y2 := scaleHikCoord(cy+ch2, hikPrivacyCanvasH, dstH)
			if x1 >= dstW {
				x1 = dstW - 1
			}
			if y1 >= dstH {
				y1 = dstH - 1
			}
			if x2 <= x1 {
				x2 = clampIntRange(x1+1, 1, dstW)
			}
			if y2 <= y1 {
				y2 = clampIntRange(y1+1, 1, dstH)
			}
			scaled = append(scaled, hik.PrivacyMaskZone{
				X: x1,
				Y: y1,
				W: x2 - x1,
				H: y2 - y1,
			})
		}
		scaledPtr = &scaled
	}

	updated, err := h.client.SetPrivacyMask(ctx, ch, req.Enabled, scaledPtr)
	if err != nil {
		return PrivacyMaskConfig{}, wrapHikIVMSErr("ISAPI.SetPrivacyMask", err)
	}
	return mapISAPIPrivacyMaskToConfig(updated), nil
}

// GetPrivacyMask reads privacy shelter masks in canonical top-left 704x576
// coordinate space, supporting both ISAPI (HTTP :80 or Port 8000 STDXMLConfig,
// flipping bottom-left wire Y automatically) and Port 8000 binary
// INTER_PICCFG_V30 / NET_DVR_SHELTER (EZVIZ & legacy firmware).
func (h *hikCamera) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	ch := h.hikIVMSChannel1(channel)
	if h.client != nil && (h.sdk == nil || !h.useBinary(ctx)) {
		cfg, err := h.getPrivacyMaskISAPI(ctx, ch)
		if err == nil {
			return cfg, nil
		}
		// If STDXMLConfig is available on Port 8000 but /privacyMask is not
		// exposed on this firmware, fall back to binary INTER_PICCFG_V30.
		if h.sdk != nil && errors.Is(err, ErrUnsupported) && (ctx == nil || ctx.Err() == nil) {
			return h.getPrivacyMaskBinary(ctx, ch)
		}
		return PrivacyMaskConfig{}, err
	}
	if h.sdk != nil {
		return h.getPrivacyMaskBinary(ctx, ch)
	}
	return PrivacyMaskConfig{}, fmt.Errorf("hik: privacy mask requires ISAPI or Port 8000/8443 session: %w", ErrUnsupported)
}

// SetPrivacyMask updates privacy mask enablement and/or mask zones via ISAPI
// (GET-modify-DELETE regions-PUT-GET with bottom-left Y conversion) or lossless
// RMW on binary INTER_PICCFG_V30, returning live read-back state in top-left
// 704x576 space.
func (h *hikCamera) SetPrivacyMask(ctx context.Context, channel int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	ch := h.hikIVMSChannel1(channel)
	if h.client != nil && (h.sdk == nil || !h.useBinary(ctx)) {
		cfg, err := h.setPrivacyMaskISAPI(ctx, ch, req)
		if err == nil {
			return cfg, nil
		}
		if h.sdk != nil && errors.Is(err, ErrUnsupported) && (ctx == nil || ctx.Err() == nil) {
			return h.setPrivacyMaskBinary(ctx, ch, req)
		}
		return PrivacyMaskConfig{}, err
	}
	if h.sdk != nil {
		return h.setPrivacyMaskBinary(ctx, ch, req)
	}
	return PrivacyMaskConfig{}, fmt.Errorf("hik: privacy mask requires ISAPI or Port 8000/8443 session: %w", ErrUnsupported)
}

func isFullMotionGrid(grid [hik8000.MotionGridEZVIZRows][hik8000.MotionGridEZVIZCols]bool) bool {
	for r := 0; r < hik8000.MotionGridEZVIZRows; r++ {
		for c := 0; c < hik8000.MotionGridEZVIZCols; c++ {
			if !grid[r][c] {
				return false
			}
		}
	}
	return true
}

func isMotionSchedule24x7(sched [7][8]hik8000.MotionSchedTime) bool {
	for d := 0; d < 7; d++ {
		s0 := sched[d][0]
		if s0.StartHour != 0 || s0.StartMin != 0 || s0.StopHour != 24 || s0.StopMin != 0 {
			return false
		}
	}
	return true
}

func setHandleBit(mask uint32, bit uint32, on bool) uint32 {
	if on {
		return mask | bit
	}
	return mask &^ bit
}

// GetMotionConfig reads 22x18 motion detection grid, sensitivity, 24/7 guard
// schedule, and recording/notification linkages from INTER_PICCFG_V30.
func (h *hikCamera) GetMotionConfig(ctx context.Context, channel int) (MotionConfigInfo, error) {
	if h.sdk == nil {
		return MotionConfigInfo{}, fmt.Errorf("hik: motion config requires Port 8000/8443 session: %w", ErrUnsupported)
	}
	ch := h.hikIVMSChannel1(channel)

	pic, err := h.sdk.GetPicCfgFull(ctx, ch)
	if err != nil {
		return MotionConfigInfo{}, wrapHikIVMSErr("GetPicCfgFull", err)
	}

	rawGrid := pic.GetMotionGrid()
	grid := make([][]bool, hik8000.MotionGridEZVIZRows)
	for r := 0; r < hik8000.MotionGridEZVIZRows; r++ {
		row := make([]bool, hik8000.MotionGridEZVIZCols)
		copy(row, rawGrid[r][:])
		grid[r] = row
	}

	sens := int(pic.Motion.Sensitivity)
	if pic.Motion.Sensitivity == hik8000.MotionSensitivityOff {
		sens = 0
	} else if sens > 5 {
		sens = 5
	}

	ht := pic.Motion.HandleType
	return MotionConfigInfo{
		Enabled:        pic.Motion.Enable,
		Sensitivity:    sens,
		FullScreen:     isFullMotionGrid(rawGrid),
		Grid:           grid,
		CellCount:      pic.Motion.MotionCellCount(),
		RecordTrigger:  pic.Motion.HasRelRecordChan(ch),
		NotifyCenter:   (ht & hik8000.MotionHandleNotifyCenter) != 0,
		AudibleWarning: (ht & hik8000.MotionHandleAudioWarning) != 0,
		MonitorWarning: (ht & hik8000.MotionHandleMonitorWarning) != 0,
		EmailWarning:   (ht & hik8000.MotionHandleEmailJPEG) != 0,
		Schedule24x7:   isMotionSchedule24x7(pic.Motion.Schedule),
	}, nil
}

// SetMotionConfig updates motion detection settings via lossless RMW on
// INTER_PICCFG_V30 (preserving OSD, Privacy Masks, and untouched HandleType
// bits such as MotionHandleEMap) and returns the live read-back state.
func (h *hikCamera) SetMotionConfig(ctx context.Context, channel int, req MotionConfigUpdate) (MotionConfigInfo, error) {
	if h.sdk == nil {
		return MotionConfigInfo{}, fmt.Errorf("hik: motion config requires Port 8000/8443 session: %w", ErrUnsupported)
	}

	if req.Sensitivity != nil && (*req.Sensitivity < 0 || *req.Sensitivity > 5) {
		return MotionConfigInfo{}, fmt.Errorf("sensitivity %d out of range [0..5]: %w", *req.Sensitivity, ErrInvalidParam)
	}
	if req.Grid != nil {
		if len(req.Grid) != hik8000.MotionGridEZVIZRows {
			return MotionConfigInfo{}, fmt.Errorf("motion grid must have %d rows (got %d): %w", hik8000.MotionGridEZVIZRows, len(req.Grid), ErrInvalidParam)
		}
		for r, row := range req.Grid {
			if len(row) != hik8000.MotionGridEZVIZCols {
				return MotionConfigInfo{}, fmt.Errorf("motion grid row %d must have %d cols (got %d): %w", r, hik8000.MotionGridEZVIZCols, len(row), ErrInvalidParam)
			}
		}
	}

	ch := h.hikIVMSChannel1(channel)
	needWrite := req.Enabled != nil || req.Sensitivity != nil ||
		req.FullScreen != nil || req.Grid != nil ||
		req.RecordTrigger != nil || req.NotifyCenter != nil ||
		req.AudibleWarning != nil || req.MonitorWarning != nil ||
		req.EmailWarning != nil || req.Schedule24x7 != nil
	if needWrite {
		pic, err := h.sdk.GetPicCfgFull(ctx, ch)
		if err != nil {
			return MotionConfigInfo{}, wrapHikIVMSErr("GetPicCfgFull", err)
		}
		if req.Enabled != nil {
			pic.Motion.Enable = *req.Enabled
			if *req.Enabled && req.Sensitivity == nil && pic.Motion.Sensitivity == hik8000.MotionSensitivityOff {
				pic.Motion.Sensitivity = 3
			}
		}
		if req.Sensitivity != nil {
			pic.Motion.Sensitivity = uint8(*req.Sensitivity)
		}
		switch {
		case req.FullScreen != nil && *req.FullScreen:
			pic.SetMotionFullScreen(true)
		case req.Grid != nil:
			var g [hik8000.MotionGridEZVIZRows][hik8000.MotionGridEZVIZCols]bool
			for r := 0; r < hik8000.MotionGridEZVIZRows; r++ {
				copy(g[r][:], req.Grid[r])
			}
			pic.SetMotionGrid(g)
		case req.FullScreen != nil && !*req.FullScreen:
			pic.SetMotionFullScreen(false)
		}
		if req.RecordTrigger != nil {
			pic.Motion.SetRelRecordChan(ch, *req.RecordTrigger)
		}
		ht := pic.Motion.HandleType
		if req.MonitorWarning != nil {
			ht = setHandleBit(ht, hik8000.MotionHandleMonitorWarning, *req.MonitorWarning)
		}
		if req.AudibleWarning != nil {
			ht = setHandleBit(ht, hik8000.MotionHandleAudioWarning, *req.AudibleWarning)
		}
		if req.NotifyCenter != nil {
			ht = setHandleBit(ht, hik8000.MotionHandleNotifyCenter, *req.NotifyCenter)
		}
		if req.EmailWarning != nil {
			ht = setHandleBit(ht, hik8000.MotionHandleEmailJPEG, *req.EmailWarning)
		}
		pic.Motion.HandleType = ht
		if req.Schedule24x7 != nil {
			if *req.Schedule24x7 {
				pic.Motion.SetSchedule24x7()
			} else {
				pic.Motion.Schedule = [7][8]hik8000.MotionSchedTime{}
			}
		}
		if err := h.sdk.SetPicCfgFull(ctx, ch, pic); err != nil {
			return MotionConfigInfo{}, wrapHikIVMSErr("SetPicCfgFull", err)
		}
	}

	return h.GetMotionConfig(ctx, channel)
}
