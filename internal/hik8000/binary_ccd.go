package hik8000

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
)

// Wire sizes and bitmasks for INTER_CAMERAPARAMCFG (0x111096 / 0x111095) and
// INTER_CAMERAPARAMCFG_EX (0x111098 / 0x111097), verified against HCNetSDK
// v6.1.9.4 (libHCGeneralCfgMgr.so:ConfigDevAdvancedCfg + g_fConCameraParamCfg)
// and live EZVIZ V5.3.8 hardware.
const (
	CCDParamCfgSize   = 0x98  // 152 bytes (INTER_CAMERAPARAMCFG)
	CCDParamCfgExSize = 0x1F0 // 496 bytes (INTER_CAMERAPARAMCFG_EX)
	ccdExExtSize      = 0x158 // 344 bytes BE16 header at 0x98..0x99 in Ex wire layout
)

// EnableFunc bitmask flags inside CCDParamCfg.EnableFunc (offset 0x09).
const (
	CCDEnableFuncSmartIR      uint8 = 1 << 0 // bit 0: Smart IR
	CCDEnableFuncIllumination uint8 = 1 << 1 // bit 1: Low-light / Illumination
	CCDEnableFuncLightInhibit uint8 = 1 << 2 // bit 2: HLC / Light Inhibit
)

// Mirror / flip wire values at CCDParamCfg.Mirror (offset 0x76).
// Bit 0 controls Left-Right mirror; bit 1 controls Up-Down flip.
const (
	CCDMirrorOff       uint8 = 0 // Normal
	CCDMirrorLeftRight uint8 = 1 // Horizontal mirror (LR)
	CCDMirrorUpDown    uint8 = 2 // Vertical flip (UD)
	CCDMirrorCenter    uint8 = 3 // 180-degree ceiling flip (LR + UD)
)

// Day/Night filter type wire values at CCDParamCfg.DayNightFilterType (offset 0x48).
const (
	CCDDayNightDay    uint8 = 0 // Always color (Day)
	CCDDayNightNight  uint8 = 1 // Always B&W (Night)
	CCDDayNightAuto   uint8 = 2 // Auto ICR switch
	CCDDayNightTiming uint8 = 3 // Scheduled timing
)

// CCDParamCfg mirrors INTER_CAMERAPARAMCFG (152 bytes) and the shared base
// prefix of INTER_CAMERAPARAMCFG_EX (496 bytes).
//
// Full raw wire bytes are retained in Raw (and RawEx when IsEx is true) so
// every SetCCDParamCfg performs a lossless read-modify-write preserving all
// reserved, shutter, coordinate, and extended firmware bytes verbatim.
type CCDParamCfg struct {
	// 0x04..0x0B: VideoEffect
	Brightness        uint8 // 0..100
	Contrast          uint8 // 0..100
	Sharpness         uint8 // 0..100
	Saturation        uint8 // 0..100
	Hue               uint8 // 0..100
	EnableFunc        uint8 // bit0=SmartIR, bit1=Illumination, bit2=HLC/LightInhibit
	LightInhibitLevel uint8 // 1..3
	GrayLevel         uint8 // 0=[0-255], 1=[16-235]

	// 0x0C..0x13: Gain
	GainLevel    uint8 // 0..100
	GainUserSet  uint8
	MaxGainValue uint32

	// 0x14..0x1B: WhiteBalance
	WhiteBalanceMode  uint8 // 0=MWB, 1=AWB1, 2=AWB2, 3=Locked, 4=Outdoor, 5=Indoor, 6=Fluorescent, 7=Sodium, 13=Auto, 14=Incandescent, 15=Warm, 16=Natural
	WhiteBalanceRGain uint8
	WhiteBalanceBGain uint8

	// 0x1C..0x2B: Exposure
	ExposureMode      uint8 // 0=Manual, 1=Auto
	AutoApertureLevel uint8
	VideoExposureSet  uint32 // microseconds
	ExposureUserSet   uint32

	// 0x2C..0x33: Gamma
	GammaEnabled uint8 // 0=Off, 1=On
	GammaLevel   uint8 // 0..100

	// 0x34..0x47: WDR
	WDREnabled       uint8 // 0=Off, 1=On, 2=Auto
	WDRLevel1        uint8 // 0..100
	WDRLevel2        uint8 // 0..100
	WDRContrastLevel uint8 // 0..100

	// 0x48..0x53: DayNight
	DayNightFilterType     uint8 // 0=Day/AlwaysColor, 1=Night/B&W, 2=Auto, 3=Timing
	DayNightScheduleEnable uint8
	DayNightBeginHour      uint8
	DayNightEndHour        uint8
	DayNightD2N            uint8 // 0..7
	DayNightN2D            uint8 // 0..7
	DayNightFilterTime     uint8 // seconds (0..120)
	DayNightBeginMin       uint8
	DayNightBeginSec       uint8
	DayNightEndMin         uint8
	DayNightEndSec         uint8
	DayNightAlarmTrig      uint8

	// 0x54..0x6B: BackLight
	BackLightMode  uint8 // 0=Off, 1=Up, 2=Down, 3=Left, 4=Right, 5=Center, 6=Custom
	BackLightLevel uint8 // 0..15
	BackLightX1    uint32
	BackLightY1    uint32
	BackLightX2    uint32
	BackLightY2    uint32

	// 0x6C..0x73: NoiseRemove
	NoiseRemoveEnable   uint8 // 0=Off, 1=Normal, 2=Expert
	NoiseRemoveLevel    uint8 // 0..100
	NoiseRemoveSpectral uint8 // 0..100
	NoiseRemoveTemporal uint8 // 0..100
	NoiseRemove2DEnable uint8
	NoiseRemove2DLevel  uint8

	// 0x74..0x83: Misc
	PowerLineFreq     uint8 // 0=50Hz, 1=60Hz
	IrisMode          uint8
	Mirror            uint8 // 0=Off, 1=LR, 2=UD, 3=Center/180°
	DigitalZoom       uint8
	DeadPixelDetect   uint8
	BlackPwl          uint8
	DynContrastEnable uint8
	DynContrast       uint8 // 0..100
	JPEGQuality       uint8

	// 0x94..0x97: Tail misc
	FilterSwitch     uint8
	FocusSpeed       uint8
	AutoCompInterval uint8
	SceneMode        uint8 // 0=Outdoor, 1=Indoor, 2=Default, 3=LowLight

	// Lossless read-modify-write backing buffers.
	IsEx  bool
	Raw   [CCDParamCfgSize]byte
	RawEx []byte
}

func parseCCDParamCfg(b []byte) (*CCDParamCfg, error) {
	if len(b) < CCDParamCfgSize {
		return nil, fmt.Errorf("hik8000: CCDPARAMCFG payload too short (%dB < %dB)", len(b), CCDParamCfgSize)
	}
	cfg := &CCDParamCfg{
		Brightness:        b[0x04],
		Contrast:          b[0x05],
		Sharpness:         b[0x06],
		Saturation:        b[0x07],
		Hue:               b[0x08],
		EnableFunc:        b[0x09],
		LightInhibitLevel: b[0x0A],
		GrayLevel:         b[0x0B],

		GainLevel:    b[0x0C],
		GainUserSet:  b[0x0D],
		MaxGainValue: binary.BigEndian.Uint32(b[0x10:0x14]),

		WhiteBalanceMode:  b[0x14],
		WhiteBalanceRGain: b[0x15],
		WhiteBalanceBGain: b[0x16],

		ExposureMode:      b[0x1C],
		AutoApertureLevel: b[0x1D],
		VideoExposureSet:  binary.BigEndian.Uint32(b[0x20:0x24]),
		ExposureUserSet:   binary.BigEndian.Uint32(b[0x24:0x28]),

		GammaEnabled: b[0x2C],
		GammaLevel:   b[0x2D],

		WDREnabled:       b[0x34],
		WDRLevel1:        b[0x35],
		WDRLevel2:        b[0x36],
		WDRContrastLevel: b[0x37],

		DayNightFilterType:     b[0x48],
		DayNightScheduleEnable: b[0x49],
		DayNightBeginHour:      b[0x4A],
		DayNightEndHour:        b[0x4B],
		DayNightD2N:            b[0x4C],
		DayNightN2D:            b[0x4D],
		DayNightFilterTime:     b[0x4E],
		DayNightBeginMin:       b[0x4F],
		DayNightBeginSec:       b[0x50],
		DayNightEndMin:         b[0x51],
		DayNightEndSec:         b[0x52],
		DayNightAlarmTrig:      b[0x53],

		BackLightMode:  b[0x54],
		BackLightLevel: b[0x55],
		BackLightX1:    binary.BigEndian.Uint32(b[0x58:0x5C]),
		BackLightY1:    binary.BigEndian.Uint32(b[0x5C:0x60]),
		BackLightX2:    binary.BigEndian.Uint32(b[0x60:0x64]),
		BackLightY2:    binary.BigEndian.Uint32(b[0x64:0x68]),

		NoiseRemoveEnable:   b[0x6C],
		NoiseRemoveLevel:    b[0x6D],
		NoiseRemoveSpectral: b[0x6E],
		NoiseRemoveTemporal: b[0x6F],
		NoiseRemove2DEnable: b[0x70],
		NoiseRemove2DLevel:  b[0x71],

		PowerLineFreq:     b[0x74],
		IrisMode:          b[0x75],
		Mirror:            b[0x76],
		DigitalZoom:       b[0x77],
		DeadPixelDetect:   b[0x78],
		BlackPwl:          b[0x79],
		DynContrastEnable: b[0x81],
		DynContrast:       b[0x82],
		JPEGQuality:       b[0x83],

		FilterSwitch:     b[0x94],
		FocusSpeed:       b[0x95],
		AutoCompInterval: b[0x96],
		SceneMode:        b[0x97],
	}
	copy(cfg.Raw[:], b[:CCDParamCfgSize])
	return cfg, nil
}

func parseCCDParamCfgEx(b []byte) (*CCDParamCfg, error) {
	if len(b) < CCDParamCfgExSize {
		return nil, fmt.Errorf("hik8000: CCDPARAMCFG_EX payload too short (%dB < %dB)", len(b), CCDParamCfgExSize)
	}
	cfg, err := parseCCDParamCfg(b[:CCDParamCfgSize])
	if err != nil {
		return nil, err
	}
	cfg.IsEx = true
	cfg.RawEx = make([]byte, CCDParamCfgExSize)
	copy(cfg.RawEx, b[:CCDParamCfgExSize])
	return cfg, nil
}

func writeCCDParamBaseFields(out []byte, cfg *CCDParamCfg) {
	out[0x04] = cfg.Brightness
	out[0x05] = cfg.Contrast
	out[0x06] = cfg.Sharpness
	out[0x07] = cfg.Saturation
	out[0x08] = cfg.Hue
	out[0x09] = cfg.EnableFunc
	out[0x0A] = cfg.LightInhibitLevel
	out[0x0B] = cfg.GrayLevel

	out[0x0C] = cfg.GainLevel
	out[0x0D] = cfg.GainUserSet
	binary.BigEndian.PutUint32(out[0x10:0x14], cfg.MaxGainValue)

	out[0x14] = cfg.WhiteBalanceMode
	out[0x15] = cfg.WhiteBalanceRGain
	out[0x16] = cfg.WhiteBalanceBGain

	out[0x1C] = cfg.ExposureMode
	out[0x1D] = cfg.AutoApertureLevel
	binary.BigEndian.PutUint32(out[0x20:0x24], cfg.VideoExposureSet)
	binary.BigEndian.PutUint32(out[0x24:0x28], cfg.ExposureUserSet)

	out[0x2C] = cfg.GammaEnabled
	out[0x2D] = cfg.GammaLevel

	out[0x34] = cfg.WDREnabled
	out[0x35] = cfg.WDRLevel1
	out[0x36] = cfg.WDRLevel2
	out[0x37] = cfg.WDRContrastLevel

	out[0x48] = cfg.DayNightFilterType
	out[0x49] = cfg.DayNightScheduleEnable
	out[0x4A] = cfg.DayNightBeginHour
	out[0x4B] = cfg.DayNightEndHour
	out[0x4C] = cfg.DayNightD2N
	out[0x4D] = cfg.DayNightN2D
	out[0x4E] = cfg.DayNightFilterTime
	out[0x4F] = cfg.DayNightBeginMin
	out[0x50] = cfg.DayNightBeginSec
	out[0x51] = cfg.DayNightEndMin
	out[0x52] = cfg.DayNightEndSec
	out[0x53] = cfg.DayNightAlarmTrig

	out[0x54] = cfg.BackLightMode
	out[0x55] = cfg.BackLightLevel
	binary.BigEndian.PutUint32(out[0x58:0x5C], cfg.BackLightX1)
	binary.BigEndian.PutUint32(out[0x5C:0x60], cfg.BackLightY1)
	binary.BigEndian.PutUint32(out[0x60:0x64], cfg.BackLightX2)
	binary.BigEndian.PutUint32(out[0x64:0x68], cfg.BackLightY2)

	out[0x6C] = cfg.NoiseRemoveEnable
	out[0x6D] = cfg.NoiseRemoveLevel
	out[0x6E] = cfg.NoiseRemoveSpectral
	out[0x6F] = cfg.NoiseRemoveTemporal
	out[0x70] = cfg.NoiseRemove2DEnable
	out[0x71] = cfg.NoiseRemove2DLevel

	out[0x74] = cfg.PowerLineFreq
	out[0x75] = cfg.IrisMode
	out[0x76] = cfg.Mirror
	out[0x77] = cfg.DigitalZoom
	out[0x78] = cfg.DeadPixelDetect
	out[0x79] = cfg.BlackPwl
	out[0x81] = cfg.DynContrastEnable
	out[0x82] = cfg.DynContrast
	out[0x83] = cfg.JPEGQuality

	out[0x94] = cfg.FilterSwitch
	out[0x95] = cfg.FocusSpeed
	out[0x96] = cfg.AutoCompInterval
	out[0x97] = cfg.SceneMode
}

func marshalCCDParamCfg(cfg *CCDParamCfg) []byte {
	out := make([]byte, CCDParamCfgSize)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint32(out[0x00:0x04], CCDParamCfgSize)
	writeCCDParamBaseFields(out, cfg)
	return out
}

func marshalCCDParamCfgEx(cfg *CCDParamCfg) []byte {
	out := make([]byte, CCDParamCfgExSize)
	if len(cfg.RawEx) >= CCDParamCfgExSize {
		copy(out, cfg.RawEx[:CCDParamCfgExSize])
	} else {
		copy(out[:CCDParamCfgSize], cfg.Raw[:])
	}
	if binary.BigEndian.Uint32(out[0x00:0x04]) == 0 {
		binary.BigEndian.PutUint32(out[0x00:0x04], CCDParamCfgExSize)
	}
	if binary.BigEndian.Uint16(out[0x98:0x9A]) == 0 {
		binary.BigEndian.PutUint16(out[0x98:0x9A], ccdExExtSize)
		out[0x9A] = 0
		out[0x9B] = 0
	}
	writeCCDParamBaseFields(out, cfg)
	return out
}

func shouldFallbackCCDEx(err error) bool {
	if errors.Is(err, ErrUnsupported) {
		return true
	}
	var se *StatusError
	if errors.As(err, &se) {
		return se.Status == 13 || se.Status == 6
	}
	return false
}

// GetCCDParamCfg reads full ISP picture/color parameters for a 1-based channel.
//
// Framing matches HCNetSDK v6.1.9.4 (libHCGeneralCfgMgr.so:ConfigDevAdvancedCfg):
//   - If DeviceInfo.Support6 & 0x80 != 0: tries CmdGetCCDParamCfgEx (0x111098,
//     BE32(ch) -> 496B) first, falling back to CmdGetCCDParamCfg (0x111096) on
//     NET_DVR_NOSUPPORT (status 13).
//   - For CmdGetCCDParamCfg (0x111096, 152B): checks DeviceInfo.Support2 & 0x08!
//     When bit 3 is 0 (all EZVIZ CS-H6c/TY1/TY2), sends nil (0B); when bit 3 is
//     1 (multi-channel Hikvision), sends BE32(ch) (4B).
func (c *Client) GetCCDParamCfg(ctx context.Context, channel int) (*CCDParamCfg, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetCCDParamCfg invalid channel %d", channel)
	}
	devInfo := c.DeviceInfo()
	if (devInfo.Support6 & 0x80) != 0 {
		var req [4]byte
		binary.BigEndian.PutUint32(req[:], uint32(channel))
		rf, err := c.doCommand(ctx, CmdGetCCDParamCfgEx, req[:], cmdOptions{})
		if err == nil {
			return parseCCDParamCfgEx(rf.Payload)
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, err
		}
		if !shouldFallbackCCDEx(err) {
			return nil, err
		}
	}

	var req []byte
	if (devInfo.Support2 & 0x08) != 0 {
		req = make([]byte, 4)
		binary.BigEndian.PutUint32(req, uint32(channel))
	}
	rf, err := c.doCommand(ctx, CmdGetCCDParamCfg, req, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseCCDParamCfg(rf.Payload)
}

// SetCCDParamCfg writes ISP picture/color parameters for a 1-based channel,
// preserving all untouched bytes in cfg.Raw (and cfg.RawEx when Ex is active).
// Always start from GetCCDParamCfg (lossless read-modify-write).
//
// Framing matches HCNetSDK v6.1.9.4:
//   - When cfg.IsEx && (DeviceInfo.Support6 & 0x80 != 0): sends CmdSetCCDParamCfgEx
//     (0x111097, BE32(ch) || 496B), falling back to CmdSetCCDParamCfg on status 13.
//   - For CmdSetCCDParamCfg (0x111095): when DeviceInfo.Support2 & 0x08 == 0
//     (all EZVIZ models), sends raw 152B with NO channel prefix; when bit 3 is 1,
//     sends BE32(ch) || 152B (156B).
func (c *Client) SetCCDParamCfg(ctx context.Context, channel int, cfg *CCDParamCfg) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetCCDParamCfg invalid channel %d", channel)
	}
	if cfg == nil {
		return fmt.Errorf("hik8000: SetCCDParamCfg nil config")
	}
	devInfo := c.DeviceInfo()
	if cfg.IsEx && (devInfo.Support6&0x80) != 0 {
		body := marshalCCDParamCfgEx(cfg)
		req := make([]byte, 4+len(body))
		binary.BigEndian.PutUint32(req[0:4], uint32(channel))
		copy(req[4:], body)
		_, err := c.doCommand(ctx, CmdSetCCDParamCfgEx, req, cmdOptions{})
		if err == nil {
			return nil
		}
		if ctx != nil && ctx.Err() != nil {
			return err
		}
		if !shouldFallbackCCDEx(err) {
			return err
		}
	}

	body := marshalCCDParamCfg(cfg)
	var req []byte
	if (devInfo.Support2 & 0x08) != 0 {
		req = make([]byte, 4+len(body))
		binary.BigEndian.PutUint32(req[0:4], uint32(channel))
		copy(req[4:], body)
	} else {
		req = body
	}
	_, err := c.doCommand(ctx, CmdSetCCDParamCfg, req, cmdOptions{})
	return err
}
