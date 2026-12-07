package dahua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// OSDCanvasMax is Dahua's normalized VideoWidget coordinate space (0..8192).
const OSDCanvasMax = 8192

// DefaultPrivacyMaskMaxZones is the default number of VideoWidget.Covers slots
// exposed by Dahua/KBVision/Imou devices when the table does not pre-populate them.
const DefaultPrivacyMaskMaxZones = 4

// ErrDeterrenceUnsupported is returned by TriggerDeterrence when the device or
// channel does not support the requested CoaxialControlIO actuator (e.g.
// SupportControlSpeaker==0 on Imou FamA or fixed non-deterrence IPCs).
var ErrDeterrenceUnsupported = errors.New("dahua: active deterrence actuator not supported on this device/channel")

// --- Shared internal DVRIP helpers (uniquely media-prefixed for package isolation) ---

type mediaRPCError struct {
	method          string
	detail          string
	authorityDenied bool
}

func (e *mediaRPCError) Error() string {
	return fmt.Sprintf("dahua: %s failed: %s", e.method, e.detail)
}

func (e *mediaRPCError) Unwrap() error {
	if e.authorityDenied {
		return ErrDVRIPAuthorityDenied
	}
	return nil
}

func mediaIsRPCError(err error) bool {
	var re *mediaRPCError
	return errors.As(err, &re)
}

func mediaCtxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

// mediaGetConfigRaw fetches configManager.getConfig for name and returns params.table
// regardless of whether the firmware returns a JSON array or a JSON object.
// RPC-level failures (!resp.ok()) are wrapped as *mediaRPCError so callers can
// distinguish unsupported tables / authority errors from transport failures.
func (c *Client) mediaGetConfigRaw(name string) (any, error) {
	resp, err := c.Call("configManager.getConfig", map[string]any{"name": name})
	if err != nil {
		return nil, err
	}
	if !resp.ok() {
		return nil, &mediaRPCError{
			method:          "getConfig " + name,
			detail:          respErr(resp),
			authorityDenied: nvrsysIsAuthorityErr(resp),
		}
	}
	var p struct {
		Table any `json:"table"`
	}
	if err := json.Unmarshal(resp.Params, &p); err != nil {
		return nil, fmt.Errorf("dahua: getConfig %s: decode table: %w", name, err)
	}
	if p.Table == nil {
		return nil, &mediaRPCError{method: "getConfig " + name, detail: "empty table"}
	}
	return p.Table, nil
}

// mediaSetConfigRaw writes configManager.setConfig for name with an arbitrary table value.
func (c *Client) mediaSetConfigRaw(name string, table any) error {
	resp, err := c.Call("configManager.setConfig", map[string]any{"name": name, "table": table})
	if err != nil {
		return err
	}
	if !resp.ok() {
		return &mediaRPCError{
			method:          "setConfig " + name,
			detail:          respErr(resp),
			authorityDenied: nvrsysIsAuthorityErr(resp),
		}
	}
	return nil
}

// mediaGetChannelMap fetches a per-channel config object by trying name[ch]
// first and falling back to full table name. Supports array-shaped tables
// ([ch0, ch1, ...]) and single-channel object-shaped tables ({...} when ch==0).
func (c *Client) mediaGetChannelMap(name string, ch int) (map[string]any, error) {
	if ch < 0 {
		return nil, fmt.Errorf("dahua: invalid channel %d for %s", ch, name)
	}
	indexed := fmt.Sprintf("%s[%d]", name, ch)
	raw, err := c.mediaGetConfigRaw(indexed)
	if err == nil {
		if m, ok := raw.(map[string]any); ok {
			return m, nil
		}
		if arr, ok := raw.([]any); ok && len(arr) > 0 {
			if m, ok := arr[0].(map[string]any); ok {
				return m, nil
			}
		}
	} else if !mediaIsRPCError(err) {
		return nil, err
	}

	full, err := c.mediaGetConfigRaw(name)
	if err != nil {
		return nil, err
	}
	switch t := full.(type) {
	case []any:
		if ch >= len(t) {
			return nil, &mediaRPCError{
				method: "getConfig " + name,
				detail: fmt.Sprintf("channel %d out of range (have %d)", ch, len(t)),
			}
		}
		m, ok := t[ch].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("dahua: %s[%d]: unexpected shape %T", name, ch, t[ch])
		}
		return m, nil
	case map[string]any:
		if ch != 0 {
			return nil, &mediaRPCError{
				method: "getConfig " + name,
				detail: fmt.Sprintf("channel %d out of range for flat object table", ch),
			}
		}
		return t, nil
	default:
		return nil, fmt.Errorf("dahua: %s: unexpected table shape %T", name, full)
	}
}

// mediaMutateChannelMap performs a lossless read-modify-write on a per-channel
// config table (trying indexed name[ch] first, falling back to full-table RMW
// if the device rejects indexed GET or SET). Untouched keys and sibling channels
// are preserved verbatim.
func (c *Client) mediaMutateChannelMap(name string, ch int, mutate func(map[string]any) error) error {
	if ch < 0 {
		return fmt.Errorf("dahua: invalid channel %d for %s", ch, name)
	}
	indexed := fmt.Sprintf("%s[%d]", name, ch)
	if raw, err := c.mediaGetConfigRaw(indexed); err == nil {
		if m, ok := raw.(map[string]any); ok {
			if err := mutate(m); err != nil {
				return err
			}
			setErr := c.mediaSetConfigRaw(indexed, m)
			if setErr == nil || !mediaIsRPCError(setErr) {
				return setErr
			}
			// Device accepted indexed GET but rejected indexed SET; fall through to full table RMW.
		}
	} else if !mediaIsRPCError(err) {
		return err
	}

	full, err := c.mediaGetConfigRaw(name)
	if err != nil {
		return err
	}
	switch t := full.(type) {
	case []any:
		if ch >= len(t) {
			return &mediaRPCError{
				method: "setConfig " + name,
				detail: fmt.Sprintf("channel %d out of range (have %d)", ch, len(t)),
			}
		}
		m, ok := t[ch].(map[string]any)
		if !ok {
			return fmt.Errorf("dahua: %s[%d]: unexpected shape %T", name, ch, t[ch])
		}
		if err := mutate(m); err != nil {
			return err
		}
		t[ch] = m
		return c.mediaSetConfigRaw(name, t)
	case map[string]any:
		if ch != 0 {
			return &mediaRPCError{
				method: "setConfig " + name,
				detail: fmt.Sprintf("channel %d out of range for flat object table", ch),
			}
		}
		if err := mutate(t); err != nil {
			return err
		}
		return c.mediaSetConfigRaw(name, t)
	default:
		return fmt.Errorf("dahua: %s: unexpected table shape %T", name, full)
	}
}

// mediaGetScalarIntSlot reads a numeric volume slot from tables like
// AudioInputVolume ([100]) or AudioOutputVolume ([100]), also tolerating
// object variants ([{"Volume": 100}] or {"Volume": 100}).
func (c *Client) mediaGetScalarIntSlot(name string, ch int) (int, error) {
	raw, err := c.mediaGetConfigRaw(name)
	if err != nil {
		return 0, err
	}
	switch t := raw.(type) {
	case []any:
		if ch < 0 || ch >= len(t) {
			return 0, &mediaRPCError{
				method: "getConfig " + name,
				detail: fmt.Sprintf("channel %d out of range (have %d)", ch, len(t)),
			}
		}
		if m, ok := t[ch].(map[string]any); ok {
			if v, ok := mediaIntOK(m["Volume"]); ok {
				return v, nil
			}
			if v, ok := mediaIntOK(m["volume"]); ok {
				return v, nil
			}
			return 0, fmt.Errorf("dahua: %s[%d]: missing Volume field", name, ch)
		}
		if v, ok := mediaIntOK(t[ch]); ok {
			return v, nil
		}
		return 0, fmt.Errorf("dahua: %s[%d]: unexpected element %T", name, ch, t[ch])
	case map[string]any:
		if ch != 0 {
			return 0, &mediaRPCError{
				method: "getConfig " + name,
				detail: fmt.Sprintf("channel %d out of range for flat table", ch),
			}
		}
		if v, ok := mediaIntOK(t["Volume"]); ok {
			return v, nil
		}
		if v, ok := mediaIntOK(t["volume"]); ok {
			return v, nil
		}
		return 0, fmt.Errorf("dahua: %s: missing Volume field", name)
	default:
		return 0, fmt.Errorf("dahua: %s: unexpected table shape %T", name, raw)
	}
}

// mediaSetScalarIntSlot updates a numeric volume slot via lossless RMW,
// preserving the exact shape (scalar array vs object array vs object) returned
// by the device.
func (c *Client) mediaSetScalarIntSlot(name string, ch int, val int) error {
	raw, err := c.mediaGetConfigRaw(name)
	if err != nil {
		return err
	}
	switch t := raw.(type) {
	case []any:
		if ch < 0 || ch >= len(t) {
			return &mediaRPCError{
				method: "setConfig " + name,
				detail: fmt.Sprintf("channel %d out of range (have %d)", ch, len(t)),
			}
		}
		if m, ok := t[ch].(map[string]any); ok {
			if _, hasLower := m["volume"]; hasLower {
				m["volume"] = val
			} else {
				m["Volume"] = val
			}
			t[ch] = m
		} else {
			t[ch] = val
		}
		return c.mediaSetConfigRaw(name, t)
	case map[string]any:
		if ch != 0 {
			return &mediaRPCError{
				method: "setConfig " + name,
				detail: fmt.Sprintf("channel %d out of range for flat table", ch),
			}
		}
		if _, hasLower := t["volume"]; hasLower {
			t["volume"] = val
		} else {
			t["Volume"] = val
		}
		return c.mediaSetConfigRaw(name, t)
	default:
		return fmt.Errorf("dahua: %s: unexpected table shape %T", name, raw)
	}
}

func mediaBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case json.Number:
		n, _ := x.Int64()
		return n != 0
	case string:
		s := strings.TrimSpace(strings.ToLower(x))
		return s == "true" || s == "1" || s == "on" || s == "yes"
	}
	return false
}

func mediaBoolKey(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return mediaBool(v)
		}
	}
	return false
}

func mediaSetBoolKeyPreserve(m map[string]any, val bool, preferred, alt string) {
	if _, hasAlt := m[alt]; hasAlt {
		if _, hasPref := m[preferred]; !hasPref {
			m[alt] = val
			return
		}
	}
	m[preferred] = val
}

func mediaInt(v any) int {
	n, _ := mediaIntOK(v)
	return n
}

func mediaIntOK(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case uint32:
		return int(x), true
	case float64:
		return int(x), true
	case json.Number:
		n, err := x.Int64()
		if err != nil {
			return 0, false
		}
		return int(n), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		if err != nil {
			return 0, false
		}
		return n, true
	}
	return 0, false
}

func mediaUint32(v any) uint32 {
	switch x := v.(type) {
	case uint32:
		return x
	case int:
		if x < 0 {
			return 0
		}
		return uint32(x)
	case int64:
		if x < 0 {
			return 0
		}
		return uint32(x)
	case float64:
		if x < 0 {
			return 0
		}
		return uint32(x)
	case json.Number:
		n, err := x.Int64()
		if err != nil || n < 0 {
			return 0
		}
		return uint32(n)
	case string:
		n, err := strconv.ParseUint(strings.TrimSpace(x), 0, 32)
		if err != nil {
			return 0
		}
		return uint32(n)
	}
	return 0
}

func mediaFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	}
	return 0
}

func mediaString(v any) string {
	s, _ := v.(string)
	return s
}

func mediaParseRect(v any) ([4]int, bool) {
	arr, ok := v.([]any)
	if !ok || len(arr) < 4 {
		return [4]int{}, false
	}
	var r [4]int
	for i := 0; i < 4; i++ {
		r[i] = mediaInt(arr[i])
	}
	return r, true
}

func mediaValidateRect(r [4]int, label string) error {
	if r[0] < 0 || r[1] < 0 || r[2] < 0 || r[3] < 0 ||
		r[0] > OSDCanvasMax || r[1] > OSDCanvasMax || r[2] > OSDCanvasMax || r[3] > OSDCanvasMax {
		return fmt.Errorf("dahua: %s rect %v out of 0..%d bounds", label, r, OSDCanvasMax)
	}
	if r[2] < r[0] || r[3] < r[1] {
		return fmt.Errorf("dahua: %s rect %v has x2<x1 or y2<y1", label, r)
	}
	return nil
}

// --- 1. Audio Full Control (Encode Main/Sub + Volumes + Denoise + Input + AudioDetect) ---

// AudioStreamDVRIP describes one stream's audio encoding parameters from
// Encode[ch].MainFormat[0] or ExtraFormat[0].
type AudioStreamDVRIP struct {
	Enable      bool   `json:"enable"`
	Compression string `json:"compression"` // "AAC" | "G.711A" | "G.711Mu" | "PCM" | "G.726"
	Frequency   int    `json:"frequency"`   // Hz, e.g. 8000, 16000, 32000, 48000
	Bitrate     int    `json:"bitrate"`     // device-native bitrate value (e.g. 64 or 64000)
	Depth       int    `json:"depth,omitempty"`
}

// AudioDetectDVRIP holds AudioDetect[ch] audio anomaly detection settings.
type AudioDetectDVRIP struct {
	Supported        bool `json:"supported"`
	Enable           bool `json:"enable"`
	AnomalyDetect    bool `json:"anomalyDetect"`
	AnomalySensitive int  `json:"anomalySensitive"` // 0..100
}

// AudioFullDVRIP aggregates stream audio encoding, mic/speaker volumes, noise
// reduction, audio input source, and audio anomaly detection for one channel.
type AudioFullDVRIP struct {
	Channel               int              `json:"channel"`
	Main                  AudioStreamDVRIP `json:"main"`
	Sub                   AudioStreamDVRIP `json:"sub"`
	SubSupported          bool             `json:"subSupported"`
	InputVolume           int              `json:"inputVolume"` // 0..100
	InputVolumeSupported  bool             `json:"inputVolumeSupported"`
	OutputVolume          int              `json:"outputVolume"` // 0..100
	OutputVolumeSupported bool             `json:"outputVolumeSupported"`
	DenoiseEnable         bool             `json:"denoiseEnable"` // AudioInDenoise[ch].enable
	DenoiseSupported      bool             `json:"denoiseSupported"`
	AudioSource           string           `json:"audioSource"` // "Mic" | "LineIn"
	AudioSourceSupported  bool             `json:"audioSourceSupported"`
	AudioDetect           AudioDetectDVRIP `json:"audioDetect"`
	SupportedCodecs       []string         `json:"supportedCodecs,omitempty"`
}

// AudioStreamDVRIPUpdate carries partial audio encode updates for one stream.
type AudioStreamDVRIPUpdate struct {
	Enable      *bool   `json:"enable,omitempty"`
	Compression *string `json:"compression,omitempty"`
	Frequency   *int    `json:"frequency,omitempty"`
	Bitrate     *int    `json:"bitrate,omitempty"`
}

// AudioDetectDVRIPUpdate carries partial updates for AudioDetect[ch].
type AudioDetectDVRIPUpdate struct {
	Enable           *bool `json:"enable,omitempty"`
	AnomalyDetect    *bool `json:"anomalyDetect,omitempty"`
	AnomalySensitive *int  `json:"anomalySensitive,omitempty"` // 0..100
}

// AudioFullDVRIPUpdate carries partial updates for SetAudioFullDVRIP.
// Only non-nil fields are modified; all untouched audio keys and every Encode
// Video field are preserved losslessly.
type AudioFullDVRIPUpdate struct {
	Main          *AudioStreamDVRIPUpdate `json:"main,omitempty"`
	Sub           *AudioStreamDVRIPUpdate `json:"sub,omitempty"`
	InputVolume   *int                    `json:"inputVolume,omitempty"`   // 0..100
	OutputVolume  *int                    `json:"outputVolume,omitempty"`  // 0..100
	DenoiseEnable *bool                   `json:"denoiseEnable,omitempty"` // AudioInDenoise
	AudioSource   *string                 `json:"audioSource,omitempty"`   // "Mic" | "LineIn"
	AudioDetect   *AudioDetectDVRIPUpdate `json:"audioDetect,omitempty"`
}

func normalizeDahuaAudioCodec(raw string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "AAC":
		return "AAC", nil
	case "G.711A", "G711A", "G.711ALAW":
		return "G.711A", nil
	case "G.711MU", "G711MU", "G.711U", "G711U", "G.711ULAW":
		return "G.711Mu", nil
	case "PCM":
		return "PCM", nil
	case "G.726", "G726":
		return "G.726", nil
	case "G.722.1", "G722.1":
		return "G.722.1", nil
	case "G.729", "G729":
		return "G.729", nil
	case "MP2L2", "MPEG2-LAYER2":
		return "MP2L2", nil
	default:
		return "", fmt.Errorf("dahua: unsupported audio codec %q", raw)
	}
}

func normalizeDahuaAudioSource(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "mic", "micin":
		return "Mic", nil
	case "linein", "line":
		return "LineIn", nil
	default:
		return "", fmt.Errorf("dahua: unsupported AudioSource %q (must be Mic or LineIn)", raw)
	}
}

func parseAudioStreamFromFormat(fmtObj map[string]any) AudioStreamDVRIP {
	out := AudioStreamDVRIP{
		Enable: mediaBool(fmtObj["AudioEnable"]),
	}
	if a, ok := fmtObj["Audio"].(map[string]any); ok {
		out.Compression = mediaString(a["Compression"])
		out.Frequency = mediaInt(a["Frequency"])
		if v, ok := mediaIntOK(a["Bitrate"]); ok {
			out.Bitrate = v
		} else if v, ok := mediaIntOK(a["BitRate"]); ok {
			out.Bitrate = v
		}
		out.Depth = mediaInt(a["Depth"])
	}
	return out
}

func applyAudioStreamUpdate(fmtObj map[string]any, upd *AudioStreamDVRIPUpdate, normCodec string) {
	if upd.Enable != nil {
		fmtObj["AudioEnable"] = *upd.Enable
	}
	if upd.Compression != nil || upd.Frequency != nil || upd.Bitrate != nil {
		audio := subMap(fmtObj, "Audio")
		if upd.Compression != nil {
			audio["Compression"] = normCodec
		}
		if upd.Frequency != nil {
			audio["Frequency"] = *upd.Frequency
		}
		if upd.Bitrate != nil {
			// Preserve firmware key casing ("BitRate" vs "Bitrate") when present.
			if _, hasCap := audio["BitRate"]; hasCap {
				if _, hasLow := audio["Bitrate"]; !hasLow {
					audio["BitRate"] = *upd.Bitrate
					return
				}
			}
			audio["Bitrate"] = *upd.Bitrate
		}
	}
}

// GetAudioFullDVRIP reads full audio configuration for a 0-based channel over
// DVRIP: Encode[ch] Main/Extra1 audio, AudioInputVolume, AudioOutputVolume,
// AudioInDenoise, AudioInput, AudioDetect[ch], and best-effort supported audio
// codecs from devAudioEncode.getTypes.
func (c *Client) GetAudioFullDVRIP(ctx context.Context, ch int) (AudioFullDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return AudioFullDVRIP{}, err
	}
	if ch < 0 {
		return AudioFullDVRIP{}, fmt.Errorf("dahua: invalid audio channel %d", ch)
	}
	out := AudioFullDVRIP{Channel: ch}

	// 1. Encode[ch] MainFormat[0] and ExtraFormat[0].
	encObj, err := c.mediaGetChannelMap("Encode", ch)
	if err != nil {
		return out, fmt.Errorf("dahua: GetAudioFullDVRIP Encode[%d]: %w", ch, err)
	}
	mainFmt, err := formatOfChannel(encObj, StreamMain)
	if err != nil {
		return out, fmt.Errorf("dahua: GetAudioFullDVRIP Encode[%d] MainFormat: %w", ch, err)
	}
	out.Main = parseAudioStreamFromFormat(mainFmt)
	if subFmt, err := formatOfChannel(encObj, StreamSub1); err == nil {
		out.SubSupported = true
		out.Sub = parseAudioStreamFromFormat(subFmt)
	}

	// 2. AudioInputVolume ([0..100]).
	if err := mediaCtxErr(ctx); err != nil {
		return out, err
	}
	if vol, err := c.mediaGetScalarIntSlot("AudioInputVolume", ch); err == nil {
		out.InputVolumeSupported = true
		out.InputVolume = vol
	} else if !mediaIsRPCError(err) {
		return out, err
	}

	// 3. AudioOutputVolume ([0..100]).
	if err := mediaCtxErr(ctx); err != nil {
		return out, err
	}
	if vol, err := c.mediaGetScalarIntSlot("AudioOutputVolume", ch); err == nil {
		out.OutputVolumeSupported = true
		out.OutputVolume = vol
	} else if !mediaIsRPCError(err) {
		return out, err
	}

	// 4. AudioInDenoise ([{"enable": bool}]).
	if err := mediaCtxErr(ctx); err != nil {
		return out, err
	}
	if m, err := c.mediaGetChannelMap("AudioInDenoise", ch); err == nil {
		out.DenoiseSupported = true
		out.DenoiseEnable = mediaBoolKey(m, "enable", "Enable")
	} else if !mediaIsRPCError(err) {
		return out, err
	}

	// 5. AudioInput ([{"AudioSource": "Mic" | "LineIn"}]).
	if err := mediaCtxErr(ctx); err != nil {
		return out, err
	}
	if m, err := c.mediaGetChannelMap("AudioInput", ch); err == nil {
		out.AudioSourceSupported = true
		out.AudioSource = mediaString(m["AudioSource"])
	} else if !mediaIsRPCError(err) {
		return out, err
	}

	// 6. AudioDetect[ch] ({Enable, AnomalyDetect, AnomalySensitive, EventHandler}).
	if err := mediaCtxErr(ctx); err != nil {
		return out, err
	}
	if m, err := c.mediaGetChannelMap("AudioDetect", ch); err == nil {
		out.AudioDetect = AudioDetectDVRIP{
			Supported:        true,
			Enable:           mediaBool(m["Enable"]),
			AnomalyDetect:    mediaBool(m["AnomalyDetect"]),
			AnomalySensitive: mediaInt(m["AnomalySensitive"]),
		}
	} else if !mediaIsRPCError(err) {
		return out, err
	}

	// 7. Best-effort devAudioEncode.getTypes.
	if err := mediaCtxErr(ctx); err != nil {
		return out, err
	}
	if resp, err := c.Call("devAudioEncode.getTypes", nil); err == nil && resp.ok() {
		out.SupportedCodecs = parseAudioEncodeTypes(resp)
	} else if err != nil {
		return out, err
	}

	return out, nil
}

func parseAudioEncodeTypes(resp rpcResp) []string {
	var list []string
	if len(resp.Params) > 0 {
		var pm map[string]any
		if json.Unmarshal(resp.Params, &pm) == nil {
			for _, k := range []string{"types", "Types", "codecs", "Codecs"} {
				if arr, ok := pm[k].([]any); ok {
					for _, item := range arr {
						if s, ok := item.(string); ok && s != "" {
							list = append(list, s)
						}
					}
					if len(list) > 0 {
						return list
					}
				}
			}
		}
	}
	if len(resp.Result) > 0 {
		var arr []string
		if json.Unmarshal(resp.Result, &arr) == nil && len(arr) > 0 {
			return arr
		}
	}
	return nil
}

// SetAudioFullDVRIP performs lossless RMW updates on requested audio tables for
// a 0-based channel and returns the read-back AudioFullDVRIP state. Encode Video
// fields and untouched audio keys are never clobbered.
func (c *Client) SetAudioFullDVRIP(ctx context.Context, ch int, upd AudioFullDVRIPUpdate) (AudioFullDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return AudioFullDVRIP{}, err
	}
	if ch < 0 {
		return AudioFullDVRIP{}, fmt.Errorf("dahua: invalid audio channel %d", ch)
	}

	// Up-front validation before mutating any device table.
	var mainCodec, subCodec, normSource string
	var err error
	if upd.Main != nil {
		if upd.Main.Compression != nil {
			if mainCodec, err = normalizeDahuaAudioCodec(*upd.Main.Compression); err != nil {
				return AudioFullDVRIP{}, err
			}
		}
		if upd.Main.Frequency != nil && *upd.Main.Frequency <= 0 {
			return AudioFullDVRIP{}, fmt.Errorf("dahua: invalid main audio frequency %d", *upd.Main.Frequency)
		}
		if upd.Main.Bitrate != nil && *upd.Main.Bitrate <= 0 {
			return AudioFullDVRIP{}, fmt.Errorf("dahua: invalid main audio bitrate %d", *upd.Main.Bitrate)
		}
	}
	if upd.Sub != nil {
		if upd.Sub.Compression != nil {
			if subCodec, err = normalizeDahuaAudioCodec(*upd.Sub.Compression); err != nil {
				return AudioFullDVRIP{}, err
			}
		}
		if upd.Sub.Frequency != nil && *upd.Sub.Frequency <= 0 {
			return AudioFullDVRIP{}, fmt.Errorf("dahua: invalid sub audio frequency %d", *upd.Sub.Frequency)
		}
		if upd.Sub.Bitrate != nil && *upd.Sub.Bitrate <= 0 {
			return AudioFullDVRIP{}, fmt.Errorf("dahua: invalid sub audio bitrate %d", *upd.Sub.Bitrate)
		}
	}
	if upd.InputVolume != nil && (*upd.InputVolume < 0 || *upd.InputVolume > 100) {
		return AudioFullDVRIP{}, fmt.Errorf("dahua: AudioInputVolume %d out of range [0..100]", *upd.InputVolume)
	}
	if upd.OutputVolume != nil && (*upd.OutputVolume < 0 || *upd.OutputVolume > 100) {
		return AudioFullDVRIP{}, fmt.Errorf("dahua: AudioOutputVolume %d out of range [0..100]", *upd.OutputVolume)
	}
	if upd.AudioSource != nil {
		if normSource, err = normalizeDahuaAudioSource(*upd.AudioSource); err != nil {
			return AudioFullDVRIP{}, err
		}
	}
	if upd.AudioDetect != nil && upd.AudioDetect.AnomalySensitive != nil {
		s := *upd.AudioDetect.AnomalySensitive
		if s < 0 || s > 100 {
			return AudioFullDVRIP{}, fmt.Errorf("dahua: AudioDetect AnomalySensitive %d out of range [0..100]", s)
		}
	}

	// 1. Encode[ch] Main / Sub audio fields only (never touch Video!).
	if upd.Main != nil || upd.Sub != nil {
		if err := mediaCtxErr(ctx); err != nil {
			return AudioFullDVRIP{}, err
		}
		err := c.mediaMutateChannelMap("Encode", ch, func(chObj map[string]any) error {
			if upd.Main != nil {
				if err := forEachFormat(chObj, StreamMain, func(fmtObj map[string]any) {
					applyAudioStreamUpdate(fmtObj, upd.Main, mainCodec)
				}); err != nil {
					return err
				}
			}
			if upd.Sub != nil {
				if err := forEachFormat(chObj, StreamSub1, func(fmtObj map[string]any) {
					applyAudioStreamUpdate(fmtObj, upd.Sub, subCodec)
				}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return AudioFullDVRIP{}, fmt.Errorf("dahua: SetAudioFullDVRIP Encode[%d]: %w", ch, err)
		}
	}

	// 2. AudioInputVolume.
	if upd.InputVolume != nil {
		if err := mediaCtxErr(ctx); err != nil {
			return AudioFullDVRIP{}, err
		}
		if err := c.mediaSetScalarIntSlot("AudioInputVolume", ch, *upd.InputVolume); err != nil {
			return AudioFullDVRIP{}, fmt.Errorf("dahua: SetAudioFullDVRIP AudioInputVolume[%d]: %w", ch, err)
		}
	}

	// 3. AudioOutputVolume.
	if upd.OutputVolume != nil {
		if err := mediaCtxErr(ctx); err != nil {
			return AudioFullDVRIP{}, err
		}
		if err := c.mediaSetScalarIntSlot("AudioOutputVolume", ch, *upd.OutputVolume); err != nil {
			return AudioFullDVRIP{}, fmt.Errorf("dahua: SetAudioFullDVRIP AudioOutputVolume[%d]: %w", ch, err)
		}
	}

	// 4. AudioInDenoise (preserve lowercase "enable" verified live on Dahua/Imou).
	if upd.DenoiseEnable != nil {
		if err := mediaCtxErr(ctx); err != nil {
			return AudioFullDVRIP{}, err
		}
		err := c.mediaMutateChannelMap("AudioInDenoise", ch, func(m map[string]any) error {
			mediaSetBoolKeyPreserve(m, *upd.DenoiseEnable, "enable", "Enable")
			return nil
		})
		if err != nil {
			return AudioFullDVRIP{}, fmt.Errorf("dahua: SetAudioFullDVRIP AudioInDenoise[%d]: %w", ch, err)
		}
	}

	// 5. AudioInput (AudioSource: "Mic" | "LineIn").
	if upd.AudioSource != nil {
		if err := mediaCtxErr(ctx); err != nil {
			return AudioFullDVRIP{}, err
		}
		err := c.mediaMutateChannelMap("AudioInput", ch, func(m map[string]any) error {
			m["AudioSource"] = normSource
			return nil
		})
		if err != nil {
			return AudioFullDVRIP{}, fmt.Errorf("dahua: SetAudioFullDVRIP AudioInput[%d]: %w", ch, err)
		}
	}

	// 6. AudioDetect[ch].
	if upd.AudioDetect != nil && (upd.AudioDetect.Enable != nil || upd.AudioDetect.AnomalyDetect != nil || upd.AudioDetect.AnomalySensitive != nil) {
		if err := mediaCtxErr(ctx); err != nil {
			return AudioFullDVRIP{}, err
		}
		err := c.mediaMutateChannelMap("AudioDetect", ch, func(m map[string]any) error {
			if upd.AudioDetect.Enable != nil {
				m["Enable"] = *upd.AudioDetect.Enable
			}
			if upd.AudioDetect.AnomalyDetect != nil {
				m["AnomalyDetect"] = *upd.AudioDetect.AnomalyDetect
			}
			if upd.AudioDetect.AnomalySensitive != nil {
				m["AnomalySensitive"] = *upd.AudioDetect.AnomalySensitive
			}
			return nil
		})
		if err != nil {
			return AudioFullDVRIP{}, fmt.Errorf("dahua: SetAudioFullDVRIP AudioDetect[%d]: %w", ch, err)
		}
	}

	return c.GetAudioFullDVRIP(ctx, ch)
}

// --- 2. Active Deterrence (CoaxialControlIO: Siren/Speaker & WhiteLight) ---

// DeterrenceTarget identifies which Active Deterrence output to trigger.
type DeterrenceTarget string

const (
	DeterrenceWhiteLight DeterrenceTarget = "WhiteLight" // CoaxialControlIO Type=1
	DeterrenceSpeaker    DeterrenceTarget = "Speaker"    // CoaxialControlIO Type=2 (Siren)
)

// DeterrenceStatus reports Active Deterrence capabilities and live states from
// CoaxialControlIO.getCaps and CoaxialControlIO.getStatus.
type DeterrenceStatus struct {
	Channel               int    `json:"channel"`
	Supported             bool   `json:"supported"`
	SupportControlSpeaker bool   `json:"supportControlSpeaker"`
	SupportControlLight   bool   `json:"supportControlLight"`
	Speaker               string `json:"speaker,omitempty"`    // "On" | "Off"
	WhiteLight            string `json:"whiteLight,omitempty"` // "On" | "Off"
}

func normalizeDeterrenceTarget(t DeterrenceTarget) (DeterrenceTarget, int, error) {
	switch strings.ToLower(strings.TrimSpace(string(t))) {
	case "whitelight", "light", "spotlight":
		return DeterrenceWhiteLight, 1, nil
	case "speaker", "siren", "alarm":
		return DeterrenceSpeaker, 2, nil
	default:
		return "", 0, fmt.Errorf("dahua: unknown deterrence target %q (must be Speaker or WhiteLight)", t)
	}
}

func parseDeterrenceCaps(resp rpcResp) (speaker, light bool) {
	var pm map[string]any
	if json.Unmarshal(resp.Params, &pm) != nil || pm == nil {
		return false, false
	}
	caps := pm
	if nested, ok := pm["caps"].(map[string]any); ok {
		caps = nested
	} else if nested, ok := pm["Caps"].(map[string]any); ok {
		caps = nested
	}
	speaker = mediaBoolKey(caps, "SupportControlSpeaker", "supportControlSpeaker")
	light = mediaBoolKey(caps, "SupportControlLight", "SupportControlWhiteLight", "supportControlLight", "supportControlWhiteLight")
	return speaker, light
}

func parseDeterrenceState(resp rpcResp) (speaker, whiteLight string) {
	var pm map[string]any
	if json.Unmarshal(resp.Params, &pm) != nil || pm == nil {
		return "", ""
	}
	st := pm
	if nested, ok := pm["status"].(map[string]any); ok {
		st = nested
	} else if nested, ok := pm["Status"].(map[string]any); ok {
		st = nested
	}
	speaker = mediaString(st["Speaker"])
	if speaker == "" {
		speaker = mediaString(st["speaker"])
	}
	whiteLight = mediaString(st["WhiteLight"])
	if whiteLight == "" {
		whiteLight = mediaString(st["whiteLight"])
	}
	return speaker, whiteLight
}

// GetDeterrenceStatus queries CoaxialControlIO.getCaps and
// CoaxialControlIO.getStatus for a 0-based channel. If CoaxialControlIO is not
// exposed by the device, it degrades gracefully with Supported=false.
func (c *Client) GetDeterrenceStatus(ctx context.Context, ch int) (DeterrenceStatus, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return DeterrenceStatus{}, err
	}
	if ch < 0 {
		return DeterrenceStatus{}, fmt.Errorf("dahua: invalid deterrence channel %d", ch)
	}
	out := DeterrenceStatus{Channel: ch}

	capsResp, err := c.Call("CoaxialControlIO.getCaps", map[string]any{"channel": ch})
	if err != nil {
		return out, err
	}
	if !capsResp.ok() {
		return out, nil
	}
	out.SupportControlSpeaker, out.SupportControlLight = parseDeterrenceCaps(capsResp)
	out.Supported = out.SupportControlSpeaker || out.SupportControlLight

	if err := mediaCtxErr(ctx); err != nil {
		return out, err
	}
	statusResp, err := c.Call("CoaxialControlIO.getStatus", map[string]any{"channel": ch})
	if err != nil {
		return out, err
	}
	if statusResp.ok() {
		out.Speaker, out.WhiteLight = parseDeterrenceState(statusResp)
	}
	return out, nil
}

// TriggerDeterrence activates or stops Active Deterrence (Speaker/Siren or
// WhiteLight) via CoaxialControlIO.control. Before sending the control RPC it
// verifies CoaxialControlIO.getCaps and degrades cleanly with
// ErrDeterrenceUnsupported when SupportControlSpeaker==0 / SupportControlLight==0.
func (c *Client) TriggerDeterrence(ctx context.Context, ch int, target DeterrenceTarget, enable bool) (DeterrenceStatus, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return DeterrenceStatus{}, err
	}
	if ch < 0 {
		return DeterrenceStatus{}, fmt.Errorf("dahua: invalid deterrence channel %d", ch)
	}
	normTarget, typeCode, err := normalizeDeterrenceTarget(target)
	if err != nil {
		return DeterrenceStatus{}, err
	}

	status, err := c.GetDeterrenceStatus(ctx, ch)
	if err != nil {
		return status, err
	}
	switch normTarget {
	case DeterrenceSpeaker:
		if !status.SupportControlSpeaker {
			return status, fmt.Errorf("%w: speaker/siren unsupported on channel %d (SupportControlSpeaker=0)", ErrDeterrenceUnsupported, ch)
		}
	case DeterrenceWhiteLight:
		if !status.SupportControlLight {
			return status, fmt.Errorf("%w: white light unsupported on channel %d (SupportControlLight=0)", ErrDeterrenceUnsupported, ch)
		}
	}

	ioCode := 2 // Off / Stop
	if enable {
		ioCode = 1 // On / Trigger
	}
	if err := mediaCtxErr(ctx); err != nil {
		return status, err
	}
	resp, err := c.Call("CoaxialControlIO.control", map[string]any{
		"channel": ch,
		"info": []map[string]any{
			{"Type": typeCode, "IO": ioCode},
		},
	})
	if err != nil {
		return status, err
	}
	if !resp.ok() {
		if err := mediaCtxErr(ctx); err != nil {
			return status, err
		}
		// Fallback for firmwares accepting flat Type/IO parameters.
		resp, err = c.Call("CoaxialControlIO.control", map[string]any{
			"channel": ch,
			"Type":    typeCode,
			"IO":      ioCode,
		})
		if err != nil {
			return status, err
		}
		if !resp.ok() {
			return status, fmt.Errorf("dahua: CoaxialControlIO.control failed: %s", respErr(resp))
		}
	}

	return c.GetDeterrenceStatus(ctx, ch)
}

// --- 3. Full OSD, Time Format & Watermark (VideoWidget + ChannelTitle + Locales + VideoWaterMark) ---

// OSDTitleElement describes ChannelTitle inside VideoWidget[ch].
type OSDTitleElement struct {
	EncodeBlend  bool   `json:"encodeBlend"`
	PreviewBlend bool   `json:"previewBlend"`
	Rect         [4]int `json:"rect"` // [x1, y1, x2, y2] on 0..8192 canvas
}

// OSDTimeTitle describes TimeTitle inside VideoWidget[ch].
type OSDTimeTitle struct {
	EncodeBlend  bool   `json:"encodeBlend"`
	PreviewBlend bool   `json:"previewBlend"`
	Rect         [4]int `json:"rect"` // [x1, y1, x2, y2] on 0..8192 canvas
	ShowWeek     bool   `json:"showWeek"`
}

// OSDCustomTitleSlot describes one entry in VideoWidget[ch].CustomTitle[].
type OSDCustomTitleSlot struct {
	Index        int    `json:"index"`
	Text         string `json:"text"`
	EncodeBlend  bool   `json:"encodeBlend"`
	PreviewBlend bool   `json:"previewBlend"`
	Rect         [4]int `json:"rect"`
	TextAlign    int    `json:"textAlign,omitempty"`
}

// OSDWaterMark describes VideoWaterMark[ch].
type OSDWaterMark struct {
	Supported bool   `json:"supported"`
	Enable    bool   `json:"enable"`
	String    string `json:"string"`
}

// OSDFullDVRIP holds the full OSD, channel name, Locales.TimeFormat, and
// VideoWaterMark settings for one channel.
type OSDFullDVRIP struct {
	Channel        int                  `json:"channel"`
	ChannelName    string               `json:"channelName"`
	ChannelTitle   OSDTitleElement      `json:"channelTitle"`
	TimeTitle      OSDTimeTitle         `json:"timeTitle"`
	CustomTitles   []OSDCustomTitleSlot `json:"customTitles"`
	FontSize       int                  `json:"fontSize"`
	FontSizeExtra1 int                  `json:"fontSizeExtra1,omitempty"`
	FontSizeScale  float64              `json:"fontSizeScale,omitempty"`
	TimeFormat     string               `json:"timeFormat"` // Locales.TimeFormat
	WaterMark      OSDWaterMark         `json:"waterMark"`
}

// OSDCustomTitleUpdate carries partial updates for one CustomTitle slot.
type OSDCustomTitleUpdate struct {
	Index        int     `json:"index"`
	Text         *string `json:"text,omitempty"`
	EncodeBlend  *bool   `json:"encodeBlend,omitempty"`
	PreviewBlend *bool   `json:"previewBlend,omitempty"`
	Rect         *[4]int `json:"rect,omitempty"`
}

// OSDFullDVRIPUpdate carries partial updates for SetOSDFullDVRIP.
// Only non-nil fields are updated; untouched VideoWidget (including Covers[],
// FrontColor, BackColor), Locales (including DST*), ChannelTitle, and
// VideoWaterMark keys are preserved losslessly.
type OSDFullDVRIPUpdate struct {
	ChannelName      *string                `json:"channelName,omitempty"`
	ChannelTitleShow *bool                  `json:"channelTitleShow,omitempty"`
	ChannelTitleRect *[4]int                `json:"channelTitleRect,omitempty"`
	TimeTitleShow    *bool                  `json:"timeTitleShow,omitempty"`
	TimeTitleRect    *[4]int                `json:"timeTitleRect,omitempty"`
	ShowWeek         *bool                  `json:"showWeek,omitempty"`
	CustomTitles     []OSDCustomTitleUpdate `json:"customTitles,omitempty"`
	FontSize         *int                   `json:"fontSize,omitempty"`
	TimeFormat       *string                `json:"timeFormat,omitempty"`
	WaterMarkEnable  *bool                  `json:"waterMarkEnable,omitempty"`
	WaterMarkString  *string                `json:"waterMarkString,omitempty"`
}

// GetOSDFullDVRIP reads VideoWidget[ch], ChannelTitle[ch].Name,
// Locales.TimeFormat, and VideoWaterMark[ch] for a 0-based channel.
func (c *Client) GetOSDFullDVRIP(ctx context.Context, ch int) (OSDFullDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return OSDFullDVRIP{}, err
	}
	if ch < 0 {
		return OSDFullDVRIP{}, fmt.Errorf("dahua: invalid OSD channel %d", ch)
	}
	out := OSDFullDVRIP{
		Channel:      ch,
		CustomTitles: []OSDCustomTitleSlot{},
	}

	// 1. VideoWidget[ch].
	vw, err := c.mediaGetChannelMap("VideoWidget", ch)
	if err != nil {
		return out, fmt.Errorf("dahua: GetOSDFullDVRIP VideoWidget[%d]: %w", ch, err)
	}
	if ct, ok := vw["ChannelTitle"].(map[string]any); ok {
		rect, _ := mediaParseRect(ct["Rect"])
		out.ChannelTitle = OSDTitleElement{
			EncodeBlend:  mediaBool(ct["EncodeBlend"]),
			PreviewBlend: mediaBool(ct["PreviewBlend"]),
			Rect:         rect,
		}
	}
	if tt, ok := vw["TimeTitle"].(map[string]any); ok {
		rect, _ := mediaParseRect(tt["Rect"])
		out.TimeTitle = OSDTimeTitle{
			EncodeBlend:  mediaBool(tt["EncodeBlend"]),
			PreviewBlend: mediaBool(tt["PreviewBlend"]),
			Rect:         rect,
			ShowWeek:     mediaBool(tt["ShowWeek"]),
		}
	}
	if customArr, ok := vw["CustomTitle"].([]any); ok {
		out.CustomTitles = make([]OSDCustomTitleSlot, 0, len(customArr))
		for i, item := range customArr {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			rect, _ := mediaParseRect(m["Rect"])
			out.CustomTitles = append(out.CustomTitles, OSDCustomTitleSlot{
				Index:        i,
				Text:         mediaString(m["Text"]),
				EncodeBlend:  mediaBool(m["EncodeBlend"]),
				PreviewBlend: mediaBool(m["PreviewBlend"]),
				Rect:         rect,
				TextAlign:    mediaInt(m["TextAlign"]),
			})
		}
	}
	out.FontSize = mediaInt(vw["FontSize"])
	out.FontSizeExtra1 = mediaInt(vw["FontSizeExtra1"])
	out.FontSizeScale = mediaFloat(vw["FontSizeScale"])

	// 2. ChannelTitle[ch].Name (best-effort on GET).
	if err := mediaCtxErr(ctx); err != nil {
		return out, err
	}
	if ctObj, err := c.mediaGetChannelMap("ChannelTitle", ch); err == nil {
		out.ChannelName = mediaString(ctObj["Name"])
	} else if !mediaIsRPCError(err) {
		return out, err
	}

	// 3. Locales.TimeFormat (best-effort on GET).
	if err := mediaCtxErr(ctx); err != nil {
		return out, err
	}
	if rawLocales, err := c.mediaGetConfigRaw("Locales"); err == nil {
		if lm, ok := rawLocales.(map[string]any); ok {
			out.TimeFormat = mediaString(lm["TimeFormat"])
		}
	} else if !mediaIsRPCError(err) {
		return out, err
	}

	// 4. VideoWaterMark[ch] (best-effort on GET; supports array or flat object).
	if err := mediaCtxErr(ctx); err != nil {
		return out, err
	}
	if wm, err := c.mediaGetChannelMap("VideoWaterMark", ch); err == nil {
		out.WaterMark = OSDWaterMark{
			Supported: true,
			Enable:    mediaBool(wm["Enable"]),
			String:    mediaString(wm["String"]),
		}
	} else if !mediaIsRPCError(err) {
		return out, err
	}

	return out, nil
}

// SetOSDFullDVRIP performs lossless RMW updates on VideoWidget[ch],
// ChannelTitle[ch], Locales, and VideoWaterMark[ch] for the requested fields,
// then reads back the updated OSDFullDVRIP state.
func (c *Client) SetOSDFullDVRIP(ctx context.Context, ch int, upd OSDFullDVRIPUpdate) (OSDFullDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return OSDFullDVRIP{}, err
	}
	if ch < 0 {
		return OSDFullDVRIP{}, fmt.Errorf("dahua: invalid OSD channel %d", ch)
	}

	// Up-front validation.
	if upd.ChannelTitleRect != nil {
		if err := mediaValidateRect(*upd.ChannelTitleRect, "ChannelTitle"); err != nil {
			return OSDFullDVRIP{}, err
		}
	}
	if upd.TimeTitleRect != nil {
		if err := mediaValidateRect(*upd.TimeTitleRect, "TimeTitle"); err != nil {
			return OSDFullDVRIP{}, err
		}
	}
	for _, ct := range upd.CustomTitles {
		if ct.Index < 0 {
			return OSDFullDVRIP{}, fmt.Errorf("dahua: invalid CustomTitle index %d", ct.Index)
		}
		if ct.Rect != nil {
			if err := mediaValidateRect(*ct.Rect, fmt.Sprintf("CustomTitle[%d]", ct.Index)); err != nil {
				return OSDFullDVRIP{}, err
			}
		}
	}
	if upd.FontSize != nil && *upd.FontSize < 0 {
		return OSDFullDVRIP{}, fmt.Errorf("dahua: invalid FontSize %d", *upd.FontSize)
	}

	// 1. VideoWidget[ch] lossless RMW (never clobbers Covers[], FrontColor, BackColor, etc.).
	needWidget := upd.ChannelTitleShow != nil || upd.ChannelTitleRect != nil ||
		upd.TimeTitleShow != nil || upd.TimeTitleRect != nil || upd.ShowWeek != nil ||
		len(upd.CustomTitles) > 0 || upd.FontSize != nil
	if needWidget {
		if err := mediaCtxErr(ctx); err != nil {
			return OSDFullDVRIP{}, err
		}
		err := c.mediaMutateChannelMap("VideoWidget", ch, func(vw map[string]any) error {
			if upd.ChannelTitleShow != nil || upd.ChannelTitleRect != nil {
				ct := subMap(vw, "ChannelTitle")
				if upd.ChannelTitleShow != nil {
					ct["EncodeBlend"] = *upd.ChannelTitleShow
					if _, hasPreview := ct["PreviewBlend"]; hasPreview {
						ct["PreviewBlend"] = *upd.ChannelTitleShow
					}
				}
				if upd.ChannelTitleRect != nil {
					r := *upd.ChannelTitleRect
					ct["Rect"] = []int{r[0], r[1], r[2], r[3]}
				}
			}
			if upd.TimeTitleShow != nil || upd.TimeTitleRect != nil || upd.ShowWeek != nil {
				tt := subMap(vw, "TimeTitle")
				if upd.TimeTitleShow != nil {
					tt["EncodeBlend"] = *upd.TimeTitleShow
					if _, hasPreview := tt["PreviewBlend"]; hasPreview {
						tt["PreviewBlend"] = *upd.TimeTitleShow
					}
				}
				if upd.TimeTitleRect != nil {
					r := *upd.TimeTitleRect
					tt["Rect"] = []int{r[0], r[1], r[2], r[3]}
				}
				if upd.ShowWeek != nil {
					tt["ShowWeek"] = *upd.ShowWeek
				}
			}
			if len(upd.CustomTitles) > 0 {
				slots, ok := vw["CustomTitle"].([]any)
				if !ok {
					return fmt.Errorf("dahua: VideoWidget[%d]: missing CustomTitle array", ch)
				}
				for _, cu := range upd.CustomTitles {
					if cu.Index < 0 || cu.Index >= len(slots) {
						return fmt.Errorf("dahua: CustomTitle index %d out of range (have %d)", cu.Index, len(slots))
					}
					slotMap, ok := slots[cu.Index].(map[string]any)
					if !ok {
						slotMap = map[string]any{}
						slots[cu.Index] = slotMap
					}
					if cu.Text != nil {
						slotMap["Text"] = *cu.Text
					}
					if cu.EncodeBlend != nil {
						slotMap["EncodeBlend"] = *cu.EncodeBlend
					}
					if cu.PreviewBlend != nil {
						slotMap["PreviewBlend"] = *cu.PreviewBlend
					}
					if cu.Rect != nil {
						r := *cu.Rect
						slotMap["Rect"] = []int{r[0], r[1], r[2], r[3]}
					}
				}
			}
			if upd.FontSize != nil {
				vw["FontSize"] = *upd.FontSize
			}
			return nil
		})
		if err != nil {
			return OSDFullDVRIP{}, fmt.Errorf("dahua: SetOSDFullDVRIP VideoWidget[%d]: %w", ch, err)
		}
	}

	// 2. ChannelTitle[ch].Name.
	if upd.ChannelName != nil {
		if err := mediaCtxErr(ctx); err != nil {
			return OSDFullDVRIP{}, err
		}
		err := c.mediaMutateChannelMap("ChannelTitle", ch, func(m map[string]any) error {
			m["Name"] = *upd.ChannelName
			return nil
		})
		if err != nil {
			return OSDFullDVRIP{}, fmt.Errorf("dahua: SetOSDFullDVRIP ChannelTitle[%d]: %w", ch, err)
		}
	}

	// 3. Locales.TimeFormat (lossless RMW preserving DSTStart/DSTEnd/DSTEnable).
	if upd.TimeFormat != nil {
		if err := mediaCtxErr(ctx); err != nil {
			return OSDFullDVRIP{}, err
		}
		rawLocales, err := c.mediaGetConfigRaw("Locales")
		if err != nil {
			return OSDFullDVRIP{}, fmt.Errorf("dahua: SetOSDFullDVRIP Locales: %w", err)
		}
		lm, ok := rawLocales.(map[string]any)
		if !ok {
			return OSDFullDVRIP{}, fmt.Errorf("dahua: Locales: unexpected table shape %T", rawLocales)
		}
		lm["TimeFormat"] = *upd.TimeFormat
		if err := c.mediaSetConfigRaw("Locales", lm); err != nil {
			return OSDFullDVRIP{}, fmt.Errorf("dahua: SetOSDFullDVRIP Locales: %w", err)
		}
	}

	// 4. VideoWaterMark[ch].
	if upd.WaterMarkEnable != nil || upd.WaterMarkString != nil {
		if err := mediaCtxErr(ctx); err != nil {
			return OSDFullDVRIP{}, err
		}
		err := c.mediaMutateChannelMap("VideoWaterMark", ch, func(m map[string]any) error {
			if upd.WaterMarkEnable != nil {
				m["Enable"] = *upd.WaterMarkEnable
			}
			if upd.WaterMarkString != nil {
				m["String"] = *upd.WaterMarkString
			}
			return nil
		})
		if err != nil {
			return OSDFullDVRIP{}, fmt.Errorf("dahua: SetOSDFullDVRIP VideoWaterMark[%d]: %w", ch, err)
		}
	}

	return c.GetOSDFullDVRIP(ctx, ch)
}

// --- 4. Privacy Mask (VideoWidget[ch].Covers[] on 0..8192 canvas) ---

// PrivacyMaskRect is one rectangular privacy mask zone in Dahua's 8192x8192
// coordinate space, mapping {X, Y, W, H} <-> VideoWidget Covers Rect [X, Y, X+W, Y+H].
type PrivacyMaskRect struct {
	X int `json:"x"` // x1 in [0..8192]
	Y int `json:"y"` // y1 in [0..8192]
	W int `json:"w"` // x2 - x1 > 0
	H int `json:"h"` // y2 - y1 > 0
}

// PrivacyMaskDVRIP is the read-back state of VideoWidget[ch].Covers[].
type PrivacyMaskDVRIP struct {
	Channel  int               `json:"channel"`
	Enabled  bool              `json:"enabled"`
	MaxZones int               `json:"maxZones"`
	CanvasW  int               `json:"canvasW"` // 8192
	CanvasH  int               `json:"canvasH"` // 8192
	Zones    []PrivacyMaskRect `json:"zones"`
}

// GetPrivacyMaskDVRIP reads VideoWidget[ch].Covers[] for a 0-based channel and
// maps active rectangles [x1, y1, x2, y2] into {x, y, w, h} on the 8192x8192 canvas.
func (c *Client) GetPrivacyMaskDVRIP(ctx context.Context, ch int) (PrivacyMaskDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return PrivacyMaskDVRIP{}, err
	}
	if ch < 0 {
		return PrivacyMaskDVRIP{}, fmt.Errorf("dahua: invalid privacy mask channel %d", ch)
	}
	vw, err := c.mediaGetChannelMap("VideoWidget", ch)
	if err != nil {
		return PrivacyMaskDVRIP{}, fmt.Errorf("dahua: GetPrivacyMaskDVRIP VideoWidget[%d]: %w", ch, err)
	}
	covers, _ := vw["Covers"].([]any)
	maxZones := len(covers)
	if maxZones == 0 {
		maxZones = DefaultPrivacyMaskMaxZones
	}

	out := PrivacyMaskDVRIP{
		Channel:  ch,
		MaxZones: maxZones,
		CanvasW:  OSDCanvasMax,
		CanvasH:  OSDCanvasMax,
		Zones:    []PrivacyMaskRect{},
	}
	for _, item := range covers {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		eb := mediaBool(m["EncodeBlend"])
		pb := mediaBool(m["PreviewBlend"])
		if !eb && !pb {
			continue
		}
		r, ok := mediaParseRect(m["Rect"])
		if !ok {
			continue
		}
		w := r[2] - r[0]
		h := r[3] - r[1]
		if w <= 0 || h <= 0 {
			continue
		}
		out.Enabled = true
		out.Zones = append(out.Zones, PrivacyMaskRect{
			X: r[0],
			Y: r[1],
			W: w,
			H: h,
		})
	}
	return out, nil
}

// isDahuaCoverColorInvisible reports whether a Dahua [R,G,B,A] color field is
// missing, malformed, or fully transparent (alpha >= 255; on Dahua alpha 0 is
// 100% opaque and 255 is 100% transparent).
func isDahuaCoverColorInvisible(v any) bool {
	if v == nil {
		return true
	}
	var vals []int
	switch arr := v.(type) {
	case []any:
		if len(arr) != 4 {
			return true
		}
		vals = make([]int, 4)
		for i, el := range arr {
			n, ok := mediaIntOK(el)
			if !ok {
				return true
			}
			vals[i] = n
		}
	case []int:
		if len(arr) != 4 {
			return true
		}
		vals = arr
	default:
		return true
	}
	return vals[3] >= 255
}

// ensureDahuaCoverOpaque ensures both BackColor and FrontColor are present and
// non-transparent (defaulting to opaque black [0, 0, 0, 0], verified live on
// Dahua IPC & NVR VideoWidget.Covers where alpha=0 is 100% opaque).
func ensureDahuaCoverOpaque(m map[string]any) {
	if isDahuaCoverColorInvisible(m["BackColor"]) {
		m["BackColor"] = []int{0, 0, 0, 0}
	}
	if isDahuaCoverColorInvisible(m["FrontColor"]) {
		m["FrontColor"] = []int{0, 0, 0, 0}
	}
}

func (c *Client) mediaMutateChannelMapFullTable(name string, ch int, mutate func(map[string]any) error) error {
	full, err := c.mediaGetConfigRaw(name)
	if err != nil {
		return err
	}
	switch t := full.(type) {
	case []any:
		if ch >= len(t) {
			return &mediaRPCError{
				method: "setConfig " + name,
				detail: fmt.Sprintf("channel %d out of range (have %d)", ch, len(t)),
			}
		}
		m, ok := t[ch].(map[string]any)
		if !ok {
			return fmt.Errorf("dahua: %s[%d]: unexpected shape %T", name, ch, t[ch])
		}
		if err := mutate(m); err != nil {
			return err
		}
		t[ch] = m
		return c.mediaSetConfigRaw(name, t)
	case map[string]any:
		if ch != 0 {
			return &mediaRPCError{
				method: "setConfig " + name,
				detail: fmt.Sprintf("channel %d out of range for flat object table", ch),
			}
		}
		if err := mutate(t); err != nil {
			return err
		}
		return c.mediaSetConfigRaw(name, t)
	default:
		return fmt.Errorf("dahua: %s: unexpected table shape %T", name, full)
	}
}

// SetPrivacyMaskDVRIP updates VideoWidget[ch].Covers[] via lossless RMW
// (preserving ChannelTitle, TimeTitle, CustomTitle, FontSize, and each cover's
// opaque BackColor/FrontColor). Coordinates are mapped {x, y, w, h} -> [x, y, x+w, y+h]
// on the 0..8192 canvas with both EncodeBlend and PreviewBlend synced.
//
// Passing zones != nil replaces the active cover slots (up to maxZones, disabling
// and zeroing unused slots' Rect to [0,0,0,0] so stale zones can never return).
// Passing zones == nil toggles EncodeBlend & PreviewBlend on existing slots
// without overwriting stored rectangles.
func (c *Client) SetPrivacyMaskDVRIP(ctx context.Context, ch int, enabled bool, zones []PrivacyMaskRect) (PrivacyMaskDVRIP, error) {
	if err := mediaCtxErr(ctx); err != nil {
		return PrivacyMaskDVRIP{}, err
	}
	if ch < 0 {
		return PrivacyMaskDVRIP{}, fmt.Errorf("dahua: invalid privacy mask channel %d", ch)
	}
	for i, z := range zones {
		if z.X < 0 || z.Y < 0 || z.W <= 0 || z.H <= 0 {
			return PrivacyMaskDVRIP{}, fmt.Errorf("dahua: privacy mask zone %d invalid {x:%d y:%d w:%d h:%d}", i, z.X, z.Y, z.W, z.H)
		}
		if z.X+z.W > OSDCanvasMax || z.Y+z.H > OSDCanvasMax {
			return PrivacyMaskDVRIP{}, fmt.Errorf("dahua: privacy mask zone %d exceeds %dx%d canvas", i, OSDCanvasMax, OSDCanvasMax)
		}
	}

	applyCovers := func(vw map[string]any) error {
		covers, _ := vw["Covers"].([]any)
		maxSlots := len(covers)
		if maxSlots == 0 {
			maxSlots = DefaultPrivacyMaskMaxZones
			covers = make([]any, maxSlots)
			for i := 0; i < maxSlots; i++ {
				covers[i] = map[string]any{
					"EncodeBlend":  false,
					"PreviewBlend": false,
					"Rect":         []int{0, 0, 0, 0},
					"BackColor":    []int{0, 0, 0, 0},
					"FrontColor":   []int{0, 0, 0, 0},
				}
			}
			vw["Covers"] = covers
		}
		if zones != nil && len(zones) > maxSlots {
			return fmt.Errorf("dahua: too many privacy mask zones (%d > max %d)", len(zones), maxSlots)
		}

		if zones != nil {
			for i := 0; i < len(covers); i++ {
				m, ok := covers[i].(map[string]any)
				if !ok {
					m = map[string]any{
						"BackColor":  []int{0, 0, 0, 0},
						"FrontColor": []int{0, 0, 0, 0},
					}
					covers[i] = m
				}
				if i < len(zones) {
					z := zones[i]
					m["Rect"] = []int{z.X, z.Y, z.X + z.W, z.Y + z.H}
					m["EncodeBlend"] = enabled
					m["PreviewBlend"] = enabled
					ensureDahuaCoverOpaque(m)
				} else {
					m["EncodeBlend"] = false
					m["PreviewBlend"] = false
					m["Rect"] = []int{0, 0, 0, 0}
				}
			}
			return nil
		}

		// zones == nil: toggle existing covers without clobbering Rect/BackColor/FrontColor.
		if !enabled {
			for i := range covers {
				if m, ok := covers[i].(map[string]any); ok {
					m["EncodeBlend"] = false
					m["PreviewBlend"] = false
				}
			}
			return nil
		}
		anyAlreadyEnabled := false
		for _, item := range covers {
			if m, ok := item.(map[string]any); ok {
				if mediaBool(m["EncodeBlend"]) || mediaBool(m["PreviewBlend"]) {
					anyAlreadyEnabled = true
					m["EncodeBlend"] = true
					m["PreviewBlend"] = true
					ensureDahuaCoverOpaque(m)
				}
			}
		}
		if !anyAlreadyEnabled {
			for _, item := range covers {
				if m, ok := item.(map[string]any); ok {
					if r, ok := mediaParseRect(m["Rect"]); ok && r[2] > r[0] && r[3] > r[1] {
						m["EncodeBlend"] = true
						m["PreviewBlend"] = true
						ensureDahuaCoverOpaque(m)
					}
				}
			}
		}
		return nil
	}

	err := c.mediaMutateChannelMap("VideoWidget", ch, applyCovers)
	if err != nil {
		return PrivacyMaskDVRIP{}, fmt.Errorf("dahua: SetPrivacyMaskDVRIP VideoWidget[%d]: %w", ch, err)
	}

	rb, err := c.GetPrivacyMaskDVRIP(ctx, ch)
	if err != nil {
		return PrivacyMaskDVRIP{}, err
	}
	// Defensive fallback for Dahua/KBVision firmware where indexed VideoWidget[ch]
	// returns result=true without persisting; retry once via full-table RMW.
	if enabled && len(zones) > 0 && (!rb.Enabled || len(rb.Zones) == 0) {
		if ferr := c.mediaMutateChannelMapFullTable("VideoWidget", ch, applyCovers); ferr == nil {
			if rb2, rerr := c.GetPrivacyMaskDVRIP(ctx, ch); rerr == nil {
				return rb2, nil
			}
		}
	}
	return rb, nil
}
