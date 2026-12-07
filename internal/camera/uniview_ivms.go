package camera

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
)

// Compile-time interface conformance checks for all 12 shared iVMS/SmartPSS
// interfaces from camera_ivms_types.go on *univiewCamera.
var (
	_ RecordScheduleManager  = (*univiewCamera)(nil)
	_ StorageWorkModeManager = (*univiewCamera)(nil)
	_ HikAudioManager        = (*univiewCamera)(nil)
	_ OSDConfigManager       = (*univiewCamera)(nil)
	_ PrivacyMaskManager     = (*univiewCamera)(nil)
	_ MotionManager          = (*univiewCamera)(nil)
	_ ExceptionManager       = (*univiewCamera)(nil)
	_ EzvizCloudManager      = (*univiewCamera)(nil)
	_ NetworkAdvancedManager = (*univiewCamera)(nil)
	_ SecurityManager        = (*univiewCamera)(nil)
	_ ZoneDSTManager         = (*univiewCamera)(nil)
	_ CapabilitiesManager    = (*univiewCamera)(nil)
)

const (
	univiewCanonCanvasW    = 704
	univiewCanonCanvasH    = 576
	univiewCoordScale      = 10000
	univiewCanonMotionRows = 18
	univiewCanonMotionCols = 22
	univiewMaxPrivacyZones = 4
)

var univiewDefaultAudioCodecs = []string{"G.711U", "G.711A", "AAC"}

func univiewCoordToCanonX(v int) int {
	return clampIntRange(int(math.Round(float64(v)*float64(univiewCanonCanvasW)/float64(univiewCoordScale))), 0, univiewCanonCanvasW)
}

func univiewCoordToCanonY(v int) int {
	return clampIntRange(int(math.Round(float64(v)*float64(univiewCanonCanvasH)/float64(univiewCoordScale))), 0, univiewCanonCanvasH)
}

func canonXToUniviewCoord(v int) int {
	return clampIntRange(int(math.Round(float64(v)*float64(univiewCoordScale)/float64(univiewCanonCanvasW))), 0, univiewCoordScale)
}

func canonYToUniviewCoord(v int) int {
	return clampIntRange(int(math.Round(float64(v)*float64(univiewCoordScale)/float64(univiewCanonCanvasH))), 0, univiewCoordScale)
}

// ============================================================================
// 1. RecordScheduleManager & 2. StorageWorkModeManager
// ============================================================================

func isUniviewFullDaySeg(seg RecordSegmentInfo) bool {
	return seg.StartH == 0 && seg.StartM == 0 && (seg.StopH == 24 || (seg.StopH == 23 && seg.StopM == 59))
}

func (u *univiewCamera) GetRecordSchedule(ctx context.Context, channel int) (RecordScheduleInfo, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return RecordScheduleInfo{}, err
	}
	sched, err := u.client.GetRecordSchedule(ctx, ch)
	if err != nil {
		return RecordScheduleInfo{}, wrapUniviewErr("GetRecordSchedule", err)
	}

	days := make([]RecordDayInfo, 7)
	allCont, allEvent, anyActive := true, true, false
	for d := 0; d < 7; d++ {
		days[d] = RecordDayInfo{Day: d, Segments: []RecordSegmentInfo{}}
		if d < len(sched.Days) {
			for _, seg := range sched.Days[d].Segments {
				rs := RecordSegmentInfo{
					StartH:     seg.StartH,
					StartM:     seg.StartM,
					StopH:      seg.StopH,
					StopM:      seg.StopM,
					RecordType: seg.RecordType,
				}
				days[d].Segments = append(days[d].Segments, rs)
				anyActive = true
				if isUniviewFullDaySeg(rs) {
					days[d].AllDay = true
					days[d].RecordType = rs.RecordType
				}
			}
		}
		hasC, hasE := false, false
		for _, seg := range days[d].Segments {
			if isUniviewFullDaySeg(seg) {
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

	mode := "off"
	enabled := sched.Enabled && anyActive
	switch {
	case !enabled:
		mode = "off"
	case allCont:
		mode = "continuous"
	case allEvent:
		mode = "event"
	default:
		mode = "custom"
	}

	ws := RecordWorkStateInfo{
		Recording: enabled,
		SignalOK:  true,
	}
	if si, serr := u.client.GetStreamInfo(ctx, ch, StreamMain); serr == nil {
		ws.BitrateKbps = si.BitRate
	}
	if devs, serr := u.client.GetStorageInfo(ctx); serr == nil && len(devs) > 0 {
		var totalBytes, usedBytes int64
		hasErr := false
		for _, sd := range devs {
			if strings.Contains(strings.ToLower(sd.State), "error") {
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

	devName := u.device.Name
	if devName == "" {
		devName = u.device.Host
	}
	return RecordScheduleInfo{
		Enabled:       enabled,
		Mode:          mode,
		AudioRec:      sched.AudioRec,
		RedundancyRec: sched.RedundancyRec,
		PreRecord:     sched.PreRecord,
		RecordDelay:   sched.RecordDelay,
		StreamType:    sched.StreamType,
		RecycleRecord: sched.RecycleRecord,
		DeviceName:    devName,
		Quota:         RecordQuotaInfo{Supported: false},
		WorkState:     ws,
		Days:          days,
		PacketLength:  sched.PacketLength,
	}, nil
}

func (u *univiewCamera) SetRecordSchedule(ctx context.Context, channel int, req RecordScheduleUpdate) (RecordScheduleInfo, error) {
	ch, err := u.univiewChannel(channel)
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

	cur, err := u.client.GetRecordSchedule(ctx, ch)
	if err != nil {
		return RecordScheduleInfo{}, wrapUniviewErr("GetRecordSchedule", err)
	}
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
	}
	if req.AudioRec != nil {
		cur.AudioRec = *req.AudioRec
	}
	if req.RedundancyRec != nil {
		cur.RedundancyRec = *req.RedundancyRec
	}
	if req.PreRecord != nil {
		cur.PreRecord = *req.PreRecord
	}
	if req.RecordDelay != nil {
		cur.RecordDelay = *req.RecordDelay
	}
	if req.StreamType != nil {
		cur.StreamType = *req.StreamType
	}
	if req.RecycleRecord != nil {
		cur.RecycleRecord = *req.RecycleRecord
	}
	if req.PacketLength != nil {
		cur.PacketLength = *req.PacketLength
	}
	if req.Mode != nil {
		switch strings.ToLower(strings.TrimSpace(*req.Mode)) {
		case "continuous":
			cur.Enabled = true
			cur.Days = make([]uniview.RecordScheduleDay, 7)
			for d := 0; d < 7; d++ {
				cur.Days[d] = uniview.RecordScheduleDay{
					Day:      d,
					Segments: []uniview.RecordScheduleSegment{{StartH: 0, StartM: 0, StopH: 24, StopM: 0, RecordType: 0}},
				}
			}
		case "event":
			cur.Enabled = true
			cur.Days = make([]uniview.RecordScheduleDay, 7)
			for d := 0; d < 7; d++ {
				cur.Days[d] = uniview.RecordScheduleDay{
					Day:      d,
					Segments: []uniview.RecordScheduleSegment{{StartH: 0, StartM: 0, StopH: 24, StopM: 0, RecordType: 1}},
				}
			}
		case "off":
			cur.Enabled = false
			cur.Days = make([]uniview.RecordScheduleDay, 7)
			for d := 0; d < 7; d++ {
				cur.Days[d] = uniview.RecordScheduleDay{Day: d}
			}
		}
	}
	if len(req.Days) > 0 {
		if len(cur.Days) < 7 {
			cur.Days = make([]uniview.RecordScheduleDay, 7)
			for d := 0; d < 7; d++ {
				cur.Days[d].Day = d
			}
		}
		for _, d := range req.Days {
			var segs []uniview.RecordScheduleSegment
			if d.AllDay {
				segs = []uniview.RecordScheduleSegment{{StartH: 0, StartM: 0, StopH: 24, StopM: 0, RecordType: d.RecordType}}
			} else {
				for _, s := range d.Segments {
					segs = append(segs, uniview.RecordScheduleSegment{
						StartH: s.StartH, StartM: s.StartM, StopH: s.StopH, StopM: s.StopM, RecordType: s.RecordType,
					})
				}
			}
			cur.Days[d.Day] = uniview.RecordScheduleDay{Day: d.Day, Segments: segs}
		}
	}
	if err := u.client.SetRecordSchedule(ctx, ch, cur); err != nil {
		return RecordScheduleInfo{}, wrapUniviewErr("SetRecordSchedule", err)
	}
	return u.GetRecordSchedule(ctx, channel)
}

func (u *univiewCamera) SetStorageProperty(ctx context.Context, hdNo int, attr int, recycle *bool) error {
	if hdNo < 0 {
		return fmt.Errorf("hdNo %d must be >= 0: %w", hdNo, ErrInvalidParam)
	}
	// camera attr: 0=ReadWrite, 1=Redundant, 2=ReadOnly -> Uniview Property: 0=RW, 1=RO, 2=Redundant
	var prop int
	switch attr {
	case 0:
		prop = 0
	case 1:
		prop = 2
	case 2:
		prop = 1
	default:
		return fmt.Errorf("attr %d must be 0 (ReadWrite), 1 (Redundant), or 2 (ReadOnly): %w", attr, ErrInvalidParam)
	}
	cts, err := u.client.GetStorageContainers(ctx)
	if err != nil {
		return wrapUniviewErr("GetStorageContainers", err)
	}
	containerID := hdNo + 1
	if len(cts) > 0 {
		if hdNo < len(cts) {
			containerID = cts[hdNo].ID
		} else {
			containerID = cts[0].ID
		}
	}
	return wrapUniviewErr("SetStorageContainerProperty", u.client.SetStorageContainerProperty(ctx, containerID, prop, recycle))
}

func (u *univiewCamera) SetStorageWorkMode(ctx context.Context, diskName, workMode string) error {
	diskName = strings.TrimSpace(diskName)
	if diskName == "" {
		return fmt.Errorf("disk name is required: %w", ErrInvalidParam)
	}
	var prop int
	switch strings.ToLower(strings.TrimSpace(workMode)) {
	case "readwrite", "read/write", "rw":
		prop = 0
	case "readonly", "read", "ro":
		prop = 1
	case "redundant", "redundancy":
		prop = 2
	default:
		return fmt.Errorf("invalid workMode %q (want ReadWrite, ReadOnly, or Redundant): %w", workMode, ErrInvalidParam)
	}
	cts, err := u.client.GetStorageContainers(ctx)
	if err != nil {
		return wrapUniviewErr("GetStorageContainers", err)
	}
	containerID := 0
	if n, nerr := strconv.Atoi(diskName); nerr == nil && n > 0 {
		containerID = n
	}
	for _, ct := range cts {
		if strings.EqualFold(ct.Name, diskName) || strconv.Itoa(ct.ID) == diskName {
			containerID = ct.ID
			break
		}
	}
	if containerID <= 0 {
		return fmt.Errorf("storage container %q not found: %w", diskName, ErrInvalidParam)
	}
	return wrapUniviewErr("SetStorageContainerProperty", u.client.SetStorageContainerProperty(ctx, containerID, prop, nil))
}

// ============================================================================
// 3. HikAudioManager (Media/Audio/Streams/0 + Audio/Input + Audio/Output)
// ============================================================================

func (u *univiewCamera) GetHikAudio(ctx context.Context, channel int) (HikAudioConfig, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return HikAudioConfig{}, err
	}
	aud, err := u.client.GetAudioStream(ctx, ch)
	if err != nil {
		return HikAudioConfig{}, wrapUniviewErr("GetAudioStream", err)
	}
	cfg := HikAudioConfig{
		Vendor:               "uniview",
		MainAudioEnabled:     aud.Enabled,
		MainAudioCodec:       aud.EncodeFormat,
		SubAudioEnabled:      aud.Enabled,
		SubAudioCodec:        aud.EncodeFormat,
		TalkCodec:            aud.EncodeFormat,
		AlarmSoundMode:       -1,
		SupportedAudioCodecs: append([]string(nil), univiewDefaultAudioCodecs...),
		InputType:            "Mic",
	}
	if inCfg, ierr := u.client.GetAudioInput(ctx, ch); ierr == nil {
		cfg.MicVolume = inCfg.InputGain
		cfg.NoiseFilter = inCfg.NoiseSuppression
		nr := inCfg.NoiseSuppression
		cfg.NoiseReduction = &nr
		cfg.InputType = inCfg.InputType
		if strings.EqualFold(inCfg.InputType, "LineIn") {
			cfg.MicInputType = 1
		}
	}
	if outCfg, oerr := u.client.GetAudioOutput(ctx, ch); oerr == nil {
		cfg.SpeakerVolume = outCfg.OutputGain
	}
	return cfg, nil
}

func (u *univiewCamera) SetHikAudio(ctx context.Context, channel int, req HikAudioUpdate) (HikAudioConfig, error) {
	ch, err := u.univiewChannel(channel)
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

	// Update Audio Stream if requested.
	if req.MainAudioEnabled != nil || req.SubAudioEnabled != nil || req.MainAudioCodec != nil || req.SubAudioCodec != nil {
		cur, gerr := u.client.GetAudioStream(ctx, ch)
		if gerr != nil {
			return HikAudioConfig{}, wrapUniviewErr("GetAudioStream", gerr)
		}
		if req.MainAudioEnabled != nil {
			cur.Enabled = *req.MainAudioEnabled
		} else if req.SubAudioEnabled != nil {
			cur.Enabled = *req.SubAudioEnabled
		}
		var codec string
		if req.MainAudioCodec != nil && strings.TrimSpace(*req.MainAudioCodec) != "" {
			codec = uniview.NormalizeAudioCodec(*req.MainAudioCodec)
		} else if req.SubAudioCodec != nil && strings.TrimSpace(*req.SubAudioCodec) != "" {
			codec = uniview.NormalizeAudioCodec(*req.SubAudioCodec)
		}
		if codec != "" {
			if codec != "G.711U" && codec != "G.711A" && codec != "AAC" && codec != "G.726" {
				return HikAudioConfig{}, fmt.Errorf("unsupported audio codec %q: %w", codec, ErrInvalidParam)
			}
			cur.EncodeFormat = codec
		}
		if err := u.client.SetAudioStream(ctx, ch, cur); err != nil {
			return HikAudioConfig{}, wrapUniviewErr("SetAudioStream", err)
		}
	}

	// Update Audio Input if requested.
	if req.MicVolume != nil || req.NoiseFilter != nil || req.NoiseReduction != nil || req.InputType != nil || req.MicInputType != nil {
		inCfg, ierr := u.client.GetAudioInput(ctx, ch)
		if ierr != nil {
			if errors.Is(ierr, uniview.ErrUnsupported) {
				return HikAudioConfig{}, wrapUniviewErr("GetAudioInput", ierr)
			}
			inCfg = uniview.AudioInputConfig{InputType: "Mic", InputGain: 50}
		}
		if req.MicVolume != nil {
			inCfg.InputGain = *req.MicVolume
		}
		if req.NoiseReduction != nil {
			inCfg.NoiseSuppression = *req.NoiseReduction
		} else if req.NoiseFilter != nil {
			inCfg.NoiseSuppression = *req.NoiseFilter
		}
		if req.InputType != nil {
			switch strings.ToLower(strings.TrimSpace(*req.InputType)) {
			case "mic", "micin":
				inCfg.InputType = "Mic"
			case "line", "linein", "lin":
				inCfg.InputType = "LineIn"
			default:
				return HikAudioConfig{}, fmt.Errorf("inputType %q must be Mic or LineIn: %w", *req.InputType, ErrInvalidParam)
			}
		} else if req.MicInputType != nil {
			if *req.MicInputType == 1 {
				inCfg.InputType = "LineIn"
			} else {
				inCfg.InputType = "Mic"
			}
		}
		if err := u.client.SetAudioInput(ctx, ch, inCfg); err != nil {
			return HikAudioConfig{}, wrapUniviewErr("SetAudioInput", err)
		}
	}

	// Update Audio Output if requested.
	if req.SpeakerVolume != nil {
		if err := u.client.SetAudioOutput(ctx, ch, uniview.AudioOutputConfig{OutputGain: *req.SpeakerVolume}); err != nil {
			return HikAudioConfig{}, wrapUniviewErr("SetAudioOutput", err)
		}
	}

	return u.GetHikAudio(ctx, channel)
}

// ============================================================================
// 4. OSDConfigManager (0..10000 <-> 704x576)
// ============================================================================

func (u *univiewCamera) GetOSDConfig(ctx context.Context, channel int) (OSDConfigInfo, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return OSDConfigInfo{}, err
	}
	osd, err := u.client.GetOSD(ctx, ch)
	if err != nil {
		return OSDConfigInfo{}, wrapUniviewErr("GetOSD", err)
	}
	hour12 := strings.Contains(strings.ToLower(osd.TimeFormat), "12")
	return OSDConfigInfo{
		ChannelName:  osd.ChannelName,
		ShowName:     osd.ShowName,
		NameX:        univiewCoordToCanonX(osd.NameX),
		NameY:        univiewCoordToCanonY(osd.NameY),
		ShowDateTime: osd.ShowDateTime,
		OSDX:         univiewCoordToCanonX(osd.DateX),
		OSDY:         univiewCoordToCanonY(osd.DateY),
		OSDType:      parseTVTDateFormatCode(osd.DateFormat),
		ShowWeek:     osd.ShowWeek,
		Hour12:       hour12,
		OSDAttrib:    4,
		LogoOverlay:  LogoOverlayInfo{Supported: false},
		FontSize:     osd.FontSize,
		TimeFormat:   strings.TrimSpace(osd.DateFormat + " " + osd.TimeFormat),
	}, nil
}

func (u *univiewCamera) SetOSDConfig(ctx context.Context, channel int, req OSDConfigUpdate) (OSDConfigInfo, error) {
	ch, err := u.univiewChannel(channel)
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
	cur, err := u.client.GetOSD(ctx, ch)
	if err != nil {
		return OSDConfigInfo{}, wrapUniviewErr("GetOSD", err)
	}
	if req.ChannelName != nil {
		cur.ChannelName = *req.ChannelName
	}
	if req.ShowName != nil {
		cur.ShowName = *req.ShowName
	}
	if req.NameX != nil {
		cur.NameX = canonXToUniviewCoord(*req.NameX)
	}
	if req.NameY != nil {
		cur.NameY = canonYToUniviewCoord(*req.NameY)
	}
	if req.ShowDateTime != nil {
		cur.ShowDateTime = *req.ShowDateTime
	}
	if req.OSDX != nil {
		cur.DateX = canonXToUniviewCoord(*req.OSDX)
	}
	if req.OSDY != nil {
		cur.DateY = canonYToUniviewCoord(*req.OSDY)
	}
	if req.OSDType != nil {
		cur.DateFormat = formatTVTDateFormatString(*req.OSDType)
	}
	if req.ShowWeek != nil {
		cur.ShowWeek = *req.ShowWeek
	}
	if req.Hour12 != nil {
		if *req.Hour12 {
			cur.TimeFormat = "12H"
		} else {
			cur.TimeFormat = "24H"
		}
	}
	if req.FontSize != nil && *req.FontSize > 0 {
		cur.FontSize = *req.FontSize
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
	if err := u.client.SetOSD(ctx, ch, cur); err != nil {
		return OSDConfigInfo{}, wrapUniviewErr("SetOSD", err)
	}
	return u.GetOSDConfig(ctx, channel)
}

// ============================================================================
// 5. PrivacyMaskManager (0..10000 <-> canonical 704x576, max 4 zones)
// ============================================================================

func univiewRectToCanon(x, y, w, h int) PrivacyMaskZone {
	x1 := univiewCoordToCanonX(x)
	y1 := univiewCoordToCanonY(y)
	x2 := univiewCoordToCanonX(x + w)
	y2 := univiewCoordToCanonY(y + h)
	cw := x2 - x1
	ch := y2 - y1
	if cw <= 0 {
		cw = 1
		if x1+cw > univiewCanonCanvasW {
			x1 = univiewCanonCanvasW - 1
		}
	}
	if ch <= 0 {
		ch = 1
		if y1+ch > univiewCanonCanvasH {
			y1 = univiewCanonCanvasH - 1
		}
	}
	return PrivacyMaskZone{X: x1, Y: y1, W: cw, H: ch}
}

func canonRectToUniview(z PrivacyMaskZone) (x, y, w, h int) {
	x1 := canonXToUniviewCoord(z.X)
	y1 := canonYToUniviewCoord(z.Y)
	x2 := canonXToUniviewCoord(z.X + z.W)
	y2 := canonYToUniviewCoord(z.Y + z.H)
	w = x2 - x1
	h = y2 - y1
	if w <= 0 {
		w = 1
		if x1+w > univiewCoordScale {
			x1 = univiewCoordScale - 1
		}
	}
	if h <= 0 {
		h = 1
		if y1+h > univiewCoordScale {
			y1 = univiewCoordScale - 1
		}
	}
	return x1, y1, w, h
}

func (u *univiewCamera) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	pm, err := u.client.GetPrivacyMask(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapUniviewErr("GetPrivacyMask", err)
	}
	maxZones := pm.MaxZones
	if maxZones <= 0 {
		maxZones = univiewMaxPrivacyZones
	}
	zones := make([]PrivacyMaskZone, 0, len(pm.Areas))
	for _, a := range pm.Areas {
		if a.Width <= 0 || a.Height <= 0 {
			continue
		}
		if pm.Enabled && !a.Enabled {
			continue
		}
		zones = append(zones, univiewRectToCanon(a.X, a.Y, a.Width, a.Height))
	}
	return PrivacyMaskConfig{
		Enabled:  pm.Enabled,
		MaxZones: maxZones,
		CanvasW:  univiewCanonCanvasW,
		CanvasH:  univiewCanonCanvasH,
		Zones:    zones,
	}, nil
}

func (u *univiewCamera) SetPrivacyMask(ctx context.Context, channel int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	cur, err := u.client.GetPrivacyMask(ctx, ch)
	if err != nil {
		return PrivacyMaskConfig{}, wrapUniviewErr("GetPrivacyMask", err)
	}
	maxZones := cur.MaxZones
	if maxZones <= 0 {
		maxZones = univiewMaxPrivacyZones
	}
	native10000 := false
	if req.Zones != nil {
		if len(*req.Zones) > maxZones {
			return PrivacyMaskConfig{}, fmt.Errorf("too many privacy mask zones (%d > max %d): %w", len(*req.Zones), maxZones, ErrInvalidParam)
		}
		for i, z := range *req.Zones {
			if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 || z.X+z.W > univiewCoordScale || z.Y+z.H > univiewCoordScale {
				return PrivacyMaskConfig{}, fmt.Errorf("invalid privacy mask zone %d (%+v, scale 0..%d): %w", i, z, univiewCoordScale, ErrInvalidParam)
			}
			if z.X+z.W > univiewCanonCanvasW || z.Y+z.H > univiewCanonCanvasH {
				native10000 = true
			}
		}
	}

	enabled := cur.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	buildNextAreas := func(padDisabledSlots bool) []uniview.PrivacyMaskArea {
		if req.Zones == nil {
			out := make([]uniview.PrivacyMaskArea, len(cur.Areas))
			for i, a := range cur.Areas {
				if a.Width > 0 && a.Height > 0 {
					a.Enabled = enabled
				} else {
					a.Enabled = false
				}
				out[i] = a
			}
			return out
		}
		target := *req.Zones
		out := make([]uniview.PrivacyMaskArea, 0, len(target))
		for i, z := range target {
			id := i + 1
			if i < len(cur.Areas) && cur.Areas[i].ID > 0 {
				id = cur.Areas[i].ID
			}
			ax, ay, aw, ah := z.X, z.Y, z.W, z.H
			if !native10000 {
				ax, ay, aw, ah = canonRectToUniview(z)
			}
			out = append(out, uniview.PrivacyMaskArea{
				ID:      id,
				Enabled: enabled,
				X:       ax,
				Y:       ay,
				Width:   aw,
				Height:  ah,
			})
		}
		if padDisabledSlots && len(cur.Areas) > len(target) {
			for i := len(target); i < len(cur.Areas); i++ {
				id := cur.Areas[i].ID
				if id <= 0 {
					id = i + 1
				}
				out = append(out, uniview.PrivacyMaskArea{
					ID:      id,
					Enabled: false,
				})
			}
		}
		return out
	}

	writeCfg := func(areas []uniview.PrivacyMaskArea) error {
		return u.client.SetPrivacyMask(ctx, ch, uniview.PrivacyMaskConfig{
			Enabled:      enabled,
			MaxZones:     maxZones,
			Areas:        areas,
			EndpointPath: cur.EndpointPath,
			ListKey:      cur.ListKey,
			NumKey:       cur.NumKey,
			CornerKey:    cur.CornerKey,
			Nested:       cur.Nested,
			FixedSlots:   cur.FixedSlots,
		})
	}

	if err := writeCfg(buildNextAreas(cur.FixedSlots)); err != nil {
		return PrivacyMaskConfig{}, wrapUniviewErr("SetPrivacyMask", err)
	}
	after, err := u.GetPrivacyMask(ctx, channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}
	// If the list shrank on a firmware that merges PUT slots by ID instead of
	// deleting omitted entries, retry once with explicit disabled zero-rect slots
	// for the removed IDs and re-read.
	if req.Zones != nil && !cur.FixedSlots && len(*req.Zones) < len(cur.Areas) && len(after.Zones) > len(*req.Zones) {
		if err := writeCfg(buildNextAreas(true)); err != nil {
			return PrivacyMaskConfig{}, wrapUniviewErr("SetPrivacyMask(clearSlots)", err)
		}
		return u.GetPrivacyMask(ctx, channel)
	}
	return after, nil
}

// ============================================================================
// 6. MotionManager (Sensitivity 1..100 <-> 0..5, 18x22 Canonical Grid)
// ============================================================================

func (u *univiewCamera) GetMotionConfig(ctx context.Context, channel int) (MotionConfigInfo, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	m, err := u.client.GetMotionDetection(ctx, ch)
	if err != nil {
		return MotionConfigInfo{}, wrapUniviewErr("GetMotionDetection", err)
	}
	sens := clampIntRange(int(math.Round(float64(m.Sensitivity)*5.0/100.0)), 0, 5)
	rawGrid := parseTVTAreaRows(m.DetectGrid)
	var grid [][]bool
	switch {
	case len(rawGrid) == 0:
		grid = makeUniformMotionGrid(univiewCanonMotionRows, univiewCanonMotionCols, m.Enabled)
	case len(rawGrid) == univiewCanonMotionRows && len(rawGrid[0]) == univiewCanonMotionCols:
		grid = rawGrid
	default:
		grid = scaleTVTMotionGrid(rawGrid, univiewCanonMotionRows, univiewCanonMotionCols)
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
		Enabled:        m.Enabled,
		Sensitivity:    sens,
		FullScreen:     cellCount == univiewCanonMotionRows*univiewCanonMotionCols,
		Grid:           grid,
		CellCount:      cellCount,
		RecordTrigger:  m.Linkage.RecordTrigger,
		NotifyCenter:   m.Linkage.NotifyCenter,
		AudibleWarning: m.Linkage.AudibleWarning,
		MonitorWarning: m.Linkage.MonitorWarning,
		EmailWarning:   m.Linkage.EmailWarning,
		Schedule24x7:   m.Schedule24x7,
		Supported:      &sup,
	}, nil
}

func (u *univiewCamera) SetMotionConfig(ctx context.Context, channel int, req MotionConfigUpdate) (MotionConfigInfo, error) {
	ch, err := u.univiewChannel(channel)
	if err != nil {
		return MotionConfigInfo{}, err
	}
	if req.Sensitivity != nil && (*req.Sensitivity < 0 || *req.Sensitivity > 5) {
		return MotionConfigInfo{}, fmt.Errorf("sensitivity %d out of range [0..5]: %w", *req.Sensitivity, ErrInvalidParam)
	}
	cur, err := u.client.GetMotionDetection(ctx, ch)
	if err != nil {
		return MotionConfigInfo{}, wrapUniviewErr("GetMotionDetection", err)
	}
	nativeRows, nativeCols := univiewCanonMotionRows, univiewCanonMotionCols
	if parsed := parseTVTAreaRows(cur.DetectGrid); len(parsed) > 0 && len(parsed[0]) > 0 {
		nativeRows, nativeCols = len(parsed), len(parsed[0])
	}
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
	}
	if req.Sensitivity != nil {
		rawSens := clampIntRange(*req.Sensitivity*20, 1, 100)
		cur.Sensitivity = rawSens
	}
	switch {
	case req.FullScreen != nil && *req.FullScreen:
		cur.DetectGrid = formatTVTAreaRows(makeUniformMotionGrid(nativeRows, nativeCols, true))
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
			cur.DetectGrid = formatTVTAreaRows(req.Grid)
		} else {
			cur.DetectGrid = formatTVTAreaRows(scaleTVTMotionGrid(req.Grid, nativeRows, nativeCols))
		}
	case req.FullScreen != nil && !*req.FullScreen:
		cur.DetectGrid = formatTVTAreaRows(makeUniformMotionGrid(nativeRows, nativeCols, false))
	}
	if req.RecordTrigger != nil {
		cur.Linkage.RecordTrigger = *req.RecordTrigger
	}
	if req.NotifyCenter != nil {
		cur.Linkage.NotifyCenter = *req.NotifyCenter
	}
	if req.AudibleWarning != nil {
		cur.Linkage.AudibleWarning = *req.AudibleWarning
	}
	if req.MonitorWarning != nil {
		cur.Linkage.MonitorWarning = *req.MonitorWarning
	}
	if req.EmailWarning != nil {
		cur.Linkage.EmailWarning = *req.EmailWarning
	}
	if req.Schedule24x7 != nil {
		cur.Schedule24x7 = *req.Schedule24x7
	}
	if err := u.client.SetMotionDetection(ctx, ch, cur); err != nil {
		return MotionConfigInfo{}, wrapUniviewErr("SetMotionDetection", err)
	}
	return u.GetMotionConfig(ctx, channel)
}

// ============================================================================
// 7. ExceptionManager (GET/PUT /LAPI/V1.0/System/Event/Exception)
// ============================================================================

var univiewExceptionToCanon = map[string]struct {
	key   string
	label string
}{
	"diskfull":      {key: "diskFull", label: "Ổ đầy"},
	"diskerror":     {key: "diskError", label: "Lỗi thẻ nhớ / ổ cứng"},
	"nicbroken":     {key: "nicBroken", label: "Mất kết nối mạng"},
	"networkbroken": {key: "nicBroken", label: "Mất kết nối mạng"},
	"ipconflict":    {key: "ipConflict", label: "Trùng địa chỉ IP"},
	"illegalaccess": {key: "illAccess", label: "Đăng nhập trái phép"},
	"illaccess":     {key: "illAccess", label: "Đăng nhập trái phép"},
}

var univiewCanonToException = map[string]string{
	"diskFull":   "DiskFull",
	"diskError":  "DiskError",
	"nicBroken":  "NICBroken",
	"ipConflict": "IPConflict",
	"illAccess":  "IllegalAccess",
}

func (u *univiewCamera) GetExceptions(ctx context.Context) (ExceptionsConfig, error) {
	items, err := u.client.GetExceptions(ctx)
	if err != nil {
		return ExceptionsConfig{}, wrapUniviewErr("GetExceptions", err)
	}
	out := make([]ExceptionItem, 0, len(items))
	for _, it := range items {
		key := it.Type
		label := it.Type
		if m, ok := univiewExceptionToCanon[strings.ToLower(strings.TrimSpace(it.Type))]; ok {
			key = m.key
			label = m.label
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

func (u *univiewCamera) SetExceptions(ctx context.Context, req ExceptionsUpdate) (ExceptionsConfig, error) {
	next := make([]uniview.ExceptionEntry, 0, len(req.Items))
	for i, it := range req.Items {
		lapiType, ok := univiewCanonToException[strings.TrimSpace(it.Key)]
		if !ok {
			if _, validRaw := univiewExceptionToCanon[strings.ToLower(strings.TrimSpace(it.Key))]; validRaw {
				lapiType = strings.TrimSpace(it.Key)
			} else {
				return ExceptionsConfig{}, fmt.Errorf("exceptions item %d unknown key %q: %w", i, it.Key, ErrInvalidParam)
			}
		}
		next = append(next, uniview.ExceptionEntry{
			Type:           lapiType,
			Enabled:        it.MonitorWarning || it.AudibleWarning || it.NotifyCenter || it.AlarmOut || it.Email,
			MonitorWarning: it.MonitorWarning,
			AudibleWarning: it.AudibleWarning,
			NotifyCenter:   it.NotifyCenter,
			AlarmOut:       it.AlarmOut,
			Email:          it.Email,
		})
	}
	if err := u.client.SetExceptions(ctx, next); err != nil {
		return ExceptionsConfig{}, wrapUniviewErr("SetExceptions", err)
	}
	return u.GetExceptions(ctx)
}

// ============================================================================
// 8. EzvizCloudManager (Uniview EZCloud: CloudType="ezcloud", ZERO secret echo!)
// ============================================================================

func (u *univiewCamera) GetEzvizCloud(ctx context.Context) (EzvizCloudInfo, error) {
	ez, err := u.client.GetEZCloud(ctx)
	if err != nil {
		return EzvizCloudInfo{}, wrapUniviewErr("GetEZCloud", err)
	}
	return EzvizCloudInfo{
		Enabled:      ez.Enabled,
		Online:       ez.Online,
		DevStatus:    ez.Status,
		Domain:       ez.ServerAddress,
		NetMode:      1,
		EnableTiming: false,
		HasVerifCode: ez.HasRegisterCode,
		CloudType:    "ezcloud",
		DevBind:      ez.Bound,
	}, nil
}

func (u *univiewCamera) SetEzvizCloud(ctx context.Context, req EzvizCloudUpdate) (EzvizCloudInfo, error) {
	if req.CloudType != nil {
		ct := strings.ToLower(strings.TrimSpace(*req.CloudType))
		if ct != "" && ct != "ezcloud" {
			return EzvizCloudInfo{}, fmt.Errorf("cloudType %q unsupported on Uniview (want ezcloud): %w", *req.CloudType, ErrInvalidParam)
		}
	}
	if err := u.client.SetEZCloud(ctx, uniview.EZCloudUpdate{
		Enabled:       req.Enabled,
		ServerAddress: req.Domain,
		RegisterCode:  req.VerifCode,
	}); err != nil {
		return EzvizCloudInfo{}, wrapUniviewErr("SetEZCloud", err)
	}
	return u.GetEzvizCloud(ctx)
}

// ============================================================================
// 9. NetworkAdvancedManager (Ports + UPnP + MTU; rebootRecommended on port change)
// ============================================================================

func (u *univiewCamera) GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedInfo, error) {
	ports, err := u.client.GetPorts(ctx)
	if err != nil {
		return NetworkAdvancedInfo{}, wrapUniviewErr("GetPorts", err)
	}
	info := NetworkAdvancedInfo{
		HTTPPort:                   ports.HTTPPort,
		HTTPSPort:                  ports.HTTPSPort,
		RTSPPort:                   ports.RTSPPort,
		SDKPort:                    ports.ServerPort,
		MTU:                        1500,
		RebootRequiredOnPortChange: true,
		WebEnabled:                 ports.WebEnabled,
		HTTPSEnabled:               ports.HTTPSEnabled,
		RTSPEnabled:                ports.RTSPEnabled,
	}
	if upnp, uerr := u.client.GetUPnP(ctx); uerr == nil {
		info.UPnPEnabled = upnp.Enabled
		info.NATEnabled = upnp.Enabled
		info.UPnPInnerIP = upnp.InnerIP
		info.UPnPOuterIP = upnp.OuterIP
		for _, p := range upnp.Ports {
			info.UPnPMappings = append(info.UPnPMappings, UPnPPortMapping{
				ServiceName: p.ServiceName,
				Protocol:    p.Protocol,
				InnerPort:   p.InnerPort,
				OuterPort:   p.OuterPort,
				Status:      p.Status,
			})
			st := strings.ToLower(strings.TrimSpace(p.Status))
			if st == "valid" || st == "active" || st == "success" || st == "ok" || st == "mapped" {
				info.UPnPWorking = true
			}
		}
	}
	if ifaces, nerr := u.client.GetNetworkInterfaces(ctx); nerr == nil && len(ifaces) > 0 {
		info.DefaultInterface = ifaces[0].ID
		if ifaces[0].MTU > 0 {
			info.MTU = ifaces[0].MTU
		}
	}
	return info, nil
}

func (u *univiewCamera) SetNetworkAdvanced(ctx context.Context, req NetworkAdvancedUpdate) (NetworkAdvancedInfo, bool, error) {
	checkPort := func(name string, p *int) error {
		if p != nil && (*p < 1 || *p > 65535) {
			return fmt.Errorf("%s %d must be 1..65535: %w", name, *p, ErrInvalidParam)
		}
		return nil
	}
	for _, item := range []struct {
		name string
		val  *int
	}{
		{"httpPort", req.HTTPPort},
		{"httpsPort", req.HTTPSPort},
		{"rtspPort", req.RTSPPort},
		{"sdkPort", req.SDKPort},
		{"dvripPort", req.DVRIPPort},
	} {
		if err := checkPort(item.name, item.val); err != nil {
			return NetworkAdvancedInfo{}, false, err
		}
	}
	if req.MTU != nil && (*req.MTU < 576 || *req.MTU > 9000) {
		return NetworkAdvancedInfo{}, false, fmt.Errorf("mtu %d must be 576..9000: %w", *req.MTU, ErrInvalidParam)
	}

	rebootRecommended := false
	srvPort := req.SDKPort
	if srvPort == nil {
		srvPort = req.DVRIPPort
	}
	if req.HTTPPort != nil || req.HTTPSPort != nil || req.RTSPPort != nil || srvPort != nil ||
		req.WebEnabled != nil || req.HTTPSEnabled != nil || req.RTSPEnabled != nil {
		cur, err := u.client.GetPorts(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, false, wrapUniviewErr("GetPorts", err)
		}
		if req.HTTPPort != nil && *req.HTTPPort != cur.HTTPPort {
			cur.HTTPPort = *req.HTTPPort
			rebootRecommended = true
		}
		if req.HTTPSPort != nil && *req.HTTPSPort != cur.HTTPSPort {
			cur.HTTPSPort = *req.HTTPSPort
			rebootRecommended = true
		}
		if req.RTSPPort != nil && *req.RTSPPort != cur.RTSPPort {
			cur.RTSPPort = *req.RTSPPort
			rebootRecommended = true
		}
		if srvPort != nil && *srvPort != cur.ServerPort {
			cur.ServerPort = *srvPort
			rebootRecommended = true
		}
		if req.WebEnabled != nil {
			cur.WebEnabled = req.WebEnabled
		}
		if req.HTTPSEnabled != nil {
			cur.HTTPSEnabled = req.HTTPSEnabled
		}
		if req.RTSPEnabled != nil {
			cur.RTSPEnabled = req.RTSPEnabled
		}
		if err := u.client.SetPorts(ctx, cur); err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapUniviewErr("SetPorts", err)
		}
	}

	if req.UPnPEnabled != nil || req.NATEnabled != nil {
		cur, err := u.client.GetUPnP(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapUniviewErr("GetUPnP", err)
		}
		if req.UPnPEnabled != nil {
			cur.Enabled = *req.UPnPEnabled
		} else if req.NATEnabled != nil {
			cur.Enabled = *req.NATEnabled
		}
		if err := u.client.SetUPnP(ctx, cur); err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapUniviewErr("SetUPnP", err)
		}
	}

	if req.MTU != nil {
		ifaces, err := u.client.GetNetworkInterfaces(ctx)
		if err != nil {
			return NetworkAdvancedInfo{}, rebootRecommended, wrapUniviewErr("GetNetworkInterfaces", err)
		}
		if len(ifaces) > 0 {
			ifaces[0].MTU = *req.MTU
			if err := u.client.SetNetworkInterface(ctx, ifaces[0]); err != nil {
				return NetworkAdvancedInfo{}, rebootRecommended, wrapUniviewErr("SetNetworkInterface(MTU)", err)
			}
		}
	}

	info, err := u.GetNetworkAdvanced(ctx)
	return info, rebootRecommended, err
}

// ============================================================================
// 10. SecurityManager (IPFilter + AccessControl / LoginLock + DeviceName)
// ============================================================================

func (u *univiewCamera) GetSecurityConfig(ctx context.Context) (SecurityConfigInfo, error) {
	basic, err := u.client.GetDeviceBasicInfo(ctx)
	if err != nil {
		return SecurityConfigInfo{}, wrapUniviewErr("GetDeviceBasicInfo", err)
	}
	info := SecurityConfigInfo{
		DeviceName: basic.DeviceName,
		WebAuth:    1, // Digest
		RTSPAuth:   2, // Digest
	}
	if info.DeviceName == "" {
		info.DeviceName = basic.DeviceModel
	}
	var denied []string
	if ipf, ierr := u.client.GetIPFilter(ctx); ierr == nil {
		en := ipf.Enabled
		info.AccessFilterEnabled = &en
		info.AccessFilterType = ipf.FilterType
	} else if errors.Is(ierr, uniview.ErrAuthorityDenied) {
		denied = append(denied, "IPFilter")
	}
	if acc, aerr := u.client.GetSecurityAccess(ctx); aerr == nil {
		info.LoginLockEnabled = acc.LoginLockEnabled
		info.LockLoginTimes = acc.MaxFailTimes
		info.LoginFailLockTime = acc.LockDurationSec
		info.TelnetEnabled = acc.TelnetEnabled
		info.SSHEnabled = acc.SSHEnabled
		info.ONVIFEnabled = acc.ONVIFEnabled
		info.WebAuth = acc.WebAuthMode
		info.RTSPAuth = acc.RTSPAuthMode
		info.StreamEncryptEnabled = acc.StreamEncryptEnabled
	} else if errors.Is(aerr, uniview.ErrAuthorityDenied) {
		denied = append(denied, "AccessControl")
	}
	if len(denied) > 0 {
		info.AuthorityLimited = true
		info.DeniedTables = denied
	}
	return info, nil
}

func (u *univiewCamera) SetSecurityConfig(ctx context.Context, req SecurityConfigUpdate) (SecurityConfigInfo, error) {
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

	if req.AccessFilterEnabled != nil {
		cur, err := u.client.GetIPFilter(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapUniviewErr("GetIPFilter", err)
		}
		cur.Enabled = *req.AccessFilterEnabled
		if cur.FilterType == "" {
			cur.FilterType = "allow"
		}
		if err := u.client.SetIPFilter(ctx, cur); err != nil {
			return SecurityConfigInfo{}, wrapUniviewErr("SetIPFilter", err)
		}
	}

	accDirty := req.LoginLockEnabled != nil || req.LockLoginTimes != nil || req.LoginFailLockTime != nil ||
		req.TelnetEnabled != nil || req.SSHEnabled != nil || req.ONVIFEnabled != nil ||
		req.WebAuth != nil || req.RTSPAuth != nil || req.StreamEncryptEnabled != nil
	if accDirty {
		cur, err := u.client.GetSecurityAccess(ctx)
		if err != nil {
			return SecurityConfigInfo{}, wrapUniviewErr("GetSecurityAccess", err)
		}
		if req.LoginLockEnabled != nil {
			cur.LoginLockEnabled = *req.LoginLockEnabled
		}
		if req.LockLoginTimes != nil {
			cur.MaxFailTimes = *req.LockLoginTimes
		}
		if req.LoginFailLockTime != nil {
			cur.LockDurationSec = *req.LoginFailLockTime
		}
		if req.TelnetEnabled != nil {
			cur.TelnetEnabled = *req.TelnetEnabled
		}
		if req.SSHEnabled != nil {
			cur.SSHEnabled = *req.SSHEnabled
		}
		if req.ONVIFEnabled != nil {
			cur.ONVIFEnabled = req.ONVIFEnabled
		}
		if req.WebAuth != nil {
			cur.WebAuthMode = *req.WebAuth
		}
		if req.RTSPAuth != nil {
			cur.RTSPAuthMode = *req.RTSPAuth
		}
		if req.StreamEncryptEnabled != nil {
			cur.StreamEncryptEnabled = *req.StreamEncryptEnabled
		}
		if err := u.client.SetSecurityAccess(ctx, cur); err != nil {
			return SecurityConfigInfo{}, wrapUniviewErr("SetSecurityAccess", err)
		}
	}

	return u.GetSecurityConfig(ctx)
}

// ============================================================================
// 11. ZoneDSTManager (GET/PUT /LAPI/V1.0/System/Time + /System/Time/DST)
// ============================================================================

func (u *univiewCamera) GetZoneAndDST(ctx context.Context) (ZoneAndDSTInfo, error) {
	tCfg, err := u.client.GetTime(ctx)
	if err != nil {
		return ZoneAndDSTInfo{}, wrapUniviewErr("GetTime", err)
	}
	info := ZoneAndDSTInfo{
		TimezoneIndex: parseUniviewTZOffsetHours(tCfg.TimeZone),
	}
	if dst, derr := u.client.GetDST(ctx); derr == nil {
		info.DSTEnabled = bool(dst.Enabled)
		info.DSTBiasMin = int(dst.Offset)
		info.BeginPoint = univiewDSTToInfo(dst.StartTime)
		info.EndPoint = univiewDSTToInfo(dst.EndTime)
	}
	return info, nil
}

func (u *univiewCamera) SetZoneAndDST(ctx context.Context, req ZoneAndDSTUpdate) (ZoneAndDSTInfo, error) {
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

	if req.TimezoneIndex != nil {
		curTime, err := u.client.GetTime(ctx)
		if err != nil {
			return ZoneAndDSTInfo{}, wrapUniviewErr("GetTime", err)
		}
		curTime.TimeZone = formatUniviewTZOffset(*req.TimezoneIndex)
		if err := u.client.SetTime(ctx, curTime); err != nil {
			return ZoneAndDSTInfo{}, wrapUniviewErr("SetTime", err)
		}
	}

	if req.DSTEnabled != nil || req.DSTBiasMin != nil || req.BeginPoint != nil || req.EndPoint != nil {
		curDST, derr := u.client.GetDST(ctx)
		if derr != nil {
			if errors.Is(derr, uniview.ErrAuthorityDenied) {
				return ZoneAndDSTInfo{}, wrapUniviewErr("GetDST", derr)
			}
			curDST = uniview.DSTConfig{Offset: 60}
		}
		if req.DSTEnabled != nil {
			curDST.Enabled = uniview.FlexBool(*req.DSTEnabled)
		}
		if req.DSTBiasMin != nil {
			curDST.Offset = uniview.FlexInt(*req.DSTBiasMin)
		}
		if req.BeginPoint != nil {
			curDST.StartTime = infoDSTToUniview(req.BeginPoint)
		}
		if req.EndPoint != nil {
			curDST.EndTime = infoDSTToUniview(req.EndPoint)
		}
		if err := u.client.SetDST(ctx, curDST); err != nil {
			return ZoneAndDSTInfo{}, wrapUniviewErr("SetDST", err)
		}
	}

	return u.GetZoneAndDST(ctx)
}

// ============================================================================
// 12. CapabilitiesManager (System/Capabilities + Streams/Capability)
// ============================================================================

func (u *univiewCamera) GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error) {
	u.client.ResolveChannelBase(ctx)
	info := DeviceCapabilitiesInfo{
		Resolutions:            []string{},
		VideoCodecs:            []string{},
		AudioCodecs:            append([]string(nil), univiewDefaultAudioCodecs...),
		VoiceTalkCodecs:        append([]string(nil), univiewDefaultAudioCodecs...),
		EventTypes:             []string{"MotionDetect", "DiskFull", "DiskError", "NICBroken", "IPConflict", "IllegalAccess"},
		Vendor:                 "uniview",
		HasWDR:                 true,
		HasHLC:                 true,
		HasSmartIR:             true,
		HasPrivacyMask:         true,
		HasLogoOverlay:         false,
		ShowStringNumber:       4,
		MaxPresets:             255,
		MaxPTZSpeed:            9,
		QuotaRatioSupported:    false,
		SupportsNVRChannels:    u.device.IsNVR || u.client.IsNVR(),
		SupportsAuditLogs:      true,
		SupportsUsersSessions:  true,
		SupportsRecordSchedule: true,
		SupportsSecurity:       true,
		SupportsExceptions:     true,
	}

	if caps, err := u.client.GetCapabilities(ctx); err == nil {
		info.PTZSupported = caps.HasPTZ
		if caps.MaxPresets > 0 {
			info.MaxPresets = caps.MaxPresets
		}
		info.HasWDR = caps.HasWDR
		info.HasHLC = caps.HasHLC
		info.HasSmartIR = caps.HasSmartIR
		info.HasPrivacyMask = caps.HasPrivacyMask
		if caps.MaxOSDFields > 0 {
			info.ShowStringNumber = caps.MaxOSDFields
		}
		info.SupportsSMD = caps.HasUMD
		info.SupportsSMART = caps.HasSMART || u.client.IsNVR()
		info.SupportsDeterrenceLight = caps.HasWhiteLight || caps.HasDeterrence
		info.SupportsDeterrenceSpeaker = caps.HasSpeaker || caps.HasDeterrence
		info.SupportsImouSmartTrack = caps.HasAutoTracking
		if caps.MaxChannels > 1 {
			info.SupportsNVRChannels = true
		}
		if caps.HasUMD {
			info.EventTypes = append(info.EventTypes, "UltraMotionDetection")
		}
	} else if errors.Is(err, uniview.ErrAuthFailed) || errors.Is(err, uniview.ErrAccountLocked) {
		return DeviceCapabilitiesInfo{}, wrapUniviewErr("GetCapabilities", err)
	}

	if sc, serr := u.client.GetVideoStreamCapability(ctx, 0); serr == nil {
		if len(sc.Resolutions) > 0 {
			info.Resolutions = sc.Resolutions
		}
		if len(sc.VideoCodecs) > 0 {
			info.VideoCodecs = sc.VideoCodecs
		}
	}
	if len(info.VideoCodecs) == 0 {
		info.VideoCodecs = []string{"H.265", "H.264"}
	}
	return info, nil
}
