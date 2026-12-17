package talk

import (
	"context"
	"math"
	"time"
)

const (
	// DefaultToneFreqHz is the standard 587 Hz (D5) deterrence alert frequency,
	// positioned cleanly inside the 300-3400 Hz G.711 telephony passband.
	DefaultToneFreqHz = 587.0
	// DefaultToneDurationMs is the default alert tone duration (1.5 seconds).
	DefaultToneDurationMs = 1500
	// DefaultToneGain leaves headroom below full-scale to prevent speaker clipping.
	DefaultToneGain = 0.75

	minToneFreqHz     = 200.0
	maxToneFreqHz     = 3400.0
	minToneDurationMs = 100
	maxToneDurationMs = 15000
)

// ClampToneParams normalizes optional deterrence tone parameters into safe G.711 bounds.
func ClampToneParams(freqHz float64, durationMs, sampleRate int) (float64, int, int) {
	if freqHz <= 0 {
		freqHz = DefaultToneFreqHz
	} else if freqHz < minToneFreqHz {
		freqHz = minToneFreqHz
	} else if freqHz > maxToneFreqHz {
		freqHz = maxToneFreqHz
	}

	if durationMs <= 0 {
		durationMs = DefaultToneDurationMs
	} else if durationMs < minToneDurationMs {
		durationMs = minToneDurationMs
	} else if durationMs > maxToneDurationMs {
		durationMs = maxToneDurationMs
	}

	if sampleRate <= 0 {
		sampleRate = DefaultSampleRate
	}
	return freqHz, durationMs, sampleRate
}

// GenerateTonePCM16 synthesizes a pure-Go sine wave deterrence alert tone with
// smooth 15ms cosine fade-in/fade-out envelopes to eliminate speaker click/pop.
func GenerateTonePCM16(freqHz float64, durationMs, sampleRate int, gain float64) []int16 {
	freqHz, durationMs, sampleRate = ClampToneParams(freqHz, durationMs, sampleRate)
	if gain <= 0 {
		gain = DefaultToneGain
	} else if gain > 0.98 {
		gain = 0.98
	}

	totalSamples := (sampleRate * durationMs) / 1000
	if totalSamples <= 0 {
		totalSamples = DefaultFrameSamples
	}
	// Pad to a multiple of 20ms frame size for clean RTP packet boundaries.
	frameSize := (sampleRate * 20) / 1000
	if frameSize <= 0 {
		frameSize = DefaultFrameSamples
	}
	if rem := totalSamples % frameSize; rem != 0 {
		totalSamples += frameSize - rem
	}

	fadeSamples := (sampleRate * 15) / 1000
	if fadeSamples > totalSamples/4 {
		fadeSamples = totalSamples / 4
	}

	out := make([]int16, totalSamples)
	amp := 32767.0 * gain
	omega := 2.0 * math.Pi * freqHz / float64(sampleRate)

	for i := 0; i < totalSamples; i++ {
		env := 1.0
		if fadeSamples > 0 {
			if i < fadeSamples {
				env = 0.5 * (1.0 - math.Cos(math.Pi*float64(i)/float64(fadeSamples)))
			} else if i >= totalSamples-fadeSamples {
				rem := totalSamples - 1 - i
				env = 0.5 * (1.0 - math.Cos(math.Pi*float64(rem)/float64(fadeSamples)))
			}
		}
		v := math.Sin(omega*float64(i)) * amp * env
		if v > 32767 {
			v = 32767
		} else if v < -32768 {
			v = -32768
		}
		out[i] = int16(math.Round(v))
	}
	return out
}

// GenerateToneG711 generates a deterrence alert tone directly encoded in PCMA or PCMU.
func GenerateToneG711(codec Codec, freqHz float64, durationMs, sampleRate int) ([]byte, error) {
	pcm := GenerateTonePCM16(freqHz, durationMs, sampleRate, DefaultToneGain)
	return EncodeG711(pcm, codec)
}

// StreamPCM16 encodes pcm into sess.Codec() and writes it in 20ms frames.
// When frameInterval > 0, writes are paced at frameInterval (typically 20ms for live cameras).
func StreamPCM16(ctx context.Context, sess Session, pcm []int16, frameInterval time.Duration) error {
	if sess == nil {
		return ErrSessionClosed
	}
	sr := sess.SampleRate()
	if sr <= 0 {
		sr = DefaultSampleRate
	}
	frameSize := (sr * 20) / 1000
	if frameSize <= 0 {
		frameSize = DefaultFrameSamples
	}
	encoded, err := EncodeG711(pcm, sess.Codec())
	if err != nil {
		return err
	}

	var ticker *time.Ticker
	if frameInterval > 0 {
		ticker = time.NewTicker(frameInterval)
		defer ticker.Stop()
	}

	for off := 0; off < len(encoded); off += frameSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := off + frameSize
		if end > len(encoded) {
			end = len(encoded)
		}
		if err := sess.WriteAudio(ctx, encoded[off:end]); err != nil {
			return err
		}
		if ticker != nil && end < len(encoded) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
		}
	}
	return nil
}
