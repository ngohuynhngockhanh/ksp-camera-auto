package eventbus

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

// ErrFallbackToONVIF may be returned by a vendor-specific CollectorFunc to tell
// the Supervisor to immediately try the registered fallback collector (e.g.
// ONVIF PullPoint) without entering a retry backoff loop on the primary one.
var ErrFallbackToONVIF = errors.New("eventbus: fallback to secondary collector")

// ErrAuthFailed may be returned (or wrapped) by a CollectorFunc when a camera
// rejects credentials or reports an account lockout. The Supervisor immediately
// parks the device collector in Mode "auth_error" with zero retry attempts
// until device credentials change via SyncInventory().
var ErrAuthFailed = errors.New("camera authentication failed or account locked")

var authErrorSubstrings = []string{
	"unauthorized",
	"invalid password",
	"wrong password",
	"password error",
	"auth fail",
	"authentication fail",
	"login fail",
	"notauthorized",
	"locklefttime",
	"account locked",
	"user locked",
	"user has been locked",
	"user account locked",
	"temporarily locked",
	"errauthoritydenied",
	"authority denied",
	"-40404",
	"-40407",
	"268632079",
	"268632081",
}

var authErrorBoundedTokens = []string{
	"401",
	"ret=203",
	"ret=205",
	"ret=207",
}

// IsAuthError reports whether err indicates a camera authentication failure or
// account lockout across all 10 supported vendors. Explicit ErrFallbackToONVIF
// errors (such as TVT ONVIF-only ErrAuthorityDenied fallback) return false so
// legitimate protocol fallbacks are never misclassified as credential failures.
func IsAuthError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrFallbackToONVIF) {
		return false
	}
	if errors.Is(err, ErrAuthFailed) {
		return true
	}
	lower := strings.ToLower(err.Error())
	for _, sub := range authErrorSubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	for _, tok := range authErrorBoundedTokens {
		if containsBoundedAuthToken(lower, tok) {
			return true
		}
	}
	return false
}

func containsBoundedAuthToken(s, token string) bool {
	for i := 0; i < len(s); {
		idx := strings.Index(s[i:], token)
		if idx < 0 {
			return false
		}
		start := i + idx
		end := start + len(token)
		prevDigit := start > 0 && s[start-1] >= '0' && s[start-1] <= '9'
		nextDigit := end < len(s) && s[end] >= '0' && s[end] <= '9'
		// Avoid matching TCP port numbers like "10.0.0.1:401: connection refused".
		isPortLiteral := token == "401" && start > 0 && s[start-1] == ':' && end < len(s) && s[end] == ':'
		if !prevDigit && !nextDigit && !isPortLiteral {
			return true
		}
		i = start + 1
	}
	return false
}

// MQTTRelay is a decoupled multi-broker MQTT relay backend attached to Bus via
// SetMQTTRelay. Keeping this interface in eventbus avoids an import cycle with
// internal/mqttrelay.
type MQTTRelay interface {
	PublishEvent(ev Event, snapReady <-chan struct{}, getSnap func(string) ([]byte, bool))
	HasActiveProfiles() bool
	ConnectedCount() (connected, total int)
	Close()
}

// CollectorFunc runs a long-lived event stream or poll loop for a single device
// until ctx is cancelled or an unrecoverable connection error occurs.
//
// Implementations must respect ctx cancellation promptly, call onStatus when
// their mode/connectivity changes, and pass normalized events to emit.
type CollectorFunc func(
	ctx context.Context,
	dev config.Device,
	emit func(Event),
	onStatus func(mode string, connected bool, err error),
) error

// SnapshotFetcher fetches a single JPEG snapshot for (deviceID, channel).
// Channel is 1-based (0 for system-level / default channel).
type SnapshotFetcher func(ctx context.Context, deviceID string, channel int) ([]byte, error)

// Event represents a normalized AI or system alarm event emitted by a camera or NVR.
type Event struct {
	ID            string         `json:"id"`
	BoxID         string         `json:"box_id"`
	DeviceID      string         `json:"device_id"`
	DeviceName    string         `json:"device_name,omitempty"`
	Vendor        string         `json:"vendor"`
	Host          string         `json:"host"`
	Channel       int            `json:"channel"`                // 1-based channel number (0 for system-level)
	ChannelKey    string         `json:"channel_key,omitempty"`  // e.g. "CH2"
	ChannelName   string         `json:"channel_name,omitempty"` // e.g. "Camera"
	EventType     string         `json:"event_type"`             // canonical or legacy event type
	SubType       string         `json:"sub_type,omitempty"`
	RawSubType    string         `json:"raw_sub_type,omitempty"`
	State         string         `json:"state,omitempty"` // "start", "end", "pulse"
	Source        string         `json:"source"`          // "longpoll", "webhook", "audit", "stream", "onvif", "supervisor"
	Summary       string         `json:"summary,omitempty"`
	Timestamp     string         `json:"timestamp"`
	ReceivedAt    time.Time      `json:"received_at"`
	HasSnapshot   bool           `json:"has_snapshot,omitempty"`
	SnapshotURL   string         `json:"snapshot_url,omitempty"`
	SnapshotB64   string         `json:"snapshot_b64,omitempty"`
	BackgroundB64 string         `json:"background_b64,omitempty"`
	SnapshotBytes []byte         `json:"-"` // Optional raw JPEG bytes supplied in-process; never serialized
	Metadata      map[string]any `json:"metadata,omitempty"`
}

// CollectorStatus describes the live runtime state of one device collector
// managed by the Supervisor.
type CollectorStatus struct {
	DeviceID    string    `json:"device_id"`
	DeviceName  string    `json:"device_name,omitempty"`
	Vendor      string    `json:"vendor"`
	Host        string    `json:"host"`
	Mode        string    `json:"mode"`
	Connected   bool      `json:"connected"`
	LastEventAt time.Time `json:"last_event_at,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
	EventsTotal int64     `json:"events_total"`
	Reconnects  int64     `json:"reconnects"`
}

// Status summarizes the runtime health and counters of the Event Bus.
type Status struct {
	Enabled             bool              `json:"enabled"`
	BoxID               string            `json:"box_id"`
	PollIntervalSeconds int               `json:"poll_interval_seconds"`
	CooldownSeconds     int               `json:"cooldown_seconds"`
	CaptureSnapshots    bool              `json:"capture_snapshots"`
	MaxSnapshotCache    int               `json:"max_snapshot_cache"`
	SnapshotCacheCount  int               `json:"snapshot_cache_count"`
	SnapshotCacheBytes  int               `json:"snapshot_cache_bytes"`
	MQTTEnabled           bool              `json:"mqtt_enabled"`
	MQTTConnected         bool              `json:"mqtt_connected"`
	MQTTProfilesConnected int               `json:"mqtt_profiles_connected"`
	MQTTProfilesTotal     int               `json:"mqtt_profiles_total"`
	MQTTBroker            string            `json:"mqtt_broker"`
	MQTTTopicPrefix       string            `json:"mqtt_topic_prefix"`
	MQTTIncludeSnapshot   bool              `json:"mqtt_include_snapshot"`
	HubPushEnabled      bool              `json:"hub_push_enabled"`
	HubURL              string            `json:"hub_url,omitempty"`
	TelegramEnabled     bool              `json:"telegram_enabled"`
	TelegramSent        int64             `json:"telegram_sent"`
	WebhookEnabled      bool              `json:"webhook_enabled"`
	WebhookURL          string            `json:"webhook_url,omitempty"`
	WebhookSent         int64             `json:"webhook_sent"`
	TotalEvents         int64             `json:"total_events"`
	MQTTPublished       int64             `json:"mqtt_published"`
	HubPushed           int64             `json:"hub_pushed"`
	RetainedCount       int               `json:"retained_count"`
	LastEventAt         time.Time         `json:"last_event_at,omitempty"`
	Collectors          []CollectorStatus `json:"collectors,omitempty"`
}

// Canonical event type constants.
const (
	EventMotion        = "motion"
	EventHuman         = "human"
	EventVehicle       = "vehicle"
	EventPet           = "pet"
	EventFace          = "face"
	EventLPR           = "lpr"
	EventLineCross     = "line_cross"
	EventIntrusion     = "intrusion"
	EventRegionEnter   = "region_enter"
	EventRegionExit    = "region_exit"
	EventTamper        = "tamper"
	EventAudio         = "audio"
	EventIOAlarm       = "io_alarm"
	EventDiskFull      = "disk_full"
	EventDiskError     = "disk_error"
	EventVideoLoss     = "videoloss"
	EventCameraOffline   = "camera_offline"
	EventCameraOnline    = "camera_online"
	EventNetError        = "net_error"
	EventIllegalAccess   = "illegal_access"
	EventFire            = "fire"
	EventSmoke           = "smoke"
	EventFall            = "fall"
	EventTripwireCount   = "tripwire_count"
	EventLPRBarrier      = "lpr_barrier"
	EventHeatmapSnapshot = "heatmap_snapshot"
)

// Event state constants.
const (
	StateStart = "start"
	StateEnd   = "end"
	StatePulse = "pulse"
)

var canonicalEventSet = map[string]struct{}{
	EventMotion:        {},
	EventHuman:         {},
	EventVehicle:       {},
	EventPet:           {},
	EventFace:          {},
	EventLPR:           {},
	EventLineCross:     {},
	EventIntrusion:     {},
	EventRegionEnter:   {},
	EventRegionExit:    {},
	EventTamper:        {},
	EventAudio:         {},
	EventIOAlarm:       {},
	EventDiskFull:      {},
	EventDiskError:     {},
	EventVideoLoss:     {},
	EventCameraOffline:   {},
	EventCameraOnline:    {},
	EventNetError:        {},
	EventIllegalAccess:   {},
	EventFire:            {},
	EventSmoke:           {},
	EventFall:            {},
	EventTripwireCount:   {},
	EventLPRBarrier:      {},
	EventHeatmapSnapshot: {},
}

// CanonicalEventTypes returns the full ordered list of canonical event types.
func CanonicalEventTypes() []string {
	return []string{
		EventMotion,
		EventHuman,
		EventVehicle,
		EventPet,
		EventFace,
		EventLPR,
		EventLineCross,
		EventIntrusion,
		EventRegionEnter,
		EventRegionExit,
		EventTamper,
		EventAudio,
		EventIOAlarm,
		EventDiskFull,
		EventDiskError,
		EventVideoLoss,
		EventCameraOffline,
		EventCameraOnline,
		EventNetError,
		EventIllegalAccess,
		EventFire,
		EventSmoke,
		EventFall,
		EventTripwireCount,
		EventLPRBarrier,
		EventHeatmapSnapshot,
	}
}

// IsCanonicalEventType reports whether s is one of the 26 canonical event types.
func IsCanonicalEventType(s string) bool {
	_, ok := canonicalEventSet[s]
	return ok
}

// NormalizeEventState maps vendor state strings onto "start", "end", or "pulse".
func NormalizeEventState(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "pulse", "event", "trigger", "triggered", "instant", "once":
		return StatePulse
	case "start", "active", "begin", "on", "true", "1", "alarm", "open":
		return StateStart
	case "end", "stop", "stopped", "inactive", "off", "false", "0", "clear", "cleared", "close", "normal", "recover":
		return StateEnd
	default:
		return StatePulse
	}
}

var eventAliasMap = map[string]string{
	// Motion
	"motion":               EventMotion,
	"vmd":                  EventMotion,
	"md":                   EventMotion,
	"videomotion":          EventMotion,
	"video_motion":         EventMotion,
	"motiondetection":      EventMotion,
	"motion_detection":     EventMotion,
	"motiondetect":         EventMotion,
	"motion_detect":        EventMotion,
	"motionalarm":          EventMotion,
	"motion_alarm":         EventMotion,
	"mdalarm":              EventMotion,
	"md_alarm":             EventMotion,
	"localmotion":          EventMotion,
	"videomotiondetect":    EventMotion,
	"cellmotiondetector":   EventMotion,
	"smartmotion":          EventMotion,
	"smartmotiondetection": EventMotion,

	// Human
	"human":              EventHuman,
	"person":             EventHuman,
	"pedestrian":         EventHuman,
	"humanoid":           EventHuman,
	"human_form":         EventHuman,
	"humanform":          EventHuman,
	"humanformdetection": EventHuman,
	"humanformalarmon":   EventHuman,
	"humanformalarmoff":  EventHuman,
	"humanformalarm":     EventHuman,
	"human_detect":       EventHuman,
	"humandetect":        EventHuman,
	"humandetection":     EventHuman,
	"human_detection":    EventHuman,
	"persondetect":       EventHuman,
	"persondetection":    EventHuman,
	"person_detection":   EventHuman,
	"peopledetector":     EventHuman,
	"people":             EventHuman,
	"bodydetection":      EventHuman,
	"smd_human":          EventHuman,
	"smdhuman":           EventHuman,
	"smartmotionhuman":   EventHuman,
	"human_vehicle":      EventHuman,
	"humanvehicle":       EventHuman,
	"pd":                 EventHuman,
	"ivshuman":           EventHuman,
	"humanrecognition":   EventHuman,
	"humantracking":      EventHuman,
	"peoplecounting":     EventHuman,

	// Vehicle
	"vehicle":              EventVehicle,
	"car":                  EventVehicle,
	"motor":                EventVehicle,
	"motorvehicle":         EventVehicle,
	"motor_vehicle":        EventVehicle,
	"nonmotorvehicle":      EventVehicle,
	"vehicledetect":        EventVehicle,
	"vehicledetection":     EventVehicle,
	"vehicle_detection":    EventVehicle,
	"vehicledetector":      EventVehicle,
	"smd_vehicle":          EventVehicle,
	"smdvehicle":           EventVehicle,
	"smartmotionvehicle":   EventVehicle,
	"vehicleregion":        EventVehicle,
	"vehiclecrossboundary": EventVehicle,
	"vd":                   EventVehicle,

	// Pet
	"pet":              EventPet,
	"animal":           EventPet,
	"petdetect":        EventPet,
	"petdetection":     EventPet,
	"pet_detection":    EventPet,
	"animaldetect":     EventPet,
	"animaldetection":  EventPet,
	"animal_detection": EventPet,

	// Face
	"face":             EventFace,
	"facedetect":       EventFace,
	"facedetection":    EventFace,
	"face_detection":   EventFace,
	"facerecognition":  EventFace,
	"face_recognition": EventFace,
	"facecapture":      EventFace,
	"face_capture":     EventFace,
	"facedetector":     EventFace,
	"facesnap":         EventFace,
	"fd":               EventFace,
	"fr":               EventFace,

	// LPR / License Plate
	"lpr":                     EventLPR,
	"anpr":                    EventLPR,
	"plate":                   EventLPR,
	"licenseplate":            EventLPR,
	"license_plate":           EventLPR,
	"licenseplatedetection":   EventLPR,
	"license_plate_detection": EventLPR,
	"platenumber":             EventLPR,
	"platerecognition":        EventLPR,
	"plate_recognition":       EventLPR,
	"platedetection":          EventLPR,
	"plate_detection":         EventLPR,
	"vehicleplate":            EventLPR,
	"lpd":                     EventLPR,

	// Line Crossing
	"line_cross":             EventLineCross,
	"linecross":              EventLineCross,
	"linecrossing":           EventLineCross,
	"line_crossing":          EventLineCross,
	"tripwire":               EventLineCross,
	"crossline":              EventLineCross,
	"cross_line":             EventLineCross,
	"crosslinedetection":     EventLineCross,
	"linedetection":          EventLineCross,
	"line_detection":         EventLineCross,
	"linedetector":           EventLineCross,
	"crossboundary":          EventLineCross,
	"cross_boundary":         EventLineCross,
	"crossboundarydetection": EventLineCross,
	"perimeter_line":         EventLineCross,
	"lcd":                    EventLineCross,
	"crossed":                EventLineCross,

	// Intrusion
	"intrusion":            EventIntrusion,
	"fielddetection":       EventIntrusion,
	"field_detection":      EventIntrusion,
	"fielddetector":        EventIntrusion,
	"regionintrusion":      EventIntrusion,
	"region_intrusion":     EventIntrusion,
	"regiondetection":      EventIntrusion,
	"region_detection":     EventIntrusion,
	"perimeter":            EventIntrusion,
	"perimeter_intrusion":  EventIntrusion,
	"perimeterprotection":  EventIntrusion,
	"crossregion":          EventIntrusion,
	"crossregiondetection": EventIntrusion,
	"area_intrusion":       EventIntrusion,
	"areaintrusion":        EventIntrusion,
	"areadetection":        EventIntrusion,
	"smd_alarm_area":       EventIntrusion,
	"pid":                  EventIntrusion,
	"loitering":            EventIntrusion,
	"objectsinside":        EventIntrusion,

	// Region Enter
	"region_enter":    EventRegionEnter,
	"regionenter":     EventRegionEnter,
	"regionentrance":  EventRegionEnter,
	"region_entrance": EventRegionEnter,
	"enterarea":       EventRegionEnter,
	"enter_area":      EventRegionEnter,
	"zoneenter":       EventRegionEnter,
	"zone_enter":      EventRegionEnter,
	"areaenter":       EventRegionEnter,

	// Region Exit
	"region_exit":    EventRegionExit,
	"regionexit":     EventRegionExit,
	"regionexiting":  EventRegionExit,
	"region_exiting": EventRegionExit,
	"exitarea":       EventRegionExit,
	"exit_area":      EventRegionExit,
	"leavearea":      EventRegionExit,
	"leave_area":     EventRegionExit,
	"zoneexit":       EventRegionExit,
	"zone_exit":      EventRegionExit,
	"areaexit":       EventRegionExit,

	// Tamper
	"tamper":           EventTamper,
	"tampering":        EventTamper,
	"tamperdetection":  EventTamper,
	"tamper_detection": EventTamper,
	"tamperdetector":   EventTamper,
	"videotamper":      EventTamper,
	"video_tamper":     EventTamper,
	"videoblind":       EventTamper,
	"video_blind":      EventTamper,
	"blinddetect":      EventTamper,
	"blind_detect":     EventTamper,
	"shelteralarm":     EventTamper,
	"shelter":          EventTamper,
	"defocus":          EventTamper,
	"scenechange":      EventTamper,
	"scene_change":     EventTamper,

	// Audio
	"audio":           EventAudio,
	"sound":           EventAudio,
	"audioalarm":      EventAudio,
	"audio_alarm":     EventAudio,
	"audioexception":  EventAudio,
	"audio_exception": EventAudio,
	"audioabnormal":   EventAudio,
	"audio_abnormal":  EventAudio,
	"audiodetect":     EventAudio,
	"audiodetection":  EventAudio,
	"audio_detection": EventAudio,
	"audioanalytics":  EventAudio,
	"sounddetection":  EventAudio,
	"sound_detection": EventAudio,
	"abnormalaudio":   EventAudio,
	"cry":             EventAudio,
	"babydetect":      EventAudio,

	// IO Alarm
	"io_alarm":       EventIOAlarm,
	"ioalarm":        EventIOAlarm,
	"io":             EventIOAlarm,
	"alarm_in":       EventIOAlarm,
	"alarmin":        EventIOAlarm,
	"alarminput":     EventIOAlarm,
	"alarm_input":    EventIOAlarm,
	"localalarm":     EventIOAlarm,
	"local_alarm":    EventIOAlarm,
	"digitalinput":   EventIOAlarm,
	"digital_input":  EventIOAlarm,
	"externalalarm":  EventIOAlarm,
	"external_alarm": EventIOAlarm,
	"pir":            EventIOAlarm,
	"piralarm":       EventIOAlarm,
	"pir_alarm":      EventIOAlarm,
	"sensor":         EventIOAlarm,
	"iot_defense":    EventIOAlarm,
	"iotdefense":     EventIOAlarm,
	"doorbell":       EventIOAlarm,

	// Disk Full
	"disk_full":       EventDiskFull,
	"diskfull":        EventDiskFull,
	"hddfull":         EventDiskFull,
	"hdd_full":        EventDiskFull,
	"storagefull":     EventDiskFull,
	"storage_full":    EventDiskFull,
	"storagelowspace": EventDiskFull,
	"sd_full":         EventDiskFull,
	"sdfull":          EventDiskFull,

	// Disk Error
	"disk_error":      EventDiskError,
	"diskerror":       EventDiskError,
	"hdderror":        EventDiskError,
	"hdd_error":       EventDiskError,
	"disk_nodisk":     EventDiskError,
	"nodisk":          EventDiskError,
	"no_disk":         EventDiskError,
	"diskunformatted": EventDiskError,
	"storagenotexist": EventDiskError,
	"storageerror":    EventDiskError,
	"storage_error":   EventDiskError,
	"storagefailure":  EventDiskError,
	"storage_failure": EventDiskError,
	"disk_abnormal":   EventDiskError,
	"hdd_abnormal":    EventDiskError,
	"sd_error":        EventDiskError,
	"sderror":         EventDiskError,
	"disk":            EventDiskError,
	"diskfault":       EventDiskError,

	// Video Loss
	"videoloss":   EventVideoLoss,
	"video_loss":  EventVideoLoss,
	"videolost":   EventVideoLoss,
	"video_lost":  EventVideoLoss,
	"signalloss":  EventVideoLoss,
	"signal_loss": EventVideoLoss,
	"novideo":     EventVideoLoss,
	"no_video":    EventVideoLoss,

	// Camera Offline / Online
	"camera_offline":    EventCameraOffline,
	"offline":           EventCameraOffline,
	"device_offline":    EventCameraOffline,
	"disconnect":        EventCameraOffline,
	"disconnected":      EventCameraOffline,
	"camera_disconnect": EventCameraOffline,
	"net_disconnect":    EventCameraOffline,

	"camera_online":    EventCameraOnline,
	"online":           EventCameraOnline,
	"device_online":    EventCameraOnline,
	"reconnect":        EventCameraOnline,
	"reconnected":      EventCameraOnline,
	"connected":        EventCameraOnline,
	"camera_reconnect": EventCameraOnline,

	// Network Error
	"net_error":            EventNetError,
	"neterror":             EventNetError,
	"network_error":        EventNetError,
	"networkerror":         EventNetError,
	"netbroken":            EventNetError,
	"net_broken":           EventNetError,
	"netabort":             EventNetError,
	"netfault":             EventNetError,
	"ipconflict":           EventNetError,
	"ip_conflict":          EventNetError,
	"netipconflict":        EventNetError,
	"nicbroken":            EventNetError,
	"network_disconnected": EventNetError,

	// Illegal Access
	"illegal_access":      EventIllegalAccess,
	"illegalaccess":       EventIllegalAccess,
	"illaccess":           EventIllegalAccess,
	"login_fail":          EventIllegalAccess,
	"loginfail":           EventIllegalAccess,
	"login_failed":        EventIllegalAccess,
	"auth_fail":           EventIllegalAccess,
	"authfail":            EventIllegalAccess,
	"unauthorized_access": EventIllegalAccess,
	"account_locked":      EventIllegalAccess,

	// AI Edge: Fire & Smoke
	"fire":            EventFire,
	"firedetect":      EventFire,
	"fire_detect":     EventFire,
	"firedetection":   EventFire,
	"fire_detection":  EventFire,
	"firealarm":       EventFire,
	"fire_alarm":      EventFire,
	"flame":           EventFire,
	"flamedetection":  EventFire,
	"flame_detection": EventFire,

	"smoke":           EventSmoke,
	"smokedetect":     EventSmoke,
	"smoke_detect":    EventSmoke,
	"smokedetection":  EventSmoke,
	"smoke_detection": EventSmoke,
	"smokealarm":      EventSmoke,
	"smoke_alarm":     EventSmoke,

	// AI Edge: Fall Detection
	"fall":           EventFall,
	"fallen":         EventFall,
	"falldown":       EventFall,
	"fall_down":      EventFall,
	"falldetect":     EventFall,
	"fall_detect":    EventFall,
	"falldetection":  EventFall,
	"fall_detection": EventFall,
	"personfall":     EventFall,
	"person_fall":    EventFall,
	"humanfall":      EventFall,
	"human_fall":     EventFall,

	// AI Edge: 2-Way Tripwire Counter
	"tripwire_count": EventTripwireCount,
	"tripwirecount":  EventTripwireCount,
	"line_count":     EventTripwireCount,
	"linecount":      EventTripwireCount,
	"inout_count":    EventTripwireCount,
	"inoutcount":     EventTripwireCount,
	"cross_count":    EventTripwireCount,
	"crosscount":     EventTripwireCount,

	// AI Edge: LPR Barrier Decision
	"lpr_barrier":     EventLPRBarrier,
	"lprbarrier":      EventLPRBarrier,
	"plate_barrier":   EventLPRBarrier,
	"platebarrier":    EventLPRBarrier,
	"barrier_lpr":     EventLPRBarrier,
	"barrierlpr":      EventLPRBarrier,
	"barrier_trigger": EventLPRBarrier,
	"barriertrigger":  EventLPRBarrier,

	// AI Edge: 16x9 Heatmap Snapshot
	"heatmap_snapshot": EventHeatmapSnapshot,
	"heatmapsnapshot":  EventHeatmapSnapshot,
	"heatmap":          EventHeatmapSnapshot,
	"heat_map":         EventHeatmapSnapshot,
	"heatmap_16x9":     EventHeatmapSnapshot,
	"heatmap16x9":      EventHeatmapSnapshot,
}

// NormalizeEventType maps vendor-specific event strings and ONVIF topics onto
// the canonical EventBus V2 event type set. Unknown non-empty strings are
// returned cleaned in lowercase snake/raw form so custom event types are never lost.
func NormalizeEventType(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "unknown"
	}
	lower := strings.ToLower(s)
	if _, ok := canonicalEventSet[lower]; ok {
		return lower
	}

	// Direct lookup (raw lowercase and compact punctuation-stripped form).
	if canon, ok := eventAliasMap[lower]; ok {
		return canon
	}
	compact := compactEventKey(lower)
	if canon, ok := eventAliasMap[compact]; ok {
		return canon
	}

	// Handle slash-delimited ONVIF/vendor topic paths (e.g.
	// "tns1:RuleEngine/CellMotionDetector/Motion" or "tns1:VideoSource/SignalLoss").
	if strings.Contains(lower, "/") || strings.Contains(lower, ":") {
		parts := strings.Split(lower, "/")
		// Inspect from most specific segment backwards, stripping XML namespace prefixes.
		for i := len(parts) - 1; i >= 0; i-- {
			seg := parts[i]
			if idx := strings.LastIndex(seg, ":"); idx >= 0 {
				seg = seg[idx+1:]
			}
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			if canon, ok := eventAliasMap[seg]; ok {
				return canon
			}
			if canon, ok := eventAliasMap[compactEventKey(seg)]; ok {
				return canon
			}
		}
		// Check joined last two segments (e.g. "linedetector/crossed" or "videosource/signalloss").
		if len(parts) >= 2 {
			a := stripNS(parts[len(parts)-2])
			b := stripNS(parts[len(parts)-1])
			if canon, ok := eventAliasMap[compactEventKey(a+"_"+b)]; ok {
				return canon
			}
			if canon, ok := eventAliasMap[compactEventKey(a)]; ok {
				return canon
			}
		}
	}

	// Substring heuristics for compound vendor names (e.g. "CrossRegionDetection",
	// "SmartMotionHuman", "VideoBlindAlarm", "HumanFormAlarmOn").
	switch {
	case strings.Contains(compact, "camerareg") || strings.Contains(compact, "cameraoffline"):
		return EventCameraOffline
	case strings.Contains(compact, "cameraonline"):
		return EventCameraOnline
	case strings.Contains(compact, "heatmap"):
		return EventHeatmapSnapshot
	case strings.Contains(compact, "lprbarrier") || strings.Contains(compact, "platebarrier") || strings.Contains(compact, "barrierlpr") || strings.Contains(compact, "barriertrigger"):
		return EventLPRBarrier
	case strings.Contains(compact, "tripwirecount") || strings.Contains(compact, "linecount") || strings.Contains(compact, "inoutcount") || strings.Contains(compact, "crosscount"):
		return EventTripwireCount
	case strings.Contains(compact, "smoke"):
		return EventSmoke
	case strings.Contains(compact, "firedetect") || strings.Contains(compact, "firealarm") || strings.Contains(compact, "flame"):
		return EventFire
	case strings.Contains(compact, "falldown") || strings.Contains(compact, "falldetect") || strings.Contains(compact, "personfall") || strings.Contains(compact, "humanfall"):
		return EventFall
	case strings.Contains(compact, "regionenter") || strings.Contains(compact, "regionentrance") || strings.Contains(compact, "enterarea"):
		return EventRegionEnter
	case strings.Contains(compact, "regionexit") || strings.Contains(compact, "regionexiting") || strings.Contains(compact, "exitarea") || strings.Contains(compact, "leavearea"):
		return EventRegionExit
	case strings.Contains(compact, "linecross") || strings.Contains(compact, "crossline") || strings.Contains(compact, "tripwire") || strings.Contains(compact, "crossboundary") || strings.Contains(compact, "linedetect"):
		return EventLineCross
	case strings.Contains(compact, "intrusion") || strings.Contains(compact, "fielddetect") || strings.Contains(compact, "perimeter") || strings.Contains(compact, "crossregion") || strings.Contains(compact, "regiondetect"):
		return EventIntrusion
	case strings.Contains(compact, "plate") || strings.Contains(compact, "anpr") || strings.Contains(compact, "lpr"):
		return EventLPR
	case strings.Contains(compact, "face"):
		return EventFace
	case strings.Contains(compact, "vehicle") && !strings.Contains(compact, "human"):
		return EventVehicle
	case strings.Contains(compact, "human") || strings.Contains(compact, "person") || strings.Contains(compact, "people") || strings.Contains(compact, "pedestrian"):
		return EventHuman
	case strings.Contains(compact, "pet") || strings.Contains(compact, "animal"):
		return EventPet
	case strings.Contains(compact, "tamper") || strings.Contains(compact, "blind") || strings.Contains(compact, "shelter") || strings.Contains(compact, "defocus"):
		return EventTamper
	case strings.Contains(compact, "videoloss") || strings.Contains(compact, "videolost") || strings.Contains(compact, "signalloss"):
		return EventVideoLoss
	case strings.Contains(compact, "diskfull") || strings.Contains(compact, "hddfull") || strings.Contains(compact, "storagefull") || strings.Contains(compact, "sdfull"):
		return EventDiskFull
	case strings.Contains(compact, "disk") || strings.Contains(compact, "hdd") || strings.Contains(compact, "storagefailure") || strings.Contains(compact, "storageerror"):
		return EventDiskError
	case strings.Contains(compact, "illegalaccess") || strings.Contains(compact, "illaccess") || strings.Contains(compact, "loginfail") || strings.Contains(compact, "authfail"):
		return EventIllegalAccess
	case strings.Contains(compact, "neterror") || strings.Contains(compact, "netbroken") || strings.Contains(compact, "ipconflict") || strings.Contains(compact, "networkerror"):
		return EventNetError
	case strings.Contains(compact, "audio") || strings.Contains(compact, "sound"):
		return EventAudio
	case strings.Contains(compact, "digitalinput") || strings.Contains(compact, "alarmin") || strings.Contains(compact, "localalarm") || strings.Contains(compact, "ioalarm") || strings.Contains(compact, "pir"):
		return EventIOAlarm
	case strings.Contains(compact, "motion") || strings.Contains(compact, "vmd"):
		return EventMotion
	}

	return lower
}

func stripNS(seg string) string {
	if idx := strings.LastIndex(seg, ":"); idx >= 0 {
		seg = seg[idx+1:]
	}
	return strings.TrimSpace(seg)
}

func compactEventKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// matchesEventTypeFilter reports whether evType matches any entry in filter.
// An empty filter matches all event types.
func matchesEventTypeFilter(evType string, filter []string) bool {
	if len(filter) == 0 {
		return true
	}
	evCanon := NormalizeEventType(evType)
	for _, raw := range filter {
		f := strings.TrimSpace(raw)
		if f == "" {
			continue
		}
		if f == "*" || strings.EqualFold(f, "all") {
			return true
		}
		if strings.EqualFold(evType, f) {
			return true
		}
		fCanon := NormalizeEventType(f)
		if evCanon == fCanon {
			return true
		}
	}
	return false
}

func cloneEventsConfig(cfg config.EventsConfig) config.EventsConfig {
	out := cfg
	if len(cfg.TelegramEventTypes) > 0 {
		out.TelegramEventTypes = append([]string(nil), cfg.TelegramEventTypes...)
	}
	if len(cfg.WebhookEventTypes) > 0 {
		out.WebhookEventTypes = append([]string(nil), cfg.WebhookEventTypes...)
	}
	if len(cfg.DisabledDevices) > 0 {
		out.DisabledDevices = append([]string(nil), cfg.DisabledDevices...)
	}
	return out
}
