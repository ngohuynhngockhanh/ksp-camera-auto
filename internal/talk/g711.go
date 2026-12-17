// Package talk implements pure-Go (CGO_ENABLED=0) 2-way audio Push-to-Talk (PTT),
// multi-camera broadcast fan-out, and deterrence alert tone generation across
// ONVIF RTSP Backchannel, Hikvision ISAPI TwoWayAudio, Dahua DVRIP, and
// Xiongmai Sofia OPTalk transports.
package talk

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Codec identifies an audio wire encoding used by 2-way talk sessions.
type Codec string

const (
	// CodecPCMA is ITU-T G.711 A-law (8 kHz mono, RTP payload type 8).
	CodecPCMA Codec = "pcma"
	// CodecPCMU is ITU-T G.711 u-law (8 kHz mono, RTP payload type 0).
	CodecPCMU Codec = "pcmu"
	// CodecPCM16 is signed 16-bit little-endian linear PCM (browser AudioWorklet input).
	CodecPCM16 Codec = "pcm16"
)

// DefaultSampleRate is the telephony sample rate required by G.711 camera speakers.
const DefaultSampleRate = 8000

// DefaultFrameSamples is 20ms at 8 kHz (160 samples = 160 G.711 bytes = 320 PCM16 bytes).
const DefaultFrameSamples = 160

// TransportKind identifies a pure-Go talk wire protocol.
type TransportKind string

const (
	TransportRTSPBackchannel TransportKind = "rtsp_backchannel"
	TransportHikISAPI        TransportKind = "hik_isapi"
	TransportDahuaDVRIP      TransportKind = "dahua_dvrip"
	TransportXMeyeOPTalk     TransportKind = "xmeye_optalk"
)

// Common talk errors.
var (
	ErrBackchannelUnsupported = errors.New("talk: device does not advertise an ONVIF RTSP audio backchannel")
	ErrSessionClosed          = errors.New("talk: session is closed")
	ErrTooManyTargets         = errors.New("talk: broadcast target count exceeds limit")
	ErrNoActiveTargets        = errors.New("talk: no targets accepted the talk session")
	ErrUnsupportedCodec       = errors.New("talk: unsupported audio codec")
)

// Session represents an open 2-way audio transmit session to a single camera.
type Session interface {
	Transport() TransportKind
	Codec() Codec
	SampleRate() int
	// WriteAudio sends G.711 bytes encoded in Session.Codec() to the device.
	WriteAudio(ctx context.Context, g711 []byte) error
	Close() error
}

// NormalizeCodec canonicalizes user/SDP codec strings to CodecPCMA, CodecPCMU, or CodecPCM16.
func NormalizeCodec(raw string) Codec {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "pcma", "alaw", "a-law", "g711a", "g.711a", "g711alaw", "g.711alaw", "g711_alaw":
		return CodecPCMA
	case "pcmu", "ulaw", "u-law", "mulaw", "mu-law", "g711u", "g.711u", "g711ulaw", "g.711ulaw", "g711_ulaw":
		return CodecPCMU
	case "pcm16", "pcm", "l16", "s16le", "linear":
		return CodecPCM16
	default:
		return CodecPCMA
	}
}

// RTPPayloadType returns the RFC 3551 static payload type for G.711 codecs.
func (c Codec) RTPPayloadType() uint8 {
	if c == CodecPCMU {
		return 0
	}
	return 8 // PCMA default
}

// EncodeALawSample converts one 16-bit signed linear PCM sample to ITU-T G.711 A-law.
func EncodeALawSample(pcm int16) byte {
	var sign int
	mag := int(pcm)
	if mag >= 0 {
		sign = 0x80
	} else {
		mag = -mag
		if mag > 32767 {
			mag = 32767
		}
	}

	var comp int
	if mag >= 256 {
		exp := 7
		for mask := 0x4000; (mag&mask) == 0 && exp > 1; exp, mask = exp-1, mask>>1 {
		}
		mant := (mag >> (exp + 3)) & 0x0F
		comp = (exp << 4) | mant
	} else {
		comp = mag >> 4
	}
	return byte(sign|comp) ^ 0x55
}

// DecodeALawSample converts one ITU-T G.711 A-law byte to 16-bit signed linear PCM.
func DecodeALawSample(alaw byte) int16 {
	v := alaw ^ 0x55
	sign := v & 0x80
	seg := (v >> 4) & 0x07
	quant := int(v & 0x0F)

	var t int
	if seg == 0 {
		t = (quant << 4) + 8
	} else {
		t = ((quant << 4) + 0x108) << (seg - 1)
	}
	if sign != 0 {
		return int16(t)
	}
	return int16(-t)
}

// EncodeMuLawSample converts one 16-bit signed linear PCM sample to ITU-T G.711 u-law.
func EncodeMuLawSample(pcm int16) byte {
	const (
		mulawBias = 0x84
		mulawClip = 32635
	)
	var sign int
	mag := int(pcm)
	if mag < 0 {
		sign = 0x80
		mag = -mag
	}
	if mag > mulawClip {
		mag = mulawClip
	}
	mag += mulawBias

	exp := 7
	for mask := 0x4000; (mag&mask) == 0 && exp > 0; exp, mask = exp-1, mask>>1 {
	}
	mant := (mag >> (exp + 3)) & 0x0F
	return ^byte(sign | (exp << 4) | mant)
}

// DecodeMuLawSample converts one ITU-T G.711 u-law byte to 16-bit signed linear PCM.
func DecodeMuLawSample(ulaw byte) int16 {
	const mulawBias = 0x84
	v := ^ulaw
	sign := v & 0x80
	exp := (v >> 4) & 0x07
	mant := int(v & 0x0F)

	t := ((mant << 3) + mulawBias) << exp
	t -= mulawBias
	if sign != 0 {
		return int16(-t)
	}
	return int16(t)
}

// EncodeALaw encodes a slice of signed PCM16 samples into G.711 A-law bytes.
func EncodeALaw(pcm []int16) []byte {
	out := make([]byte, len(pcm))
	for i, s := range pcm {
		out[i] = EncodeALawSample(s)
	}
	return out
}

// DecodeALaw decodes G.711 A-law bytes into signed PCM16 samples.
func DecodeALaw(alaw []byte) []int16 {
	out := make([]int16, len(alaw))
	for i, b := range alaw {
		out[i] = DecodeALawSample(b)
	}
	return out
}

// EncodeMuLaw encodes a slice of signed PCM16 samples into G.711 u-law bytes.
func EncodeMuLaw(pcm []int16) []byte {
	out := make([]byte, len(pcm))
	for i, s := range pcm {
		out[i] = EncodeMuLawSample(s)
	}
	return out
}

// DecodeMuLaw decodes G.711 u-law bytes into signed PCM16 samples.
func DecodeMuLaw(ulaw []byte) []int16 {
	out := make([]int16, len(ulaw))
	for i, b := range ulaw {
		out[i] = DecodeMuLawSample(b)
	}
	return out
}

// EncodeG711 encodes signed PCM16 samples to the specified G.711 codec (PCMA or PCMU).
func EncodeG711(pcm []int16, codec Codec) ([]byte, error) {
	switch codec {
	case CodecPCMA:
		return EncodeALaw(pcm), nil
	case CodecPCMU:
		return EncodeMuLaw(pcm), nil
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedCodec, codec)
	}
}

// DecodeG711 decodes G.711 bytes from PCMA or PCMU into signed PCM16 samples.
func DecodeG711(data []byte, codec Codec) ([]int16, error) {
	switch codec {
	case CodecPCMA:
		return DecodeALaw(data), nil
	case CodecPCMU:
		return DecodeMuLaw(data), nil
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedCodec, codec)
	}
}

// PCM16LEToSamples converts little-endian signed 16-bit PCM bytes into int16 samples.
// A trailing odd byte (if any) is safely ignored.
func PCM16LEToSamples(raw []byte) []int16 {
	n := len(raw) / 2
	out := make([]int16, n)
	for i := 0; i < n; i++ {
		out[i] = int16(binary.LittleEndian.Uint16(raw[i*2 : i*2+2]))
	}
	return out
}

// SamplesToPCM16LE serializes signed 16-bit PCM samples as little-endian bytes.
func SamplesToPCM16LE(samples []int16) []byte {
	out := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(s))
	}
	return out
}

// ResamplePCM16 linearly resamples mono PCM16 from srcRate to dstRate.
func ResamplePCM16(samples []int16, srcRate, dstRate int) []int16 {
	if len(samples) == 0 || srcRate <= 0 || dstRate <= 0 || srcRate == dstRate {
		cp := make([]int16, len(samples))
		copy(cp, samples)
		return cp
	}
	outLen := int(math.Round(float64(len(samples)) * float64(dstRate) / float64(srcRate)))
	if outLen <= 0 {
		return nil
	}
	out := make([]int16, outLen)
	ratio := float64(srcRate) / float64(dstRate)
	lastIdx := len(samples) - 1
	for i := 0; i < outLen; i++ {
		pos := float64(i) * ratio
		idx := int(pos)
		if idx >= lastIdx {
			out[i] = samples[lastIdx]
			continue
		}
		frac := pos - float64(idx)
		v := float64(samples[idx])*(1.0-frac) + float64(samples[idx+1])*frac
		if v > 32767 {
			v = 32767
		} else if v < -32768 {
			v = -32768
		}
		out[i] = int16(math.Round(v))
	}
	return out
}

// TranscodeToPCM16 converts incoming bytes in inCodec (pcm16/pcma/pcmu) at inRate
// into mono 8 kHz PCM16 samples suitable for multi-target G.711 fan-out.
func TranscodeToPCM16(data []byte, inCodec Codec, inRate int) ([]int16, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var samples []int16
	switch inCodec {
	case CodecPCM16:
		samples = PCM16LEToSamples(data)
	case CodecPCMA:
		samples = DecodeALaw(data)
	case CodecPCMU:
		samples = DecodeMuLaw(data)
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedCodec, inCodec)
	}
	if inRate > 0 && inRate != DefaultSampleRate {
		samples = ResamplePCM16(samples, inRate, DefaultSampleRate)
	}
	return samples, nil
}
