package seetong

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// reMalformedLightConfigAttr matches TR38Y22's malformed GET 1300 XML where
// firmware emits an extra '>' right before LightModeRange= (or another attr):
//
//	<LightConfig\r\nLightMode="2"\r\nLightCtrl="0"\r\nLightVal="100">\r\nLightModeRange="0,1,2">\r\n</LightConfig>
var reMalformedLightConfigAttr = regexp.MustCompile(`(?is)(<LightConfig\b[^<]*?)>\s*([A-Za-z_][A-Za-z0-9_]*\s*=)`)

// SanitizeLightConfigXML repairs TR38Y22's malformed GET 1300 <LightConfig>
// fragment (which inserts a stray '>' before LightModeRange=...) while leaving
// valid TR38Y51 / standard <LightConfig> XML unchanged.
func SanitizeLightConfigXML(raw []byte) []byte {
	clean := sanitizeXMLBytes(raw)
	if len(clean) == 0 {
		return clean
	}
	s := string(clean)
	for i := 0; i < 8; i++ {
		next := reMalformedLightConfigAttr.ReplaceAllString(s, "$1 $2")
		if next == s {
			break
		}
		s = next
	}
	return []byte(s)
}

// LightControlConfig represents GET 1300 / SET 1301 (<LightConfig>).
//
//   - LightMode: 0 = Infrared (IR), 1 = White Light (Full Color), 2 = Smart Dual-Light
//   - LightCtrl: manual white-light control (0 = Off/Auto, 1 = On)
//   - LightVal:  white-light brightness intensity (0..100)
type LightControlConfig struct {
	LightMode      int    `json:"lightMode"`
	LightCtrl      bool   `json:"lightCtrl"`
	LightVal       int    `json:"lightVal"`
	LightModeRange []int  `json:"lightModeRange,omitempty"`
	RawModeRange   string `json:"rawModeRange,omitempty"`
}

// LightControlUpdate carries partial updates for SET 1301 (<LightConfig>).
type LightControlUpdate struct {
	LightMode *int  `json:"lightMode,omitempty"` // 0..2
	LightCtrl *bool `json:"lightCtrl,omitempty"` // manual white-light toggle
	LightVal  *int  `json:"lightVal,omitempty"`  // 0..100
}

// GetLightConfig queries GET 1300 (<LightConfig>) with TR38Y22 malformed-'>'
// sanitization. Returns ErrUnsupported when rejected by firmware.
func (c *Client) GetLightConfig(ctx context.Context) (*LightControlConfig, error) {
	el, err := c.getLightConfigElem(ctx)
	if err != nil {
		return nil, err
	}
	return parseLightControlElem(el), nil
}

func (c *Client) getLightConfigElem(ctx context.Context) (*xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetLightConfig, 0, "")
	if err != nil {
		if errors.Is(err, ErrDeviceRejected) {
			return nil, fmt.Errorf("%w: GET 1300 LightConfig rejected: %v", ErrUnsupported, err)
		}
		return nil, err
	}
	sanitized := SanitizeLightConfigXML(env.Body.InnerXML)
	nodes, err := parseXMLFragment(sanitized)
	if err != nil {
		return nil, err
	}
	el := findElem(nodes, "LightConfig")
	if el == nil {
		return nil, fmt.Errorf("%w: GET 1300 response missing <LightConfig>", ErrUnsupported)
	}
	return el, nil
}

func parseLightControlElem(el *xmlElem) *LightControlConfig {
	rawRange := strings.TrimSpace(el.AttrOr("LightModeRange", ""))
	var modeRange []int
	if rawRange != "" {
		for _, part := range strings.Split(rawRange, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if n, err := strconv.Atoi(part); err == nil {
				modeRange = append(modeRange, n)
			}
		}
	}
	return &LightControlConfig{
		LightMode:      el.AttrInt("LightMode", 0),
		LightCtrl:      el.AttrBool("LightCtrl"),
		LightVal:       el.AttrInt("LightVal", 0),
		LightModeRange: modeRange,
		RawModeRange:   rawRange,
	}
}

// SetLightConfig performs a lossless read-modify-write (GET 1300 -> SET 1301)
// on <LightConfig>, repairing any malformed '>' from TR38Y22 before re-emitting
// clean XML and preserving all firmware attributes.
func (c *Client) SetLightConfig(ctx context.Context, upd LightControlUpdate) (*LightControlConfig, error) {
	if upd.LightVal != nil && (*upd.LightVal < 0 || *upd.LightVal > 100) {
		return nil, fmt.Errorf("%w: lightVal must be in 0..100, got %d", ErrInvalidParam, *upd.LightVal)
	}
	if upd.LightMode != nil && (*upd.LightMode < 0 || *upd.LightMode > 2) {
		return nil, fmt.Errorf("%w: lightMode must be in 0..2, got %d", ErrInvalidParam, *upd.LightMode)
	}

	el, err := c.getLightConfigElem(ctx)
	if err != nil {
		return nil, err
	}

	if upd.LightMode != nil {
		cfg := parseLightControlElem(el)
		if len(cfg.LightModeRange) > 0 {
			allowed := false
			for _, m := range cfg.LightModeRange {
				if m == *upd.LightMode {
					allowed = true
					break
				}
			}
			if !allowed {
				return nil, fmt.Errorf("%w: lightMode %d not in device LightModeRange %v", ErrInvalidParam, *upd.LightMode, cfg.LightModeRange)
			}
		}
		el.SetAttrInt("LightMode", *upd.LightMode)
	}
	if upd.LightCtrl != nil {
		el.SetAttrBool("LightCtrl", *upd.LightCtrl)
	}
	if upd.LightVal != nil {
		el.SetAttrInt("LightVal", *upd.LightVal)
	}

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetLightConfig, 0, el.Serialize()); err != nil {
		return nil, err
	}
	return parseLightControlElem(el), nil
}

// LightAudioAlarmConfig represents GET 1492 / SET 1493 (<LightAudioAlarm>),
// the master sound-and-light active deterrence switch on TR38Y22 & TR38Y51.
type LightAudioAlarmConfig struct {
	Enable bool `json:"enable"`
}

// GetLightAudioAlarm queries GET 1492 (<LightAudioAlarm>).
func (c *Client) GetLightAudioAlarm(ctx context.Context) (*LightAudioAlarmConfig, error) {
	el, err := c.getLightAudioAlarmElem(ctx)
	if err != nil {
		return nil, err
	}
	return &LightAudioAlarmConfig{
		Enable: el.AttrBool("LightAudioAlarmEnable"),
	}, nil
}

func (c *Client) getLightAudioAlarmElem(ctx context.Context) (*xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetLightAudioAlarm, 0, "")
	if err != nil {
		if errors.Is(err, ErrDeviceRejected) {
			return nil, fmt.Errorf("%w: GET 1492 LightAudioAlarm rejected: %v", ErrUnsupported, err)
		}
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	el := findElem(nodes, "LightAudioAlarm")
	if el == nil {
		return nil, fmt.Errorf("%w: GET 1492 response missing <LightAudioAlarm>", ErrUnsupported)
	}
	return el, nil
}

// SetLightAudioAlarm performs a lossless RMW (GET 1492 -> SET 1493) on
// <LightAudioAlarm LightAudioAlarmEnable="0|1"/>.
func (c *Client) SetLightAudioAlarm(ctx context.Context, enable bool) (*LightAudioAlarmConfig, error) {
	el, err := c.getLightAudioAlarmElem(ctx)
	if err != nil {
		return nil, err
	}
	el.SetAttrBool("LightAudioAlarmEnable", enable)
	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetLightAudioAlarm, 0, el.Serialize()); err != nil {
		return nil, err
	}
	return &LightAudioAlarmConfig{
		Enable: el.AttrBool("LightAudioAlarmEnable"),
	}, nil
}

// IotDriveAwayConfig represents <IotDriveAway> inside GET 800 / SET 820 (<AlarmConfig>).
type IotDriveAwayConfig struct {
	AlarmTime   int  `json:"alarmTime"`   // seconds, e.g. 60
	LightEnable bool `json:"lightEnable"` // IotAlarmLightEnable
	SoundEnable bool `json:"soundEnable"` // IotAlarmSoundEnable
}

// AlarmGlobalConfig represents the top-level IoT deterrence & offline push
// switches inside GET 800 / SET 820 (<AlarmConfig>).
type AlarmGlobalConfig struct {
	OfflineMsgPush bool               `json:"offlineMsgPush"`
	HasOfflinePush bool               `json:"hasOfflinePush,omitempty"`
	IotDefense     bool               `json:"iotDefense"`
	HasIotDefense  bool               `json:"hasIotDefense,omitempty"`
	IotDriveAway   IotDriveAwayConfig `json:"iotDriveAway"`
	HasDriveAway   bool               `json:"hasDriveAway,omitempty"`
}

// AlarmGlobalUpdate carries partial updates for SET 820 (<AlarmConfig>),
// preserving <MotionDetectAlarm>, <EmailConfig>, and unknown sibling nodes
// completely untouched.
type AlarmGlobalUpdate struct {
	OfflineMsgPush *bool `json:"offlineMsgPush,omitempty"`
	IotDefense     *bool `json:"iotDefense,omitempty"`
	DriveAwayTime  *int  `json:"driveAwayTime,omitempty"` // 1..300 seconds
	DriveAwayLight *bool `json:"driveAwayLight,omitempty"`
	DriveAwaySound *bool `json:"driveAwaySound,omitempty"`
}

// GetAlarmConfig queries GET 800 (<AlarmConfig>) and decodes <OFFLINE_MSG_PUSH>,
// <IotDriveAway>, and <IotDefense>. Returns ErrUnsupported if the device omits
// the <AlarmConfig> container.
func (c *Client) GetAlarmConfig(ctx context.Context) (*AlarmGlobalConfig, error) {
	el, err := c.getAlarmConfigElem(ctx)
	if err != nil {
		return nil, err
	}
	return parseAlarmConfigElem(el), nil
}

func (c *Client) getAlarmConfigElem(ctx context.Context) (*xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetAlarmAll, 0, "")
	if err != nil {
		if errors.Is(err, ErrDeviceRejected) {
			return nil, fmt.Errorf("%w: GET 800 AlarmConfig rejected: %v", ErrUnsupported, err)
		}
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	el := findElem(nodes, "AlarmConfig")
	if el == nil {
		return nil, fmt.Errorf("%w: GET 800 response missing <AlarmConfig>", ErrUnsupported)
	}
	return el, nil
}

func parseAlarmConfigElem(root *xmlElem) *AlarmGlobalConfig {
	cfg := &AlarmGlobalConfig{}
	if off := root.Child("OFFLINE_MSG_PUSH"); off != nil {
		cfg.HasOfflinePush = true
		cfg.OfflineMsgPush = off.AttrBool("Enable")
	}
	if def := root.Child("IotDefense"); def != nil {
		cfg.HasIotDefense = true
		cfg.IotDefense = def.AttrBool("DefenseSet")
	}
	if drv := root.Child("IotDriveAway"); drv != nil {
		cfg.HasDriveAway = true
		cfg.IotDriveAway = IotDriveAwayConfig{
			AlarmTime:   drv.AttrInt("IotAlarmTime", 60),
			LightEnable: drv.AttrBool("IotAlarmLightEnable"),
			SoundEnable: drv.AttrBool("IotAlarmSoundEnable"),
		}
	}
	return cfg
}

// SetAlarmConfig performs a lossless read-modify-write (GET 800 -> SET 820) on
// <AlarmConfig>, updating only the requested <OFFLINE_MSG_PUSH>, <IotDefense>,
// and <IotDriveAway> attributes while leaving <MotionDetectAlarm>, <EmailConfig>,
// and all unknown firmware elements untouched.
func (c *Client) SetAlarmConfig(ctx context.Context, upd AlarmGlobalUpdate) (*AlarmGlobalConfig, error) {
	if upd.DriveAwayTime != nil && (*upd.DriveAwayTime < 1 || *upd.DriveAwayTime > 300) {
		return nil, fmt.Errorf("%w: driveAwayTime must be in 1..300, got %d", ErrInvalidParam, *upd.DriveAwayTime)
	}

	root, err := c.getAlarmConfigElem(ctx)
	if err != nil {
		return nil, err
	}

	if upd.OfflineMsgPush != nil {
		off := root.EnsureChild("OFFLINE_MSG_PUSH")
		off.SetAttrBool("Enable", *upd.OfflineMsgPush)
	}
	if upd.IotDefense != nil {
		def := root.EnsureChild("IotDefense")
		def.SetAttrBool("DefenseSet", *upd.IotDefense)
	}
	if upd.DriveAwayTime != nil || upd.DriveAwayLight != nil || upd.DriveAwaySound != nil {
		drv := root.EnsureChild("IotDriveAway")
		if upd.DriveAwayTime != nil {
			drv.SetAttrInt("IotAlarmTime", *upd.DriveAwayTime)
		}
		if upd.DriveAwayLight != nil {
			drv.SetAttrBool("IotAlarmLightEnable", *upd.DriveAwayLight)
		}
		if upd.DriveAwaySound != nil {
			drv.SetAttrBool("IotAlarmSoundEnable", *upd.DriveAwaySound)
		}
	}

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetAlarmAll, 0, root.Serialize()); err != nil {
		return nil, err
	}
	return parseAlarmConfigElem(root), nil
}
