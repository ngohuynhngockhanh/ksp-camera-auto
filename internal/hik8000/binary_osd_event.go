package hik8000

import (
	"context"
	"encoding/binary"
	"fmt"
	"math/bits"
)

// Wire command opcodes for Phase C (EZVIZ Watermark Logo Overlay).
// CmdGetPicCfgV30 (0x110010), CmdSetPicCfgV30 (0x110011), and PicCfgV30Size (0x7B0)
// are defined in frame.go and binary_cfg.go.
const (
	CmdGetLogoOverlay uint32 = 0x00113023 // NET_DVR_GET_LOGO_OVERLAYCFG (36B _INTER_LOGO_OVERLAYCFG_, ch=1)
	CmdSetLogoOverlay uint32 = 0x00113024 // NET_DVR_SET_LOGO_OVERLAYCFG (BE32(ch) + 36B)
)

// Wire sizes and dimensions verified against HCNetSDK v6.1.9.4
// (libHCGeneralCfgMgr.so:g_fConV30PicCfg & ConvertLogoOverlayConfig).
const (
	LogoOverlayCfgSize = 0x24 // 36 bytes (_INTER_LOGO_OVERLAYCFG_)

	PrivacyMaskMaxZones = 4   // MAX_SHELTERNUM
	picCoordMaxX        = 704 // 0x2C0 PAL coordinate grid width
	picCoordMaxY        = 576 // 0x240 PAL coordinate grid height

	MotionGridWireRows  = 64 // 0x260..0x55F = 64 rows × 12 bytes
	MotionGridWireCols  = 96 // 12 bytes × 8 bits per row (LSB-first)
	MotionGridRowBytes  = 12
	MotionGridEZVIZRows = 18 // Standard 22×18 EZVIZ/PAL motion detection grid height
	MotionGridEZVIZCols = 22 // Standard 22×18 EZVIZ/PAL motion detection grid width

	MotionSensitivityOff uint8 = 0xFF

	picMotionGridOffset      = 0x260 // 64 × 12B = 0x300 bytes (0x260..0x55F)
	picMotionSensOffset      = 0x560
	picMotionEnableOffset    = 0x561
	picMotionDisplayOffset   = 0x562
	picMotionHandleOffset    = 0x564 // BE32 dwHandleType
	picMotionAlarmOutOffset  = 0x568 // 12B bit-packed 96 alarm outputs (+ 4B pad -> 0x578)
	picMotionSchedOffset     = 0x578 // 7 × 8 × 4B = 0xE0 bytes (0x578..0x657, verified in g_fConV30PicCfg)
	picMotionRelRecordOffset = 0x658 // 8B bit-packed 64 record channels (0x658..0x65F)
	picEnableHideOffset      = 0x768 // BE32 dwEnableHide
	picShelterOffset         = 0x76C // 4 × 8B struShelter (0x76C..0x78B)
)

// Motion alarm exception linkage bitflags (NET_DVR_HANDLEEXCEPTION_V30.dwHandleType).
const (
	MotionHandleNone           uint32 = 0x0000
	MotionHandleMonitorWarning uint32 = 0x0001 // Alarm on monitor
	MotionHandleAudioWarning   uint32 = 0x0002 // Audio alarm / beep
	MotionHandleNotifyCenter   uint32 = 0x0004 // Upload / notify surveillance center (EZVIZ app push)
	MotionHandleAlarmOut       uint32 = 0x0008 // Trigger alarm output
	MotionHandleEmailJPEG      uint32 = 0x0010 // Capture JPEG & email
	MotionHandleWirelessSound  uint32 = 0x0020 // Wireless voice & light alarm
	MotionHandleEMap           uint32 = 0x0040 // Trigger e-map (observed on live EZVIZ: 0x46)
	MotionHandleUploadFTP      uint32 = 0x0200 // Capture JPEG & upload to FTP
)

// PrivacyMaskZone mirrors one 8-byte NET_DVR_SHELTER entry (0x76C + i*8, 704×576 space).
type PrivacyMaskZone struct {
	X      uint16
	Y      uint16
	Width  uint16
	Height uint16
}

// MotionSchedTime mirrors one 4-byte NET_DVR_SCHEDTIME guard-time slot inside MotionDetectCfg.
type MotionSchedTime struct {
	StartHour uint8
	StartMin  uint8
	StopHour  uint8
	StopMin   uint8
}

// MotionDetectCfg mirrors INTER_MOTION_V30 inside INTER_PICCFG_V30 (0x260..0x65F).
//
// Wire layout verified against libHCGeneralCfgMgr.so:g_fConV30PicCfg:
//
//	0x260..0x55F: byMotionScope[64][12] (LSB-first bit-packed: cell(r,c) = (b[r][c/8] >> (c%8)) & 1)
//	0x560:        byMotionSensitive (0..5, 0xFF=off)
//	0x561:        byEnableHandleMotion (0=Off, 1=On)
//	0x562:        byEnableDisplay (0=Off, 1=On)
//	0x564..0x567: BE32 dwHandleType (MotionHandle* bitmask)
//	0x568..0x573: byRelAlarmOut[12] (96-bit bitmask)
//	0x578..0x657: struAlarmTime[7][8] (7 days × 8 segments × 4B)
//	0x658..0x65F: byRelRecordChan[8] (64-bit bitmask: bit (ch-1) for 1-based channel ch)
type MotionDetectCfg struct {
	Grid          [MotionGridWireRows][MotionGridRowBytes]byte
	Sensitivity   uint8 // 0..5, or MotionSensitivityOff (0xFF)
	Enable        bool
	EnableDisplay bool
	HandleType    uint32
	RelAlarmOut   [12]byte
	Schedule      [7][8]MotionSchedTime
	RelRecordChan [8]byte
}

// GetMotionGrid unpacks the 22×18 EZVIZ/PAL motion detection grid (row 0..17, col 0..21)
// from the LSB-first bit-packed 64×12 wire matrix.
func (m *MotionDetectCfg) GetMotionGrid() [MotionGridEZVIZRows][MotionGridEZVIZCols]bool {
	var out [MotionGridEZVIZRows][MotionGridEZVIZCols]bool
	if m == nil {
		return out
	}
	for r := 0; r < MotionGridEZVIZRows; r++ {
		for c := 0; c < MotionGridEZVIZCols; c++ {
			out[r][c] = ((m.Grid[r][c>>3] >> uint(c&7)) & 1) != 0
		}
	}
	return out
}

// SetMotionGrid bit-packs a 22×18 motion detection grid (row 0..17, col 0..21) into
// the 64×12 wire matrix (clearing all bits outside the 22×18 region).
func (m *MotionDetectCfg) SetMotionGrid(grid [MotionGridEZVIZRows][MotionGridEZVIZCols]bool) {
	if m == nil {
		return
	}
	m.Grid = [MotionGridWireRows][MotionGridRowBytes]byte{}
	for r := 0; r < MotionGridEZVIZRows; r++ {
		for c := 0; c < MotionGridEZVIZCols; c++ {
			if grid[r][c] {
				m.Grid[r][c>>3] |= 1 << uint(c&7)
			}
		}
	}
}

// SetMotionFullScreen enables all 22×18 (396) EZVIZ grid cells when enabled is true,
// or clears the entire 64×12 wire motion grid when false.
func (m *MotionDetectCfg) SetMotionFullScreen(enabled bool) {
	if m == nil {
		return
	}
	m.Grid = [MotionGridWireRows][MotionGridRowBytes]byte{}
	if !enabled {
		return
	}
	for r := 0; r < MotionGridEZVIZRows; r++ {
		// 22 columns = bytes 0 (8 bits = 0xFF), 1 (8 bits = 0xFF), 2 (6 low bits = 0x3F).
		m.Grid[r][0] = 0xFF
		m.Grid[r][1] = 0xFF
		m.Grid[r][2] = 0x3F
	}
}

// MotionCellCount returns the total number of active bits across the 64×12 wire grid.
func (m *MotionDetectCfg) MotionCellCount() int {
	if m == nil {
		return 0
	}
	total := 0
	for r := 0; r < MotionGridWireRows; r++ {
		for b := 0; b < MotionGridRowBytes; b++ {
			total += bits.OnesCount8(m.Grid[r][b])
		}
	}
	return total
}

// SetSchedule24x7 sets all 7 days of the motion guard-time schedule to 00:00–24:00.
func (m *MotionDetectCfg) SetSchedule24x7() {
	if m == nil {
		return
	}
	for d := 0; d < 7; d++ {
		m.Schedule[d][0] = MotionSchedTime{StartHour: 0, StartMin: 0, StopHour: 24, StopMin: 0}
		for s := 1; s < 8; s++ {
			m.Schedule[d][s] = MotionSchedTime{}
		}
	}
}

// HasRelRecordChan reports whether 1-based channel (1..64) is triggered to record on motion.
func (m *MotionDetectCfg) HasRelRecordChan(channel int) bool {
	if m == nil || channel < 1 || channel > 64 {
		return false
	}
	idx := channel - 1
	return ((m.RelRecordChan[idx>>3] >> uint(idx&7)) & 1) != 0
}

// SetRelRecordChan enables or disables motion-triggered recording for 1-based channel (1..64).
func (m *MotionDetectCfg) SetRelRecordChan(channel int, enabled bool) {
	if m == nil || channel < 1 || channel > 64 {
		return
	}
	idx := channel - 1
	mask := byte(1 << uint(idx&7))
	if enabled {
		m.RelRecordChan[idx>>3] |= mask
	} else {
		m.RelRecordChan[idx>>3] &^= mask
	}
}

// PicCfgFull is a complete lossless RMW wrapper around INTER_PICCFG_V30 (1968B = 0x7B0,
// cmd 0x110010 / 0x110011) exposing Channel Name, Date/Time OSD, 4-Zone Privacy Mask,
// and 22×18 Motion Detection while preserving all untouched wire sections (struVILost,
// struHideAlarm, extended OSD color/angle fields, and reserved bytes) verbatim in Raw.
type PicCfgFull struct {
	// Channel name (0x004..0x023, 0x068..0x06F)
	ChanName     string
	VideoFormat  uint32 // read-only: 1=NTSC, 2=PAL
	ShowChanName bool
	NameTopLeftX uint16 // clamped 0..704
	NameTopLeftY uint16 // clamped 0..576

	// Motion detection (0x260..0x65F)
	Motion MotionDetectCfg

	// 4-Zone Privacy Mask (0x768..0x78B)
	EnableHide   bool
	PrivacyMasks [PrivacyMaskMaxZones]PrivacyMaskZone

	// Date/Time OSD (0x78C..0x79A)
	ShowOSD      bool
	OSDTopLeftX  uint16 // clamped 0..704
	OSDTopLeftY  uint16 // clamped 0..576
	OSDType      uint8  // 0=YYYY-MM-DD, 1=MM-DD-YYYY, 4=DD-MM-YYYY, ...
	DispWeek     bool
	OSDAttrib    uint8 // 1..4
	HourOSDType  uint8 // 0=24h, 1=12h
	FontSize     uint8 // 0=16, 1=32, 2=64, 3=48, 0xFF=Auto
	OSDColorType uint8 // 0=Auto, 1=Custom, 2=Outline
	Alignment    uint8 // 0=Adaptive, 1=Right, 2=Left

	// Lossless RMW backing buffer.
	Raw [PicCfgV30Size]byte
}

// GetMotionGrid delegates to cfg.Motion.GetMotionGrid().
func (cfg *PicCfgFull) GetMotionGrid() [MotionGridEZVIZRows][MotionGridEZVIZCols]bool {
	if cfg == nil {
		return [MotionGridEZVIZRows][MotionGridEZVIZCols]bool{}
	}
	return cfg.Motion.GetMotionGrid()
}

// SetMotionGrid delegates to cfg.Motion.SetMotionGrid(grid).
func (cfg *PicCfgFull) SetMotionGrid(grid [MotionGridEZVIZRows][MotionGridEZVIZCols]bool) {
	if cfg == nil {
		return
	}
	cfg.Motion.SetMotionGrid(grid)
}

// SetMotionFullScreen delegates to cfg.Motion.SetMotionFullScreen(enabled).
func (cfg *PicCfgFull) SetMotionFullScreen(enabled bool) {
	if cfg == nil {
		return
	}
	cfg.Motion.SetMotionFullScreen(enabled)
}

func parsePicCfgFull(b []byte) (*PicCfgFull, error) {
	if len(b) < PicCfgV30Size {
		return nil, fmt.Errorf("hik8000: PICCFG_V30 payload too short (%dB < %dB)", len(b), PicCfgV30Size)
	}
	cfg := &PicCfgFull{
		ChanName:     string(trimAtNUL(b[0x04:0x24])),
		VideoFormat:  binary.BigEndian.Uint32(b[0x24:0x28]),
		ShowChanName: binary.BigEndian.Uint32(b[0x68:0x6C]) != 0,
		NameTopLeftX: binary.BigEndian.Uint16(b[0x6C:0x6E]),
		NameTopLeftY: binary.BigEndian.Uint16(b[0x6E:0x70]),

		EnableHide: binary.BigEndian.Uint32(b[picEnableHideOffset:picEnableHideOffset+4]) != 0,

		ShowOSD:      binary.BigEndian.Uint32(b[0x78C:0x790]) != 0,
		OSDTopLeftX:  binary.BigEndian.Uint16(b[0x790:0x792]),
		OSDTopLeftY:  binary.BigEndian.Uint16(b[0x792:0x794]),
		OSDType:      b[0x794],
		DispWeek:     b[0x795] != 0,
		OSDAttrib:    b[0x796],
		HourOSDType:  b[0x797],
		FontSize:     b[0x798],
		OSDColorType: b[0x799],
		Alignment:    b[0x79A],
	}

	// Motion detection (0x260..0x65F).
	for r := 0; r < MotionGridWireRows; r++ {
		rowOff := picMotionGridOffset + r*MotionGridRowBytes
		copy(cfg.Motion.Grid[r][:], b[rowOff:rowOff+MotionGridRowBytes])
	}
	cfg.Motion.Sensitivity = b[picMotionSensOffset]
	cfg.Motion.Enable = b[picMotionEnableOffset] != 0
	cfg.Motion.EnableDisplay = b[picMotionDisplayOffset] != 0
	cfg.Motion.HandleType = binary.BigEndian.Uint32(b[picMotionHandleOffset : picMotionHandleOffset+4])
	copy(cfg.Motion.RelAlarmOut[:], b[picMotionAlarmOutOffset:picMotionAlarmOutOffset+12])
	for d := 0; d < 7; d++ {
		for s := 0; s < 8; s++ {
			off := picMotionSchedOffset + (d*8+s)*4
			cfg.Motion.Schedule[d][s] = MotionSchedTime{
				StartHour: b[off+0],
				StartMin:  b[off+1],
				StopHour:  b[off+2],
				StopMin:   b[off+3],
			}
		}
	}
	copy(cfg.Motion.RelRecordChan[:], b[picMotionRelRecordOffset:picMotionRelRecordOffset+8])

	// 4-Zone Privacy Mask (0x76C..0x78B).
	for i := 0; i < PrivacyMaskMaxZones; i++ {
		off := picShelterOffset + i*8
		cfg.PrivacyMasks[i] = PrivacyMaskZone{
			X:      binary.BigEndian.Uint16(b[off+0 : off+2]),
			Y:      binary.BigEndian.Uint16(b[off+2 : off+4]),
			Width:  binary.BigEndian.Uint16(b[off+4 : off+6]),
			Height: binary.BigEndian.Uint16(b[off+6 : off+8]),
		}
	}

	copy(cfg.Raw[:], b[:PicCfgV30Size])
	return cfg, nil
}

func marshalPicCfgFull(cfg *PicCfgFull) []byte {
	out := make([]byte, PicCfgV30Size)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint32(out[0x00:0x04], PicCfgV30Size)

	// Channel name (32B zero-padded).
	for i := 0x04; i < 0x24; i++ {
		out[i] = 0
	}
	copy(out[0x04:0x24], truncateBytes([]byte(cfg.ChanName), 32))
	if cfg.ShowChanName {
		binary.BigEndian.PutUint32(out[0x68:0x6C], 1)
	} else {
		binary.BigEndian.PutUint32(out[0x68:0x6C], 0)
	}
	binary.BigEndian.PutUint16(out[0x6C:0x6E], clampUint16(cfg.NameTopLeftX, picCoordMaxX))
	binary.BigEndian.PutUint16(out[0x6E:0x70], clampUint16(cfg.NameTopLeftY, picCoordMaxY))

	// Motion detection (0x260..0x65F).
	for r := 0; r < MotionGridWireRows; r++ {
		rowOff := picMotionGridOffset + r*MotionGridRowBytes
		copy(out[rowOff:rowOff+MotionGridRowBytes], cfg.Motion.Grid[r][:])
	}
	out[picMotionSensOffset] = cfg.Motion.Sensitivity
	if cfg.Motion.Enable {
		out[picMotionEnableOffset] = 1
	} else {
		out[picMotionEnableOffset] = 0
	}
	if cfg.Motion.EnableDisplay {
		out[picMotionDisplayOffset] = 1
	} else {
		out[picMotionDisplayOffset] = 0
	}
	binary.BigEndian.PutUint32(out[picMotionHandleOffset:picMotionHandleOffset+4], cfg.Motion.HandleType)
	copy(out[picMotionAlarmOutOffset:picMotionAlarmOutOffset+12], cfg.Motion.RelAlarmOut[:])
	for d := 0; d < 7; d++ {
		for s := 0; s < 8; s++ {
			off := picMotionSchedOffset + (d*8+s)*4
			seg := cfg.Motion.Schedule[d][s]
			out[off+0] = seg.StartHour
			out[off+1] = seg.StartMin
			out[off+2] = seg.StopHour
			out[off+3] = seg.StopMin
		}
	}
	copy(out[picMotionRelRecordOffset:picMotionRelRecordOffset+8], cfg.Motion.RelRecordChan[:])

	// 4-Zone Privacy Mask (0x768..0x78B), clamped to 704×576 per g_fConV30PicCfg.
	if cfg.EnableHide {
		binary.BigEndian.PutUint32(out[picEnableHideOffset:picEnableHideOffset+4], 1)
	} else {
		binary.BigEndian.PutUint32(out[picEnableHideOffset:picEnableHideOffset+4], 0)
	}
	for i := 0; i < PrivacyMaskMaxZones; i++ {
		z := cfg.PrivacyMasks[i]
		x := clampUint16(z.X, picCoordMaxX)
		y := clampUint16(z.Y, picCoordMaxY)
		w := z.Width
		if uint32(x)+uint32(w) > picCoordMaxX {
			w = picCoordMaxX - x
		}
		h := z.Height
		if uint32(y)+uint32(h) > picCoordMaxY {
			h = picCoordMaxY - y
		}
		off := picShelterOffset + i*8
		binary.BigEndian.PutUint16(out[off+0:off+2], x)
		binary.BigEndian.PutUint16(out[off+2:off+4], y)
		binary.BigEndian.PutUint16(out[off+4:off+6], w)
		binary.BigEndian.PutUint16(out[off+6:off+8], h)
	}

	// Date/Time OSD (0x78C..0x79A).
	if cfg.ShowOSD {
		binary.BigEndian.PutUint32(out[0x78C:0x790], 1)
	} else {
		binary.BigEndian.PutUint32(out[0x78C:0x790], 0)
	}
	binary.BigEndian.PutUint16(out[0x790:0x792], clampUint16(cfg.OSDTopLeftX, picCoordMaxX))
	binary.BigEndian.PutUint16(out[0x792:0x794], clampUint16(cfg.OSDTopLeftY, picCoordMaxY))
	out[0x794] = cfg.OSDType
	if cfg.DispWeek {
		out[0x795] = 1
	} else {
		out[0x795] = 0
	}
	out[0x796] = cfg.OSDAttrib
	out[0x797] = cfg.HourOSDType
	out[0x798] = cfg.FontSize
	out[0x799] = cfg.OSDColorType
	out[0x79A] = cfg.Alignment
	return out
}

// GetPicCfgFull reads full INTER_PICCFG_V30 (0x110010, 1968B, ch=1, forceEncrypt=false),
// parsing Channel Name, Date/Time OSD, 4-Zone Privacy Mask, and 22×18 Motion Detection.
func (c *Client) GetPicCfgFull(ctx context.Context, channel int) (*PicCfgFull, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetPicCfgFull invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetPicCfgV30, req[:], cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parsePicCfgFull(rf.Payload)
}

// SetPicCfgFull writes INTER_PICCFG_V30 (0x110011, BE32(ch) + 1968B, forceEncrypt=false),
// preserving all untouched wire bytes in cfg.Raw. Always start from GetPicCfgFull.
func (c *Client) SetPicCfgFull(ctx context.Context, channel int, cfg *PicCfgFull) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetPicCfgFull invalid channel %d", channel)
	}
	if cfg == nil {
		return fmt.Errorf("hik8000: SetPicCfgFull nil config")
	}
	body := marshalPicCfgFull(cfg)
	req := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	copy(req[4:], body)
	_, err := c.doCommand(ctx, CmdSetPicCfgV30, req, cmdOptions{})
	return err
}

// LogoOverlayCfg mirrors _INTER_LOGO_OVERLAYCFG_ (36B = 0x24, cmd 0x113023 / 0x113024).
//
// Wire layout verified against libHCGeneralCfgMgr.so:ConvertLogoOverlayConfig & ConfigIPCParam:
//
//	0x00..0x03: BE32 dwSize (0x24 = 36)
//	0x04:       byEnable (0=Off, 1=On)
//	0x05..0x07: byRes1[3] (preserved verbatim in Raw)
//	0x08..0x0B: BE32 dwCoordinateX
//	0x0C..0x0F: BE32 dwCoordinateY
//	0x10..0x11: BE16 wPicWidth
//	0x12..0x13: BE16 wPicHeight
//	0x14..0x23: byLogoName[16] (zero-padded 16B string)
type LogoOverlayCfg struct {
	Enable   bool
	X        uint32
	Y        uint32
	Width    uint16
	Height   uint16
	LogoName string
	Raw      [LogoOverlayCfgSize]byte
}

func parseLogoOverlayCfg(b []byte) (*LogoOverlayCfg, error) {
	if len(b) < LogoOverlayCfgSize {
		return nil, fmt.Errorf("hik8000: LOGO_OVERLAYCFG payload too short (%dB < %dB)", len(b), LogoOverlayCfgSize)
	}
	cfg := &LogoOverlayCfg{
		Enable:   b[0x04] != 0,
		X:        binary.BigEndian.Uint32(b[0x08:0x0C]),
		Y:        binary.BigEndian.Uint32(b[0x0C:0x10]),
		Width:    binary.BigEndian.Uint16(b[0x10:0x12]),
		Height:   binary.BigEndian.Uint16(b[0x12:0x14]),
		LogoName: string(trimAtNUL(b[0x14:0x24])),
	}
	copy(cfg.Raw[:], b[:LogoOverlayCfgSize])
	return cfg, nil
}

func marshalLogoOverlayCfg(cfg *LogoOverlayCfg) []byte {
	out := make([]byte, LogoOverlayCfgSize)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint32(out[0x00:0x04], LogoOverlayCfgSize)
	if cfg.Enable {
		out[0x04] = 1
	} else {
		out[0x04] = 0
	}
	binary.BigEndian.PutUint32(out[0x08:0x0C], cfg.X)
	binary.BigEndian.PutUint32(out[0x0C:0x10], cfg.Y)
	binary.BigEndian.PutUint16(out[0x10:0x12], cfg.Width)
	binary.BigEndian.PutUint16(out[0x12:0x14], cfg.Height)
	for i := 0x14; i < 0x24; i++ {
		out[i] = 0
	}
	copy(out[0x14:0x24], truncateBytes([]byte(cfg.LogoName), 16))
	return out
}

// GetLogoOverlayCfg reads EZVIZ watermark logo overlay config (0x113023, 36B, ch=1, forceEncrypt=false).
func (c *Client) GetLogoOverlayCfg(ctx context.Context, channel int) (*LogoOverlayCfg, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetLogoOverlayCfg invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetLogoOverlay, req[:], cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseLogoOverlayCfg(rf.Payload)
}

// SetLogoOverlayCfg writes EZVIZ watermark logo overlay config (0x113024, BE32(ch) + 36B,
// forceEncrypt=false), preserving reserved bytes in cfg.Raw.
func (c *Client) SetLogoOverlayCfg(ctx context.Context, channel int, cfg *LogoOverlayCfg) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetLogoOverlayCfg invalid channel %d", channel)
	}
	if cfg == nil {
		return fmt.Errorf("hik8000: SetLogoOverlayCfg nil config")
	}
	body := marshalLogoOverlayCfg(cfg)
	req := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	copy(req[4:], body)
	_, err := c.doCommand(ctx, CmdSetLogoOverlay, req, cmdOptions{})
	return err
}
