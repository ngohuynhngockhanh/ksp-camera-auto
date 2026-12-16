// Package livehub implements a fan-out 1-camera -> N-viewer realtime media hub
// with RAM-aware concurrency caps, IDR GOP caching, slow-viewer drop protection,
// and idle grace periods.
package livehub

import (
	"context"
	"errors"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// Typed hub errors returned by Hub.Subscribe and source factories.
var (
	ErrUnsupportedVendor = errors.New("livehub: vendor does not support realtime WS streaming yet")
	ErrDeviceNotFound    = errors.New("livehub: device not found")
	ErrTooManyStreams    = errors.New("livehub: maximum concurrent upstream camera streams reached")
	ErrTooManyViewers    = errors.New("livehub: maximum concurrent live viewers reached")
	ErrHubClosed         = errors.New("livehub: hub is closed")
)

// Binary WebSocket 1-byte framing tags shared between livehub and api_live_ws.
const (
	TagFMP4Init      byte = 0x01
	TagFMP4Chunk     byte = 0x02
	TagG711A         byte = 0x03
	TagG711U         byte = 0x04
	TagRawConfig     byte = 0x10
	TagRawVideoKey   byte = 0x11
	TagRawVideoDelta byte = 0x12
	TagRawAAC        byte = 0x13
)

// ViewerMode selects which wire encoding a subscriber receives.
type ViewerMode string

const (
	// ModeFMP4 delivers fMP4 init (0x01) + per-frame moof+mdat (0x02) + optional G.711 (0x03/0x04).
	ModeFMP4 ViewerMode = "fmp4"
	// ModeRaw delivers WebCodecs JSON config (0x10) + AVCC/HVCC video (0x11/0x12) + raw AAC/G.711.
	ModeRaw ViewerMode = "raw"
)

// StreamKey uniquely identifies one upstream camera stream (device, 0-based channel, stream subtype).
type StreamKey struct {
	DeviceID string
	Channel  int // 0-based channel
	Stream   int // 0=Main HD, 1=Sub1 SD, 2=Sub2
}

// StreamSource is the vendor-agnostic live media reader interface.
// Phase 2 wires Dahua DVRIP (*dahua.RealPlaySession); Phase 3 plugs in pure-Go RTSP.
type StreamSource interface {
	ReadFrame(ctx context.Context) (dahua.MediaFrame, error)
	MakeKeyFrame() error
	Close() error
}

// TransportReporter is optionally implemented by StreamSource implementations
// to report their active underlying transport protocol in StreamMeta telemetry.
type TransportReporter interface {
	Transport() string
}

// SourceFactory opens a new upstream StreamSource for the given StreamKey.
type SourceFactory func(ctx context.Context, key StreamKey) (StreamSource, error)

// Config tunes Hub resource caps and timers. Zero fields receive RAM-aware defaults.
type Config struct {
	// MaxStreams caps concurrent upstream HD main-stream camera connections (Stream == 0).
	// Defaults to 4 when system RAM <= 512 MB, 8 when <= 1350 MB, else 12.
	MaxStreams int
	// MaxSubStreams caps total concurrent upstream connections when subscribing to
	// lightweight Sub-Streams (Stream >= 1, e.g. 3x3 / 4x4 grids).
	// When MaxStreams is auto-sized, defaults to 10 (<=512 MB), 20 (<=1350 MB), else 32.
	// When MaxStreams > 0 is explicitly configured and MaxSubStreams <= 0, defaults to MaxStreams.
	MaxSubStreams int
	// MaxTotalViewers caps total active viewer subscriptions across all streams. Defaults to 64.
	MaxTotalViewers int
	// MaxViewersPerStream caps viewers sharing one upstream stream. Defaults to 8.
	MaxViewersPerStream int
	// ViewerQueueSize is the bounded per-viewer channel buffer. Defaults to 192.
	ViewerQueueSize int
	// MaxGOPBytes bounds cached GOP frames per main stream for instant join. Defaults to 512 KiB.
	MaxGOPBytes int
	// MaxSubGOPBytes bounds cached GOP frames per sub-stream (Stream >= 1). Defaults to 128 KiB.
	MaxSubGOPBytes int
	// IdleGrace keeps an upstream session alive after the last viewer disconnects. Defaults to 5s.
	IdleGrace time.Duration
	// KeyFrameCooldown rate-limits upstream MakeKeyFrame calls. Defaults to 2s.
	KeyFrameCooldown time.Duration
	// DialTimeout bounds how long a factory dial may take. Defaults to 12s.
	DialTimeout time.Duration
}

// Packet is a single immutable WebSocket-ready message emitted to a viewer.
type Packet struct {
	IsText     bool   // true => JSON text WS frame; false => binary tagged WS frame
	IsKeyframe bool   // true => IDR video keyframe
	IsControl  bool   // true => init/config/meta/error (delivered even while awaitingKey)
	Payload    []byte // immutable shared bytes
}

// StreamMeta is emitted as a JSON text control frame whenever codec/track metadata is discovered or changes.
type StreamMeta struct {
	Type        string `json:"type"`
	Codec       string `json:"codec"`
	CodecString string `json:"codecString,omitempty"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	FPS         int    `json:"fps"`
	AudioCodec  string `json:"audioCodec,omitempty"`
	AudioMIME   string `json:"audioMime,omitempty"`
	SampleRate  int    `json:"sampleRate,omitempty"`
	Channels    int    `json:"channels,omitempty"`
	Stream      int    `json:"stream"`
	Channel     int    `json:"channel"`
	Transport   string `json:"transport,omitempty"`
}

// RawConfig is the JSON payload carried inside binary tag 0x10 for WebCodecs VideoDecoder configuration.
type RawConfig struct {
	VideoCodec        string `json:"videoCodec"`
	DescriptionBase64 string `json:"descriptionBase64"`
	Width             int    `json:"width"`
	Height            int    `json:"height"`
	AudioCodec        string `json:"audioCodec,omitempty"`
	SampleRate        int    `json:"sampleRate,omitempty"`
	Channels          int    `json:"channels,omitempty"`
}

// StreamStats summarizes live stream throughput and viewer drop counters.
type StreamStats struct {
	FPS     float64 `json:"fps"`
	Kbps    float64 `json:"kbps"`
	Viewers int     `json:"viewers"`
	Dropped uint64  `json:"dropped"`
	Stream  int     `json:"stream"`
}

// HubStats summarizes overall hub utilization for diagnostics and tests.
type HubStats struct {
	ActiveStreams int
	TotalViewers  int
	MaxStreams    int
	MaxSubStreams int
	MaxViewers    int
}
