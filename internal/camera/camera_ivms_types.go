package camera

import (
	"context"
	"errors"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// ErrInvalidParam indicates that a caller supplied an out-of-range or malformed
// configuration parameter (mapped to HTTP 400 Bad Request by the server layer).
var ErrInvalidParam = errors.New("camera: invalid parameter")

// ErrAuthorityDenied indicates that the authenticated device account lacks
// privileges for the requested operation (e.g. Dahua DVRIP code 285278249).
var ErrAuthorityDenied = errors.New("camera: device account lacks required privileges")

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
	PacketLength  int                 `json:"packetLength,omitempty"`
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
	PacketLength  *int            `json:"packetLength,omitempty"`
}

// RecordScheduleManager is an optional capability on Camera exposing recording
// schedule, overwrite/recycle toggle, disk quota ratio, live recording state,
// and storage disk R/W property management.
type RecordScheduleManager interface {
	GetRecordSchedule(ctx context.Context, channel int) (RecordScheduleInfo, error)
	SetRecordSchedule(ctx context.Context, channel int, req RecordScheduleUpdate) (RecordScheduleInfo, error)
	SetStorageProperty(ctx context.Context, hdNo int, attr int, recycle *bool) error
}

// StorageWorkModeManager is an optional capability on Camera for switching a
// named storage disk between ReadWrite, ReadOnly, and Redundant work modes.
type StorageWorkModeManager interface {
	SetStorageWorkMode(ctx context.Context, diskName, workMode string) error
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
	NoiseReduction       *bool    `json:"noiseReduction,omitempty"`
	InputType            string   `json:"inputType,omitempty"` // "Mic" | "LineIn"
	AudioDetectSupported bool     `json:"audioDetectSupported,omitempty"`
	AudioDetectEnabled   *bool    `json:"audioDetectEnabled,omitempty"`
	AnomalyDetect        *bool    `json:"anomalyDetect,omitempty"`
	AnomalySensitive     *int     `json:"anomalySensitive,omitempty"` // 0..100
}

// HikAudioUpdate carries partial updates for Hikvision/EZVIZ/Dahua on POST /api/audio.
type HikAudioUpdate struct {
	MainAudioEnabled   *bool   `json:"mainAudioEnabled,omitempty"`
	MainAudioCodec     *string `json:"mainAudioCodec,omitempty"`
	SubAudioEnabled    *bool   `json:"subAudioEnabled,omitempty"`
	SubAudioCodec      *string `json:"subAudioCodec,omitempty"`
	MicInputType       *int    `json:"micInputType,omitempty"`
	MicVolume          *int    `json:"micVolume,omitempty"`
	NoiseFilter        *bool   `json:"noiseFilter,omitempty"`
	SpeakerVolume      *int    `json:"speakerVolume,omitempty"`
	TalkCodec          *string `json:"talkCodec,omitempty"`
	AlarmSoundMode     *int    `json:"alarmSoundMode,omitempty"`
	NoiseReduction     *bool   `json:"noiseReduction,omitempty"`
	InputType          *string `json:"inputType,omitempty"` // "Mic" | "LineIn"
	AudioDetectEnabled *bool   `json:"audioDetectEnabled,omitempty"`
	AnomalyDetect      *bool   `json:"anomalyDetect,omitempty"`
	AnomalySensitive   *int    `json:"anomalySensitive,omitempty"` // 0..100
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
	ChannelName        string          `json:"channelName"`
	ShowName           bool            `json:"showName"`
	NameX              int             `json:"nameX"`
	NameY              int             `json:"nameY"`
	ShowDateTime       bool            `json:"showDateTime"`
	OSDX               int             `json:"osdX"`
	OSDY               int             `json:"osdY"`
	OSDType            int             `json:"osdType"` // 0..7 (0=YYYY-MM-DD, 1=MM-DD-YYYY, 4=DD-MM-YYYY, etc.)
	ShowWeek           bool            `json:"showWeek"`
	Hour12             bool            `json:"hour12"`
	OSDAttrib          int             `json:"osdAttrib"` // 1..4
	LogoOverlay        LogoOverlayInfo `json:"logoOverlay"`
	WatermarkSupported bool            `json:"watermarkSupported,omitempty"`
	WatermarkEnabled   *bool           `json:"watermarkEnabled,omitempty"`
	WatermarkText      string          `json:"watermarkText,omitempty"`
	FontSize           int             `json:"fontSize,omitempty"`
	TimeFormat         string          `json:"timeFormat,omitempty"`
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
	WatermarkEnabled   *bool   `json:"watermarkEnabled,omitempty"`
	WatermarkText      *string `json:"watermarkText,omitempty"`
	FontSize           *int    `json:"fontSize,omitempty"`
	TimeFormat         *string `json:"timeFormat,omitempty"`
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
	Supported      *bool    `json:"supported,omitempty"`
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
	Enabled          bool   `json:"enabled"`
	Online           bool   `json:"online"`
	DevStatus        int    `json:"devStatus"`
	Domain           string `json:"domain"`
	NetMode          int    `json:"netMode"`
	EnableTiming     bool   `json:"enableTiming"`
	HasVerifCode     bool   `json:"hasVerifCode"`
	CloudType        string `json:"cloudType,omitempty"` // "easy4ip" | "lechange"
	DevBind          bool   `json:"devBind,omitempty"`
	T2UEnabled       *bool  `json:"t2uEnabled,omitempty"`
	AuthorityLimited bool   `json:"authorityLimited,omitempty"`
}

// EzvizCloudUpdate carries partial updates for POST /api/ezviz-cloud and /api/cloud-p2p.
type EzvizCloudUpdate struct {
	Enabled      *bool   `json:"enabled,omitempty"`
	Domain       *string `json:"domain,omitempty"`
	NetMode      *int    `json:"netMode,omitempty"`
	EnableTiming *bool   `json:"enableTiming,omitempty"`
	VerifCode    *string `json:"verifCode,omitempty"` // Write-only; never echoed on GET
	CloudType    *string `json:"cloudType,omitempty"`
	T2UEnabled   *bool   `json:"t2uEnabled,omitempty"`
}

// EzvizCloudManager is an optional capability on Camera for EZVIZ / Hik-Connect cloud access.
type EzvizCloudManager interface {
	GetEzvizCloud(ctx context.Context) (EzvizCloudInfo, error)
	SetEzvizCloud(ctx context.Context, req EzvizCloudUpdate) (EzvizCloudInfo, error)
}

// UPnPPortMapping describes one active UPnP port forwarding entry.
type UPnPPortMapping struct {
	ServiceName string `json:"serviceName,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	InnerPort   int    `json:"innerPort"`
	OuterPort   int    `json:"outerPort"`
	Status      string `json:"status,omitempty"`
}

// NetworkAdvancedInfo is the canonical GET/read-back payload for /api/network-advanced.
type NetworkAdvancedInfo struct {
	RTSPPort                   int               `json:"rtspPort"`
	HTTPPort                   int               `json:"httpPort"`
	SDKPort                    int               `json:"sdkPort"`
	MTU                        int               `json:"mtu"`
	UPnPEnabled                bool              `json:"upnpEnabled"`
	NATEnabled                 bool              `json:"natEnabled"`
	RebootRequiredOnPortChange bool              `json:"rebootRequiredOnPortChange"`
	DVRIPPort                  int               `json:"dvripPort,omitempty"`
	HTTPSPort                  int               `json:"httpsPort,omitempty"`
	HTTPSEnabled               *bool             `json:"httpsEnabled,omitempty"`
	WebEnabled                 *bool             `json:"webEnabled,omitempty"`
	RTSPEnabled                *bool             `json:"rtspEnabled,omitempty"`
	DefaultInterface           string            `json:"defaultInterface,omitempty"`
	UPnPWorking                bool              `json:"upnpWorking,omitempty"`
	UPnPInnerIP                string            `json:"upnpInnerIP,omitempty"`
	UPnPOuterIP                string            `json:"upnpOuterIP,omitempty"`
	UPnPMappings               []UPnPPortMapping `json:"upnpMappings,omitempty"`
	AuthorityLimited           bool              `json:"authorityLimited,omitempty"`
}

// NetworkAdvancedUpdate carries partial updates for POST /api/network-advanced.
type NetworkAdvancedUpdate struct {
	RTSPPort     *int  `json:"rtspPort,omitempty"`
	HTTPPort     *int  `json:"httpPort,omitempty"`
	SDKPort      *int  `json:"sdkPort,omitempty"`
	MTU          *int  `json:"mtu,omitempty"`
	UPnPEnabled  *bool `json:"upnpEnabled,omitempty"`
	NATEnabled   *bool `json:"natEnabled,omitempty"`
	DVRIPPort    *int  `json:"dvripPort,omitempty"`
	HTTPSPort    *int  `json:"httpsPort,omitempty"`
	HTTPSEnabled *bool `json:"httpsEnabled,omitempty"`
	WebEnabled   *bool `json:"webEnabled,omitempty"`
	RTSPEnabled  *bool `json:"rtspEnabled,omitempty"`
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
	DeviceName           string   `json:"deviceName"`
	RecycleRecord        bool     `json:"recycleRecord"`
	CommuMode            int      `json:"commuMode"`
	WebAuth              int      `json:"webAuth"`
	RTSPAuth             int      `json:"rtspAuth"`
	TelnetEnabled        bool     `json:"telnetEnabled"`
	SSHEnabled           bool     `json:"sshEnabled"`
	SSHSupported         *bool    `json:"sshSupported,omitempty"`
	LoginLockEnabled     bool     `json:"loginLockEnabled"`
	StreamEncryptEnabled bool     `json:"streamEncryptEnabled"`
	AntiAttackEnabled    bool     `json:"antiAttackEnabled"`
	ONVIFEnabled         *bool    `json:"onvifEnabled,omitempty"`
	CGIEnabled           *bool    `json:"cgiEnabled,omitempty"`
	AccessFilterEnabled  *bool    `json:"accessFilterEnabled,omitempty"`
	AccessFilterType     string   `json:"accessFilterType,omitempty"`
	LockLoginTimes       int      `json:"lockLoginTimes,omitempty"`
	LoginFailLockTime    int      `json:"loginFailLockTime,omitempty"`
	AuthorityLimited     bool     `json:"authorityLimited,omitempty"`
	DeniedTables         []string `json:"deniedTables,omitempty"`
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
	ONVIFEnabled         *bool   `json:"onvifEnabled,omitempty"`
	CGIEnabled           *bool   `json:"cgiEnabled,omitempty"`
	AccessFilterEnabled  *bool   `json:"accessFilterEnabled,omitempty"`
	LockLoginTimes       *int    `json:"lockLoginTimes,omitempty"`
	LoginFailLockTime    *int    `json:"loginFailLockTime,omitempty"`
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
	Resolutions               []string `json:"resolutions"`
	VideoCodecs               []string `json:"videoCodecs"`
	AudioCodecs               []string `json:"audioCodecs"`
	VoiceTalkCodecs           []string `json:"voiceTalkCodecs"`
	HasWDR                    bool     `json:"hasWDR"`
	HasHLC                    bool     `json:"hasHLC"`
	HasSmartIR                bool     `json:"hasSmartIR"`
	HasPrivacyMask            bool     `json:"hasPrivacyMask"`
	HasLogoOverlay            bool     `json:"hasLogoOverlay"`
	ShowStringNumber          int      `json:"showStringNumber"`
	PTZSupported              bool     `json:"ptzSupported"`
	MaxPresets                int      `json:"maxPresets"`
	EventTypes                []string `json:"eventTypes"`
	QuotaRatioSupported       bool     `json:"quotaRatioSupported"`
	Vendor                    string   `json:"vendor,omitempty"`
	MaxPTZSpeed               int      `json:"maxPTZSpeed,omitempty"`
	SupportsDeterrenceLight   bool     `json:"supportsDeterrenceLight,omitempty"`
	SupportsDeterrenceSpeaker bool     `json:"supportsDeterrenceSpeaker,omitempty"`
	SupportsSMD               bool     `json:"supportsSMD,omitempty"`
	SupportsImouSmartTrack    bool     `json:"supportsImouSmartTrack,omitempty"`
	SupportsImouLensMask      bool     `json:"supportsImouLensMask,omitempty"`
	SupportsSMART             bool     `json:"supportsSMART,omitempty"`
	SupportsNVRChannels       bool     `json:"supportsNVRChannels,omitempty"`
	SupportsAuditLogs         bool     `json:"supportsAuditLogs,omitempty"`
	SupportsUsersSessions     bool     `json:"supportsUsersSessions,omitempty"`
	SupportsRecordSchedule    bool     `json:"supportsRecordSchedule"`
	SupportsSecurity          bool     `json:"supportsSecurity"`
	SupportsExceptions        bool     `json:"supportsExceptions"`
}

// CapabilitiesManager is an optional capability on Camera exposing per-SKU device abilities.
type CapabilitiesManager interface {
	GetDeviceCapabilities(ctx context.Context) (DeviceCapabilitiesInfo, error)
}

// --- SmartPSS Pure-Go DVRIP Suite Interfaces & Types ---

// PTZPresetInfo represents one saved PTZ preset point (1-based index).
type PTZPresetInfo struct {
	Index    int     `json:"index"`
	Name     string  `json:"name,omitempty"`
	Pan      float64 `json:"pan,omitempty"`
	Tilt     float64 `json:"tilt,omitempty"`
	Zoom     float64 `json:"zoom,omitempty"`
	StayTime int     `json:"stayTime,omitempty"`
	Speed    int     `json:"speed,omitempty"`
	Enabled  bool    `json:"enabled"`
}

// PTZPresetManager is an optional capability on Camera for listing saved PTZ presets.
type PTZPresetManager interface {
	GetPTZPresets(ctx context.Context, channel int) ([]PTZPresetInfo, error)
}

// HDDHealthInfo describes one physical storage device (SATA HDD or microSD/MMC)
// with S.M.A.R.T. health counters, thermal status, and SD CID metadata.
type HDDHealthInfo struct {
	Name                 string                 `json:"name"`
	Model                string                 `json:"model,omitempty"`
	Serial               string                 `json:"serial,omitempty"`
	Firmware             string                 `json:"firmware,omitempty"`
	Bus                  string                 `json:"bus,omitempty"`
	WorkGroup            string                 `json:"workGroup,omitempty"`
	CapacityMB           int64                  `json:"capacityMB"`
	UsedMB               int64                  `json:"usedMB,omitempty"`
	TemperatureC         int                    `json:"temperatureC"`
	PowerOnHours         int64                  `json:"powerOnHours"`
	ReallocatedSectors   int64                  `json:"reallocatedSectors"`
	PendingSectors       int64                  `json:"pendingSectors"`
	UncorrectableSectors int64                  `json:"uncorrectableSectors"`
	CRCErrors            int64                  `json:"crcErrors"`
	Health               string                 `json:"health"` // "healthy" | "warning" | "critical"
	HealthReason         string                 `json:"healthReason,omitempty"`
	SmartSupported       bool                   `json:"smartSupported,omitempty"`
	IsSD                 bool                   `json:"isSD"`
	SDCID                *dahua.SDCIDInfo       `json:"sdCid,omitempty"`
	Attributes           []dahua.SMARTAttribute `json:"attributes"`
}

// HDDHealthDevice is an optional capability on Camera for HDD S.M.A.R.T. & SD CID health.
type HDDHealthDevice interface {
	GetHDDHealth(ctx context.Context) ([]HDDHealthInfo, error)
}

// SystemTelemetryInfo reports live CPU%, memory usage, uptime, and hardware identity.
type SystemTelemetryInfo struct {
	CPUUsagePercent   int     `json:"cpuUsagePercent"`
	MemoryTotalMB     int64   `json:"memoryTotalMB"`
	MemoryFreeMB      int64   `json:"memoryFreeMB"`
	MemoryUsedMB      int64   `json:"memoryUsedMB,omitempty"`
	MemoryUsedPercent float64 `json:"memoryUsedPercent"`
	UptimeSeconds     int64   `json:"uptimeSeconds"`
	SerialNumber      string  `json:"serialNumber,omitempty"`
	DeviceType        string  `json:"deviceType,omitempty"`
	FirmwareVersion   string  `json:"firmwareVersion,omitempty"`
	Processor         string  `json:"processor,omitempty"`
	HasRTC            bool    `json:"hasRTC,omitempty"`
	AuthorityLimited  bool    `json:"authorityLimited,omitempty"`
}

// SystemTelemetryDevice is an optional capability on Camera for live CPU/RAM/uptime telemetry.
type SystemTelemetryDevice interface {
	GetSystemTelemetry(ctx context.Context) (SystemTelemetryInfo, error)
}

// SMDConfigInfo holds Smart Motion Detection (Human / Vehicle / Animal) settings.
type SMDConfigInfo struct {
	Enabled     bool   `json:"enabled"`
	Sensitivity string `json:"sensitivity"` // "Low" | "Middle" | "High"
	Human       bool   `json:"human"`
	Vehicle     bool   `json:"vehicle"`
	Animal      bool   `json:"animal"`
	Supported   bool   `json:"supported"`
	TableName   string `json:"tableName,omitempty"`
}

// SMDConfigUpdate carries partial updates for POST /api/smd.
type SMDConfigUpdate struct {
	Enabled     *bool   `json:"enabled,omitempty"`
	Sensitivity *string `json:"sensitivity,omitempty"`
	Human       *bool   `json:"human,omitempty"`
	Vehicle     *bool   `json:"vehicle,omitempty"`
	Animal      *bool   `json:"animal,omitempty"`
}

// SMDManager is an optional capability on Camera for Smart Motion Detection (SMD 4.0).
type SMDManager interface {
	GetSMD(ctx context.Context, channel int) (SMDConfigInfo, error)
	SetSMD(ctx context.Context, channel int, req SMDConfigUpdate) (SMDConfigInfo, error)
}

// DeterrenceInfo holds Active Deterrence (WhiteLight / Speaker) capabilities and live state.
type DeterrenceInfo struct {
	Supported        bool `json:"supported,omitempty"`
	SupportedLight   bool `json:"supportedLight"`
	SupportedSpeaker bool `json:"supportedSpeaker"`
	LightOn          bool `json:"lightOn"`
	SpeakerOn        bool `json:"speakerOn"`
}

// DeterrenceManager is an optional capability on Camera for Active Deterrence control.
type DeterrenceManager interface {
	GetDeterrence(ctx context.Context, channel int) (DeterrenceInfo, error)
	TriggerDeterrence(ctx context.Context, channel int, target string, enable bool) (DeterrenceInfo, error)
}

// ImouPTZExtrasInfo holds Imou auto-tracking (SmartTrack) and privacy lens mask (LensMask) state.
type ImouPTZExtrasInfo struct {
	SupportedSmartTrack bool `json:"supportedSmartTrack"`
	SupportedLensMask   bool `json:"supportedLensMask"`
	SmartTrack          bool `json:"smartTrack"`
	LensMask            bool `json:"lensMask"`
}

// ImouPTZExtrasUpdate carries partial updates for POST /api/ptz/imou-extras.
type ImouPTZExtrasUpdate struct {
	SmartTrack *bool `json:"smartTrack,omitempty"`
	LensMask   *bool `json:"lensMask,omitempty"`
}

// ImouPTZExtrasManager is an optional capability on Camera for Imou SmartTrack / LensMask.
type ImouPTZExtrasManager interface {
	GetImouPTZExtras(ctx context.Context, channel int) (ImouPTZExtrasInfo, error)
	SetImouPTZExtras(ctx context.Context, channel int, req ImouPTZExtrasUpdate) (ImouPTZExtrasInfo, error)
}

// NVRChannelLiveInfo is the sanitized live view of one NVR channel (NEVER includes password).
type NVRChannelLiveInfo struct {
	Channel       int    `json:"channel"`
	DeviceID      string `json:"deviceId,omitempty"`
	Name          string `json:"name,omitempty"`
	IP            string `json:"ip,omitempty"`
	Port          int    `json:"port,omitempty"`
	HTTPPort      int    `json:"httpPort,omitempty"`
	RTSPPort      int    `json:"rtspPort,omitempty"`
	Protocol      string `json:"protocol,omitempty"`
	Vendor        string `json:"vendor,omitempty"`
	DeviceType    string `json:"deviceType,omitempty"`
	Username      string `json:"username,omitempty"`
	Enable        bool   `json:"enable"`
	PoE           bool   `json:"poe,omitempty"`
	Status        string `json:"status"` // "Connected" | "Disconnected" | "Unconfigured"
	Online        bool   `json:"online"`
	VideoStandard string `json:"videoStandard,omitempty"`
	BitRateKbps   int    `json:"bitRateKbps,omitempty"`
}

// NVRChannelsLiveInfo aggregates NVR channel capacity and live connection state.
type NVRChannelsLiveInfo struct {
	TotalChannels  int                  `json:"totalChannels"`
	ActiveChannels int                  `json:"activeChannels"`
	CurLocal       int                  `json:"curLocal,omitempty"`
	CurRemote      int                  `json:"curRemote,omitempty"`
	Channels       []NVRChannelLiveInfo `json:"channels"`
}

// NVRDiscoveredCamera describes one IP camera discovered by the NVR on its LAN.
type NVRDiscoveredCamera struct {
	IP          string `json:"ip"`
	Port        int    `json:"port,omitempty"`
	HTTPPort    int    `json:"httpPort,omitempty"`
	RTSPPort    int    `json:"rtspPort,omitempty"`
	Vendor      string `json:"vendor,omitempty"`
	Model       string `json:"model,omitempty"`
	MAC         string `json:"mac,omitempty"`
	Serial      string `json:"serial,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Initialized bool   `json:"initialized,omitempty"`
}

// NVRChannelManageRequest describes an add/update/delete operation on one NVR IP camera slot.
type NVRChannelManageRequest struct {
	Action        string `json:"action"` // "add" | "update" | "delete"
	Channel       int    `json:"channel"`
	Name          string `json:"name,omitempty"`
	IP            string `json:"ip,omitempty"`
	Port          int    `json:"port,omitempty"`
	HTTPPort      int    `json:"httpPort,omitempty"`
	RTSPPort      int    `json:"rtspPort,omitempty"`
	Protocol      string `json:"protocol,omitempty"`
	Vendor        string `json:"vendor,omitempty"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"-"` // write-only secret; never serialized or logged
	RemoteChannel int    `json:"remoteChannel,omitempty"`
	Enable        *bool  `json:"enable,omitempty"`
}

// NVRChannelManager is an optional capability on Camera (NVR/XVR) for live channel
// inspection, LAN discovery, and add/update/delete channel management.
type NVRChannelManager interface {
	GetNVRChannelsLive(ctx context.Context) (NVRChannelsLiveInfo, error)
	DiscoverNVRCameras(ctx context.Context, ipBegin, ipEnd string, timeoutSeconds int) ([]NVRDiscoveredCamera, error)
	ManageNVRChannel(ctx context.Context, req NVRChannelManageRequest) error
}

// DeviceLogItem represents one sanitized audit/system log record from the device.
type DeviceLogItem struct {
	ID     int64  `json:"id,omitempty"`
	Time   string `json:"time"`
	Type   string `json:"type"`
	User   string `json:"user,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// DeviceLogReader is an optional capability on Camera for querying device audit logs.
type DeviceLogReader interface {
	QueryDeviceLogs(ctx context.Context, start, end time.Time, limit int) ([]DeviceLogItem, error)
}

// UsersSessionsInfo aggregates sanitized device users, groups, and active sessions
// (ZERO password hashes).
type UsersSessionsInfo struct {
	AuthorityLimited bool                      `json:"authorityLimited"`
	DeniedMethods    []string                  `json:"deniedMethods,omitempty"`
	Users            []dahua.DeviceUserInfo    `json:"users"`
	Groups           []dahua.DeviceUserGroup   `json:"groups"`
	Sessions         []dahua.ActiveUserSession `json:"sessions"`
}

// ManageUserRequest carries create/delete user parameters (Password is write-only).
type ManageUserRequest struct {
	Action        string   `json:"action"` // "create" | "delete"
	Name          string   `json:"name"`
	Password      string   `json:"-"` // write-only secret; never serialized or logged
	Group         string   `json:"group,omitempty"`
	Memo          string   `json:"memo,omitempty"`
	AuthorityList []string `json:"authorityList,omitempty"`
	Sharable      bool     `json:"sharable,omitempty"`
}

// UsersSessionsManager is an optional capability on Camera for inspecting accounts/sessions,
// kicking active sessions, and creating/deleting device users.
type UsersSessionsManager interface {
	GetUsersAndSessions(ctx context.Context) (UsersSessionsInfo, error)
	KickSession(ctx context.Context, sessionID int64) error
	ManageUser(ctx context.Context, req ManageUserRequest) error
}

// ConfigBackupInfo holds sanitized metadata from an exported configuration backup
// (raw backup bytes are NEVER exposed via JSON).
type ConfigBackupInfo struct {
	Format     string    `json:"format"`
	FileName   string    `json:"fileName,omitempty"`
	SizeBytes  int       `json:"sizeBytes"`
	SHA256     string    `json:"sha256"`
	Sections   []string  `json:"sections"`
	ExportedAt time.Time `json:"exportedAt"`
}

// ConfigBackupRestoreManager is an optional capability on Camera for configuration
// backup export and network-preserving selective factory restore.
type ConfigBackupRestoreManager interface {
	ExportConfigBackup(ctx context.Context) (ConfigBackupInfo, error)
	RestoreConfigSafe(ctx context.Context, preserveTables []string) ([]string, error)
}
