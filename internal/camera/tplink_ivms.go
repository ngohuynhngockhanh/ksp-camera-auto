package camera

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
)

// Compile-time interface conformance checks for all 13 shared iVMS/SmartPSS
// interfaces from camera_ivms_types.go on *tplinkCamera.
var (
	_ RecordScheduleManager  = (*tplinkCamera)(nil)
	_ StorageWorkModeManager = (*tplinkCamera)(nil)
	_ HikAudioManager        = (*tplinkCamera)(nil)
	_ OSDConfigManager       = (*tplinkCamera)(nil)
	_ PrivacyMaskManager     = (*tplinkCamera)(nil)
	_ MotionManager          = (*tplinkCamera)(nil)
	_ ExceptionManager       = (*tplinkCamera)(nil)
	_ EzvizCloudManager      = (*tplinkCamera)(nil)
	_ NetworkAdvancedManager = (*tplinkCamera)(nil)
	_ WiFiDisabler           = (*tplinkCamera)(nil)
	_ SecurityManager        = (*tplinkCamera)(nil)
	_ ZoneDSTManager         = (*tplinkCamera)(nil)
	_ CapabilitiesManager    = (*tplinkCamera)(nil)
)

const (
	tplinkCanonCanvasW    = 704
	tplinkCanonCanvasH    = 576
	tplinkNormSpace       = 10000
	tplinkCanonMotionRows = 18
	tplinkCanonMotionCols = 22
	tplinkMaxPrivacyZones = 4
)

var tplinkDefaultAudioCodecs = []string{"G.711A", "G.711U", "AAC"}

// ============================================================================
// 1. RecordScheduleManager & 2. StorageWorkModeManager
// ============================================================================

func isTPLinkFullDaySlot(slot tplink.RecordPlanSlot) bool {
	return slot.StartH == 0 && slot.StartM == 0 && (slot.StopH == 24 || (slot.StopH == 23 && slot.StopM == 59))
}

func (t *tplinkCamera) GetRecordSchedule(ctx context.Context, channel int) (RecordScheduleInfo, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}
	plan, err := t.client.GetRecordPlan(ctx, ch)
	if err != nil {
		return RecordScheduleInfo{}, wrapTPLinkErr("GetRecordPlan", err)
	}

	days := make([]RecordDayInfo, 7)
	allCont, allEvent, anyActive := true, true, false
	for d := 0; d < 7; d++ {
		di := RecordDayInfo{Day: d, Segments: []RecordSegmentInfo{}}
		hasC, hasE := false, false
		for _, slot := range plan.Days[d] {
			anyActive = true
			di.Segments = append(di.Segments, RecordSegmentInfo{
				StartH:     slot.StartH,
				StartM:     slot.StartM,
				StopH:      slot.StopH,
				StopM:      slot.StopM,
				RecordType: slot.RecordType,
			})
			if isTPLinkFullDaySlot(slot) {
				di.AllDay = true
				di.RecordType = slot.RecordType
				if slot.RecordType == 0 {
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
		days[d] = di
	}

	mode := "custom"
	switch {
	case !plan.Enabled || !anyActive:
		mode = "off"
	case allCont:
		mode = "continuous"
	case allEvent:
		mode = "event"
	}

	var ws RecordWorkStateInfo
	ws.SignalOK = true
	ws.Recording = plan.Enabled && anyActive
	if devs, serr := t.client.GetStorageInfo(ctx); serr == nil && len(devs) > 0 {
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

	devName := t.device.Name
	if devName == "" {
		devName = t.device.Host
	}

	return RecordScheduleInfo{
		Enabled:       plan.Enabled,
		Mode:          mode,
		AudioRec:      plan.AudioRecord,
		RecycleRecord: plan.LoopOverwrite,
		DeviceName:    devName,
		Quota:         RecordQuotaInfo{Supported: false},
		WorkState:     ws,
		Days:          days,
	}, nil
}

func (t *tplinkCamera) SetRecordSchedule(ctx context.Context, channel int, req RecordScheduleUpdate) (RecordScheduleInfo, error) {
	ch, err := t.tplinkChannel(channel)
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

	plan, err := t.client.GetRecordPlan(ctx, ch)
	if err != nil {
		return RecordScheduleInfo{}, wrapTPLinkErr("GetRecordPlan", err)
	}
	if req.AudioRec != nil {
		plan.AudioRecord = *req.AudioRec
	}
	if req.Mode != nil {
		switch strings.ToLower(strings.TrimSpace(*req.Mode)) {
		case "continuous":
			plan.Enabled = true
			for d := 0; d < 7; d++ {
				plan.Days[d] = []tplink.RecordPlanSlot{{StartH: 0, StartM: 0, StopH: 24, StopM: 0, RecordType: 0}}
			}
		case "event":
			plan.Enabled = true
			for d := 0; d < 7; d++ {
				plan.Days[d] = []tplink.RecordPlanSlot{{StartH: 0, StartM: 0, StopH: 24, StopM: 0, RecordType: 1}}
			}
		case "off":
			plan.Enabled = false
			for d := 0; d < 7; d++ {
				plan.Days[d] = nil
			}
		}
	} else if req.Enabled != nil {
		plan.Enabled = *req.Enabled
	}
	if len(req.Days) > 0 {
		for _, d := range req.Days {
			if d.AllDay {
				plan.Days[d.Day] = []tplink.RecordPlanSlot{{StartH: 0, StartM: 0, StopH: 24, StopM: 0, RecordType: d.RecordType}}
			} else {
				slots := make([]tplink.RecordPlanSlot, 0, len(d.Segments))
				for _, seg := range d.Segments {
					slots = append(slots, tplink.RecordPlanSlot{
						StartH:     seg.StartH,
						StartM:     seg.StartM,
						StopH:      seg.StopH,
						StopM:      seg.StopM,
						RecordType: seg.RecordType,
					})
				}
				plan.Days[d.Day] = slots
			}
		}
	}
	if err := t.client.SetRecordPlan(ctx, ch, plan); err != nil {
		return RecordScheduleInfo{}, wrapTPLinkErr("SetRecordPlan", err)
	}
	if req.RecycleRecord != nil {
		if err := t.client.SetStorageLoop(ctx, *req.RecycleRecord); err != nil {
			return RecordScheduleInfo{}, wrapTPLinkErr("SetStorageLoop", err)
		}
	}
	return t.GetRecordSchedule(ctx, channel)
}

func (t *tplinkCamera) SetStorageProperty(ctx context.Context, hdNo int, attr int, recycle *bool) error {
	if hdNo < 0 {
		return fmt.Errorf("hdNo %d must be >= 0: %w", hdNo, ErrInvalidParam)
	}
	var rwAttr string
	switch attr {
	case 0:
		rwAttr = "rw"
	case 1:
		rwAttr = "redundant"
	case 2:
		rwAttr = "ro"
	default:
		return fmt.Errorf("attr %d must be 0 (ReadWrite), 1 (Redundant), or 2 (ReadOnly): %w", attr, ErrInvalidParam)
	}
	disks, err := t.client.GetHDDHealth(ctx)
	if err != nil {
		return wrapTPLinkErr("GetHDDHealth", err)
	}
	diskID := fmt.Sprintf("%d", hdNo+1)
	if hdNo < len(disks) {
		diskID = disks[hdNo].ID
	} else if len(disks) > 0 {
		diskID = disks[0].ID
	}
	if err := t.client.SetStorageWorkMode(ctx, diskID, rwAttr); err != nil {
		return wrapTPLinkErr("SetStorageWorkMode", err)
	}
	if recycle != nil {
		if err := t.client.SetStorageLoop(ctx, *recycle); err != nil {
			return wrapTPLinkErr("SetStorageLoop", err)
		}
	}
	return nil
}

func (t *tplinkCamera) SetStorageWorkMode(ctx context.Context, diskName, workMode string) error {
	diskName = strings.TrimSpace(diskName)
	if diskName == "" {
		return fmt.Errorf("disk name is required: %w", ErrInvalidParam)
	}
	var rwAttr string
	switch strings.ToLower(strings.TrimSpace(workMode)) {
	case "readwrite", "read/write", "rw":
		rwAttr = "rw"
	case "readonly", "read", "ro":
		rwAttr = "ro"
	case "redundant", "redundancy":
		rwAttr = "redundant"
	default:
		return fmt.Errorf("invalid workMode %q (want ReadWrite, ReadOnly, or Redundant): %w", workMode, ErrInvalidParam)
	}
	diskID := diskName
	if disks, err := t.client.GetHDDHealth(ctx); err == nil {
		for _, d := range disks {
			if d.ID == diskName || strings.EqualFold(d.Name, diskName) {
				diskID = d.ID
				break
			}
		}
	}
	return wrapTPLinkErr("SetStorageWorkMode", t.client.SetStorageWorkMode(ctx, diskID, rwAttr))
}

// ============================================================================
// 3. HikAudioManager (Dual-Plane: stok `audio_config` / ONVIF AudioEncoder)
// ============================================================================

func normalizeTPLinkAudioDisplay(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "G711ALAW", "G711A", "G.711A", "PCMA":
		return "G.711A"
	case "G711ULAW", "G711U", "G.711U", "PCMU", "G711", "G.711":
		return "G.711U"
	case "AAC", "MPEG4-GENERIC":
		return "AAC"
	default:
		return strings.TrimSpace(raw)
	}
}

func denormTPLinkAudioStok(raw string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "G711ALAW", "G711A", "G.711A", "PCMA":
		return "G711alaw", true
	case "G711ULAW", "G711U", "G.711U", "PCMU", "G711", "G.711":
		return "G711ulaw", true
	case "AAC", "MPEG4-GENERIC":
		return "AAC", true
	default:
		return "", false
	}
}

func (t *tplinkCamera) GetHikAudio(ctx context.Context, channel int) (HikAudioConfig, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return HikAudioConfig{}, wrapTPLinkErr("GetHikAudio", err)
	}
	if !t.client.IsONVIFOnly() {
		aud, err := t.client.GetAudioConfig(ctx, ch)
		if err != nil {
			return HikAudioConfig{}, wrapTPLinkErr("GetAudioConfig", err)
		}
		codec := normalizeTPLinkAudioDisplay(aud.EncodeType)
		if codec == "" {
			codec = "G.711A"
		}
		micType := 0
		inputType := "Mic"
		if strings.EqualFold(aud.InputType, "LineIn") || strings.EqualFold(aud.InputType, "LIN") {
			micType = 1
			inputType = "LineIn"
		}
		nc := aud.NoiseCancelling
		enabled := aud.MicEnabled && !aud.MicMute
		return HikAudioConfig{
			Vendor:               "tplink",
			MainAudioEnabled:     enabled,
			MainAudioCodec:       codec,
			SubAudioEnabled:      enabled,
			SubAudioCodec:        codec,
			MicInputType:         micType,
			MicVolume:            aud.MicVolume,
			NoiseFilter:          nc,
			SpeakerVolume:        aud.SpeakerVolume,
			TalkCodec:            codec,
			AlarmSoundMode:       -1,
			SupportedAudioCodecs: append([]string(nil), tplinkDefaultAudioCodecs...),
			NoiseReduction:       &nc,
			InputType:            inputType,
		}, nil
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return HikAudioConfig{}, wrapTPLinkErr("ONVIF", err)
	}
	acfg, oerr := ob.GetAudioEncoder(ctx, ch)
	if oerr != nil {
		return HikAudioConfig{}, wrapTPLinkErr("GetAudioEncoder(ONVIF)", oerr)
	}
	codec := normalizeTPLinkAudioDisplay(acfg.Encoding)
	if codec == "" {
		codec = "G.711A"
	}
	return HikAudioConfig{
		Vendor:               "tplink",
		MainAudioEnabled:     acfg.Encoding != "",
		MainAudioCodec:       codec,
		SubAudioEnabled:      acfg.Encoding != "",
		SubAudioCodec:        codec,
		TalkCodec:            codec,
		AlarmSoundMode:       -1,
		SupportedAudioCodecs: []string{"G.711A", "G.711U"},
	}, nil
}

func (t *tplinkCamera) SetHikAudio(ctx context.Context, channel int, req HikAudioUpdate) (HikAudioConfig, error) {
	ch, err := t.tplinkChannel(channel)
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

	var wantCodecStok, wantCodecDisp string
	if req.MainAudioCodec != nil && strings.TrimSpace(*req.MainAudioCodec) != "" {
		c, ok := denormTPLinkAudioStok(*req.MainAudioCodec)
		if !ok {
			return HikAudioConfig{}, fmt.Errorf("unsupported audio codec %q: %w", *req.MainAudioCodec, ErrInvalidParam)
		}
		wantCodecStok = c
		wantCodecDisp = normalizeTPLinkAudioDisplay(c)
	} else if req.SubAudioCodec != nil && strings.TrimSpace(*req.SubAudioCodec) != "" {
		c, ok := denormTPLinkAudioStok(*req.SubAudioCodec)
		if !ok {
			return HikAudioConfig{}, fmt.Errorf("unsupported audio codec %q: %w", *req.SubAudioCodec, ErrInvalidParam)
		}
		wantCodecStok = c
		wantCodecDisp = normalizeTPLinkAudioDisplay(c)
	}

	if err := t.ensurePlane(ctx); err != nil {
		return HikAudioConfig{}, wrapTPLinkErr("SetHikAudio", err)
	}
	if !t.client.IsONVIFOnly() {
		cur, err := t.client.GetAudioConfig(ctx, ch)
		if err != nil {
			return HikAudioConfig{}, wrapTPLinkErr("GetAudioConfig", err)
		}
		if req.MainAudioEnabled != nil {
			cur.MicEnabled = *req.MainAudioEnabled
			cur.MicMute = !*req.MainAudioEnabled
		} else if req.SubAudioEnabled != nil {
			cur.MicEnabled = *req.SubAudioEnabled
			cur.MicMute = !*req.SubAudioEnabled
		}
		if wantCodecStok != "" {
			cur.EncodeType = wantCodecStok
		}
		if req.MicVolume != nil {
			cur.MicVolume = *req.MicVolume
		}
		if req.SpeakerVolume != nil {
			cur.SpeakerVolume = *req.SpeakerVolume
		}
		if req.NoiseReduction != nil {
			cur.NoiseCancelling = *req.NoiseReduction
		} else if req.NoiseFilter != nil {
			cur.NoiseCancelling = *req.NoiseFilter
		}
		if req.InputType != nil {
			switch strings.ToLower(strings.TrimSpace(*req.InputType)) {
			case "mic", "micin":
				cur.InputType = "Mic"
			case "linein", "lin", "line":
				cur.InputType = "LineIn"
			default:
				return HikAudioConfig{}, fmt.Errorf("inputType %q must be Mic or LineIn: %w", *req.InputType, ErrInvalidParam)
			}
		} else if req.MicInputType != nil {
			if *req.MicInputType == 1 {
				cur.InputType = "LineIn"
			} else {
				cur.InputType = "Mic"
			}
		}
		if err := t.client.SetAudioConfig(ctx, ch, cur); err != nil {
			return HikAudioConfig{}, wrapTPLinkErr("SetAudioConfig", err)
		}
		return t.GetHikAudio(ctx, channel)
	}

	if wantCodecDisp == "" {
		return HikAudioConfig{}, fmt.Errorf("tplink SetHikAudio: mic/speaker controls require stok admin access: %w", ErrAuthorityDenied)
	}
	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return HikAudioConfig{}, wrapTPLinkErr("ONVIF", err)
	}
	if err := ob.SetAudioEncoder(ctx, ch, tplink.ONVIFAudioEncoderUpdate{Encoding: &wantCodecDisp}); err != nil {
		return HikAudioConfig{}, wrapTPLinkErr("SetAudioEncoder(ONVIF)", err)
	}
	return t.GetHikAudio(ctx, channel)
}

// ============================================================================
// 4. OSDConfigManager (0..10000 <-> 704x576, Dual-Plane stok / ONVIF)
// ============================================================================

func tplinkNormToCanon(x, y int) (int, int) {
	cx := int(math.Round(float64(clampIntRange(x, 0, tplinkNormSpace)) * float64(tplinkCanonCanvasW) / float64(tplinkNormSpace)))
	cy := int(math.Round(float64(clampIntRange(y, 0, tplinkNormSpace)) * float64(tplinkCanonCanvasH) / float64(tplinkNormSpace)))
	return clampIntRange(cx, 0, tplinkCanonCanvasW), clampIntRange(cy, 0, tplinkCanonCanvasH)
}

func canonToTPLinkNorm(x, y int) (int, int) {
	nx := int(math.Round(float64(clampIntRange(x, 0, tplinkCanonCanvasW)) * float64(tplinkNormSpace) / float64(tplinkCanonCanvasW)))
	ny := int(math.Round(float64(clampIntRange(y, 0, tplinkCanonCanvasH)) * float64(tplinkNormSpace) / float64(tplinkCanonCanvasH)))
	return clampIntRange(nx, 0, tplinkNormSpace), clampIntRange(ny, 0, tplinkNormSpace)
}

func (t *tplinkCamera) GetOSDConfig(ctx context.Context, channel int) (OSDConfigInfo, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return OSDConfigInfo{}, wrapTPLinkErr("GetOSDConfig", err)
	}
	if !t.client.IsONVIFOnly() {
		osd, err := t.client.GetOSDConfig(ctx, ch)
		if err != nil {
			return OSDConfigInfo{}, wrapTPLinkErr("GetOSDConfig", err)
		}
		var chName string
		var showName bool
		var nameX, nameY int
		if len(osd.Labels) > 0 {
			chName = osd.Labels[0].Text
			showName = osd.Labels[0].Enabled
			nameX, nameY = tplinkNormToCanon(osd.Labels[0].X, osd.Labels[0].Y)
		}
		dateX, dateY := tplinkNormToCanon(osd.DateX, osd.DateY)
		logoX, logoY := tplinkNormToCanon(osd.LogoX, osd.LogoY)
		return OSDConfigInfo{
			ChannelName:  chName,
			ShowName:     showName,
			NameX:        nameX,
			NameY:        nameY,
			ShowDateTime: osd.DateEnabled,
			OSDX:         dateX,
			OSDY:         dateY,
			OSDType:      parseTVTDateFormatCode(osd.DateFormat),
			ShowWeek:     osd.WeekEnabled,
			Hour12:       osd.Hour12,
			OSDAttrib:    4,
			LogoOverlay: LogoOverlayInfo{
				Supported: true,
				Enabled:   osd.LogoEnabled,
				X:         logoX,
				Y:         logoY,
			},
			TimeFormat: osd.DateFormat,
		}, nil
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return OSDConfigInfo{}, wrapTPLinkErr("ONVIF", err)
	}
	chOSD, oerr := ob.GetChannelOSD(ctx, ch)
	if oerr != nil {
		return OSDConfigInfo{}, wrapTPLinkErr("GetChannelOSD(ONVIF)", oerr)
	}
	info := OSDConfigInfo{OSDAttrib: 4}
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
		info.TimeFormat = chOSD.DateTime.DateFormat
	}
	return info, nil
}

func (t *tplinkCamera) SetOSDConfig(ctx context.Context, channel int, req OSDConfigUpdate) (OSDConfigInfo, error) {
	ch, err := t.tplinkChannel(channel)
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
	if err := t.ensurePlane(ctx); err != nil {
		return OSDConfigInfo{}, wrapTPLinkErr("SetOSDConfig", err)
	}

	if !t.client.IsONVIFOnly() {
		cur, err := t.client.GetOSDConfig(ctx, ch)
		if err != nil {
			return OSDConfigInfo{}, wrapTPLinkErr("GetOSDConfig", err)
		}
		if len(cur.Labels) == 0 && (req.ChannelName != nil || req.ShowName != nil || req.NameX != nil || req.NameY != nil) {
			cur.Labels = []tplink.OSDLabel{{Key: "label_info_1", Enabled: true}}
		}
		if len(cur.Labels) > 0 {
			if req.ChannelName != nil {
				cur.Labels[0].Text = *req.ChannelName
			}
			if req.ShowName != nil {
				cur.Labels[0].Enabled = *req.ShowName
			}
			if req.NameX != nil || req.NameY != nil {
				cx, cy := tplinkNormToCanon(cur.Labels[0].X, cur.Labels[0].Y)
				if req.NameX != nil {
					cx = *req.NameX
				}
				if req.NameY != nil {
					cy = *req.NameY
				}
				cur.Labels[0].X, cur.Labels[0].Y = canonToTPLinkNorm(cx, cy)
			}
		}
		if req.ShowDateTime != nil {
			cur.DateEnabled = *req.ShowDateTime
		}
		if req.OSDX != nil || req.OSDY != nil {
			cx, cy := tplinkNormToCanon(cur.DateX, cur.DateY)
			if req.OSDX != nil {
				cx = *req.OSDX
			}
			if req.OSDY != nil {
				cy = *req.OSDY
			}
			cur.DateX, cur.DateY = canonToTPLinkNorm(cx, cy)
		}
		if req.OSDType != nil {
			cur.DateFormat = formatTVTDateFormatString(*req.OSDType)
		}
		if req.TimeFormat != nil && strings.TrimSpace(*req.TimeFormat) != "" {
			cur.DateFormat = strings.TrimSpace(*req.TimeFormat)
		}
		if req.ShowWeek != nil {
			cur.WeekEnabled = *req.ShowWeek
		}
		if req.Hour12 != nil {
			cur.Hour12 = *req.Hour12
		}
		if req.LogoOverlayEnabled != nil {
			cur.LogoEnabled = *req.LogoOverlayEnabled
		}
		if err := t.client.SetOSDConfig(ctx, ch, cur); err != nil {
			return OSDConfigInfo{}, wrapTPLinkErr("SetOSDConfig", err)
		}
		return t.GetOSDConfig(ctx, channel)
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return OSDConfigInfo{}, wrapTPLinkErr("ONVIF", err)
	}
	var upd tplink.ONVIFOSDUpdate
	if req.ChannelName != nil {
		upd.PlainText = req.ChannelName
	}
	if req.OSDType != nil {
		df := formatTVTDateFormatString(*req.OSDType)
		upd.DateFormat = &df
	}
	if err := ob.SetChannelOSD(ctx, ch, upd); err != nil {
		return OSDConfigInfo{}, wrapTPLinkErr("SetChannelOSD(ONVIF)", err)
	}
	return t.GetOSDConfig(ctx, channel)
}

// ============================================================================
// 5. PrivacyMaskManager (Plane 1 `cover` 0..10000 <-> canonical 704x576 +
//    Plane 2 Tapo :2020 / VIGI ONVIF Media2 GetMasks/Create/Modify/Delete)
// ============================================================================

func tplinkRectToCanon(x, y, w, h int) PrivacyMaskZone {
	x1, y1 := tplinkNormToCanon(x, y)
	x2, y2 := tplinkNormToCanon(x+w, y+h)
	cw := x2 - x1
	ch := y2 - y1
	if cw <= 0 {
		cw = 1
		if x1+cw > tplinkCanonCanvasW {
			x1 = tplinkCanonCanvasW - 1
		}
	}
	if ch <= 0 {
		ch = 1
		if y1+ch > tplinkCanonCanvasH {
			y1 = tplinkCanonCanvasH - 1
		}
	}
	return PrivacyMaskZone{X: x1, Y: y1, W: cw, H: ch}
}

func canonRectToTPLink(z PrivacyMaskZone) (x, y, w, h int) {
	x1, y1 := canonToTPLinkNorm(z.X, z.Y)
	x2, y2 := canonToTPLinkNorm(z.X+z.W, z.Y+z.H)
	w = x2 - x1
	h = y2 - y1
	if w <= 0 {
		w = 1
		if x1+w > tplinkNormSpace {
			x1 = tplinkNormSpace - 1
		}
	}
	if h <= 0 {
		h = 1
		if y1+h > tplinkNormSpace {
			y1 = tplinkNormSpace - 1
		}
	}
	return x1, y1, w, h
}

func tplinkZonesApproxEqual(a, b []PrivacyMaskZone, tol int) bool {
	if len(a) != len(b) {
		return false
	}
	absInt := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	for i := range a {
		if absInt(a[i].X-b[i].X) > tol || absInt(a[i].Y-b[i].Y) > tol ||
			absInt(a[i].W-b[i].W) > tol || absInt(a[i].H-b[i].H) > tol {
			return false
		}
	}
	return true
}

func tplinkONVIFMasksToConfig(masks []tplink.ONVIFMask, maxZones int) PrivacyMaskConfig {
	if maxZones <= 0 {
		maxZones = tplinkMaxPrivacyZones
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
		x1, y1 := onvifCoordToCanon704(minX, maxY) // top-left
		x2, y2 := onvifCoordToCanon704(maxX, minY) // bottom-right
		w, h := x2-x1, y2-y1
		if w <= 0 {
			w = 1
			if x1+w > tplinkCanonCanvasW {
				x1 = tplinkCanonCanvasW - 1
			}
		}
		if h <= 0 {
			h = 1
			if y1+h > tplinkCanonCanvasH {
				y1 = tplinkCanonCanvasH - 1
			}
		}
		zones = append(zones, PrivacyMaskZone{X: x1, Y: y1, W: w, H: h})
	}
	return PrivacyMaskConfig{
		Enabled:  enabled,
		MaxZones: maxZones,
		CanvasW:  tplinkCanonCanvasW,
		CanvasH:  tplinkCanonCanvasH,
		Zones:    zones,
	}
}

func tplinkZoneToONVIFPolygon(z PrivacyMaskZone) []tplink.ONVIFMaskPoint {
	x1, yTop := canon704ToONVIFCoord(z.X, z.Y)
	x2, yBot := canon704ToONVIFCoord(z.X+z.W, z.Y+z.H)
	return []tplink.ONVIFMaskPoint{
		{X: x1, Y: yTop},
		{X: x2, Y: yTop},
		{X: x2, Y: yBot},
		{X: x1, Y: yBot},
	}
}

func (t *tplinkCamera) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return PrivacyMaskConfig{}, wrapTPLinkErr("GetPrivacyMask", err)
	}
	if !t.client.IsONVIFOnly() {
		pm, err := t.client.GetPrivacyMask(ctx, ch)
		if err != nil {
			return PrivacyMaskConfig{}, wrapTPLinkErr("GetPrivacyMask", err)
		}
		maxZones := pm.MaxRegions
		if maxZones <= 0 {
			maxZones = tplinkMaxPrivacyZones
		}
		zones := make([]PrivacyMaskZone, 0, len(pm.Regions))
		for _, r := range pm.Regions {
			if r.Width <= 0 || r.Height <= 0 {
				continue
			}
			zones = append(zones, tplinkRectToCanon(r.X, r.Y, r.Width, r.Height))
		}
		return PrivacyMaskConfig{
			Enabled:  pm.Enabled,
			MaxZones: maxZones,
			CanvasW:  tplinkCanonCanvasW,
			CanvasH:  tplinkCanonCanvasH,
			Zones:    zones,
		}, nil
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return PrivacyMaskConfig{}, wrapTPLinkErr("ONVIF", err)
	}
	mb, ok := ob.(tplink.ONVIFMaskBackend)
	if !ok {
		return PrivacyMaskConfig{}, fmt.Errorf("tplink ONVIF backend does not support Media2 privacy masks: %w", ErrUnsupported)
	}
	masks, err := mb.GetMasks(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapTPLinkErr("GetMasks(ONVIF)", err)
	}
	caps := mb.GetMaskCapabilities(ctx, ch)
	return tplinkONVIFMasksToConfig(masks, caps.MaxMasks), nil
}

func (t *tplinkCamera) SetPrivacyMask(ctx context.Context, channel int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	if err := t.ensurePlane(ctx); err != nil {
		return PrivacyMaskConfig{}, wrapTPLinkErr("SetPrivacyMask", err)
	}
	if !t.client.IsONVIFOnly() {
		cur, err := t.client.GetPrivacyMask(ctx, ch)
		if err != nil {
			return PrivacyMaskConfig{}, wrapTPLinkErr("GetPrivacyMask", err)
		}
		maxZones := cur.MaxRegions
		if maxZones <= 0 {
			maxZones = tplinkMaxPrivacyZones
		}
		prevIDs := make([]string, 0, len(cur.Regions))
		for _, r := range cur.Regions {
			if strings.TrimSpace(r.ID) != "" {
				prevIDs = append(prevIDs, r.ID)
			}
		}
		var expectedCanon []PrivacyMaskZone
		if req.Zones != nil {
			if len(*req.Zones) > maxZones {
				return PrivacyMaskConfig{}, fmt.Errorf("too many privacy mask zones (%d > max %d): %w", len(*req.Zones), maxZones, ErrInvalidParam)
			}
			native10000 := false
			for i, z := range *req.Zones {
				if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 || z.X+z.W > tplinkNormSpace || z.Y+z.H > tplinkNormSpace {
					return PrivacyMaskConfig{}, fmt.Errorf("invalid privacy mask zone %d (%+v): %w", i, z, ErrInvalidParam)
				}
				if z.X+z.W > tplinkCanonCanvasW || z.Y+z.H > tplinkCanonCanvasH {
					native10000 = true
				}
			}
			regs := make([]tplink.PrivacyRegion, 0, len(*req.Zones))
			expectedCanon = make([]PrivacyMaskZone, 0, len(*req.Zones))
			for i, z := range *req.Zones {
				nx, ny, nw, nh := z.X, z.Y, z.W, z.H
				if !native10000 {
					nx, ny, nw, nh = canonRectToTPLink(z)
				}
				regs = append(regs, tplink.PrivacyRegion{
					ID:     fmt.Sprintf("%d", i+1),
					X:      nx,
					Y:      ny,
					Width:  nw,
					Height: nh,
				})
				expectedCanon = append(expectedCanon, tplinkRectToCanon(nx, ny, nw, nh))
			}
			cur.Regions = regs
			cur.PrevRegionIDs = prevIDs
			cur.SkipRegions = false
		} else {
			cur.SkipRegions = true
		}
		if req.Enabled != nil {
			cur.Enabled = *req.Enabled
		}
		if err := t.client.SetPrivacyMask(ctx, ch, cur); err != nil {
			return PrivacyMaskConfig{}, wrapTPLinkErr("SetPrivacyMask", err)
		}
		after, err := t.GetPrivacyMask(ctx, channel)
		if err != nil {
			return PrivacyMaskConfig{}, err
		}
		// If firmware returned error_code=0 on method="set" for cover.enabled while
		// silently ignoring inline region_info edits, reconcile via explicit
		// del_regions + add_regions RPCs and verify on read-back.
		if req.Zones != nil && !tplinkZonesApproxEqual(after.Zones, expectedCanon, 2) {
			delIDs := prevIDs
			if curAfter, gerr := t.client.GetPrivacyMask(ctx, ch); gerr == nil && len(curAfter.Regions) > 0 {
				delIDs = delIDs[:0]
				for _, r := range curAfter.Regions {
					if strings.TrimSpace(r.ID) != "" {
						delIDs = append(delIDs, r.ID)
					}
				}
			}
			if len(delIDs) > 0 {
				if derr := t.client.DeletePrivacyRegions(ctx, ch, delIDs); derr != nil {
					return PrivacyMaskConfig{}, wrapTPLinkErr("DeletePrivacyRegions", derr)
				}
			}
			if len(cur.Regions) > 0 {
				if aerr := t.client.AddPrivacyRegions(ctx, ch, cur.Regions); aerr != nil {
					return PrivacyMaskConfig{}, wrapTPLinkErr("AddPrivacyRegions", aerr)
				}
			}
			return t.GetPrivacyMask(ctx, channel)
		}
		return after, nil
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return PrivacyMaskConfig{}, wrapTPLinkErr("ONVIF", err)
	}
	mb, ok := ob.(tplink.ONVIFMaskBackend)
	if !ok {
		return PrivacyMaskConfig{}, fmt.Errorf("tplink ONVIF backend does not support Media2 privacy masks: %w", ErrUnsupported)
	}
	cur, err := mb.GetMasks(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapTPLinkErr("GetMasks(ONVIF)", err)
	}
	caps := mb.GetMaskCapabilities(ctx, ch)
	maxZones := caps.MaxMasks
	if maxZones <= 0 {
		maxZones = tplinkMaxPrivacyZones
	}
	if req.Zones != nil {
		if len(*req.Zones) > maxZones {
			return PrivacyMaskConfig{}, fmt.Errorf("too many privacy mask zones (%d > max %d): %w", len(*req.Zones), maxZones, ErrInvalidParam)
		}
		for i, z := range *req.Zones {
			if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 || z.X+z.W > tplinkCanonCanvasW || z.Y+z.H > tplinkCanonCanvasH {
				return PrivacyMaskConfig{}, fmt.Errorf("invalid privacy mask zone %d (%+v): %w", i, z, ErrInvalidParam)
			}
		}
	}
	vscTok, err := mb.ResolveVideoSourceConfigToken(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapTPLinkErr("ResolveVideoSourceConfigToken(ONVIF)", err)
	}
	enabled := false
	defaultType := "Color"
	if len(caps.Types) > 0 && strings.TrimSpace(caps.Types[0]) != "" {
		defaultType = strings.TrimSpace(caps.Types[0])
	}
	for _, m := range cur {
		if m.Enabled {
			enabled = true
		}
		if strings.TrimSpace(m.Type) != "" {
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
			mask := tplink.ONVIFMask{
				ConfigurationToken: vscTok,
				Polygon:            tplinkZoneToONVIFPolygon(z),
				Type:               mType,
				Enabled:            enabled,
			}
			if i < len(cur) {
				mask.Token = cur[i].Token
				if err := mb.ModifyMask(ctx, mask); err != nil {
					return PrivacyMaskConfig{}, wrapTPLinkErr("ModifyMask(ONVIF)", err)
				}
			} else {
				if _, err := mb.CreateMask(ctx, mask); err != nil {
					return PrivacyMaskConfig{}, wrapTPLinkErr("CreateMask(ONVIF)", err)
				}
			}
		}
		for i := len(target); i < len(cur); i++ {
			if err := mb.DeleteMask(ctx, cur[i].Token); err != nil {
				return PrivacyMaskConfig{}, wrapTPLinkErr("DeleteMask(ONVIF)", err)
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
			if err := mb.ModifyMask(ctx, m); err != nil {
				return PrivacyMaskConfig{}, wrapTPLinkErr("ModifyMask(ONVIF)", err)
			}
		}
	}
	return t.GetPrivacyMask(ctx, channel)
}

// ============================================================================
// 6. MotionManager (`motion_detection` 0..10000 regions <-> 18x22 grid)
// ============================================================================

func tplinkRegionsToGrid(regions []tplink.MotionRegion, defaultVal bool) [][]bool {
	if len(regions) == 0 {
		return makeUniformMotionGrid(tplinkCanonMotionRows, tplinkCanonMotionCols, defaultVal)
	}
	grid := makeUniformMotionGrid(tplinkCanonMotionRows, tplinkCanonMotionCols, false)
	for _, reg := range regions {
		c0 := reg.X * tplinkCanonMotionCols / tplinkNormSpace
		c1 := (reg.X + reg.Width) * tplinkCanonMotionCols / tplinkNormSpace
		r0 := reg.Y * tplinkCanonMotionRows / tplinkNormSpace
		r1 := (reg.Y + reg.Height) * tplinkCanonMotionRows / tplinkNormSpace
		if reg.Width > 0 && c1 == c0 {
			c1 = c0 + 1
		}
		if reg.Height > 0 && r1 == r0 {
			r1 = r0 + 1
		}
		for r := clampIntRange(r0, 0, tplinkCanonMotionRows); r < clampIntRange(r1, 0, tplinkCanonMotionRows); r++ {
			for c := clampIntRange(c0, 0, tplinkCanonMotionCols); c < clampIntRange(c1, 0, tplinkCanonMotionCols); c++ {
				grid[r][c] = true
			}
		}
	}
	return grid
}

func gridToTPLinkRegions(grid [][]bool) []tplink.MotionRegion {
	rows := len(grid)
	if rows == 0 || len(grid[0]) == 0 {
		return nil
	}
	cols := len(grid[0])
	minR, minC, maxR, maxC := rows, cols, -1, -1
	for r := 0; r < rows; r++ {
		for c := 0; c < len(grid[r]); c++ {
			if grid[r][c] {
				if r < minR {
					minR = r
				}
				if r > maxR {
					maxR = r
				}
				if c < minC {
					minC = c
				}
				if c > maxC {
					maxC = c
				}
			}
		}
	}
	if maxR < 0 {
		return nil
	}
	x := minC * tplinkNormSpace / cols
	y := minR * tplinkNormSpace / rows
	w := (maxC + 1 - minC) * tplinkNormSpace / cols
	h := (maxR + 1 - minR) * tplinkNormSpace / rows
	return []tplink.MotionRegion{{X: x, Y: y, Width: w, Height: h}}
}

func (t *tplinkCamera) GetMotionConfig(ctx context.Context, channel int) (MotionConfigInfo, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	m, err := t.client.GetMotionDetection(ctx, ch)
	if err != nil {
		return MotionConfigInfo{}, wrapTPLinkErr("GetMotionDetection", err)
	}
	sens := clampIntRange(int(math.Round(float64(m.DigitalSensitivity)*5.0/100.0)), 0, 5)
	grid := tplinkRegionsToGrid(m.Regions, m.Enabled)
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
		Enabled:        m.Enabled,
		Sensitivity:    sens,
		FullScreen:     cellCount == tplinkCanonMotionRows*tplinkCanonMotionCols,
		Grid:           grid,
		CellCount:      cellCount,
		RecordTrigger:  m.RecordTrigger,
		NotifyCenter:   m.PushNotify,
		AudibleWarning: m.SoundAlarm,
		EmailWarning:   m.EmailNotify,
		Schedule24x7:   true,
		Supported:      &sup,
	}, nil
}

func (t *tplinkCamera) SetMotionConfig(ctx context.Context, channel int, req MotionConfigUpdate) (MotionConfigInfo, error) {
	ch, err := t.tplinkChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	if req.Sensitivity != nil && (*req.Sensitivity < 0 || *req.Sensitivity > 5) {
		return MotionConfigInfo{}, fmt.Errorf("sensitivity %d out of range [0..5]: %w", *req.Sensitivity, ErrInvalidParam)
	}
	cur, err := t.client.GetMotionDetection(ctx, ch)
	if err != nil {
		return MotionConfigInfo{}, wrapTPLinkErr("GetMotionDetection", err)
	}
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
	}
	if req.Sensitivity != nil {
		cur.DigitalSensitivity = clampIntRange(*req.Sensitivity*20, 0, 100)
		switch {
		case *req.Sensitivity <= 1:
			cur.Sensitivity = "low"
		case *req.Sensitivity >= 4:
			cur.Sensitivity = "high"
		default:
			cur.Sensitivity = "medium"
		}
	}
	switch {
	case req.FullScreen != nil && *req.FullScreen:
		cur.Regions = []tplink.MotionRegion{{X: 0, Y: 0, Width: tplinkNormSpace, Height: tplinkNormSpace}}
	case req.Grid != nil:
		if len(req.Grid) == 0 || len(req.Grid[0]) == 0 {
			return MotionConfigInfo{}, fmt.Errorf("motion grid must be non-empty: %w", ErrInvalidParam)
		}
		cols := len(req.Grid[0])
		for r, row := range req.Grid {
			if len(row) != cols {
				return MotionConfigInfo{}, fmt.Errorf("motion grid row %d has %d cols (want %d): %w", r, len(row), cols, ErrInvalidParam)
			}
		}
		cur.Regions = gridToTPLinkRegions(req.Grid)
	case req.FullScreen != nil && !*req.FullScreen:
		cur.Regions = nil
	}
	if req.RecordTrigger != nil {
		cur.RecordTrigger = *req.RecordTrigger
	}
	if req.NotifyCenter != nil {
		cur.PushNotify = *req.NotifyCenter
	}
	if req.AudibleWarning != nil {
		cur.SoundAlarm = *req.AudibleWarning
	}
	if req.EmailWarning != nil {
		cur.EmailNotify = *req.EmailWarning
	}
	if err := t.client.SetMotionDetection(ctx, ch, cur); err != nil {
		return MotionConfigInfo{}, wrapTPLinkErr("SetMotionDetection", err)
	}
	return t.GetMotionConfig(ctx, channel)
}

// ============================================================================
// 7. ExceptionManager (`exception_detection`)
// ============================================================================

var tplinkExceptionToCanon = map[string]struct {
	key   string
	label string
}{
	"disk_full":     {key: "diskFull", label: "Ổ đầy"},
	"diskfull":      {key: "diskFull", label: "Ổ đầy"},
	"disk_error":    {key: "diskError", label: "Lỗi thẻ nhớ / ổ cứng"},
	"diskerror":     {key: "diskError", label: "Lỗi thẻ nhớ / ổ cứng"},
	"net_broken":    {key: "nicBroken", label: "Mất kết nối mạng"},
	"nicbroken":     {key: "nicBroken", label: "Mất kết nối mạng"},
	"ip_conflict":   {key: "ipConflict", label: "Trùng địa chỉ IP"},
	"ipconflict":    {key: "ipConflict", label: "Trùng địa chỉ IP"},
	"illegal_login": {key: "illAccess", label: "Đăng nhập trái phép"},
	"illaccess":     {key: "illAccess", label: "Đăng nhập trái phép"},
}

var tplinkCanonToException = map[string]string{
	"diskFull":   "disk_full",
	"diskError":  "disk_error",
	"nicBroken":  "net_broken",
	"ipConflict": "ip_conflict",
	"illAccess":  "illegal_login",
}

func (t *tplinkCamera) GetExceptions(ctx context.Context) (ExceptionsConfig, error) {
	items, err := t.client.GetExceptions(ctx)
	if err != nil {
		return ExceptionsConfig{}, wrapTPLinkErr("GetExceptions", err)
	}
	out := make([]ExceptionItem, 0, len(items))
	for _, it := range items {
		key, label := it.Type, it.Type
		if m, ok := tplinkExceptionToCanon[strings.ToLower(strings.TrimSpace(it.Type))]; ok {
			key, label = m.key, m.label
		}
		out = append(out, ExceptionItem{
			Key:            key,
			Label:          label,
			MonitorWarning: it.MonitorWarning,
			AudibleWarning: it.AudibleWarning,
			NotifyCenter:   it.NotifyCenter,
			AlarmOut:       it.AlarmOut,
			Email:          it.Email,
		})
	}
	return ExceptionsConfig{Items: out}, nil
}

func (t *tplinkCamera) SetExceptions(ctx context.Context, req ExceptionsUpdate) (ExceptionsConfig, error) {
	next := make([]tplink.ExceptionItem, 0, len(req.Items))
	for i, it := range req.Items {
		tpType, ok := tplinkCanonToException[strings.TrimSpace(it.Key)]
		if !ok {
			if _, validRaw := tplinkExceptionToCanon[strings.ToLower(strings.TrimSpace(it.Key))]; validRaw {
				tpType = strings.TrimSpace(it.Key)
			} else {
				return ExceptionsConfig{}, fmt.Errorf("exceptions item %d unknown key %q: %w", i, it.Key, ErrInvalidParam)
			}
		}
		next = append(next, tplink.ExceptionItem{
			Type:           tpType,
			Enabled:        it.MonitorWarning || it.AudibleWarning || it.NotifyCenter || it.AlarmOut || it.Email,
			AudibleWarning: it.AudibleWarning,
			NotifyCenter:   it.NotifyCenter,
			MonitorWarning: it.MonitorWarning,
			AlarmOut:       it.AlarmOut,
			Email:          it.Email,
		})
	}
	if err := t.client.SetExceptions(ctx, next); err != nil {
		return ExceptionsConfig{}, wrapTPLinkErr("SetExceptions", err)
	}
	return t.GetExceptions(ctx)
}

// ============================================================================
// 8. EzvizCloudManager (`cloud_config` -> CloudType: "tplink-cloud", ZERO secret leak)
// ============================================================================

func (t *tplinkCamera) GetEzvizCloud(ctx context.Context) (EzvizCloudInfo, error) {
	cc, err := t.client.GetCloudConfig(ctx)
	if err != nil {
		return EzvizCloudInfo{}, wrapTPLinkErr("GetCloudConfig", err)
	}
	devStatus := 0
	if cc.Online {
		devStatus = 1
	}
	return EzvizCloudInfo{
		Enabled:      cc.Enabled,
		Online:       cc.Online,
		DevStatus:    devStatus,
		Domain:       cc.Domain,
		NetMode:      1,
		HasVerifCode: cc.HasVerifCode,
		CloudType:    "tplink-cloud",
		DevBind:      cc.Bound,
	}, nil
}

func (t *tplinkCamera) SetEzvizCloud(ctx context.Context, req EzvizCloudUpdate) (EzvizCloudInfo, error) {
	if req.CloudType != nil {
		ct := strings.ToLower(strings.TrimSpace(*req.CloudType))
		if ct != "" && ct != "tplink-cloud" && ct != "tplink" {
			return EzvizCloudInfo{}, fmt.Errorf("cloudType %q unsupported on TP-Link (want tplink-cloud): %w", *req.CloudType, ErrInvalidParam)
		}
	}
	if err := t.client.SetCloudConfig(ctx, req.Enabled, req.Domain); err != nil {
		return EzvizCloudInfo{}, wrapTPLinkErr("SetCloudConfig", err)
	}
	return t.GetEzvizCloud(ctx)
}

// ============================================================================
// 9. NetworkAdvancedManager & 10. WiFiDisabler
// ============================================================================

func (t *tplinkCamera) DisableWiFi(ctx context.Context) error {
	return wrapTPLinkErr("DisableWiFi", t.client.DisableWiFi(ctx))
}

func (t *tplinkCamera) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedInfo, error) {
	if err := t.ensurePlane(ctx); err != nil {
		return NetworkAdvancedInfo{}, wrapTPLinkErr("GetNetworkAdvanced", err)
	}
	if !t.client.IsONVIFOnly() {
		wan, svc, err := t.client.GetNetwork(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, wrapTPLinkErr("GetNetwork", err)
		}
		webEn := svc.HTTPEnabled
		httpsEn := svc.HTTPSEnabled
		rtspEn := svc.RTSPEnabled
		info := NetworkAdvancedInfo{
			RTSPPort:                   svc.RTSPPort,
			HTTPPort:                   svc.HTTPPort,
			HTTPSPort:                  svc.HTTPSPort,
			SDKPort:                    svc.ONVIFPort,
			MTU:                        svc.MTU,
			UPnPEnabled:                svc.UPnPEnabled,
			NATEnabled:                 svc.UPnPEnabled,
			RebootRequiredOnPortChange: true,
			HTTPSEnabled:               &httpsEn,
			WebEnabled:                 &webEn,
			RTSPEnabled:                &rtspEn,
			DefaultInterface:           wan.Interface,
		}
		for _, m := range svc.UPnPMappings {
			info.UPnPMappings = append(info.UPnPMappings, UPnPPortMapping{
				ServiceName: m.ServiceName,
				Protocol:    m.Protocol,
				InnerPort:   m.InnerPort,
				OuterPort:   m.OuterPort,
				Status:      m.Status,
			})
			st := strings.ToLower(strings.TrimSpace(m.Status))
			if st == "active" || st == "ok" || st == "mapped" || st == "valid" {
				info.UPnPWorking = true
			}
		}
		return info, nil
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, wrapTPLinkErr("ONVIF", err)
	}
	protos, err := ob.GetNetworkProtocols(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, wrapTPLinkErr("GetNetworkProtocols(ONVIF)", err)
	}
	info := NetworkAdvancedInfo{
		HTTPPort:                   tplink.DefaultHTTPPort,
		HTTPSPort:                  tplink.DefaultHTTPSPort,
		RTSPPort:                   tplink.DefaultRTSPPort,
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
	if ifaces, ierr := ob.GetNetworkInterfaces(ctx); ierr == nil && len(ifaces) > 0 {
		info.DefaultInterface = ifaces[0].Token
		if ifaces[0].MTU > 0 {
			info.MTU = ifaces[0].MTU
		}
	}
	return info, nil
}

func (t *tplinkCamera) SetNetworkAdvanced(ctx context.Context, req NetworkAdvancedUpdate) (NetworkAdvancedInfo, bool, error) {
	checkPort := func(name string, p *int) error {
		if p != nil && (*p < 1 || *p > 65535) {
			return fmt.Errorf("%s %d must be 1..65535: %w", name, *p, ErrInvalidParam)
		}
		return nil
	}
	for _, pair := range []struct {
		name string
		p    *int
	}{
		{"rtspPort", req.RTSPPort}, {"httpPort", req.HTTPPort}, {"httpsPort", req.HTTPSPort}, {"sdkPort", req.SDKPort},
	} {
		if err := checkPort(pair.name, pair.p); err != nil {
			return NetworkAdvancedInfo{}, false, err
		}
	}
	if req.MTU != nil && (*req.MTU < 576 || *req.MTU > 9000) {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("mtu %d must be 576..9000: %w", *req.MTU, ErrInvalidParam)
	}

	if err := t.ensurePlane(ctx); err != nil {
		return NetworkAdvancedInfo{}, false, wrapTPLinkErr("SetNetworkAdvanced", err)
	}
	rebootRecommended := false

	if !t.client.IsONVIFOnly() {
		_, svc, err := t.client.GetNetwork(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, false, wrapTPLinkErr("GetNetwork", err)
		}
		if req.HTTPPort != nil && *req.HTTPPort != svc.HTTPPort {
			svc.HTTPPort = *req.HTTPPort
			rebootRecommended = true
		}
		if req.HTTPSPort != nil && *req.HTTPSPort != svc.HTTPSPort {
			svc.HTTPSPort = *req.HTTPSPort
			rebootRecommended = true
		}
		if req.RTSPPort != nil && *req.RTSPPort != svc.RTSPPort {
			svc.RTSPPort = *req.RTSPPort
			rebootRecommended = true
		}
		if req.SDKPort != nil && *req.SDKPort != svc.ONVIFPort {
			svc.ONVIFPort = *req.SDKPort
			rebootRecommended = true
		}
		if req.WebEnabled != nil {
			svc.HTTPEnabled = *req.WebEnabled
		}
		if req.HTTPSEnabled != nil {
			svc.HTTPSEnabled = *req.HTTPSEnabled
		}
		if req.RTSPEnabled != nil {
			svc.RTSPEnabled = *req.RTSPEnabled
		}
		if req.UPnPEnabled != nil {
			svc.UPnPEnabled = *req.UPnPEnabled
		} else if req.NATEnabled != nil {
			svc.UPnPEnabled = *req.NATEnabled
		}
		if req.MTU != nil {
			svc.MTU = *req.MTU
		}
		if err := t.client.SetNetworkServices(ctx, svc); err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapTPLinkErr("SetNetworkServices", err)
		}
		info, err := t.GetNetworkAdvanced(ctx)
		return info, rebootRecommended, err
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, false, wrapTPLinkErr("ONVIF", err)
	}
	var upd []tplink.ONVIFNetworkProtocol
	if req.HTTPPort != nil || req.WebEnabled != nil {
		p := tplink.ONVIFNetworkProtocol{Name: "HTTP", Enabled: true, Port: tplink.DefaultHTTPPort}
		if req.HTTPPort != nil {
			p.Port = *req.HTTPPort
			p.Ports = []int{*req.HTTPPort}
			rebootRecommended = true
		}
		if req.WebEnabled != nil {
			p.Enabled = *req.WebEnabled
		}
		upd = append(upd, p)
	}
	if req.HTTPSPort != nil || req.HTTPSEnabled != nil {
		p := tplink.ONVIFNetworkProtocol{Name: "HTTPS", Enabled: true, Port: tplink.DefaultHTTPSPort}
		if req.HTTPSPort != nil {
			p.Port = *req.HTTPSPort
			p.Ports = []int{*req.HTTPSPort}
			rebootRecommended = true
		}
		if req.HTTPSEnabled != nil {
			p.Enabled = *req.HTTPSEnabled
		}
		upd = append(upd, p)
	}
	if req.RTSPPort != nil || req.RTSPEnabled != nil {
		p := tplink.ONVIFNetworkProtocol{Name: "RTSP", Enabled: true, Port: tplink.DefaultRTSPPort}
		if req.RTSPPort != nil {
			p.Port = *req.RTSPPort
			p.Ports = []int{*req.RTSPPort}
			rebootRecommended = true
		}
		if req.RTSPEnabled != nil {
			p.Enabled = *req.RTSPEnabled
		}
		upd = append(upd, p)
	}
	if len(upd) > 0 {
		if err := ob.SetNetworkProtocols(ctx, upd); err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapTPLinkErr("SetNetworkProtocols(ONVIF)", err)
		}
	}
	info, err := t.GetNetworkAdvanced(ctx)
	return info, rebootRecommended, err
}

// ============================================================================
// 11. SecurityManager
// ============================================================================

func (t *tplinkCamera) GetSecurityConfig(ctx context.Context) (SecurityConfigInfo, error) {
	if err := t.ensurePlane(ctx); err != nil {
		return SecurityConfigInfo{}, wrapTPLinkErr("GetSecurityConfig", err)
	}
	if !t.client.IsONVIFOnly() {
		sec, err := t.client.GetSecurity(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapTPLinkErr("GetSecurity", err)
		}
		onvifEn := sec.ONVIFEnabled
		ipfEn := sec.IPFilterEnabled
		return SecurityConfigInfo{
			DeviceName:           sec.DeviceName,
			RecycleRecord:        sec.LoopOverwrite,
			RTSPAuth:             tvtAuthStringToRTSPCode(sec.RTSPAuth),
			TelnetEnabled:        sec.TelnetEnabled,
			SSHEnabled:           sec.SSHEnabled,
			LoginLockEnabled:     sec.LoginLockEnabled,
			StreamEncryptEnabled: sec.StreamEncryptEnable,
			ONVIFEnabled:         &onvifEn,
			AccessFilterEnabled:  &ipfEn,
			AccessFilterType:     sec.IPFilterMode,
			LockLoginTimes:       sec.LockLoginTimes,
			LoginFailLockTime:    sec.LoginFailLockSec,
		}, nil
	}

	info, err := t.client.GetDeviceInfo(ctx)
	if err != nil {
		return SecurityConfigInfo{}, wrapTPLinkErr("GetDeviceInfo", err)
	}
	onvifEn := true
	return SecurityConfigInfo{
		DeviceName:       info.Name,
		ONVIFEnabled:     &onvifEn,
		AuthorityLimited: true,
		DeniedTables:     []string{"security.login_lock", "security.ip_filter", "security.access_control"},
	}, nil
}

func (t *tplinkCamera) SetSecurityConfig(ctx context.Context, req SecurityConfigUpdate) (SecurityConfigInfo, error) {
	if req.LockLoginTimes != nil && (*req.LockLoginTimes < 1 || *req.LockLoginTimes > 100) {
		return SecurityConfigInfo{}, fmt.Errorf("lockLoginTimes %d must be 1..100: %w", *req.LockLoginTimes, ErrInvalidParam)
	}
	if req.LoginFailLockTime != nil && (*req.LoginFailLockTime < 10 || *req.LoginFailLockTime > 86400) {
		return SecurityConfigInfo{}, fmt.Errorf("loginFailLockTime %d must be 10..86400: %w", *req.LoginFailLockTime, ErrInvalidParam)
	}
	if req.RTSPAuth != nil && (*req.RTSPAuth < 0 || *req.RTSPAuth > 3) {
		return SecurityConfigInfo{}, fmt.Errorf("rtspAuth %d out of range [0..3]: %w", *req.RTSPAuth, ErrInvalidParam)
	}
	if err := t.ensurePlane(ctx); err != nil {
		return SecurityConfigInfo{}, wrapTPLinkErr("SetSecurityConfig", err)
	}
	if t.client.IsONVIFOnly() {
		return SecurityConfigInfo{}, fmt.Errorf("tplink SetSecurityConfig requires stok admin access: %w", ErrAuthorityDenied)
	}
	cur, err := t.client.GetSecurity(ctx)
	if err != nil {
		return SecurityConfigInfo{}, wrapTPLinkErr("GetSecurity", err)
	}
	if req.LoginLockEnabled != nil {
		cur.LoginLockEnabled = *req.LoginLockEnabled
	}
	if req.LockLoginTimes != nil {
		cur.LockLoginTimes = *req.LockLoginTimes
	}
	if req.LoginFailLockTime != nil {
		cur.LoginFailLockSec = *req.LoginFailLockTime
	}
	if req.AccessFilterEnabled != nil {
		cur.IPFilterEnabled = *req.AccessFilterEnabled
		if cur.IPFilterMode == "" {
			cur.IPFilterMode = "allow"
		}
	}
	if req.SSHEnabled != nil {
		cur.SSHEnabled = *req.SSHEnabled
	}
	if req.TelnetEnabled != nil {
		cur.TelnetEnabled = *req.TelnetEnabled
	}
	if req.StreamEncryptEnabled != nil {
		cur.StreamEncryptEnable = *req.StreamEncryptEnabled
	}
	if err := t.client.SetSecurity(ctx, cur); err != nil {
		return SecurityConfigInfo{}, wrapTPLinkErr("SetSecurity", err)
	}
	if req.ONVIFEnabled != nil || req.RTSPAuth != nil {
		if _, svc, serr := t.client.GetNetwork(ctx); serr == nil {
			if req.ONVIFEnabled != nil {
				svc.ONVIFEnabled = *req.ONVIFEnabled
			}
			if req.RTSPAuth != nil {
				svc.RTSPAuth = tvtRTSPCodeToAuthString(*req.RTSPAuth)
			}
			if err := t.client.SetNetworkServices(ctx, svc); err != nil {
				return SecurityConfigInfo{}, wrapTPLinkErr("SetNetworkServices", err)
			}
		}
	}
	if req.RecycleRecord != nil {
		if err := t.client.SetStorageLoop(ctx, *req.RecycleRecord); err != nil {
			return SecurityConfigInfo{}, wrapTPLinkErr("SetStorageLoop", err)
		}
	}
	return t.GetSecurityConfig(ctx)
}

// ============================================================================
// 12. ZoneDSTManager (Dual-Plane: stok `system` / ONVIF POSIX TZ)
// ============================================================================

func (t *tplinkCamera) GetZoneAndDST(ctx context.Context) (ZoneAndDSTInfo, error) {
	if err := t.ensurePlane(ctx); err != nil {
		return ZoneAndDSTInfo{}, wrapTPLinkErr("GetZoneAndDST", err)
	}
	if !t.client.IsONVIFOnly() {
		tc, err := t.client.GetClockAndTime(ctx)
		if err != nil {
			return ZoneAndDSTInfo{}, wrapTPLinkErr("GetClockAndTime", err)
		}
		offMin, _ := parseTVTTimezoneOffsetMin(tc.Timezone)
		var beg, end *DSTTimePointInfo
		if tc.DSTStartMonth > 0 {
			beg = &DSTTimePointInfo{
				Month:    tc.DSTStartMonth - 1,
				WeekNo:   tc.DSTStartWeek,
				WeekDate: tc.DSTStartDay,
				Hour:     tc.DSTStartHour,
			}
		}
		if tc.DSTEndMonth > 0 {
			end = &DSTTimePointInfo{
				Month:    tc.DSTEndMonth - 1,
				WeekNo:   tc.DSTEndWeek,
				WeekDate: tc.DSTEndDay,
				Hour:     tc.DSTEndHour,
			}
		}
		return ZoneAndDSTInfo{
			TimezoneIndex: offMin / 60,
			DSTEnabled:    tc.DSTEnabled,
			DSTBiasMin:    tc.DSTOffsetMin,
			BeginPoint:    beg,
			EndPoint:      end,
		}, nil
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapTPLinkErr("ONVIF", err)
	}
	dt, err := ob.GetSystemDateAndTime(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapTPLinkErr("GetSystemDateAndTime(ONVIF)", err)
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

func (t *tplinkCamera) SetZoneAndDST(ctx context.Context, req ZoneAndDSTUpdate) (ZoneAndDSTInfo, error) {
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
	if err := t.ensurePlane(ctx); err != nil {
		return ZoneAndDSTInfo{}, wrapTPLinkErr("SetZoneAndDST", err)
	}

	if !t.client.IsONVIFOnly() {
		cur, err := t.client.GetClockAndTime(ctx)
		if err != nil {
			return ZoneAndDSTInfo{}, wrapTPLinkErr("GetClockAndTime", err)
		}
		if req.TimezoneIndex != nil {
			cur.Timezone = formatTPLinkUTCOffset(*req.TimezoneIndex * 60)
		}
		if req.DSTEnabled != nil {
			cur.DSTEnabled = *req.DSTEnabled
		}
		if req.DSTBiasMin != nil {
			cur.DSTOffsetMin = *req.DSTBiasMin
		}
		if req.BeginPoint != nil {
			cur.DSTStartMonth = req.BeginPoint.Month + 1
			cur.DSTStartWeek = req.BeginPoint.WeekNo
			cur.DSTStartDay = req.BeginPoint.WeekDate
			cur.DSTStartHour = req.BeginPoint.Hour
		}
		if req.EndPoint != nil {
			cur.DSTEndMonth = req.EndPoint.Month + 1
			cur.DSTEndWeek = req.EndPoint.WeekNo
			cur.DSTEndDay = req.EndPoint.WeekDate
			cur.DSTEndHour = req.EndPoint.Hour
		}
		if err := t.client.SetClockAndTime(ctx, cur); err != nil {
			return ZoneAndDSTInfo{}, wrapTPLinkErr("SetClockAndTime", err)
		}
		return t.GetZoneAndDST(ctx)
	}

	ob, err := t.client.ONVIF(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapTPLinkErr("ONVIF", err)
	}
	cur, err := ob.GetSystemDateAndTime(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapTPLinkErr("GetSystemDateAndTime(ONVIF)", err)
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
	if err := ob.SetSystemDateAndTime(ctx, tplink.ONVIFDateTimeUpdate{
		DateTimeType:    cur.DateTimeType,
		DaylightSavings: &dst,
		POSIXTZ:         &posixTZ,
	}); err != nil {
		return ZoneAndDSTInfo{}, wrapTPLinkErr("SetSystemDateAndTime(ONVIF)", err)
	}
	return t.GetZoneAndDST(ctx)
}

// ============================================================================
// 13. CapabilitiesManager (`Vendor: "tplink"`)
// ============================================================================

func (t *tplinkCamera) GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error) {
	if err := t.ensurePlane(ctx); err != nil {
		return DeviceCapabilitiesInfo{}, wrapTPLinkErr("GetDeviceCapabilities", err)
	}

	info := DeviceCapabilitiesInfo{
		Resolutions:           []string{},
		VideoCodecs:           []string{},
		AudioCodecs:           append([]string(nil), tplinkDefaultAudioCodecs...),
		VoiceTalkCodecs:       append([]string(nil), tplinkDefaultAudioCodecs...),
		EventTypes:            []string{},
		Vendor:                "tplink",
		MaxPresets:            8,
		MaxPTZSpeed:           8,
		QuotaRatioSupported:   false,
		SupportsUsersSessions: true,
		SupportsSecurity:      true,
		SupportsNVRChannels:   t.device.IsNVR || t.client.IsNVR(),
	}

	if vcap, err := t.client.GetVideoCapability(ctx, 0, 0); err == nil {
		info.Resolutions = append(info.Resolutions, vcap.Resolutions...)
		info.VideoCodecs = append(info.VideoCodecs, vcap.EncodeTypes...)
	}

	if t.client.IsStokAuthed() {
		info.HasWDR = true
		info.HasHLC = true
		info.HasSmartIR = true
		info.HasPrivacyMask = true
		info.HasLogoOverlay = true
		info.ShowStringNumber = 3
		info.SupportsRecordSchedule = true
		info.SupportsAuditLogs = true
		info.EventTypes = []string{"MotionDetect"}

		if _, err := t.client.GetLensMask(ctx, 0); err == nil {
			info.SupportsImouLensMask = true
		}
		if _, err := t.client.GetTargetTrack(ctx, 0); err == nil {
			info.SupportsImouSmartTrack = true
			info.PTZSupported = true
		}
		if presets, err := t.client.GetPTZPresets(ctx, 0); err == nil {
			info.PTZSupported = true
			if len(presets) > info.MaxPresets {
				info.MaxPresets = len(presets)
			}
		}
		if smd, err := t.client.GetSMDConfig(ctx, 0); err == nil && smd.Supported {
			info.SupportsSMD = true
			if smd.HumanSupported {
				info.EventTypes = append(info.EventTypes, "PersonDetect")
			}
			if smd.VehicleSupported {
				info.EventTypes = append(info.EventTypes, "VehicleDetect")
			}
			if smd.PetSupported {
				info.EventTypes = append(info.EventTypes, "PetDetect")
			}
		}
		if det, err := t.client.GetDeterrence(ctx, 0); err == nil {
			info.SupportsDeterrenceLight = det.SupportedLight
			info.SupportsDeterrenceSpeaker = det.SupportedSpeaker
		}
		if disks, err := t.client.GetHDDHealth(ctx); err == nil {
			for _, d := range disks {
				if d.SmartSupported {
					info.SupportsSMART = true
					break
				}
			}
		}
		if exs, err := t.client.GetExceptions(ctx); err == nil && len(exs) > 0 {
			info.SupportsExceptions = true
		}
		if chs, err := t.client.GetNVRChannels(ctx); err == nil && len(chs) > 0 {
			info.SupportsNVRChannels = true
			info.MaxPresets = 255
		}
	} else {
		info.ShowStringNumber = 1
		if ob, err := t.client.ONVIF(ctx); err == nil {
			if svcs, serr := ob.GetServices(ctx); serr == nil {
				for _, s := range svcs {
					if strings.Contains(strings.ToLower(s.Namespace), "/ptz/") {
						info.PTZSupported = true
					}
				}
			}
			if imgOpts, ierr := ob.GetImagingOptions(ctx, 0); ierr == nil {
				info.HasWDR = len(imgOpts.WDRModes) > 0
			}
			if mb, ok := ob.(tplink.ONVIFMaskBackend); ok {
				info.HasPrivacyMask = mb.GetMaskCapabilities(ctx, 0).Supported
			}
		}
	}

	if len(info.VideoCodecs) == 0 {
		info.VideoCodecs = []string{"H.265", "H.264"}
	}
	if len(info.EventTypes) == 0 {
		info.EventTypes = []string{"MotionDetect"}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return DeviceCapabilitiesInfo{}, ctx.Err()
	}
	return info, nil
}
