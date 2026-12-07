package xiongmai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// ============================================================================
// Local Error Classification & Generic Lossless RMW Helpers
// ============================================================================

const (
	// xmRetConfigNotFound is the actual Ret code returned by live Xiongmai NVRs
	// and IPCs (e.g. NBD80N32RA-KL-V3, IPC_NT98520_50N20-4L) for missing or
	// unsupported configuration tables (alongside RetConfigNotExist = 609).
	xmRetConfigNotFound = 607
)

// isXMNotFoundErr reports whether err indicates an unsupported or absent
// Xiongmai config/ability table (handles both Ret=607 and ErrUnsupported,
// working identically before and after transport.go RetError updates).
func isXMNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrUnsupported) {
		return true
	}
	var re *RetError
	if errors.As(err, &re) {
		return re.Ret == xmRetConfigNotFound ||
			re.Ret == RetConfigNotExist ||
			re.Ret == RetNoSupport ||
			re.Ret == RetInvalidReq
	}
	return false
}

// isXMNoPowerErr reports whether err is Ret=107 (authenticated user lacks
// authority for the requested table/operation).
func isXMNoPowerErr(err error) bool {
	if err == nil {
		return false
	}
	var re *RetError
	return errors.As(err, &re) && re.Ret == RetNoPower
}

func xmMediaWrapUnsupported(op string, err error) error {
	if err == nil {
		return fmt.Errorf("xiongmai %s: %w", op, ErrUnsupported)
	}
	if errors.Is(err, ErrUnsupported) {
		return err
	}
	return fmt.Errorf("xiongmai %s: %w (%w)", op, ErrUnsupported, err)
}

func xmMediaClampInt(v, minV, maxV int) int {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func xmMediaToInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case uint32:
		return int(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return int(math.Round(n)), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
		if f, err := n.Float64(); err == nil {
			return int(math.Round(f)), true
		}
	case bool:
		if n {
			return 1, true
		}
		return 0, true
	case string:
		return parseIntOrHex(n)
	}
	return 0, false
}

func xmMediaToUint32(v any) (uint32, bool) {
	switch n := v.(type) {
	case uint32:
		return n, true
	case uint64:
		return uint32(n), true
	case int:
		if n < 0 {
			return 0, false
		}
		return uint32(n), true
	case int64:
		if n < 0 {
			return 0, false
		}
		return uint32(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
			return 0, false
		}
		return uint32(n), true
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0, false
		}
		if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
			u, err := strconv.ParseUint(s[2:], 16, 32)
			if err != nil {
				return 0, false
			}
			return uint32(u), true
		}
		u, err := strconv.ParseUint(s, 10, 32)
		if err != nil {
			return 0, false
		}
		return uint32(u), true
	}
	return 0, false
}

func xmMediaToBool(v any) (bool, bool) {
	switch b := v.(type) {
	case bool:
		return b, true
	case int:
		return b != 0, true
	case int64:
		return b != 0, true
	case float64:
		return b != 0, true
	case string:
		s := strings.TrimSpace(b)
		if s == "" {
			return false, false
		}
		switch strings.ToLower(s) {
		case "true", "yes", "on":
			return true, true
		case "false", "no", "off":
			return false, true
		}
		if n, ok := parseIntOrHex(s); ok {
			return n != 0, true
		}
	}
	return false, false
}

func xmMediaToString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case int:
		return strconv.Itoa(s)
	case int64:
		return strconv.FormatInt(s, 10)
	case float64:
		return strconv.FormatInt(int64(math.Round(s)), 10)
	case bool:
		return strconv.FormatBool(s)
	}
	return ""
}

func xmMediaFormatHex32(v uint32) string {
	return fmt.Sprintf("0x%08X", v)
}

func xmMediaCloneAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = xmMediaCloneAny(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = xmMediaCloneAny(val)
		}
		return out
	default:
		return v
	}
}

func xmMediaCloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	cloned, _ := xmMediaCloneAny(m).(map[string]any)
	return cloned
}

// xmMediaAssignPreservingType updates dst[key] while matching the wire type
// already used by the firmware (e.g. "0x00000001" hex string vs int vs bool).
func xmMediaAssignPreservingType(dst map[string]any, key string, val any) {
	existing, exists := dst[key]
	if !exists || existing == nil {
		dst[key] = xmMediaCloneAny(val)
		return
	}
	if subSrc, isMap := val.(map[string]any); isMap {
		if subDst, dstIsMap := existing.(map[string]any); dstIsMap {
			for k, v := range subSrc {
				xmMediaAssignPreservingType(subDst, k, v)
			}
			return
		}
	}
	switch ex := existing.(type) {
	case string:
		trimmed := strings.TrimSpace(ex)
		if strings.HasPrefix(trimmed, "0x") || strings.HasPrefix(trimmed, "0X") {
			if b, ok := val.(bool); ok {
				if b {
					dst[key] = "0x00000001"
				} else {
					dst[key] = "0x00000000"
				}
				return
			}
			if n, ok := xmMediaToInt(val); ok && n >= 0 {
				dst[key] = xmMediaFormatHex32(uint32(n))
				return
			}
		}
		if s, ok := val.(string); ok {
			dst[key] = s
			return
		}
		dst[key] = xmMediaToString(val)
	case bool:
		if b, ok := xmMediaToBool(val); ok {
			dst[key] = b
			return
		}
		dst[key] = val
	case float64, int, int64:
		if n, ok := xmMediaToInt(val); ok {
			dst[key] = n
			return
		}
		dst[key] = val
	default:
		dst[key] = xmMediaCloneAny(val)
	}
}

// xmMediaExtractConfigVal extracts the payload field for name from a GetConfig
// response map, tolerating firmwares that drop the ".[ch]" suffix from the key.
func xmMediaExtractConfigVal(resp map[string]any, cfgName, baseName string) (any, bool) {
	if resp == nil {
		return nil, false
	}
	if v, ok := resp[cfgName]; ok && v != nil {
		return v, true
	}
	if baseName != "" && baseName != cfgName {
		if v, ok := resp[baseName]; ok && v != nil {
			return v, true
		}
	}
	return nil, false
}

// xmMediaGetIndexedOrFull reads "<baseName>.[channel]" first and falls back to
// "<baseName>" if the indexed form returns 607/609/102/103. Returns the exact
// config key that succeeded, the raw payload value, and whether indexed syntax
// was used.
func xmMediaGetIndexedOrFull(ctx context.Context, tr Transport, baseName string, channel int) (cfgName string, raw any, indexed bool, err error) {
	if channel < 0 {
		return "", nil, false, fmt.Errorf("xiongmai %s: invalid channel %d", baseName, channel)
	}
	idxName := fmt.Sprintf("%s.[%d]", baseName, channel)
	resp, ierr := tr.GetConfig(ctx, idxName)
	if ierr == nil {
		if val, ok := xmMediaExtractConfigVal(resp, idxName, baseName); ok {
			return idxName, val, true, nil
		}
	} else if !isXMNotFoundErr(ierr) {
		return idxName, nil, true, ierr
	}

	resp, ferr := tr.GetConfig(ctx, baseName)
	if ferr != nil {
		if isXMNotFoundErr(ferr) {
			return baseName, nil, false, xmMediaWrapUnsupported(baseName, ferr)
		}
		return baseName, nil, false, ferr
	}
	val, ok := xmMediaExtractConfigVal(resp, baseName, baseName)
	if !ok {
		return baseName, nil, false, fmt.Errorf("xiongmai %s: missing table in response", baseName)
	}
	return baseName, val, false, nil
}

// xmMediaPickChannelMap extracts the channel map from either an indexed payload
// (map or 1-element slice) or a full multi-channel table ([]any or single-ch map).
func xmMediaPickChannelMap(raw any, channel int, indexed bool, tableName string) (map[string]any, error) {
	if indexed {
		switch v := raw.(type) {
		case map[string]any:
			return v, nil
		case []any:
			if len(v) > 0 {
				if m, ok := v[0].(map[string]any); ok {
					return m, nil
				}
			}
		}
		return nil, fmt.Errorf("xiongmai %s: unexpected indexed shape %T", tableName, raw)
	}
	switch v := raw.(type) {
	case []any:
		if channel < 0 || channel >= len(v) {
			return nil, fmt.Errorf("xiongmai %s: channel %d out of range (len=%d)", tableName, channel, len(v))
		}
		if m, ok := v[channel].(map[string]any); ok {
			return m, nil
		}
		if sub, ok := v[channel].([]any); ok && len(sub) > 0 {
			if m, ok := sub[0].(map[string]any); ok {
				return m, nil
			}
		}
		return nil, fmt.Errorf("xiongmai %s[%d]: unexpected shape %T", tableName, channel, v[channel])
	case map[string]any:
		if channel != 0 {
			return nil, fmt.Errorf("xiongmai %s: channel %d out of range for single-object table", tableName, channel)
		}
		return v, nil
	default:
		return nil, fmt.Errorf("xiongmai %s: unexpected shape %T", tableName, raw)
	}
}

// xmMediaMutateChannelMap performs a lossless GET-modify-SET on a per-channel
// config table, trying "<baseName>.[ch]" first and falling back to full-table
// RMW if indexed GET or SET is unsupported.
func xmMediaMutateChannelMap(ctx context.Context, tr Transport, baseName string, channel int, mutate func(map[string]any) error) error {
	if channel < 0 {
		return fmt.Errorf("xiongmai %s: invalid channel %d", baseName, channel)
	}
	idxName := fmt.Sprintf("%s.[%d]", baseName, channel)
	if resp, err := tr.GetConfig(ctx, idxName); err == nil {
		if raw, ok := xmMediaExtractConfigVal(resp, idxName, baseName); ok {
			if m, perr := xmMediaPickChannelMap(raw, channel, true, idxName); perr == nil {
				if merr := mutate(m); merr != nil {
					return merr
				}
				if _, serr := tr.SetConfig(ctx, idxName, raw); serr == nil {
					return nil
				} else if !isXMNotFoundErr(serr) {
					return serr
				}
				// Indexed GET worked but indexed SET returned 607/102; fall through to full table RMW.
			}
		}
	} else if !isXMNotFoundErr(err) {
		return err
	}

	resp, err := tr.GetConfig(ctx, baseName)
	if err != nil {
		if isXMNotFoundErr(err) {
			return xmMediaWrapUnsupported(baseName, err)
		}
		return err
	}
	raw, ok := xmMediaExtractConfigVal(resp, baseName, baseName)
	if !ok {
		return fmt.Errorf("xiongmai %s: missing table in response", baseName)
	}
	m, err := xmMediaPickChannelMap(raw, channel, false, baseName)
	if err != nil {
		return err
	}
	if err := mutate(m); err != nil {
		return err
	}
	_, err = tr.SetConfig(ctx, baseName, raw)
	return err
}

// ============================================================================
// 1. Picture / ISP (AVEnc.VideoColor.[ch] + Optional IPC Camera.* Tables)
// ============================================================================

var xmCameraParamOptionKeys = map[string]bool{
	"DayNightColor": true,
	"ExposureParam": true,
	"WhiteBalance":  true,
	"BackLight":     true,
	"BLCMode":       true,
	"BacklightMode": true,
	"PictureFlip":   true,
	"Flip":          true,
	"PictureMirror": true,
	"Mirror":        true,
	"RejectFlicker": true,
	"AntiFlicker":   true,
	"EsShutter":     true,
	"GainParam":     true,
	"IRcutMode":     true,
	"IrcutSwap":     true,
	"ElecLevel":     true,
	"AeSensitivity": true,
	"ApertureMode":  true,
	"DncThr":        true,
	"NightNFLevel":  true,
	"Day_nfLevel":   true,
}

var xmCameraParamExOptionKeys = map[string]bool{
	"BroadTrends":        true,
	"WDREnable":          true,
	"WideDynamicRange":   true,
	"CoridorMode":        true,
	"CorridorMode":       true,
	"Rotate90":           true,
	"Style":              true,
	"ExposureTime":       true,
	"LightRestrainLevel": true,
	"HLC":                true,
	"LowLuxMode":         true,
	"PreventOverExpo":    true,
	"SmartIR":            true,
	"Dis":                true,
	"Ldc":                true,
}

var xmWhiteLightOptionKeys = map[string]bool{
	"WhiteLight":         true,
	"WhiteLightWorkMode": true,
	"WorkMode":           true,
	"MoveTrigLight":      true,
	"WorkPeriod":         true,
}

var xmClearFogOptionKeys = map[string]bool{
	"ClearFog":       true,
	"ClearFogEnable": true,
	"ClearFogLevel":  true,
}

// xmMediaExtractVideoColorParam locates segment 0's VideoColorParam inside
// AVEnc.VideoColor.[ch] ([2]{Enable, TimeSection, VideoColorParam:{...}}) or
// full AVEnc.VideoColor ([ch][2]{...}), preserving segment 1 & sibling channels.
func xmMediaExtractVideoColorParam(raw any, channel int, indexed bool) (seg0 map[string]any, param map[string]any, err error) {
	pickSeg0 := func(segs any) (map[string]any, error) {
		switch s := segs.(type) {
		case []any:
			if len(s) == 0 {
				return nil, fmt.Errorf("xiongmai AVEnc.VideoColor: empty time-segment list")
			}
			m, ok := s[0].(map[string]any)
			if !ok {
				return nil, fmt.Errorf("xiongmai AVEnc.VideoColor[0]: unexpected type %T", s[0])
			}
			return m, nil
		case map[string]any:
			return s, nil
		default:
			return nil, fmt.Errorf("xiongmai AVEnc.VideoColor: unexpected channel shape %T", segs)
		}
	}

	if indexed {
		seg0, err = pickSeg0(raw)
	} else {
		switch root := raw.(type) {
		case []any:
			if channel < 0 || channel >= len(root) {
				return nil, nil, fmt.Errorf("xiongmai AVEnc.VideoColor: channel %d out of range (len=%d)", channel, len(root))
			}
			// Distinguish [ch][seg] vs flat [seg0, seg1] on single-channel IPC.
			if _, isArr := root[channel].([]any); isArr {
				seg0, err = pickSeg0(root[channel])
			} else if channel == 0 {
				seg0, err = pickSeg0(root)
			} else {
				seg0, err = pickSeg0(root[channel])
			}
		case map[string]any:
			if channel != 0 {
				return nil, nil, fmt.Errorf("xiongmai AVEnc.VideoColor: channel %d out of range", channel)
			}
			seg0 = root
		default:
			return nil, nil, fmt.Errorf("xiongmai AVEnc.VideoColor: unexpected root shape %T", raw)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	if p, ok := seg0["VideoColorParam"].(map[string]any); ok {
		return seg0, p, nil
	}
	// Flat VideoColor fallback if firmware omits the nested VideoColorParam wrapper.
	return seg0, seg0, nil
}

// GetPicture reads AVEnc.VideoColor.[ch] (required) plus best-effort IPC ISP
// tables (Camera.Param.[ch], Camera.ParamEx.[ch], Camera.WhiteLight,
// Camera.ClearFog), degrading cleanly when Camera.* returns Ret=607 (pure NVR)
// or Ret=107 (limited authority).
func (c *Client) GetPicture(ctx context.Context, channel int) (color, options map[string]any, err error) {
	if channel < 0 {
		return nil, nil, fmt.Errorf("xiongmai GetPicture: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return nil, nil, err
	}

	_, rawColor, indexed, err := xmMediaGetIndexedOrFull(ctx, tr, "AVEnc.VideoColor", channel)
	if err != nil {
		return nil, nil, err
	}
	_, param, err := xmMediaExtractVideoColorParam(rawColor, channel, indexed)
	if err != nil {
		return nil, nil, err
	}

	color = make(map[string]any, len(param)+1)
	for k, v := range param {
		if n, ok := xmMediaToInt(v); ok {
			color[k] = n
		} else {
			color[k] = xmMediaCloneAny(v)
		}
	}
	if ac, ok := color["Acutance"]; ok {
		if _, hasSharp := color["Sharpness"]; !hasSharp {
			color["Sharpness"] = ac
		}
	}

	options = map[string]any{}

	// Best-effort Camera.Param.[ch]
	if _, rawParam, pIdx, perr := xmMediaGetIndexedOrFull(ctx, tr, "Camera.Param", channel); perr == nil {
		if pm, merr := xmMediaPickChannelMap(rawParam, channel, pIdx, "Camera.Param"); merr == nil {
			for k, v := range pm {
				options[k] = xmMediaCloneAny(v)
			}
			if v, ok := pm["PictureFlip"]; ok {
				if b, bok := xmMediaToBool(v); bok {
					options["Flip"] = b
				}
			}
			if v, ok := pm["PictureMirror"]; ok {
				if b, bok := xmMediaToBool(v); bok {
					options["Mirror"] = b
				}
			}
			if v, ok := pm["DayNightColor"]; ok {
				if n, nok := xmMediaToInt(v); nok {
					options["DayNightColor"] = n
				}
			}
			if v, ok := pm["WhiteBalance"]; ok {
				if n, nok := xmMediaToInt(v); nok {
					options["WhiteBalance"] = n
				}
			}
			if v, ok := pm["RejectFlicker"]; ok {
				if n, nok := xmMediaToInt(v); nok {
					options["AntiFlicker"] = n
				}
			}
			if v, ok := pm["BackLight"]; ok {
				if n, nok := xmMediaToInt(v); nok {
					options["BacklightMode"] = n
				}
			} else if v, ok := pm["BLCMode"]; ok {
				if n, nok := xmMediaToInt(v); nok {
					options["BacklightMode"] = n
				}
			}
		}
	}

	// Best-effort Camera.ParamEx.[ch]
	if _, rawEx, exIdx, exErr := xmMediaGetIndexedOrFull(ctx, tr, "Camera.ParamEx", channel); exErr == nil {
		if exm, merr := xmMediaPickChannelMap(rawEx, channel, exIdx, "Camera.ParamEx"); merr == nil {
			for k, v := range exm {
				options[k] = xmMediaCloneAny(v)
			}
			if bt, ok := exm["BroadTrends"].(map[string]any); ok {
				if m, mok := xmMediaToInt(bt["Mode"]); mok {
					options["WDREnable"] = m
				}
				if ag, aok := xmMediaToInt(bt["AutoGain"]); aok {
					options["WideDynamicRange"] = ag
				}
			}
			if v, ok := exm["PreventOverExpo"]; ok {
				if b, bok := xmMediaToBool(v); bok {
					options["SmartIR"] = b
				}
			}
			if v, ok := exm["LightRestrainLevel"]; ok {
				if n, nok := xmMediaToInt(v); nok {
					options["HLC"] = n > 0
				}
			}
		}
	}

	// Best-effort Camera.WhiteLight
	if _, rawWL, wlIdx, wlErr := xmMediaGetIndexedOrFull(ctx, tr, "Camera.WhiteLight", channel); wlErr == nil {
		if wlm, merr := xmMediaPickChannelMap(rawWL, channel, wlIdx, "Camera.WhiteLight"); merr == nil {
			options["WhiteLight"] = xmMediaCloneMap(wlm)
			if wm := strings.TrimSpace(stringFieldAny(wlm, "WorkMode")); wm != "" {
				options["WhiteLightWorkMode"] = wm
			}
		}
	}

	// Best-effort Camera.ClearFog
	if _, rawCF, cfIdx, cfErr := xmMediaGetIndexedOrFull(ctx, tr, "Camera.ClearFog", channel); cfErr == nil {
		if cfm, merr := xmMediaPickChannelMap(rawCF, channel, cfIdx, "Camera.ClearFog"); merr == nil {
			options["ClearFog"] = xmMediaCloneMap(cfm)
			if v, exists := cfm["enable"]; exists {
				if b, bok := xmMediaToBool(v); bok {
					options["ClearFogEnable"] = b
				}
			} else if v, exists := cfm["Enable"]; exists {
				if b, bok := xmMediaToBool(v); bok {
					options["ClearFogEnable"] = b
				}
			}
			if v, exists := cfm["level"]; exists {
				if n, nok := xmMediaToInt(v); nok {
					options["ClearFogLevel"] = n
				}
			} else if v, exists := cfm["Level"]; exists {
				if n, nok := xmMediaToInt(v); nok {
					options["ClearFogLevel"] = n
				}
			}
		}
	}

	return color, options, nil
}

// SetPicture performs lossless GET-modify-SET on AVEnc.VideoColor.[ch]
// (preserving both time segments and untouched sibling fields) and any
// applicable IPC ISP tables (Camera.Param.[ch], Camera.ParamEx.[ch],
// Camera.WhiteLight, Camera.ClearFog), then returns the live post-write state.
func (c *Client) SetPicture(ctx context.Context, channel int, colorChanges, optionsChanges map[string]any) (color, options map[string]any, err error) {
	if channel < 0 {
		return nil, nil, fmt.Errorf("xiongmai SetPicture: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return nil, nil, err
	}

	colorApplied := false
	if len(colorChanges) > 0 {
		if err := xmMediaMutateVideoColor(ctx, tr, channel, colorChanges); err != nil {
			return nil, nil, err
		}
		colorApplied = true
	}

	if len(optionsChanges) > 0 {
		paramChanges := map[string]any{}
		exChanges := map[string]any{}
		wlChanges := map[string]any{}
		cfChanges := map[string]any{}

		for k, v := range optionsChanges {
			switch {
			case xmCameraParamOptionKeys[k]:
				paramChanges[k] = v
			case xmCameraParamExOptionKeys[k]:
				exChanges[k] = v
			case xmWhiteLightOptionKeys[k]:
				wlChanges[k] = v
			case xmClearFogOptionKeys[k]:
				cfChanges[k] = v
			default:
				// Unknown ISP key defaults to Camera.Param.[ch] best-effort.
				paramChanges[k] = v
			}
		}

		var attempted, succeeded int
		var lastErr error
		allNotFound := true

		applyOpt := func(fn func() error) {
			attempted++
			if uerr := fn(); uerr != nil {
				lastErr = uerr
				if !isXMNotFoundErr(uerr) {
					allNotFound = false
				}
				return
			}
			succeeded++
		}

		if len(paramChanges) > 0 {
			applyOpt(func() error {
				return xmMediaMutateChannelMap(ctx, tr, "Camera.Param", channel, func(pm map[string]any) error {
					applyCameraParamChanges(pm, paramChanges)
					return nil
				})
			})
		}
		if len(exChanges) > 0 {
			applyOpt(func() error {
				return xmMediaMutateChannelMap(ctx, tr, "Camera.ParamEx", channel, func(exm map[string]any) error {
					applyCameraParamExChanges(exm, exChanges)
					return nil
				})
			})
		}
		if len(wlChanges) > 0 {
			applyOpt(func() error {
				return xmMediaMutateChannelMap(ctx, tr, "Camera.WhiteLight", channel, func(wlm map[string]any) error {
					applyWhiteLightChanges(wlm, wlChanges)
					return nil
				})
			})
		}
		if len(cfChanges) > 0 {
			applyOpt(func() error {
				return xmMediaMutateChannelMap(ctx, tr, "Camera.ClearFog", channel, func(cfm map[string]any) error {
					applyClearFogChanges(cfm, cfChanges)
					return nil
				})
			})
		}

		// If caller ONLY updated IPC options and every target failed:
		// - return ErrUnsupported when every table returned 607/609 (pure NVR)
		// - return the raw error when Ret=107 (authority denied) or transport failed.
		if !colorApplied && attempted > 0 && succeeded == 0 && lastErr != nil {
			if allNotFound {
				return nil, nil, xmMediaWrapUnsupported("SetPicture options", lastErr)
			}
			return nil, nil, lastErr
		}
		// Even when colorApplied is true, surface non-607/non-107 transport errors.
		if lastErr != nil && !isXMNotFoundErr(lastErr) && !isXMNoPowerErr(lastErr) {
			return nil, nil, lastErr
		}
	}

	return c.GetPicture(ctx, channel)
}

func xmMediaMutateVideoColor(ctx context.Context, tr Transport, channel int, changes map[string]any) error {
	applyFn := func(param map[string]any) {
		for k, v := range changes {
			targetKey := k
			switch k {
			case "Sharpness":
				targetKey = "Acutance"
			case "WhiteBalance":
				if _, hasLower := param["Whitebalance"]; hasLower {
					targetKey = "Whitebalance"
				}
			}
			if n, ok := xmMediaToInt(v); ok {
				switch targetKey {
				case "Brightness", "Contrast", "Saturation", "Hue", "Acutance", "Gain", "Whitebalance", "WhiteBalance":
					n = xmMediaClampInt(n, 0, 100)
				}
				xmMediaAssignPreservingType(param, targetKey, n)
			} else {
				xmMediaAssignPreservingType(param, targetKey, v)
			}
		}
	}

	idxName := fmt.Sprintf("AVEnc.VideoColor.[%d]", channel)
	if resp, err := tr.GetConfig(ctx, idxName); err == nil {
		if raw, ok := xmMediaExtractConfigVal(resp, idxName, "AVEnc.VideoColor"); ok {
			if _, param, perr := xmMediaExtractVideoColorParam(raw, channel, true); perr == nil {
				applyFn(param)
				if _, serr := tr.SetConfig(ctx, idxName, raw); serr == nil {
					return nil
				} else if !isXMNotFoundErr(serr) {
					return serr
				}
			}
		}
	} else if !isXMNotFoundErr(err) {
		return err
	}

	resp, err := tr.GetConfig(ctx, "AVEnc.VideoColor")
	if err != nil {
		if isXMNotFoundErr(err) {
			return xmMediaWrapUnsupported("AVEnc.VideoColor", err)
		}
		return err
	}
	raw, ok := xmMediaExtractConfigVal(resp, "AVEnc.VideoColor", "AVEnc.VideoColor")
	if !ok {
		return fmt.Errorf("xiongmai AVEnc.VideoColor: missing table in response")
	}
	_, param, err := xmMediaExtractVideoColorParam(raw, channel, false)
	if err != nil {
		return err
	}
	applyFn(param)
	_, err = tr.SetConfig(ctx, "AVEnc.VideoColor", raw)
	return err
}

func applyCameraParamChanges(pm, changes map[string]any) {
	for k, v := range changes {
		switch k {
		case "Flip":
			xmMediaAssignPreservingType(pm, "PictureFlip", v)
		case "Mirror":
			xmMediaAssignPreservingType(pm, "PictureMirror", v)
		case "AntiFlicker":
			xmMediaAssignPreservingType(pm, "RejectFlicker", v)
		case "BacklightMode":
			if _, hasBLC := pm["BLCMode"]; hasBLC {
				xmMediaAssignPreservingType(pm, "BLCMode", v)
			} else {
				xmMediaAssignPreservingType(pm, "BackLight", v)
			}
		default:
			xmMediaAssignPreservingType(pm, k, v)
		}
	}
}

func applyCameraParamExChanges(exm, changes map[string]any) {
	ensureBT := func() map[string]any {
		if bt, ok := exm["BroadTrends"].(map[string]any); ok {
			return bt
		}
		bt := map[string]any{"AutoGain": 50, "Mode": 0}
		exm["BroadTrends"] = bt
		return bt
	}
	for k, v := range changes {
		switch k {
		case "WDREnable":
			bt := ensureBT()
			if n, ok := xmMediaToInt(v); ok {
				xmMediaAssignPreservingType(bt, "Mode", n)
			}
		case "WideDynamicRange":
			bt := ensureBT()
			if n, ok := xmMediaToInt(v); ok {
				xmMediaAssignPreservingType(bt, "AutoGain", xmMediaClampInt(n, 0, 100))
			}
		case "CorridorMode", "Rotate90":
			xmMediaAssignPreservingType(exm, "CoridorMode", v)
		case "SmartIR":
			xmMediaAssignPreservingType(exm, "PreventOverExpo", v)
		case "HLC":
			if b, ok := xmMediaToBool(v); ok {
				if b {
					xmMediaAssignPreservingType(exm, "LightRestrainLevel", 50)
				} else {
					xmMediaAssignPreservingType(exm, "LightRestrainLevel", 0)
				}
			} else {
				xmMediaAssignPreservingType(exm, "LightRestrainLevel", v)
			}
		default:
			xmMediaAssignPreservingType(exm, k, v)
		}
	}
}

func applyWhiteLightChanges(wlm, changes map[string]any) {
	if sub, ok := changes["WhiteLight"].(map[string]any); ok {
		for k, v := range sub {
			xmMediaAssignPreservingType(wlm, k, v)
		}
	}
	for k, v := range changes {
		switch k {
		case "WhiteLight":
			// already applied above
		case "WhiteLightWorkMode":
			wlm["WorkMode"] = xmMediaToString(v)
		default:
			xmMediaAssignPreservingType(wlm, k, v)
		}
	}
}

func applyClearFogChanges(cfm, changes map[string]any) {
	if sub, ok := changes["ClearFog"].(map[string]any); ok {
		for k, v := range sub {
			xmMediaAssignPreservingType(cfm, k, v)
		}
	}
	for k, v := range changes {
		switch k {
		case "ClearFog":
			// already applied above
		case "ClearFogEnable":
			key := "enable"
			if _, hasUpper := cfm["Enable"]; hasUpper {
				key = "Enable"
			}
			xmMediaAssignPreservingType(cfm, key, v)
		case "ClearFogLevel":
			key := "level"
			if _, hasUpper := cfm["Level"]; hasUpper {
				key = "Level"
			}
			xmMediaAssignPreservingType(cfm, key, v)
		default:
			xmMediaAssignPreservingType(cfm, k, v)
		}
	}
}

// GetPictureCaps probes VideoColor, Camera.Param*, Camera.WhiteLight,
// Camera.ClearFog, and SystemFunction/Camera abilities to return accurate
// capability flags (cleanly marking IPC-only ISP controls false on pure NVRs).
func (c *Client) GetPictureCaps(ctx context.Context, channel int) (map[string]any, error) {
	if channel < 0 {
		return nil, fmt.Errorf("xiongmai GetPictureCaps: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return nil, err
	}

	caps := map[string]any{
		"colorMax":      100,
		"Brightness":    true,
		"Contrast":      true,
		"Saturation":    true,
		"Hue":           true,
		"Sharpness":     true,
		"Acutance":      true,
		"Gain":          true,
		"Whitebalance":  true,
		"CameraParam":   false,
		"CameraParamEx": false,
		"Flip":          false,
		"Mirror":        false,
		"DayNightColor": false,
		"WhiteBalance":  false,
		"BackLight":     false,
		"AntiFlicker":   false,
		"Exposure":      false,
		"IRCut":         false,
		"WDR":           false,
		"CorridorMode":  false,
		"WhiteLight":    false,
		"ClearFog":      false,
		"SmartIR":       false,
		"HLC":           false,
	}

	authLimited := false

	if _, rawParam, pIdx, perr := xmMediaGetIndexedOrFull(ctx, tr, "Camera.Param", channel); perr == nil {
		if pm, merr := xmMediaPickChannelMap(rawParam, channel, pIdx, "Camera.Param"); merr == nil {
			caps["CameraParam"] = true
			_, caps["Flip"] = pm["PictureFlip"]
			_, caps["Mirror"] = pm["PictureMirror"]
			_, caps["DayNightColor"] = pm["DayNightColor"]
			_, caps["WhiteBalance"] = pm["WhiteBalance"]
			_, hasBL := pm["BackLight"]
			_, hasBLC := pm["BLCMode"]
			caps["BackLight"] = hasBL || hasBLC
			_, caps["AntiFlicker"] = pm["RejectFlicker"]
			_, caps["Exposure"] = pm["ExposureParam"]
			_, caps["IRCut"] = pm["IRcutMode"]
		}
	} else if isXMNoPowerErr(perr) {
		authLimited = true
	}

	if _, rawEx, exIdx, exErr := xmMediaGetIndexedOrFull(ctx, tr, "Camera.ParamEx", channel); exErr == nil {
		if exm, merr := xmMediaPickChannelMap(rawEx, channel, exIdx, "Camera.ParamEx"); merr == nil {
			caps["CameraParamEx"] = true
			_, caps["WDR"] = exm["BroadTrends"]
			_, caps["CorridorMode"] = exm["CoridorMode"]
			_, caps["SmartIR"] = exm["PreventOverExpo"]
			_, caps["HLC"] = exm["LightRestrainLevel"]
		}
	} else if isXMNoPowerErr(exErr) {
		authLimited = true
	}

	if _, _, _, wlErr := xmMediaGetIndexedOrFull(ctx, tr, "Camera.WhiteLight", channel); wlErr == nil {
		caps["WhiteLight"] = true
	} else if isXMNoPowerErr(wlErr) {
		authLimited = true
	}

	if _, _, _, cfErr := xmMediaGetIndexedOrFull(ctx, tr, "Camera.ClearFog", channel); cfErr == nil {
		caps["ClearFog"] = true
	} else if isXMNoPowerErr(cfErr) {
		authLimited = true
	}

	// Best-effort Camera & SystemFunction abilities for supplemental flags.
	if camAb, err := tr.GetAbility(ctx, "Camera"); err == nil {
		if cm, ok := camAb["Camera"].(map[string]any); ok {
			if intFieldAny(cm, "SupportIntellDoubleLight") > 0 || boolFieldAny(cm, "SupportIntellDoubleLight") {
				caps["WhiteLight"] = true
			}
			if intFieldAny(cm, "SupportWDR") > 0 || boolFieldAny(cm, "SupportWDR") {
				caps["WDR"] = true
			}
			if intFieldAny(cm, "SupportClearFog") > 0 || boolFieldAny(cm, "SupportClearFog") {
				caps["ClearFog"] = true
			}
		}
	}
	if sf, err := tr.GetAbility(ctx, "SystemFunction"); err == nil {
		if sfm, ok := sf["SystemFunction"].(map[string]any); ok {
			if other, ok := sfm["OtherFunction"].(map[string]any); ok {
				if boolFieldAny(other, "SupportPCSetDoubleLight") {
					caps["WhiteLight"] = true
				}
			}
		}
	}

	if authLimited {
		caps["authorityLimited"] = true
	}
	return caps, nil
}

// ============================================================================
// 2. Record Schedule (Record.[ch] + General.General.OverWrite + WorkState + StorageInfo)
// ============================================================================

const (
	// Canonical Xiongmai RecordMode strings.
	RecordModeConfig = "ConfigRecord"
	RecordModeManual = "ManualRecord"
	RecordModeClosed = "ClosedRecord"

	// RecordMask* bits inside Record.[ch].Mask[day][period] (0x00000007 = all).
	RecordMaskRegular uint32 = 1 << 0 // bit0 = Regular / Continuous
	RecordMaskDetect  uint32 = 1 << 1 // bit1 = Detect / Motion
	RecordMaskAlarm   uint32 = 1 << 2 // bit2 = External Alarm
	RecordMaskAll     uint32 = RecordMaskRegular | RecordMaskDetect | RecordMaskAlarm
)

// RecordStorageSummary aggregates disk status and space from StorageInfo.
type RecordStorageSummary struct {
	DiskCount int   `json:"diskCount"`
	Status    int   `json:"status"` // 0 = healthy, >0 = non-zero partition status
	TotalMB   int64 `json:"totalMB"`
	FreeMB    int64 `json:"freeMB"`
	UsedMB    int64 `json:"usedMB"`
}

// RecordWorkState holds live recording & bitrate state from WorkState.ChannelState[ch]
// alongside aggregate disk capacity from StorageInfo.
type RecordWorkState struct {
	Supported   bool                 `json:"supported"`
	Recording   bool                 `json:"recording"`
	BitrateKbps int                  `json:"bitrateKbps"`
	Storage     RecordStorageSummary `json:"storage"`
}

// RecordSchedule models per-channel Xiongmai Record.[ch] configuration joined
// with General.General.OverWrite, live WorkState.ChannelState[ch], and StorageInfo.
// Day index follows Xiongmai/NetSDK convention: 0=Sunday, 1=Monday..6=Saturday.
type RecordSchedule struct {
	Channel      int             `json:"channel"`
	RecordMode   string          `json:"recordMode"`   // "ConfigRecord" | "ManualRecord" | "ClosedRecord"
	PacketLength int             `json:"packetLength"` // minutes (e.g. 60)
	PreRecord    int             `json:"preRecord"`    // seconds (e.g. 5)
	Redundancy   bool            `json:"redundancy"`
	Mask         [][]uint32      `json:"mask"`        // [7][6] bitmasks (bit0=Regular, bit1=Detect, bit2=Alarm)
	MaskHex      [][]string      `json:"maskHex"`     // [7][6] canonical "0x00000007"
	TimeSection  [][]string      `json:"timeSection"` // [7][6] "1 00:00:00-24:00:00"
	OverWrite    bool            `json:"overWrite"`   // General.General.OverWrite == "OverWrite"
	OverWriteRaw string          `json:"overWriteRaw,omitempty"`
	DeviceName   string          `json:"deviceName,omitempty"`
	WorkState    RecordWorkState `json:"workState"`
}

// RecordScheduleUpdate carries partial updates for SetRecordSchedule.
type RecordScheduleUpdate struct {
	RecordMode   *string    `json:"recordMode,omitempty"`
	PacketLength *int       `json:"packetLength,omitempty"` // 1..120 min
	PreRecord    *int       `json:"preRecord,omitempty"`    // 0..60 sec
	Redundancy   *bool      `json:"redundancy,omitempty"`
	Mask         [][]uint32 `json:"mask,omitempty"`        // [7][6]
	TimeSection  [][]string `json:"timeSection,omitempty"` // [7][6]
	OverWrite    *bool      `json:"overWrite,omitempty"`   // writes General.General.OverWrite
}

func xmMediaParseRecordMask(raw any) ([][]uint32, [][]string) {
	masks := make([][]uint32, 7)
	hexes := make([][]string, 7)
	days, _ := raw.([]any)
	for d := 0; d < 7; d++ {
		masks[d] = make([]uint32, 6)
		hexes[d] = make([]string, 6)
		var periods []any
		if d < len(days) {
			periods, _ = days[d].([]any)
		}
		for p := 0; p < 6; p++ {
			var v uint32
			if p < len(periods) {
				v, _ = xmMediaToUint32(periods[p])
			}
			masks[d][p] = v
			hexes[d][p] = xmMediaFormatHex32(v)
		}
	}
	return masks, hexes
}

func xmMediaParseTimeSection(raw any) [][]string {
	out := make([][]string, 7)
	days, _ := raw.([]any)
	for d := 0; d < 7; d++ {
		out[d] = make([]string, 6)
		var periods []any
		if d < len(days) {
			periods, _ = days[d].([]any)
		}
		for p := 0; p < 6; p++ {
			slot := "0 00:00:00-24:00:00"
			if p < len(periods) {
				if s := strings.TrimSpace(xmMediaToString(periods[p])); s != "" {
					slot = s
				}
			}
			out[d][p] = slot
		}
	}
	return out
}

func xmMediaMaskToWire(masks [][]uint32, existing any) []any {
	cur, _ := xmMediaParseRecordMask(existing)
	out := make([]any, 7)
	for d := 0; d < 7; d++ {
		row := make([]any, 6)
		for p := 0; p < 6; p++ {
			v := cur[d][p]
			if d < len(masks) && p < len(masks[d]) {
				v = masks[d][p]
			}
			row[p] = xmMediaFormatHex32(v)
		}
		out[d] = row
	}
	return out
}

func xmMediaTimeSectionToWire(ts [][]string, existing any) []any {
	cur := xmMediaParseTimeSection(existing)
	out := make([]any, 7)
	for d := 0; d < 7; d++ {
		row := make([]any, 6)
		for p := 0; p < 6; p++ {
			s := cur[d][p]
			if d < len(ts) && p < len(ts[d]) && strings.TrimSpace(ts[d][p]) != "" {
				s = strings.TrimSpace(ts[d][p])
			}
			row[p] = s
		}
		out[d] = row
	}
	return out
}

func xmMediaParseMBValue(v any) int64 {
	switch val := v.(type) {
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
			return 0
		}
		return int64(val)
	case int:
		if val < 0 {
			return 0
		}
		return int64(val)
	case int64:
		if val < 0 {
			return 0
		}
		return val
	case string:
		s := strings.TrimSpace(val)
		if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
			if n, err := strconv.ParseUint(s[2:], 16, 64); err == nil {
				return int64(n)
			}
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n >= 0 {
			return n
		}
	}
	return 0
}

func xmMediaFetchRecordWorkState(ctx context.Context, tr Transport, channel int) RecordWorkState {
	var ws RecordWorkState
	if resp, err := tr.GetInfo(ctx, "WorkState"); err == nil {
		if root, ok := resp["WorkState"].(map[string]any); ok {
			if arr, ok := root["ChannelState"].([]any); ok && channel >= 0 && channel < len(arr) {
				if chMap, ok := arr[channel].(map[string]any); ok {
					ws.Supported = true
					ws.BitrateKbps = intFieldAny(chMap, "Bitrate")
					ws.Recording = boolFieldAny(chMap, "Record")
				}
			}
		}
	}
	if resp, err := tr.GetInfo(ctx, "StorageInfo"); err == nil {
		if arr, ok := resp["StorageInfo"].([]any); ok {
			var sum RecordStorageSummary
			for _, item := range arr {
				disk, ok := item.(map[string]any)
				if !ok {
					continue
				}
				parts, _ := disk["Partition"].([]any)
				var diskTotal, diskFree int64
				for _, pRaw := range parts {
					pm, ok := pRaw.(map[string]any)
					if !ok {
						continue
					}
					diskTotal += xmMediaParseMBValue(pm["TotalSpace"])
					diskFree += xmMediaParseMBValue(pm["RemainSpace"])
					if st := intFieldAny(pm, "Status"); st != 0 && sum.Status == 0 {
						sum.Status = st
					}
				}
				if diskTotal > 0 {
					sum.DiskCount++
					sum.TotalMB += diskTotal
					sum.FreeMB += diskFree
				}
			}
			if sum.TotalMB >= sum.FreeMB {
				sum.UsedMB = sum.TotalMB - sum.FreeMB
			}
			ws.Storage = sum
		}
	}
	return ws
}

func normalizeXMRecordMode(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "configrecord", "config", "auto", "schedule":
		return RecordModeConfig, true
	case "manualrecord", "manual":
		return RecordModeManual, true
	case "closedrecord", "closed", "close", "off":
		return RecordModeClosed, true
	default:
		return "", false
	}
}

// GetRecordSchedule reads per-channel Record.[ch] (falling back to Record[ch]),
// General.General.OverWrite, live WorkState.ChannelState[ch], and StorageInfo.
func (c *Client) GetRecordSchedule(ctx context.Context, channel int) (RecordSchedule, error) {
	if channel < 0 {
		return RecordSchedule{}, fmt.Errorf("xiongmai GetRecordSchedule: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return RecordSchedule{}, err
	}

	_, rawRec, indexed, err := xmMediaGetIndexedOrFull(ctx, tr, "Record", channel)
	if err != nil {
		return RecordSchedule{}, err
	}
	recMap, err := xmMediaPickChannelMap(rawRec, channel, indexed, "Record")
	if err != nil {
		return RecordSchedule{}, err
	}

	masks, maskHex := xmMediaParseRecordMask(recMap["Mask"])
	ts := xmMediaParseTimeSection(recMap["TimeSection"])
	mode := strings.TrimSpace(stringFieldAny(recMap, "RecordMode"))
	if mode == "" {
		mode = RecordModeConfig
	}

	out := RecordSchedule{
		Channel:      channel,
		RecordMode:   mode,
		PacketLength: intFieldAny(recMap, "PacketLength"),
		PreRecord:    intFieldAny(recMap, "PreRecord"),
		Redundancy:   boolFieldAny(recMap, "Redundancy"),
		Mask:         masks,
		MaskHex:      maskHex,
		TimeSection:  ts,
		OverWrite:    true,
		WorkState:    xmMediaFetchRecordWorkState(ctx, tr, channel),
	}

	// Best-effort General.General for OverWrite & MachineName.
	if gResp, gerr := tr.GetConfig(ctx, "General.General"); gerr == nil {
		if gm, ok := gResp["General.General"].(map[string]any); ok {
			ow := strings.TrimSpace(stringFieldAny(gm, "OverWrite"))
			out.OverWriteRaw = ow
			if ow != "" {
				out.OverWrite = !strings.EqualFold(ow, "StopRecord")
			}
			out.DeviceName = strings.TrimSpace(stringFieldAny(gm, "MachineName"))
		}
	}

	return out, nil
}

// SetRecordSchedule performs lossless RMW on Record.[ch] and (when OverWrite is
// requested) General.General.OverWrite, then returns the live post-write state.
func (c *Client) SetRecordSchedule(ctx context.Context, channel int, upd RecordScheduleUpdate) (RecordSchedule, error) {
	if channel < 0 {
		return RecordSchedule{}, fmt.Errorf("xiongmai SetRecordSchedule: invalid channel %d", channel)
	}
	var normMode string
	if upd.RecordMode != nil {
		m, ok := normalizeXMRecordMode(*upd.RecordMode)
		if !ok {
			return RecordSchedule{}, fmt.Errorf("xiongmai SetRecordSchedule: invalid RecordMode %q", *upd.RecordMode)
		}
		normMode = m
	}
	if upd.PacketLength != nil && (*upd.PacketLength < 1 || *upd.PacketLength > 120) {
		return RecordSchedule{}, fmt.Errorf("xiongmai SetRecordSchedule: PacketLength %d out of range [1..120]", *upd.PacketLength)
	}
	if upd.PreRecord != nil && (*upd.PreRecord < 0 || *upd.PreRecord > 60) {
		return RecordSchedule{}, fmt.Errorf("xiongmai SetRecordSchedule: PreRecord %d out of range [0..60]", *upd.PreRecord)
	}

	tr, err := c.Transport(ctx)
	if err != nil {
		return RecordSchedule{}, err
	}

	needRecWrite := upd.RecordMode != nil || upd.PacketLength != nil || upd.PreRecord != nil ||
		upd.Redundancy != nil || len(upd.Mask) > 0 || len(upd.TimeSection) > 0
	if needRecWrite {
		if err := xmMediaMutateChannelMap(ctx, tr, "Record", channel, func(rec map[string]any) error {
			if normMode != "" {
				rec["RecordMode"] = normMode
			}
			if upd.PacketLength != nil {
				rec["PacketLength"] = *upd.PacketLength
			}
			if upd.PreRecord != nil {
				rec["PreRecord"] = *upd.PreRecord
			}
			if upd.Redundancy != nil {
				rec["Redundancy"] = *upd.Redundancy
			}
			if len(upd.Mask) > 0 {
				rec["Mask"] = xmMediaMaskToWire(upd.Mask, rec["Mask"])
			}
			if len(upd.TimeSection) > 0 {
				rec["TimeSection"] = xmMediaTimeSectionToWire(upd.TimeSection, rec["TimeSection"])
			}
			return nil
		}); err != nil {
			return RecordSchedule{}, err
		}
	}

	if upd.OverWrite != nil {
		gResp, gerr := tr.GetConfig(ctx, "General.General")
		if gerr != nil {
			if isXMNotFoundErr(gerr) {
				return RecordSchedule{}, xmMediaWrapUnsupported("General.General", gerr)
			}
			return RecordSchedule{}, gerr
		}
		gm, ok := gResp["General.General"].(map[string]any)
		if !ok {
			return RecordSchedule{}, fmt.Errorf("xiongmai General.General: missing object in response")
		}
		if *upd.OverWrite {
			gm["OverWrite"] = "OverWrite"
		} else {
			gm["OverWrite"] = "StopRecord"
		}
		if _, serr := tr.SetConfig(ctx, "General.General", gm); serr != nil {
			return RecordSchedule{}, serr
		}
	}

	return c.GetRecordSchedule(ctx, channel)
}

// ============================================================================
// 3. Audio & Active Deterrence
// ============================================================================

// AudioFormatSpec describes an audio codec/sample format from fVideo.AudioInFormat
// or 1360 TalkAudioFormat.
type AudioFormatSpec struct {
	BitRate    int    `json:"bitRate"`
	EncodeType string `json:"encodeType"` // "G711_ALAW" | "G711_ULAW" | "AAC"
	Codec      string `json:"codec"`      // normalized "G.711A" | "G.711U" | "AAC"
	SampleBit  int    `json:"sampleBit"`
	SampleRate int    `json:"sampleRate"`
}

// AudioConfig aggregates Xiongmai per-channel audio volume (fVideo.Volume.[ch]),
// input format (fVideo.AudioInFormat.[ch]), stream AudioEnable (AVEnc.Encode /
// Simplify.Encode), and 1360 TalkAudioFormat abilities.
type AudioConfig struct {
	Channel                int               `json:"channel"`
	VolumeSupported        bool              `json:"volumeSupported"`
	AudioMode              string            `json:"audioMode,omitempty"` // "Single" | "Stereo"
	LeftVolume             int               `json:"leftVolume"`          // 0..100
	RightVolume            int               `json:"rightVolume"`         // 0..100
	AudioInFormatSupported bool              `json:"audioInFormatSupported"`
	AudioInFormat          AudioFormatSpec   `json:"audioInFormat"`
	EncodeSupported        bool              `json:"encodeSupported"`
	MainAudioEnable        bool              `json:"mainAudioEnable"`
	MainAudioCodec         string            `json:"mainAudioCodec,omitempty"`
	ExtraAudioEnable       bool              `json:"extraAudioEnable"`
	ExtraAudioCodec        string            `json:"extraAudioCodec,omitempty"`
	TalkAudioFormats       []AudioFormatSpec `json:"talkAudioFormats,omitempty"`
	SupportedCodecs        []string          `json:"supportedCodecs,omitempty"`
}

// AudioConfigUpdate carries partial updates for SetAudioConfig.
type AudioConfigUpdate struct {
	AudioMode        *string `json:"audioMode,omitempty"`
	LeftVolume       *int    `json:"leftVolume,omitempty"`  // 0..100
	RightVolume      *int    `json:"rightVolume,omitempty"` // 0..100
	EncodeType       *string `json:"encodeType,omitempty"`  // "G711_ALAW"|"G711_ULAW"|"AAC" or normalized
	BitRate          *int    `json:"bitRate,omitempty"`
	SampleBit        *int    `json:"sampleBit,omitempty"`
	SampleRate       *int    `json:"sampleRate,omitempty"`
	MainAudioEnable  *bool   `json:"mainAudioEnable,omitempty"`
	MainAudioCodec   *string `json:"mainAudioCodec,omitempty"`
	ExtraAudioEnable *bool   `json:"extraAudioEnable,omitempty"`
	ExtraAudioCodec  *string `json:"extraAudioCodec,omitempty"`
}

func xmMediaEncodeAudioType(codec string) string {
	u := strings.ToUpper(strings.TrimSpace(codec))
	switch {
	case strings.Contains(u, "AAC"):
		return "AAC"
	case strings.Contains(u, "ULAW") || u == "G711U" || u == "G.711U" || u == "G.711MU" || u == "G711MU":
		return "G711_ULAW"
	case strings.Contains(u, "ALAW") || u == "G711A" || u == "G.711A":
		return "G711_ALAW"
	default:
		return strings.TrimSpace(codec)
	}
}

func xmMediaParseAudioFormatSpec(m map[string]any) AudioFormatSpec {
	encType := strings.TrimSpace(stringFieldAny(m, "EncodeType", "Compression"))
	return AudioFormatSpec{
		BitRate:    intFieldAny(m, "BitRate"),
		EncodeType: encType,
		Codec:      normalizeAudioCodec(encType),
		SampleBit:  intFieldAny(m, "SampleBit"),
		SampleRate: intFieldAny(m, "SampleRate"),
	}
}

func (c *Client) xmMediaFetchEncodeForAudio(ctx context.Context, tr Transport, channel int) (cfgName string, fullTbl any, chEntry map[string]any, err error) {
	fullTbl, chEntry, cfgName, err = c.fetchEncodeChannel(ctx, channel)
	if err == nil && chEntry != nil {
		return cfgName, fullTbl, chEntry, nil
	}
	// Try per-channel indexed AVEnc.Encode.[ch] before Simplify.Encode.
	idxEnc := fmt.Sprintf("AVEnc.Encode.[%d]", channel)
	if resp, ierr := tr.GetConfig(ctx, idxEnc); ierr == nil {
		if raw, ok := xmMediaExtractConfigVal(resp, idxEnc, "AVEnc.Encode"); ok {
			if entry, perr := xmMediaPickChannelMap(raw, channel, true, idxEnc); perr == nil {
				return idxEnc, raw, entry, nil
			}
		}
	}
	// Fallback to Simplify.Encode.[ch] / Simplify.Encode when AVEnc.Encode is absent or restricted.
	sName, raw, indexed, serr := xmMediaGetIndexedOrFull(ctx, tr, "Simplify.Encode", channel)
	if serr != nil {
		if err != nil {
			return cfgName, nil, nil, err
		}
		return sName, nil, nil, serr
	}
	entry, perr := xmMediaPickChannelMap(raw, channel, indexed, sName)
	if perr != nil {
		return sName, nil, nil, perr
	}
	return sName, raw, entry, nil
}

// GetAudioConfig reads fVideo.Volume.[ch], fVideo.AudioInFormat.[ch],
// AVEnc.Encode / Simplify.Encode AudioEnable (main & extra), and 1360
// TalkAudioFormat abilities.
func (c *Client) GetAudioConfig(ctx context.Context, channel int) (AudioConfig, error) {
	if channel < 0 {
		return AudioConfig{}, fmt.Errorf("xiongmai GetAudioConfig: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return AudioConfig{}, err
	}

	out := AudioConfig{Channel: channel}
	var anyOK bool
	var firstAuthErr error
	var firstErr error

	recordErr := func(e error) {
		if e == nil {
			return
		}
		if firstErr == nil {
			firstErr = e
		}
		if isXMNoPowerErr(e) && firstAuthErr == nil {
			firstAuthErr = e
		}
	}

	// 1. fVideo.Volume.[ch] (may return [{"AudioMode":"Single","LeftVolume":50,"RightVolume":50}])
	if _, rawVol, vIdx, verr := xmMediaGetIndexedOrFull(ctx, tr, "fVideo.Volume", channel); verr == nil {
		if vm, perr := xmMediaPickChannelMap(rawVol, channel, vIdx, "fVideo.Volume"); perr == nil {
			anyOK = true
			out.VolumeSupported = true
			out.AudioMode = strings.TrimSpace(stringFieldAny(vm, "AudioMode"))
			out.LeftVolume = intFieldAny(vm, "LeftVolume")
			out.RightVolume = intFieldAny(vm, "RightVolume")
		}
	} else {
		recordErr(verr)
	}

	// 2. fVideo.AudioInFormat.[ch] (returns 607 on some standalone IPCs)
	if _, rawFmt, fIdx, ferr := xmMediaGetIndexedOrFull(ctx, tr, "fVideo.AudioInFormat", channel); ferr == nil {
		if fm, perr := xmMediaPickChannelMap(rawFmt, channel, fIdx, "fVideo.AudioInFormat"); perr == nil {
			anyOK = true
			out.AudioInFormatSupported = true
			out.AudioInFormat = xmMediaParseAudioFormatSpec(fm)
		}
	} else {
		recordErr(ferr)
	}

	// 3. AVEnc.Encode / Simplify.Encode AudioEnable (main & extra)
	if _, _, chEntry, eerr := c.xmMediaFetchEncodeForAudio(ctx, tr, channel); eerr == nil && chEntry != nil {
		anyOK = true
		out.EncodeSupported = true
		if mainFmt, merr := extractFormatMap(chEntry, 0); merr == nil {
			out.MainAudioEnable = boolFieldAny(mainFmt, "AudioEnable")
			if aud, ok := mainFmt["Audio"].(map[string]any); ok {
				out.MainAudioCodec = normalizeAudioCodec(stringFieldAny(aud, "Compression"))
			}
		}
		if extraFmt, xerr := extractFormatMap(chEntry, 1); xerr == nil {
			out.ExtraAudioEnable = boolFieldAny(extraFmt, "AudioEnable")
			if aud, ok := extraFmt["Audio"].(map[string]any); ok {
				out.ExtraAudioCodec = normalizeAudioCodec(stringFieldAny(aud, "Compression"))
			}
		}
	} else {
		recordErr(eerr)
	}

	// 4. 1360 TalkAudioFormat
	seenCodecs := map[string]bool{}
	addCodec := func(c string) {
		if c == "" || seenCodecs[c] {
			return
		}
		seenCodecs[c] = true
		out.SupportedCodecs = append(out.SupportedCodecs, c)
	}
	if abResp, aerr := tr.GetAbility(ctx, "TalkAudioFormat"); aerr == nil {
		switch raw := abResp["TalkAudioFormat"].(type) {
		case []any:
			for _, item := range raw {
				if m, ok := item.(map[string]any); ok {
					spec := xmMediaParseAudioFormatSpec(m)
					out.TalkAudioFormats = append(out.TalkAudioFormats, spec)
					addCodec(spec.Codec)
				}
			}
		case map[string]any:
			spec := xmMediaParseAudioFormatSpec(raw)
			if spec.EncodeType != "" {
				out.TalkAudioFormats = append(out.TalkAudioFormats, spec)
				addCodec(spec.Codec)
			}
		}
	}
	if out.AudioInFormatSupported && out.AudioInFormat.Codec != "" {
		addCodec(out.AudioInFormat.Codec)
	}
	if out.MainAudioCodec != "" {
		addCodec(out.MainAudioCodec)
	}

	if !anyOK {
		if firstAuthErr != nil {
			return AudioConfig{}, firstAuthErr
		}
		if firstErr != nil {
			if isXMNotFoundErr(firstErr) {
				return AudioConfig{}, xmMediaWrapUnsupported("GetAudioConfig", firstErr)
			}
			return AudioConfig{}, firstErr
		}
		return AudioConfig{}, xmMediaWrapUnsupported("GetAudioConfig", nil)
	}

	return out, nil
}

// SetAudioConfig performs lossless RMW across fVideo.Volume.[ch],
// fVideo.AudioInFormat.[ch], and AVEnc.Encode / Simplify.Encode AudioEnable,
// then returns the live post-write AudioConfig.
func (c *Client) SetAudioConfig(ctx context.Context, channel int, upd AudioConfigUpdate) (AudioConfig, error) {
	if channel < 0 {
		return AudioConfig{}, fmt.Errorf("xiongmai SetAudioConfig: invalid channel %d", channel)
	}
	if upd.LeftVolume != nil && (*upd.LeftVolume < 0 || *upd.LeftVolume > 100) {
		return AudioConfig{}, fmt.Errorf("xiongmai SetAudioConfig: LeftVolume %d out of range [0..100]", *upd.LeftVolume)
	}
	if upd.RightVolume != nil && (*upd.RightVolume < 0 || *upd.RightVolume > 100) {
		return AudioConfig{}, fmt.Errorf("xiongmai SetAudioConfig: RightVolume %d out of range [0..100]", *upd.RightVolume)
	}

	tr, err := c.Transport(ctx)
	if err != nil {
		return AudioConfig{}, err
	}

	if upd.AudioMode != nil || upd.LeftVolume != nil || upd.RightVolume != nil {
		if err := xmMediaMutateChannelMap(ctx, tr, "fVideo.Volume", channel, func(vm map[string]any) error {
			if upd.AudioMode != nil {
				vm["AudioMode"] = strings.TrimSpace(*upd.AudioMode)
			}
			if upd.LeftVolume != nil {
				vm["LeftVolume"] = *upd.LeftVolume
			}
			if upd.RightVolume != nil {
				vm["RightVolume"] = *upd.RightVolume
			}
			return nil
		}); err != nil {
			return AudioConfig{}, err
		}
	}

	if upd.EncodeType != nil || upd.BitRate != nil || upd.SampleBit != nil || upd.SampleRate != nil {
		if err := xmMediaMutateChannelMap(ctx, tr, "fVideo.AudioInFormat", channel, func(fm map[string]any) error {
			if upd.EncodeType != nil {
				fm["EncodeType"] = xmMediaEncodeAudioType(*upd.EncodeType)
			}
			if upd.BitRate != nil {
				fm["BitRate"] = *upd.BitRate
			}
			if upd.SampleBit != nil {
				fm["SampleBit"] = *upd.SampleBit
			}
			if upd.SampleRate != nil {
				fm["SampleRate"] = *upd.SampleRate
			}
			return nil
		}); err != nil {
			return AudioConfig{}, err
		}
	}

	if upd.MainAudioEnable != nil || upd.MainAudioCodec != nil || upd.ExtraAudioEnable != nil || upd.ExtraAudioCodec != nil {
		cfgName, fullTbl, chEntry, err := c.xmMediaFetchEncodeForAudio(ctx, tr, channel)
		if err != nil {
			if isXMNotFoundErr(err) {
				return AudioConfig{}, xmMediaWrapUnsupported("AudioEncode", err)
			}
			return AudioConfig{}, err
		}
		if upd.MainAudioEnable != nil || upd.MainAudioCodec != nil {
			mainFmt, merr := extractFormatMap(chEntry, 0)
			if merr != nil {
				return AudioConfig{}, merr
			}
			if upd.MainAudioEnable != nil {
				mainFmt["AudioEnable"] = *upd.MainAudioEnable
			}
			if upd.MainAudioCodec != nil {
				aud, ok := mainFmt["Audio"].(map[string]any)
				if !ok {
					aud = map[string]any{}
					mainFmt["Audio"] = aud
				}
				aud["Compression"] = xmMediaEncodeAudioType(*upd.MainAudioCodec)
			}
		}
		if upd.ExtraAudioEnable != nil || upd.ExtraAudioCodec != nil {
			extraFmt, xerr := extractFormatMap(chEntry, 1)
			if xerr != nil {
				return AudioConfig{}, xerr
			}
			if upd.ExtraAudioEnable != nil {
				extraFmt["AudioEnable"] = *upd.ExtraAudioEnable
			}
			if upd.ExtraAudioCodec != nil {
				aud, ok := extraFmt["Audio"].(map[string]any)
				if !ok {
					aud = map[string]any{}
					extraFmt["Audio"] = aud
				}
				aud["Compression"] = xmMediaEncodeAudioType(*upd.ExtraAudioCodec)
			}
		}
		if _, err := tr.SetConfig(ctx, cfgName, fullTbl); err != nil {
			return AudioConfig{}, err
		}
	}

	return c.GetAudioConfig(ctx, channel)
}

// DeterrenceState holds active deterrence (WhiteLight & AlarmVoiceTips)
// capability and live state for a Xiongmai device/channel.
type DeterrenceState struct {
	Channel          int    `json:"channel"`
	Supported        bool   `json:"supported"`
	SupportedLight   bool   `json:"supportedLight"`
	SupportedSpeaker bool   `json:"supportedSpeaker"`
	LightOn          bool   `json:"lightOn"`
	SpeakerOn        bool   `json:"speakerOn"`
	WorkMode         string `json:"workMode,omitempty"` // "Open" | "Close" | "Auto" | "Intelligent"
}

func xmMediaQueryDeterrenceFlags(ctx context.Context, tr Transport) (doubleLight, voiceTips bool) {
	if resp, err := tr.GetAbility(ctx, "SystemFunction"); err == nil {
		if sf, ok := resp["SystemFunction"].(map[string]any); ok {
			if other, ok := sf["OtherFunction"].(map[string]any); ok {
				doubleLight = boolFieldAny(other, "SupportPCSetDoubleLight")
				voiceTips = boolFieldAny(other, "SupportAlarmVoiceTips")
			}
		}
	}
	if !doubleLight {
		if resp, err := tr.GetAbility(ctx, "Camera"); err == nil {
			if cm, ok := resp["Camera"].(map[string]any); ok {
				if intFieldAny(cm, "SupportIntellDoubleLight") > 0 || boolFieldAny(cm, "SupportIntellDoubleLight") {
					doubleLight = true
				}
			}
		}
	}
	return doubleLight, voiceTips
}

// GetDeterrence reads Camera.WhiteLight and SystemFunction.OtherFunction
// ({SupportPCSetDoubleLight, SupportAlarmVoiceTips}). Returns ErrUnsupported
// cleanly on pure NVRs where Camera.WhiteLight returns Ret=607 and neither
// active-deterrence capability flag is present.
func (c *Client) GetDeterrence(ctx context.Context, channel int) (DeterrenceState, error) {
	if channel < 0 {
		return DeterrenceState{}, fmt.Errorf("xiongmai GetDeterrence: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return DeterrenceState{}, err
	}

	capLight, capSpeaker := xmMediaQueryDeterrenceFlags(ctx, tr)
	st := DeterrenceState{
		Channel:          channel,
		SupportedLight:   capLight,
		SupportedSpeaker: capSpeaker,
	}

	_, rawWL, wlIdx, wlErr := xmMediaGetIndexedOrFull(ctx, tr, "Camera.WhiteLight", channel)
	if wlErr == nil {
		if wlm, perr := xmMediaPickChannelMap(rawWL, channel, wlIdx, "Camera.WhiteLight"); perr == nil {
			st.SupportedLight = true
			st.WorkMode = strings.TrimSpace(stringFieldAny(wlm, "WorkMode"))
			st.LightOn = strings.EqualFold(st.WorkMode, "Open")
		}
	} else if isXMNoPowerErr(wlErr) {
		return DeterrenceState{}, wlErr
	} else if !isXMNotFoundErr(wlErr) {
		return DeterrenceState{}, wlErr
	}

	if st.SupportedSpeaker {
		if _, rawMD, mdIdx, mdErr := xmMediaGetIndexedOrFull(ctx, tr, "Detect.MotionDetect", channel); mdErr == nil {
			if mdm, perr := xmMediaPickChannelMap(rawMD, channel, mdIdx, "Detect.MotionDetect"); perr == nil {
				if eh, ok := mdm["EventHandler"].(map[string]any); ok {
					st.SpeakerOn = boolFieldAny(eh, "VoiceEnable")
				}
			}
		}
	}

	st.Supported = st.SupportedLight || st.SupportedSpeaker
	if !st.Supported {
		return st, xmMediaWrapUnsupported("GetDeterrence", wlErr)
	}
	return st, nil
}

// TriggerDeterrence toggles active deterrence light ("light") and/or alarm
// voice tips ("speaker") or both ("all"). Returns ErrUnsupported cleanly when
// unsupported on pure NVRs (Ret=607).
func (c *Client) TriggerDeterrence(ctx context.Context, channel int, target string, enable bool) (DeterrenceState, error) {
	if channel < 0 {
		return DeterrenceState{}, fmt.Errorf("xiongmai TriggerDeterrence: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return DeterrenceState{}, err
	}

	norm := strings.ToLower(strings.TrimSpace(target))
	wantLight := false
	wantSpeaker := false
	switch norm {
	case "light", "whitelight", "led":
		wantLight = true
	case "speaker", "siren", "voice", "audio":
		wantSpeaker = true
	case "all", "both":
		wantLight = true
		wantSpeaker = true
	default:
		return DeterrenceState{}, fmt.Errorf("xiongmai TriggerDeterrence: unknown target %q (want light, speaker, or all)", target)
	}

	_, capSpeaker := xmMediaQueryDeterrenceFlags(ctx, tr)
	didAny := false
	var lastNotFound error

	if wantLight {
		mode := "Close"
		if enable {
			mode = "Open"
		}
		lerr := xmMediaMutateChannelMap(ctx, tr, "Camera.WhiteLight", channel, func(wlm map[string]any) error {
			wlm["WorkMode"] = mode
			return nil
		})
		if lerr != nil {
			if isXMNotFoundErr(lerr) {
				lastNotFound = lerr
				if !wantSpeaker {
					return DeterrenceState{}, xmMediaWrapUnsupported("TriggerDeterrence(light)", lerr)
				}
			} else {
				return DeterrenceState{}, lerr
			}
		} else {
			didAny = true
		}
	}

	if wantSpeaker {
		if !capSpeaker {
			if !didAny {
				return DeterrenceState{}, xmMediaWrapUnsupported("TriggerDeterrence(speaker)", nil)
			}
		} else {
			serr := xmMediaMutateChannelMap(ctx, tr, "Detect.MotionDetect", channel, func(mdm map[string]any) error {
				eh, ok := mdm["EventHandler"].(map[string]any)
				if !ok {
					eh = map[string]any{}
					mdm["EventHandler"] = eh
				}
				eh["VoiceEnable"] = enable
				return nil
			})
			if serr != nil {
				if isXMNotFoundErr(serr) {
					lastNotFound = serr
					if !didAny {
						return DeterrenceState{}, xmMediaWrapUnsupported("TriggerDeterrence(speaker)", serr)
					}
				} else {
					return DeterrenceState{}, serr
				}
			} else {
				didAny = true
			}
		}
	}

	if !didAny {
		return DeterrenceState{}, xmMediaWrapUnsupported("TriggerDeterrence", lastNotFound)
	}
	return c.GetDeterrence(ctx, channel)
}

// ============================================================================
// 4. Full OSD & Privacy Mask (0..8192 <-> 704x576 PAL Canvas)
// ============================================================================

const (
	// XMWidgetCanvasMax is Xiongmai's normalized VideoWidget coordinate maximum.
	XMWidgetCanvasMax = 8192
	// CanonicalPALWidth and CanonicalPALHeight are kspcam's canonical PAL canvas
	// dimensions used by /api/osd-config and /api/privacy-mask.
	CanonicalPALWidth  = 704
	CanonicalPALHeight = 576
	// DefaultBlindCoverNum is the default privacy-mask zone cap when 1360
	// BlindCapability.BlindCoverNum is absent.
	DefaultBlindCoverNum = 4
)

// Scale8192ToCanvas scales a Xiongmai 0..8192 coordinate onto [0..canvasMax].
func Scale8192ToCanvas(val, canvasMax int) int {
	if val <= 0 || canvasMax <= 0 {
		return 0
	}
	if val >= XMWidgetCanvasMax {
		return canvasMax
	}
	return xmMediaClampInt(int(math.Round(float64(val)*float64(canvasMax)/float64(XMWidgetCanvasMax))), 0, canvasMax)
}

// ScaleCanvasTo8192 scales a PAL canvas coordinate onto Xiongmai's 0..8192 space.
func ScaleCanvasTo8192(val, canvasMax int) int {
	if val <= 0 || canvasMax <= 0 {
		return 0
	}
	if val >= canvasMax {
		return XMWidgetCanvasMax
	}
	return xmMediaClampInt(int(math.Round(float64(val)*float64(XMWidgetCanvasMax)/float64(canvasMax))), 0, XMWidgetCanvasMax)
}

// PrivacyMaskZone represents one rectangular shelter mask in 704x576 PAL space
// along with its native Xiongmai [left, top, right, bottom] 0..8192 rect.
type PrivacyMaskZone struct {
	X      int    `json:"x"`      // 0..704 PAL
	Y      int    `json:"y"`      // 0..576 PAL
	W      int    `json:"w"`      // 1..704 PAL
	H      int    `json:"h"`      // 1..576 PAL
	RawPos [4]int `json:"rawPos"` // [left, top, right, bottom] in 0..8192
}

// PrivacyMaskFromXM8192 converts a Xiongmai Covers[i].RelativePos
// ([left, top, right, bottom] in 0..8192) into a 704x576 PAL PrivacyMaskZone.
func PrivacyMaskFromXM8192(relPos [4]int) PrivacyMaskZone {
	l := xmMediaClampInt(relPos[0], 0, XMWidgetCanvasMax)
	t := xmMediaClampInt(relPos[1], 0, XMWidgetCanvasMax)
	r := xmMediaClampInt(relPos[2], 0, XMWidgetCanvasMax)
	b := xmMediaClampInt(relPos[3], 0, XMWidgetCanvasMax)
	if r < l {
		l, r = r, l
	}
	if b < t {
		t, b = b, t
	}
	x1 := Scale8192ToCanvas(l, CanonicalPALWidth)
	y1 := Scale8192ToCanvas(t, CanonicalPALHeight)
	x2 := Scale8192ToCanvas(r, CanonicalPALWidth)
	y2 := Scale8192ToCanvas(b, CanonicalPALHeight)
	if r > l && x2 <= x1 {
		if x1 < CanonicalPALWidth {
			x2 = x1 + 1
		} else {
			x1 = CanonicalPALWidth - 1
			x2 = CanonicalPALWidth
		}
	}
	if b > t && y2 <= y1 {
		if y1 < CanonicalPALHeight {
			y2 = y1 + 1
		} else {
			y1 = CanonicalPALHeight - 1
			y2 = CanonicalPALHeight
		}
	}
	return PrivacyMaskZone{
		X:      x1,
		Y:      y1,
		W:      x2 - x1,
		H:      y2 - y1,
		RawPos: [4]int{l, t, r, b},
	}
}

// PrivacyMaskToXM8192 converts a 704x576 PAL PrivacyMaskZone (X, Y, W, H) into
// Xiongmai's 0..8192 [left, top, right, bottom] RelativePos array.
func PrivacyMaskToXM8192(z PrivacyMaskZone) [4]int {
	x1 := xmMediaClampInt(z.X, 0, CanonicalPALWidth)
	y1 := xmMediaClampInt(z.Y, 0, CanonicalPALHeight)
	x2 := xmMediaClampInt(z.X+z.W, x1, CanonicalPALWidth)
	y2 := xmMediaClampInt(z.Y+z.H, y1, CanonicalPALHeight)
	l := ScaleCanvasTo8192(x1, CanonicalPALWidth)
	t := ScaleCanvasTo8192(y1, CanonicalPALHeight)
	r := ScaleCanvasTo8192(x2, CanonicalPALWidth)
	b := ScaleCanvasTo8192(y2, CanonicalPALHeight)
	if z.W > 0 && r <= l {
		r = xmMediaClampInt(l+1, 1, XMWidgetCanvasMax)
	}
	if z.H > 0 && b <= t {
		b = xmMediaClampInt(t+1, 1, XMWidgetCanvasMax)
	}
	return [4]int{l, t, r, b}
}

// WidgetAttribute represents ChannelTitleAttribute or TimeTitleAttribute inside
// AVEnc.VideoWidget.[ch].
type WidgetAttribute struct {
	EncodeBlend  bool   `json:"encodeBlend"`
	PreviewBlend bool   `json:"previewBlend"`
	RelativePos  [4]int `json:"relativePos"` // [x, y, w, h] in 0..8192
	X            int    `json:"x"`           // 0..704 PAL
	Y            int    `json:"y"`           // 0..576 PAL
}

// FullOSDConfig models Xiongmai full OSD configuration from
// AVEnc.VideoWidget.[ch], ChannelTitle, General.Location, and General.General.
type FullOSDConfig struct {
	Channel       int             `json:"channel"`
	ChannelName   string          `json:"channelName"`
	ChannelTitle  WidgetAttribute `json:"channelTitle"`
	TimeTitle     WidgetAttribute `json:"timeTitle"`
	DateFormat    string          `json:"dateFormat"`    // "YYMMDD" | "MMDDYY" | "DDMMYY"
	DateSeparator string          `json:"dateSeparator"` // "-" | "/" | "."
	TimeFormat    string          `json:"timeFormat"`    // "24" | "12"
	FontSize      int             `json:"fontSize"`
}

// FullOSDUpdate carries partial updates for SetFullOSD.
type FullOSDUpdate struct {
	ChannelName      *string `json:"channelName,omitempty"`
	ShowChannelTitle *bool   `json:"showChannelTitle,omitempty"`
	ChannelTitleX    *int    `json:"channelTitleX,omitempty"` // 0..704 PAL (or native 0..8192 if >704)
	ChannelTitleY    *int    `json:"channelTitleY,omitempty"` // 0..576 PAL (or native 0..8192 if >576)
	ChannelTitlePos  *[4]int `json:"channelTitlePos,omitempty"`
	ShowTimeTitle    *bool   `json:"showTimeTitle,omitempty"`
	TimeTitleX       *int    `json:"timeTitleX,omitempty"` // 0..704 PAL (or native 0..8192 if >704)
	TimeTitleY       *int    `json:"timeTitleY,omitempty"` // 0..576 PAL (or native 0..8192 if >576)
	TimeTitlePos     *[4]int `json:"timeTitlePos,omitempty"`
	DateFormat       *string `json:"dateFormat,omitempty"`
	DateSeparator    *string `json:"dateSeparator,omitempty"`
	TimeFormat       *string `json:"timeFormat,omitempty"`
	FontSize         *int    `json:"fontSize,omitempty"`
}

func xmMediaParseRelPos(v any) [4]int {
	var pos [4]int
	arr, ok := v.([]any)
	if !ok {
		return pos
	}
	for i := 0; i < 4 && i < len(arr); i++ {
		if n, ok := xmMediaToInt(arr[i]); ok {
			pos[i] = n
		}
	}
	return pos
}

func xmMediaRelPosToAny(pos [4]int) []any {
	return []any{pos[0], pos[1], pos[2], pos[3]}
}

func xmMediaParseWidgetAttr(m map[string]any) WidgetAttribute {
	if m == nil {
		return WidgetAttribute{}
	}
	pos := xmMediaParseRelPos(m["RelativePos"])
	return WidgetAttribute{
		EncodeBlend:  boolFieldAny(m, "EncodeBlend"),
		PreviewBlend: boolFieldAny(m, "PreviewBlend"),
		RelativePos:  pos,
		X:            Scale8192ToCanvas(pos[0], CanonicalPALWidth),
		Y:            Scale8192ToCanvas(pos[1], CanonicalPALHeight),
	}
}

func xmMediaCoordTo8192(val, palMax int) int {
	if val <= 0 {
		return 0
	}
	if val > palMax {
		return xmMediaClampInt(val, 0, XMWidgetCanvasMax)
	}
	return ScaleCanvasTo8192(val, palMax)
}

func xmMediaUpdateWidgetAttr(parent map[string]any, key string, show *bool, newX, newY *int, explicitPos *[4]int) {
	attr, ok := parent[key].(map[string]any)
	if !ok {
		attr = map[string]any{
			"BackColor":    "0x00000000",
			"EncodeBlend":  true,
			"FrontColor":   "0xFFFFFFFF",
			"PreviewBlend": true,
			"RelativePos":  []any{0, 0, 0, 0},
		}
		parent[key] = attr
	}
	if show != nil {
		attr["EncodeBlend"] = *show
		attr["PreviewBlend"] = *show
	}
	if explicitPos != nil {
		pos := *explicitPos
		for i := range pos {
			pos[i] = xmMediaClampInt(pos[i], 0, XMWidgetCanvasMax)
		}
		attr["RelativePos"] = xmMediaRelPosToAny(pos)
	} else if newX != nil || newY != nil {
		pos := xmMediaParseRelPos(attr["RelativePos"])
		if newX != nil {
			pos[0] = xmMediaCoordTo8192(*newX, CanonicalPALWidth)
		}
		if newY != nil {
			pos[1] = xmMediaCoordTo8192(*newY, CanonicalPALHeight)
		}
		attr["RelativePos"] = xmMediaRelPosToAny(pos)
	}
}

// GetFullOSD reads AVEnc.VideoWidget.[ch], ChannelTitle, General.Location
// (DateFormat, DateSeparator, TimeFormat), and General.General.FontSize.
func (c *Client) GetFullOSD(ctx context.Context, channel int) (FullOSDConfig, error) {
	if channel < 0 {
		return FullOSDConfig{}, fmt.Errorf("xiongmai GetFullOSD: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return FullOSDConfig{}, err
	}

	_, rawW, wIdx, wErr := xmMediaGetIndexedOrFull(ctx, tr, "AVEnc.VideoWidget", channel)
	if wErr != nil {
		return FullOSDConfig{}, wErr
	}
	wm, err := xmMediaPickChannelMap(rawW, channel, wIdx, "AVEnc.VideoWidget")
	if err != nil {
		return FullOSDConfig{}, err
	}

	out := FullOSDConfig{
		Channel: channel,
	}
	if ctObj, ok := wm["ChannelTitle"].(map[string]any); ok {
		out.ChannelName = stringFieldAny(ctObj, "Name")
	}
	if titles, terr := c.GetChannelTitles(ctx); terr == nil && channel < len(titles) {
		if titles[channel] != "" || out.ChannelName == "" {
			out.ChannelName = titles[channel]
		}
	}
	if cta, ok := wm["ChannelTitleAttribute"].(map[string]any); ok {
		out.ChannelTitle = xmMediaParseWidgetAttr(cta)
	}
	if tta, ok := wm["TimeTitleAttribute"].(map[string]any); ok {
		out.TimeTitle = xmMediaParseWidgetAttr(tta)
	}

	// Best-effort General.Location
	if locResp, lerr := tr.GetConfig(ctx, "General.Location"); lerr == nil {
		if lm, ok := locResp["General.Location"].(map[string]any); ok {
			out.DateFormat = strings.TrimSpace(stringFieldAny(lm, "DateFormat"))
			out.DateSeparator = strings.TrimSpace(stringFieldAny(lm, "DateSeparator"))
			out.TimeFormat = strings.TrimSpace(stringFieldAny(lm, "TimeFormat"))
		}
	}

	// Best-effort General.General.FontSize
	if genResp, gerr := tr.GetConfig(ctx, "General.General"); gerr == nil {
		if gm, ok := genResp["General.General"].(map[string]any); ok {
			out.FontSize = intFieldAny(gm, "FontSize")
		}
	}

	return out, nil
}

// SetFullOSD performs lossless RMW on AVEnc.VideoWidget.[ch] (preserving
// Covers[] and all sibling keys), ChannelTitle, General.Location, and
// General.General.FontSize, then returns the live post-write FullOSDConfig.
func (c *Client) SetFullOSD(ctx context.Context, channel int, upd FullOSDUpdate) (FullOSDConfig, error) {
	if channel < 0 {
		return FullOSDConfig{}, fmt.Errorf("xiongmai SetFullOSD: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return FullOSDConfig{}, err
	}

	if upd.ChannelName != nil {
		if err := c.SetChannelName(ctx, channel, *upd.ChannelName); err != nil {
			return FullOSDConfig{}, err
		}
	}

	needWidget := upd.ChannelName != nil ||
		upd.ShowChannelTitle != nil || upd.ChannelTitleX != nil || upd.ChannelTitleY != nil || upd.ChannelTitlePos != nil ||
		upd.ShowTimeTitle != nil || upd.TimeTitleX != nil || upd.TimeTitleY != nil || upd.TimeTitlePos != nil
	if needWidget {
		if err := xmMediaMutateChannelMap(ctx, tr, "AVEnc.VideoWidget", channel, func(wm map[string]any) error {
			if upd.ChannelName != nil {
				if ctObj, ok := wm["ChannelTitle"].(map[string]any); ok {
					name := *upd.ChannelName
					if len(name) > 64 {
						name = name[:64]
					}
					ctObj["Name"] = name
				}
			}
			if upd.ShowChannelTitle != nil || upd.ChannelTitleX != nil || upd.ChannelTitleY != nil || upd.ChannelTitlePos != nil {
				xmMediaUpdateWidgetAttr(wm, "ChannelTitleAttribute", upd.ShowChannelTitle, upd.ChannelTitleX, upd.ChannelTitleY, upd.ChannelTitlePos)
			}
			if upd.ShowTimeTitle != nil || upd.TimeTitleX != nil || upd.TimeTitleY != nil || upd.TimeTitlePos != nil {
				xmMediaUpdateWidgetAttr(wm, "TimeTitleAttribute", upd.ShowTimeTitle, upd.TimeTitleX, upd.TimeTitleY, upd.TimeTitlePos)
			}
			return nil
		}); err != nil {
			return FullOSDConfig{}, err
		}
	}

	if upd.DateFormat != nil || upd.DateSeparator != nil || upd.TimeFormat != nil {
		locResp, lerr := tr.GetConfig(ctx, "General.Location")
		if lerr != nil {
			if isXMNotFoundErr(lerr) {
				return FullOSDConfig{}, xmMediaWrapUnsupported("General.Location", lerr)
			}
			return FullOSDConfig{}, lerr
		}
		lm, ok := locResp["General.Location"].(map[string]any)
		if !ok {
			return FullOSDConfig{}, fmt.Errorf("xiongmai General.Location: missing object in response")
		}
		if upd.DateFormat != nil {
			lm["DateFormat"] = strings.TrimSpace(*upd.DateFormat)
		}
		if upd.DateSeparator != nil {
			lm["DateSeparator"] = strings.TrimSpace(*upd.DateSeparator)
		}
		if upd.TimeFormat != nil {
			lm["TimeFormat"] = strings.TrimSpace(*upd.TimeFormat)
		}
		if _, serr := tr.SetConfig(ctx, "General.Location", lm); serr != nil {
			return FullOSDConfig{}, serr
		}
	}

	if upd.FontSize != nil {
		genResp, gerr := tr.GetConfig(ctx, "General.General")
		if gerr != nil {
			if isXMNotFoundErr(gerr) {
				return FullOSDConfig{}, xmMediaWrapUnsupported("General.General", gerr)
			}
			return FullOSDConfig{}, gerr
		}
		gm, ok := genResp["General.General"].(map[string]any)
		if !ok {
			return FullOSDConfig{}, fmt.Errorf("xiongmai General.General: missing object in response")
		}
		gm["FontSize"] = *upd.FontSize
		if _, serr := tr.SetConfig(ctx, "General.General", gm); serr != nil {
			return FullOSDConfig{}, serr
		}
	}

	return c.GetFullOSD(ctx, channel)
}

// PrivacyMaskConfig holds Xiongmai privacy-mask zones from
// AVEnc.VideoWidget.[ch].Covers[0..N] converted to 704x576 PAL canvas.
type PrivacyMaskConfig struct {
	Channel  int               `json:"channel"`
	Enabled  bool              `json:"enabled"`
	MaxZones int               `json:"maxZones"` // from 1360 BlindCapability.BlindCoverNum, default 4
	CanvasW  int               `json:"canvasW"`  // 704
	CanvasH  int               `json:"canvasH"`  // 576
	Zones    []PrivacyMaskZone `json:"zones"`
}

// PrivacyMaskUpdate carries partial updates for SetPrivacyMask.
type PrivacyMaskUpdate struct {
	Enabled *bool              `json:"enabled,omitempty"`
	Zones   *[]PrivacyMaskZone `json:"zones,omitempty"` // nil preserves zones; empty slice clears
}

func xmMediaQueryBlindCoverNum(ctx context.Context, tr Transport) int {
	resp, err := tr.GetAbility(ctx, "BlindCapability")
	if err != nil {
		return DefaultBlindCoverNum
	}
	switch v := resp["BlindCapability"].(type) {
	case map[string]any:
		if n := intFieldAny(v, "BlindCoverNum"); n > 0 {
			return n
		}
	case []any:
		if len(v) > 0 {
			if m, ok := v[0].(map[string]any); ok {
				if n := intFieldAny(m, "BlindCoverNum"); n > 0 {
					return n
				}
			}
		}
	}
	return DefaultBlindCoverNum
}

func xmMediaGetVideoWidgetMap(ctx context.Context, tr Transport, channel int) (map[string]any, error) {
	_, rawW, wIdx, wErr := xmMediaGetIndexedOrFull(ctx, tr, "AVEnc.VideoWidget", channel)
	if wErr == nil {
		if wm, err := xmMediaPickChannelMap(rawW, channel, wIdx, "AVEnc.VideoWidget"); err == nil {
			return wm, nil
		}
	} else if !isXMNotFoundErr(wErr) {
		return nil, wErr
	}
	// Fallback for legacy Sofia firmwares that expose fVideo.VideoWidget instead of AVEnc.VideoWidget.
	_, rawF, fIdx, fErr := xmMediaGetIndexedOrFull(ctx, tr, "fVideo.VideoWidget", channel)
	if fErr == nil {
		if wm, err := xmMediaPickChannelMap(rawF, channel, fIdx, "fVideo.VideoWidget"); err == nil {
			return wm, nil
		}
	}
	if wErr != nil {
		return nil, wErr
	}
	return nil, fmt.Errorf("xiongmai VideoWidget: channel %d missing in response", channel)
}

func xmMediaMutateVideoWidgetMap(ctx context.Context, tr Transport, channel int, mutate func(map[string]any) error) error {
	err := xmMediaMutateChannelMap(ctx, tr, "AVEnc.VideoWidget", channel, mutate)
	if err == nil || !isXMNotFoundErr(err) {
		return err
	}
	return xmMediaMutateChannelMap(ctx, tr, "fVideo.VideoWidget", channel, mutate)
}

func xmMediaParseCoverRelPos(cm map[string]any) [4]int {
	if raw, ok := cm["RelativePos"]; ok && raw != nil {
		return xmMediaParseRelPos(raw)
	}
	if raw, ok := cm["Rect"]; ok && raw != nil {
		return xmMediaParseRelPos(raw)
	}
	return [4]int{}
}

// xmMediaIsTransparentColor reports whether a Xiongmai ARGB/ABGR hex color
// string or integer has zero alpha (e.g. "0x00000000" or missing/empty), which
// renders privacy mask rectangles invisible on Sofia/XMEye firmware.
func xmMediaIsTransparentColor(v any) bool {
	if v == nil {
		return true
	}
	u, ok := xmMediaToUint32(v)
	if !ok {
		return true
	}
	return (u >> 24) == 0
}

func xmMediaEnsureOpaqueCoverColors(cm map[string]any) {
	if xmMediaIsTransparentColor(cm["BackColor"]) {
		cm["BackColor"] = "0xFF000000"
	}
	if xmMediaIsTransparentColor(cm["FrontColor"]) {
		cm["FrontColor"] = "0xFF000000"
	}
}

// GetPrivacyMask reads AVEnc.VideoWidget.[ch].Covers[] (with fVideo.VideoWidget
// fallback), CoversNum, and 1360 BlindCapability, converting active cover
// rectangles from 0..8192 into 704x576 PAL coordinates.
func (c *Client) GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error) {
	if channel < 0 {
		return PrivacyMaskConfig{}, fmt.Errorf("xiongmai GetPrivacyMask: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}

	wm, err := xmMediaGetVideoWidgetMap(ctx, tr, channel)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}

	maxZones := xmMediaQueryBlindCoverNum(ctx, tr)
	zones := []PrivacyMaskZone{}
	enabled := false

	if covers, ok := wm["Covers"].([]any); ok {
		limit := len(covers)
		if limit > maxZones {
			limit = maxZones
		}
		// Sofia SDK_CONFIG_VIDEOWIDGET.iCoverNum ("CoversNum") gates how many
		// leading Covers[] slots the encoder actually renders (0 disables all
		// covers on live IPCs even if Covers[0].EncodeBlend=true).
		if cn, hasCN := xmMediaToInt(wm["CoversNum"]); hasCN && cn >= 0 && cn < limit {
			limit = cn
		}
		for i := 0; i < limit; i++ {
			cm, ok := covers[i].(map[string]any)
			if !ok {
				continue
			}
			en := boolFieldAny(cm, "EncodeBlend") || boolFieldAny(cm, "PreviewBlend")
			pos := xmMediaParseCoverRelPos(cm)
			if !en || pos[2] <= pos[0] || pos[3] <= pos[1] {
				continue
			}
			enabled = true
			zones = append(zones, PrivacyMaskFromXM8192(pos))
		}
	}

	return PrivacyMaskConfig{
		Channel:  channel,
		Enabled:  enabled,
		MaxZones: maxZones,
		CanvasW:  CanonicalPALWidth,
		CanvasH:  CanonicalPALHeight,
		Zones:    zones,
	}, nil
}

// SetPrivacyMask writes AVEnc.VideoWidget.[ch].Covers[0..N] and CoversNum
// (capped by BlindCapability.BlindCoverNum, syncing EncodeBlend & PreviewBlend,
// ensuring opaque black colors when slots are transparent, converting 704x576
// PAL -> 0..8192) while preserving fixed firmware slot count,
// ChannelTitleAttribute, TimeTitleAttribute, and untouched sibling keys.
func (c *Client) SetPrivacyMask(ctx context.Context, channel int, upd PrivacyMaskUpdate) (PrivacyMaskConfig, error) {
	if channel < 0 {
		return PrivacyMaskConfig{}, fmt.Errorf("xiongmai SetPrivacyMask: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return PrivacyMaskConfig{}, err
	}

	maxZones := xmMediaQueryBlindCoverNum(ctx, tr)
	if upd.Zones != nil {
		inZones := *upd.Zones
		if len(inZones) > maxZones {
			return PrivacyMaskConfig{}, fmt.Errorf("xiongmai SetPrivacyMask: %d zones exceed max %d", len(inZones), maxZones)
		}
		for i, z := range inZones {
			if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 || z.X+z.W > CanonicalPALWidth || z.Y+z.H > CanonicalPALHeight {
				return PrivacyMaskConfig{}, fmt.Errorf("xiongmai SetPrivacyMask: zone[%d] %+v out of 704x576 bounds", i, z)
			}
		}
	}
	if upd.Enabled == nil && upd.Zones == nil {
		return c.GetPrivacyMask(ctx, channel)
	}

	if err := xmMediaMutateVideoWidgetMap(ctx, tr, channel, func(wm map[string]any) error {
		covers, _ := wm["Covers"].([]any)
		// Ensure existing slots are valid maps.
		for i := range covers {
			if _, ok := covers[i].(map[string]any); !ok {
				covers[i] = xmMediaDefaultCoverSlot()
			}
		}

		if upd.Zones == nil {
			// Toggle existing non-empty covers without changing their coordinates.
			if upd.Enabled != nil {
				limit := len(covers)
				if limit > maxZones {
					limit = maxZones
				}
				activeBound := 0
				for i := 0; i < limit; i++ {
					cm := covers[i].(map[string]any)
					pos := xmMediaParseCoverRelPos(cm)
					if pos[2] > pos[0] && pos[3] > pos[1] {
						cm["EncodeBlend"] = *upd.Enabled
						cm["PreviewBlend"] = *upd.Enabled
						if *upd.Enabled {
							xmMediaEnsureOpaqueCoverColors(cm)
							activeBound = i + 1
						}
					} else if !*upd.Enabled {
						cm["EncodeBlend"] = false
						cm["PreviewBlend"] = false
					}
				}
				if *upd.Enabled {
					wm["CoversNum"] = activeBound
				} else {
					wm["CoversNum"] = 0
				}
			}
			wm["Covers"] = covers
			return nil
		}

		inZones := *upd.Zones
		effEnable := len(inZones) > 0
		if upd.Enabled != nil {
			effEnable = *upd.Enabled
		}

		targetLen := len(covers)
		if targetLen < maxZones {
			targetLen = maxZones
		}
		for len(covers) < targetLen {
			covers = append(covers, xmMediaDefaultCoverSlot())
		}

		for i := 0; i < len(covers); i++ {
			cm := covers[i].(map[string]any)
			if i < len(inZones) {
				pos := PrivacyMaskToXM8192(inZones[i])
				cm["EncodeBlend"] = effEnable
				cm["PreviewBlend"] = effEnable
				cm["RelativePos"] = xmMediaRelPosToAny(pos)
				if effEnable {
					xmMediaEnsureOpaqueCoverColors(cm)
				}
			} else {
				cm["EncodeBlend"] = false
				cm["PreviewBlend"] = false
				cm["RelativePos"] = []any{0, 0, 0, 0}
			}
		}
		wm["Covers"] = covers
		if effEnable && len(inZones) > 0 {
			wm["CoversNum"] = len(inZones)
		} else {
			wm["CoversNum"] = 0
		}
		return nil
	}); err != nil {
		return PrivacyMaskConfig{}, err
	}

	return c.GetPrivacyMask(ctx, channel)
}

func xmMediaDefaultCoverSlot() map[string]any {
	return map[string]any{
		"BackColor":    "0xFF000000",
		"EncodeBlend":  false,
		"FrontColor":   "0xFF000000",
		"PreviewBlend": false,
		"RelativePos":  []any{0, 0, 0, 0},
	}
}

// ============================================================================
// 5A. Motion Detection (Dynamic 16x12 / 22x18 Resampling + EventHandler RMW)
// ============================================================================

const (
	// CanonicalMotionCols and CanonicalMotionRows define kspcam's canonical
	// motion grid dimensions (22 columns x 18 rows).
	CanonicalMotionCols = 22
	CanonicalMotionRows = 18
)

// DecodeMotionRegion unpacks a Xiongmai Region[] bitmask array into a
// [rows][cols]bool matrix (bit c = column c).
func DecodeMotionRegion(region []uint32, cols, rows int) [][]bool {
	if cols <= 0 {
		cols = CanonicalMotionCols
	}
	if rows <= 0 {
		rows = CanonicalMotionRows
	}
	grid := make([][]bool, rows)
	for r := 0; r < rows; r++ {
		row := make([]bool, cols)
		var mask uint32
		if r < len(region) {
			mask = region[r]
		}
		for c := 0; c < cols && c < 32; c++ {
			if (mask & (uint32(1) << uint(c))) != 0 {
				row[c] = true
			}
		}
		grid[r] = row
	}
	return grid
}

// EncodeMotionRegion packs a [rows][cols]bool grid into a Xiongmai uint32 row
// bitmask slice of length totalSlots (at least rows, typically 32).
func EncodeMotionRegion(grid [][]bool, cols, rows, totalSlots int) []uint32 {
	if totalSlots < rows {
		totalSlots = rows
	}
	out := make([]uint32, totalSlots)
	for r := 0; r < rows && r < len(grid); r++ {
		var mask uint32
		for c := 0; c < cols && c < len(grid[r]) && c < 32; c++ {
			if grid[r][c] {
				mask |= uint32(1) << uint(c)
			}
		}
		out[r] = mask
	}
	return out
}

// ResampleMotionGrid resamples a motion grid between arbitrary dimensions (most
// commonly Xiongmai NVR 16x12 <-> canonical 22x18 and IPC 22x18 <-> 22x18).
// Identical dimensions copy bit-for-bit; center-point mapping guarantees 100%
// lossless 16x12 -> 22x18 -> 16x12 round-trips while preserving empty, full,
// quadrant, and single-cell selections without mask dilation.
func ResampleMotionGrid(src [][]bool, srcCols, srcRows, dstCols, dstRows int) [][]bool {
	if dstRows <= 0 {
		dstRows = CanonicalMotionRows
	}
	if dstCols <= 0 {
		dstCols = CanonicalMotionCols
	}
	dst := make([][]bool, dstRows)
	for dr := 0; dr < dstRows; dr++ {
		dst[dr] = make([]bool, dstCols)
	}
	if srcRows <= 0 || srcCols <= 0 || len(src) == 0 {
		return dst
	}
	if srcCols == dstCols && srcRows == dstRows {
		for r := 0; r < dstRows && r < len(src); r++ {
			for c := 0; c < dstCols && c < len(src[r]); c++ {
				dst[r][c] = src[r][c]
			}
		}
		return dst
	}

	srcActive := false
	for sr := 0; sr < srcRows && sr < len(src); sr++ {
		for sc := 0; sc < srcCols && sc < len(src[sr]); sc++ {
			if src[sr][sc] {
				srcActive = true
				break
			}
		}
		if srcActive {
			break
		}
	}
	if !srcActive {
		return dst
	}

	dstActive := false
	for dr := 0; dr < dstRows; dr++ {
		sr := int((float64(dr) + 0.5) * float64(srcRows) / float64(dstRows))
		sr = xmMediaClampInt(sr, 0, srcRows-1)
		if sr >= len(src) {
			continue
		}
		for dc := 0; dc < dstCols; dc++ {
			sc := int((float64(dc) + 0.5) * float64(srcCols) / float64(dstCols))
			sc = xmMediaClampInt(sc, 0, srcCols-1)
			if sc < len(src[sr]) && src[sr][sc] {
				dst[dr][dc] = true
				dstActive = true
			}
		}
	}

	// Prevent an isolated 1-cell selection in a finer grid (e.g. 22x18) from
	// vanishing when downsampled to a coarser grid (e.g. 16x12).
	if !dstActive {
		for sr := 0; sr < srcRows && sr < len(src); sr++ {
			for sc := 0; sc < srcCols && sc < len(src[sr]); sc++ {
				if !src[sr][sc] {
					continue
				}
				dr := xmMediaClampInt(sr*dstRows/srcRows, 0, dstRows-1)
				dc := xmMediaClampInt(sc*dstCols/srcCols, 0, dstCols-1)
				dst[dr][dc] = true
			}
		}
	}
	return dst
}

// CountMotionGridCells counts the active cells in a [][]bool motion grid.
func CountMotionGridCells(grid [][]bool) int {
	n := 0
	for _, row := range grid {
		for _, cell := range row {
			if cell {
				n++
			}
		}
	}
	return n
}

// MotionEventHandler models Detect.MotionDetect.[ch].EventHandler linkages.
type MotionEventHandler struct {
	RecordEnable   bool       `json:"recordEnable"`
	BeepEnable     bool       `json:"beepEnable"`
	TipEnable      bool       `json:"tipEnable"`
	MailEnable     bool       `json:"mailEnable"`
	MessageEnable  bool       `json:"messageEnable"`
	AlarmOutEnable bool       `json:"alarmOutEnable"`
	LogEnable      bool       `json:"logEnable"`
	VoiceEnable    bool       `json:"voiceEnable"`
	TimeSection    [][]string `json:"timeSection,omitempty"` // [7][6]
	Schedule24x7   bool       `json:"schedule24x7"`
}

// MotionEventHandlerUpdate carries partial updates for MotionEventHandler.
type MotionEventHandlerUpdate struct {
	RecordEnable   *bool      `json:"recordEnable,omitempty"`
	BeepEnable     *bool      `json:"beepEnable,omitempty"`
	TipEnable      *bool      `json:"tipEnable,omitempty"`
	MailEnable     *bool      `json:"mailEnable,omitempty"`
	MessageEnable  *bool      `json:"messageEnable,omitempty"`
	AlarmOutEnable *bool      `json:"alarmOutEnable,omitempty"`
	LogEnable      *bool      `json:"logEnable,omitempty"`
	VoiceEnable    *bool      `json:"voiceEnable,omitempty"`
	TimeSection    [][]string `json:"timeSection,omitempty"`
	Schedule24x7   *bool      `json:"schedule24x7,omitempty"`
}

// MotionConfig models Xiongmai Detect.MotionDetect.[ch] combined with 1360
// MotionArea native grid geometry and resampled canonical 22x18 grid.
type MotionConfig struct {
	Channel      int                `json:"channel"`
	Enable       bool               `json:"enable"`
	Level        int                `json:"level"`      // 1..6 Xiongmai native sensitivity
	NativeCols   int                `json:"nativeCols"` // 16 (NVR) or 22 (IPC)
	NativeRows   int                `json:"nativeRows"` // 12 (NVR) or 18 (IPC)
	NativeRegion []uint32           `json:"nativeRegion"`
	Grid         [][]bool           `json:"grid"` // canonical 18 rows x 22 cols
	FullScreen   bool               `json:"fullScreen"`
	CellCount    int                `json:"cellCount"` // active cells in canonical 22x18 grid
	EventHandler MotionEventHandler `json:"eventHandler"`
}

// MotionConfigUpdate carries partial updates for SetMotion.
type MotionConfigUpdate struct {
	Enable       *bool                     `json:"enable,omitempty"`
	Level        *int                      `json:"level,omitempty"` // 1..6
	FullScreen   *bool                     `json:"fullScreen,omitempty"`
	Grid         [][]bool                  `json:"grid,omitempty"` // 18x22 canonical or nativeRows x nativeCols
	EventHandler *MotionEventHandlerUpdate `json:"eventHandler,omitempty"`
}

func xmMediaQueryMotionArea(ctx context.Context, tr Transport) (cols, rows int, known bool) {
	resp, err := tr.GetAbility(ctx, "MotionArea")
	if err != nil {
		return CanonicalMotionCols, CanonicalMotionRows, false
	}
	var m map[string]any
	switch v := resp["MotionArea"].(type) {
	case map[string]any:
		m = v
	case []any:
		if len(v) > 0 {
			m, _ = v[0].(map[string]any)
		}
	}
	if m == nil {
		return CanonicalMotionCols, CanonicalMotionRows, false
	}
	c := intFieldAny(m, "GridColumn", "GridCols", "Column")
	r := intFieldAny(m, "GridRow", "GridRows", "Row")
	if c > 0 && c <= 32 && r > 0 && r <= 32 {
		return c, r, true
	}
	return CanonicalMotionCols, CanonicalMotionRows, false
}

func xmMediaParseRegionSlice(raw any) []uint32 {
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]uint32, len(arr))
	for i, item := range arr {
		out[i], _ = xmMediaToUint32(item)
	}
	return out
}

func xmMediaIsTimeSection24x7(ts [][]string) bool {
	if len(ts) < 7 {
		return false
	}
	for d := 0; d < 7; d++ {
		dayOK := false
		for _, slot := range ts[d] {
			fields := strings.Fields(strings.TrimSpace(slot))
			if len(fields) < 2 {
				continue
			}
			flag, ok := parseIntOrHex(fields[0])
			if !ok || flag == 0 {
				continue
			}
			if strings.HasPrefix(fields[1], "00:00:00-24:00") || strings.HasPrefix(fields[1], "00:00:00-23:59") {
				dayOK = true
				break
			}
		}
		if !dayOK {
			return false
		}
	}
	return true
}

func xmMediaBuildUniformSchedule(enable bool) [][]string {
	out := make([][]string, 7)
	for d := 0; d < 7; d++ {
		row := make([]string, 6)
		for p := 0; p < 6; p++ {
			if p == 0 && enable {
				row[p] = "1 00:00:00-24:00:00"
			} else {
				row[p] = "0 00:00:00-24:00:00"
			}
		}
		out[d] = row
	}
	return out
}

// GetMotion reads 1360 MotionArea (16x12 NVR / 22x18 IPC) and
// Detect.MotionDetect.[ch], resampling Region[32] cleanly onto a canonical
// 22x18 bool grid.
func (c *Client) GetMotion(ctx context.Context, channel int) (MotionConfig, error) {
	if channel < 0 {
		return MotionConfig{}, fmt.Errorf("xiongmai GetMotion: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return MotionConfig{}, err
	}

	cols, rows, areaKnown := xmMediaQueryMotionArea(ctx, tr)
	_, rawMD, mdIdx, err := xmMediaGetIndexedOrFull(ctx, tr, "Detect.MotionDetect", channel)
	if err != nil {
		return MotionConfig{}, err
	}
	mdm, err := xmMediaPickChannelMap(rawMD, channel, mdIdx, "Detect.MotionDetect")
	if err != nil {
		return MotionConfig{}, err
	}

	region := xmMediaParseRegionSlice(mdm["Region"])
	if !areaKnown && len(region) == 12 {
		cols, rows = 16, 12
	}

	nativeGrid := DecodeMotionRegion(region, cols, rows)
	canonGrid := ResampleMotionGrid(nativeGrid, cols, rows, CanonicalMotionCols, CanonicalMotionRows)
	cellCount := CountMotionGridCells(canonGrid)

	var eh MotionEventHandler
	if ehMap, ok := mdm["EventHandler"].(map[string]any); ok {
		ts := xmMediaParseTimeSection(ehMap["TimeSection"])
		eh = MotionEventHandler{
			RecordEnable:   boolFieldAny(ehMap, "RecordEnable"),
			BeepEnable:     boolFieldAny(ehMap, "BeepEnable"),
			TipEnable:      boolFieldAny(ehMap, "TipEnable"),
			MailEnable:     boolFieldAny(ehMap, "MailEnable"),
			MessageEnable:  boolFieldAny(ehMap, "MessageEnable"),
			AlarmOutEnable: boolFieldAny(ehMap, "AlarmOutEnable"),
			LogEnable:      boolFieldAny(ehMap, "LogEnable"),
			VoiceEnable:    boolFieldAny(ehMap, "VoiceEnable"),
			TimeSection:    ts,
			Schedule24x7:   xmMediaIsTimeSection24x7(ts),
		}
	}

	return MotionConfig{
		Channel:      channel,
		Enable:       boolFieldAny(mdm, "Enable"),
		Level:        intFieldAny(mdm, "Level"),
		NativeCols:   cols,
		NativeRows:   rows,
		NativeRegion: region,
		Grid:         canonGrid,
		FullScreen:   cellCount == CanonicalMotionCols*CanonicalMotionRows,
		CellCount:    cellCount,
		EventHandler: eh,
	}, nil
}

// SetMotion performs lossless RMW on Detect.MotionDetect.[ch], resampling the
// incoming 22x18 (or native) grid to the device's MotionArea geometry and
// preserving TimeSection and untouched EventHandler sibling fields.
func (c *Client) SetMotion(ctx context.Context, channel int, upd MotionConfigUpdate) (MotionConfig, error) {
	if channel < 0 {
		return MotionConfig{}, fmt.Errorf("xiongmai SetMotion: invalid channel %d", channel)
	}
	if upd.Level != nil && (*upd.Level < 1 || *upd.Level > 6) {
		return MotionConfig{}, fmt.Errorf("xiongmai SetMotion: Level %d out of range [1..6]", *upd.Level)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return MotionConfig{}, err
	}

	cols, rows, areaKnown := xmMediaQueryMotionArea(ctx, tr)

	// Validate Grid dimensions early before mutating.
	if upd.Grid != nil {
		gRows := len(upd.Grid)
		if gRows == 0 {
			return MotionConfig{}, fmt.Errorf("xiongmai SetMotion: empty motion grid")
		}
		gCols := len(upd.Grid[0])
		for r, row := range upd.Grid {
			if len(row) != gCols {
				return MotionConfig{}, fmt.Errorf("xiongmai SetMotion: ragged grid row %d (len=%d, want %d)", r, len(row), gCols)
			}
		}
		validCanon := gRows == CanonicalMotionRows && gCols == CanonicalMotionCols
		validNative := gRows == rows && gCols == cols
		if !validCanon && !validNative {
			return MotionConfig{}, fmt.Errorf("xiongmai SetMotion: unsupported grid dimensions %dx%d (want %dx%d or %dx%d)",
				gCols, gRows, CanonicalMotionCols, CanonicalMotionRows, cols, rows)
		}
	}

	if err := xmMediaMutateChannelMap(ctx, tr, "Detect.MotionDetect", channel, func(mdm map[string]any) error {
		existingRegion := xmMediaParseRegionSlice(mdm["Region"])
		nativeCols, nativeRows := cols, rows
		if !areaKnown && len(existingRegion) == 12 {
			nativeCols, nativeRows = 16, 12
		}
		totalSlots := len(existingRegion)
		if totalSlots < 32 {
			if totalSlots == 0 {
				totalSlots = 32
			} else if totalSlots < nativeRows {
				totalSlots = nativeRows
			}
		}

		if upd.Enable != nil {
			mdm["Enable"] = *upd.Enable
		}
		if upd.Level != nil {
			mdm["Level"] = *upd.Level
		}

		if upd.Grid != nil {
			gRows := len(upd.Grid)
			gCols := len(upd.Grid[0])
			nativeGrid := ResampleMotionGrid(upd.Grid, gCols, gRows, nativeCols, nativeRows)
			encoded := EncodeMotionRegion(nativeGrid, nativeCols, nativeRows, totalSlots)
			wire := make([]any, len(encoded))
			for i, v := range encoded {
				wire[i] = xmMediaFormatHex32(v)
			}
			mdm["Region"] = wire
		} else if upd.FullScreen != nil {
			wire := make([]any, totalSlots)
			var rowMask uint32
			if *upd.FullScreen {
				if nativeCols >= 32 {
					rowMask = 0xFFFFFFFF
				} else {
					rowMask = (uint32(1) << uint(nativeCols)) - 1
				}
			}
			for i := 0; i < totalSlots; i++ {
				if i < nativeRows {
					wire[i] = xmMediaFormatHex32(rowMask)
				} else {
					wire[i] = "0x00000000"
				}
			}
			mdm["Region"] = wire
		}

		if upd.EventHandler != nil {
			eh, ok := mdm["EventHandler"].(map[string]any)
			if !ok {
				eh = map[string]any{}
				mdm["EventHandler"] = eh
			}
			if upd.EventHandler.RecordEnable != nil {
				eh["RecordEnable"] = *upd.EventHandler.RecordEnable
			}
			if upd.EventHandler.BeepEnable != nil {
				eh["BeepEnable"] = *upd.EventHandler.BeepEnable
			}
			if upd.EventHandler.TipEnable != nil {
				eh["TipEnable"] = *upd.EventHandler.TipEnable
			}
			if upd.EventHandler.MailEnable != nil {
				eh["MailEnable"] = *upd.EventHandler.MailEnable
			}
			if upd.EventHandler.MessageEnable != nil {
				eh["MessageEnable"] = *upd.EventHandler.MessageEnable
			}
			if upd.EventHandler.AlarmOutEnable != nil {
				eh["AlarmOutEnable"] = *upd.EventHandler.AlarmOutEnable
			}
			if upd.EventHandler.LogEnable != nil {
				eh["LogEnable"] = *upd.EventHandler.LogEnable
			}
			if upd.EventHandler.VoiceEnable != nil {
				eh["VoiceEnable"] = *upd.EventHandler.VoiceEnable
			}
			if len(upd.EventHandler.TimeSection) > 0 {
				eh["TimeSection"] = xmMediaTimeSectionToWire(upd.EventHandler.TimeSection, eh["TimeSection"])
			} else if upd.EventHandler.Schedule24x7 != nil {
				eh["TimeSection"] = xmMediaTimeSectionToWire(xmMediaBuildUniformSchedule(*upd.EventHandler.Schedule24x7), eh["TimeSection"])
			}
		}
		return nil
	}); err != nil {
		return MotionConfig{}, err
	}

	return c.GetMotion(ctx, channel)
}

// ============================================================================
// 5B. SMD / Smart AI Detection (IPC HumanDetection + NVR Analyze/CarShape)
// ============================================================================

// SMDConfig models Xiongmai Smart Motion / Human / Vehicle detection across
// both standalone IPCs (Detect.HumanDetection.[ch]) and NVRs
// (Detect.Analyze.[ch] PEARule + Detect.CarShapeDetection.[ch]).
type SMDConfig struct {
	Channel          int    `json:"channel"`
	Supported        bool   `json:"supported"`
	Enabled          bool   `json:"enabled"`
	Sensitivity      string `json:"sensitivity"` // "Low" | "Middle" | "High"
	SensitivityRaw   int    `json:"sensitivityRaw"`
	Human            bool   `json:"human"`
	Vehicle          bool   `json:"vehicle"`
	TableName        string `json:"tableName,omitempty"`
	AuthorityLimited bool   `json:"authorityLimited,omitempty"`
}

// SMDConfigUpdate carries partial updates for SetSMD.
type SMDConfigUpdate struct {
	Enabled     *bool   `json:"enabled,omitempty"`
	Sensitivity *string `json:"sensitivity,omitempty"` // "Low" | "Middle" | "High"
	Human       *bool   `json:"human,omitempty"`
	Vehicle     *bool   `json:"vehicle,omitempty"`
}

func xmMediaSMDSensitivityLabel(raw int) string {
	switch {
	case raw <= 0:
		return "Middle"
	case raw <= 6:
		if raw <= 2 {
			return "Low"
		}
		if raw <= 4 {
			return "Middle"
		}
		return "High"
	default:
		if raw <= 33 {
			return "Low"
		}
		if raw <= 66 {
			return "Middle"
		}
		return "High"
	}
}

func xmMediaSMDSensitivityValue(label string, existingRaw int) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "low":
		if existingRaw > 6 {
			return 20, true
		}
		return 1, true
	case "middle", "medium", "normal":
		if existingRaw > 6 {
			return 50, true
		}
		return 3, true
	case "high":
		if existingRaw > 6 {
			return 85, true
		}
		return 5, true
	default:
		return 0, false
	}
}

func xmMediaExtractPEAPerimeterRules(analyzeMap map[string]any) []map[string]any {
	rc, ok := analyzeMap["RuleConfig"].(map[string]any)
	if !ok {
		return nil
	}
	pea, ok := rc["PEARule"].(map[string]any)
	if !ok {
		return nil
	}
	switch pr := pea["PerimeterRule"].(type) {
	case map[string]any:
		return []map[string]any{pr}
	case []any:
		return toMapSlice(pr)
	}
	return nil
}

func xmMediaEnsurePEAPerimeterRules(analyzeMap map[string]any) []map[string]any {
	rc, ok := analyzeMap["RuleConfig"].(map[string]any)
	if !ok {
		rc = map[string]any{}
		analyzeMap["RuleConfig"] = rc
	}
	pea, ok := rc["PEARule"].(map[string]any)
	if !ok {
		pea = map[string]any{}
		rc["PEARule"] = pea
	}
	switch pr := pea["PerimeterRule"].(type) {
	case map[string]any:
		return []map[string]any{pr}
	case []any:
		rules := toMapSlice(pr)
		if len(rules) > 0 {
			return rules
		}
	}
	rule := map[string]any{"TypeHuman": true, "TypeVehicle": false}
	pea["PerimeterRule"] = rule
	return []map[string]any{rule}
}

// GetSMD reads Smart Human/Vehicle detection from IPC Detect.HumanDetection.[ch]
// or NVR Detect.Analyze.[ch] (PEARule.PerimeterRule.{TypeHuman,TypeVehicle}) +
// Detect.CarShapeDetection.[ch].
func (c *Client) GetSMD(ctx context.Context, channel int) (SMDConfig, error) {
	if channel < 0 {
		return SMDConfig{}, fmt.Errorf("xiongmai GetSMD: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return SMDConfig{}, err
	}

	var firstAuthErr error
	var lastNotFound error

	// 1. Try IPC table: Detect.HumanDetection.[ch]
	if _, rawHD, hdIdx, hdErr := xmMediaGetIndexedOrFull(ctx, tr, "Detect.HumanDetection", channel); hdErr == nil {
		if hdm, perr := xmMediaPickChannelMap(rawHD, channel, hdIdx, "Detect.HumanDetection"); perr == nil {
			en := boolFieldAny(hdm, "Enable")
			sens := intFieldAny(hdm, "Sensitivity")
			human := en
			if rules, ok := hdm["PedRule"].([]any); ok && len(rules) > 0 {
				anyRule := false
				for _, r := range rules {
					if rm, ok := r.(map[string]any); ok && boolFieldAny(rm, "Enable") {
						anyRule = true
						break
					}
				}
				if anyRule {
					human = true
				}
			}
			out := SMDConfig{
				Channel:        channel,
				Supported:      true,
				Enabled:        en,
				Sensitivity:    xmMediaSMDSensitivityLabel(sens),
				SensitivityRaw: sens,
				Human:          human,
				TableName:      "Detect.HumanDetection",
			}
			// Also include CarShapeDetection if available alongside HumanDetection.
			if _, rawCar, cIdx, cerr := xmMediaGetIndexedOrFull(ctx, tr, "Detect.CarShapeDetection", channel); cerr == nil {
				if cm, perr := xmMediaPickChannelMap(rawCar, channel, cIdx, "Detect.CarShapeDetection"); perr == nil {
					if boolFieldAny(cm, "Enable") {
						out.Vehicle = true
						out.Enabled = true
					}
				}
			}
			return out, nil
		}
	} else if isXMNoPowerErr(hdErr) {
		firstAuthErr = hdErr
	} else if isXMNotFoundErr(hdErr) {
		lastNotFound = hdErr
	} else {
		return SMDConfig{}, hdErr
	}

	// 2. Try NVR tables: Detect.Analyze.[ch] + Detect.CarShapeDetection.[ch]
	var analyzeMap, carMap map[string]any
	if _, rawAn, anIdx, anErr := xmMediaGetIndexedOrFull(ctx, tr, "Detect.Analyze", channel); anErr == nil {
		analyzeMap, _ = xmMediaPickChannelMap(rawAn, channel, anIdx, "Detect.Analyze")
	} else if isXMNoPowerErr(anErr) && firstAuthErr == nil {
		firstAuthErr = anErr
	} else if isXMNotFoundErr(anErr) {
		lastNotFound = anErr
	} else {
		return SMDConfig{}, anErr
	}

	if _, rawCar, cIdx, cErr := xmMediaGetIndexedOrFull(ctx, tr, "Detect.CarShapeDetection", channel); cErr == nil {
		carMap, _ = xmMediaPickChannelMap(rawCar, channel, cIdx, "Detect.CarShapeDetection")
	} else if isXMNoPowerErr(cErr) && firstAuthErr == nil {
		firstAuthErr = cErr
	} else if isXMNotFoundErr(cErr) {
		lastNotFound = cErr
	} else {
		return SMDConfig{}, cErr
	}

	if analyzeMap == nil && carMap == nil {
		if firstAuthErr != nil {
			return SMDConfig{}, firstAuthErr
		}
		return SMDConfig{Channel: channel, Supported: false}, xmMediaWrapUnsupported("GetSMD", lastNotFound)
	}

	out := SMDConfig{
		Channel:          channel,
		Supported:        true,
		AuthorityLimited: firstAuthErr != nil,
	}
	var tables []string
	if analyzeMap != nil {
		tables = append(tables, "Detect.Analyze")
		if boolFieldAny(analyzeMap, "Enable") {
			out.Enabled = true
		}
		if s := intFieldAny(analyzeMap, "Sensitivity", "Level"); s > 0 {
			out.SensitivityRaw = s
		}
		for _, rule := range xmMediaExtractPEAPerimeterRules(analyzeMap) {
			if b, ok := xmMediaToBool(rule["TypeHuman"]); ok && b {
				out.Human = true
			}
			if b, ok := xmMediaToBool(rule["TypeVehicle"]); ok && b {
				out.Vehicle = true
			}
			if out.SensitivityRaw == 0 {
				if s := intFieldAny(rule, "Sensitivity", "Level"); s > 0 {
					out.SensitivityRaw = s
				}
			}
		}
	}
	if carMap != nil {
		tables = append(tables, "Detect.CarShapeDetection")
		if boolFieldAny(carMap, "Enable") {
			out.Vehicle = true
			out.Enabled = true
		}
		if out.SensitivityRaw == 0 {
			if lvl := intFieldAny(carMap, "Level", "Sensitivity"); lvl > 0 {
				out.SensitivityRaw = lvl
			}
		}
	}
	out.TableName = strings.Join(tables, "+")
	out.Sensitivity = xmMediaSMDSensitivityLabel(out.SensitivityRaw)
	return out, nil
}

// SetSMD performs lossless RMW on IPC Detect.HumanDetection.[ch] OR NVR
// Detect.Analyze.[ch] (PEARule.PerimeterRule) + Detect.CarShapeDetection.[ch],
// then returns the live post-write SMDConfig.
func (c *Client) SetSMD(ctx context.Context, channel int, upd SMDConfigUpdate) (SMDConfig, error) {
	if channel < 0 {
		return SMDConfig{}, fmt.Errorf("xiongmai SetSMD: invalid channel %d", channel)
	}
	if upd.Sensitivity != nil {
		if _, ok := xmMediaSMDSensitivityValue(*upd.Sensitivity, 3); !ok {
			return SMDConfig{}, fmt.Errorf("xiongmai SetSMD: invalid Sensitivity %q (want Low, Middle, or High)", *upd.Sensitivity)
		}
	}

	tr, err := c.Transport(ctx)
	if err != nil {
		return SMDConfig{}, err
	}

	// 1. Try IPC Detect.HumanDetection.[ch]
	hdErr := xmMediaMutateChannelMap(ctx, tr, "Detect.HumanDetection", channel, func(hdm map[string]any) error {
		if upd.Enabled != nil {
			hdm["Enable"] = *upd.Enabled
		}
		if upd.Human != nil {
			if upd.Enabled == nil {
				hdm["Enable"] = *upd.Human
			}
			if rules, ok := hdm["PedRule"].([]any); ok {
				for _, r := range rules {
					if rm, ok := r.(map[string]any); ok {
						rm["Enable"] = *upd.Human
					}
				}
			}
		}
		if upd.Sensitivity != nil {
			cur := intFieldAny(hdm, "Sensitivity")
			if val, ok := xmMediaSMDSensitivityValue(*upd.Sensitivity, cur); ok {
				hdm["Sensitivity"] = val
			}
		}
		return nil
	})
	if hdErr == nil {
		if upd.Vehicle != nil || upd.Enabled != nil {
			_ = xmMediaMutateChannelMap(ctx, tr, "Detect.CarShapeDetection", channel, func(cm map[string]any) error {
				if upd.Enabled != nil && !*upd.Enabled {
					cm["Enable"] = false
				} else if upd.Vehicle != nil {
					cm["Enable"] = *upd.Vehicle
				}
				if upd.Sensitivity != nil {
					cur := intFieldAny(cm, "Level")
					if val, ok := xmMediaSMDSensitivityValue(*upd.Sensitivity, cur); ok {
						cm["Level"] = val
					}
				}
				return nil
			})
		}
		return c.GetSMD(ctx, channel)
	}
	if !isXMNotFoundErr(hdErr) {
		return SMDConfig{}, hdErr
	}

	// 2. Fallback to NVR Detect.Analyze.[ch] + Detect.CarShapeDetection.[ch]
	var didAny bool
	var lastErr error

	anErr := xmMediaMutateChannelMap(ctx, tr, "Detect.Analyze", channel, func(an map[string]any) error {
		if upd.Enabled != nil {
			an["Enable"] = *upd.Enabled
		}
		if upd.Human != nil || upd.Vehicle != nil {
			rules := xmMediaEnsurePEAPerimeterRules(an)
			for _, rule := range rules {
				if upd.Human != nil {
					xmMediaAssignPreservingType(rule, "TypeHuman", *upd.Human)
				}
				if upd.Vehicle != nil {
					xmMediaAssignPreservingType(rule, "TypeVehicle", *upd.Vehicle)
				}
			}
		}
		if upd.Sensitivity != nil {
			if _, hasSens := an["Sensitivity"]; hasSens {
				if val, ok := xmMediaSMDSensitivityValue(*upd.Sensitivity, intFieldAny(an, "Sensitivity")); ok {
					an["Sensitivity"] = val
				}
			} else if _, hasLvl := an["Level"]; hasLvl {
				if val, ok := xmMediaSMDSensitivityValue(*upd.Sensitivity, intFieldAny(an, "Level")); ok {
					an["Level"] = val
				}
			}
		}
		return nil
	})
	if anErr == nil {
		didAny = true
	} else {
		lastErr = anErr
		if !isXMNotFoundErr(anErr) {
			return SMDConfig{}, anErr
		}
	}

	if upd.Vehicle != nil || upd.Enabled != nil || upd.Sensitivity != nil {
		carErr := xmMediaMutateChannelMap(ctx, tr, "Detect.CarShapeDetection", channel, func(cm map[string]any) error {
			if upd.Enabled != nil && !*upd.Enabled {
				cm["Enable"] = false
			} else if upd.Vehicle != nil {
				cm["Enable"] = *upd.Vehicle
			}
			if upd.Sensitivity != nil {
				cur := intFieldAny(cm, "Level")
				if val, ok := xmMediaSMDSensitivityValue(*upd.Sensitivity, cur); ok {
					cm["Level"] = val
				}
			}
			return nil
		})
		if carErr == nil {
			didAny = true
		} else if !isXMNotFoundErr(carErr) {
			if !didAny {
				return SMDConfig{}, carErr
			}
		} else if lastErr == nil {
			lastErr = carErr
		}
	}

	if !didAny {
		return SMDConfig{}, xmMediaWrapUnsupported("SetSMD", lastErr)
	}
	return c.GetSMD(ctx, channel)
}

// ============================================================================
// 5C. System Exceptions (All 5 Live-Verified Tables)
// ============================================================================

const (
	TableStorageLowSpace = "Storage.StorageLowSpace"
	TableStorageFailure  = "Storage.StorageFailure"
	TableStorageNotExist = "Storage.StorageNotExist"
	TableAlarmNetAbort   = "Alarm.NetAbort"
	TableAlarmIPConflict = "Alarm.NetIPConflict"
)

type xmExceptionTableDef struct {
	Key       string
	TableName string
}

var xmExceptionTables = []xmExceptionTableDef{
	{Key: "diskFull", TableName: TableStorageLowSpace},
	{Key: "diskError", TableName: TableStorageFailure},
	{Key: "diskNotExist", TableName: TableStorageNotExist},
	{Key: "nicBroken", TableName: TableAlarmNetAbort},
	{Key: "ipConflict", TableName: TableAlarmIPConflict},
}

// ExceptionItem describes Enable and EventHandler linkages for one Xiongmai
// system exception table.
type ExceptionItem struct {
	Key            string `json:"key"`       // "diskFull" | "diskError" | "diskNotExist" | "nicBroken" | "ipConflict"
	TableName      string `json:"tableName"` // exact Xiongmai config table name
	Enable         bool   `json:"enable"`
	TipEnable      bool   `json:"tipEnable"`
	BeepEnable     bool   `json:"beepEnable"`
	MessageEnable  bool   `json:"messageEnable"`
	AlarmOutEnable bool   `json:"alarmOutEnable"`
	MailEnable     bool   `json:"mailEnable"`
	LogEnable      bool   `json:"logEnable"`
	LowerLimit     int    `json:"lowerLimit,omitempty"`
}

// ExceptionsConfig aggregates all readable Xiongmai exception tables.
type ExceptionsConfig struct {
	Items            []ExceptionItem `json:"items"`
	AuthorityLimited bool            `json:"authorityLimited,omitempty"`
	DeniedTables     []string        `json:"deniedTables,omitempty"`
}

// ExceptionItemUpdate carries partial or full updates for one exception table.
type ExceptionItemUpdate struct {
	Key            string `json:"key"`
	TableName      string `json:"tableName,omitempty"`
	Enable         *bool  `json:"enable,omitempty"`
	TipEnable      *bool  `json:"tipEnable,omitempty"`
	BeepEnable     *bool  `json:"beepEnable,omitempty"`
	MessageEnable  *bool  `json:"messageEnable,omitempty"`
	AlarmOutEnable *bool  `json:"alarmOutEnable,omitempty"`
	MailEnable     *bool  `json:"mailEnable,omitempty"`
	LogEnable      *bool  `json:"logEnable,omitempty"`
	LowerLimit     *int   `json:"lowerLimit,omitempty"`
}

// ExceptionsUpdate carries updates for SetExceptions.
type ExceptionsUpdate struct {
	Items []ExceptionItemUpdate `json:"items"`
}

func xmMediaParseExceptionTable(def xmExceptionTableDef, m map[string]any) ExceptionItem {
	item := ExceptionItem{
		Key:        def.Key,
		TableName:  def.TableName,
		Enable:     boolFieldAny(m, "Enable"),
		LowerLimit: intFieldAny(m, "LowerLimit"),
	}
	if eh, ok := m["EventHandler"].(map[string]any); ok {
		item.TipEnable = boolFieldAny(eh, "TipEnable")
		item.BeepEnable = boolFieldAny(eh, "BeepEnable")
		item.MessageEnable = boolFieldAny(eh, "MessageEnable")
		item.AlarmOutEnable = boolFieldAny(eh, "AlarmOutEnable")
		item.MailEnable = boolFieldAny(eh, "MailEnable")
		item.LogEnable = boolFieldAny(eh, "LogEnable")
	}
	return item
}

func xmMediaResolveExceptionTable(it ExceptionItemUpdate) (string, bool) {
	if t := strings.TrimSpace(it.TableName); t != "" {
		for _, def := range xmExceptionTables {
			if def.TableName == t {
				return def.TableName, true
			}
		}
		return "", false
	}
	switch strings.TrimSpace(it.Key) {
	case "diskFull":
		return TableStorageLowSpace, true
	case "diskError":
		return TableStorageFailure, true
	case "diskNotExist":
		return TableStorageNotExist, true
	case "nicBroken":
		return TableAlarmNetAbort, true
	case "ipConflict":
		return TableAlarmIPConflict, true
	default:
		return "", false
	}
}

// GetExceptions reads all 5 live-verified Xiongmai exception tables
// (Storage.StorageLowSpace, Storage.StorageFailure, Storage.StorageNotExist,
// Alarm.NetAbort, Alarm.NetIPConflict). When an account lacks privileges on a
// subset (Ret=107), readable tables are still returned with AuthorityLimited=true.
func (c *Client) GetExceptions(ctx context.Context) (ExceptionsConfig, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return ExceptionsConfig{}, err
	}

	out := ExceptionsConfig{
		Items: make([]ExceptionItem, 0, len(xmExceptionTables)),
	}
	var firstAuthErr error
	var firstNotFound error

	for _, def := range xmExceptionTables {
		resp, gerr := tr.GetConfig(ctx, def.TableName)
		if gerr != nil {
			if isXMNoPowerErr(gerr) {
				out.AuthorityLimited = true
				out.DeniedTables = append(out.DeniedTables, def.TableName)
				if firstAuthErr == nil {
					firstAuthErr = gerr
				}
				continue
			}
			if isXMNotFoundErr(gerr) {
				if firstNotFound == nil {
					firstNotFound = gerr
				}
				continue
			}
			return ExceptionsConfig{}, gerr
		}
		val, ok := xmMediaExtractConfigVal(resp, def.TableName, def.TableName)
		if !ok {
			continue
		}
		m, ok := val.(map[string]any)
		if !ok {
			if arr, isArr := val.([]any); isArr && len(arr) > 0 {
				m, _ = arr[0].(map[string]any)
			}
		}
		if m == nil {
			continue
		}
		out.Items = append(out.Items, xmMediaParseExceptionTable(def, m))
	}

	if len(out.Items) == 0 {
		if firstAuthErr != nil {
			return ExceptionsConfig{}, firstAuthErr
		}
		return ExceptionsConfig{}, xmMediaWrapUnsupported("GetExceptions", firstNotFound)
	}
	return out, nil
}

// SetExceptions performs lossless RMW on the specified Xiongmai exception
// tables (supporting all 5 tables individually, and syncing StorageNotExist when
// updating "diskError" without an explicit "diskNotExist" entry).
func (c *Client) SetExceptions(ctx context.Context, upd ExceptionsUpdate) (ExceptionsConfig, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return ExceptionsConfig{}, err
	}

	hasExplicitNotExist := false
	for _, it := range upd.Items {
		if it.Key == "diskNotExist" || it.TableName == TableStorageNotExist {
			hasExplicitNotExist = true
			break
		}
	}

	writeOne := func(tableName string, it ExceptionItemUpdate) error {
		resp, gerr := tr.GetConfig(ctx, tableName)
		if gerr != nil {
			if isXMNotFoundErr(gerr) {
				return xmMediaWrapUnsupported(tableName, gerr)
			}
			return gerr
		}
		raw, ok := xmMediaExtractConfigVal(resp, tableName, tableName)
		if !ok {
			return fmt.Errorf("xiongmai %s: missing table in response", tableName)
		}
		var m map[string]any
		switch v := raw.(type) {
		case map[string]any:
			m = v
		case []any:
			if len(v) > 0 {
				m, _ = v[0].(map[string]any)
			}
		}
		if m == nil {
			return fmt.Errorf("xiongmai %s: unexpected table shape %T", tableName, raw)
		}

		if it.Enable != nil {
			m["Enable"] = *it.Enable
		}
		if it.LowerLimit != nil && tableName == TableStorageLowSpace {
			m["LowerLimit"] = xmMediaClampInt(*it.LowerLimit, 0, 100)
		}
		eh, ok := m["EventHandler"].(map[string]any)
		if !ok {
			eh = map[string]any{}
			m["EventHandler"] = eh
		}
		if it.TipEnable != nil {
			eh["TipEnable"] = *it.TipEnable
		}
		if it.BeepEnable != nil {
			eh["BeepEnable"] = *it.BeepEnable
		}
		if it.MessageEnable != nil {
			eh["MessageEnable"] = *it.MessageEnable
		}
		if it.AlarmOutEnable != nil {
			eh["AlarmOutEnable"] = *it.AlarmOutEnable
		}
		if it.MailEnable != nil {
			eh["MailEnable"] = *it.MailEnable
		}
		if it.LogEnable != nil {
			eh["LogEnable"] = *it.LogEnable
		}
		_, serr := tr.SetConfig(ctx, tableName, raw)
		return serr
	}

	for i, it := range upd.Items {
		tableName, ok := xmMediaResolveExceptionTable(it)
		if !ok {
			return ExceptionsConfig{}, fmt.Errorf("xiongmai SetExceptions: item[%d] unknown key %q / table %q", i, it.Key, it.TableName)
		}
		if err := writeOne(tableName, it); err != nil {
			return ExceptionsConfig{}, err
		}
		// Keep Storage.StorageNotExist synchronized when caller updates canonical
		// "diskError" without an explicit "diskNotExist" item.
		if tableName == TableStorageFailure && !hasExplicitNotExist {
			if serr := writeOne(TableStorageNotExist, it); serr != nil && !isXMNotFoundErr(serr) && !isXMNoPowerErr(serr) {
				return ExceptionsConfig{}, serr
			}
		}
	}

	return c.GetExceptions(ctx)
}

// ============================================================================
// 5D. PTZ Presets (Uart.PTZPreset.[ch] / Uart.PTZPreset)
// ============================================================================

// PTZPreset represents one saved Xiongmai PTZ preset point (1..255).
type PTZPreset struct {
	Index    int    `json:"index"`
	Name     string `json:"name,omitempty"`
	StayTime int    `json:"stayTime,omitempty"`
	Speed    int    `json:"speed,omitempty"`
	Enabled  bool   `json:"enabled"`
}

func xmMediaParsePTZPresetList(raw any, channel int, indexed bool) []PTZPreset {
	extractSlice := func(v any) []map[string]any {
		switch x := v.(type) {
		case []any:
			return toMapSlice(x)
		case map[string]any:
			for _, k := range []string{"Preset", "Presets", "PTZPreset", "List"} {
				if arr, ok := x[k].([]any); ok {
					return toMapSlice(arr)
				}
			}
			if intFieldAny(x, "Id", "ID", "Preset", "Index", "No") > 0 {
				return []map[string]any{x}
			}
		}
		return nil
	}

	var entries []map[string]any
	if indexed {
		entries = extractSlice(raw)
	} else {
		switch root := raw.(type) {
		case []any:
			if len(root) > 0 {
				// Distinguish per-channel [][]preset vs flat []preset.
				if _, isNestedArr := root[0].([]any); isNestedArr {
					if channel >= 0 && channel < len(root) {
						entries = extractSlice(root[channel])
					}
				} else if firstMap, ok := root[0].(map[string]any); ok {
					if _, hasNested := firstMap["Preset"]; hasNested {
						if channel >= 0 && channel < len(root) {
							entries = extractSlice(root[channel])
						}
					} else if _, hasNested := firstMap["Presets"]; hasNested {
						if channel >= 0 && channel < len(root) {
							entries = extractSlice(root[channel])
						}
					} else if channel == 0 {
						entries = toMapSlice(root)
					}
				}
			}
		case map[string]any:
			if channel == 0 {
				entries = extractSlice(root)
			}
		}
	}

	out := make([]PTZPreset, 0, len(entries))
	for _, m := range entries {
		idx := intFieldAny(m, "Id", "ID", "Preset", "Index", "No")
		if idx <= 0 || idx > 255 {
			continue
		}
		enabled := true
		if rawEn, hasEn := m["Enable"]; hasEn {
			if b, ok := xmMediaToBool(rawEn); ok {
				enabled = b
			}
		}
		name := strings.TrimSpace(stringFieldAny(m, "PresetName", "Name", "Title"))
		if !enabled && name == "" {
			continue
		}
		out = append(out, PTZPreset{
			Index:    idx,
			Name:     name,
			StayTime: intFieldAny(m, "StayTime", "DwellTime"),
			Speed:    intFieldAny(m, "Speed"),
			Enabled:  enabled,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Index < out[j].Index
	})
	return out
}

// GetPTZPresets reads Uart.PTZPreset.[ch] (falling back to Uart.PTZPreset).
// On pure NVRs where Uart.PTZPreset returns Ret=607 (unsupported), it returns a
// clean empty slice with nil error; on Ret=107 (insufficient authority), it
// returns the RetError untouched.
func (c *Client) GetPTZPresets(ctx context.Context, channel int) ([]PTZPreset, error) {
	if channel < 0 {
		return nil, fmt.Errorf("xiongmai GetPTZPresets: invalid channel %d", channel)
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return nil, err
	}

	_, raw, indexed, err := xmMediaGetIndexedOrFull(ctx, tr, "Uart.PTZPreset", channel)
	if err != nil {
		if isXMNotFoundErr(err) {
			return []PTZPreset{}, nil
		}
		return nil, err
	}
	return xmMediaParsePTZPresetList(raw, channel, indexed), nil
}
