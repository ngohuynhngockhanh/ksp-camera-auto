package hik8000

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Wire command opcode for NET_DVR_GetDeviceAbility (verified against HCNetSDK v6.1.9.4
// libHCCoreDevCfg.so:Inner_CoreDevCfg_GetDeviceAbility, forceEncrypt=false).
const (
	CmdGetDeviceAbility uint32 = 0x00011000
)

// Standard HCNetSDK GetDeviceAbility type identifiers (HCNetSDK.h lines 4978-4996).
const (
	AbilitySoftHardware     uint32 = 0x001 // DEVICE_SOFTHARDWARE_ABILITY (<BasicCapability>)
	AbilityNetwork          uint32 = 0x002 // DEVICE_NETWORK_ABILITY (<NetworkSetting>)
	AbilityEncodeAll        uint32 = 0x003 // DEVICE_ENCODE_ALL_ABILITY (<AudioVideoCompressInfo> v1.0)
	AbilityEncodeCurrent    uint32 = 0x004 // DEVICE_ENCODE_CURRENT
	AbilityIPCFrontParam    uint32 = 0x005 // IPC_FRONT_PARAMETER (<CAMERAPARA> v1.0)
	AbilityRAIDUnsafe       uint32 = 0x007 // DEVICE_RAID_ABILITY — BLOCKED: returns status=1000 and drops session on EZVIZ CS-H6c-1J5WF!
	AbilityEncodeAllV20     uint32 = 0x008 // DEVICE_ENCODE_ALL_ABILITY_V20 (<AudioVideoCompressInfo> v2.0)
	AbilityIPCFrontParamV20 uint32 = 0x009 // IPC_FRONT_PARAMETER_V20 (<CAMERAPARA> v2.0)
	AbilityNetApp           uint32 = 0x00D // DEVICE_NETAPP_ABILITY (<NetAppAbility>)
	AbilityVideoPic         uint32 = 0x00E // DEVICE_VIDEOPIC_ABILITY
	AbilityJpegCap          uint32 = 0x00F // DEVICE_JPEG_CAP_ABILITY
	AbilityDeviceInfo       uint32 = 0x011 // DEVICE_ABILITY_INFO (<EventAbility>, <PTZAbility>, <RecordAbility>)
)

// Canonical XML request descriptors extracted verbatim from libHCCoreDevCfg.so.
const (
	AbilityInputCompressAll   = "<AudioVideoCompressInfo><AudioChannelNumber>0xff</AudioChannelNumber><VoiceTalkChannelNumber>0xff</VoiceTalkChannelNumber><VideoChannelNumber>0xff</VideoChannelNumber></AudioVideoCompressInfo>"
	AbilityInputCameraParaAll = "<CAMERAPARA><ChannelNumber>0xff</ChannelNumber></CAMERAPARA>"
)

// ErrUnsafeAbilityType is returned when GetDeviceAbility is called with a
// known session-breaking abilityType (specifically t=7 / 0x007 on EZVIZ).
var ErrUnsafeAbilityType = errors.New("hik8000: unsafe device ability type blocked")

// ResolutionCapability describes one supported video stream resolution entry
// parsed from <AudioVideoCompressInfo> (t=8 / t=3).
type ResolutionCapability struct {
	Stream         string `json:"stream"` // "main" or "sub"
	Index          uint8  `json:"index"`  // HCNetSDK byResolution code
	Name           string `json:"name,omitempty"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	FrameRates     []int  `json:"frame_rates,omitempty"`
	MinBitrateKbps int    `json:"min_bitrate_kbps,omitempty"`
	MaxBitrateKbps int    `json:"max_bitrate_kbps,omitempty"`
}

// DeviceCapabilities holds structured per-SKU device capabilities aggregated
// from safe GetDeviceAbility (0x00011000) XML queries (t=1, t=8/3, t=5, t=0x0d, t=0x11).
type DeviceCapabilities struct {
	// Hardware & Software BasicCapability (t=1)
	FlashSizeMB         int      `json:"flash_size_mb,omitempty"`
	RAMSizeMB           int      `json:"ram_size_mb,omitempty"`
	SDSupport           bool     `json:"sd_support"`
	WiFiSupport         bool     `json:"wifi_support"`
	IRSupport           bool     `json:"ir_support"`
	RTSPSupport         bool     `json:"rtsp_support"`
	UPnPSupport         bool     `json:"upnp_support"`
	NTPSupport          bool     `json:"ntp_support"`
	MotionDetectSupport bool     `json:"motion_detect_support"`
	HasPrivacyMask      bool     `json:"has_privacy_mask"`
	HasLogoOverlay      bool     `json:"has_logo_overlay"`
	ShowStringNumber    int      `json:"show_string_number"`
	QuotaRatioSupported bool     `json:"quota_ratio_supported"`
	RebootHints         []string `json:"reboot_hints,omitempty"`

	// Video & Audio Encode (t=8 fallback t=3)
	Resolutions     []ResolutionCapability `json:"resolutions,omitempty"`
	VideoCodecs     []string               `json:"video_codecs,omitempty"`
	AudioCodecs     []string               `json:"audio_codecs,omitempty"`
	VoiceTalkCodecs []string               `json:"voice_talk_codecs,omitempty"`

	// Front-end ISP (t=5 CAMERAPARA)
	HasWDR     bool `json:"has_wdr"`
	HasHLC     bool `json:"has_hlc"`
	HasSmartIR bool `json:"has_smart_ir"`

	// Network Application (t=0x0d NetAppAbility)
	MinMTU           int  `json:"min_mtu,omitempty"`
	MaxMTU           int  `json:"max_mtu,omitempty"`
	UPnPNATSupported bool `json:"upnp_nat_supported"`

	// PTZ & Events (t=0x11 EventAbility + PTZAbility)
	PTZSupported bool     `json:"ptz_supported"`
	MaxPresets   int      `json:"max_presets,omitempty"`
	EventTypes   []string `json:"event_types,omitempty"`

	// RawXML retains raw XML responses keyed by section name ("basic", "compress",
	// "camera", "netapp", "event", "ptz") for diagnostics.
	RawXML map[string]string `json:"-"`
}

// GetDeviceAbility executes NET_DVR_GetDeviceAbility (0x00011000, unencrypted),
// sending BE32(abilityType) || inputXML and returning the raw XML reply with
// trailing NUL bytes stripped.
//
// Safety guard: explicitly rejects abilityType == 7 (0x007) before touching the
// network because live EZVIZ probes proved t=7 returns status=1000 and drops
// active sessions on CS-H6c-1J5WF.
func (c *Client) GetDeviceAbility(ctx context.Context, abilityType uint32, inputXML []byte) ([]byte, error) {
	if abilityType == AbilityRAIDUnsafe {
		return nil, fmt.Errorf("%w: abilityType=0x%x (t=7) is unsafe and drops sessions on EZVIZ devices", ErrUnsafeAbilityType, abilityType)
	}
	req := make([]byte, 4+len(inputXML))
	binary.BigEndian.PutUint32(req[0:4], abilityType)
	copy(req[4:], inputXML)
	rf, err := c.doCommand(ctx, CmdGetDeviceAbility, req, cmdOptions{maxPayload: 4 << 20})
	if err != nil {
		return nil, err
	}
	return bytes.TrimRight(rf.Payload, "\x00"), nil
}

// isFatalAbilityErr returns true for transport/context/session errors that
// should abort capability probing rather than falling back to the next section.
func isFatalAbilityErr(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return errors.Is(err, ErrClientClosed) ||
		errors.Is(err, ErrDialUnreachable) ||
		errors.Is(err, ErrAuthFailed) ||
		errors.Is(err, ErrUserLocked) ||
		errors.Is(err, ErrSessionExpired)
}

// GetEZVIZCapabilities queries the safe GetDeviceAbility XML set (t=1 BasicCapability,
// t=8/t=3 AudioVideoCompressInfo, t=5 CAMERAPARA, t=0x0d NetAppAbility, t=0x11
// EventAbility & PTZAbility) and parses them into a unified DeviceCapabilities.
//
// Individual unsupported sections (status=13 or status=1000) are skipped
// gracefully; an error is returned on transport/auth failure or if no section
// succeeded.
func (c *Client) GetEZVIZCapabilities(ctx context.Context) (*DeviceCapabilities, error) {
	caps := &DeviceCapabilities{
		RawXML: make(map[string]string, 6),
	}
	ch := c.DeviceInfo().DefaultChannel()
	if ch <= 0 {
		ch = 1
	}

	var firstErr error
	succeeded := 0
	recordErr := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}

	// 1. t=1: BasicCapability (hardware/software flags, ShowStringNumber, QuotaRatio, NeedReboot)
	if raw, err := c.GetDeviceAbility(ctx, AbilitySoftHardware, nil); err != nil {
		if isFatalAbilityErr(ctx, err) {
			return nil, err
		}
		recordErr(err)
	} else if len(bytes.TrimSpace(raw)) > 0 {
		succeeded++
		caps.RawXML["basic"] = string(raw)
		ParseBasicCapabilityXML(raw, caps)
	}

	// 2. t=8 (fallback t=3): AudioVideoCompressInfo (resolutions, video/audio/talk codecs)
	compressRaw, err := c.GetDeviceAbility(ctx, AbilityEncodeAllV20, []byte(AbilityInputCompressAll))
	if err != nil {
		if isFatalAbilityErr(ctx, err) {
			return nil, err
		}
		compressRaw, err = c.GetDeviceAbility(ctx, AbilityEncodeAll, []byte(AbilityInputCompressAll))
		if err != nil {
			if isFatalAbilityErr(ctx, err) {
				return nil, err
			}
			// Some older firmware accepts empty input for t=3.
			compressRaw, err = c.GetDeviceAbility(ctx, AbilityEncodeAll, nil)
			if err != nil && isFatalAbilityErr(ctx, err) {
				return nil, err
			}
		}
	}
	if err != nil {
		recordErr(err)
	} else if len(bytes.TrimSpace(compressRaw)) > 0 {
		succeeded++
		caps.RawXML["compress"] = string(compressRaw)
		ParseAudioVideoCompressInfoXML(compressRaw, caps)
	}

	// 3. t=5: CAMERAPARA (WDR, HLC/LightInhibit, SmartIR)
	camRaw, err := c.GetDeviceAbility(ctx, AbilityIPCFrontParam, []byte(AbilityInputCameraParaAll))
	if err != nil {
		if isFatalAbilityErr(ctx, err) {
			return nil, err
		}
		camRaw, err = c.GetDeviceAbility(ctx, AbilityIPCFrontParam, nil)
		if err != nil && isFatalAbilityErr(ctx, err) {
			return nil, err
		}
	}
	if err != nil {
		recordErr(err)
	} else if len(bytes.TrimSpace(camRaw)) > 0 {
		succeeded++
		caps.RawXML["camera"] = string(camRaw)
		ParseCameraParaXML(camRaw, caps)
	}

	// 4. t=0x0d: NetAppAbility (MTU range, UPnP/NAT capability)
	if raw, err := c.GetDeviceAbility(ctx, AbilityNetApp, nil); err != nil {
		if isFatalAbilityErr(ctx, err) {
			return nil, err
		}
		recordErr(err)
	} else if len(bytes.TrimSpace(raw)) > 0 {
		succeeded++
		caps.RawXML["netapp"] = string(raw)
		ParseNetAppAbilityXML(raw, caps)
	}

	// 5. t=0x11 EventAbility
	eventIn := fmt.Sprintf(`<EventAbility version="2.0"><channelNO>%d</channelNO></EventAbility>`, ch)
	if raw, err := c.GetDeviceAbility(ctx, AbilityDeviceInfo, []byte(eventIn)); err != nil {
		if isFatalAbilityErr(ctx, err) {
			return nil, err
		}
		recordErr(err)
	} else if len(bytes.TrimSpace(raw)) > 0 {
		succeeded++
		caps.RawXML["event"] = string(raw)
		ParseEventAbilityXML(raw, caps)
	}

	// 6. t=0x11 PTZAbility
	ptzIn := fmt.Sprintf(`<PTZAbility version="2.0"><channelNO>%d</channelNO></PTZAbility>`, ch)
	if raw, err := c.GetDeviceAbility(ctx, AbilityDeviceInfo, []byte(ptzIn)); err != nil {
		if isFatalAbilityErr(ctx, err) {
			return nil, err
		}
		recordErr(err)
	} else if len(bytes.TrimSpace(raw)) > 0 {
		succeeded++
		caps.RawXML["ptz"] = string(raw)
		ParsePTZAbilityXML(raw, caps)
	}

	if succeeded == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, fmt.Errorf("hik8000: GetEZVIZCapabilities returned no ability XML data")
	}
	return caps, nil
}

// ============================================================================
// Pure-Go Resilient XML Ability Parsers
// ============================================================================

// sanitizeAbilityXML strips BOM, NUL padding, and malformed Hikvision `<xml ...?>`
// prologs (seen in official SDK docs & firmware) so encoding/xml decodes cleanly.
func sanitizeAbilityXML(data []byte) []byte {
	b := bytes.TrimSpace(bytes.TrimRight(data, "\x00"))
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	// Handle occasional `<xml version="1.0" encoding="utf-8"?>` typo without leading `?`.
	if bytes.HasPrefix(b, []byte("<xml ")) {
		if idx := bytes.Index(b, []byte(">")); idx > 0 {
			b = bytes.TrimSpace(b[idx+1:])
		}
	}
	return b
}

func newAbilityXMLDecoder(data []byte) *xml.Decoder {
	dec := xml.NewDecoder(bytes.NewReader(sanitizeAbilityXML(data)))
	dec.Strict = false
	dec.AutoClose = xml.HTMLAutoClose
	dec.Entity = xml.HTMLEntity
	return dec
}

func xmlAttr(se xml.StartElement, name string) (string, bool) {
	for _, a := range se.Attr {
		if strings.EqualFold(a.Name.Local, name) {
			return strings.TrimSpace(a.Value), true
		}
	}
	return "", false
}

func xmlTruth(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "open", "enable", "enabled", "support":
		return true
	default:
		return false
	}
}

func xmlOptHasEnabled(opt string) bool {
	for _, tok := range strings.Split(opt, ",") {
		switch strings.ToLower(strings.TrimSpace(tok)) {
		case "1", "2", "true", "yes", "open", "enable", "enabled", "auto", "automatic", "manual", "support":
			return true
		}
	}
	return false
}

func appendUnique(dst []string, vals ...string) []string {
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		found := false
		for _, cur := range dst {
			if cur == v {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, v)
		}
	}
	return dst
}

func appendUniqueInt(dst []int, vals ...int) []int {
	for _, v := range vals {
		found := false
		for _, cur := range dst {
			if cur == v {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, v)
		}
	}
	return dst
}

func parseCommaInts(s string) []int {
	var out []int
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if v, err := strconv.Atoi(part); err == nil {
			out = append(out, v)
		}
	}
	return out
}

func parseMaxFromRange(s string) int {
	maxVal := 0
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	// Handle range formats: "1-32", "1~32", "1..32", or comma lists "1,2,...,32".
	repl := strings.NewReplacer("..", ",", "~", ",", "-", ",")
	for _, part := range strings.Split(repl.Replace(s), ",") {
		part = strings.TrimSpace(part)
		if v, err := strconv.Atoi(part); err == nil && v > maxVal {
			maxVal = v
		}
	}
	return maxVal
}

func parseResolutionDim(s string) (int, int) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0
	}
	for _, sep := range []string{"*", "x", "X", "×"} {
		if idx := strings.Index(s, sep); idx > 0 {
			left := strings.TrimSpace(s[:idx])
			right := strings.TrimSpace(s[idx+len(sep):])
			// Trim trailing non-digit suffixes like "1080P" or "1616(3K)" and leading labels.
			wStart := len(left)
			for wStart > 0 && left[wStart-1] >= '0' && left[wStart-1] <= '9' {
				wStart--
			}
			hEnd := 0
			for hEnd < len(right) && right[hEnd] >= '0' && right[hEnd] <= '9' {
				hEnd++
			}
			if wStart < len(left) && hEnd > 0 {
				w, errW := strconv.Atoi(left[wStart:])
				h, errH := strconv.Atoi(right[:hEnd])
				if errW == nil && errH == nil && w > 0 && h > 0 {
					return w, h
				}
			}
		}
	}
	return 0, 0
}

func hasAncestor(stack []string, name string) bool {
	for _, s := range stack {
		if strings.EqualFold(s, name) {
			return true
		}
	}
	return false
}

// ParseBasicCapabilityXML parses <BasicCapability> (t=1) XML into caps.
func ParseBasicCapabilityXML(data []byte, caps *DeviceCapabilities) {
	if caps == nil || len(data) == 0 {
		return
	}
	dec := newAbilityXMLDecoder(data)
	var stack []string
	var textBuf strings.Builder
	var curAttrs []xml.Attr
	notSupportDiskQuota := false

	for {
		tok, err := dec.Token()
		if err == io.EOF || err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			curAttrs = t.Attr
			textBuf.Reset()
		case xml.CharData:
			textBuf.Write(t)
		case xml.EndElement:
			if len(stack) == 0 {
				continue
			}
			elem := stack[len(stack)-1]
			parent := ""
			if len(stack) >= 2 {
				parent = stack[len(stack)-2]
			}
			val := strings.TrimSpace(textBuf.String())
			low := strings.ToLower(elem)

			if strings.EqualFold(parent, "NeedReboot") {
				if val != "" && val != "0" && !strings.EqualFold(val, "false") {
					caps.RebootHints = appendUnique(caps.RebootHints, elem)
				}
			} else {
				switch low {
				case "flashsize":
					if v, e := strconv.Atoi(val); e == nil {
						caps.FlashSizeMB = v
					}
				case "ramsize":
					if v, e := strconv.Atoi(val); e == nil {
						caps.RAMSizeMB = v
					}
				case "sdsupport":
					caps.SDSupport = xmlTruth(val)
				case "wifisupport":
					caps.WiFiSupport = xmlTruth(val)
				case "irsupport":
					caps.IRSupport = xmlTruth(val)
				case "rtspsupport":
					caps.RTSPSupport = xmlTruth(val)
				case "upnpsupport":
					caps.UPnPSupport = xmlTruth(val)
				case "ntpsupport":
					caps.NTPSupport = xmlTruth(val)
				case "motiondetectalarmsupport":
					caps.MotionDetectSupport = xmlTruth(val)
				case "sheltersupport", "issupportprivacymask", "privacymasksupport":
					if xmlTruth(val) {
						caps.HasPrivacyMask = true
					}
				case "logooverlay", "logooverlaysupport", "logosupport", "picoverlaysupport", "pictureoverlaysupport", "issupportlogooverlay":
					if xmlTruth(val) {
						caps.HasLogoOverlay = true
					} else {
						for _, a := range curAttrs {
							if strings.EqualFold(a.Name.Local, "opt") && xmlOptHasEnabled(a.Value) {
								caps.HasLogoOverlay = true
							}
						}
					}
				case "showstringnumber":
					if v, e := strconv.Atoi(val); e == nil {
						caps.ShowStringNumber = v
					}
				case "ptzsupport":
					if xmlTruth(val) {
						caps.PTZSupported = true
					}
				case "quotaratio":
					if xmlTruth(val) {
						caps.QuotaRatioSupported = true
					}
				case "notsupportdiskquota":
					if xmlTruth(val) {
						notSupportDiskQuota = true
					}
				}
			}

			stack = stack[:len(stack)-1]
			curAttrs = nil
			textBuf.Reset()
		}
	}
	if notSupportDiskQuota {
		caps.QuotaRatioSupported = false
	}
}

func decodeVideoCodecToken(tok string) string {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return ""
	}
	if code, err := strconv.Atoi(tok); err == nil && code >= 0 && code <= 255 {
		return VideoEncTypeToCodec(uint8(code))
	}
	up := strings.ToUpper(tok)
	switch {
	case strings.Contains(up, "265") || strings.Contains(up, "HEVC"):
		return "H.265"
	case strings.Contains(up, "264"):
		return "H.264"
	case strings.Contains(up, "MJPG") || strings.Contains(up, "MJPEG"):
		return "MJPEG"
	default:
		return ""
	}
}

func decodeAudioCodecToken(tok string) string {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return ""
	}
	if code, err := strconv.Atoi(tok); err == nil && code >= 0 && code <= 255 {
		return AudioEncTypeToCodec(uint8(code))
	}
	up := strings.ToUpper(tok)
	switch {
	case strings.Contains(up, "711U") || strings.Contains(up, "711_U") || strings.Contains(up, "711_MU") || strings.Contains(up, "ULAW"):
		return "G.711U"
	case strings.Contains(up, "711A") || strings.Contains(up, "711_A") || strings.Contains(up, "ALAW"):
		return "G.711A"
	case strings.Contains(up, "AAC"):
		return "AAC"
	case strings.Contains(up, "722"):
		return "G.722"
	case strings.Contains(up, "726"):
		return "G.726"
	case strings.Contains(up, "PCM"):
		return "PCM"
	default:
		return ""
	}
}

// ParseAudioVideoCompressInfoXML parses <AudioVideoCompressInfo> (t=8 / t=3) XML into caps.
func ParseAudioVideoCompressInfoXML(data []byte, caps *DeviceCapabilities) {
	if caps == nil || len(data) == 0 {
		return
	}
	dec := newAbilityXMLDecoder(data)
	var stack []string
	var textBuf strings.Builder
	var curRes *ResolutionCapability

	addVideoCodecs := func(s string) {
		for _, tok := range strings.Split(s, ",") {
			if c := decodeVideoCodecToken(tok); c != "" {
				caps.VideoCodecs = appendUnique(caps.VideoCodecs, c)
			}
		}
	}
	addAudioCodecs := func(dst *[]string, s string) {
		for _, tok := range strings.Split(s, ",") {
			if c := decodeAudioCodecToken(tok); c != "" {
				*dst = appendUnique(*dst, c)
			}
		}
	}

	for {
		tok, err := dec.Token()
		if err == io.EOF || err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			textBuf.Reset()
			if strings.EqualFold(t.Name.Local, "VideoResolutionEntry") {
				stream := "main"
				if hasAncestor(stack, "SubChannelEntry") || hasAncestor(stack, "SubChannelList") {
					stream = "sub"
				}
				curRes = &ResolutionCapability{Stream: stream}
			}
			// Handle opt="..." attributes directly on codec tags when present.
			if opt, ok := xmlAttr(t, "opt"); ok {
				switch strings.ToLower(t.Name.Local) {
				case "videoencodetype":
					addVideoCodecs(opt)
				case "mainaudioencodetype", "subaudioencodetype", "audioencodetype":
					addAudioCodecs(&caps.AudioCodecs, opt)
				case "voicetalkencodetype":
					addAudioCodecs(&caps.VoiceTalkCodecs, opt)
				case "videoframerate":
					if curRes != nil {
						for _, code := range parseCommaInts(opt) {
							if fps := FrameRateFromWire(uint32(code)); fps > 0 {
								curRes.FrameRates = appendUniqueInt(curRes.FrameRates, fps)
							}
						}
					}
				}
			}
			if curRes != nil && strings.EqualFold(t.Name.Local, "VideoBitrate") {
				if vStr, ok := xmlAttr(t, "min"); ok {
					if v, e := strconv.Atoi(vStr); e == nil && v > 0 {
						curRes.MinBitrateKbps = v
					}
				}
				if vStr, ok := xmlAttr(t, "max"); ok {
					if v, e := strconv.Atoi(vStr); e == nil && v > 0 {
						curRes.MaxBitrateKbps = v
					}
				}
			}
		case xml.CharData:
			textBuf.Write(t)
		case xml.EndElement:
			if len(stack) == 0 {
				continue
			}
			elem := stack[len(stack)-1]
			parent := ""
			if len(stack) >= 2 {
				parent = stack[len(stack)-2]
			}
			val := strings.TrimSpace(textBuf.String())
			low := strings.ToLower(elem)
			lowParent := strings.ToLower(parent)

			switch {
			case low == "videoresolutionentry" && curRes != nil:
				if curRes.Width == 0 || curRes.Height == 0 {
					curRes.Width, curRes.Height = parseResolutionDim(curRes.Name)
				}
				if curRes.Width == 0 || curRes.Height == 0 {
					if w, h, ok := ResolutionToWH(curRes.Index, true); ok {
						curRes.Width, curRes.Height = w, h
					}
				}
				if curRes.Width > 0 && curRes.Height > 0 {
					caps.Resolutions = append(caps.Resolutions, *curRes)
				}
				curRes = nil
			case curRes != nil:
				switch low {
				case "index":
					if v, e := strconv.Atoi(val); e == nil && v >= 0 && v <= 255 {
						curRes.Index = uint8(v)
					}
				case "name":
					curRes.Name = val
				case "resolution":
					curRes.Width, curRes.Height = parseResolutionDim(val)
				case "videoframerate":
					for _, code := range parseCommaInts(val) {
						if fps := FrameRateFromWire(uint32(code)); fps > 0 {
							curRes.FrameRates = appendUniqueInt(curRes.FrameRates, fps)
						}
					}
				case "min":
					if lowParent == "videobitrate" {
						if v, e := strconv.Atoi(val); e == nil {
							curRes.MinBitrateKbps = v
						}
					}
				case "max":
					if lowParent == "videobitrate" {
						if v, e := strconv.Atoi(val); e == nil {
							curRes.MaxBitrateKbps = v
						}
					}
				case "range":
					if lowParent == "videoframerate" {
						for _, code := range parseCommaInts(val) {
							if fps := FrameRateFromWire(uint32(code)); fps > 0 {
								curRes.FrameRates = appendUniqueInt(curRes.FrameRates, fps)
							}
						}
					}
					if lowParent == "videobitrate" && curRes.MinBitrateKbps == 0 && curRes.MaxBitrateKbps == 0 {
						for _, code := range parseCommaInts(val) {
							if kbps := BitrateKbpsFromWire(uint32(code)); kbps > 0 {
								if curRes.MinBitrateKbps == 0 || kbps < curRes.MinBitrateKbps {
									curRes.MinBitrateKbps = kbps
								}
								if kbps > curRes.MaxBitrateKbps {
									curRes.MaxBitrateKbps = kbps
								}
							}
						}
					}
				}
			case low == "range":
				switch lowParent {
				case "videoencodetype":
					addVideoCodecs(val)
				case "mainaudioencodetype", "subaudioencodetype", "audioencodetype":
					addAudioCodecs(&caps.AudioCodecs, val)
				case "voicetalkencodetype":
					addAudioCodecs(&caps.VoiceTalkCodecs, val)
				}
			case low == "videoencodetype":
				addVideoCodecs(val)
			case low == "mainaudioencodetype" || low == "subaudioencodetype" || low == "audioencodetype":
				addAudioCodecs(&caps.AudioCodecs, val)
			case low == "voicetalkencodetype":
				addAudioCodecs(&caps.VoiceTalkCodecs, val)
			}

			stack = stack[:len(stack)-1]
			textBuf.Reset()
		}
	}
}

// ParseCameraParaXML parses <CAMERAPARA> (t=5) XML into caps (WDR, HLC, SmartIR,
// and optional logo/privacy mask flags if advertised there).
func ParseCameraParaXML(data []byte, caps *DeviceCapabilities) {
	if caps == nil || len(data) == 0 {
		return
	}
	dec := newAbilityXMLDecoder(data)
	var stack []string
	var textBuf strings.Builder

	for {
		tok, err := dec.Token()
		if err == io.EOF || err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			textBuf.Reset()
			low := strings.ToLower(t.Name.Local)
			if opt, ok := xmlAttr(t, "opt"); ok {
				switch low {
				case "wdrenabled":
					if xmlOptHasEnabled(opt) {
						caps.HasWDR = true
					}
				case "lightinhibitenable", "hlcenable":
					if xmlOptHasEnabled(opt) {
						caps.HasHLC = true
					}
				case "smartirenable":
					if xmlOptHasEnabled(opt) {
						caps.HasSmartIR = true
					}
				case "modetype":
					if hasAncestor(stack, "SmartIR") && opt != "" {
						caps.HasSmartIR = true
					}
				case "enabled":
					if xmlOptHasEnabled(opt) {
						switch {
						case hasAncestor(stack, "WDR"):
							caps.HasWDR = true
						case hasAncestor(stack, "LightInhibit") || hasAncestor(stack, "HLC"):
							caps.HasHLC = true
						case hasAncestor(stack, "SmartIR"):
							caps.HasSmartIR = true
						}
					}
				case "logooverlay", "logooverlaysupport":
					if xmlOptHasEnabled(opt) {
						caps.HasLogoOverlay = true
					}
				}
			}
		case xml.CharData:
			textBuf.Write(t)
		case xml.EndElement:
			if len(stack) == 0 {
				continue
			}
			elem := stack[len(stack)-1]
			parent := ""
			if len(stack) >= 2 {
				parent = stack[len(stack)-2]
			}
			val := strings.TrimSpace(textBuf.String())
			low := strings.ToLower(elem)
			lowParent := strings.ToLower(parent)

			switch {
			case low == "range" && (lowParent == "wdrenabled" || lowParent == "wdr"):
				if xmlOptHasEnabled(val) {
					caps.HasWDR = true
				}
			case low == "range" && (lowParent == "lightinhibitenable" || lowParent == "lightinhibit" || lowParent == "hlc"):
				if xmlOptHasEnabled(val) {
					caps.HasHLC = true
				}
			case low == "range" && (lowParent == "smartir" || lowParent == "smartirenable"):
				if xmlOptHasEnabled(val) {
					caps.HasSmartIR = true
				}
			case low == "wdrenabled" && xmlOptHasEnabled(val):
				caps.HasWDR = true
			case (low == "lightinhibitenable" || low == "hlc") && xmlOptHasEnabled(val):
				caps.HasHLC = true
			case low == "smartir" && xmlOptHasEnabled(val):
				caps.HasSmartIR = true
			case low == "enabled" && xmlOptHasEnabled(val):
				switch lowParent {
				case "wdr":
					caps.HasWDR = true
				case "lightinhibit", "hlc":
					caps.HasHLC = true
				case "smartir":
					caps.HasSmartIR = true
				}
			case (low == "logooverlay" || low == "logooverlaysupport") && xmlTruth(val):
				caps.HasLogoOverlay = true
			}

			stack = stack[:len(stack)-1]
			textBuf.Reset()
		}
	}
}

// ParseNetAppAbilityXML parses <NetAppAbility> (t=0x0d) XML into caps (MTU bounds, UPnP/NAT).
func ParseNetAppAbilityXML(data []byte, caps *DeviceCapabilities) {
	if caps == nil || len(data) == 0 {
		return
	}
	dec := newAbilityXMLDecoder(data)
	var stack []string
	var textBuf strings.Builder

	for {
		tok, err := dec.Token()
		if err == io.EOF || err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			textBuf.Reset()
			low := strings.ToLower(t.Name.Local)
			if low == "mtu" {
				if vStr, ok := xmlAttr(t, "min"); ok {
					if v, e := strconv.Atoi(vStr); e == nil && v > 0 {
						caps.MinMTU = v
					}
				}
				if vStr, ok := xmlAttr(t, "max"); ok {
					if v, e := strconv.Atoi(vStr); e == nil && v > 0 {
						caps.MaxMTU = v
					}
				}
			}
			if low == "upnp" {
				caps.UPnPSupport = true
			}
		case xml.CharData:
			textBuf.Write(t)
		case xml.EndElement:
			if len(stack) == 0 {
				continue
			}
			elem := stack[len(stack)-1]
			parent := ""
			if len(stack) >= 2 {
				parent = stack[len(stack)-2]
			}
			val := strings.TrimSpace(textBuf.String())
			if strings.EqualFold(elem, "enabled") && strings.EqualFold(parent, "NAT") && xmlTruth(val) {
				caps.UPnPNATSupported = true
			}
			stack = stack[:len(stack)-1]
			textBuf.Reset()
		}
	}
}

// ParseEventAbilityXML parses <EventAbility> (t=0x11) XML into caps.EventTypes
// (and optional PTZ preset linkage hints if present).
func ParseEventAbilityXML(data []byte, caps *DeviceCapabilities) {
	if caps == nil || len(data) == 0 {
		return
	}
	dec := newAbilityXMLDecoder(data)
	var stack []string
	var textBuf strings.Builder

	for {
		tok, err := dec.Token()
		if err == io.EOF || err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			textBuf.Reset()
			low := strings.ToLower(t.Name.Local)
			if opt, ok := xmlAttr(t, "opt"); ok {
				if low == "exceptiontype" || low == "eventtype" {
					for _, item := range strings.Split(opt, ",") {
						caps.EventTypes = appendUnique(caps.EventTypes, item)
					}
				}
			}
			if low == "presetno" {
				if maxStr, ok := xmlAttr(t, "max"); ok {
					if v, e := strconv.Atoi(maxStr); e == nil && v > caps.MaxPresets {
						caps.MaxPresets = v
					}
				}
			}
		case xml.CharData:
			textBuf.Write(t)
		case xml.EndElement:
			if len(stack) == 0 {
				continue
			}
			elem := stack[len(stack)-1]
			parent := ""
			if len(stack) >= 2 {
				parent = stack[len(stack)-2]
			}
			val := strings.TrimSpace(textBuf.String())
			low := strings.ToLower(elem)

			if (low == "exceptiontype" || low == "eventtype") && val != "" {
				for _, item := range strings.Split(val, ",") {
					caps.EventTypes = appendUnique(caps.EventTypes, item)
				}
			}
			if strings.EqualFold(parent, "DetailedExceptionAlarm") {
				caps.EventTypes = appendUnique(caps.EventTypes, elem)
			}
			if strings.EqualFold(parent, "EventAbility") {
				switch low {
				case "motiondetection", "vmd", "videotampering", "shelteralarm", "facedetection",
					"traversingvirtualplane", "fielddetection", "voicedetection", "scenechangedetection",
					"defocusdetection", "defousdetection", "audiolimitalarm":
					caps.EventTypes = appendUnique(caps.EventTypes, elem)
				}
			}

			stack = stack[:len(stack)-1]
			textBuf.Reset()
		}
	}
}

// ParsePTZAbilityXML parses <PTZAbility> (t=0x11) XML into caps.PTZSupported and caps.MaxPresets.
func ParsePTZAbilityXML(data []byte, caps *DeviceCapabilities) {
	if caps == nil || len(data) == 0 {
		return
	}
	dec := newAbilityXMLDecoder(data)
	var stack []string
	var textBuf strings.Builder
	sawPTZRoot := false
	explicitDisabled := false

	updateMaxPreset := func(v int) {
		if v > caps.MaxPresets {
			caps.MaxPresets = v
		}
	}

	for {
		tok, err := dec.Token()
		if err == io.EOF || err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			textBuf.Reset()
			low := strings.ToLower(t.Name.Local)
			if low == "ptzability" || low == "ptzchanelcap" || low == "ptzchannelcap" {
				sawPTZRoot = true
			}
			if strings.Contains(low, "preset") {
				if maxStr, ok := xmlAttr(t, "max"); ok {
					if v, e := strconv.Atoi(maxStr); e == nil {
						updateMaxPreset(v)
					}
				}
				if opt, ok := xmlAttr(t, "opt"); ok {
					updateMaxPreset(parseMaxFromRange(opt))
				}
			}
		case xml.CharData:
			textBuf.Write(t)
		case xml.EndElement:
			if len(stack) == 0 {
				continue
			}
			elem := stack[len(stack)-1]
			parent := ""
			if len(stack) >= 2 {
				parent = stack[len(stack)-2]
			}
			val := strings.TrimSpace(textBuf.String())
			low := strings.ToLower(elem)
			lowParent := strings.ToLower(parent)

			if low == "enabled" && (lowParent == "ptzability" || lowParent == "ptzchanelcap") {
				if strings.EqualFold(val, "false") || val == "0" {
					explicitDisabled = true
				}
			}
			switch low {
			case "maxpresetnum", "presetnum", "maxpreset", "presetno":
				updateMaxPreset(parseMaxFromRange(val))
			case "max":
				if strings.Contains(lowParent, "preset") {
					if v, e := strconv.Atoi(val); e == nil {
						updateMaxPreset(v)
					}
				}
			case "range":
				if strings.Contains(lowParent, "preset") {
					updateMaxPreset(parseMaxFromRange(val))
				}
			}

			stack = stack[:len(stack)-1]
			textBuf.Reset()
		}
	}
	if sawPTZRoot && !explicitDisabled {
		caps.PTZSupported = true
	}
}
