package camera

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/raysharp"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
)

// Compile-time interface conformance checks for Seetong Local AI, Deterrence,
// Auto-Tracking, and unified AIConfig surfaces.
var (
	_ SMDManager           = (*seetongCamera)(nil)
	_ DeterrenceManager    = (*seetongCamera)(nil)
	_ ImouPTZExtrasManager = (*seetongCamera)(nil)
	_ AIConfig             = (*seetongCamera)(nil)
)

// Canonical Seetong AI rule names exposed via camera.AIConfig.
const (
	SeetongRuleHumanForm            = "human_form"
	SeetongRuleVehicleDetect        = "vehicle_detect"
	SeetongRuleRegionDetection      = "region_detection"
	SeetongRuleCrossBoundary        = "cross_boundary"
	SeetongRuleVehicleRegion        = "vehicle_region"
	SeetongRuleVehicleCrossBoundary = "vehicle_cross_boundary"
	SeetongRuleIotDefense           = "iot_defense"
)

// ============================================================================
// 1. SMDManager (/api/smd — GET/SET 1417/1416 HumanForm + 1415/1414 Vehicle)
// ============================================================================

func seetongSensToLevel(sens int) string {
	switch {
	case sens <= 33:
		return "Low"
	case sens <= 66:
		return "Middle"
	default:
		return "High"
	}
}

func seetongLevelToSens(level string) (normLevel string, val int, exact bool, err error) {
	raw := strings.TrimSpace(level)
	switch strings.ToLower(raw) {
	case "low":
		return "Low", 25, false, nil
	case "middle", "medium":
		return "Middle", 50, false, nil
	case "high":
		return "High", 80, false, nil
	}
	// Allow explicit numeric 1..100 sensitivity strings to preserve exact values.
	if n, nerr := strconv.Atoi(raw); nerr == nil && n >= 1 && n <= 100 {
		return seetongSensToLevel(n), n, true, nil
	}
	return "", 0, false, fmt.Errorf("sensitivity %q must be Low, Middle, High (or 1..100): %w", level, ErrInvalidParam)
}

func (s *seetongCamera) GetSMD(ctx context.Context, channel int) (SMDConfigInfo, error) {
	human, err := s.client.GetHumanFormDetection(ctx)
	if err != nil {
		if errors.Is(err, seetong.ErrUnsupported) {
			return SMDConfigInfo{Supported: false}, nil
		}
		return SMDConfigInfo{}, wrapSeetongErr("GetHumanFormDetection", err)
	}

	vehSupported := false
	vehEnabled := false
	if veh, verr := s.client.GetVehicleDetection(ctx); verr == nil && veh != nil {
		vehSupported = true
		vehEnabled = veh.Enable
	}

	tableName := "HumanFormDetection"
	if vehSupported {
		tableName = "HumanFormDetection+VehicleDetection"
	}
	return SMDConfigInfo{
		Enabled:     human.Enable || vehEnabled,
		Sensitivity: seetongSensToLevel(human.DetectionSens),
		Human:       human.Enable,
		Vehicle:     vehEnabled,
		Animal:      false,
		Supported:   true,
		TableName:   tableName,
	}, nil
}

func (s *seetongCamera) SetSMD(ctx context.Context, channel int, req SMDConfigUpdate) (SMDConfigInfo, error) {
	var (
		wantLevel string
		wantSens  int
		exactSens bool
	)
	if req.Sensitivity != nil {
		var err error
		wantLevel, wantSens, exactSens, err = seetongLevelToSens(*req.Sensitivity)
		if err != nil {
			return SMDConfigInfo{}, err
		}
	}

	curHuman, err := s.client.GetHumanFormDetection(ctx)
	if err != nil {
		return SMDConfigInfo{}, wrapSeetongErr("GetHumanFormDetection", err)
	}

	curVeh, vehErr := s.client.GetVehicleDetection(ctx)
	vehSupported := vehErr == nil && curVeh != nil
	if vehErr != nil && !errors.Is(vehErr, seetong.ErrUnsupported) {
		return SMDConfigInfo{}, wrapSeetongErr("GetVehicleDetection", vehErr)
	}

	if req.Vehicle != nil && *req.Vehicle && !vehSupported {
		return SMDConfigInfo{}, fmt.Errorf("seetong: vehicle detection unsupported on this model: %w", ErrUnsupported)
	}

	humanUpd := seetong.SmartObjectDetectUpdate{}
	vehUpd := seetong.SmartObjectDetectUpdate{}
	humanDirty := false
	vehDirty := false

	// Master disable turns off both human and (if supported) vehicle detection.
	if req.Enabled != nil && !*req.Enabled {
		off := false
		humanUpd.Enable = &off
		humanDirty = true
		if vehSupported {
			vehUpd.Enable = &off
			vehDirty = true
		}
	} else {
		if req.Human != nil {
			v := *req.Human
			humanUpd.Enable = &v
			humanDirty = true
		} else if req.Enabled != nil && *req.Enabled && !curHuman.Enable && (!vehSupported || !curVeh.Enable) && (req.Vehicle == nil || !*req.Vehicle) {
			on := true
			humanUpd.Enable = &on
			humanDirty = true
		}
		if req.Vehicle != nil && vehSupported {
			v := *req.Vehicle
			vehUpd.Enable = &v
			vehDirty = true
		}
	}

	if req.Sensitivity != nil {
		// Preserve exact existing numeric sensitivity when caller re-submits
		// the same Low/Middle/High bucket, unless an exact number was supplied.
		if exactSens || seetongSensToLevel(curHuman.DetectionSens) != wantLevel {
			sv := wantSens
			humanUpd.DetectionSens = &sv
			humanDirty = true
		}
		if vehSupported && (exactSens || seetongSensToLevel(curVeh.DetectionSens) != wantLevel) {
			sv := wantSens
			vehUpd.DetectionSens = &sv
			vehDirty = true
		}
	}

	if humanDirty {
		if _, err := s.client.SetHumanFormDetection(ctx, humanUpd); err != nil {
			return SMDConfigInfo{}, wrapSeetongErr("SetHumanFormDetection", err)
		}
	}
	if vehDirty && vehSupported {
		if _, err := s.client.SetVehicleDetection(ctx, vehUpd); err != nil {
			return SMDConfigInfo{}, wrapSeetongErr("SetVehicleDetection", err)
		}
	}

	return s.GetSMD(ctx, channel)
}

// ============================================================================
// 2. DeterrenceManager (/api/deterrence — 1300/1301 Light + 1492/1493 + 800/820)
// ============================================================================

func (s *seetongCamera) GetDeterrence(ctx context.Context, channel int) (DeterrenceInfo, error) {
	var (
		hasLight     bool
		lightOn      bool
		hasLA        bool
		laOn         bool
		hasDriveAway bool
		driveAway    seetong.IotDriveAwayConfig
	)

	if lc, err := s.client.GetLightConfig(ctx); err == nil && lc != nil {
		hasLight = true
		lightOn = lc.LightCtrl
	} else if err != nil && !errors.Is(err, seetong.ErrUnsupported) {
		return DeterrenceInfo{}, wrapSeetongErr("GetLightConfig", err)
	}

	if la, err := s.client.GetLightAudioAlarm(ctx); err == nil && la != nil {
		hasLA = true
		laOn = la.Enable
	} else if err != nil && !errors.Is(err, seetong.ErrUnsupported) {
		return DeterrenceInfo{}, wrapSeetongErr("GetLightAudioAlarm", err)
	}

	if ac, err := s.client.GetAlarmConfig(ctx); err == nil && ac != nil && ac.HasDriveAway {
		hasDriveAway = true
		driveAway = ac.IotDriveAway
	}

	suppLight := hasLight || hasDriveAway
	suppSpeaker := hasLA || hasDriveAway
	if !hasLight && hasDriveAway {
		lightOn = driveAway.LightEnable
	}
	speakerOn := laOn
	if !hasLA && hasDriveAway {
		speakerOn = driveAway.SoundEnable
	}

	return DeterrenceInfo{
		Supported:        suppLight || suppSpeaker,
		SupportedLight:   suppLight,
		SupportedSpeaker: suppSpeaker,
		LightOn:          lightOn,
		SpeakerOn:        speakerOn,
	}, nil
}

func (s *seetongCamera) TriggerDeterrence(ctx context.Context, channel int, target string, enable bool) (DeterrenceInfo, error) {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "white_light", "whitelight", "light", "spotlight":
		if _, err := s.client.SetLightConfig(ctx, seetong.LightControlUpdate{LightCtrl: &enable}); err != nil {
			if errors.Is(err, seetong.ErrUnsupported) {
				if _, aerr := s.client.SetAlarmConfig(ctx, seetong.AlarmGlobalUpdate{DriveAwayLight: &enable}); aerr != nil {
					return DeterrenceInfo{}, wrapSeetongErr("SetAlarmConfig(DriveAwayLight)", aerr)
				}
			} else {
				return DeterrenceInfo{}, wrapSeetongErr("SetLightConfig", err)
			}
		}
	case "speaker", "siren", "alarm":
		applied := false
		if _, err := s.client.SetLightAudioAlarm(ctx, enable); err == nil {
			applied = true
		} else if !errors.Is(err, seetong.ErrUnsupported) {
			return DeterrenceInfo{}, wrapSeetongErr("SetLightAudioAlarm", err)
		}
		if ac, err := s.client.GetAlarmConfig(ctx); err == nil && ac != nil && ac.HasDriveAway {
			if _, serr := s.client.SetAlarmConfig(ctx, seetong.AlarmGlobalUpdate{DriveAwaySound: &enable}); serr == nil {
				applied = true
			} else if !applied {
				return DeterrenceInfo{}, wrapSeetongErr("SetAlarmConfig(DriveAwaySound)", serr)
			}
		}
		if !applied {
			return DeterrenceInfo{}, fmt.Errorf("seetong: deterrence speaker unsupported on this device: %w", ErrUnsupported)
		}
	default:
		return DeterrenceInfo{}, fmt.Errorf("deterrence target %q must be white_light or speaker: %w", target, ErrInvalidParam)
	}
	return s.GetDeterrence(ctx, channel)
}

// ============================================================================
// 3. ImouPTZExtrasManager (/api/ptz/imou-extras — TR38Y51 TrackEnable in 1402)
// ============================================================================

func (s *seetongCamera) GetImouPTZExtras(ctx context.Context, channel int) (ImouPTZExtrasInfo, error) {
	perim, err := s.client.GetSmartPerimeter(ctx)
	if err != nil {
		if errors.Is(err, seetong.ErrUnsupported) {
			return ImouPTZExtrasInfo{}, nil
		}
		return ImouPTZExtrasInfo{}, wrapSeetongErr("GetSmartPerimeter", err)
	}
	supportedTrack := perim.Region.HasTrackEnable || perim.CrossBoundary.HasTrackEnable
	trackOn := (perim.Region.HasTrackEnable && perim.Region.TrackEnable) ||
		(perim.CrossBoundary.HasTrackEnable && perim.CrossBoundary.TrackEnable)
	return ImouPTZExtrasInfo{
		SupportedSmartTrack: supportedTrack,
		SupportedLensMask:   false,
		SmartTrack:          trackOn,
		LensMask:            false,
	}, nil
}

func (s *seetongCamera) SetImouPTZExtras(ctx context.Context, channel int, req ImouPTZExtrasUpdate) (ImouPTZExtrasInfo, error) {
	if req.SmartTrack == nil && req.LensMask == nil {
		return ImouPTZExtrasInfo{}, fmt.Errorf("at least one of smartTrack or lensMask is required: %w", ErrInvalidParam)
	}
	if req.LensMask != nil {
		return ImouPTZExtrasInfo{}, fmt.Errorf("seetong: lensMask is not supported: %w", ErrUnsupported)
	}

	perim, err := s.client.GetSmartPerimeter(ctx)
	if err != nil {
		return ImouPTZExtrasInfo{}, wrapSeetongErr("GetSmartPerimeter", err)
	}
	if !perim.Region.HasTrackEnable && !perim.CrossBoundary.HasTrackEnable {
		return ImouPTZExtrasInfo{}, fmt.Errorf("seetong: smartTrack (TrackEnable) unsupported on this model: %w", ErrUnsupported)
	}

	upd := seetong.SmartPerimeterUpdate{}
	if perim.Region.HasTrackEnable {
		v := *req.SmartTrack
		upd.Region = &seetong.PerimeterRuleUpdate{TrackEnable: &v}
	}
	if perim.CrossBoundary.HasTrackEnable {
		v := *req.SmartTrack
		upd.CrossBoundary = &seetong.PerimeterRuleUpdate{TrackEnable: &v}
	}
	if _, err := s.client.SetSmartPerimeter(ctx, upd); err != nil {
		return ImouPTZExtrasInfo{}, wrapSeetongErr("SetSmartPerimeter(TrackEnable)", err)
	}
	return s.GetImouPTZExtras(ctx, channel)
}

// ============================================================================
// 4. AIConfig (/api/ai/capabilities, /api/ai/setting, /api/ai/linkage)
// ============================================================================

func normalizeSeetongAbility(raw string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(raw))
	key = strings.ReplaceAll(key, "-", "_")
	key = strings.ReplaceAll(key, " ", "_")
	switch key {
	case "human_form", "humanform", "humanformdetection", "human_form_detection", "smd", "humanvehicle", "human_vehicle", "human":
		return SeetongRuleHumanForm, nil
	case "vehicle_detect", "vehicledetect", "vehicledetection", "vehicle_detection", "vehicle":
		return SeetongRuleVehicleDetect, nil
	case "region_detection", "regiondetection", "intrusion", "perimeter", "region":
		return SeetongRuleRegionDetection, nil
	case "cross_boundary", "crossboundary", "crossboundarydetection", "cross_boundary_detection", "linecrossing", "line_crossing", "line_cross", "tripwire":
		return SeetongRuleCrossBoundary, nil
	case "vehicle_region", "vehicleregion", "vehicle_intrusion", "vehicle_perimeter":
		return SeetongRuleVehicleRegion, nil
	case "vehicle_cross_boundary", "vehiclecrossboundary", "vehicle_line_cross", "vehicle_tripwire":
		return SeetongRuleVehicleCrossBoundary, nil
	case "iot_defense", "iotdefense", "defense":
		return SeetongRuleIotDefense, nil
	default:
		return "", fmt.Errorf("seetong: unsupported AI ability %q: %w", raw, ErrInvalidParam)
	}
}

func seetongStateStr(enabled bool) string {
	if enabled {
		return "On"
	}
	return "Off"
}

func (s *seetongCamera) GetChnSmart(ctx context.Context) ([]raysharp.ChannelSmartSummary, error) {
	abilities := make([]raysharp.SmartAbilityStatus, 0, 7)

	if hf, err := s.client.GetHumanFormDetection(ctx); err == nil && hf != nil {
		abilities = append(abilities, raysharp.SmartAbilityStatus{
			Category: "Smart",
			Ability:  SeetongRuleHumanForm,
			State:    seetongStateStr(hf.Enable),
			Enabled:  hf.Enable,
		})
	}
	if vd, err := s.client.GetVehicleDetection(ctx); err == nil && vd != nil {
		abilities = append(abilities, raysharp.SmartAbilityStatus{
			Category: "Smart",
			Ability:  SeetongRuleVehicleDetect,
			State:    seetongStateStr(vd.Enable),
			Enabled:  vd.Enable,
		})
	}
	if sp, err := s.client.GetSmartPerimeter(ctx); err == nil && sp != nil {
		abilities = append(abilities,
			raysharp.SmartAbilityStatus{
				Category: "Perimeter",
				Ability:  SeetongRuleRegionDetection,
				State:    seetongStateStr(sp.Region.Enable),
				Enabled:  sp.Region.Enable,
			},
			raysharp.SmartAbilityStatus{
				Category: "Perimeter",
				Ability:  SeetongRuleCrossBoundary,
				State:    seetongStateStr(sp.CrossBoundary.Enable),
				Enabled:  sp.CrossBoundary.Enable,
			},
		)
	}
	if vp, err := s.client.GetVehiclePerimeter(ctx); err == nil && vp != nil {
		abilities = append(abilities,
			raysharp.SmartAbilityStatus{
				Category: "Perimeter",
				Ability:  SeetongRuleVehicleRegion,
				State:    seetongStateStr(vp.Region.Enable),
				Enabled:  vp.Region.Enable,
			},
			raysharp.SmartAbilityStatus{
				Category: "Perimeter",
				Ability:  SeetongRuleVehicleCrossBoundary,
				State:    seetongStateStr(vp.CrossBoundary.Enable),
				Enabled:  vp.CrossBoundary.Enable,
			},
		)
	}
	if ac, err := s.client.GetAlarmConfig(ctx); err == nil && ac != nil && ac.HasIotDefense {
		abilities = append(abilities, raysharp.SmartAbilityStatus{
			Category: "Deterrence",
			Ability:  SeetongRuleIotDefense,
			State:    seetongStateStr(ac.IotDefense),
			Enabled:  ac.IotDefense,
		})
	}

	chName := strings.TrimSpace(s.device.ChannelName)
	if chName == "" {
		chName = strings.TrimSpace(s.device.Name)
	}
	if chName == "" {
		chName = "CH1"
	}

	return []raysharp.ChannelSmartSummary{
		{
			Channel:     0,
			ChannelKey:  "CH1",
			ChannelName: chName,
			Status:      "Online",
			Abilities:   abilities,
		},
	}, nil
}

func (s *seetongCamera) GetAISetting(ctx context.Context, channel int, ability string) (map[string]any, map[string]any, error) {
	rule, err := normalizeSeetongAbility(ability)
	if err != nil {
		return nil, nil, err
	}

	switch rule {
	case SeetongRuleHumanForm:
		cfg, err := s.client.GetHumanFormDetection(ctx)
		if err != nil {
			return nil, nil, wrapSeetongErr("GetHumanFormDetection", err)
		}
		return smartObjectToMap(rule, cfg), smartObjectRangeMap(), nil

	case SeetongRuleVehicleDetect:
		cfg, err := s.client.GetVehicleDetection(ctx)
		if err != nil {
			return nil, nil, wrapSeetongErr("GetVehicleDetection", err)
		}
		return smartObjectToMap(rule, cfg), smartObjectRangeMap(), nil

	case SeetongRuleRegionDetection:
		sp, err := s.client.GetSmartPerimeter(ctx)
		if err != nil {
			return nil, nil, wrapSeetongErr("GetSmartPerimeter", err)
		}
		return perimeterRuleToMap(rule, sp.Region, false), perimeterRangeMap(sp.Region.MaxCoordinateCapability, false), nil

	case SeetongRuleCrossBoundary:
		sp, err := s.client.GetSmartPerimeter(ctx)
		if err != nil {
			return nil, nil, wrapSeetongErr("GetSmartPerimeter", err)
		}
		return perimeterRuleToMap(rule, sp.CrossBoundary, true), perimeterRangeMap(sp.CrossBoundary.MaxCoordinateCapability, true), nil

	case SeetongRuleVehicleRegion:
		vp, err := s.client.GetVehiclePerimeter(ctx)
		if err != nil {
			return nil, nil, wrapSeetongErr("GetVehiclePerimeter", err)
		}
		return perimeterRuleToMap(rule, vp.Region, false), perimeterRangeMap(vp.Region.MaxCoordinateCapability, false), nil

	case SeetongRuleVehicleCrossBoundary:
		vp, err := s.client.GetVehiclePerimeter(ctx)
		if err != nil {
			return nil, nil, wrapSeetongErr("GetVehiclePerimeter", err)
		}
		return perimeterRuleToMap(rule, vp.CrossBoundary, true), perimeterRangeMap(vp.CrossBoundary.MaxCoordinateCapability, true), nil

	case SeetongRuleIotDefense:
		ac, err := s.client.GetAlarmConfig(ctx)
		if err != nil {
			return nil, nil, wrapSeetongErr("GetAlarmConfig", err)
		}
		laOn := false
		hasLA := false
		if la, lerr := s.client.GetLightAudioAlarm(ctx); lerr == nil && la != nil {
			laOn = la.Enable
			hasLA = true
		}
		data := map[string]any{
			"ability":        rule,
			"enable":         ac.IotDefense,
			"switch":         ac.IotDefense,
			"defenseSet":     ac.IotDefense,
			"offlineMsgPush": ac.OfflineMsgPush,
			"driveAwayTime":  ac.IotDriveAway.AlarmTime,
			"driveAwayLight": ac.IotDriveAway.LightEnable,
			"driveAwaySound": ac.IotDriveAway.SoundEnable,
		}
		if hasLA {
			data["lightAudioAlarmEnable"] = laOn
		}
		rng := map[string]any{
			"driveAwayTime": map[string]any{"min": 1, "max": 300},
		}
		return data, rng, nil
	}

	return nil, nil, fmt.Errorf("seetong: unhandled ability %q: %w", ability, ErrInvalidParam)
}

func (s *seetongCamera) SetAISetting(ctx context.Context, channel int, ability string, changes map[string]any) (map[string]any, error) {
	rule, err := normalizeSeetongAbility(ability)
	if err != nil {
		return nil, err
	}
	if changes == nil {
		changes = map[string]any{}
	}

	switch rule {
	case SeetongRuleHumanForm:
		upd, err := parseSmartObjectUpdateMap(changes)
		if err != nil {
			return nil, err
		}
		if _, err := s.client.SetHumanFormDetection(ctx, upd); err != nil {
			return nil, wrapSeetongErr("SetHumanFormDetection", err)
		}

	case SeetongRuleVehicleDetect:
		upd, err := parseSmartObjectUpdateMap(changes)
		if err != nil {
			return nil, err
		}
		if _, err := s.client.SetVehicleDetection(ctx, upd); err != nil {
			return nil, wrapSeetongErr("SetVehicleDetection", err)
		}

	case SeetongRuleRegionDetection:
		ru, err := parsePerimeterUpdateMap(changes)
		if err != nil {
			return nil, err
		}
		if _, err := s.client.SetSmartPerimeter(ctx, seetong.SmartPerimeterUpdate{Region: &ru}); err != nil {
			return nil, wrapSeetongErr("SetSmartPerimeter(Region)", err)
		}

	case SeetongRuleCrossBoundary:
		ru, err := parsePerimeterUpdateMap(changes)
		if err != nil {
			return nil, err
		}
		if _, err := s.client.SetSmartPerimeter(ctx, seetong.SmartPerimeterUpdate{CrossBoundary: &ru}); err != nil {
			return nil, wrapSeetongErr("SetSmartPerimeter(CrossBoundary)", err)
		}

	case SeetongRuleVehicleRegion:
		ru, err := parsePerimeterUpdateMap(changes)
		if err != nil {
			return nil, err
		}
		if _, err := s.client.SetVehiclePerimeter(ctx, seetong.SmartPerimeterUpdate{Region: &ru}); err != nil {
			return nil, wrapSeetongErr("SetVehiclePerimeter(VehicleRegion)", err)
		}

	case SeetongRuleVehicleCrossBoundary:
		ru, err := parsePerimeterUpdateMap(changes)
		if err != nil {
			return nil, err
		}
		if _, err := s.client.SetVehiclePerimeter(ctx, seetong.SmartPerimeterUpdate{CrossBoundary: &ru}); err != nil {
			return nil, wrapSeetongErr("SetVehiclePerimeter(VehicleCrossBoundary)", err)
		}

	case SeetongRuleIotDefense:
		upd := seetong.AlarmGlobalUpdate{}
		dirty := false
		if v, ok, err := mapBoolField(changes, "enable", "switch", "defenseSet", "iotDefense"); err != nil {
			return nil, err
		} else if ok {
			upd.IotDefense = &v
			dirty = true
		}
		if v, ok, err := mapBoolField(changes, "offlineMsgPush", "offlinePush"); err != nil {
			return nil, err
		} else if ok {
			upd.OfflineMsgPush = &v
			dirty = true
		}
		if v, ok, err := mapIntField(changes, "driveAwayTime", "iotAlarmTime"); err != nil {
			return nil, err
		} else if ok {
			upd.DriveAwayTime = &v
			dirty = true
		}
		if v, ok, err := mapBoolField(changes, "driveAwayLight", "iotAlarmLightEnable"); err != nil {
			return nil, err
		} else if ok {
			upd.DriveAwayLight = &v
			dirty = true
		}
		if v, ok, err := mapBoolField(changes, "driveAwaySound", "iotAlarmSoundEnable"); err != nil {
			return nil, err
		} else if ok {
			upd.DriveAwaySound = &v
			dirty = true
		}
		if dirty {
			if _, err := s.client.SetAlarmConfig(ctx, upd); err != nil {
				return nil, wrapSeetongErr("SetAlarmConfig", err)
			}
		}
		if v, ok, err := mapBoolField(changes, "lightAudioAlarmEnable"); err != nil {
			return nil, err
		} else if ok {
			if _, err := s.client.SetLightAudioAlarm(ctx, v); err != nil {
				return nil, wrapSeetongErr("SetLightAudioAlarm", err)
			}
		}
	}

	data, _, err := s.GetAISetting(ctx, channel, rule)
	return data, err
}

func (s *seetongCamera) GetAIAlarmLinkage(ctx context.Context, channel int, ability string) (map[string]any, error) {
	rule, err := normalizeSeetongAbility(ability)
	if err != nil {
		return nil, err
	}
	data, _, err := s.GetAISetting(ctx, channel, rule)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"ability": rule,
	}
	for _, k := range []string{
		"lightAlarmEnable", "lightDuration", "lightScheduleMode", "lightAlarmPeriods",
		"audioAlarmEnable", "audioAlarmTimes", "audioScheduleMode", "audioAlarmPeriods",
		"emailAlarmEnable", "emailDuration", "emailScheduleMode", "emailAlarmPeriods",
		"offlinePush", "pushScheduleMode", "pushTimeSlots",
		"offlineMsgPush", "driveAwayTime", "driveAwayLight", "driveAwaySound", "lightAudioAlarmEnable",
	} {
		if v, ok := data[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (s *seetongCamera) SetAIAlarmLinkage(ctx context.Context, channel int, ability string, changes map[string]any) (map[string]any, error) {
	rule, err := normalizeSeetongAbility(ability)
	if err != nil {
		return nil, err
	}
	// Filter to linkage keys only so SetAIAlarmLinkage cannot accidentally
	// overwrite enable/sensitivity/coordinates.
	filtered := make(map[string]any, len(changes))
	allowed := map[string]bool{
		"lightalarmenable": true, "lightduration": true, "lightschedulemode": true, "lightalarmperiods": true,
		"audioalarmenable": true, "audioalarmtimes": true, "audioschedulemode": true, "audioalarmperiods": true,
		"emailalarmenable": true, "emailduration": true, "emailschedulemode": true, "emailalarmperiods": true,
		"offlinepush": true, "pushschedulemode": true, "pushtimeslots": true,
		"offlinemsgpush": true, "driveawaytime": true, "driveawaylight": true, "driveawaysound": true, "lightaudioalarmenable": true,
	}
	for k, v := range changes {
		if allowed[strings.ToLower(strings.TrimSpace(k))] {
			filtered[k] = v
		}
	}
	if _, err := s.SetAISetting(ctx, channel, rule, filtered); err != nil {
		return nil, err
	}
	return s.GetAIAlarmLinkage(ctx, channel, rule)
}

func (s *seetongCamera) ConfigureEventPush(ctx context.Context, enable bool, targetHost string, targetPort int, targetPath string) error {
	return fmt.Errorf("seetong: outbound HTTP webhook push is not supported (uses native TCP 8091 alarm stream): %w", ErrUnsupported)
}

// --- AI Serialization & Coordinate Helpers ---

func smartObjectToMap(rule string, cfg *seetong.SmartObjectDetectConfig) map[string]any {
	slots := cfg.PushTime.Slots
	if slots == nil {
		slots = []seetong.PushTimeSlot{}
	}
	lightPeriods := cfg.LightAlarmPeriods
	if lightPeriods == nil {
		lightPeriods = []string{}
	}
	audioPeriods := cfg.AudioAlarmPeriods
	if audioPeriods == nil {
		audioPeriods = []string{}
	}
	return map[string]any{
		"ability":            rule,
		"enable":             cfg.Enable,
		"switch":             cfg.Enable,
		"sensitivity":        cfg.DetectionSens,
		"showAlarmCount":     cfg.ShowAlarmCount,
		"lightAlarmEnable":   cfg.LightAlarmEnable,
		"lightDuration":      cfg.LightDuration,
		"lightScheduleMode":  cfg.LightScheduleMode,
		"lightAlarmPeriods":  lightPeriods,
		"audioAlarmEnable":   cfg.AudioAlarmEnable,
		"audioAlarmTimes":    cfg.AudioAlarmTimes,
		"audioScheduleMode":  cfg.AudioScheduleMode,
		"audioAlarmPeriods":  audioPeriods,
		"audioAlarmFileSize": cfg.AudioAlarmFileSize,
		"offlinePush":        cfg.PushTime.OfflinePush,
		"pushScheduleMode":   cfg.PushTime.ScheduleMode,
		"pushTimeSlots":      slots,
	}
}

func smartObjectRangeMap() map[string]any {
	return map[string]any{
		"sensitivity":     map[string]any{"min": 1, "max": 100},
		"lightDuration":   map[string]any{"min": 1, "max": 60},
		"audioAlarmTimes": map[string]any{"min": 1, "max": 10},
		"maxPushSlots":    seetong.MaxSmartPushSlots,
		"coordinateSpace": "full_frame",
	}
}

func perimeterRuleToMap(rule string, cfg seetong.PerimeterRuleConfig, isLine bool) map[string]any {
	normPts := make([]map[string]int, 0, len(cfg.Points))
	nativePts := make([]map[string]int, 0, len(cfg.Points))
	for _, pt := range cfg.Points {
		nx, ny := seetong.NormalizeSmartPoint(pt)
		normPts = append(normPts, map[string]int{"x": nx, "y": ny})
		nativePts = append(nativePts, map[string]int{"x": pt.X, "y": pt.Y})
	}
	shape := "polygon"
	if isLine {
		shape = "line"
	}
	lightPeriods := cfg.LightAlarmPeriods
	if lightPeriods == nil {
		lightPeriods = []string{}
	}
	emailPeriods := cfg.EmailAlarmPeriods
	if emailPeriods == nil {
		emailPeriods = []string{}
	}
	audioPeriods := cfg.AudioAlarmPeriods
	if audioPeriods == nil {
		audioPeriods = []string{}
	}
	out := map[string]any{
		"ability":           rule,
		"enable":            cfg.Enable,
		"switch":            cfg.Enable,
		"detectionAttr":     cfg.DetectionAttr,
		"sensitivity":       cfg.DetectionSens,
		"showAlarmLine":     cfg.ShowAlarmLine,
		"showAlarmCount":    cfg.ShowAlarmCount,
		"shape":             shape,
		"maxPoints":         cfg.MaxCoordinateCapability,
		"canvasWidth":       seetong.SmartCanvasW,
		"canvasHeight":      seetong.SmartCanvasH,
		"normalizedMax":     seetong.SmartNormalizedMax,
		"points":            normPts,
		"nativePoints":      nativePts,
		"lightAlarmEnable":  cfg.LightAlarmEnable,
		"lightDuration":     cfg.LightDuration,
		"lightScheduleMode": cfg.LightScheduleMode,
		"lightAlarmPeriods": lightPeriods,
		"emailAlarmEnable":  cfg.EmailAlarmEnable,
		"emailDuration":     cfg.EmailDuration,
		"emailScheduleMode": cfg.EmailScheduleMode,
		"emailAlarmPeriods": emailPeriods,
		"audioAlarmEnable":  cfg.AudioAlarmEnable,
		"audioAlarmTimes":   cfg.AudioAlarmTimes,
		"audioScheduleMode": cfg.AudioScheduleMode,
		"audioAlarmPeriods": audioPeriods,
		"hasTrackEnable":    cfg.HasTrackEnable,
	}
	if cfg.HasTrackEnable {
		out["trackEnable"] = cfg.TrackEnable
	}
	return out
}

func perimeterRangeMap(maxPoints int, isLine bool) map[string]any {
	shape := "polygon"
	minPts := 3
	if isLine {
		shape = "line"
		minPts = 2
	}
	return map[string]any{
		"sensitivity":     map[string]any{"min": 1, "max": 100},
		"lightDuration":   map[string]any{"min": 1, "max": 60},
		"emailDuration":   map[string]any{"min": 0, "max": 240},
		"audioAlarmTimes": map[string]any{"min": 1, "max": 10},
		"shape":           shape,
		"minPoints":       minPts,
		"maxPoints":       maxPoints,
		"coordinateSpace": "0..1000",
		"nativeCanvas":    fmt.Sprintf("%dx%d", seetong.SmartCanvasW, seetong.SmartCanvasH),
	}
}

func parseSmartObjectUpdateMap(m map[string]any) (seetong.SmartObjectDetectUpdate, error) {
	var u seetong.SmartObjectDetectUpdate
	if v, ok, err := mapBoolField(m, "enable", "switch"); err != nil {
		return u, err
	} else if ok {
		u.Enable = &v
	}
	if v, ok, err := mapBoolField(m, "showAlarmCount"); err != nil {
		return u, err
	} else if ok {
		u.ShowAlarmCount = &v
	}
	if v, ok, err := mapIntField(m, "sensitivity", "detectionSens"); err != nil {
		return u, err
	} else if ok {
		u.DetectionSens = &v
	}
	if v, ok, err := mapBoolField(m, "lightAlarmEnable"); err != nil {
		return u, err
	} else if ok {
		u.LightAlarmEnable = &v
	}
	if v, ok, err := mapIntField(m, "lightDuration", "lightduration"); err != nil {
		return u, err
	} else if ok {
		u.LightDuration = &v
	}
	if v, ok, err := mapIntField(m, "lightScheduleMode"); err != nil {
		return u, err
	} else if ok {
		u.LightScheduleMode = &v
	}
	if v, ok, err := mapStringSliceField(m, "lightAlarmPeriods"); err != nil {
		return u, err
	} else if ok {
		u.LightAlarmPeriods = &v
	}
	if v, ok, err := mapBoolField(m, "audioAlarmEnable"); err != nil {
		return u, err
	} else if ok {
		u.AudioAlarmEnable = &v
	}
	if v, ok, err := mapIntField(m, "audioAlarmTimes"); err != nil {
		return u, err
	} else if ok {
		u.AudioAlarmTimes = &v
	}
	if v, ok, err := mapIntField(m, "audioScheduleMode"); err != nil {
		return u, err
	} else if ok {
		u.AudioScheduleMode = &v
	}
	if v, ok, err := mapStringSliceField(m, "audioAlarmPeriods"); err != nil {
		return u, err
	} else if ok {
		u.AudioAlarmPeriods = &v
	}
	if v, ok, err := mapBoolField(m, "offlinePush"); err != nil {
		return u, err
	} else if ok {
		u.OfflinePush = &v
	}
	if v, ok, err := mapIntField(m, "pushScheduleMode"); err != nil {
		return u, err
	} else if ok {
		u.PushScheduleMode = &v
	}
	if slots, ok, err := mapPushSlotsField(m, "pushTimeSlots"); err != nil {
		return u, err
	} else if ok {
		u.PushSlots = &slots
	}
	return u, nil
}

func parsePerimeterUpdateMap(m map[string]any) (seetong.PerimeterRuleUpdate, error) {
	var u seetong.PerimeterRuleUpdate
	if v, ok, err := mapBoolField(m, "enable", "switch"); err != nil {
		return u, err
	} else if ok {
		u.Enable = &v
	}
	if v, ok, err := mapIntField(m, "detectionAttr"); err != nil {
		return u, err
	} else if ok {
		u.DetectionAttr = &v
	}
	if v, ok, err := mapIntField(m, "sensitivity", "detectionSens"); err != nil {
		return u, err
	} else if ok {
		u.DetectionSens = &v
	}
	if v, ok, err := mapBoolField(m, "showAlarmLine"); err != nil {
		return u, err
	} else if ok {
		u.ShowAlarmLine = &v
	}
	if v, ok, err := mapBoolField(m, "showAlarmCount"); err != nil {
		return u, err
	} else if ok {
		u.ShowAlarmCount = &v
	}
	if v, ok, err := mapBoolField(m, "trackEnable"); err != nil {
		return u, err
	} else if ok {
		u.TrackEnable = &v
	}
	// Normalized 0..1000 points take precedence; nativePoints (1600x900) accepted as fallback.
	if pts, ok, err := mapPointsField(m, "points", true); err != nil {
		return u, err
	} else if ok {
		u.Points = &pts
	} else if npts, ok, err := mapPointsField(m, "nativePoints", false); err != nil {
		return u, err
	} else if ok {
		u.Points = &npts
	}

	if v, ok, err := mapBoolField(m, "lightAlarmEnable"); err != nil {
		return u, err
	} else if ok {
		u.LightAlarmEnable = &v
	}
	if v, ok, err := mapIntField(m, "lightDuration", "lightduration"); err != nil {
		return u, err
	} else if ok {
		u.LightDuration = &v
	}
	if v, ok, err := mapIntField(m, "lightScheduleMode"); err != nil {
		return u, err
	} else if ok {
		u.LightScheduleMode = &v
	}
	if v, ok, err := mapStringSliceField(m, "lightAlarmPeriods"); err != nil {
		return u, err
	} else if ok {
		u.LightAlarmPeriods = &v
	}
	if v, ok, err := mapBoolField(m, "emailAlarmEnable"); err != nil {
		return u, err
	} else if ok {
		u.EmailAlarmEnable = &v
	}
	if v, ok, err := mapIntField(m, "emailDuration", "emailduration"); err != nil {
		return u, err
	} else if ok {
		u.EmailDuration = &v
	}
	if v, ok, err := mapIntField(m, "emailScheduleMode"); err != nil {
		return u, err
	} else if ok {
		u.EmailScheduleMode = &v
	}
	if v, ok, err := mapStringSliceField(m, "emailAlarmPeriods"); err != nil {
		return u, err
	} else if ok {
		u.EmailAlarmPeriods = &v
	}
	if v, ok, err := mapBoolField(m, "audioAlarmEnable"); err != nil {
		return u, err
	} else if ok {
		u.AudioAlarmEnable = &v
	}
	if v, ok, err := mapIntField(m, "audioAlarmTimes"); err != nil {
		return u, err
	} else if ok {
		u.AudioAlarmTimes = &v
	}
	if v, ok, err := mapIntField(m, "audioScheduleMode"); err != nil {
		return u, err
	} else if ok {
		u.AudioScheduleMode = &v
	}
	if v, ok, err := mapStringSliceField(m, "audioAlarmPeriods"); err != nil {
		return u, err
	} else if ok {
		u.AudioAlarmPeriods = &v
	}
	return u, nil
}

// --- Case-insensitive JSON map decoders ---

func lookupMapKey(m map[string]any, keys ...string) (any, bool) {
	for _, want := range keys {
		if v, ok := m[want]; ok {
			return v, true
		}
	}
	for k, v := range m {
		for _, want := range keys {
			if strings.EqualFold(k, want) {
				return v, true
			}
		}
	}
	return nil, false
}

func mapBoolField(m map[string]any, keys ...string) (bool, bool, error) {
	raw, ok := lookupMapKey(m, keys...)
	if !ok || raw == nil {
		return false, false, nil
	}
	switch v := raw.(type) {
	case bool:
		return v, true, nil
	case float64:
		return v != 0, true, nil
	case int:
		return v != 0, true, nil
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "on", "yes":
			return true, true, nil
		case "0", "false", "off", "no":
			return false, true, nil
		}
	}
	return false, true, fmt.Errorf("invalid boolean for %s: %v: %w", keys[0], raw, ErrInvalidParam)
}

func mapIntField(m map[string]any, keys ...string) (int, bool, error) {
	raw, ok := lookupMapKey(m, keys...)
	if !ok || raw == nil {
		return 0, false, nil
	}
	switch v := raw.(type) {
	case int:
		return v, true, nil
	case int64:
		return int(v), true, nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, true, fmt.Errorf("invalid number for %s: %w", keys[0], ErrInvalidParam)
		}
		return int(math.Round(v)), true, nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0, true, fmt.Errorf("invalid integer for %s (%q): %w", keys[0], v, ErrInvalidParam)
		}
		return n, true, nil
	}
	return 0, true, fmt.Errorf("invalid integer for %s: %T: %w", keys[0], raw, ErrInvalidParam)
}

func mapStringSliceField(m map[string]any, keys ...string) ([]string, bool, error) {
	raw, ok := lookupMapKey(m, keys...)
	if !ok || raw == nil {
		return nil, false, nil
	}
	switch v := raw.(type) {
	case []string:
		return append([]string(nil), v...), true, nil
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, true, fmt.Errorf("expected string element in %s: %w", keys[0], ErrInvalidParam)
			}
			out = append(out, s)
		}
		return out, true, nil
	}
	return nil, true, fmt.Errorf("invalid string slice for %s: %T: %w", keys[0], raw, ErrInvalidParam)
}

func mapPushSlotsField(m map[string]any, keys ...string) ([]seetong.PushTimeSlot, bool, error) {
	raw, ok := lookupMapKey(m, keys...)
	if !ok || raw == nil {
		return nil, false, nil
	}
	if typed, ok := raw.([]seetong.PushTimeSlot); ok {
		return append([]seetong.PushTimeSlot(nil), typed...), true, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, true, fmt.Errorf("invalid pushTimeSlots array: %w", ErrInvalidParam)
	}
	out := make([]seetong.PushTimeSlot, 0, len(arr))
	for _, item := range arr {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, true, fmt.Errorf("invalid pushTimeSlot object: %w", ErrInvalidParam)
		}
		st, _ := lookupMapKey(obj, "startTime", "start")
		et, _ := lookupMapKey(obj, "endTime", "end")
		sStr, _ := st.(string)
		eStr, _ := et.(string)
		out = append(out, seetong.PushTimeSlot{
			StartTime: strings.TrimSpace(sStr),
			EndTime:   strings.TrimSpace(eStr),
		})
	}
	return out, true, nil
}

func mapPointsField(m map[string]any, key string, normalized bool) ([]seetong.SmartPoint, bool, error) {
	raw, ok := lookupMapKey(m, key)
	if !ok || raw == nil {
		return nil, false, nil
	}
	extractXY := func(obj map[string]any) (int, int, error) {
		x, okX, errX := mapIntField(obj, "x", "X")
		y, okY, errY := mapIntField(obj, "y", "Y")
		if errX != nil {
			return 0, 0, errX
		}
		if errY != nil {
			return 0, 0, errY
		}
		if !okX || !okY {
			return 0, 0, fmt.Errorf("point missing x or y: %w", ErrInvalidParam)
		}
		return x, y, nil
	}

	var pts []seetong.SmartPoint
	switch v := raw.(type) {
	case []seetong.SmartPoint:
		for _, p := range v {
			if normalized {
				pts = append(pts, seetong.DenormalizeSmartPoint(p.X, p.Y))
			} else {
				pts = append(pts, seetong.SmartPoint{
					X: clampIntRange(p.X, 0, seetong.SmartCanvasW),
					Y: clampIntRange(p.Y, 0, seetong.SmartCanvasH),
				})
			}
		}
		return pts, true, nil
	case []map[string]int:
		for _, p := range v {
			x, y := p["x"], p["y"]
			if normalized {
				pts = append(pts, seetong.DenormalizeSmartPoint(x, y))
			} else {
				pts = append(pts, seetong.SmartPoint{
					X: clampIntRange(x, 0, seetong.SmartCanvasW),
					Y: clampIntRange(y, 0, seetong.SmartCanvasH),
				})
			}
		}
		return pts, true, nil
	case []map[string]any:
		for _, obj := range v {
			x, y, err := extractXY(obj)
			if err != nil {
				return nil, true, err
			}
			if normalized {
				pts = append(pts, seetong.DenormalizeSmartPoint(x, y))
			} else {
				pts = append(pts, seetong.SmartPoint{
					X: clampIntRange(x, 0, seetong.SmartCanvasW),
					Y: clampIntRange(y, 0, seetong.SmartCanvasH),
				})
			}
		}
		return pts, true, nil
	case []any:
		for _, item := range v {
			obj, ok := item.(map[string]any)
			if !ok {
				return nil, true, fmt.Errorf("invalid point entry in %s: %w", key, ErrInvalidParam)
			}
			x, y, err := extractXY(obj)
			if err != nil {
				return nil, true, err
			}
			if normalized {
				pts = append(pts, seetong.DenormalizeSmartPoint(x, y))
			} else {
				pts = append(pts, seetong.SmartPoint{
					X: clampIntRange(x, 0, seetong.SmartCanvasW),
					Y: clampIntRange(y, 0, seetong.SmartCanvasH),
				})
			}
		}
		return pts, true, nil
	default:
		return nil, true, fmt.Errorf("invalid points array for %s: %T: %w", key, raw, ErrInvalidParam)
	}
}
