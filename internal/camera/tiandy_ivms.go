package camera

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
)

// Compile-time OOP interface conformance assertions for ALL 12 shared
// camera_ivms_types.go interfaces on *tiandyAdapter.
var (
	_ RecordScheduleManager  = (*tiandyAdapter)(nil)
	_ StorageWorkModeManager = (*tiandyAdapter)(nil)
	_ HikAudioManager        = (*tiandyAdapter)(nil)
	_ OSDConfigManager       = (*tiandyAdapter)(nil)
	_ PrivacyMaskManager     = (*tiandyAdapter)(nil)
	_ MotionManager          = (*tiandyAdapter)(nil)
	_ ExceptionManager       = (*tiandyAdapter)(nil)
	_ EzvizCloudManager      = (*tiandyAdapter)(nil)
	_ NetworkAdvancedManager = (*tiandyAdapter)(nil)
	_ SecurityManager        = (*tiandyAdapter)(nil)
	_ ZoneDSTManager         = (*tiandyAdapter)(nil)
	_ CapabilitiesManager    = (*tiandyAdapter)(nil)
)

const (
	tiandyCanonCanvasW      = 704
	tiandyCanonCanvasH      = 576
	tiandyPrivacyCoordScale = tiandy.PrivacyMaskCoordScale
	tiandyCanonMotionRows   = 18
	tiandyCanonMotionCols   = 22
	tiandyMaxPrivacyZones   = tiandy.DefaultMaxPrivacyMaskRegions
)

func tiandyCoordToCanon(v, canonMax int) int {
	return clampIntRange(int(math.Round(float64(clampIntRange(v, 0, tiandyPrivacyCoordScale))*float64(canonMax)/float64(tiandyPrivacyCoordScale))), 0, canonMax)
}

func canonToTiandyCoord(v, canonMax int) int {
	return clampIntRange(int(math.Round(float64(clampIntRange(v, 0, canonMax))*float64(tiandyPrivacyCoordScale)/float64(canonMax))), 0, tiandyPrivacyCoordScale)
}

var tiandyDefaultAudioCodecs = []string{"G.711A", "G.711U", "AAC"}

// ============================================================================
// 1. RecordScheduleManager & 2. StorageWorkModeManager
// ============================================================================

var tiandyPreRecordSecondsTable = [8]int{0, 5, 10, 15, 20, 25, 30, 60}
var tiandyPostRecordSecondsTable = [7]int{5, 10, 30, 60, 120, 300, 600}

func tiandySecondsToPreRecordCode(sec int) int {
	for i, s := range tiandyPreRecordSecondsTable {
		if sec <= s {
			return i
		}
	}
	return 7
}

func tiandySecondsToDelayCode(sec int) int {
	for i, s := range tiandyPostRecordSecondsTable {
		if sec <= s {
			return i
		}
	}
	return 6
}

func parseTiandyHMS(s string) (h, m int, ok bool) {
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

func isTiandyFullDaySeg(seg RecordSegmentInfo) bool {
	return seg.StartH == 0 && seg.StartM == 0 && (seg.StopH == 24 || (seg.StopH == 23 && seg.StopM == 59))
}

func (t *tiandyAdapter) GetRecordSchedule(ctx context.Context, channel int) (RecordScheduleInfo, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}
	track, err := t.client.GetRecordTrack(ctx, ch1)
	if err != nil {
		return RecordScheduleInfo{}, wrapTiandyErr("GetRecordTrack", err)
	}

	days := make([]RecordDayInfo, 7)
	for d := 0; d < 7; d++ {
		days[d] = RecordDayInfo{Day: d, Segments: []RecordSegmentInfo{}}
	}
	for _, s := range track.Slots {
		if s.DayOfWeek < 1 || s.DayOfWeek > 7 {
			continue
		}
		sh, sm, ok1 := parseTiandyHMS(s.BeginTime)
		eh, em, ok2 := parseTiandyHMS(s.EndTime)
		if !ok1 || !ok2 {
			continue
		}
		recType := 0 // continuous (CMR)
		if !strings.EqualFold(s.ActionType, "CMR") && !strings.EqualFold(s.ActionType, "continuous") && s.ActionType != "0" && s.ActionType != "" {
			recType = 1
		}
		seg := RecordSegmentInfo{StartH: sh, StartM: sm, StopH: eh, StopM: em, RecordType: recType}
		idx := s.DayOfWeek - 1
		days[idx].Segments = append(days[idx].Segments, seg)
		if isTiandyFullDaySeg(seg) {
			days[idx].AllDay = true
			days[idx].RecordType = recType
		}
	}

	mode := "off"
	if track.Enabled {
		allCont, allEvent, anySeg := true, true, false
		for _, d := range days {
			if len(d.Segments) > 0 {
				anySeg = true
			}
			hasC, hasE := false, false
			for _, seg := range d.Segments {
				if isTiandyFullDaySeg(seg) {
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
		case !anySeg:
			mode = "off"
		case allCont:
			mode = "continuous"
		case allEvent:
			mode = "event"
		default:
			mode = "custom"
		}
	}

	preRec := 0
	delay := 0
	audioRec := true
	redundancy := false
	streamType := track.StreamType
	if pa, perr := t.client.GetPreAlarmRecord(ctx, ch1); perr == nil {
		preRec = tiandySecondsToPreRecordCode(pa.PreRecordSeconds)
		delay = tiandySecondsToDelayCode(pa.PostRecordSeconds)
		audioRec = pa.AudioEnabled
		redundancy = pa.Redundancy
		streamType = pa.StreamType
	}

	recycle := true
	if pol, perr := t.client.GetStoragePolicy(ctx); perr == nil {
		recycle = pol.Overwrite
	}

	quota := RecordQuotaInfo{Supported: false}
	if q, qerr := t.client.GetStorageQuota(ctx); qerr == nil && q.Supported {
		quota = RecordQuotaInfo{Supported: true, PicRatio: q.PicRatio, RecRatio: q.RecRatio}
	}

	ws := RecordWorkStateInfo{Recording: track.Enabled, SignalOK: true}
	if hdds, herr := t.client.GetHDDList(ctx); herr == nil {
		var volMB, freeMB int64
		for _, h := range hdds {
			volMB += h.CapacityMB
			freeMB += h.FreeSpaceMB
			low := strings.ToLower(h.Status)
			if strings.Contains(low, "err") || strings.Contains(low, "bad") {
				ws.DiskStatus = 2
			}
		}
		ws.DiskVolumeMB = int(volMB)
		ws.DiskFreeMB = int(freeMB)
	}
	if sc, serr := t.client.GetStreamingChannel(ctx, ch1, 1); serr == nil {
		ws.BitrateKbps = sc.BitrateKbps
	}

	devName := t.device.Name
	if devName == "" {
		devName = t.device.Host
	}
	return RecordScheduleInfo{
		Enabled:       track.Enabled,
		Mode:          mode,
		AudioRec:      audioRec,
		RedundancyRec: redundancy,
		PreRecord:     preRec,
		RecordDelay:   delay,
		StreamType:    streamType,
		RecycleRecord: recycle,
		DeviceName:    devName,
		Quota:         quota,
		WorkState:     ws,
		Days:          days,
	}, nil
}

func (t *tiandyAdapter) SetRecordSchedule(ctx context.Context, channel int, req RecordScheduleUpdate) (RecordScheduleInfo, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}
	if req.PreRecord != nil && (*req.PreRecord < 0 || *req.PreRecord > 7) {
		return RecordScheduleInfo{}, fmt.Errorf("preRecord %d out of range [0..7]: %w", *req.PreRecord, ErrInvalidParam)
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
	for _, d := range req.Days {
		if d.Day < 0 || d.Day > 6 {
			return RecordScheduleInfo{}, fmt.Errorf("day %d out of range [0..6]: %w", d.Day, ErrInvalidParam)
		}
	}

	cur, err := t.client.GetRecordTrack(ctx, ch1)
	if err != nil {
		return RecordScheduleInfo{}, wrapTiandyErr("GetRecordTrack", err)
	}

	trackDirty := false
	if req.Mode != nil {
		trackDirty = true
		switch strings.ToLower(strings.TrimSpace(*req.Mode)) {
		case "continuous":
			cur.Enabled = true
			cur.Slots = buildTiandyFullWeekSlots("CMR")
		case "event":
			cur.Enabled = true
			cur.Slots = buildTiandyFullWeekSlots("MOTION")
		case "off":
			cur.Enabled = false
			cur.Slots = nil
		}
	} else if req.Enabled != nil {
		trackDirty = true
		cur.Enabled = *req.Enabled
		if cur.Enabled && len(cur.Slots) == 0 {
			cur.Slots = buildTiandyFullWeekSlots("CMR")
		}
	}
	if len(req.Days) > 0 {
		trackDirty = true
		cur.Enabled = true
		var slots []tiandy.RecordTimeSlot
		for _, d := range req.Days {
			if d.AllDay {
				act := "CMR"
				if d.RecordType != 0 {
					act = "MOTION"
				}
				slots = append(slots, tiandy.RecordTimeSlot{
					DayOfWeek: d.Day + 1, BeginTime: "00:00:00", EndTime: "24:00:00", ActionType: act,
				})
				continue
			}
			for _, seg := range d.Segments {
				act := "CMR"
				if seg.RecordType != 0 {
					act = "MOTION"
				}
				slots = append(slots, tiandy.RecordTimeSlot{
					DayOfWeek:  d.Day + 1,
					BeginTime:  fmt.Sprintf("%02d:%02d:00", seg.StartH, seg.StartM),
					EndTime:    fmt.Sprintf("%02d:%02d:00", seg.StopH, seg.StopM),
					ActionType: act,
				})
			}
		}
		cur.Slots = slots
	}
	if req.StreamType != nil {
		trackDirty = true
		cur.StreamType = *req.StreamType
	}
	if trackDirty {
		if err := t.client.SetRecordTrack(ctx, ch1, cur); err != nil {
			return RecordScheduleInfo{}, wrapTiandyErr("SetRecordTrack", err)
		}
	}

	if req.PreRecord != nil || req.RecordDelay != nil || req.AudioRec != nil || req.RedundancyRec != nil || req.StreamType != nil {
		pa, _ := t.client.GetPreAlarmRecord(ctx, ch1)
		if req.PreRecord != nil {
			pa.PreRecordSeconds = tiandyPreRecordSecondsTable[*req.PreRecord]
		}
		if req.RecordDelay != nil {
			pa.PostRecordSeconds = tiandyPostRecordSecondsTable[*req.RecordDelay]
		}
		if req.AudioRec != nil {
			pa.AudioEnabled = *req.AudioRec
		}
		if req.RedundancyRec != nil {
			pa.Redundancy = *req.RedundancyRec
		}
		if req.StreamType != nil {
			pa.StreamType = *req.StreamType
		}
		if err := t.client.SetPreAlarmRecord(ctx, ch1, pa); err != nil && !errors.Is(err, tiandy.ErrUnsupported) {
			return RecordScheduleInfo{}, wrapTiandyErr("SetPreAlarmRecord", err)
		}
	}

	if req.RecycleRecord != nil {
		if err := t.client.SetStoragePolicy(ctx, *req.RecycleRecord); err != nil && !errors.Is(err, tiandy.ErrUnsupported) {
			return RecordScheduleInfo{}, wrapTiandyErr("SetStoragePolicy", err)
		}
	}
	if req.PicRatio != nil || req.RecRatio != nil {
		q, _ := t.client.GetStorageQuota(ctx)
		if req.PicRatio != nil {
			q.PicRatio = *req.PicRatio
		}
		if req.RecRatio != nil {
			q.RecRatio = *req.RecRatio
		}
		if err := t.client.SetStorageQuota(ctx, q.PicRatio, q.RecRatio); err != nil && !errors.Is(err, tiandy.ErrUnsupported) {
			return RecordScheduleInfo{}, wrapTiandyErr("SetStorageQuota", err)
		}
	}

	return t.GetRecordSchedule(ctx, channel)
}

func buildTiandyFullWeekSlots(action string) []tiandy.RecordTimeSlot {
	slots := make([]tiandy.RecordTimeSlot, 0, 7)
	for d := 1; d <= 7; d++ {
		slots = append(slots, tiandy.RecordTimeSlot{
			DayOfWeek: d, BeginTime: "00:00:00", EndTime: "24:00:00", ActionType: action,
		})
	}
	return slots
}

func (t *tiandyAdapter) SetStorageProperty(ctx context.Context, hdNo int, attr int, recycle *bool) error {
	if hdNo < 0 {
		return fmt.Errorf("hdNo %d must be >= 0: %w", hdNo, ErrInvalidParam)
	}
	var prop string
	switch attr {
	case 0:
		prop = "RW"
	case 1:
		prop = "Redundancy"
	case 2:
		prop = "RO"
	default:
		return fmt.Errorf("attr %d must be 0 (ReadWrite), 1 (Redundant), or 2 (ReadOnly): %w", attr, ErrInvalidParam)
	}
	if err := t.client.SetDiskWorkMode(ctx, strconv.Itoa(hdNo+1), prop); err != nil {
		return wrapTiandyErr("SetDiskWorkMode", err)
	}
	if recycle != nil {
		if err := t.client.SetStoragePolicy(ctx, *recycle); err != nil && !errors.Is(err, tiandy.ErrUnsupported) {
			return wrapTiandyErr("SetStoragePolicy", err)
		}
	}
	return nil
}

func (t *tiandyAdapter) SetStorageWorkMode(ctx context.Context, diskName, workMode string) error {
	diskName = strings.TrimSpace(diskName)
	if diskName == "" {
		return fmt.Errorf("disk name is required: %w", ErrInvalidParam)
	}
	var prop string
	switch strings.ToLower(strings.TrimSpace(workMode)) {
	case "readwrite", "read/write", "rw":
		prop = "RW"
	case "readonly", "read", "ro":
		prop = "RO"
	case "redundant", "redundancy":
		prop = "Redundancy"
	default:
		return fmt.Errorf("invalid workMode %q (want ReadWrite, ReadOnly, or Redundant): %w", workMode, ErrInvalidParam)
	}
	diskID := diskName
	if hdds, err := t.client.GetHDDList(ctx); err == nil {
		for _, h := range hdds {
			if h.ID == diskName || strings.EqualFold(h.Name, diskName) || strings.EqualFold("hdd"+h.ID, diskName) {
				diskID = h.ID
				break
			}
		}
	}
	return wrapTiandyErr("SetDiskWorkMode", t.client.SetDiskWorkMode(ctx, diskID, prop))
}

// ============================================================================
// 3. HikAudioManager
// ============================================================================

func normalizeTiandyAudioCodec(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "G711A", "G.711A", "PCMA", "G711.A":
		return "G.711A"
	case "G711U", "G.711U", "PCMU", "G711.U", "G711", "G.711":
		return "G.711U"
	case "AAC", "MPEG4-GENERIC":
		return "AAC"
	default:
		return strings.TrimSpace(raw)
	}
}

func (t *tiandyAdapter) GetHikAudio(ctx context.Context, channel int) (HikAudioConfig, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	twa, err := t.client.GetTwoWayAudio(ctx, ch1)
	if err != nil {
		return HikAudioConfig{}, wrapTiandyErr("GetTwoWayAudio", err)
	}
	codec := normalizeTiandyAudioCodec(twa.Codec)
	if codec == "" {
		codec = "G.711A"
	}
	supported := make([]string, 0, len(twa.SupportedCodecs))
	for _, c := range twa.SupportedCodecs {
		if nc := normalizeTiandyAudioCodec(c); nc != "" {
			supported = append(supported, nc)
		}
	}
	if len(supported) == 0 {
		supported = append([]string(nil), tiandyDefaultAudioCodecs...)
	}

	mainEn := twa.Enabled
	mainCodec := codec
	subEn := twa.Enabled
	subCodec := codec
	if sc1, e := t.client.GetStreamingChannel(ctx, ch1, 1); e == nil {
		mainEn = sc1.AudioEnabled
		if c := normalizeTiandyAudioCodec(sc1.AudioCodec); c != "" {
			mainCodec = c
		}
	}
	if sc2, e := t.client.GetStreamingChannel(ctx, ch1, 2); e == nil {
		subEn = sc2.AudioEnabled
		if c := normalizeTiandyAudioCodec(sc2.AudioCodec); c != "" {
			subCodec = c
		}
	}

	micType := 0
	inputType := "Mic"
	if strings.EqualFold(twa.InputType, "LineIn") || strings.EqualFold(twa.InputType, "LIN") {
		micType = 1
		inputType = "LineIn"
	}
	nr := twa.NoiseReduce
	return HikAudioConfig{
		Vendor:               "tiandy",
		MainAudioEnabled:     mainEn,
		MainAudioCodec:       mainCodec,
		SubAudioEnabled:      subEn,
		SubAudioCodec:        subCodec,
		MicInputType:         micType,
		MicVolume:            twa.MicVolume,
		NoiseFilter:          twa.NoiseReduce,
		SpeakerVolume:        twa.SpeakerVolume,
		TalkCodec:            codec,
		AlarmSoundMode:       -1,
		SupportedAudioCodecs: supported,
		NoiseReduction:       &nr,
		InputType:            inputType,
	}, nil
}

func (t *tiandyAdapter) SetHikAudio(ctx context.Context, channel int, req HikAudioUpdate) (HikAudioConfig, error) {
	ch1, err := t.channel1(channel)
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
		return HikAudioConfig{}, fmt.Errorf("micInputType %d must be 0 or 1: %w", *req.MicInputType, ErrInvalidParam)
	}

	twa, err := t.client.GetTwoWayAudio(ctx, ch1)
	if err != nil {
		return HikAudioConfig{}, wrapTiandyErr("GetTwoWayAudio", err)
	}
	twaDirty := false
	if req.TalkCodec != nil && strings.TrimSpace(*req.TalkCodec) != "" {
		twa.Codec = normalizeTiandyAudioCodec(*req.TalkCodec)
		twaDirty = true
	} else if req.MainAudioCodec != nil && strings.TrimSpace(*req.MainAudioCodec) != "" {
		twa.Codec = normalizeTiandyAudioCodec(*req.MainAudioCodec)
		twaDirty = true
	}
	if req.InputType != nil {
		switch strings.ToLower(strings.TrimSpace(*req.InputType)) {
		case "mic", "micin":
			twa.InputType = "MicIn"
			twaDirty = true
		case "line", "linein", "lin":
			twa.InputType = "LineIn"
			twaDirty = true
		default:
			return HikAudioConfig{}, fmt.Errorf("inputType %q must be Mic or LineIn: %w", *req.InputType, ErrInvalidParam)
		}
	} else if req.MicInputType != nil {
		if *req.MicInputType == 1 {
			twa.InputType = "LineIn"
		} else {
			twa.InputType = "MicIn"
		}
		twaDirty = true
	}
	if req.MicVolume != nil {
		twa.MicVolume = *req.MicVolume
		twaDirty = true
	}
	if req.SpeakerVolume != nil {
		twa.SpeakerVolume = *req.SpeakerVolume
		twaDirty = true
	}
	if req.NoiseReduction != nil {
		twa.NoiseReduce = *req.NoiseReduction
		twaDirty = true
	} else if req.NoiseFilter != nil {
		twa.NoiseReduce = *req.NoiseFilter
		twaDirty = true
	}
	if twaDirty {
		if err := t.client.SetTwoWayAudio(ctx, ch1, twa); err != nil {
			return HikAudioConfig{}, wrapTiandyErr("SetTwoWayAudio", err)
		}
	}

	if req.MainAudioEnabled != nil || req.MainAudioCodec != nil {
		upd := tiandy.StreamingChannelUpdate{AudioEnabled: req.MainAudioEnabled}
		if req.MainAudioCodec != nil {
			c := normalizeTiandyAudioCodec(*req.MainAudioCodec)
			upd.AudioCodec = &c
		}
		if err := t.client.SetStreamingChannel(ctx, ch1, 1, upd); err != nil {
			return HikAudioConfig{}, wrapTiandyErr("SetStreamingChannel(main audio)", err)
		}
	}
	if req.SubAudioEnabled != nil || req.SubAudioCodec != nil {
		upd := tiandy.StreamingChannelUpdate{AudioEnabled: req.SubAudioEnabled}
		if req.SubAudioCodec != nil {
			c := normalizeTiandyAudioCodec(*req.SubAudioCodec)
			upd.AudioCodec = &c
		}
		if err := t.client.SetStreamingChannel(ctx, ch1, 2, upd); err != nil && !errors.Is(err, tiandy.ErrUnsupported) {
			return HikAudioConfig{}, wrapTiandyErr("SetStreamingChannel(sub audio)", err)
		}
	}

	return t.GetHikAudio(ctx, channel)
}

// ============================================================================
// 4. OSDConfigManager
// ============================================================================

func parseTiandyDateStyleCode(ds string) int {
	low := strings.ToLower(strings.TrimSpace(ds))
	switch {
	case strings.HasPrefix(low, "mm-dd-yyyy"):
		return 1
	case strings.HasPrefix(low, "dd-mm-yyyy"):
		return 4
	case strings.HasPrefix(low, "dd/mm/yyyy"):
		return 5
	case strings.HasPrefix(low, "mm/dd/yyyy"):
		return 6
	case strings.HasPrefix(low, "yyyy/mm/dd"):
		return 7
	default:
		return 0
	}
}

func formatTiandyDateStyle(osdType int) string {
	switch osdType {
	case 1:
		return "MM-DD-YYYY"
	case 4:
		return "DD-MM-YYYY"
	case 5:
		return "DD/MM/YYYY"
	case 6:
		return "MM/DD/YYYY"
	case 7:
		return "YYYY/MM/DD"
	default:
		return "YYYY-MM-DD"
	}
}

func (t *tiandyAdapter) GetOSDConfig(ctx context.Context, channel int) (OSDConfigInfo, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	ov, err := t.client.GetVideoOverlay(ctx, ch1)
	if err != nil {
		return OSDConfigInfo{}, wrapTiandyErr("GetVideoOverlay", err)
	}
	logoCapAllowed := true
	if caps, cerr := t.client.GetAllCapabilities(ctx); cerr == nil {
		if v, ok := caps.Bool("bLogo"); ok && !v {
			logoCapAllowed = false
		}
	}
	logoInfo := LogoOverlayInfo{Supported: false}
	if logoCapAllowed {
		if logo, lerr := t.client.GetLogoOverlay(ctx, ch1); lerr == nil {
			logoInfo = LogoOverlayInfo{
				Supported: true,
				Enabled:   logo.Enabled,
				X:         logo.X,
				Y:         logo.Y,
				Width:     logo.Width,
				Height:    logo.Height,
			}
		}
	}
	hour12 := strings.Contains(strings.ToLower(ov.TimeStyle), "12")
	return OSDConfigInfo{
		ChannelName:  ov.ChannelName,
		ShowName:     ov.NameEnabled,
		NameX:        ov.NameX,
		NameY:        ov.NameY,
		ShowDateTime: ov.TimeEnabled,
		OSDX:         ov.TimeX,
		OSDY:         ov.TimeY,
		OSDType:      parseTiandyDateStyleCode(ov.DateStyle),
		ShowWeek:     ov.DisplayWeek,
		Hour12:       hour12,
		OSDAttrib:    4,
		LogoOverlay:  logoInfo,
		FontSize:     ov.FontSize,
		TimeFormat:   strings.TrimSpace(ov.DateStyle + " " + ov.TimeStyle),
	}, nil
}

func (t *tiandyAdapter) SetOSDConfig(ctx context.Context, channel int, req OSDConfigUpdate) (OSDConfigInfo, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	for _, p := range []struct {
		name string
		val  *int
	}{
		{"nameX", req.NameX}, {"nameY", req.NameY}, {"osdX", req.OSDX}, {"osdY", req.OSDY},
	} {
		if p.val != nil && *p.val < 0 {
			return OSDConfigInfo{}, fmt.Errorf("%s %d must be >= 0: %w", p.name, *p.val, ErrInvalidParam)
		}
	}
	if req.OSDType != nil && (*req.OSDType < 0 || *req.OSDType > 7) {
		return OSDConfigInfo{}, fmt.Errorf("osdType %d out of range [0..7]: %w", *req.OSDType, ErrInvalidParam)
	}
	if req.OSDAttrib != nil && (*req.OSDAttrib < 1 || *req.OSDAttrib > 4) {
		return OSDConfigInfo{}, fmt.Errorf("osdAttrib %d out of range [1..4]: %w", *req.OSDAttrib, ErrInvalidParam)
	}

	ov, err := t.client.GetVideoOverlay(ctx, ch1)
	if err != nil {
		return OSDConfigInfo{}, wrapTiandyErr("GetVideoOverlay", err)
	}
	osdDirty := false
	if req.ChannelName != nil {
		ov.ChannelName = *req.ChannelName
		osdDirty = true
	}
	if req.ShowName != nil {
		ov.NameEnabled = *req.ShowName
		osdDirty = true
	}
	if req.NameX != nil {
		ov.NameX = *req.NameX
		osdDirty = true
	}
	if req.NameY != nil {
		ov.NameY = *req.NameY
		osdDirty = true
	}
	if req.ShowDateTime != nil {
		ov.TimeEnabled = *req.ShowDateTime
		osdDirty = true
	}
	if req.OSDX != nil {
		ov.TimeX = *req.OSDX
		osdDirty = true
	}
	if req.OSDY != nil {
		ov.TimeY = *req.OSDY
		osdDirty = true
	}
	if req.OSDType != nil {
		ov.DateStyle = formatTiandyDateStyle(*req.OSDType)
		osdDirty = true
	}
	if req.ShowWeek != nil {
		ov.DisplayWeek = *req.ShowWeek
		osdDirty = true
	}
	if req.Hour12 != nil {
		if *req.Hour12 {
			ov.TimeStyle = "12hour"
		} else {
			ov.TimeStyle = "24hour"
		}
		osdDirty = true
	}
	if req.FontSize != nil && *req.FontSize > 0 {
		ov.FontSize = *req.FontSize
		osdDirty = true
	}
	if osdDirty {
		if err := t.client.SetVideoOverlay(ctx, ch1, ov); err != nil {
			return OSDConfigInfo{}, wrapTiandyErr("SetVideoOverlay", err)
		}
	}

	if req.LogoOverlayEnabled != nil {
		wantLogo := *req.LogoOverlayEnabled
		curLogo, lerr := t.client.GetLogoOverlay(ctx, ch1)
		wasEnabled := lerr == nil && curLogo.Enabled
		// Only call SetLogoOverlay when the requested logo state actually differs
		// from the camera's current state (or when GET failed and caller explicitly
		// requested enabling the logo).
		needSetLogo := false
		if lerr != nil {
			needSetLogo = wantLogo
		} else if curLogo.Enabled != wantLogo {
			needSetLogo = true
		}
		if needSetLogo {
			curLogo.Enabled = wantLogo
			if err := t.client.SetLogoOverlay(ctx, ch1, curLogo); err != nil {
				// On Tiandy IPCs without logo support (<bLogo>false</bLogo>, e.g. TC-C130N
				// FW NVSS_V26.2) or when no logo bitmap is configured, PUT /Logo returns
				// HTTP 200 statusCode=5 (badXmlFormat -> ErrUnsupported) or ErrInvalidParam.
				// Treat gracefully when logo is disabled/unconfigured or alongside an OSD
				// save rather than aborting the whole OSD update.
				if (errors.Is(err, tiandy.ErrUnsupported) || errors.Is(err, tiandy.ErrInvalidParam)) &&
					(!wantLogo || !wasEnabled || osdDirty) {
					// Graceful no-op so text/datetime OSD save still succeeds.
				} else {
					return OSDConfigInfo{}, wrapTiandyErr("SetLogoOverlay", err)
				}
			}
		}
	}
	return t.GetOSDConfig(ctx, channel)
}

// ============================================================================
// 5. PrivacyMaskManager (4 Zones, 704x576 Canonical <-> 10000x10000 Tiandy)
// ============================================================================

func (t *tiandyAdapter) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	pm, err := t.client.GetPrivacyMask(ctx, ch1)
	if err != nil {
		return PrivacyMaskConfig{}, wrapTiandyErr("GetPrivacyMask", err)
	}
	zones := make([]PrivacyMaskZone, 0, len(pm.Regions))
	for _, r := range pm.Regions {
		if !r.Enabled || r.W <= 0 || r.H <= 0 {
			continue
		}
		x1 := tiandyCoordToCanon(r.X, tiandyCanonCanvasW)
		y1 := tiandyCoordToCanon(r.Y, tiandyCanonCanvasH)
		x2 := tiandyCoordToCanon(r.X+r.W, tiandyCanonCanvasW)
		y2 := tiandyCoordToCanon(r.Y+r.H, tiandyCanonCanvasH)
		w := x2 - x1
		h := y2 - y1
		if w <= 0 {
			w = 1
			if x1+w > tiandyCanonCanvasW {
				x1 = tiandyCanonCanvasW - 1
			}
		}
		if h <= 0 {
			h = 1
			if y1+h > tiandyCanonCanvasH {
				y1 = tiandyCanonCanvasH - 1
			}
		}
		zones = append(zones, PrivacyMaskZone{X: x1, Y: y1, W: w, H: h})
	}
	maxZones := pm.MaxRegions
	if maxZones <= 0 {
		maxZones = tiandyMaxPrivacyZones
	}
	return PrivacyMaskConfig{
		Enabled:  pm.Enabled,
		MaxZones: maxZones,
		CanvasW:  tiandyCanonCanvasW,
		CanvasH:  tiandyCanonCanvasH,
		Zones:    zones,
	}, nil
}

func (t *tiandyAdapter) SetPrivacyMask(ctx context.Context, channel int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	cur, err := t.client.GetPrivacyMask(ctx, ch1)
	if err != nil {
		return PrivacyMaskConfig{}, wrapTiandyErr("GetPrivacyMask", err)
	}
	maxZones := cur.MaxRegions
	if maxZones <= 0 {
		maxZones = tiandyMaxPrivacyZones
	}
	native10000 := false
	if req.Zones != nil {
		if len(*req.Zones) > maxZones {
			return PrivacyMaskConfig{}, fmt.Errorf("too many privacy mask zones (%d > max %d): %w", len(*req.Zones), maxZones, ErrInvalidParam)
		}
		for i, z := range *req.Zones {
			if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 ||
				z.X+z.W > tiandyPrivacyCoordScale || z.Y+z.H > tiandyPrivacyCoordScale {
				return PrivacyMaskConfig{}, fmt.Errorf("invalid privacy mask zone %d (%+v): %w", i, z, ErrInvalidParam)
			}
			if z.X+z.W > tiandyCanonCanvasW || z.Y+z.H > tiandyCanonCanvasH {
				native10000 = true
			}
		}
	}
	enabled := cur.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	nextRegions := cur.Regions
	if req.Zones != nil {
		nextRegions = make([]tiandy.PrivacyMaskRect, 0, len(*req.Zones))
		for i, z := range *req.Zones {
			if native10000 {
				nextRegions = append(nextRegions, tiandy.PrivacyMaskRect{
					ID: i, Enabled: true, X: z.X, Y: z.Y, W: z.W, H: z.H,
				})
				continue
			}
			x1 := canonToTiandyCoord(z.X, tiandyCanonCanvasW)
			y1 := canonToTiandyCoord(z.Y, tiandyCanonCanvasH)
			x2 := canonToTiandyCoord(z.X+z.W, tiandyCanonCanvasW)
			y2 := canonToTiandyCoord(z.Y+z.H, tiandyCanonCanvasH)
			if x2 <= x1 {
				x2 = clampIntRange(x1+1, 1, tiandyPrivacyCoordScale)
			}
			if y2 <= y1 {
				y2 = clampIntRange(y1+1, 1, tiandyPrivacyCoordScale)
			}
			nextRegions = append(nextRegions, tiandy.PrivacyMaskRect{
				ID: i, Enabled: true, X: x1, Y: y1, W: x2 - x1, H: y2 - y1,
			})
		}
	}
	if err := t.client.SetPrivacyMask(ctx, ch1, tiandy.PrivacyMask{
		Enabled:    enabled,
		MaxRegions: maxZones,
		Regions:    nextRegions,
		RawXML:     cur.RawXML,
	}); err != nil {
		return PrivacyMaskConfig{}, wrapTiandyErr("SetPrivacyMask", err)
	}
	return t.GetPrivacyMask(ctx, channel)
}

// ============================================================================
// 6. MotionManager (Native 18x22 Grid + Schedule + VMD Trigger)
// ============================================================================

func (t *tiandyAdapter) GetMotionConfig(ctx context.Context, channel int) (MotionConfigInfo, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	md, err := t.client.GetMotionDetection(ctx, ch1)
	if err != nil {
		return MotionConfigInfo{}, wrapTiandyErr("GetMotionDetection", err)
	}
	grid := md.Grid
	if len(grid) != tiandyCanonMotionRows || (len(grid) > 0 && len(grid[0]) != tiandyCanonMotionCols) {
		grid = scaleTVTMotionGrid(grid, tiandyCanonMotionRows, tiandyCanonMotionCols)
	}
	cellCount := 0
	for _, row := range grid {
		for _, cell := range row {
			if cell {
				cellCount++
			}
		}
	}
	sens := clampIntRange(int(math.Round(float64(md.SensitivityLevel)*5.0/100.0)), 0, 5)

	trig, _ := t.client.GetMotionTrigger(ctx, ch1)
	sched24x7 := false
	if blocks, serr := t.client.GetMotionSchedule(ctx, ch1); serr == nil && len(blocks) >= 7 {
		fullDays := 0
		for _, b := range blocks {
			if strings.HasPrefix(b.BeginTime, "00:00") && (strings.HasPrefix(b.EndTime, "24:00") || strings.HasPrefix(b.EndTime, "23:59")) {
				fullDays++
			}
		}
		sched24x7 = fullDays >= 7
	}
	sup := true
	return MotionConfigInfo{
		Enabled:        md.Enabled,
		Sensitivity:    sens,
		FullScreen:     cellCount == tiandyCanonMotionRows*tiandyCanonMotionCols,
		Grid:           grid,
		CellCount:      cellCount,
		RecordTrigger:  trig.Record,
		NotifyCenter:   trig.NotifyCenter,
		AudibleWarning: trig.AudibleWarning,
		MonitorWarning: trig.MonitorWarning,
		EmailWarning:   trig.Email,
		Schedule24x7:   sched24x7,
		Supported:      &sup,
	}, nil
}

func (t *tiandyAdapter) SetMotionConfig(ctx context.Context, channel int, req MotionConfigUpdate) (MotionConfigInfo, error) {
	ch1, err := t.channel1(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	if req.Sensitivity != nil && (*req.Sensitivity < 0 || *req.Sensitivity > 5) {
		return MotionConfigInfo{}, fmt.Errorf("sensitivity %d out of range [0..5]: %w", *req.Sensitivity, ErrInvalidParam)
	}
	cur, err := t.client.GetMotionDetection(ctx, ch1)
	if err != nil {
		return MotionConfigInfo{}, wrapTiandyErr("GetMotionDetection", err)
	}

	mdDirty := false
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
		mdDirty = true
	}
	if req.Sensitivity != nil {
		cur.SensitivityLevel = clampIntRange(*req.Sensitivity*20, 0, 100)
		mdDirty = true
	}
	switch {
	case req.FullScreen != nil && *req.FullScreen:
		cur.Grid = makeUniformMotionGrid(tiandyCanonMotionRows, tiandyCanonMotionCols, true)
		mdDirty = true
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
		if len(req.Grid) == tiandyCanonMotionRows && cols == tiandyCanonMotionCols {
			cur.Grid = req.Grid
		} else {
			cur.Grid = scaleTVTMotionGrid(req.Grid, tiandyCanonMotionRows, tiandyCanonMotionCols)
		}
		mdDirty = true
	case req.FullScreen != nil && !*req.FullScreen:
		cur.Grid = makeUniformMotionGrid(tiandyCanonMotionRows, tiandyCanonMotionCols, false)
		mdDirty = true
	}
	if mdDirty {
		if err := t.client.SetMotionDetection(ctx, ch1, cur); err != nil {
			return MotionConfigInfo{}, wrapTiandyErr("SetMotionDetection", err)
		}
	}

	if req.RecordTrigger != nil || req.NotifyCenter != nil || req.AudibleWarning != nil || req.MonitorWarning != nil || req.EmailWarning != nil {
		trig, _ := t.client.GetMotionTrigger(ctx, ch1)
		if req.RecordTrigger != nil {
			trig.Record = *req.RecordTrigger
		}
		if req.NotifyCenter != nil {
			trig.NotifyCenter = *req.NotifyCenter
		}
		if req.AudibleWarning != nil {
			trig.AudibleWarning = *req.AudibleWarning
		}
		if req.MonitorWarning != nil {
			trig.MonitorWarning = *req.MonitorWarning
		}
		if req.EmailWarning != nil {
			trig.Email = *req.EmailWarning
		}
		if err := t.client.SetMotionTrigger(ctx, ch1, trig); err != nil {
			return MotionConfigInfo{}, wrapTiandyErr("SetMotionTrigger", err)
		}
	}

	if req.Schedule24x7 != nil {
		var blocks []tiandy.MotionTimeBlock
		if *req.Schedule24x7 {
			for d := 1; d <= 7; d++ {
				blocks = append(blocks, tiandy.MotionTimeBlock{DayOfWeek: d, BeginTime: "00:00:00", EndTime: "24:00:00"})
			}
		}
		if err := t.client.SetMotionSchedule(ctx, ch1, blocks); err != nil {
			return MotionConfigInfo{}, wrapTiandyErr("SetMotionSchedule", err)
		}
	}

	return t.GetMotionConfig(ctx, channel)
}

// ============================================================================
// 7. ExceptionManager (5 Live-Verified Tiandy System Exceptions)
// ============================================================================

var tiandyExcRouteToCanon = map[string]struct {
	key   string
	label string
}{
	"diskfull":   {key: "diskFull", label: "Ổ đầy"},
	"diskerror":  {key: "diskError", label: "Lỗi thẻ nhớ / ổ cứng"},
	"nicbroken":  {key: "nicBroken", label: "Mất kết nối mạng"},
	"ipconflict": {key: "ipConflict", label: "Trùng địa chỉ IP"},
	"illaccess":  {key: "illAccess", label: "Đăng nhập trái phép"},
}

var tiandyCanonToExcRoute = map[string]string{
	"diskFull":   "diskfull",
	"diskError":  "diskerror",
	"nicBroken":  "nicbroken",
	"ipConflict": "ipconflict",
	"illAccess":  "illaccess",
}

func (t *tiandyAdapter) GetExceptions(ctx context.Context) (ExceptionsConfig, error) {
	items, err := t.client.GetAllExceptionTriggers(ctx)
	if err != nil {
		return ExceptionsConfig{}, wrapTiandyErr("GetAllExceptionTriggers", err)
	}
	out := make([]ExceptionItem, 0, len(items))
	for _, it := range items {
		meta := tiandyExcRouteToCanon[strings.ToLower(it.Key)]
		key := meta.key
		if key == "" {
			key = it.Key
		}
		out = append(out, ExceptionItem{
			Key:            key,
			Label:          meta.label,
			MonitorWarning: it.MonitorWarning,
			AudibleWarning: it.AudibleWarning,
			NotifyCenter:   it.NotifyCenter,
			AlarmOut:       it.AlarmOut,
			Email:          it.Email,
		})
	}
	return ExceptionsConfig{Items: out}, nil
}

func (t *tiandyAdapter) SetExceptions(ctx context.Context, req ExceptionsUpdate) (ExceptionsConfig, error) {
	for i, it := range req.Items {
		route, ok := tiandyCanonToExcRoute[strings.TrimSpace(it.Key)]
		if !ok {
			if _, okLow := tiandyExcRouteToCanon[strings.ToLower(strings.TrimSpace(it.Key))]; okLow {
				route = strings.ToLower(strings.TrimSpace(it.Key))
			} else {
				return ExceptionsConfig{}, fmt.Errorf("exceptions item %d unknown key %q: %w", i, it.Key, ErrInvalidParam)
			}
		}
		trig := tiandy.EventTriggerInfo{
			Key:            route,
			Enabled:        it.MonitorWarning || it.AudibleWarning || it.NotifyCenter || it.AlarmOut || it.Email,
			MonitorWarning: it.MonitorWarning,
			AudibleWarning: it.AudibleWarning,
			NotifyCenter:   it.NotifyCenter,
			AlarmOut:       it.AlarmOut,
			Email:          it.Email,
		}
		if err := t.client.SetExceptionTrigger(ctx, route, trig); err != nil {
			return ExceptionsConfig{}, wrapTiandyErr("SetExceptionTrigger("+route+")", err)
		}
	}
	return t.GetExceptions(ctx)
}

// ============================================================================
// 8. EzvizCloudManager (Tiandy P2P / EasyLive via /CGI/System/Platform)
// ============================================================================

func (t *tiandyAdapter) GetEzvizCloud(ctx context.Context) (EzvizCloudInfo, error) {
	plats, _, err := t.client.GetPlatforms(ctx)
	if err != nil {
		return EzvizCloudInfo{}, wrapTiandyErr("GetPlatforms", err)
	}
	var enabled bool
	var domain string
	var status string
	for _, p := range plats {
		if strings.EqualFold(p.Name, "p2p") {
			enabled = p.Enabled
			domain = p.Domain
			status = p.Status
			break
		}
	}
	online := false
	if enabled {
		if ol, _, ierr := t.client.GetInternetStatus(ctx); ierr == nil {
			online = ol
		} else {
			low := strings.ToLower(status)
			online = low == "online" || low == "connected" || low == "ok"
		}
	}
	devStatus := 0
	if online {
		devStatus = 1
	}
	return EzvizCloudInfo{
		Enabled:      enabled,
		Online:       online,
		DevStatus:    devStatus,
		Domain:       domain,
		NetMode:      1,
		HasVerifCode: false,
		CloudType:    "tiandy_p2p",
	}, nil
}

func (t *tiandyAdapter) SetEzvizCloud(ctx context.Context, req EzvizCloudUpdate) (EzvizCloudInfo, error) {
	if req.CloudType != nil {
		ct := strings.ToLower(strings.TrimSpace(*req.CloudType))
		if ct != "" && ct != "tiandy_p2p" {
			return EzvizCloudInfo{}, fmt.Errorf("cloudType %q unsupported on Tiandy (want tiandy_p2p): %w", *req.CloudType, ErrInvalidParam)
		}
	}
	plats, _, err := t.client.GetPlatforms(ctx)
	if err != nil {
		return EzvizCloudInfo{}, wrapTiandyErr("GetPlatforms", err)
	}
	found := false
	for i := range plats {
		if strings.EqualFold(plats[i].Name, "p2p") {
			if req.Enabled != nil {
				plats[i].Enabled = *req.Enabled
			}
			if req.Domain != nil {
				plats[i].Domain = strings.TrimSpace(*req.Domain)
			}
			found = true
			break
		}
	}
	if !found {
		en := req.Enabled != nil && *req.Enabled
		dom := ""
		if req.Domain != nil {
			dom = strings.TrimSpace(*req.Domain)
		}
		plats = append(plats, tiandy.PlatformEntry{Name: "p2p", Enabled: en, Domain: dom})
	}
	if err := t.client.SetPlatforms(ctx, plats); err != nil {
		return EzvizCloudInfo{}, wrapTiandyErr("SetPlatforms(p2p)", err)
	}
	return t.GetEzvizCloud(ctx)
}

// ============================================================================
// 9. NetworkAdvancedManager (AdminAccesses + UPnP + NIC MTU)
// ============================================================================

func (t *tiandyAdapter) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedInfo, error) {
	ports, err := t.client.GetAdminAccesses(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, wrapTiandyErr("GetAdminAccesses", err)
	}
	info := NetworkAdvancedInfo{
		HTTPPort:                   tiandy.DefaultHTTPPort,
		RTSPPort:                   tiandy.DefaultRTSPPort,
		SDKPort:                    tiandy.DefaultSDKPort,
		MTU:                        1500,
		RebootRequiredOnPortChange: true,
	}
	for _, p := range ports {
		en := p.Enabled
		switch strings.ToUpper(strings.TrimSpace(p.Protocol)) {
		case "HTTP":
			if p.PortNo > 0 {
				info.HTTPPort = p.PortNo
			}
			info.WebEnabled = &en
		case "HTTPS":
			if p.PortNo > 0 {
				info.HTTPSPort = p.PortNo
			}
			info.HTTPSEnabled = &en
		case "RTSP":
			if p.PortNo > 0 {
				info.RTSPPort = p.PortNo
			}
			info.RTSPEnabled = &en
		case "DATA_PORT", "SDK", "DEV_MANAGE":
			if p.PortNo > 0 {
				info.SDKPort = p.PortNo
				info.DVRIPPort = p.PortNo
			}
		}
	}
	if upnp, uerr := t.client.GetUPnP(ctx); uerr == nil {
		info.UPnPEnabled = upnp.Enabled
		info.NATEnabled = upnp.Enabled
		if mappings, merr := t.client.GetUPnPPortsStatus(ctx); merr == nil {
			for _, m := range mappings {
				info.UPnPMappings = append(info.UPnPMappings, UPnPPortMapping{
					ServiceName: m.Name,
					Protocol:    m.Protocol,
					InnerPort:   m.InternalPort,
					OuterPort:   m.ExternalPort,
					Status:      m.Status,
				})
				low := strings.ToLower(m.Status)
				if low == "valid" || low == "active" || low == "ok" || low == "mapped" {
					info.UPnPWorking = true
					if info.UPnPOuterIP == "" && m.ExternalIP != "" {
						info.UPnPOuterIP = m.ExternalIP
					}
				}
			}
		}
	}
	if ni, nerr := t.client.GetNetworkInterface(ctx, 1); nerr == nil {
		info.DefaultInterface = "eth0"
		if ni.MTU > 0 {
			info.MTU = ni.MTU
		}
		info.UPnPInnerIP = ni.IPAddress
	}
	return info, nil
}

func (t *tiandyAdapter) SetNetworkAdvanced(ctx context.Context, req NetworkAdvancedUpdate) (NetworkAdvancedInfo, bool, error) {
	checkPort := func(name string, p *int) error {
		if p != nil && (*p < 1 || *p > 65535) {
			return fmt.Errorf("%s %d must be 1..65535: %w", name, *p, ErrInvalidParam)
		}
		return nil
	}
	for _, chk := range []struct {
		name string
		val  *int
	}{
		{"rtspPort", req.RTSPPort},
		{"httpPort", req.HTTPPort},
		{"httpsPort", req.HTTPSPort},
		{"sdkPort", req.SDKPort},
		{"dvripPort", req.DVRIPPort},
	} {
		if err := checkPort(chk.name, chk.val); err != nil {
			return NetworkAdvancedInfo{}, false, err
		}
	}
	if req.MTU != nil && (*req.MTU < 576 || *req.MTU > 9000) {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("mtu %d must be 576..9000: %w", *req.MTU, ErrInvalidParam)
	}

	rebootRecommended := false
	sdkPort := req.SDKPort
	if sdkPort == nil {
		sdkPort = req.DVRIPPort
	}

	if req.HTTPPort != nil || req.HTTPSPort != nil || req.RTSPPort != nil || sdkPort != nil ||
		req.WebEnabled != nil || req.HTTPSEnabled != nil || req.RTSPEnabled != nil {
		ports, err := t.client.GetAdminAccesses(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, false, wrapTiandyErr("GetAdminAccesses", err)
		}
		for i := range ports {
			switch strings.ToUpper(strings.TrimSpace(ports[i].Protocol)) {
			case "HTTP":
				if req.HTTPPort != nil && *req.HTTPPort != ports[i].PortNo {
					ports[i].PortNo = *req.HTTPPort
					rebootRecommended = true
				}
				if req.WebEnabled != nil {
					ports[i].Enabled = *req.WebEnabled
				}
			case "HTTPS":
				if req.HTTPSPort != nil && *req.HTTPSPort != ports[i].PortNo {
					ports[i].PortNo = *req.HTTPSPort
					rebootRecommended = true
				}
				if req.HTTPSEnabled != nil {
					ports[i].Enabled = *req.HTTPSEnabled
				}
			case "RTSP":
				if req.RTSPPort != nil && *req.RTSPPort != ports[i].PortNo {
					ports[i].PortNo = *req.RTSPPort
					rebootRecommended = true
				}
				if req.RTSPEnabled != nil {
					ports[i].Enabled = *req.RTSPEnabled
				}
			case "DATA_PORT", "SDK":
				if sdkPort != nil && *sdkPort != ports[i].PortNo {
					ports[i].PortNo = *sdkPort
					rebootRecommended = true
				}
			}
		}
		if err := t.client.SetAdminAccesses(ctx, ports); err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapTiandyErr("SetAdminAccesses", err)
		}
	}

	if req.UPnPEnabled != nil || req.NATEnabled != nil {
		en := false
		if req.UPnPEnabled != nil {
			en = *req.UPnPEnabled
		} else if req.NATEnabled != nil {
			en = *req.NATEnabled
		}
		if err := t.client.SetUPnP(ctx, en); err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapTiandyErr("SetUPnP", err)
		}
	}

	if req.MTU != nil {
		ni, err := t.client.GetNetworkInterface(ctx, 1)
		if err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapTiandyErr("GetNetworkInterface", err)
		}
		ni.MTU = *req.MTU
		if err := t.client.SetNetworkInterface(ctx, 1, ni); err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapTiandyErr("SetNetworkInterface(MTU)", err)
		}
	}

	info, err := t.GetNetworkAdvanced(ctx)
	return info, rebootRecommended, err
}

// ============================================================================
// 10. SecurityManager (ProtocolAuthType, IPFilter, TelnetCtrl, Platform)
// ============================================================================

func tiandyWebAuthToCode(auth string) int {
	switch strings.ToLower(strings.TrimSpace(auth)) {
	case "none", "off", "0":
		return 0
	case "basic", "2":
		return 2
	default:
		return 1 // digest
	}
}

func tiandyCodeToWebAuth(code int) string {
	switch code {
	case 0:
		return "none"
	case 2:
		return "basic"
	default:
		return "digest"
	}
}

func tiandyRTSPAuthToCode(auth string) int {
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

func tiandyCodeToRTSPAuth(code int) string {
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

func (t *tiandyAdapter) GetSecurityConfig(ctx context.Context) (SecurityConfigInfo, error) {
	di, err := t.client.GetDeviceInfo(ctx)
	if err != nil {
		return SecurityConfigInfo{}, wrapTiandyErr("GetDeviceInfo", err)
	}
	sshSup := false
	info := SecurityConfigInfo{
		DeviceName:   di.DeviceName,
		SSHSupported: &sshSup,
	}
	if info.DeviceName == "" {
		info.DeviceName = di.Model
	}
	if pa, err := t.client.GetProtocolAuthType(ctx); err == nil {
		info.WebAuth = tiandyWebAuthToCode(pa.HTTP)
		info.RTSPAuth = tiandyRTSPAuthToCode(pa.RTSP)
	}
	if ipf, err := t.client.GetIPFilter(ctx); err == nil {
		en := ipf.Enabled
		info.AccessFilterEnabled = &en
		info.AccessFilterType = ipf.PermissionType
	}
	if tel, err := t.client.GetTelnetCtrl(ctx); err == nil {
		info.TelnetEnabled = tel
	}
	if plats, _, err := t.client.GetPlatforms(ctx); err == nil {
		for _, p := range plats {
			en := p.Enabled
			switch strings.ToLower(strings.TrimSpace(p.Name)) {
			case "onvif":
				info.ONVIFEnabled = &en
			case "cgi":
				info.CGIEnabled = &en
			}
		}
	}
	if pol, err := t.client.GetStoragePolicy(ctx); err == nil {
		info.RecycleRecord = pol.Overwrite
	}
	return info, nil
}

func (t *tiandyAdapter) SetSecurityConfig(ctx context.Context, req SecurityConfigUpdate) (SecurityConfigInfo, error) {
	if req.WebAuth != nil && (*req.WebAuth < 0 || *req.WebAuth > 2) {
		return SecurityConfigInfo{}, fmt.Errorf("webAuth %d out of range [0..2]: %w", *req.WebAuth, ErrInvalidParam)
	}
	if req.RTSPAuth != nil && (*req.RTSPAuth < 0 || *req.RTSPAuth > 3) {
		return SecurityConfigInfo{}, fmt.Errorf("rtspAuth %d out of range [0..3]: %w", *req.RTSPAuth, ErrInvalidParam)
	}
	if req.SSHEnabled != nil && *req.SSHEnabled {
		// Live-verified on Tiandy TC-C130N (FW NVSS_V26.2) and TC-C14XN (FW NVSS_V26.1):
		// Tiandy IPC firmware does not ship an SSH daemon (port 22) or any SSH CGI/ISAPI/NVSS
		// control (/CGI/System/SSHCtrl, /ISAPI/Security/SSH all return statusCode=4 notSupport).
		// Reject explicit SSH enable honestly instead of silently returning sshEnabled=false.
		return SecurityConfigInfo{}, fmt.Errorf("camera Tiandy (firmware NVSS) không hỗ trợ dịch vụ SSH: %w", ErrUnsupported)
	}
	if req.WebAuth != nil || req.RTSPAuth != nil {
		pa, err := t.client.GetProtocolAuthType(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapTiandyErr("GetProtocolAuthType", err)
		}
		authDirty := false
		if req.WebAuth != nil {
			wantHTTP := tiandyCodeToWebAuth(*req.WebAuth)
			if !strings.EqualFold(strings.TrimSpace(pa.HTTP), wantHTTP) {
				pa.HTTP = wantHTTP
				authDirty = true
			}
		}
		if req.RTSPAuth != nil {
			wantRTSP := tiandyCodeToRTSPAuth(*req.RTSPAuth)
			if !strings.EqualFold(strings.TrimSpace(pa.RTSP), wantRTSP) {
				pa.RTSP = wantRTSP
				authDirty = true
			}
		}
		if authDirty {
			if err := t.client.SetProtocolAuthType(ctx, pa); err != nil {
				return SecurityConfigInfo{}, wrapTiandyErr("SetProtocolAuthType", err)
			}
		}
	}
	if req.AccessFilterEnabled != nil {
		ipf, err := t.client.GetIPFilter(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapTiandyErr("GetIPFilter", err)
		}
		if ipf.Enabled != *req.AccessFilterEnabled {
			ipf.Enabled = *req.AccessFilterEnabled
			if !ipf.Enabled {
				ipf.PermissionType = "unset"
			} else if ipf.PermissionType == "" || strings.EqualFold(ipf.PermissionType, "unset") {
				if len(ipf.Addresses) == 0 {
					ipf.PermissionType = "deny"
				} else {
					ipf.PermissionType = "allow"
				}
			}
			if err := t.client.SetIPFilter(ctx, ipf); err != nil {
				return SecurityConfigInfo{}, wrapTiandyErr("SetIPFilter", err)
			}
		}
	}
	if req.TelnetEnabled != nil {
		wantTelnet := *req.TelnetEnabled
		curTelnet, curErr := t.client.GetTelnetCtrl(ctx)
		if curErr != nil || curTelnet != wantTelnet {
			if err := t.client.SetTelnetCtrl(ctx, wantTelnet); err != nil {
				return SecurityConfigInfo{}, wrapTiandyErr("SetTelnetCtrl", err)
			}
			// Read-back verify: hardened Tiandy NVSS_V26.1/V26.2 IPC firmwares reply
			// HTTP 200 statusCode=1 OK to PUT /CGI/System/TelnetCtrl while leaving
			// <enable>false</enable> and port 23 closed. Surface that honestly!
			if afterTelnet, rerr := t.client.GetTelnetCtrl(ctx); rerr == nil && afterTelnet != wantTelnet {
				return SecurityConfigInfo{}, fmt.Errorf("firmware Tiandy đã khóa dịch vụ Telnet (không thể chuyển sang %v): %w", wantTelnet, ErrUnsupported)
			}
		}
	}
	if req.ONVIFEnabled != nil || req.CGIEnabled != nil {
		plats, _, err := t.client.GetPlatforms(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapTiandyErr("GetPlatforms", err)
		}
		platDirty := false
		for i := range plats {
			switch strings.ToLower(strings.TrimSpace(plats[i].Name)) {
			case "onvif":
				if req.ONVIFEnabled != nil && plats[i].Enabled != *req.ONVIFEnabled {
					plats[i].Enabled = *req.ONVIFEnabled
					platDirty = true
				}
			case "cgi":
				if req.CGIEnabled != nil && plats[i].Enabled != *req.CGIEnabled {
					plats[i].Enabled = *req.CGIEnabled
					platDirty = true
				}
			}
		}
		if platDirty {
			if err := t.client.SetPlatforms(ctx, plats); err != nil {
				return SecurityConfigInfo{}, wrapTiandyErr("SetPlatforms", err)
			}
		}
	}
	if req.RecycleRecord != nil {
		if err := t.client.SetStoragePolicy(ctx, *req.RecycleRecord); err != nil && !errors.Is(err, tiandy.ErrUnsupported) {
			return SecurityConfigInfo{}, wrapTiandyErr("SetStoragePolicy", err)
		}
	}
	return t.GetSecurityConfig(ctx)
}

// ============================================================================
// 11. ZoneDSTManager
// ============================================================================

func parseTiandyDSTRulePoint(spec string) *DSTTimePointInfo {
	spec = strings.TrimSpace(spec)
	if !strings.HasPrefix(spec, "M") && !strings.HasPrefix(spec, "m") {
		return nil
	}
	datePart, timePart, hasTime := strings.Cut(spec[1:], "/")
	nums := strings.Split(datePart, ".")
	if len(nums) != 3 {
		return nil
	}
	mo, e1 := strconv.Atoi(nums[0])
	wk, e2 := strconv.Atoi(nums[1])
	dy, e3 := strconv.Atoi(nums[2])
	if e1 != nil || e2 != nil || e3 != nil || mo < 1 || mo > 12 || wk < 1 || wk > 5 || dy < 0 || dy > 6 {
		return nil
	}
	hr, mn := 2, 0
	if hasTime {
		tp := strings.Split(strings.TrimSpace(timePart), ":")
		if h, err := strconv.Atoi(tp[0]); err == nil && h >= 0 && h <= 23 {
			hr = h
		}
		if len(tp) >= 2 {
			if m, err := strconv.Atoi(tp[1]); err == nil && m >= 0 && m <= 59 {
				mn = m
			}
		}
	}
	if wk > 4 {
		wk = 4
	}
	return &DSTTimePointInfo{Month: mo - 1, WeekNo: wk, WeekDate: dy, Hour: hr, Minute: mn}
}

func formatTiandyDSTRulePoint(p *DSTTimePointInfo, def string) string {
	if p == nil {
		return def
	}
	return fmt.Sprintf("M%d.%d.%d/%02d:%02d:00",
		clampIntRange(p.Month+1, 1, 12),
		clampIntRange(p.WeekNo, 1, 5),
		clampIntRange(p.WeekDate, 0, 6),
		clampIntRange(p.Hour, 0, 23),
		clampIntRange(p.Minute, 0, 59),
	)
}

func (t *tiandyAdapter) GetZoneAndDST(ctx context.Context) (ZoneAndDSTInfo, error) {
	tm, err := t.client.GetTime(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapTiandyErr("GetTime", err)
	}
	offMin, dstEn, dstBias, begSpec, endSpec, _ := tiandy.ParseTiandyTimeZone(tm.TimeZone)
	return ZoneAndDSTInfo{
		TimezoneIndex: offMin / 60,
		DSTEnabled:    dstEn,
		DSTBiasMin:    dstBias,
		BeginPoint:    parseTiandyDSTRulePoint(begSpec),
		EndPoint:      parseTiandyDSTRulePoint(endSpec),
	}, nil
}

func (t *tiandyAdapter) SetZoneAndDST(ctx context.Context, req ZoneAndDSTUpdate) (ZoneAndDSTInfo, error) {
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

	cur, err := t.client.GetTime(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapTiandyErr("GetTime", err)
	}
	offMin, dstEn, dstBias, begSpec, endSpec, _ := tiandy.ParseTiandyTimeZone(cur.TimeZone)
	if req.TimezoneIndex != nil {
		offMin = *req.TimezoneIndex * 60
	}
	if req.DSTEnabled != nil {
		dstEn = *req.DSTEnabled
	}
	if req.DSTBiasMin != nil {
		dstBias = *req.DSTBiasMin
	}
	if req.BeginPoint != nil {
		begSpec = formatTiandyDSTRulePoint(req.BeginPoint, "M3.2.0/02:00:00")
	}
	if req.EndPoint != nil {
		endSpec = formatTiandyDSTRulePoint(req.EndPoint, "M11.1.0/02:00:00")
	}
	cur.TimeZone = tiandy.FormatTiandyTimeZone(offMin, dstEn, dstBias, begSpec, endSpec)
	if err := t.client.SetTime(ctx, cur); err != nil {
		return ZoneAndDSTInfo{}, wrapTiandyErr("SetTime(ZoneDST)", err)
	}
	return t.GetZoneAndDST(ctx)
}

// ============================================================================
// 12. CapabilitiesManager
// ============================================================================

func (t *tiandyAdapter) GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error) {
	allCaps, err := t.client.GetAllCapabilities(ctx)
	if err != nil {
		if errors.Is(err, tiandy.ErrAuthFailed) || errors.Is(err, tiandy.ErrAccountLocked) {
			return DeviceCapabilitiesInfo{}, wrapTiandyErr("GetAllCapabilities", err)
		}
		allCaps = tiandy.AllCapabilities{Flags: map[string]string{}}
	}
	basic, _ := t.client.GetBasicCapabilities(ctx)

	info := DeviceCapabilitiesInfo{
		Vendor:                    "tiandy",
		Resolutions:               []string{},
		VideoCodecs:               []string{},
		AudioCodecs:               []string{},
		VoiceTalkCodecs:           []string{},
		HasWDR:                    true,
		HasHLC:                    true,
		HasSmartIR:                true,
		HasPrivacyMask:            true,
		HasLogoOverlay:            true,
		ShowStringNumber:          5,
		PTZSupported:              allCaps.HasPTZ(),
		MaxPresets:                256,
		MaxPTZSpeed:               8,
		EventTypes:                []string{"MotionDetect", "DiskFull", "DiskError", "NicBroken", "IPConflict", "IllegalAccess"},
		SupportsDeterrenceLight:   allCaps.HasWhiteLight(),
		SupportsDeterrenceSpeaker: allCaps.HasLoudSpeaker(),
		SupportsImouSmartTrack:    allCaps.HasSmartTrack(),
		SupportsImouLensMask:      false,
		SupportsNVRChannels:       t.device.IsNVR || allCaps.IsDigitalNVR() || basic.DigitalChannelNum > 0,
		SupportsAuditLogs:         true,
		SupportsUsersSessions:     true,
		SupportsSecurity:          true,
		SupportsExceptions:        true,
	}

	if dcap, derr := t.client.GetDynamicCap(ctx, 1); derr == nil && len(dcap) > 0 {
		seenRes := map[string]bool{}
		seenCodec := map[string]bool{}
		for _, r := range dcap {
			dim := fmt.Sprintf("%dx%d", r.Width, r.Height)
			if !seenRes[dim] {
				seenRes[dim] = true
				info.Resolutions = append(info.Resolutions, dim)
			}
			for _, c := range r.Codecs {
				nc := normalizeTiandyCodec(c)
				if nc != "" && !seenCodec[nc] {
					seenCodec[nc] = true
					info.VideoCodecs = append(info.VideoCodecs, nc)
				}
			}
		}
	}
	if len(info.VideoCodecs) == 0 {
		if sc, serr := t.client.GetStreamingChannel(ctx, 1, 1); serr == nil {
			seenCodec := map[string]bool{}
			for _, c := range sc.CodecOptions {
				nc := normalizeTiandyCodec(c)
				if nc != "" && !seenCodec[nc] {
					seenCodec[nc] = true
					info.VideoCodecs = append(info.VideoCodecs, nc)
				}
			}
		}
	}
	if len(info.VideoCodecs) == 0 {
		info.VideoCodecs = []string{"H.265", "H.264"}
	}

	if twa, aerr := t.client.GetTwoWayAudio(ctx, 1); aerr == nil {
		for _, c := range twa.SupportedCodecs {
			info.AudioCodecs = append(info.AudioCodecs, normalizeTiandyAudioCodec(c))
		}
	}
	if len(info.AudioCodecs) == 0 {
		info.AudioCodecs = append([]string(nil), tiandyDefaultAudioCodecs...)
	}
	info.VoiceTalkCodecs = append([]string(nil), info.AudioCodecs...)

	if smart, serr := t.client.GetSmartCapabilities(ctx, 1); serr == nil {
		if smart.HumanDetect || smart.LineDetection || smart.FieldDetection {
			info.SupportsSMD = true
			if smart.HumanDetect {
				info.EventTypes = append(info.EventTypes, "HumanDetect")
			}
			if smart.LineDetection {
				info.EventTypes = append(info.EventTypes, "LineDetection")
			}
			if smart.FieldDetection {
				info.EventTypes = append(info.EventTypes, "FieldDetection")
			}
		}
	}
	if hdds, herr := t.client.GetHDDList(ctx); herr == nil && len(hdds) > 0 {
		info.SupportsSMART = true
		info.SupportsRecordSchedule = true
	}
	if q, qerr := t.client.GetStorageQuota(ctx); qerr == nil && q.Supported {
		info.QuotaRatioSupported = true
	}

	return info, nil
}
