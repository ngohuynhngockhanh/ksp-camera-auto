package hik8000

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"
)

// Wire command opcodes for Phase B (Audio Input, Speaker Output, Talk Codec, Alarm Sound Mode).
// CmdGetCompressCfgV30 / CmdSetCompressCfgV30 (0x110040 / 0x110041) are defined in frame.go.
const (
	CmdGetAudioInput uint32 = 0x00113201 // NET_DVR_GET_AUDIO_INPUT (8B, ch=1)
	CmdSetAudioInput uint32 = 0x00113202 // NET_DVR_SET_AUDIO_INPUT (BE32(ch) + 8B)

	CmdGetAudioOutVolume uint32 = 0x00113026 // NET_DVR_GET_AUDIOOUT_VOLUME (68B BE16 wSize, ch=1)
	CmdSetAudioOutVolume uint32 = 0x00113027 // NET_DVR_SET_AUDIOOUT_VOLUME (BE32(ch) + 68B BE16 wSize)

	CmdGetCompressCfgAud uint32 = 0x00110042 // NET_DVR_GET_COMPRESSCFG_AUD (8B, ch=0)
	CmdSetCompressCfgAud uint32 = 0x00110043 // NET_DVR_SET_COMPRESSCFG_AUD (8B, ch=0)

	CmdSetAlarmSoundMode uint32 = 0x00120006 // NET_DVR_SET_ALARMSOUNDMODE_CFG (BE32(ch) + 24B BE16 wSize)
	CmdGetAlarmSoundMode uint32 = 0x00120007 // NET_DVR_GET_ALARMSOUNDMODE_CFG (24B BE16 wSize, ch=1)
)

// Fixed wire sizes verified against HCNetSDK v6.1.9.4 (libHCGeneralCfgMgr.so).
const (
	AudioInputCfgSize     = 8    // _INTER_AUDIO_INPUT_PARAM_ (no dwSize)
	AudioOutVolumeCfgSize = 0x44 // 68 bytes (INTER_AUDIOOUT_VOLUME, BE16 wSize at [0:2])
	AudioTalkCodecCfgSize = 8    // INTER_COMPRESSION_AUDIO (no dwSize)
	AlarmSoundModeCfgSize = 0x18 // 24 bytes (INTER_ALARMSOUNDMODE_CFG, BE16 wSize at [0:2])
)

// AudioInputType values for AudioInputCfg.InputType.
const (
	AudioInputMicIn  uint8 = 0
	AudioInputLineIn uint8 = 1
)

// AudioEncType values for CompressCfgV30.AudioEncType and AudioTalkCodecCfg.EncType.
const (
	AudioEncG722  uint8 = 0
	AudioEncG711U uint8 = 1
	AudioEncG711A uint8 = 2
	AudioEncMP2L2 uint8 = 5
	AudioEncG726  uint8 = 6
	AudioEncAAC   uint8 = 7
	AudioEncPCM   uint8 = 8
)

// AudioSampleRate values for AudioTalkCodecCfg.SampleRate and CompressionInfoV30.AudioSamplingRate.
const (
	AudioSampleRateDefault uint8 = 0
	AudioSampleRate16kHz   uint8 = 1
	AudioSampleRate32kHz   uint8 = 2
	AudioSampleRate48kHz   uint8 = 3
	AudioSampleRate44_1kHz uint8 = 4
	AudioSampleRate8kHz    uint8 = 5
)

// AlarmSoundMode values for AlarmSoundModeCfg.SoundMode.
const (
	AlarmSoundModeHint  uint32 = 0 // Hint / Beep
	AlarmSoundModeAlarm uint32 = 1 // Alarm / Siren
	AlarmSoundModeMute  uint32 = 2 // Mute / Silent
)

// Wire and host stream-type values for CompressCfgV30.
// Note: binary_cfg.go transparently maps host 0<->wire 1 (VideoOnly) and host 1<->wire 3 (VideoAndAudio).
const (
	StreamTypeHostVideoOnly     uint8 = 0
	StreamTypeHostVideoAndAudio uint8 = 1
	StreamTypeWireVideoOnly     uint8 = 1
	StreamTypeWireVideoAndAudio uint8 = 3
)

func clampAudioVolume(v uint8) uint8 {
	if v > 100 {
		return 100
	}
	return v
}

// CodecToAudioEncType converts a codec name string ("G.711U", "G.711A", "AAC", ...)
// into the Hikvision/EZVIZ AudioEncType byte code.
func CodecToAudioEncType(codec string) (uint8, bool) {
	switch strings.ToUpper(strings.TrimSpace(codec)) {
	case "G.722", "G722", "G.722.1":
		return AudioEncG722, true
	case "G.711U", "G711U", "G711_U", "PCMU", "ULAW":
		return AudioEncG711U, true
	case "G.711A", "G711A", "G711_A", "PCMA", "ALAW":
		return AudioEncG711A, true
	case "MP2L2":
		return AudioEncMP2L2, true
	case "G.726", "G726":
		return AudioEncG726, true
	case "AAC", "AAC_LC", "AAC-LC":
		return AudioEncAAC, true
	case "PCM":
		return AudioEncPCM, true
	default:
		return 0, false
	}
}

// AudioInputCfg mirrors _INTER_AUDIO_INPUT_PARAM_ (8B, no dwSize, cmd 0x113201 / 0x113202).
//
// Wire layout verified against libHCGeneralCfgMgr.so:g_fConfigAudioInCfg & ConfigAudioInParam:
//
//	[0]:    byAudioInputType (0=MicIn, 1=LineIn)
//	[1]:    byVolume (0..100)
//	[2]:    byEnableNoiseFilter (0=Off, 1=On)
//	[3..7]: reserved (preserved verbatim in Raw)
type AudioInputCfg struct {
	InputType   uint8 // 0=MicIn, 1=LineIn
	Volume      uint8 // 0..100
	NoiseFilter bool
	Raw         [AudioInputCfgSize]byte
}

func parseAudioInputCfg(b []byte) (*AudioInputCfg, error) {
	if len(b) < AudioInputCfgSize {
		return nil, fmt.Errorf("hik8000: AUDIO_INPUT payload too short (%dB < %dB)", len(b), AudioInputCfgSize)
	}
	cfg := &AudioInputCfg{
		InputType:   b[0],
		Volume:      b[1],
		NoiseFilter: b[2] != 0,
	}
	copy(cfg.Raw[:], b[:AudioInputCfgSize])
	return cfg, nil
}

func marshalAudioInputCfg(cfg *AudioInputCfg) []byte {
	out := make([]byte, AudioInputCfgSize)
	copy(out, cfg.Raw[:])
	out[0] = cfg.InputType
	out[1] = clampAudioVolume(cfg.Volume)
	if cfg.NoiseFilter {
		out[2] = 1
	} else {
		out[2] = 0
	}
	return out
}

// GetAudioInputCfg reads microphone input settings (0x113201, 8B, ch=1, forceEncrypt=false).
func (c *Client) GetAudioInputCfg(ctx context.Context, channel int) (*AudioInputCfg, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetAudioInputCfg invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetAudioInput, req[:], cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseAudioInputCfg(rf.Payload)
}

// SetAudioInputCfg writes microphone input settings (0x113202, BE32(ch) + 8B, forceEncrypt=false),
// preserving reserved bytes in cfg.Raw.
func (c *Client) SetAudioInputCfg(ctx context.Context, channel int, cfg *AudioInputCfg) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetAudioInputCfg invalid channel %d", channel)
	}
	if cfg == nil {
		return fmt.Errorf("hik8000: SetAudioInputCfg nil config")
	}
	body := marshalAudioInputCfg(cfg)
	req := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	copy(req[4:], body)
	_, err := c.doCommand(ctx, CmdSetAudioInput, req, cmdOptions{})
	return err
}

// AudioOutVolumeCfg mirrors INTER_AUDIOOUT_VOLUME (68B = 0x44, cmd 0x113026 / 0x113027).
//
// CRITICAL BE16 header rule verified against libHCGeneralCfgMgr.so:ConvertAudioOutVolume:
//
//	[0..1]:  BE16(0x0044) struct size (NOT BE32!)
//	[2..3]:  0x00, 0x00
//	[4]:     byAudioOutVolume (0..100)
//	[5..67]: reserved (preserved verbatim in Raw)
type AudioOutVolumeCfg struct {
	Volume uint8 // 0..100
	Raw    [AudioOutVolumeCfgSize]byte
}

func parseAudioOutVolumeCfg(b []byte) (*AudioOutVolumeCfg, error) {
	if len(b) < AudioOutVolumeCfgSize {
		return nil, fmt.Errorf("hik8000: AUDIOOUT_VOLUME payload too short (%dB < %dB)", len(b), AudioOutVolumeCfgSize)
	}
	if wSize := binary.BigEndian.Uint16(b[0:2]); wSize != AudioOutVolumeCfgSize {
		return nil, fmt.Errorf("hik8000: AUDIOOUT_VOLUME unexpected BE16 size 0x%04x (want 0x%04x)", wSize, AudioOutVolumeCfgSize)
	}
	cfg := &AudioOutVolumeCfg{
		Volume: b[4],
	}
	copy(cfg.Raw[:], b[:AudioOutVolumeCfgSize])
	return cfg, nil
}

func marshalAudioOutVolumeCfg(cfg *AudioOutVolumeCfg) []byte {
	out := make([]byte, AudioOutVolumeCfgSize)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint16(out[0:2], AudioOutVolumeCfgSize)
	out[2] = 0
	out[3] = 0
	out[4] = clampAudioVolume(cfg.Volume)
	return out
}

// GetAudioOutVolume reads speaker output volume (0x113026, 68B BE16 wSize, ch=1, forceEncrypt=false).
func (c *Client) GetAudioOutVolume(ctx context.Context, channel int) (*AudioOutVolumeCfg, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetAudioOutVolume invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetAudioOutVolume, req[:], cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseAudioOutVolumeCfg(rf.Payload)
}

// SetAudioOutVolume writes speaker output volume (0x113027, BE32(ch) + 68B BE16 wSize,
// forceEncrypt=false), preserving reserved bytes in cfg.Raw.
func (c *Client) SetAudioOutVolume(ctx context.Context, channel int, cfg *AudioOutVolumeCfg) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetAudioOutVolume invalid channel %d", channel)
	}
	if cfg == nil {
		return fmt.Errorf("hik8000: SetAudioOutVolume nil config")
	}
	body := marshalAudioOutVolumeCfg(cfg)
	req := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	copy(req[4:], body)
	_, err := c.doCommand(ctx, CmdSetAudioOutVolume, req, cmdOptions{})
	return err
}

// AudioTalkCodecCfg mirrors INTER_COMPRESSION_AUDIO (8B, no dwSize, cmd 0x110042 / 0x110043).
//
// Wire layout verified against libHCGeneralCfgMgr.so:ConfigTalkAudio & HCNetSDK.h:
//
//	[0]:    byAudioEncType (1=G.711U, 2=G.711A, 7=AAC, ...)
//	[1]:    byAudioSamplingRate (0=Default, 1=16kHz, 2=32kHz, 3=48kHz, 4=44.1kHz, 5=8kHz)
//	[2]:    byAudioBitRate
//	[3..6]: reserved (preserved verbatim in Raw)
//	[7]:    bySupport (read-only capability bitmask, preserved verbatim in Raw)
type AudioTalkCodecCfg struct {
	EncType    uint8
	SampleRate uint8
	BitRate    uint8
	Support    uint8
	Raw        [AudioTalkCodecCfgSize]byte
}

func parseAudioTalkCodecCfg(b []byte) (*AudioTalkCodecCfg, error) {
	if len(b) < AudioTalkCodecCfgSize {
		return nil, fmt.Errorf("hik8000: COMPRESSCFG_AUD payload too short (%dB < %dB)", len(b), AudioTalkCodecCfgSize)
	}
	cfg := &AudioTalkCodecCfg{
		EncType:    b[0],
		SampleRate: b[1],
		BitRate:    b[2],
		Support:    b[7],
	}
	copy(cfg.Raw[:], b[:AudioTalkCodecCfgSize])
	return cfg, nil
}

func marshalAudioTalkCodecCfg(cfg *AudioTalkCodecCfg) []byte {
	out := make([]byte, AudioTalkCodecCfgSize)
	copy(out, cfg.Raw[:])
	out[0] = cfg.EncType
	out[1] = cfg.SampleRate
	out[2] = cfg.BitRate
	return out
}

// GetAudioTalkCodec reads two-way voice talk audio codec (0x110042, 8B, ch=0, forceEncrypt=false).
func (c *Client) GetAudioTalkCodec(ctx context.Context) (*AudioTalkCodecCfg, error) {
	rf, err := c.doCommand(ctx, CmdGetCompressCfgAud, nil, cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseAudioTalkCodecCfg(rf.Payload)
}

// SetAudioTalkCodec writes two-way voice talk audio codec (0x110043, 8B, ch=0, forceEncrypt=false),
// preserving reserved bytes in cfg.Raw.
func (c *Client) SetAudioTalkCodec(ctx context.Context, cfg *AudioTalkCodecCfg) error {
	if cfg == nil {
		return fmt.Errorf("hik8000: SetAudioTalkCodec nil config")
	}
	body := marshalAudioTalkCodecCfg(cfg)
	_, err := c.doCommand(ctx, CmdSetCompressCfgAud, body, cmdOptions{})
	return err
}

// AlarmSoundModeCfg mirrors INTER_ALARMSOUNDMODE_CFG (24B = 0x18, cmd 0x120007 / 0x120006).
//
// CRITICAL BE16 header rule verified against libHCGeneralCfgMgr.so:g_fITCConSoundModeStru
// and ConfigGeneralCfg:
//
//	[0..1]:   BE16(0x0018) struct size (NOT BE32!)
//	[2..3]:   0x00, 0x00
//	[4..7]:   BE32 dwChannel
//	[8..11]:  BE32 dwSoundMode (0=Hint/Beep, 1=Alarm/Siren, 2=Mute)
//	[12..23]: byRes[12] (preserved verbatim in Raw)
type AlarmSoundModeCfg struct {
	Channel   uint32
	SoundMode uint32 // 0=Hint/Beep, 1=Alarm/Siren, 2=Mute
	Raw       [AlarmSoundModeCfgSize]byte
}

func parseAlarmSoundModeCfg(b []byte) (*AlarmSoundModeCfg, error) {
	if len(b) < AlarmSoundModeCfgSize {
		return nil, fmt.Errorf("hik8000: ALARMSOUNDMODE payload too short (%dB < %dB)", len(b), AlarmSoundModeCfgSize)
	}
	wSize := uint32(binary.BigEndian.Uint16(b[0:2])) + uint32(b[3])*0xFFFF
	if wSize < AlarmSoundModeCfgSize {
		return nil, fmt.Errorf("hik8000: ALARMSOUNDMODE invalid BE16 size 0x%x (< 0x%x)", wSize, AlarmSoundModeCfgSize)
	}
	cfg := &AlarmSoundModeCfg{
		Channel:   binary.BigEndian.Uint32(b[4:8]),
		SoundMode: binary.BigEndian.Uint32(b[8:12]),
	}
	copy(cfg.Raw[:], b[:AlarmSoundModeCfgSize])
	return cfg, nil
}

func marshalAlarmSoundModeCfg(cfg *AlarmSoundModeCfg, defaultChannel uint32) []byte {
	out := make([]byte, AlarmSoundModeCfgSize)
	copy(out, cfg.Raw[:])
	binary.BigEndian.PutUint16(out[0:2], AlarmSoundModeCfgSize)
	out[2] = 0
	out[3] = 0
	ch := cfg.Channel
	if ch == 0 {
		ch = defaultChannel
	}
	binary.BigEndian.PutUint32(out[4:8], ch)
	binary.BigEndian.PutUint32(out[8:12], cfg.SoundMode)
	return out
}

// GetAlarmSoundMode reads EZVIZ alarm/beep/siren sound mode (0x120007, 24B BE16 wSize,
// ch=1, forceEncrypt=false).
func (c *Client) GetAlarmSoundMode(ctx context.Context, channel int) (*AlarmSoundModeCfg, error) {
	if channel <= 0 {
		return nil, fmt.Errorf("hik8000: GetAlarmSoundMode invalid channel %d", channel)
	}
	var req [4]byte
	binary.BigEndian.PutUint32(req[:], uint32(channel))
	rf, err := c.doCommand(ctx, CmdGetAlarmSoundMode, req[:], cmdOptions{})
	if err != nil {
		return nil, err
	}
	return parseAlarmSoundModeCfg(rf.Payload)
}

// SetAlarmSoundMode writes EZVIZ alarm/beep/siren sound mode (0x120006, BE32(ch) + 24B BE16 wSize,
// forceEncrypt=false), preserving reserved bytes in cfg.Raw.
func (c *Client) SetAlarmSoundMode(ctx context.Context, channel int, cfg *AlarmSoundModeCfg) error {
	if channel <= 0 {
		return fmt.Errorf("hik8000: SetAlarmSoundMode invalid channel %d", channel)
	}
	if cfg == nil {
		return fmt.Errorf("hik8000: SetAlarmSoundMode nil config")
	}
	if cfg.SoundMode > AlarmSoundModeMute {
		return fmt.Errorf("hik8000: SetAlarmSoundMode invalid SoundMode %d (want 0..2)", cfg.SoundMode)
	}
	body := marshalAlarmSoundModeCfg(cfg, uint32(channel))
	req := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(req[0:4], uint32(channel))
	copy(req[4:], body)
	_, err := c.doCommand(ctx, CmdSetAlarmSoundMode, req, cmdOptions{})
	return err
}

// StreamAudioTrack represents audio enable, audio codec, picture quality, and encoding
// complexity for one stream block (Main or Sub) inside CompressCfgV30.
//
// StreamType uses explicit WIRE semantics (1=VideoOnly, 3=VideoAndAudio); conversion
// to/from CompressCfgV30's host semantics (0=VideoOnly, 1=VideoAndAudio) is handled
// automatically so callers never accidentally double-remap StreamType.
type StreamAudioTrack struct {
	AudioEnabled bool  // true when wire StreamType == 3 (VideoAndAudio)
	StreamType   uint8 // wire semantics: 1=VideoOnly, 3=VideoAndAudio
	AudioEncType uint8 // 1=G.711U, 2=G.711A, 7=AAC, ...
	PicQuality   uint8 // 0=Best .. 5=Worst
	Complexity   uint8 // VideoEncComplexity: 0=Low, 1=Medium, 2=High
}

// StreamAudioSettings summarizes audio & quality/complexity settings for Main and Sub
// streams from CompressCfgV30.
type StreamAudioSettings struct {
	Main StreamAudioTrack
	Sub  StreamAudioTrack
}

// StreamAudioTrackUpdate specifies optional updates for one stream without clobbering
// video resolution, FPS, bitrate, codec, or GOP.
type StreamAudioTrackUpdate struct {
	AudioEnabled *bool  // true -> VideoAndAudio (wire 3), false -> VideoOnly (wire 1)
	StreamType   *uint8 // optional explicit wire value (1=VideoOnly, 3=VideoAndAudio); AudioEnabled takes precedence if both set
	AudioEncType *uint8 // 1=G.711U, 2=G.711A, 7=AAC, ...
	PicQuality   *uint8 // 0..5
	Complexity   *uint8 // 0=Low, 1=Medium, 2=High
}

// StreamAudioUpdate specifies optional updates for Main and/or Sub stream audio & quality.
type StreamAudioUpdate struct {
	Main *StreamAudioTrackUpdate
	Sub  *StreamAudioTrackUpdate
}

func extractStreamAudioTrack(info CompressionInfoV30) StreamAudioTrack {
	wireST := streamTypeHostToWire(info.StreamType, false)
	return StreamAudioTrack{
		AudioEnabled: wireST == StreamTypeWireVideoAndAudio,
		StreamType:   wireST,
		AudioEncType: info.AudioEncType,
		PicQuality:   info.PicQuality,
		Complexity:   info.VideoEncComplexity,
	}
}

func applyStreamAudioTrackUpdate(dst *CompressionInfoV30, upd *StreamAudioTrackUpdate) error {
	if upd == nil {
		return nil
	}
	if upd.AudioEnabled != nil {
		if *upd.AudioEnabled {
			dst.StreamType = StreamTypeHostVideoAndAudio
		} else {
			dst.StreamType = StreamTypeHostVideoOnly
		}
	} else if upd.StreamType != nil {
		switch *upd.StreamType {
		case StreamTypeWireVideoOnly:
			dst.StreamType = StreamTypeHostVideoOnly
		case StreamTypeWireVideoAndAudio:
			dst.StreamType = StreamTypeHostVideoAndAudio
		default:
			return fmt.Errorf("hik8000: invalid wire StreamType %d (want 1=VideoOnly or 3=VideoAndAudio)", *upd.StreamType)
		}
	}
	if upd.AudioEncType != nil {
		dst.AudioEncType = *upd.AudioEncType
	}
	if upd.PicQuality != nil {
		dst.PicQuality = *upd.PicQuality
	}
	if upd.Complexity != nil {
		dst.VideoEncComplexity = *upd.Complexity
	}
	return nil
}

// StreamAudioSettings extracts Main and Sub stream audio/quality/complexity controls
// from CompressCfgV30 without modifying video fields.
func (cfg *CompressCfgV30) StreamAudioSettings() StreamAudioSettings {
	if cfg == nil {
		return StreamAudioSettings{}
	}
	return StreamAudioSettings{
		Main: extractStreamAudioTrack(cfg.Main),
		Sub:  extractStreamAudioTrack(cfg.Sub),
	}
}

// ApplyStreamAudioUpdate applies partial audio/quality/complexity updates onto Main
// and/or Sub streams while preserving all video resolution, FPS, bitrate, codec, GOP,
// Reserved, and Event stream fields verbatim.
func (cfg *CompressCfgV30) ApplyStreamAudioUpdate(upd StreamAudioUpdate) error {
	if cfg == nil {
		return fmt.Errorf("hik8000: ApplyStreamAudioUpdate nil config")
	}
	if err := applyStreamAudioTrackUpdate(&cfg.Main, upd.Main); err != nil {
		return fmt.Errorf("main stream: %w", err)
	}
	if err := applyStreamAudioTrackUpdate(&cfg.Sub, upd.Sub); err != nil {
		return fmt.Errorf("sub stream: %w", err)
	}
	return nil
}

// GetStreamAudioSettings fetches CompressCfgV30 (0x110040) and returns its extracted
// Main/Sub audio, picture quality, and complexity settings.
func (c *Client) GetStreamAudioSettings(ctx context.Context, channel int) (StreamAudioSettings, error) {
	cfg, err := c.GetCompressCfg(ctx, channel)
	if err != nil {
		return StreamAudioSettings{}, err
	}
	return cfg.StreamAudioSettings(), nil
}

// SetStreamAudioSettings performs a lossless read-modify-write on CompressCfgV30
// (0x110040 -> 0x110041), updating only the requested Main/Sub audio, quality, and
// complexity fields without clobbering video resolution, FPS, bitrate, codec, or GOP.
func (c *Client) SetStreamAudioSettings(ctx context.Context, channel int, upd StreamAudioUpdate) (*CompressCfgV30, error) {
	cfg, err := c.GetCompressCfg(ctx, channel)
	if err != nil {
		return nil, err
	}
	if err := cfg.ApplyStreamAudioUpdate(upd); err != nil {
		return nil, err
	}
	if err := c.SetCompressCfg(ctx, channel, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}
