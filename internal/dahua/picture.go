package dahua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// GetPicture reads back a channel's full color + picture-tuning config:
// VideoColor[ch][0] (Brightness/Contrast/Hue/Saturation) and
// VideoInOptions[ch] (Flip/Mirror/Rotate90/WhiteBalance/exposure/gain/
// backlight/antiflicker, plus the nested NightOptions/NormalOptions
// day-night sub-profiles), confirmed against
// dahua_http_api_for_ipcsd-v1.40.pdf §4.2/§4.3.
//
// Both maps are returned exactly as the device sends them (decoded JSON:
// string/bool/float64/nested map/array), deliberately not flattened into a
// hand-typed Go struct — the real field set varies by model/firmware (see
// GetVideoInputCaps), and duplicating ~90 field names into Go risks silent
// drift from what a given device actually exposes. Callers (the picture API
// handler, the UI) work generically off these maps; SetPicture accepts the
// same shape back for the fields being changed.
func (c *Client) getVideoColorChannel(ch int) (slots []any, obj map[string]any, indexed bool, err error) {
	if ch < 0 {
		return nil, nil, false, fmt.Errorf("channel %d out of range for VideoColor", ch)
	}
	// Prefer per-channel indexed getConfig("VideoColor[ch]") so 32-ch NVRs
	// (e.g. DH-NVR4232-HDS2) fetch only the requested channel (~10-30ms) instead
	// of pulling every channel in one table.
	if resp, gerr := c.Call("configManager.getConfig", map[string]any{"name": fmt.Sprintf("VideoColor[%d]", ch)}); gerr == nil && resp.ok() {
		var p struct {
			Table any `json:"table"`
		}
		if uerr := json.Unmarshal(resp.Params, &p); uerr == nil {
			switch t := p.Table.(type) {
			case []any:
				if len(t) > 0 {
					if m, ok := t[0].(map[string]any); ok {
						return t, m, true, nil
					}
				}
			case map[string]any:
				return []any{t}, t, true, nil
			}
		}
	}
	table, err := c.getTable("VideoColor")
	if err != nil {
		return nil, nil, false, err
	}
	m, err := videoColorObj(table, ch)
	if err != nil {
		return nil, nil, false, err
	}
	if arr, ok := table[ch].([]any); ok {
		return arr, m, false, nil
	}
	return []any{m}, m, false, nil
}

func (c *Client) getVideoInOptionsChannel(ch int) (map[string]any, error) {
	if ch < 0 {
		return nil, fmt.Errorf("channel %d out of range for VideoInOptions", ch)
	}
	// Prefer per-channel indexed getConfig("VideoInOptions[ch]") — on busy 32-ch
	// NVRs (e.g. DH-NVR4232-HDS2), full getConfig("VideoInOptions") fans out to
	// all 32 remote IPCs at once and returns null for timed-out slots (causing
	// "VideoInOptions channel N: unexpected shape"), while indexed [ch] queries
	// only the target camera reliably (~0.7s). Retry once on transient null.
	indexedName := fmt.Sprintf("VideoInOptions[%d]", ch)
	for attempt := 0; attempt < 2; attempt++ {
		if resp, gerr := c.Call("configManager.getConfig", map[string]any{"name": indexedName}); gerr == nil && resp.ok() {
			var p struct {
				Table any `json:"table"`
			}
			if uerr := json.Unmarshal(resp.Params, &p); uerr == nil {
				switch t := p.Table.(type) {
				case map[string]any:
					if len(t) > 0 {
						return t, nil
					}
				case []any:
					if len(t) > 0 {
						if m, ok := t[0].(map[string]any); ok && len(m) > 0 {
							return m, nil
						}
					}
				}
			}
		}
		if attempt == 0 {
			time.Sleep(200 * time.Millisecond)
		}
	}
	optsTable, err := c.getTable("VideoInOptions")
	if err != nil {
		return nil, err
	}
	return channelObj(optsTable, "VideoInOptions", ch)
}

func (c *Client) GetPicture(ch int) (color, options map[string]any, err error) {
	_, colorObj, _, err := c.getVideoColorChannel(ch)
	if err != nil {
		return nil, nil, err
	}
	optsObj, optsErr := c.getVideoInOptionsChannel(ch)
	if optsErr != nil {
		// On NVRs where a remote channel transiently fails VideoInOptions while
		// VideoColor succeeded, degrade gracefully to an empty options map so
		// basic color sliders (Brightness/Contrast/Saturation/Hue/Gamma) still load.
		return colorObj, map[string]any{}, nil
	}
	return colorObj, optsObj, nil
}

// SetPicture merges colorChanges into VideoColor[ch][0] and optionsChanges
// into VideoInOptions[ch] (GET-modify-SET, so any field not present in the
// *Changes maps is left untouched), writes both tables, then reads them back.
// The returned maps are the post-write, live device state — the caller/UI
// compares them against what was requested to report which fields actually
// took (the device can silently clamp or ignore a value it doesn't support,
// the same tri-state situation GOP/bitrate handle in camera.go).
func (c *Client) SetPicture(ch int, colorChanges, optionsChanges map[string]any) (color, options map[string]any, err error) {
	if len(colorChanges) > 0 {
		slots, obj, indexed, err := c.getVideoColorChannel(ch)
		if err != nil {
			return nil, nil, err
		}
		for k, v := range colorChanges {
			obj[k] = v
		}
		wroteIndexed := false
		if indexed {
			if resp, serr := c.Call("configManager.setConfig", map[string]any{
				"name":  fmt.Sprintf("VideoColor[%d]", ch),
				"table": slots,
			}); serr == nil && resp.ok() {
				wroteIndexed = true
			}
		}
		if !wroteIndexed {
			table, err := c.getTable("VideoColor")
			if err != nil {
				return nil, nil, err
			}
			fullObj, err := videoColorObj(table, ch)
			if err != nil {
				return nil, nil, err
			}
			for k, v := range colorChanges {
				fullObj[k] = v
			}
			if err := c.setTable("VideoColor", table); err != nil {
				return nil, nil, err
			}
		}
	}
	if len(optionsChanges) > 0 {
		suppLight, _ := optionsChanges["_SupplementLight"].(string)
		cleanOpts := make(map[string]any, len(optionsChanges))
		for k, v := range optionsChanges {
			if k == "_SupplementLight" {
				continue
			}
			cleanOpts[k] = v
		}
		if len(cleanOpts) > 0 {
			obj, err := c.getVideoInOptionsChannel(ch)
			if err != nil {
				return nil, nil, err
			}
			mergeNested(obj, cleanOpts)
			// Mirror top-level DayNightColor into NightOptions/NormalOptions so
			// active scheduled sub-profiles (e.g. Imou/Dahua VideoInMode) also
			// honor Full-Color (0), Auto (1), or B&W (2) immediately.
			if _, hasDNC := cleanOpts["DayNightColor"]; hasDNC {
				dncVal := obj["DayNightColor"]
				for _, subKey := range []string{"NightOptions", "NormalOptions"} {
					if sub, ok := obj[subKey].(map[string]any); ok {
						if _, exists := sub["DayNightColor"]; exists {
							sub["DayNightColor"] = dncVal
						}
					}
				}
			}
			if err := c.setChannelTable("VideoInOptions", ch, obj); err != nil {
				return nil, nil, err
			}
			if _, hasDNC := cleanOpts["DayNightColor"]; hasDNC {
				c.syncDayNightAndSupplementLight(ch, toInt(obj["DayNightColor"]), suppLight)
			}
		}
	}
	return c.GetPicture(ch)
}

// mergeNested copies src into dst key by key, recursing one level when both
// sides hold a nested object at the same key (so a caller can send just
// {"NightOptions": {"GainRed": 60}} without clobbering the rest of
// NightOptions). Deeper structures (arrays, e.g. BacklightRegion) are
// replaced wholesale, matching setTable's existing whole-value-replace
// behavior elsewhere in this package.
func mergeNested(dst, src map[string]any) {
	for k, v := range src {
		if sv, ok := v.(map[string]any); ok {
			if dv, ok := dst[k].(map[string]any); ok {
				mergeNested(dv, sv)
				continue
			}
		}
		// Coerce numeric strings (e.g. HTML <select> "0"/"1"/"2" for
		// DayNightColor, Rotate90, ExposureMode) when the device's existing
		// field is a JSON number so Sonia cJSON_IsNumber accepts the write.
		if s, isStr := v.(string); isStr {
			if _, dstIsNum := dst[k].(float64); dstIsNum {
				if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
					dst[k] = f
					continue
				}
			}
		}
		dst[k] = v
	}
}

// syncDayNightAndSupplementLight best-effort synchronizes auxiliary Dahua/Imou
// day-night and dual-light tables (VideoInDayNight, LightGlobal, Lighting_V2,
// LightingScheme) symmetrically when DayNightColor changes:
//   - dnc == 0 (Full-Color / Always Color): sets VideoInDayNight[*].Mode = "Color",
//     enables LightGlobal, sets WhiteLight PercentOfMaxBrightness = 100 in
//     Lighting_V2 across Day/Night/Normal profiles, and switches LightingScheme
//     to WhiteLightMode (unless overridden by supplementLight).
//   - dnc == 1 (Auto): sets VideoInDayNight[*].Mode = "Brightness" and restores
//     LightingScheme to InfraredMode so Dual-Light cameras do not stay stuck on
//     WhiteLightMode overnight.
//   - dnc == 2 (Always B&W): sets VideoInDayNight[*].Mode = "BlackWhite" and
//     restores LightingScheme to InfraredMode.
//
// Optional supplementLight override:
//   - "" / "auto": automatic symmetry described above
//   - "keep": only update VideoInDayNight, leave LED/IR light tables untouched
//   - "Off": disable LightGlobal[ch].Enable = false
//   - "InfraredMode" | "WhiteLightMode" | "AIMixLightMode": force LightingScheme mode
func (c *Client) syncDayNightAndSupplementLight(ch, dnc int, supplementLight string) {
	dnMode := "Brightness"
	switch dnc {
	case 0:
		dnMode = "Color"
	case 2:
		dnMode = "BlackWhite"
	}
	if dnTable, err := c.getTable("VideoInDayNight"); err == nil && ch >= 0 && ch < len(dnTable) {
		if profiles, ok := dnTable[ch].([]any); ok {
			changed := false
			for _, p := range profiles {
				if pm, ok := p.(map[string]any); ok && pm["Mode"] != dnMode {
					pm["Mode"] = dnMode
					changed = true
				}
			}
			if changed {
				_ = c.setTable("VideoInDayNight", dnTable)
			}
		}
	}

	sl := strings.TrimSpace(supplementLight)
	if strings.EqualFold(sl, "keep") {
		return
	}
	if strings.EqualFold(sl, "off") {
		c.setLightGlobal(ch, false)
		return
	}

	targetScheme := ""
	switch {
	case strings.EqualFold(sl, "InfraredMode"):
		targetScheme = "InfraredMode"
	case strings.EqualFold(sl, "WhiteLightMode"):
		targetScheme = "WhiteLightMode"
	case strings.EqualFold(sl, "AIMixLightMode"):
		targetScheme = "AIMixLightMode"
	default:
		if dnc == 0 {
			targetScheme = "WhiteLightMode"
		} else {
			targetScheme = "InfraredMode"
		}
	}

	c.setLightGlobal(ch, true)

	if targetScheme == "WhiteLightMode" {
		if v2Table, err := c.getTable("Lighting_V2"); err == nil && ch >= 0 && ch < len(v2Table) {
			if profiles, ok := v2Table[ch].([]any); ok {
				changed := false
				for _, prof := range profiles {
					entries, ok := prof.([]any)
					if !ok {
						continue
					}
					for _, item := range entries {
						em, ok := item.(map[string]any)
						if !ok || em["LightType"] != "WhiteLight" {
							continue
						}
						if curMode, hasMode := em["Mode"]; hasMode && curMode != "Auto" {
							em["Mode"] = "Auto"
							changed = true
						}
						if toInt(em["PercentOfMaxBrightness"]) == 0 {
							em["PercentOfMaxBrightness"] = float64(100)
							changed = true
						}
					}
				}
				if changed {
					_ = c.setTable("Lighting_V2", v2Table)
				}
			}
		}
	}

	c.syncLightingScheme(ch, targetScheme)
}

func (c *Client) setLightGlobal(ch int, enable bool) {
	if lgTable, err := c.getTable("LightGlobal"); err == nil && ch >= 0 && ch < len(lgTable) {
		if lgObj, ok := lgTable[ch].(map[string]any); ok {
			if cur, isBool := lgObj["Enable"].(bool); !isBool || cur != enable {
				lgObj["Enable"] = enable
				_ = c.setTable("LightGlobal", lgTable)
			}
		}
	}
}

// syncLightingScheme performs GET-modify-SET on LightingScheme, supporting both
// Dahua IPC array tables ([[{"LightingMode":...}]]) and Imou IPC object tables
// ({"": [{"LightingMode":...}]}). Writes back only if a profile actually changed.
func (c *Client) syncLightingScheme(ch int, targetMode string) {
	if targetMode == "" {
		return
	}
	resp, err := c.Call("configManager.getConfig", map[string]any{"name": "LightingScheme"})
	if err != nil || !resp.ok() || len(resp.Params) == 0 {
		return
	}
	var p struct {
		Table any `json:"table"`
	}
	if err := json.Unmarshal(resp.Params, &p); err != nil || p.Table == nil {
		return
	}
	if !mutateLightingSchemeTable(p.Table, ch, targetMode) {
		return
	}
	_, _ = c.Call("configManager.setConfig", map[string]any{
		"name":  "LightingScheme",
		"table": p.Table,
	})
}

func mutateLightingSchemeTable(table any, ch int, targetMode string) bool {
	mutateSlice := func(entries []any) bool {
		changed := false
		for _, item := range entries {
			if m, ok := item.(map[string]any); ok {
				if cur, _ := m["LightingMode"].(string); cur != targetMode {
					m["LightingMode"] = targetMode
					changed = true
				}
			}
		}
		return changed
	}

	switch t := table.(type) {
	case []any:
		if ch >= 0 && ch < len(t) {
			if entries, ok := t[ch].([]any); ok {
				return mutateSlice(entries)
			}
		}
	case map[string]any:
		chKey := strconv.Itoa(ch)
		if entries, ok := t[chKey].([]any); ok {
			return mutateSlice(entries)
		}
		if entries, ok := t[""].([]any); ok {
			return mutateSlice(entries)
		}
	}
	return false
}

// videoColorObj navigates table[ch][0] to the color-config object.
// VideoColor is doubly-indexed (table.VideoColor[ChannelNo][ColorConfigNo]
// per §4.2) — this project only ever reads/writes ColorConfigNo 0 ("Color
// Config 1"), the config active by default with no TimeSection restriction.
func videoColorObj(table []any, ch int) (map[string]any, error) {
	if ch < 0 || ch >= len(table) {
		return nil, fmt.Errorf("channel %d out of range for VideoColor (have %d)", ch, len(table))
	}
	arr, ok := table[ch].([]any)
	if !ok || len(arr) == 0 {
		return nil, fmt.Errorf("VideoColor channel %d: no color config entries", ch)
	}
	obj, ok := arr[0].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("VideoColor channel %d config 0: unexpected shape", ch)
	}
	return obj, nil
}

// GetVideoInputCaps reads a channel's video-input capability flags over pure
// DVRIP, trying devVideoInput.getCapsEx({"channel":ch}) first and falling back
// to devVideoInput.getCaps({"channel":ch}). Nested capability sections (such as
// VideoImageControl.{Flip,Mirror,Rotate90} and VideoInColor) are preserved
// intact while promoting scalar leaf flags to top-level keys (when absent) so
// both rich capability callers and picture.js work seamlessly without HTTP :80.
func (c *Client) GetVideoInputCaps(channel int) (map[string]any, error) {
	var firstErr error
	for _, method := range []string{"devVideoInput.getCapsEx", "devVideoInput.getCaps"} {
		resp, err := c.Call(method, map[string]any{"channel": channel})
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", method, err)
			}
			continue
		}
		if !resp.ok() {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s failed: %s", method, respErr(resp))
			}
			continue
		}
		caps, decErr := decodeVideoInputCapsParams(resp.Params)
		if decErr != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", method, decErr)
			}
			continue
		}
		return normalizeVideoInputCaps(caps), nil
	}
	if firstErr != nil {
		return nil, fmt.Errorf("dahua: GetVideoInputCaps ch=%d: %w", channel, firstErr)
	}
	return nil, fmt.Errorf("dahua: GetVideoInputCaps ch=%d: unsupported", channel)
}

func decodeVideoInputCapsParams(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty params")
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("decode caps: %w", err)
	}
	for _, key := range []string{"caps", "Caps"} {
		if sub, ok := m[key].(map[string]any); ok && len(sub) > 0 {
			return sub, nil
		}
	}
	if len(m) > 0 {
		return m, nil
	}
	return nil, fmt.Errorf("empty caps object")
}

// normalizeVideoInputCaps preserves the full nested DVRIP capability object and
// promotes scalar leaf flags from 1-level nested sections (e.g.
// VideoImageControl.Flip -> Flip) when the top-level key is not already set.
func normalizeVideoInputCaps(caps map[string]any) map[string]any {
	out := make(map[string]any, len(caps)+8)
	for k, v := range caps {
		out[k] = v
	}
	for _, v := range caps {
		sub, ok := v.(map[string]any)
		if !ok {
			continue
		}
		for sk, sv := range sub {
			if _, exists := out[sk]; exists {
				continue
			}
			switch sv.(type) {
			case bool, float64, int, string:
				out[sk] = sv
			}
		}
	}
	return out
}

// GetVideoInputCaps reads a channel's video-input capability flags, trying pure
// DVRIP FIRST (devVideoInput.getCapsEx -> devVideoInput.getCaps over :37777 /
// :8888 fallback) and falling back to HTTP CGI (/cgi-bin/devVideoInput.cgi?action=getCaps)
// using dynamically discovered Web.Port only when DVRIP is unavailable.
func GetVideoInputCaps(ctx context.Context, host, user, pass string, channel int, timeout time.Duration) (map[string]any, error) {
	return GetVideoInputCapsWithOptions(ctx, host, 0, user, pass, channel, DialOptions{Timeout: timeout})
}

// GetVideoInputCapsWithPort is like GetVideoInputCaps with an explicit DVRIP port.
func GetVideoInputCapsWithPort(ctx context.Context, host string, port int, user, pass string, channel int, timeout time.Duration) (map[string]any, error) {
	return GetVideoInputCapsWithOptions(ctx, host, port, user, pass, channel, DialOptions{Timeout: timeout})
}

// GetVideoInputCapsWithOptions is like GetVideoInputCapsWithPort with explicit DialOptions.
func GetVideoInputCapsWithOptions(ctx context.Context, host string, port int, user, pass string, channel int, opts DialOptions) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := opts.Timeout
	bareHost, dvripPort, tryDVRIP := shouldTryDVRIPForHost(host, port)
	if tryDVRIP {
		dialOpts := opts
		if dialOpts.Timeout <= 0 || dialOpts.Timeout > 4*time.Second {
			dialOpts.Timeout = 4 * time.Second
		}
		cli, _, dialErr := dialDahuaWithKBVisionFallback(ctx, bareHost, dvripPort, user, pass, dialOpts)
		if dialErr != nil {
			if errors.Is(dialErr, ErrAuthFailed) || errors.Is(dialErr, ErrAccountLocked) {
				return nil, dialErr
			}
			return getVideoInputCapsCGI(ctx, formatHTTPHostPort(bareHost, 80), user, pass, channel, timeout)
		}
		defer cli.Close()
		caps, dvripErr := cli.GetVideoInputCaps(channel)
		if dvripErr == nil {
			return caps, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		webPort := resolveWebPort(cli)
		cgiCaps, cgiErr := getVideoInputCapsCGI(ctx, formatHTTPHostPort(bareHost, webPort), user, pass, channel, timeout)
		if cgiErr == nil {
			return cgiCaps, nil
		}
		return nil, fmt.Errorf("dahua: getCaps %s: dvrip: %v; cgi(port %d): %w", bareHost, dvripErr, webPort, cgiErr)
	}
	return getVideoInputCapsCGI(ctx, host, user, pass, channel, timeout)
}

func getVideoInputCapsCGI(ctx context.Context, hostPort, user, pass string, channel int, timeout time.Duration) (map[string]any, error) {
	// Cap best-effort HTTP CGI probe at 2.5s so standalone Imou/Dahua IPCs
	// whose HTTP port is a non-CGI stub (or behind DVRIP-only NAT) never stall
	// GET /api/picture for 30s.
	if timeout <= 0 || timeout > 2500*time.Millisecond {
		timeout = 2500 * time.Millisecond
	}
	digest := isapi.NewDigestTransport(user, pass, proxy.HTTPTransportWithTimeout(nil, timeout))
	client := &http.Client{Transport: digest, Timeout: timeout}
	u := fmt.Sprintf("http://%s/cgi-bin/devVideoInput.cgi?action=getCaps&channel=%d", formatHTTPHostPort(hostPort, 0), channel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("dahua: build getCaps request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("dahua: getCaps %s: %w", hostPort, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("dahua: read getCaps %s: %w", hostPort, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("dahua: getCaps %s: HTTP %d: %s", hostPort, resp.StatusCode, snapshotTruncate(body, 200))
	}
	return parseCapsLines(string(body)), nil
}

// parseCapsLines decodes the text/plain "caps.Field=Value" body §4.3.1
// documents, stripping the "caps." prefix so callers key off plain field
// names (e.g. "Flip", "WhiteBalance") matching GetPicture's VideoInOptions
// keys.
func parseCapsLines(body string) map[string]any {
	out := map[string]any{}
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "caps."))
		i := strings.IndexByte(line, '=')
		if i < 0 {
			continue
		}
		out[line[:i]] = line[i+1:]
	}
	return out
}
