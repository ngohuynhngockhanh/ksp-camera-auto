package dahua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// ErrImouExtraUnsupported is returned by SetImouPTZExtras when a caller
// requests updating LeSmartTrack or LeLensMask on a device that does not expose
// that table (e.g. LeLensMask is absent on Imou FamA and standard Dahua IPCs).
var ErrImouExtraUnsupported = errors.New("dahua: imou PTZ extra config not supported on this device")

// PTZPreset represents one saved PTZ preset point (1-based Index).
type PTZPreset struct {
	Index    int     `json:"index"`
	Name     string  `json:"name,omitempty"`
	Pan      float64 `json:"pan,omitempty"`
	Tilt     float64 `json:"tilt,omitempty"`
	Zoom     float64 `json:"zoom,omitempty"`
	StayTime int     `json:"stayTime,omitempty"`
	Speed    int     `json:"speed,omitempty"`
	Enabled  bool    `json:"enabled"`
}

// ImouPTZExtras holds Imou-specific PTZ auto-tracking (LeSmartTrack) and
// physical lens privacy mask / sleep mode (LeLensMask) settings.
type ImouPTZExtras struct {
	SmartTrackSupported bool `json:"smartTrackSupported"`
	SmartTrack          bool `json:"smartTrack"`
	LensMaskSupported   bool `json:"lensMaskSupported"`
	LensMask            bool `json:"lensMask"`
}

// normalizePTZCommand validates a PTZ code and resolves arg2.
//   - Standard pan/tilt/zoom/focus/iris codes clamp speed to [1,8].
//   - Preset codes ("GotoPreset", "SetPreset", "ClearPreset", optionally with
//     ":<presetNum>" suffix) pass the 1-based preset number [1,300] as arg2
//     without clamping to 8.
func normalizePTZCommand(code string, speed int) (normCode string, arg2 int, isPreset bool, err error) {
	trimmed := strings.TrimSpace(code)
	base := trimmed
	argStr := ""
	if idx := strings.IndexByte(trimmed, ':'); idx >= 0 {
		base = strings.TrimSpace(trimmed[:idx])
		argStr = strings.TrimSpace(trimmed[idx+1:])
	}

	switch base {
	case "Stop", "stop", "StopAction":
		return "Stop", 0, false, nil
	case "GotoPreset", "SetPreset", "ClearPreset":
		var presetNum int
		if argStr != "" {
			n, convErr := strconv.Atoi(argStr)
			if convErr != nil || n < 1 || n > 300 {
				return "", 0, true, fmt.Errorf("dahua: invalid PTZ preset index %q (must be 1..300)", argStr)
			}
			presetNum = n
		} else {
			if speed < 0 || speed > 300 {
				return "", 0, true, fmt.Errorf("dahua: invalid PTZ preset index %d (must be 1..300)", speed)
			}
			if speed == 0 {
				presetNum = 1
			} else {
				presetNum = speed
			}
		}
		return base, presetNum, true, nil
	}

	if argStr != "" || !ptzCodes[base] {
		return "", 0, false, fmt.Errorf("dahua: unknown PTZ code %q", code)
	}
	if speed < 1 {
		speed = 1
	}
	if speed > 8 {
		speed = 8
	}
	return base, speed, false, nil
}

// PTZControl drives PTZ over the existing DVRIP JSON-RPC session (no HTTP CGI,
// so it works on firmware whose ptz.cgi:80 is unreachable/rejected). It creates
// a PTZ control object (ptz.factory.instance) then issues ptz.start (or ptz.stop
// when start=false) with the same {code, arg1, arg2, arg3} the CGI uses — so
// every code works, including Focus*/Iris* and GotoPreset/SetPreset/ClearPreset.
// This is the method that actually succeeds on these cameras: ptz.moveContinuously
// (Direction vector) returns result=false on this protocol/firmware, whereas
// ptz.start returns true.
// channel is 0-based; for continuous motion speed is clamped to [1,8] and passed
// as arg2; for preset codes speed (or "Code:<presetNum>") carries the 1-based
// preset number [1,300] as arg2 with arg1=0, arg3=0.
func (c *Client) PTZControl(channel int, code string, speed int, start bool) error {
	normCode, arg2, isPreset, err := normalizePTZCommand(code, speed)
	if err != nil {
		return err
	}

	// NOTE: do NOT gate this on the "Ptz" config table — inut_204_110's H5AE
	// cams have working motors yet reject getConfig("Ptz"), so that heuristic
	// blocked real PTZ (including the STOP of an already-moving camera, which
	// is how a cam ends up spinning into its limit). Send the command as-is.
	inst, err := c.Call("ptz.factory.instance", map[string]any{"channel": channel})
	if err != nil {
		return err
	}
	if !inst.ok() {
		return fmt.Errorf("dahua: ptz.factory.instance failed: %s", respErr(inst))
	}
	var objID int64
	if err := json.Unmarshal(inst.Result, &objID); err != nil {
		return fmt.Errorf("dahua: ptz.factory.instance: unexpected result %.60s: %w", inst.Result, err)
	}
	defer func() {
		_, _ = c.CallObject("ptz.destroy", objID, nil)
	}()

	if normCode == "Stop" {
		// Older Dahua NVRs (e.g. DH-NVR4232-HDS2, 2019 firmware) do not implement
		// ptz.stopMove and silently drop the RPC without replying, hanging the
		// full socket timeout. Bound the ptz.stopMove probe to <=1.5s so we fall
		// back promptly to ptz.stop on firmware that ignores ptz.stopMove.
		prevTimeout := c.timeout
		if c.timeout <= 0 || c.timeout > 1500*time.Millisecond {
			c.timeout = 1500 * time.Millisecond
		}
		resp, serr := c.CallObject("ptz.stopMove", objID, nil)
		c.timeout = prevTimeout
		if serr == nil && resp.ok() {
			return nil
		}
		resp, serr = c.CallObject("ptz.stop", objID, map[string]any{
			"channel": channel, "code": "Up", "arg1": 0, "arg2": 0, "arg3": 0,
		})
		if serr != nil {
			return serr
		}
		if !resp.ok() {
			return fmt.Errorf("dahua: ptz.stop failed: %s", respErr(resp))
		}
		return nil
	}

	method := "ptz.start"
	arg1 := 0
	sendArg2 := arg2
	if !start {
		method = "ptz.stop"
		if !isPreset {
			sendArg2 = 0
		}
	} else if !isPreset {
		// Dahua/KBVision NVRs (e.g. DH-NVR4232-HDS3 driving Imou/KBVision H5AE)
		// read pan/tilt step speed from arg1 on DVRIP ptz.start (arg1=0 returns
		// result=true with zero motor movement). Setting arg1=arg2=speed works
		// uniformly across both NVRs and standalone IPCs, including diagonals.
		arg1 = arg2
	}
	resp, err := c.CallObject(method, objID, map[string]any{
		"channel": channel, "code": normCode, "arg1": arg1, "arg2": sendArg2, "arg3": 0,
	})
	if err != nil {
		return err
	}
	if !resp.ok() {
		return fmt.Errorf("dahua: %s failed: %s", method, respErr(resp))
	}
	return nil
}

// GetPTZPresets lists saved PTZ presets for a 0-based channel over DVRIP.
// It tries ptz.factory.instance -> ptz.getPresets first (Dahua NVRs and PTZ
// IPCs), and falls back to the Imou LeCollectionPoint configManager table when
// ptz.getPresets is unavailable or returns no entries.
func (c *Client) GetPTZPresets(ctx context.Context, ch int) ([]PTZPreset, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return nil, err
	}
	if ch < 0 {
		return nil, fmt.Errorf("dahua: invalid PTZ channel %d", ch)
	}

	var rpcErr error
	rpcSucceeded := false

	inst, err := c.Call("ptz.factory.instance", map[string]any{"channel": ch})
	if err != nil {
		return nil, err
	}
	if inst.ok() {
		var objID int64
		if uerr := json.Unmarshal(inst.Result, &objID); uerr == nil && objID != 0 {
			defer func() {
				_, _ = c.CallObject("ptz.destroy", objID, nil)
			}()
			if err := mediaCtxErr(ctx); err != nil {
				return nil, err
			}
			resp, err := c.CallObject("ptz.getPresets", objID, map[string]any{"channel": ch})
			if err != nil {
				return nil, err
			}
			if !resp.ok() {
				if err := mediaCtxErr(ctx); err != nil {
					return nil, err
				}
				resp, err = c.CallObject("ptz.getPresets", objID, nil)
				if err != nil {
					return nil, err
				}
			}
			if resp.ok() {
				rpcSucceeded = true
				presets := parsePTZPresetsResponse(resp)
				if len(presets) > 0 {
					return presets, nil
				}
			} else {
				rpcErr = &mediaRPCError{method: "ptz.getPresets", detail: respErr(resp)}
			}
		} else {
			rpcErr = fmt.Errorf("dahua: ptz.factory.instance: unexpected result %.60s", inst.Result)
		}
	} else {
		rpcErr = &mediaRPCError{method: "ptz.factory.instance", detail: respErr(inst)}
	}

	// Fallback: Imou consumer PTZ cameras store presets in LeCollectionPoint
	// (typically a flat array of preset point objects [{Pan,Tilt,Zoom,...}],
	// so fetch the full table first to avoid indexing into only preset 0).
	if err := mediaCtxErr(ctx); err != nil {
		return nil, err
	}
	raw, lcErr := c.mediaGetConfigRaw("LeCollectionPoint")
	if lcErr != nil {
		if !mediaIsRPCError(lcErr) {
			return nil, lcErr
		}
		if err := mediaCtxErr(ctx); err != nil {
			return nil, err
		}
		raw, lcErr = c.mediaGetConfigRaw(fmt.Sprintf("LeCollectionPoint[%d]", ch))
	}
	if lcErr == nil {
		presets := parseLeCollectionPointPresets(raw, ch)
		return presets, nil
	}
	if !mediaIsRPCError(lcErr) {
		return nil, lcErr
	}
	if rpcSucceeded {
		return []PTZPreset{}, nil
	}
	if rpcErr != nil {
		return nil, fmt.Errorf("dahua: GetPTZPresets ch=%d: %w (LeCollectionPoint fallback: %v)", ch, rpcErr, lcErr)
	}
	return nil, lcErr
}

func parsePTZPresetsResponse(resp rpcResp) []PTZPreset {
	var rawList []any
	if len(resp.Params) > 0 {
		var pm map[string]any
		if json.Unmarshal(resp.Params, &pm) == nil {
			for _, key := range []string{"presets", "Presets", "table", "list", "List"} {
				if arr, ok := pm[key].([]any); ok {
					rawList = arr
					break
				}
			}
		}
		if rawList == nil {
			var arr []any
			if json.Unmarshal(resp.Params, &arr) == nil {
				rawList = arr
			}
		}
	}
	if rawList == nil && len(resp.Result) > 0 {
		var arr []any
		if json.Unmarshal(resp.Result, &arr) == nil {
			rawList = arr
		}
	}
	return parsePresetItems(rawList)
}

func parseLeCollectionPointPresets(raw any, ch int) []PTZPreset {
	switch t := raw.(type) {
	case []any:
		if len(t) == 0 {
			return []PTZPreset{}
		}
		// Shape 1: channel-indexed array of preset arrays: [[{Pan,Tilt,...}, ...]]
		if _, isNestedArr := t[0].([]any); isNestedArr {
			if ch >= 0 && ch < len(t) {
				if arr, ok := t[ch].([]any); ok {
					return parsePresetItems(arr)
				}
			}
			return []PTZPreset{}
		}
		// Shape 2: channel-indexed array of wrapper objects holding a nested preset array.
		if firstMap, ok := t[0].(map[string]any); ok {
			if nested := extractNestedPresetArray(firstMap); nested != nil {
				if ch >= 0 && ch < len(t) {
					if cm, ok := t[ch].(map[string]any); ok {
						return parsePresetItems(extractNestedPresetArray(cm))
					}
				}
				return []PTZPreset{}
			}
		}
		// Shape 3: flat array of preset point objects (single-channel Imou IPC).
		if ch == 0 {
			return parsePresetItems(t)
		}
		return []PTZPreset{}
	case map[string]any:
		if nested := extractNestedPresetArray(t); nested != nil {
			return parsePresetItems(nested)
		}
		if ch == 0 {
			return parsePresetItems([]any{t})
		}
		return []PTZPreset{}
	default:
		return []PTZPreset{}
	}
}

func extractNestedPresetArray(m map[string]any) []any {
	for _, key := range []string{"Points", "CollectionPoints", "Presets", "presets", "List", "list"} {
		if arr, ok := m[key].([]any); ok {
			return arr
		}
	}
	return nil
}

func parsePresetItems(items []any) []PTZPreset {
	out := make([]PTZPreset, 0, len(items))
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		idx := mediaInt(m["Index"])
		if idx == 0 {
			idx = mediaInt(m["index"])
		}
		if idx == 0 {
			idx = mediaInt(m["ID"])
		}
		if idx == 0 {
			idx = i + 1
		}
		name := mediaString(m["Name"])
		if name == "" {
			name = mediaString(m["name"])
		}
		enabled := true
		if v, has := m["Enable"]; has {
			enabled = mediaBool(v)
		} else if v, has := m["enable"]; has {
			enabled = mediaBool(v)
		}
		out = append(out, PTZPreset{
			Index:    idx,
			Name:     name,
			Pan:      mediaFloat(m["Pan"]),
			Tilt:     mediaFloat(m["Tilt"]),
			Zoom:     mediaFloat(m["Zoom"]),
			StayTime: mediaInt(m["StayTime"]),
			Speed:    mediaInt(m["Speed"]),
			Enabled:  enabled,
		})
	}
	return out
}

// GetImouPTZExtras reads Imou auto-tracking (LeSmartTrack) and physical lens
// privacy mask (LeLensMask) for a 0-based channel. Missing/unsupported tables
// degrade gracefully with *Supported=false rather than failing.
func (c *Client) GetImouPTZExtras(ctx context.Context, ch int) (ImouPTZExtras, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return ImouPTZExtras{}, err
	}
	if ch < 0 {
		return ImouPTZExtras{}, fmt.Errorf("dahua: invalid channel %d", ch)
	}
	var out ImouPTZExtras

	// LeSmartTrack is typically [{"Enable": bool}] (verified on Imou FamA & FamB/H2).
	if m, err := c.mediaGetChannelMap("LeSmartTrack", ch); err == nil {
		out.SmartTrackSupported = true
		out.SmartTrack = mediaBoolKey(m, "Enable", "enable")
	} else if !mediaIsRPCError(err) {
		return out, err
	}

	if err := mediaCtxErr(ctx); err != nil {
		return out, err
	}

	// LeLensMask is typically {"Enable": bool} (verified on Imou FamB/H2; absent on FamA).
	if m, err := c.mediaGetChannelMap("LeLensMask", ch); err == nil {
		out.LensMaskSupported = true
		out.LensMask = mediaBoolKey(m, "Enable", "enable")
	} else if !mediaIsRPCError(err) {
		return out, err
	}

	return out, nil
}

// SetImouPTZExtras updates Imou auto-tracking (LeSmartTrack) and/or physical
// lens privacy mask (LeLensMask) via lossless RMW, reading back the resulting
// state. Passing nil for either pointer leaves that table untouched. If a
// requested table is not exposed by the device, ErrImouExtraUnsupported is
// returned (alongside the current read-back state).
func (c *Client) SetImouPTZExtras(ctx context.Context, ch int, smartTrack *bool, lensMask *bool) (ImouPTZExtras, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return ImouPTZExtras{}, err
	}
	if ch < 0 {
		return ImouPTZExtras{}, fmt.Errorf("dahua: invalid channel %d", ch)
	}

	var unsupported []string

	if smartTrack != nil {
		err := c.mediaMutateChannelMap("LeSmartTrack", ch, func(m map[string]any) error {
			mediaSetBoolKeyPreserve(m, *smartTrack, "Enable", "enable")
			return nil
		})
		if err != nil {
			if mediaIsRPCError(err) {
				unsupported = append(unsupported, "LeSmartTrack")
			} else {
				return ImouPTZExtras{}, err
			}
		}
	}

	if lensMask != nil {
		if err := mediaCtxErr(ctx); err != nil {
			return ImouPTZExtras{}, err
		}
		err := c.mediaMutateChannelMap("LeLensMask", ch, func(m map[string]any) error {
			mediaSetBoolKeyPreserve(m, *lensMask, "Enable", "enable")
			return nil
		})
		if err != nil {
			if mediaIsRPCError(err) {
				unsupported = append(unsupported, "LeLensMask")
			} else {
				return ImouPTZExtras{}, err
			}
		}
	}

	res, readErr := c.GetImouPTZExtras(ctx, ch)
	if readErr != nil {
		return res, readErr
	}
	if len(unsupported) > 0 {
		return res, fmt.Errorf("%w: %s", ErrImouExtraUnsupported, strings.Join(unsupported, ", "))
	}
	return res, nil
}

// ptzCodes are the PTZ operation codes this package accepts, matching Dahua's
// HTTP API (dahua_http_api_for_ipcsd-v1.40.pdf §7.2.3). Restricting to a
// known set keeps an arbitrary attacker-supplied string out of the CGI query
// (the code is otherwise interpolated straight into the URL).
var ptzCodes = map[string]bool{
	"Up": true, "Down": true, "Left": true, "Right": true,
	"LeftUp": true, "LeftDown": true, "RightUp": true, "RightDown": true,
	"ZoomWide": true, "ZoomTele": true,
	"FocusNear": true, "FocusFar": true,
	"IrisLarge": true, "IrisSmall": true,
	"GotoPreset": true, "SetPreset": true, "ClearPreset": true,
}

// PTZMove issues one PTZ control command over Dahua's HTTP CGI
// (GET /cgi-bin/ptz.cgi?action=start|stop&channel=<n>&code=<code>&arg1=0&arg2=<speed>&arg3=0),
// per dahua_http_api_for_ipcsd-v1.40.pdf §7.2.3. A PTZ pad works by issuing
// action="start" on press and action="stop" on release (same code), so the
// caller drives continuous motion; a brief start/stop pair is a single nudge.
// channel is 0-based. For continuous motion speed is clamped to [1,8]; for
// GotoPreset/SetPreset/ClearPreset speed (or "Code:<presetNum>") carries the
// 1-based preset number [1,300] as arg2. Like GetSnapshot this is plain
// HTTP+Digest on port 80, separate from the DVRIP session, so host must be bare
// (no port).
func PTZMove(ctx context.Context, host, user, pass string, channel int, code string, speed int, start bool, timeout time.Duration) error {
	normCode, arg2, isPreset, err := normalizePTZCommand(code, speed)
	if err != nil {
		return err
	}
	action := "stop"
	if start && normCode != "Stop" {
		action = "start"
	}
	if normCode == "Stop" {
		normCode = "Up"
		arg2 = 0
	}
	arg1 := 0
	if !isPreset && action == "start" {
		switch normCode {
		case "LeftUp", "LeftDown", "RightUp", "RightDown":
			arg1 = arg2
		}
	}

	digest := isapi.NewDigestTransport(user, pass, proxy.HTTPTransportWithTimeout(nil, timeout))
	client := &http.Client{Transport: digest, Timeout: timeout}
	url := fmt.Sprintf("http://%s:80/cgi-bin/ptz.cgi?action=%s&channel=%d&code=%s&arg1=%d&arg2=%d&arg3=0",
		host, action, channel, normCode, arg1, arg2)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("dahua: build ptz request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("dahua: ptz %s: %w", host, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("dahua: ptz %s: HTTP %d: %s", host, resp.StatusCode, snapshotTruncate(body, 200))
	}
	return nil
}
