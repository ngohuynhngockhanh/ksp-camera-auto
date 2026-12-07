package camera

import (
	"context"
	"errors"
)

// ErrInvalidParam indicates that a caller supplied an out-of-range or malformed
// configuration parameter (mapped to HTTP 400 Bad Request by the server layer).
var ErrInvalidParam = errors.New("camera: invalid parameter")

// --- Phase A: Recording Schedule, Storage Property, Disk Quota & Live WorkState ---

// RecordQuotaInfo describes SD/HDD picture vs recording quota allocation.
type RecordQuotaInfo struct {
	Supported bool `json:"supported"`
	PicRatio  int  `json:"picRatio"`
	RecRatio  int  `json:"recRatio"`
}

// RecordWorkStateInfo summarizes live recording, signal, bitrate, link, and primary disk health.
type RecordWorkStateInfo struct {
	Recording    bool `json:"recording"`
	SignalOK     bool `json:"signalOk"`
	BitrateKbps  int  `json:"bitrateKbps"`
	ClientLinks  int  `json:"clientLinks"`
	DiskStatus   int  `json:"diskStatus"`
	DiskVolumeMB int  `json:"diskVolumeMB"`
	DiskFreeMB   int  `json:"diskFreeMB"`
}

// RecordSegmentInfo represents one time-range slot within a day's recording schedule.
type RecordSegmentInfo struct {
	StartH     int `json:"startH"`
	StartM     int `json:"startM"`
	StopH      int `json:"stopH"`
	StopM      int `json:"stopM"`
	RecordType int `json:"recordType"`
}

// RecordDayInfo describes one day (0=Monday..6=Sunday per Hikvision SDK) of a recording schedule.
type RecordDayInfo struct {
	Day        int                 `json:"day"`
	AllDay     bool                `json:"allDay"`
	RecordType int                 `json:"recordType"`
	Segments   []RecordSegmentInfo `json:"segments"`
}

// RecordScheduleInfo is the canonical GET/read-back payload for /api/record-schedule.
type RecordScheduleInfo struct {
	Enabled       bool                `json:"enabled"`
	Mode          string              `json:"mode"` // "continuous" | "event" | "off" | "custom"
	AudioRec      bool                `json:"audioRec"`
	RedundancyRec bool                `json:"redundancyRec"`
	PreRecord     int                 `json:"preRecord"`   // 0..7 (0=0s,1=5s,2=10s,3=15s,4=20s,5=25s,6=30s,7=Max)
	RecordDelay   int                 `json:"recordDelay"` // 0..6 (0=5s,1=10s,2=30s,3=1m,4=2m,5=5m,6=10m)
	StreamType    int                 `json:"streamType"`  // 0=Main, 1=Sub
	RecycleRecord bool                `json:"recycleRecord"`
	DeviceName    string              `json:"deviceName"`
	Quota         RecordQuotaInfo     `json:"quota"`
	WorkState     RecordWorkStateInfo `json:"workState"`
	Days          []RecordDayInfo     `json:"days"`
}

// RecordScheduleUpdate carries partial updates for POST /api/record-schedule.
type RecordScheduleUpdate struct {
	Mode          *string         `json:"mode,omitempty"` // "continuous" | "event" | "off"
	Enabled       *bool           `json:"enabled,omitempty"`
	AudioRec      *bool           `json:"audioRec,omitempty"`
	RedundancyRec *bool           `json:"redundancyRec,omitempty"`
	PreRecord     *int            `json:"preRecord,omitempty"`
	RecordDelay   *int            `json:"recordDelay,omitempty"`
	StreamType    *int            `json:"streamType,omitempty"`
	RecycleRecord *bool           `json:"recycleRecord,omitempty"`
	PicRatio      *int            `json:"picRatio,omitempty"`
	RecRatio      *int            `json:"recRatio,omitempty"`
	Days          []RecordDayInfo `json:"days,omitempty"`
}

// RecordScheduleManager is an optional capability on Camera exposing recording
// schedule, overwrite/recycle toggle, disk quota ratio, live recording state,
// and storage disk R/W property management.
type RecordScheduleManager interface {
	GetRecordSchedule(ctx context.Context, channel int) (RecordScheduleInfo, error)
	SetRecordSchedule(ctx context.Context, channel int, req RecordScheduleUpdate) (RecordScheduleInfo, error)
	SetStorageProperty(ctx context.Context, hdNo int, attr int, recycle *bool) error
}

// --- Phase B: Hikvision / EZVIZ Audio & Alarm Sound ---

// HikAudioConfig is the canonical GET/read-back payload for Hikvision/EZVIZ on /api/audio.
type HikAudioConfig struct {
	Vendor               string   `json:"vendor"`
	MainAudioEnabled     bool     `json:"mainAudioEnabled"`
	MainAudioCodec       string   `json:"mainAudioCodec"`
	SubAudioEnabled      bool     `json:"subAudioEnabled"`
	SubAudioCodec        string   `json:"subAudioCodec"`
	MicInputType         int      `json:"micInputType"`   // 0=MicIn, 1=LineIn
	MicVolume            int      `json:"micVolume"`      // 0..100
	NoiseFilter          bool     `json:"noiseFilter"`    // environment noise filter
	SpeakerVolume        int      `json:"speakerVolume"`  // 0..100
	TalkCodec            string   `json:"talkCodec"`      // "AAC" | "G.711U" | "G.711A"
	AlarmSoundMode       int      `json:"alarmSoundMode"` // 0=Beep, 1=Siren, 2=Mute
	SupportedAudioCodecs []string `json:"supportedAudioCodecs"`
}

// HikAudioUpdate carries partial updates for Hikvision/EZVIZ on POST /api/audio.
type HikAudioUpdate struct {
	MainAudioEnabled *bool   `json:"mainAudioEnabled,omitempty"`
	MainAudioCodec   *string `json:"mainAudioCodec,omitempty"`
	SubAudioEnabled  *bool   `json:"subAudioEnabled,omitempty"`
	SubAudioCodec    *string `json:"subAudioCodec,omitempty"`
	MicInputType     *int    `json:"micInputType,omitempty"`
	MicVolume        *int    `json:"micVolume,omitempty"`
	NoiseFilter      *bool   `json:"noiseFilter,omitempty"`
	SpeakerVolume    *int    `json:"speakerVolume,omitempty"`
	TalkCodec        *string `json:"talkCodec,omitempty"`
	AlarmSoundMode   *int    `json:"alarmSoundMode,omitempty"`
}

// HikAudioManager is an optional capability on Camera for Hikvision/EZVIZ stream
// audio, microphone input, speaker volume, two-way voice talk codec, and alarm
// sound mode configuration. Kept separate from any Dahua-specific audio surface.
type HikAudioManager interface {
	GetHikAudio(ctx context.Context, channel int) (HikAudioConfig, error)
	SetHikAudio(ctx context.Context, channel int, req HikAudioUpdate) (HikAudioConfig, error)
}

// --- Phase C: Full OSD, EZVIZ Logo Watermark, Privacy Mask & Motion Detection ---

// LogoOverlayInfo describes the EZVIZ watermark logo overlay state.
type LogoOverlayInfo struct {
	Supported bool `json:"supported"`
	Enabled   bool `json:"enabled"`
	X         int  `json:"x"`
	Y         int  `json:"y"`
	Width     int  `json:"width"`
	Height    int  `json:"height"`
}

// OSDConfigInfo is the canonical GET/read-back payload for /api/osd-config.
type OSDConfigInfo struct {
	ChannelName  string          `json:"channelName"`
	ShowName     bool            `json:"showName"`
	NameX        int             `json:"nameX"`
	NameY        int             `json:"nameY"`
	ShowDateTime bool            `json:"showDateTime"`
	OSDX         int             `json:"osdX"`
	OSDY         int             `json:"osdY"`
	OSDType      int             `json:"osdType"` // 0..7 (0=YYYY-MM-DD, 1=MM-DD-YYYY, 4=DD-MM-YYYY, etc.)
	ShowWeek     bool            `json:"showWeek"`
	Hour12       bool            `json:"hour12"`
	OSDAttrib    int             `json:"osdAttrib"` // 1..4
	LogoOverlay  LogoOverlayInfo `json:"logoOverlay"`
}

// OSDConfigUpdate carries partial updates for POST /api/osd-config.
type OSDConfigUpdate struct {
	ChannelName        *string `json:"channelName,omitempty"`
	ShowName           *bool   `json:"showName,omitempty"`
	NameX              *int    `json:"nameX,omitempty"`
	NameY              *int    `json:"nameY,omitempty"`
	ShowDateTime       *bool   `json:"showDateTime,omitempty"`
	OSDX               *int    `json:"osdX,omitempty"`
	OSDY               *int    `json:"osdY,omitempty"`
	OSDType            *int    `json:"osdType,omitempty"`
	ShowWeek           *bool   `json:"showWeek,omitempty"`
	Hour12             *bool   `json:"hour12,omitempty"`
	OSDAttrib          *int    `json:"osdAttrib,omitempty"`
	LogoOverlayEnabled *bool   `json:"logoOverlayEnabled,omitempty"`
}

// OSDConfigManager is an optional capability on Camera for full channel-name,
// date/time OSD formatting/positioning, and watermark logo overlay settings.
type OSDConfigManager interface {
	GetOSDConfig(ctx context.Context, channel int) (OSDConfigInfo, error)
	SetOSDConfig(ctx context.Context, channel int, req OSDConfigUpdate) (OSDConfigInfo, error)
}

// PrivacyMaskZone is one rectangular shelter mask in 704x576 PAL coordinate space.
type PrivacyMaskZone struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// PrivacyMaskConfig is the canonical GET/read-back payload for /api/privacy-mask.
type PrivacyMaskConfig struct {
	Enabled  bool              `json:"enabled"`
	MaxZones int               `json:"maxZones"`
	CanvasW  int               `json:"canvasW"`
	CanvasH  int               `json:"canvasH"`
	Zones    []PrivacyMaskZone `json:"zones"`
}

// PrivacyMaskUpdate carries partial updates for POST /api/privacy-mask.
// Zones is a pointer to a slice so omitting "zones" preserves existing masks
// while passing "zones": [] explicitly clears all mask rectangles.
type PrivacyMaskUpdate struct {
	Enabled *bool              `json:"enabled,omitempty"`
	Zones   *[]PrivacyMaskZone `json:"zones,omitempty"`
}

// PrivacyMaskManager is an optional capability on Camera for 4-zone privacy masks.
type PrivacyMaskManager interface {
	GetPrivacyMask(ctx context.Context, channel int) (PrivacyMaskConfig, error)
	SetPrivacyMask(ctx context.Context, channel int, req PrivacyMaskUpdate) (PrivacyMaskConfig, error)
}

// MotionConfigInfo is the canonical GET/read-back payload for /api/motion.
type MotionConfigInfo struct {
	Enabled        bool     `json:"enabled"`
	Sensitivity    int      `json:"sensitivity"` // 0..5
	FullScreen     bool     `json:"fullScreen"`
	Grid           [][]bool `json:"grid"` // 18 rows x 22 cols
	CellCount      int      `json:"cellCount"`
	RecordTrigger  bool     `json:"recordTrigger"`
	NotifyCenter   bool     `json:"notifyCenter"`
	AudibleWarning bool     `json:"audibleWarning"`
	MonitorWarning bool     `json:"monitorWarning"`
	EmailWarning   bool     `json:"emailWarning"`
	Schedule24x7   bool     `json:"schedule24x7"`
}

// MotionConfigUpdate carries partial updates for POST /api/motion.
type MotionConfigUpdate struct {
	Enabled        *bool    `json:"enabled,omitempty"`
	Sensitivity    *int     `json:"sensitivity,omitempty"`
	FullScreen     *bool    `json:"fullScreen,omitempty"`
	Grid           [][]bool `json:"grid,omitempty"`
	RecordTrigger  *bool    `json:"recordTrigger,omitempty"`
	NotifyCenter   *bool    `json:"notifyCenter,omitempty"`
	AudibleWarning *bool    `json:"audibleWarning,omitempty"`
	MonitorWarning *bool    `json:"monitorWarning,omitempty"`
	EmailWarning   *bool    `json:"emailWarning,omitempty"`
	Schedule24x7   *bool    `json:"schedule24x7,omitempty"`
}

// MotionManager is an optional capability on Camera for 22x18 grid motion
// detection, sensitivity, guard schedule, and alarm/recording linkages.
type MotionManager interface {
	GetMotionConfig(ctx context.Context, channel int) (MotionConfigInfo, error)
	SetMotionConfig(ctx context.Context, channel int, req MotionConfigUpdate) (MotionConfigInfo, error)
}

// --- Phase D: Exceptions, EZVIZ Cloud, Network Advanced, Security, Zone/DST & Capabilities ---

// ExceptionItem describes alarm linkages for one system exception event.
type ExceptionItem struct {
	Key            string `json:"key"` // "diskFull" | "diskError" | "nicBroken" | "ipConflict" | "illAccess"
	Label          string `json:"label,omitempty"`
	MonitorWarning bool   `json:"monitorWarning"`
	AudibleWarning bool   `json:"audibleWarning"`
	NotifyCenter   bool   `json:"notifyCenter"`
	AlarmOut       bool   `json:"alarmOut"`
	Email          bool   `json:"email"`
}

// ExceptionsConfig is the canonical GET/read-back payload for /api/exceptions.
type ExceptionsConfig struct {
	Items []ExceptionItem `json:"items"`
}

// ExceptionsUpdate carries updates for POST /api/exceptions.
type ExceptionsUpdate struct {
	Items []ExceptionItem `json:"items"`
}

// ExceptionManager is an optional capability on Camera for system exception linkages.
type ExceptionManager interface {
	GetExceptions(ctx context.Context) (ExceptionsConfig, error)
	SetExceptions(ctx context.Context, req ExceptionsUpdate) (ExceptionsConfig, error)
}

// EzvizCloudInfo is the canonical GET/read-back payload for /api/ezviz-cloud.
// Security invariant: raw verification codes are NEVER exposed on GET.
type EzvizCloudInfo struct {
	Enabled      bool   `json:"enabled"`
	Online       bool   `json:"online"`
	DevStatus    int    `json:"devStatus"`
	Domain       string `json:"domain"`
	NetMode      int    `json:"netMode"`
	EnableTiming bool   `json:"enableTiming"`
	HasVerifCode bool   `json:"hasVerifCode"`
}

// EzvizCloudUpdate carries partial updates for POST /api/ezviz-cloud.
type EzvizCloudUpdate struct {
	Enabled      *bool   `json:"enabled,omitempty"`
	Domain       *string `json:"domain,omitempty"`
	NetMode      *int    `json:"netMode,omitempty"`
	EnableTiming *bool   `json:"enableTiming,omitempty"`
	VerifCode    *string `json:"verifCode,omitempty"` // Write-only; never echoed on GET
}

// EzvizCloudManager is an optional capability on Camera for EZVIZ / Hik-Connect cloud access.
type EzvizCloudManager interface {
	GetEzvizCloud(ctx context.Context) (EzvizCloudInfo, error)
	SetEzvizCloud(ctx context.Context, req EzvizCloudUpdate) (EzvizCloudInfo, error)
}

// NetworkAdvancedInfo is the canonical GET/read-back payload for /api/network-advanced.
type NetworkAdvancedInfo struct {
	RTSPPort                   int  `json:"rtspPort"`
	HTTPPort                   int  `json:"httpPort"`
	SDKPort                    int  `json:"sdkPort"`
	MTU                        int  `json:"mtu"`
	UPnPEnabled                bool `json:"upnpEnabled"`
	NATEnabled                 bool `json:"natEnabled"`
	RebootRequiredOnPortChange bool `json:"rebootRequiredOnPortChange"`
}

// NetworkAdvancedUpdate carries partial updates for POST /api/network-advanced.
type NetworkAdvancedUpdate struct {
	RTSPPort    *int  `json:"rtspPort,omitempty"`
	HTTPPort    *int  `json:"httpPort,omitempty"`
	SDKPort     *int  `json:"sdkPort,omitempty"`
	MTU         *int  `json:"mtu,omitempty"`
	UPnPEnabled *bool `json:"upnpEnabled,omitempty"`
	NATEnabled  *bool `json:"natEnabled,omitempty"`
}

// NetworkAdvancedManager is an optional capability on Camera for service ports,
// MTU, and UPnP/NAT port mapping configuration.
type NetworkAdvancedManager interface {
	GetNetworkAdvanced(ctx context.Context) (NetworkAdvancedInfo, error)
	SetNetworkAdvanced(ctx context.Context, req NetworkAdvancedUpdate) (info NetworkAdvancedInfo, rebootRecommended bool, err error)
}

// WiFiDisabler is an optional capability on Camera for explicitly disabling the
// Wi-Fi radio (e.g. Hikvision/EZVIZ CloseWiFi on POST /api/wifi with disable=true).
type WiFiDisabler interface {
	DisableWiFi(ctx context.Context) error
}

// SecurityConfigInfo is the canonical GET/read-back payload for /api/security.
type SecurityConfigInfo struct {
	DeviceName           string `json:"deviceName"`
	RecycleRecord        bool   `json:"recycleRecord"`
	CommuMode            int    `json:"commuMode"`
	WebAuth              int    `json:"webAuth"`
	RTSPAuth             int    `json:"rtspAuth"`
	TelnetEnabled        bool   `json:"telnetEnabled"`
	SSHEnabled           bool   `json:"sshEnabled"`
	LoginLockEnabled     bool   `json:"loginLockEnabled"`
	StreamEncryptEnabled bool   `json:"streamEncryptEnabled"`
	AntiAttackEnabled    bool   `json:"antiAttackEnabled"`
}

// SecurityConfigUpdate carries partial updates for POST /api/security.
type SecurityConfigUpdate struct {
	DeviceName           *string `json:"deviceName,omitempty"`
	RecycleRecord        *bool   `json:"recycleRecord,omitempty"`
	CommuMode            *int    `json:"commuMode,omitempty"`
	WebAuth              *int    `json:"webAuth,omitempty"`
	RTSPAuth             *int    `json:"rtspAuth,omitempty"`
	TelnetEnabled        *bool   `json:"telnetEnabled,omitempty"`
	SSHEnabled           *bool   `json:"sshEnabled,omitempty"`
	LoginLockEnabled     *bool   `json:"loginLockEnabled,omitempty"`
	StreamEncryptEnabled *bool   `json:"streamEncryptEnabled,omitempty"`
	AntiAttackEnabled    *bool   `json:"antiAttackEnabled,omitempty"`
}

// SecurityManager is an optional capability on Camera for device name,
// authentication modes, SSH/Telnet toggles, login lock, and stream encryption.
type SecurityManager interface {
	GetSecurityConfig(ctx context.Context) (SecurityConfigInfo, error)
	SetSecurityConfig(ctx context.Context, req SecurityConfigUpdate) (SecurityConfigInfo, error)
}

// DSTTimePointInfo describes a DST transition rule (month, week, weekday, hour, minute).
type DSTTimePointInfo struct {
	Month    int `json:"month"`
	WeekNo   int `json:"weekNo"`
	WeekDate int `json:"weekDate"`
	Hour     int `json:"hour"`
	Minute   int `json:"minute"`
}

// ZoneAndDSTInfo holds timezone index and DST settings extended onto /api/device-time.
type ZoneAndDSTInfo struct {
	TimezoneIndex int               `json:"timezoneIndex"`
	DSTEnabled    bool              `json:"dstEnabled"`
	DSTBiasMin    int               `json:"dstBiasMin"`
	BeginPoint    *DSTTimePointInfo `json:"beginPoint,omitempty"`
	EndPoint      *DSTTimePointInfo `json:"endPoint,omitempty"`
}

// ZoneAndDSTUpdate carries partial timezone/DST updates for POST /api/device-time.
type ZoneAndDSTUpdate struct {
	TimezoneIndex *int              `json:"timezoneIndex,omitempty"`
	DSTEnabled    *bool             `json:"dstEnabled,omitempty"`
	DSTBiasMin    *int              `json:"dstBiasMin,omitempty"`
	BeginPoint    *DSTTimePointInfo `json:"beginPoint,omitempty"`
	EndPoint      *DSTTimePointInfo `json:"endPoint,omitempty"`
}

// ZoneDSTManager is an optional capability on Camera for timezone index and DST rules.
type ZoneDSTManager interface {
	GetZoneAndDST(ctx context.Context) (ZoneAndDSTInfo, error)
	SetZoneAndDST(ctx context.Context, req ZoneAndDSTUpdate) (ZoneAndDSTInfo, error)
}

// DeviceCapabilitiesInfo is the canonical GET payload for /api/capabilities.
type DeviceCapabilitiesInfo struct {
	Resolutions         []string `json:"resolutions"`
	VideoCodecs         []string `json:"videoCodecs"`
	AudioCodecs         []string `json:"audioCodecs"`
	VoiceTalkCodecs     []string `json:"voiceTalkCodecs"`
	HasWDR              bool     `json:"hasWDR"`
	HasHLC              bool     `json:"hasHLC"`
	HasSmartIR          bool     `json:"hasSmartIR"`
	HasPrivacyMask      bool     `json:"hasPrivacyMask"`
	HasLogoOverlay      bool     `json:"hasLogoOverlay"`
	ShowStringNumber    int      `json:"showStringNumber"`
	PTZSupported        bool     `json:"ptzSupported"`
	MaxPresets          int      `json:"maxPresets"`
	EventTypes          []string `json:"eventTypes"`
	QuotaRatioSupported bool     `json:"quotaRatioSupported"`
}

// CapabilitiesManager is an optional capability on Camera exposing per-SKU device abilities.
type CapabilitiesManager interface {
	GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error)
}
