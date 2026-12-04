package hik8000

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"
)

// JPEG capture recommended constants for CaptureJPEG (0x30009).
const (
	PicSizeAuto       uint16 = 0x00FF
	PicQualityBest    uint16 = 0
	PicQualityBetter  uint16 = 1
	PicQualityAverage uint16 = 2
)

// PTZ movement and preset command constants (HCNetSDK.h).
const (
	PTZZoomIn    uint32 = 11
	PTZZoomOut   uint32 = 12
	PTZFocusNear uint32 = 13
	PTZFocusFar  uint32 = 14
	PTZIrisOpen  uint32 = 15
	PTZIrisClose uint32 = 16
	PTZTiltUp    uint32 = 21
	PTZTiltDown  uint32 = 22
	PTZPanLeft   uint32 = 23
	PTZPanRight  uint32 = 24
	PTZUpLeft    uint32 = 25
	PTZUpRight   uint32 = 26
	PTZDownLeft  uint32 = 27
	PTZDownRight uint32 = 28
	PTZPanAuto   uint32 = 29

	PTZSetPreset   uint32 = 8
	PTZClearPreset uint32 = 9
	PTZGotoPreset  uint32 = 39
)

// DeviceCfgV40 mirrors INTER_DEVICECFG_V40 (0x1110c2, 0xB4 = 180 bytes).
type DeviceCfgV40 struct {
	Size                 uint32
	DeviceName           string
	DVRID                uint32
	RecycleRecord        uint32
	SerialNumber         string
	SoftwareVersion      uint32
	SoftwareBuildDate    uint32
	DSPSoftwareVersion   uint32
	DSPSoftwareBuildDate uint32
	PanelVersion         uint32
	HardwareVersion      uint32
	AlarmInPortNum       uint8
	AlarmOutPortNum      uint8
	RS232Num             uint8
	RS485Num             uint8
	NetworkPortNum       uint8
	DiskCtrlNum          uint8
	DiskNum              uint8
	DVRType              uint8
	ChanNum              uint8
	StartChan            uint8
	DecodeChans          uint8
	VGANum               uint8
	USBNum               uint8
	AuxoutNum            uint8
	AudioNum             uint8
	IPChanNum            uint8
	ZeroChanNum          uint8
	Support              uint8
	EsataUsage           uint8
	IPCPlug              uint8
	StorageMode          uint8
	Support1             uint8
	DevType              uint16
	DevTypeName          string
	Support2             uint8
	HighIPChanNum        uint8
	EnableRemotePowerOn  uint8
	DevClass             uint16
}

// FormatSoftwareVersion formats a packed Hikvision software version uint32 as "V<maj>.<min>.<rev>".
func FormatSoftwareVersion(v uint32) string {
	return fmt.Sprintf("V%d.%d.%d", (v>>24)&0xFF, (v>>16)&0xFF, v&0xFFFF)
}

// FormatBuildDate formats a packed Hikvision build date uint32 as "YYYY-MM-DD",
// applying the +2000 year rule when year < 100.
func FormatBuildDate(d uint32) string {
	y := (d >> 16) & 0xFFFF
	if y > 0 && y < 100 {
		y += 2000
	}
	m := (d >> 8) & 0xFF
	day := d & 0xFF
	return fmt.Sprintf("%04d-%02d-%02d", y, m, day)
}

// GetDeviceCfg fetches device configuration via 0x1110c2 (INTER_DEVICECFG_V40).
func (c *Client) GetDeviceCfg(ctx context.Context) (*DeviceCfgV40, error) {
	rf, err := c.doCommand(ctx, CmdGetDeviceCfgV40, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseDeviceCfgV40(rf.Payload)
}

func parseDeviceCfgV40(b []byte) (*DeviceCfgV40, error) {
	if len(b) < 0x84 {
		return nil, fmt.Errorf("hik8000: DEVICECFG_V40 payload too short (%dB < 132B)", len(b))
	}
	dspDate := binary.BigEndian.Uint32(b[0x68:0x6C])
	if y := (dspDate >> 16) & 0xFFFF; y > 0 && y < 100 {
		dspDate = ((y + 2000) << 16) | (dspDate & 0xFFFF)
	}
	cfg := &DeviceCfgV40{
		Size:                 binary.BigEndian.Uint32(b[0x00:0x04]),
		DeviceName:           string(trimAtNUL(b[0x04:0x24])),
		DVRID:                binary.BigEndian.Uint32(b[0x24:0x28]),
		RecycleRecord:        binary.BigEndian.Uint32(b[0x28:0x2C]),
		SerialNumber:         string(trimAtNUL(b[0x2C:0x5C])),
		SoftwareVersion:      binary.BigEndian.Uint32(b[0x5C:0x60]),
		SoftwareBuildDate:    binary.BigEndian.Uint32(b[0x60:0x64]),
		DSPSoftwareVersion:   binary.BigEndian.Uint32(b[0x64:0x68]),
		DSPSoftwareBuildDate: dspDate,
		PanelVersion:         binary.BigEndian.Uint32(b[0x6C:0x70]),
		HardwareVersion:      binary.BigEndian.Uint32(b[0x70:0x74]),
		AlarmInPortNum:       b[0x74],
		AlarmOutPortNum:      b[0x75],
		RS232Num:             b[0x76],
		RS485Num:             b[0x77],
		NetworkPortNum:       b[0x78],
		DiskCtrlNum:          b[0x79],
		DiskNum:              b[0x7A],
		DVRType:              b[0x7B],
		ChanNum:              b[0x7C],
		StartChan:            b[0x7D],
		DecodeChans:          b[0x7E],
		VGANum:               b[0x7F],
		USBNum:               b[0x80],
		AuxoutNum:            b[0x81],
		AudioNum:             b[0x82],
		IPChanNum:            b[0x83],
		DevType:              uint16(b[0x7B]),
	}
	if len(b) >= 0xB4 {
		cfg.ZeroChanNum = b[0x84]
		cfg.Support = b[0x85]
		cfg.EsataUsage = b[0x86]
		cfg.IPCPlug = b[0x87]
		cfg.StorageMode = b[0x88]
		cfg.Support1 = b[0x89]
		if cfg.DVRType == 0 {
			cfg.DevType = binary.BigEndian.Uint16(b[0x8A:0x8C])
		}
		cfg.DevTypeName = string(trimAtNUL(b[0x8C:0xA4]))
		cfg.Support2 = b[0xA4]
		// 0xA5..0xA9: analog/start alarm port counts (5 bytes).
		cfg.HighIPChanNum = b[0xAA]
		cfg.EnableRemotePowerOn = b[0xAB]
		cfg.DevClass = binary.BigEndian.Uint16(b[0xAC:0xAE])
	}
	return cfg, nil
}

// CompressionInfoV30 mirrors one 28-byte COMPRESSION_INFO_V30 block inside
// INTER_COMPRESSIONCFG_V30 (0x110040 / 0x110041).
//
// StreamType uses HOST semantics (0 = Video only, 1 = Video+Audio, 0xFE = Auto);
// marshaling automatically performs the critical Host <-> Wire (0<->1, 1<->3) remap.
type CompressionInfoV30 struct {
	StreamType          uint8 // Host value: 0=Video only, 1=Video+Audio, 0xFE=Auto (bit 7 preserved for Event block)
	Resolution          uint8
	BitrateType         uint8 // 0=VBR, 1=CBR
	PicQuality          uint8 // 0=Best .. 5=Worst
	VideoBitrate        uint32
	VideoFrameRate      uint32
	IntervalFrameI      uint16
	IntervalBPFrame     uint8 // 0=BBP, 1=BP, 2=P-only
	Res1                uint8
	VideoEncType        uint8 // 0=Priv H264, 1=Std H264, 7=MJPEG, 10=Std H265, 0xFE=Auto
	AudioEncType        uint8 // 0=G722, 1=G711u, 2=G711a, 7=AAC, 12=AAC_LC
	VideoEncComplexity  uint8 // 0=Low, 1=Medium, 2=High
	EnableSVC           uint8 // 0=Off, 1=On, 2=Auto
	FormatType          uint8 // 1=Original, 2=RTP, 3=PS, 5=Private
	AudioBitRate        uint8
	StreamSmooth        uint8 // 1..100
	AudioSamplingRate   uint8 // 0=Default, 1=16k, 2=32k, 3=48k, 4=44.1k, 5=8k
	SmartCodec          uint8 // bit 0=Smart264/265, bit 1=Low bitrate
	DepthMapEnable      uint8
	AverageVideoBitrate uint16 // kbps
}

// CompressCfgV30 mirrors INTER_COMPRESSIONCFG_V30 (0x74 = 116 bytes).
type CompressCfgV30 struct {
	Main     CompressionInfoV30 // Block 0 (0x04..0x1F)
	Reserved CompressionInfoV30 // Block 1 (0x20..0x3B)
	Event    CompressionInfoV30 // Block 2 (0x3C..0x57), bit 7 of StreamType preserved
	Sub      CompressionInfoV30 // Block 3 (0x58..0x73)
}

const compressCfgV30Size = 0x74

func streamTypeWireToHost(v uint8, preserveHighBit bool) uint8 {
	var hi uint8
	if preserveHighBit {
		hi = v & 0x80
		v &= 0x7F
	}
	switch v {
	case 1:
		return hi | 0
	case 3:
		return hi | 1
	case 0xFE:
		return 0xFE
	default:
		return hi | v
	}
}

func streamTypeHostToWire(v uint8, preserveHighBit bool) uint8 {
	if v == 0xFE {
		return 0xFE
	}
	var hi uint8
	if preserveHighBit {
		hi = v & 0x80
		v &= 0x7F
	}
	switch v {
	case 0:
		return hi | 1
	case 1:
		return hi | 3
	default:
		return hi | v
	}
}

func parseCompressBlock(b []byte, isEvent bool) CompressionInfoV30 {
	return CompressionInfoV30{
		StreamType:          streamTypeWireToHost(b[0x00], isEvent),
		Resolution:          b[0x01],
		BitrateType:         b[0x02],
		PicQuality:          b[0x03],
		VideoBitrate:        binary.BigEndian.Uint32(b[0x04:0x08]),
		VideoFrameRate:      binary.BigEndian.Uint32(b[0x08:0x0C]),
		IntervalFrameI:      binary.BigEndian.Uint16(b[0x0C:0x0E]),
		IntervalBPFrame:     b[0x0E],
		Res1:                b[0x0F],
		VideoEncType:        b[0x10],
		AudioEncType:        b[0x11],
		VideoEncComplexity:  b[0x12],
		EnableSVC:           b[0x13],
		FormatType:          b[0x14],
		AudioBitRate:        b[0x15],
		StreamSmooth:        b[0x16],
		AudioSamplingRate:   b[0x17],
		SmartCodec:          b[0x18],
		DepthMapEnable:      b[0x19],
		AverageVideoBitrate: binary.BigEndian.Uint16(b[0x1A:0x1C]),
	}
}

func marshalCompressBlock(dst []byte, info CompressionInfoV30, isEvent bool) {
	dst[0x00] = streamTypeHostToWire(info.StreamType, isEvent)
	dst[0x01] = info.Resolution
	dst[0x02] = info.BitrateType
	dst[0x03] = info.PicQuality
	binary.BigEndian.PutUint32(dst[0x04:0x08], info.VideoBitrate)
	binary.BigEndian.PutUint32(dst[0x08:0x0C], info.VideoFrameRate)
	binary.BigEndian.PutUint16(dst[0x0C:0x0E], info.IntervalFrameI)
	dst[0x0E] = info.IntervalBPFrame
	dst[0x0F] = info.Res1
	dst[0x10] = info.VideoEncType
	dst[0x11] = info.AudioEncType
	dst[0x12] = info.VideoEncComplexity
	dst[0x13] = info.EnableSVC
	dst[0x14] = info.FormatType
	dst[0x15] = info.AudioBitRate
	dst[0x16] = info.StreamSmooth
	dst[0x17] = info.AudioSamplingRate
	dst[0x18] = info.SmartCodec
	dst[0x19] = info.DepthMapEnable
	binary.BigEndian.PutUint16(dst[0x1A:0x1C], info.AverageVideoBitrate)
}

func parseCompressCfgV30(b []byte) (*CompressCfgV30, error) {
	if len(b) < compressCfgV30Size {
		return nil, fmt.Errorf("hik8000: COMPRESSCFG_V30 payload too short (%dB < %dB)", len(b), compressCfgV30Size)
	}
	return &CompressCfgV30{
		Main:     parseCompressBlock(b[0x04:0x20], false),
		Reserved: parseCompressBlock(b[0x20:0x3C], false),
		Event:    parseCompressBlock(b[0x3C:0x58], true),
		Sub:      parseCompressBlock(b[0x58:0x74], false),
	}, nil
}

func marshalCompressCfgV30(cfg *CompressCfgV30) []byte {
	out := make([]byte, compressCfgV30Size)
	binary.BigEndian.PutUint32(out[0x00:0x04], compressCfgV30Size)
	marshalCompressBlock(out[0x04:0x20], cfg.Main, false)
	marshalCompressBlock(out[0x20:0x3C], cfg.Reserved, false)
	marshalCompressBlock(out[0x3C:0x58], cfg.Event, true)
	marshalCompressBlock(out[0x58:0x74], cfg.Sub, false)
	return out
}

// GetCompressCfg reads video/audio compression parameters for a 1-based channel (0x110040).
func (c *Client) GetCompressCfg(ctx context.Context, channel int) (*CompressCfgV30, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetCompressCfg invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetCompressCfgV30, req[:], cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseCompressCfgV30(rf.Payload)
}

// SetCompressCfg writes video/audio compression parameters for a 1-based channel (0x110041).
func (c *Client) SetCompressCfg(ctx context.Context, channel int, cfg *CompressCfgV30) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetCompressCfg invalid channel %d", channel)
	}
	if cfg == nil {
		return fmt.Errorf("hik8000: SetCompressCfg nil config")
	}
	body := marshalCompressCfgV30(cfg)
	req := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	copy(req[4:], body)
	_, err := c.doCommand(ctx, CmdSetCompressCfgV30, req, cmdOptions{})
	return err
}

// PicCfgV30Size is the wire size of INTER_PICCFG_V30 (0x7B0 = 1968 bytes).
const PicCfgV30Size = 0x7B0

// PicCfgV30 mirrors the OSD and channel-name fields of INTER_PICCFG_V30 while
// retaining the full 1968-byte bit-packed wire buffer in Raw so read-modify-write
// preserves motion grids, privacy masks, and alarm schedules verbatim.
type PicCfgV30 struct {
	ChanName     string
	VideoFormat  uint32 // read-only: 1=NTSC, 2=PAL
	ShowChanName uint32 // 0=Hide, 1=Show
	NameTopLeftX uint16 // clamped 0..704
	NameTopLeftY uint16 // clamped 0..576
	EnableHide   uint32 // privacy mask enable
	ShowOSD      uint32 // 0=Hide, 1=Show date/time OSD
	OSDTopLeftX  uint16 // clamped 0..704
	OSDTopLeftY  uint16 // clamped 0..576
	OSDType      uint8  // 0=YYYY-MM-DD, 1=MM-DD-YYYY, 4=DD-MM-YYYY
	DispWeek     uint8  // 0=Hide, 1=Show
	OSDAttrib    uint8  // 1..4
	HourOSDType  uint8  // 0=24h, 1=12h
	FontSize     uint8  // 0=16, 1=32, 2=64, 3=48, 0xFF=Auto
	OSDColorType uint8  // 0=Auto, 1=Custom, 2=Outline
	Alignment    uint8  // 0=Adaptive, 1=Right, 2=Left
	Raw          [PicCfgV30Size]byte
}

func clampUint16(v, max uint16) uint16 {
	if v > max {
		return max
	}
	return v
}

func parsePicCfgV30(b []byte) (*PicCfgV30, error) {
	if len(b) < PicCfgV30Size {
		return nil, fmt.Errorf("hik8000: PICCFG_V30 payload too short (%dB < %dB)", len(b), PicCfgV30Size)
	}
	cfg := &PicCfgV30{
		ChanName:     string(trimAtNUL(b[0x04:0x24])),
		VideoFormat:  binary.BigEndian.Uint32(b[0x24:0x28]),
		ShowChanName: binary.BigEndian.Uint32(b[0x68:0x6C]),
		NameTopLeftX: binary.BigEndian.Uint16(b[0x6C:0x6E]),
		NameTopLeftY: binary.BigEndian.Uint16(b[0x6E:0x70]),
		EnableHide:   binary.BigEndian.Uint32(b[0x768:0x76C]),
		ShowOSD:      binary.BigEndian.Uint32(b[0x78C:0x790]),
		OSDTopLeftX:  binary.BigEndian.Uint16(b[0x790:0x792]),
		OSDTopLeftY:  binary.BigEndian.Uint16(b[0x792:0x794]),
		OSDType:      b[0x794],
		DispWeek:     b[0x795],
		OSDAttrib:    b[0x796],
		HourOSDType:  b[0x797],
		FontSize:     b[0x798],
		OSDColorType: b[0x799],
		Alignment:    b[0x79A],
	}
	copy(cfg.Raw[:], b[:PicCfgV30Size])
	return cfg, nil
}

func marshalPicCfgV30(cfg *PicCfgV30) []byte {
	out := make([]byte, PicCfgV30Size)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint32(out[0x00:0x04], PicCfgV30Size)
	// Overwrite channel name (zero-padded 32B).
	for i := 0x04; i < 0x24; i++ {
		out[i] = 0
	}
	copy(out[0x04:0x24], truncateBytes([]byte(cfg.ChanName), 32))
	binary.BigEndian.PutUint32(out[0x68:0x6C], cfg.ShowChanName)
	binary.BigEndian.PutUint16(out[0x6C:0x6E], clampUint16(cfg.NameTopLeftX, 704))
	binary.BigEndian.PutUint16(out[0x6E:0x70], clampUint16(cfg.NameTopLeftY, 576))
	binary.BigEndian.PutUint32(out[0x768:0x76C], cfg.EnableHide)
	binary.BigEndian.PutUint32(out[0x78C:0x790], cfg.ShowOSD)
	binary.BigEndian.PutUint16(out[0x790:0x792], clampUint16(cfg.OSDTopLeftX, 704))
	binary.BigEndian.PutUint16(out[0x792:0x794], clampUint16(cfg.OSDTopLeftY, 576))
	out[0x794] = cfg.OSDType
	out[0x795] = cfg.DispWeek
	out[0x796] = cfg.OSDAttrib
	out[0x797] = cfg.HourOSDType
	out[0x798] = cfg.FontSize
	out[0x799] = cfg.OSDColorType
	out[0x79A] = cfg.Alignment
	return out
}

// GetPicCfg reads INTER_PICCFG_V30 (0x110010, 1968B) for a 1-based channel.
func (c *Client) GetPicCfg(ctx context.Context, channel int) (*PicCfgV30, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetPicCfg invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetPicCfgV30, req[:], cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parsePicCfgV30(rf.Payload)
}

// SetPicCfg writes INTER_PICCFG_V30 (0x110011, BE32(ch) + 1968B) preserving
// untouched bytes in cfg.Raw. Always start from GetPicCfg (read-modify-write).
func (c *Client) SetPicCfg(ctx context.Context, channel int, cfg *PicCfgV30) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetPicCfg invalid channel %d", channel)
	}
	if cfg == nil {
		return fmt.Errorf("hik8000: SetPicCfg nil config")
	}
	body := marshalPicCfgV30(cfg)
	req := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	copy(req[4:], body)
	_, err := c.doCommand(ctx, CmdSetPicCfgV30, req, cmdOptions{})
	return err
}

// CaptureJPEG fetches a live JPEG snapshot directly via 0x30009.
// Recommended arguments: picSize = PicSizeAuto (0x00FF), picQuality = PicQualityBest (0).
func (c *Client) CaptureJPEG(ctx context.Context, channel int, picSize, picQuality uint16) ([]byte, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: CaptureJPEG invalid channel %d", channel)
	}
	var req [8]byte
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	binary.BigEndian.PutUint16(req[4:6], picSize)
	binary.BigEndian.PutUint16(req[6:8], picQuality)
	rf, err := c.doCommand(ctx, CmdCaptureJPEG, req[:], cmdOptions{maxPayload: 8 << 20})
	if err != nil {
		return nil, err
	}
	return rf.Payload, nil
}

// PTZControl sends a PTZ movement start/stop command.
// When speed == 0, sends 0x30200 (8B); when speed > 0, clamps speed to 1..7
// and sends 0x30203 (12B). Stopping movement sends bitwise NOT (^cmd).
func (c *Client) PTZControl(ctx context.Context, channel int, cmd uint32, stop bool, speed uint32) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: PTZControl invalid channel %d", channel)
	}
	wireCmd := cmd
	if stop {
		wireCmd = ^cmd
	}
	if speed == 0 {
		var req [8]byte
		binary.BigEndian.PutUint32(req[0:4], uint32(channel))
		binary.BigEndian.PutUint32(req[4:8], wireCmd)
		_, err := c.doCommand(ctx, CmdPTZControl, req[:], cmdOptions{})
		return err
	}
	if speed > 7 {
		speed = 7
	}
	var req [12]byte
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	binary.BigEndian.PutUint32(req[4:8], wireCmd)
	binary.BigEndian.PutUint32(req[8:12], speed)
	_, err := c.doCommand(ctx, CmdPTZControlSpeed, req[:], cmdOptions{})
	return err
}

// PTZPreset sets, clears, or invokes a PTZ preset via 0x30200 (12B).
func (c *Client) PTZPreset(ctx context.Context, channel int, presetCmd, presetIndex uint32) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: PTZPreset invalid channel %d", channel)
	}
	var req [12]byte
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	binary.BigEndian.PutUint32(req[4:8], presetCmd)
	binary.BigEndian.PutUint32(req[8:12], presetIndex)
	_, err := c.doCommand(ctx, CmdPTZControl, req[:], cmdOptions{})
	return err
}

// VideoEffect holds raw wire video image parameters (0..255).
type VideoEffect struct {
	Brightness uint8
	Contrast   uint8
	Saturation uint8
	Hue        uint8
}

// VideoEffectLUT maps SDK 1..10 levels (index 0..9) to wire 0..255 values
// (verified from libHCPreview.so DAT_0013562e).
var VideoEffectLUT = [10]uint8{0, 25, 50, 75, 100, 128, 160, 192, 224, 255}

// VideoEffectLevelToWire converts an SDK 1..10 level into a wire 0..255 value.
func VideoEffectLevelToWire(level int) uint8 {
	if level <= 1 {
		return VideoEffectLUT[0]
	}
	if level >= 10 {
		return VideoEffectLUT[9]
	}
	return VideoEffectLUT[level-1]
}

// VideoEffectWireToLevel maps a wire 0..255 value to the nearest SDK 1..10 level.
func VideoEffectWireToLevel(wire uint8) int {
	bestIdx := 0
	bestDiff := 256
	for i, v := range VideoEffectLUT {
		d := int(wire) - int(v)
		if d < 0 {
			d = -d
		}
		if d < bestDiff {
			bestDiff = d
			bestIdx = i
		}
	}
	return bestIdx + 1
}

// GetVideoEffect reads brightness/contrast/saturation/hue (0..255) via 0x30007.
func (c *Client) GetVideoEffect(ctx context.Context, channel int) (VideoEffect, error) {
	if channel <= 0 {
		return VideoEffect{}, fmt.Errorf("hik8000: GetVideoEffect invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetVideoEffect, req[:], cmdOptions{})
	if err != nil {
		return VideoEffect{}, err
	}
	if len(rf.Payload) < 4 {
		return VideoEffect{}, fmt.Errorf("hik8000: GetVideoEffect reply too short (%dB < 4B)", len(rf.Payload))
	}
	return VideoEffect{
		Brightness: rf.Payload[0],
		Contrast:   rf.Payload[1],
		Saturation: rf.Payload[2],
		Hue:        rf.Payload[3],
	}, nil
}

// SetVideoEffect writes brightness/contrast/saturation/hue (0..255) via 0x30008.
func (c *Client) SetVideoEffect(ctx context.Context, channel int, eff VideoEffect) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetVideoEffect invalid channel %d", channel)
	}
	var req [8]byte
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	req[4] = eff.Brightness
	req[5] = eff.Contrast
	req[6] = eff.Saturation
	req[7] = eff.Hue
	_, err := c.doCommand(ctx, CmdSetVideoEffect, req[:], cmdOptions{})
	return err
}

// DeviceTime mirrors NET_DVR_TIME (24 bytes = 6 × uint32 BE).
type DeviceTime struct {
	Year   uint32
	Month  uint32
	Day    uint32
	Hour   uint32
	Minute uint32
	Second uint32
}

// Time converts DeviceTime to time.Time in loc (defaults to time.UTC if nil).
func (dt DeviceTime) Time(loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	return time.Date(int(dt.Year), time.Month(dt.Month), int(dt.Day),
		int(dt.Hour), int(dt.Minute), int(dt.Second), 0, loc)
}

// DeviceTimeFromTime constructs a DeviceTime from time.Time.
func DeviceTimeFromTime(t time.Time) DeviceTime {
	return DeviceTime{
		Year:   uint32(t.Year()),
		Month:  uint32(t.Month()),
		Day:    uint32(t.Day()),
		Hour:   uint32(t.Hour()),
		Minute: uint32(t.Minute()),
		Second: uint32(t.Second()),
	}
}

func parseDeviceTime(b []byte) (DeviceTime, error) {
	if len(b) < 24 {
		return DeviceTime{}, fmt.Errorf("hik8000: TIMECFG payload too short (%dB < 24B)", len(b))
	}
	return DeviceTime{
		Year:   binary.BigEndian.Uint32(b[0:4]),
		Month:  binary.BigEndian.Uint32(b[4:8]),
		Day:    binary.BigEndian.Uint32(b[8:12]),
		Hour:   binary.BigEndian.Uint32(b[12:16]),
		Minute: binary.BigEndian.Uint32(b[16:20]),
		Second: binary.BigEndian.Uint32(b[20:24]),
	}, nil
}

func marshalDeviceTime(dt DeviceTime) []byte {
	out := make([]byte, 24)
	binary.BigEndian.PutUint32(out[0:4], dt.Year)
	binary.BigEndian.PutUint32(out[4:8], dt.Month)
	binary.BigEndian.PutUint32(out[8:12], dt.Day)
	binary.BigEndian.PutUint32(out[12:16], dt.Hour)
	binary.BigEndian.PutUint32(out[16:20], dt.Minute)
	binary.BigEndian.PutUint32(out[20:24], dt.Second)
	return out
}

// GetTime reads the device system clock via 0x20500.
func (c *Client) GetTime(ctx context.Context) (DeviceTime, error) {
	rf, err := c.doCommand(ctx, CmdGetTime, nil, cmdOptions{})
	if err != nil {
		return DeviceTime{}, err
	}
	return parseDeviceTime(rf.Payload)
}

// SetTime sets the device system clock via 0x20501.
func (c *Client) SetTime(ctx context.Context, dt DeviceTime) error {
	_, err := c.doCommand(ctx, CmdSetTime, marshalDeviceTime(dt), cmdOptions{})
	return err
}

// NTPCfg mirrors NET_DVR_NTPPARA (0x20112 / 0x20113, 80 bytes = 0x50).
type NTPCfg struct {
	Server          string
	Interval        uint16
	Enable          bool
	TimeDifferenceH int8
	TimeDifferenceM int8
	Port            uint16
}

func parseNTPCfg(b []byte) (*NTPCfg, error) {
	if len(b) < 0x50 {
		return nil, fmt.Errorf("hik8000: NTPCFG payload too short (%dB < 80B)", len(b))
	}
	port := binary.BigEndian.Uint16(b[0x46:0x48])
	if port == 0 {
		port = 123
	}
	return &NTPCfg{
		Server:          string(trimAtNUL(b[0x00:0x40])),
		Interval:        binary.BigEndian.Uint16(b[0x40:0x42]),
		Enable:          b[0x42] != 0,
		TimeDifferenceH: int8(b[0x43]),
		TimeDifferenceM: int8(b[0x44]),
		Port:            port,
	}, nil
}

func marshalNTPCfg(cfg *NTPCfg) []byte {
	out := make([]byte, 0x50)
	copy(out[0x00:0x40], truncateBytes([]byte(cfg.Server), 64))
	binary.BigEndian.PutUint16(out[0x40:0x42], cfg.Interval)
	if cfg.Enable {
		out[0x42] = 1
	}
	out[0x43] = byte(cfg.TimeDifferenceH)
	out[0x44] = byte(cfg.TimeDifferenceM)
	port := cfg.Port
	if port == 0 {
		port = 123
	}
	binary.BigEndian.PutUint16(out[0x46:0x48], port)
	return out
}

// GetNTP reads NTP configuration via 0x20112.
func (c *Client) GetNTP(ctx context.Context) (*NTPCfg, error) {
	rf, err := c.doCommand(ctx, CmdGetNTP, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseNTPCfg(rf.Payload)
}

// SetNTP writes NTP configuration via 0x20113.
func (c *Client) SetNTP(ctx context.Context, cfg *NTPCfg) error {
	if cfg == nil {
		return fmt.Errorf("hik8000: SetNTP nil config")
	}
	_, err := c.doCommand(ctx, CmdSetNTP, marshalNTPCfg(cfg), cmdOptions{})
	return err
}

// Reboot restarts the device via 0x30900.
func (c *Client) Reboot(ctx context.Context) error {
	_, err := c.doCommand(ctx, CmdReboot, nil, cmdOptions{})
	return err
}

// HDInfo describes one hard disk or SD card entry inside HDCfg (0x90 = 144 bytes).
type HDInfo struct {
	HDNo              uint32
	CapacityMB        uint32
	FreeSpaceMB       uint32
	Status            uint32 // 0=Normal, 1=Raw/Unformatted, 2=Error, 11=Formatted
	Attr              uint8
	Type              uint8 // 5=SD card
	DiskDriver        uint8
	HDGroup           uint32
	Recycling         uint8
	SupportFormatType uint8
	FormatType        uint8
	StorageType       uint32
	PictureCapacity   uint32
	FreePictureSpace  uint32
}

// HDCfg mirrors NET_DVR_HDCFG (0x111050, 0x1298 = 4760 bytes).
type HDCfg struct {
	Size    uint32
	HDCount uint32
	Disks   []HDInfo
}

const (
	hdCfgMinHeader = 8
	hdEntrySize    = 0x90
	hdMaxEntries   = 33
)

func parseHDCfg(b []byte) (*HDCfg, error) {
	if len(b) < hdCfgMinHeader {
		return nil, fmt.Errorf("hik8000: HDCFG payload too short (%dB < 8B)", len(b))
	}
	size := binary.BigEndian.Uint32(b[0:4])
	count := binary.BigEndian.Uint32(b[4:8])
	avail := (len(b) - hdCfgMinHeader) / hdEntrySize
	n := int(count)
	if n > avail {
		n = avail
	}
	if n > hdMaxEntries {
		n = hdMaxEntries
	}
	disks := make([]HDInfo, 0, n)
	for i := 0; i < n; i++ {
		e := b[hdCfgMinHeader+i*hdEntrySize : hdCfgMinHeader+(i+1)*hdEntrySize]
		disks = append(disks, HDInfo{
			HDNo:              binary.BigEndian.Uint32(e[0x00:0x04]),
			CapacityMB:        binary.BigEndian.Uint32(e[0x04:0x08]),
			FreeSpaceMB:       binary.BigEndian.Uint32(e[0x08:0x0C]),
			Status:            binary.BigEndian.Uint32(e[0x0C:0x10]),
			Attr:              e[0x10],
			Type:              e[0x11],
			DiskDriver:        e[0x12],
			HDGroup:           binary.BigEndian.Uint32(e[0x14:0x18]),
			Recycling:         e[0x18],
			SupportFormatType: e[0x19],
			FormatType:        e[0x1A],
			StorageType:       binary.BigEndian.Uint32(e[0x1C:0x20]),
			PictureCapacity:   binary.BigEndian.Uint32(e[0x20:0x24]),
			FreePictureSpace:  binary.BigEndian.Uint32(e[0x24:0x28]),
		})
	}
	return &HDCfg{
		Size:    size,
		HDCount: count,
		Disks:   disks,
	}, nil
}

// GetHDCfg queries hard disk / SD card inventory and status via 0x111050.
func (c *Client) GetHDCfg(ctx context.Context) (*HDCfg, error) {
	rf, err := c.doCommand(ctx, CmdGetHDCfg, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseHDCfg(rf.Payload)
}

// MakeKeyFrame forces an immediate I-frame on a 1-based channel (stream 0 = main 0x90100, stream >= 1 = sub 0x90101).
func (c *Client) MakeKeyFrame(ctx context.Context, channel, stream int) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: MakeKeyFrame invalid channel %d", channel)
	}
	cmd := CmdMakeKeyFrameMain
	if stream > 0 {
		cmd = CmdMakeKeyFrameSub
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	_, err := c.doCommand(ctx, cmd, req[:], cmdOptions{})
	return err
}
