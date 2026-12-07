package hik8000

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
)

// Wire command opcodes for Phase A (Recording Schedule, Disk Quota, Live WorkState).
// CmdGetDeviceCfgV40/CmdSetDeviceCfgV40 and CmdGetHDCfg/CmdSetHDCfg are defined in frame.go.
const (
	CmdGetRecordCfgV30 uint32 = 0x00110020 // NET_DVR_GET_RECORDCFG_V30 (508B INTER_RECORD_V30, ch=1)
	CmdSetRecordCfgV30 uint32 = 0x00110021 // NET_DVR_SET_RECORDCFG_V30 (BE32(ch) + 508B)

	CmdGetDiskQuotaCfg uint32 = 0x00111161 // NET_DVR_GET_DISK_QUOTA_CFG (160B _INTER_DISK_QUOTA_CFG, ch=1)
	CmdSetDiskQuotaCfg uint32 = 0x00111162 // NET_DVR_SET_DISK_QUOTA_CFG (BE32(ch) + 160B)

	CmdGetWorkStateV30 uint32 = 0x00111070 // NET_DVR_GET_WORKSTATE_V30 (11704B INTER_WORKSTATE_V30, ch=0)
)

// Wire struct sizes verified against HCNetSDK v6.1.9.4
// (libHCPlayBack.so, libHCCoreDevCfg.so, libHCGeneralCfgMgr.so).
const (
	RecordCfgV30Size = 0x1FC  // 508 bytes (INTER_RECORD_V30)
	DeviceCfgV40Size = 0xB4   // 180 bytes (INTER_DEVICECFG_V40)
	HDCfgSize        = 0x1298 // 4760 bytes (INTER_HDCFG)
	DiskQuotaCfgSize = 0xA0   // 160 bytes (_INTER_DISK_QUOTA_CFG)
	WorkStateV30Size = 0x2DB8 // 11704 bytes (INTER_WORKSTATE_V30)

	diskQuotaEntrySize       = 0x30 // 48 bytes (_INTER_DISK_QUOTA)
	workStateMaxDisks        = 33   // MAX_DISKNUM_V30
	workStateMaxChannels     = 64   // MAX_CHANNUM_V30
	workStateDiskEntrySize   = 0x0C // 12 bytes (INTER_DISKSTATE)
	workStateChanOffset      = 0x190
	workStateChanEntrySize   = 0xAC // 172 bytes (INTER_CHANNELSTATE_V30)
	workStateMaxClientIPs    = 6    // MAX_LINK
	workStateClientIPEntrySz = 0x18 // 24 bytes (4B IPv4 + 16B IPv6 + 4B pad)
)

// RecordSchedType constants for RecordCfgV30.AllDay / Segments (host SDK semantics;
// RecordSchedTypeSmart=6 remaps to/from wire 9 per libHCPlayBack.so ConV30RecordCfg).
const (
	RecordSchedTypeContinuous     uint8 = 0  // 24/7 Timed / Continuous
	RecordSchedTypeMotion         uint8 = 1  // Motion detection
	RecordSchedTypeAlarm          uint8 = 2  // External alarm
	RecordSchedTypeMotionOrAlarm  uint8 = 3  // Motion | Alarm
	RecordSchedTypeMotionAndAlarm uint8 = 4  // Motion & Alarm
	RecordSchedTypeCommand        uint8 = 5  // Triggered by command
	RecordSchedTypeSmart          uint8 = 6  // Intelligent / Smart (wire value 0x09)
	RecordSchedTypeEZVIZEvent     uint8 = 13 // EZVIZ All-Event (Motion|Alarm|PIR|Wireless|CallHelp)
)

// PreRecordTime enum constants for RecordCfgV30.PreRecordTime (dwPreRecordTime @0x1E8).
const (
	PreRecordNone uint32 = 0
	PreRecord5s   uint32 = 1
	PreRecord10s  uint32 = 2
	PreRecord15s  uint32 = 3
	PreRecord20s  uint32 = 4
	PreRecord25s  uint32 = 5
	PreRecord30s  uint32 = 6
	PreRecordMax  uint32 = 7
)

// RecordDelay enum constants for RecordCfgV30.RecordDelay (dwRecordTime @0x1E4).
const (
	RecordDelay5s  uint32 = 0
	RecordDelay10s uint32 = 1
	RecordDelay30s uint32 = 2
	RecordDelay1m  uint32 = 3
	RecordDelay2m  uint32 = 4
	RecordDelay5m  uint32 = 5
	RecordDelay10m uint32 = 6
)

// RecordStreamType enum constants for RecordCfgV30.StreamType (byStreamType @0x1F2).
const (
	RecordStreamMain       uint8 = 0
	RecordStreamSub        uint8 = 1
	RecordStreamMainAndSub uint8 = 2
	RecordStreamThird      uint8 = 3
)

// HDAttr enum constants for NET_DVR_SINGLE_HD.byHDAttr (@entry+0x10).
const (
	HDAttrReadWrite  uint8 = 0
	HDAttrRedundancy uint8 = 1
	HDAttrReadOnly   uint8 = 2
	HDAttrBackup     uint8 = 3
	HDAttrNotRW      uint8 = 4
)

// DiskQuotaType enum constants for NET_DVR_DISK_QUOTA.byQuotaType.
const (
	DiskQuotaByCapacity uint8 = 1
	DiskQuotaByRatio    uint8 = 2
	DiskQuotaByTime     uint8 = 3
)

// RecordDayCfg mirrors NET_DVR_RECORDDAY (4B wire: BE16 wAllDayRecord, byte byRecordType, byte res).
type RecordDayCfg struct {
	AllDayRecord bool
	RecordType   uint8 // Host enum (6=Smart automatically maps <-> 9 on wire)
}

// RecordSchedSegment mirrors NET_DVR_RECORDSCHED (8B wire: 4B time, byte byRecordType, 3B res).
type RecordSchedSegment struct {
	StartHour  uint8
	StartMin   uint8
	StopHour   uint8
	StopMin    uint8
	RecordType uint8 // Host enum (6=Smart automatically maps <-> 9 on wire)
}

// RecordCfgV30 mirrors INTER_RECORD_V30 (0x1FC = 508 bytes, cmd 0x110020 / 0x110021).
//
// Wire offsets verified against libHCPlayBack.so:ConV30RecordCfg:
//
//	0x000..0x003: BE32 dwSize (0x1FC = 508)
//	0x004..0x007: BE32 dwRecord (0=Off, 1=On)
//	0x008..0x023: struRecAllDay[7] (7 × 4B: +0 BE16 wAllDayRecord, +2 byRecordType, +3 res)
//	0x024..0x1E3: struRecordSched[7][8] (56 × 8B: +0..3 StartH/StartM/StopH/StopM, +4 byRecordType, +5..7 res)
//	0x1E4..0x1E7: BE32 dwRecordTime (post-record delay: 0=5s..6=10m)
//	0x1E8..0x1EB: BE32 dwPreRecordTime (0=No, 1=5s..6=30s, 7=Max)
//	0x1EC..0x1EF: BE32 dwRecorderDuration (days, 0=unlimited)
//	0x1F0:        byRedundancyRec
//	0x1F1:        byAudioRec
//	0x1F2:        byStreamType (0=Main, 1=Sub, 2=Main&Sub, 3=Stream3)
//	0x1F3:        byPassbackRecord
//	0x1F4..0x1F5: BE16 wLockDuration
//	0x1F6:        byRecordBackup
//	0x1F7:        bySVCLevel
//	0x1F8:        byRecordManage
//	0x1F9:        byExtraSaveAudio
//	0x1FA:        byIntelligentRecord
//	0x1FB:        byReserve
type RecordCfgV30 struct {
	RecordEnabled     bool
	AllDay            [7]RecordDayCfg
	Segments          [7][8]RecordSchedSegment
	RecordDelay       uint32
	PreRecordTime     uint32
	RecordDuration    uint32
	RedundancyRec     bool
	AudioRec          bool
	StreamType        uint8
	PassbackRecord    uint8
	LockDuration      uint16
	RecordBackup      uint8
	SVCLevel          uint8
	RecordManage      uint8
	ExtraSaveAudio    uint8
	IntelligentRecord uint8
	Raw               [RecordCfgV30Size]byte
}

func recordTypeWireToHost(v uint8) uint8 {
	if v == 0x09 {
		return RecordSchedTypeSmart
	}
	return v
}

func recordTypeHostToWire(v uint8) uint8 {
	if v == RecordSchedTypeSmart {
		return 0x09
	}
	return v
}

func parseRecordCfgV30(b []byte) (*RecordCfgV30, error) {
	if len(b) < RecordCfgV30Size {
		return nil, fmt.Errorf("hik8000: RECORDCFG_V30 payload too short (%dB < %dB)", len(b), RecordCfgV30Size)
	}
	cfg := &RecordCfgV30{
		RecordEnabled:     binary.BigEndian.Uint32(b[0x04:0x08]) != 0,
		RecordDelay:       binary.BigEndian.Uint32(b[0x1E4:0x1E8]),
		PreRecordTime:     binary.BigEndian.Uint32(b[0x1E8:0x1EC]),
		RecordDuration:    binary.BigEndian.Uint32(b[0x1EC:0x1F0]),
		RedundancyRec:     b[0x1F0] != 0,
		AudioRec:          b[0x1F1] != 0,
		StreamType:        b[0x1F2],
		PassbackRecord:    b[0x1F3],
		LockDuration:      binary.BigEndian.Uint16(b[0x1F4:0x1F6]),
		RecordBackup:      b[0x1F6],
		SVCLevel:          b[0x1F7],
		RecordManage:      b[0x1F8],
		ExtraSaveAudio:    b[0x1F9],
		IntelligentRecord: b[0x1FA],
	}
	for d := 0; d < 7; d++ {
		allOff := 0x08 + d*4
		cfg.AllDay[d] = RecordDayCfg{
			AllDayRecord: binary.BigEndian.Uint16(b[allOff:allOff+2]) != 0,
			RecordType:   recordTypeWireToHost(b[allOff+2]),
		}
		for s := 0; s < 8; s++ {
			segOff := 0x24 + (d*8+s)*8
			cfg.Segments[d][s] = RecordSchedSegment{
				StartHour:  b[segOff+0],
				StartMin:   b[segOff+1],
				StopHour:   b[segOff+2],
				StopMin:    b[segOff+3],
				RecordType: recordTypeWireToHost(b[segOff+4]),
			}
		}
	}
	copy(cfg.Raw[:], b[:RecordCfgV30Size])
	return cfg, nil
}

func marshalRecordCfgV30(cfg *RecordCfgV30) []byte {
	out := make([]byte, RecordCfgV30Size)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint32(out[0x00:0x04], RecordCfgV30Size)
	if cfg.RecordEnabled {
		binary.BigEndian.PutUint32(out[0x04:0x08], 1)
	} else {
		binary.BigEndian.PutUint32(out[0x04:0x08], 0)
	}
	for d := 0; d < 7; d++ {
		allOff := 0x08 + d*4
		if cfg.AllDay[d].AllDayRecord {
			binary.BigEndian.PutUint16(out[allOff:allOff+2], 1)
		} else {
			binary.BigEndian.PutUint16(out[allOff:allOff+2], 0)
		}
		out[allOff+2] = recordTypeHostToWire(cfg.AllDay[d].RecordType)
		for s := 0; s < 8; s++ {
			segOff := 0x24 + (d*8+s)*8
			seg := cfg.Segments[d][s]
			out[segOff+0] = seg.StartHour
			out[segOff+1] = seg.StartMin
			out[segOff+2] = seg.StopHour
			out[segOff+3] = seg.StopMin
			out[segOff+4] = recordTypeHostToWire(seg.RecordType)
		}
	}
	binary.BigEndian.PutUint32(out[0x1E4:0x1E8], cfg.RecordDelay)
	binary.BigEndian.PutUint32(out[0x1E8:0x1EC], cfg.PreRecordTime)
	binary.BigEndian.PutUint32(out[0x1EC:0x1F0], cfg.RecordDuration)
	if cfg.RedundancyRec {
		out[0x1F0] = 1
	} else {
		out[0x1F0] = 0
	}
	if cfg.AudioRec {
		out[0x1F1] = 1
	} else {
		out[0x1F1] = 0
	}
	out[0x1F2] = cfg.StreamType
	out[0x1F3] = cfg.PassbackRecord
	binary.BigEndian.PutUint16(out[0x1F4:0x1F6], cfg.LockDuration)
	out[0x1F6] = cfg.RecordBackup
	out[0x1F7] = cfg.SVCLevel
	out[0x1F8] = cfg.RecordManage
	out[0x1F9] = cfg.ExtraSaveAudio
	out[0x1FA] = cfg.IntelligentRecord
	return out
}

// SetMode24x7Continuous configures all 7 days for 24/7 continuous (timed) SD recording.
func (cfg *RecordCfgV30) SetMode24x7Continuous() {
	if cfg == nil {
		return
	}
	cfg.RecordEnabled = true
	for d := 0; d < 7; d++ {
		cfg.AllDay[d] = RecordDayCfg{
			AllDayRecord: true,
			RecordType:   RecordSchedTypeContinuous,
		}
		cfg.Segments[d][0] = RecordSchedSegment{
			StartHour:  0,
			StartMin:   0,
			StopHour:   24,
			StopMin:    0,
			RecordType: RecordSchedTypeContinuous,
		}
		for s := 1; s < 8; s++ {
			cfg.Segments[d][s] = RecordSchedSegment{}
		}
	}
}

// SetModeEventOnly configures all 7 days for 24/7 EZVIZ event/motion-only recording
// (matching factory EZVIZ schedule: allDay=false, seg[0]=00:00-24:00 type=13).
func (cfg *RecordCfgV30) SetModeEventOnly() {
	if cfg == nil {
		return
	}
	cfg.RecordEnabled = true
	for d := 0; d < 7; d++ {
		cfg.AllDay[d] = RecordDayCfg{
			AllDayRecord: false,
			RecordType:   RecordSchedTypeEZVIZEvent,
		}
		cfg.Segments[d][0] = RecordSchedSegment{
			StartHour:  0,
			StartMin:   0,
			StopHour:   24,
			StopMin:    0,
			RecordType: RecordSchedTypeEZVIZEvent,
		}
		for s := 1; s < 8; s++ {
			cfg.Segments[d][s] = RecordSchedSegment{}
		}
	}
}

// SetModeOff disables scheduled recording across all 7 days.
func (cfg *RecordCfgV30) SetModeOff() {
	if cfg == nil {
		return
	}
	cfg.RecordEnabled = false
	for d := 0; d < 7; d++ {
		cfg.AllDay[d] = RecordDayCfg{}
		for s := 0; s < 8; s++ {
			cfg.Segments[d][s] = RecordSchedSegment{}
		}
	}
}

// RecordMode returns a concise summary of the active schedule mode:
// "off", "continuous", "event", "motion", or "custom".
func (cfg *RecordCfgV30) RecordMode() string {
	if cfg == nil || !cfg.RecordEnabled {
		return "off"
	}
	allContinuous := true
	allEvent := true
	allMotion := true
	for d := 0; d < 7; d++ {
		dayType, fullDay := cfg.effectiveFullDayType(d)
		if !fullDay {
			return "custom"
		}
		if dayType != RecordSchedTypeContinuous {
			allContinuous = false
		}
		if dayType != RecordSchedTypeEZVIZEvent {
			allEvent = false
		}
		if dayType != RecordSchedTypeMotion {
			allMotion = false
		}
	}
	switch {
	case allContinuous:
		return "continuous"
	case allEvent:
		return "event"
	case allMotion:
		return "motion"
	default:
		return "custom"
	}
}

func (cfg *RecordCfgV30) effectiveFullDayType(day int) (uint8, bool) {
	if cfg.AllDay[day].AllDayRecord {
		return cfg.AllDay[day].RecordType, true
	}
	seg0 := cfg.Segments[day][0]
	if seg0.StartHour == 0 && seg0.StartMin == 0 && seg0.StopHour == 24 && seg0.StopMin == 0 {
		for s := 1; s < 8; s++ {
			seg := cfg.Segments[day][s]
			if seg.StartHour != 0 || seg.StartMin != 0 || seg.StopHour != 0 || seg.StopMin != 0 {
				return 0, false
			}
		}
		return seg0.RecordType, true
	}
	return 0, false
}

// GetRecordCfgV30 reads INTER_RECORD_V30 (0x110020, 508B, ch=1, forceEncrypt=false).
func (c *Client) GetRecordCfgV30(ctx context.Context, channel int) (*RecordCfgV30, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetRecordCfgV30 invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetRecordCfgV30, req[:], cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseRecordCfgV30(rf.Payload)
}

// SetRecordCfgV30 writes INTER_RECORD_V30 (0x110021, BE32(ch) + 508B, forceEncrypt=false),
// preserving all untouched/reserved bytes in cfg.Raw. Always start from GetRecordCfgV30.
func (c *Client) SetRecordCfgV30(ctx context.Context, channel int, cfg *RecordCfgV30) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetRecordCfgV30 invalid channel %d", channel)
	}
	if cfg == nil {
		return fmt.Errorf("hik8000: SetRecordCfgV30 nil config")
	}
	body := marshalRecordCfgV30(cfg)
	req := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	copy(req[4:], body)
	_, err := c.doCommand(ctx, CmdSetRecordCfgV30, req, cmdOptions{})
	return err
}

// DeviceCfgV40Full pairs DeviceCfgV40 with its exact 180-byte raw wire buffer
// (INTER_DEVICECFG_V40, 0xB4 bytes) for lossless read-modify-write via CmdSetDeviceCfgV40.
//
// Writable wire offsets verified against libHCCoreDevCfg.so:g_fConDeviceV40Stru:
//
//	0x00..0x03: BE32 dwSize (0xB4 = 180)
//	0x04..0x23: sDVRName[32] (zero-padded 32B device name)
//	0x24..0x27: BE32 dwDVRID (preserved verbatim in Raw)
//	0x28..0x2B: BE32 dwRecycleRecord (0=stop when full, 1=overwrite when full)
//	0x2C..0xB3: read-only serial/version/capability bytes (preserved verbatim in Raw)
type DeviceCfgV40Full struct {
	DeviceCfgV40
	Raw [DeviceCfgV40Size]byte
}

// DeviceCfgV40Update selects which writable fields to update in an atomic lossless RMW.
type DeviceCfgV40Update struct {
	DeviceName    *string
	RecycleRecord *bool
}

func parseDeviceCfgV40Full(b []byte) (*DeviceCfgV40Full, error) {
	if len(b) < DeviceCfgV40Size {
		return nil, fmt.Errorf("hik8000: DEVICECFG_V40 payload too short (%dB < %dB)", len(b), DeviceCfgV40Size)
	}
	parsed, err := parseDeviceCfgV40(b)
	if err != nil {
		return nil, err
	}
	full := &DeviceCfgV40Full{DeviceCfgV40: *parsed}
	copy(full.Raw[:], b[:DeviceCfgV40Size])
	return full, nil
}

func marshalDeviceCfgV40Full(cfg *DeviceCfgV40Full) []byte {
	out := make([]byte, DeviceCfgV40Size)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint32(out[0x00:0x04], DeviceCfgV40Size)
	for i := 0x04; i < 0x24; i++ {
		out[i] = 0
	}
	copy(out[0x04:0x24], truncateBytes([]byte(cfg.DeviceName), 32))
	binary.BigEndian.PutUint32(out[0x28:0x2C], cfg.RecycleRecord)
	return out
}

// GetDeviceCfgV40Full fetches the full 180-byte INTER_DEVICECFG_V40 (0x1110C2, ch=0,
// forceEncrypt=false), retaining Raw for lossless RMW.
func (c *Client) GetDeviceCfgV40Full(ctx context.Context) (*DeviceCfgV40Full, error) {
	rf, err := c.doCommand(ctx, CmdGetDeviceCfgV40, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseDeviceCfgV40Full(rf.Payload)
}

// SetDeviceCfgV40Full writes a previously fetched 180-byte INTER_DEVICECFG_V40 back
// via CmdSetDeviceCfgV40 (0x1110C3, ch=0, forceEncrypt=false), updating only DeviceName
// ([0x04:0x24]) and RecycleRecord ([0x28:0x2C]) on top of cfg.Raw.
func (c *Client) SetDeviceCfgV40Full(ctx context.Context, cfg *DeviceCfgV40Full) error {
	if cfg == nil {
		return fmt.Errorf("hik8000: SetDeviceCfgV40Full nil config")
	}
	body := marshalDeviceCfgV40Full(cfg)
	_, err := c.doCommand(ctx, CmdSetDeviceCfgV40, body, cmdOptions{})
	return err
}

// SetDeviceCfgV40 performs an atomic lossless read-modify-write on 180B INTER_DEVICECFG_V40
// (0x1110C2 -> 0x1110C3, ch=0, forceEncrypt=false), updating DeviceName and/or RecycleRecord.
func (c *Client) SetDeviceCfgV40(ctx context.Context, upd DeviceCfgV40Update) error {
	cfg, err := c.GetDeviceCfgV40Full(ctx)
	if err != nil {
		return err
	}
	if upd.DeviceName != nil {
		cfg.DeviceName = *upd.DeviceName
	}
	if upd.RecycleRecord != nil {
		if *upd.RecycleRecord {
			cfg.RecycleRecord = 1
		} else {
			cfg.RecycleRecord = 0
		}
	}
	return c.SetDeviceCfgV40Full(ctx, cfg)
}

// HDCfgFull pairs HDCfg with its exact 4760-byte raw wire buffer (INTER_HDCFG, 0x1298B)
// for lossless read-modify-write via CmdSetHDCfg (0x111051).
//
// Per-entry writable offsets (entry i at 0x08 + i*0x90, verified in libHCPlayBack.so:g_fConHDcfg):
//
//	+0x00..+0x03: BE32 dwHDNo
//	+0x10:        byHDAttr (0=ReadWrite, 1=Redundancy, 2=ReadOnly, 3=Backup, 4=NotRW)
//	+0x14..+0x17: BE32 dwHdGroup
//	+0x18:        byRecycling (0=no reuse, 1=reuse/overwrite)
//	+0x1A:        byFormatType
type HDCfgFull struct {
	HDCfg
	Raw [HDCfgSize]byte
}

// HDCfgUpdate targets one disk by HDNo for lossless RMW via SetHDCfg.
type HDCfgUpdate struct {
	HDNo      uint32
	Attr      *uint8 // 0=ReadWrite, 1=Redundancy, 2=ReadOnly, 3=Backup, 4=NotRW
	Recycling *bool  // true=overwrite/reuse, false=no reuse
}

func parseHDCfgFull(b []byte) (*HDCfgFull, error) {
	if len(b) < HDCfgSize {
		return nil, fmt.Errorf("hik8000: HDCFG payload too short (%dB < %dB)", len(b), HDCfgSize)
	}
	parsed, err := parseHDCfg(b)
	if err != nil {
		return nil, err
	}
	full := &HDCfgFull{HDCfg: *parsed}
	copy(full.Raw[:], b[:HDCfgSize])
	return full, nil
}

func marshalHDCfgFull(cfg *HDCfgFull) []byte {
	out := make([]byte, HDCfgSize)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint32(out[0x00:0x04], HDCfgSize)
	n := len(cfg.Disks)
	if n > hdMaxEntries {
		n = hdMaxEntries
	}
	for i := 0; i < n; i++ {
		e := out[hdCfgMinHeader+i*hdEntrySize : hdCfgMinHeader+(i+1)*hdEntrySize]
		d := cfg.Disks[i]
		e[0x10] = d.Attr
		binary.BigEndian.PutUint32(e[0x14:0x18], d.HDGroup)
		e[0x18] = d.Recycling
		e[0x1A] = d.FormatType
	}
	return out
}

// GetHDCfgFull reads full 4760B INTER_HDCFG (0x111050, ch=0, forceEncrypt=false),
// retaining Raw for lossless RMW.
func (c *Client) GetHDCfgFull(ctx context.Context) (*HDCfgFull, error) {
	rf, err := c.doCommand(ctx, CmdGetHDCfg, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseHDCfgFull(rf.Payload)
}

// SetHDCfgFull writes a previously fetched 4760B INTER_HDCFG via CmdSetHDCfg
// (0x111051, ch=0, forceEncrypt=false), preserving all read-only/reserved bytes in cfg.Raw.
func (c *Client) SetHDCfgFull(ctx context.Context, cfg *HDCfgFull) error {
	if cfg == nil {
		return fmt.Errorf("hik8000: SetHDCfgFull nil config")
	}
	body := marshalHDCfgFull(cfg)
	_, err := c.doCommand(ctx, CmdSetHDCfg, body, cmdOptions{})
	return err
}

// SetHDCfg performs an atomic lossless read-modify-write on 4760B INTER_HDCFG
// (0x111050 -> 0x111051, ch=0, forceEncrypt=false), updating the specified HDNo's
// Attr (0=ReadWrite, 1=Redundancy, 2=ReadOnly) and/or Recycling flag.
func (c *Client) SetHDCfg(ctx context.Context, upd HDCfgUpdate) error {
	if upd.Attr != nil && *upd.Attr > HDAttrNotRW {
		return fmt.Errorf("hik8000: SetHDCfg invalid HDAttr %d", *upd.Attr)
	}
	cfg, err := c.GetHDCfgFull(ctx)
	if err != nil {
		return err
	}
	found := false
	for i := range cfg.Disks {
		if cfg.Disks[i].HDNo == upd.HDNo {
			if upd.Attr != nil {
				cfg.Disks[i].Attr = *upd.Attr
			}
			if upd.Recycling != nil {
				if *upd.Recycling {
					cfg.Disks[i].Recycling = 1
				} else {
					cfg.Disks[i].Recycling = 0
				}
			}
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("hik8000: SetHDCfg disk %d not found (count=%d)", upd.HDNo, len(cfg.Disks))
	}
	return c.SetHDCfgFull(ctx, cfg)
}

// DiskQuota mirrors one 48-byte (0x30) _INTER_DISK_QUOTA entry inside DiskQuotaCfg.
//
// Offsets verified against libHCPlayBack.so:DiskQuotaConvert:
//
//	+0x00:        byQuotaType (1=Capacity, 2=Ratio, 3=Time)
//	+0x01..+0x05: byRes1[5]
//	+0x06..+0x07: BE16 wStoragePeriod (days)
//	+0x08..+0x0B: BE32 dwHCapacity (MB high 32)
//	+0x0C..+0x0F: BE32 dwLCapacity (MB low 32)
//	+0x10..+0x13: BE32 dwHUsedSpace (MB high 32)
//	+0x14..+0x17: BE32 dwLUsedSpace (MB low 32)
//	+0x18:        byQuotaRatio (0..100%)
//	+0x19..+0x2F: byRes2[23] (21B + 2B align pad)
type DiskQuota struct {
	QuotaType     uint8
	StoragePeriod uint16
	HCapacity     uint32
	LCapacity     uint32
	HUsedSpace    uint32
	LUsedSpace    uint32
	QuotaRatio    uint8
}

// CapacityMB returns the combined 64-bit allocated capacity in MB.
func (q DiskQuota) CapacityMB() uint64 {
	return (uint64(q.HCapacity) << 32) | uint64(q.LCapacity)
}

// UsedSpaceMB returns the combined 64-bit used space in MB.
func (q DiskQuota) UsedSpaceMB() uint64 {
	return (uint64(q.HUsedSpace) << 32) | uint64(q.LUsedSpace)
}

// DiskQuotaCfg mirrors _INTER_DISK_QUOTA_CFG (0xA0 = 160 bytes, cmd 0x111161 / 0x111162).
//
// Offsets verified against libHCPlayBack.so:DiskQuotaCfgConvert:
//
//	0x00..0x03: BE32 dwSize (0xA0 = 160)
//	0x04..0x33: struPicQuota (48B)
//	0x34..0x63: struRecordQuota (48B)
//	0x64..0x93: struAddInfoQuota (48B)
//	0x94..0x9F: byRes[12]
type DiskQuotaCfg struct {
	PicQuota     DiskQuota
	RecordQuota  DiskQuota
	AddInfoQuota DiskQuota
	Raw          [DiskQuotaCfgSize]byte
}

// QuotaType returns the active quota mode (preferring RecordQuota.QuotaType,
// falling back to PicQuota.QuotaType if zero).
func (cfg *DiskQuotaCfg) QuotaType() uint8 {
	if cfg == nil {
		return 0
	}
	if cfg.RecordQuota.QuotaType != 0 {
		return cfg.RecordQuota.QuotaType
	}
	return cfg.PicQuota.QuotaType
}

// PicQuotaRatio returns the picture quota percentage (0..100).
func (cfg *DiskQuotaCfg) PicQuotaRatio() uint8 {
	if cfg == nil {
		return 0
	}
	return cfg.PicQuota.QuotaRatio
}

// RecordQuotaRatio returns the recording quota percentage (0..100).
func (cfg *DiskQuotaCfg) RecordQuotaRatio() uint8 {
	if cfg == nil {
		return 0
	}
	return cfg.RecordQuota.QuotaRatio
}

// SetQuotaRatio configures ratio-based SD quota (QuotaType = DiskQuotaByRatio = 2)
// with the given picture and recording percentages (must sum to <= 100).
func (cfg *DiskQuotaCfg) SetQuotaRatio(picPct, recPct uint8) error {
	if cfg == nil {
		return fmt.Errorf("hik8000: SetQuotaRatio nil config")
	}
	if int(picPct)+int(recPct) > 100 {
		return fmt.Errorf("hik8000: SetQuotaRatio invalid sum %d + %d > 100", picPct, recPct)
	}
	cfg.PicQuota.QuotaType = DiskQuotaByRatio
	cfg.PicQuota.QuotaRatio = picPct
	cfg.RecordQuota.QuotaType = DiskQuotaByRatio
	cfg.RecordQuota.QuotaRatio = recPct
	return nil
}

func parseDiskQuota(b []byte) DiskQuota {
	return DiskQuota{
		QuotaType:     b[0x00],
		StoragePeriod: binary.BigEndian.Uint16(b[0x06:0x08]),
		HCapacity:     binary.BigEndian.Uint32(b[0x08:0x0C]),
		LCapacity:     binary.BigEndian.Uint32(b[0x0C:0x10]),
		HUsedSpace:    binary.BigEndian.Uint32(b[0x10:0x14]),
		LUsedSpace:    binary.BigEndian.Uint32(b[0x14:0x18]),
		QuotaRatio:    b[0x18],
	}
}

func writeDiskQuota(dst []byte, q DiskQuota) {
	dst[0x00] = q.QuotaType
	binary.BigEndian.PutUint16(dst[0x06:0x08], q.StoragePeriod)
	binary.BigEndian.PutUint32(dst[0x08:0x0C], q.HCapacity)
	binary.BigEndian.PutUint32(dst[0x0C:0x10], q.LCapacity)
	binary.BigEndian.PutUint32(dst[0x10:0x14], q.HUsedSpace)
	binary.BigEndian.PutUint32(dst[0x14:0x18], q.LUsedSpace)
	dst[0x18] = q.QuotaRatio
}

func parseDiskQuotaCfg(b []byte) (*DiskQuotaCfg, error) {
	if len(b) < DiskQuotaCfgSize {
		return nil, fmt.Errorf("hik8000: DISK_QUOTA_CFG payload too short (%dB < %dB)", len(b), DiskQuotaCfgSize)
	}
	cfg := &DiskQuotaCfg{
		PicQuota:     parseDiskQuota(b[0x04 : 0x04+diskQuotaEntrySize]),
		RecordQuota:  parseDiskQuota(b[0x34 : 0x34+diskQuotaEntrySize]),
		AddInfoQuota: parseDiskQuota(b[0x64 : 0x64+diskQuotaEntrySize]),
	}
	copy(cfg.Raw[:], b[:DiskQuotaCfgSize])
	return cfg, nil
}

func marshalDiskQuotaCfg(cfg *DiskQuotaCfg) []byte {
	out := make([]byte, DiskQuotaCfgSize)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint32(out[0x00:0x04], DiskQuotaCfgSize)
	writeDiskQuota(out[0x04:0x04+diskQuotaEntrySize], cfg.PicQuota)
	writeDiskQuota(out[0x34:0x34+diskQuotaEntrySize], cfg.RecordQuota)
	writeDiskQuota(out[0x64:0x64+diskQuotaEntrySize], cfg.AddInfoQuota)
	return out
}

// GetDiskQuotaCfg reads _INTER_DISK_QUOTA_CFG (0x111161, 160B, ch=1, forceEncrypt=false).
func (c *Client) GetDiskQuotaCfg(ctx context.Context, channel int) (*DiskQuotaCfg, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetDiskQuotaCfg invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetDiskQuotaCfg, req[:], cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseDiskQuotaCfg(rf.Payload)
}

// SetDiskQuotaCfg writes _INTER_DISK_QUOTA_CFG (0x111162, BE32(ch) + 160B, forceEncrypt=false),
// preserving untouched bytes in cfg.Raw. Always start from GetDiskQuotaCfg.
func (c *Client) SetDiskQuotaCfg(ctx context.Context, channel int, cfg *DiskQuotaCfg) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetDiskQuotaCfg invalid channel %d", channel)
	}
	if cfg == nil {
		return fmt.Errorf("hik8000: SetDiskQuotaCfg nil config")
	}
	body := marshalDiskQuotaCfg(cfg)
	req := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	copy(req[4:], body)
	_, err := c.doCommand(ctx, CmdSetDiskQuotaCfg, req, cmdOptions{})
	return err
}

// DiskWorkState mirrors one 12-byte INTER_DISKSTATE entry inside WorkStateV30.
type DiskWorkState struct {
	VolumeMB    uint32 // dwVolume (MB)
	FreeSpaceMB uint32 // dwFreeSpace (MB)
	Status      uint32 // 0=active, 1=sleep, 2=abnormal, 3=sleep error, 4=unformatted, 5=net offline, 6=formatting, 7=full, 8=other
}

// ChannelWorkState mirrors one 172-byte (0xAC) INTER_CHANNELSTATE_V30 entry inside WorkStateV30.
type ChannelWorkState struct {
	RecordStatic   uint8    // 0=not recording, 1=recording
	SignalStatic   uint8    // 0=normal, 1=signal lost
	HardwareStatic uint8    // 0=normal, 1=abnormal
	BitRate        uint32   // live stream bitrate (bps)
	ClientLinks    uint32   // connected client count (dwLinkNum)
	ClientIPs      []string // non-empty connected client IPs (up to 6)
	IPLinkNum      uint32   // connected IP channel links
	ExceedMaxLink  bool     // true if >6 links
	AllBitRate     uint32   // aggregate bitrate
	ChannelNo      uint32   // channel number (0xFFFFFFFF if invalid)
}

// Recording reports whether the channel is actively writing to storage.
func (cs ChannelWorkState) Recording() bool {
	return cs.RecordStatic != 0
}

// WorkStateV30 mirrors INTER_WORKSTATE_V30 (0x2DB8 = 11704 bytes, read-only cmd 0x111070).
//
// Wire offsets verified against libHCGeneralCfgMgr.so:g_fConV30WorkStateCfg
// (note: no dwSize header; starts directly with BE32 dwDeviceStatic):
//
//	0x0000..0x0003: BE32 dwDeviceStatic (0=normal, 1=CPU>85%, 2=hardware error)
//	0x0004..0x018F: struHardDiskStatic[33] (33 × 12B: Volume, FreeSpace, Status)
//	0x0190..0x2C8F: struChanStatic[64] (64 × 0xAC=172B: +0 rec, +1 sig, +2 hw, +4 bitRate, +8 linkNum, +0x0C..0x9B 6×24B IP, +0x9C ipLinkNum, +0xA0 exceed, +0xA4 allBitRate, +0xA8 chanNo)
//	0x2C90..0x2D2F: byAlarmInStatic[160]
//	0x2D30..0x2D8F: byAlarmOutStatic[96]
//	0x2D90..0x2D93: BE32 dwLocalDisplay
//	0x2D94:         bit-packed byAudioChanStatus (bit0=ch0, bit1=ch1)
type WorkStateV30 struct {
	DeviceStatic    uint32
	HDStatic        [workStateMaxDisks]DiskWorkState
	Channels        [workStateMaxChannels]ChannelWorkState
	LocalDisplay    uint32
	AudioChanStatus [2]uint8
}

// ChannelState returns live work state for a 1-based channel (1..64).
func (ws *WorkStateV30) ChannelState(channel int) (ChannelWorkState, bool) {
	if ws == nil || channel < 1 || channel > workStateMaxChannels {
		return ChannelWorkState{}, false
	}
	return ws.Channels[channel-1], true
}

// PrimaryDisk returns HDStatic[0] (the primary SD card / HDD).
func (ws *WorkStateV30) PrimaryDisk() DiskWorkState {
	if ws == nil {
		return DiskWorkState{}
	}
	return ws.HDStatic[0]
}

func decodeWorkStateClientIP(entry []byte) string {
	if len(entry) < 20 {
		return ""
	}
	if (entry[0] | entry[1] | entry[2] | entry[3]) != 0 {
		return decodeWireIPv4(entry[0:4])
	}
	var nonZero byte
	for i := 4; i < 20; i++ {
		nonZero |= entry[i]
	}
	if nonZero != 0 {
		return net.IP(entry[4:20]).String()
	}
	return ""
}

func parseWorkStateV30(b []byte) (*WorkStateV30, error) {
	if len(b) < WorkStateV30Size {
		return nil, fmt.Errorf("hik8000: WORKSTATE_V30 payload too short (%dB < %dB)", len(b), WorkStateV30Size)
	}
	ws := &WorkStateV30{
		DeviceStatic: binary.BigEndian.Uint32(b[0x00:0x04]),
		LocalDisplay: binary.BigEndian.Uint32(b[0x2D90:0x2D94]),
	}
	ws.AudioChanStatus[0] = b[0x2D94] & 0x01
	ws.AudioChanStatus[1] = (b[0x2D94] >> 1) & 0x01

	for i := 0; i < workStateMaxDisks; i++ {
		off := 0x04 + i*workStateDiskEntrySize
		ws.HDStatic[i] = DiskWorkState{
			VolumeMB:    binary.BigEndian.Uint32(b[off+0x00 : off+0x04]),
			FreeSpaceMB: binary.BigEndian.Uint32(b[off+0x04 : off+0x08]),
			Status:      binary.BigEndian.Uint32(b[off+0x08 : off+0x0C]),
		}
	}

	for ch := 0; ch < workStateMaxChannels; ch++ {
		base := workStateChanOffset + ch*workStateChanEntrySize
		e := b[base : base+workStateChanEntrySize]
		cs := ChannelWorkState{
			RecordStatic:   e[0x00],
			SignalStatic:   e[0x01],
			HardwareStatic: e[0x02],
			BitRate:        binary.BigEndian.Uint32(e[0x04:0x08]),
			ClientLinks:    binary.BigEndian.Uint32(e[0x08:0x0C]),
			IPLinkNum:      binary.BigEndian.Uint32(e[0x9C:0xA0]),
			ExceedMaxLink:  e[0xA0] != 0,
			AllBitRate:     binary.BigEndian.Uint32(e[0xA4:0xA8]),
			ChannelNo:      binary.BigEndian.Uint32(e[0xA8:0xAC]),
		}
		for k := 0; k < workStateMaxClientIPs; k++ {
			ipOff := 0x0C + k*workStateClientIPEntrySz
			if ipStr := decodeWorkStateClientIP(e[ipOff : ipOff+workStateClientIPEntrySz]); ipStr != "" {
				cs.ClientIPs = append(cs.ClientIPs, ipStr)
			}
		}
		ws.Channels[ch] = cs
	}
	return ws, nil
}

// GetWorkStateV30 reads live device, disk, and channel recording health via
// CmdGetWorkStateV30 (0x111070, 11704B, ch=0, forceEncrypt=false).
func (c *Client) GetWorkStateV30(ctx context.Context) (*WorkStateV30, error) {
	rf, err := c.doCommand(ctx, CmdGetWorkStateV30, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseWorkStateV30(rf.Payload)
}
