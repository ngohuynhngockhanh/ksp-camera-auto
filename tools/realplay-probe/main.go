// Command realplay-probe is a read-only diagnostic CLI that exercises
// internal/dahua's pure-Go DVRIP RealPlay + DHAV demuxer against cameras
// configured in a kspcam inventory file (decrypting credentials in-memory via
// internal/config without ever printing or logging passwords).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

func main() {
	invPath := flag.String("inventory", "/opt/ksp-cam/cameras.yaml", "path to cameras.yaml inventory")
	hostFilter := flag.String("host", "", "optional comma-separated host filter (empty = all dahua devices)")
	channel := flag.Int("channel", 0, "0-based channel number")
	streamsFlag := flag.String("streams", "0,1", "comma-separated stream subtypes (0=Main, 1=Sub1)")
	duration := flag.Duration("duration", 3*time.Second, "capture duration per stream")
	flag.Parse()

	inv, err := config.LoadInventory(*invPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load inventory %s: %v\n", *invPath, err)
		os.Exit(1)
	}

	var wantHosts map[string]bool
	if strings.TrimSpace(*hostFilter) != "" {
		wantHosts = map[string]bool{}
		for _, h := range strings.Split(*hostFilter, ",") {
			if h = strings.TrimSpace(h); h != "" {
				wantHosts[h] = true
			}
		}
	}

	var streams []int
	for _, s := range strings.Split(*streamsFlag, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid stream %q: %v\n", s, err)
			os.Exit(1)
		}
		streams = append(streams, n)
	}

	devices := inv.List()
	matched := 0
	failures := 0
	for _, d := range devices {
		if wantHosts != nil && !wantHosts[d.Host] {
			continue
		}
		if d.Vendor != "" && d.Vendor != config.VendorDahua {
			continue
		}
		matched++
		fmt.Printf("=== Device id=%s host=%s port=%d vendor=%s isNVR=%v ===\n",
			d.ID, d.Host, d.Port, d.Vendor, d.IsNVR)
		for _, st := range streams {
			if err := probeOne(d, *channel, st, *duration); err != nil {
				fmt.Printf("  [FAIL] ch=%d stream=%d: %v\n", *channel, st, err)
				failures++
			}
		}
	}

	if matched == 0 {
		fmt.Fprintf(os.Stderr, "no matching dahua devices found in %s (total=%d)\n", *invPath, len(devices))
		os.Exit(1)
	}
	if failures > 0 {
		os.Exit(2)
	}
}

func probeOne(d config.Device, channel, stream int, dur time.Duration) error {
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer dialCancel()

	tStart := time.Now()
	sess, err := dahua.OpenRealPlay(dialCtx, d.Host, d.Port, d.Username, d.Password, channel, stream)
	if err != nil {
		return err
	}
	openElapsed := time.Since(tStart)

	readCtx, readCancel := context.WithTimeout(context.Background(), dur)
	defer readCancel()

	var (
		videoFrames, keyFrames, audioFrames int
		firstKeyDur                         time.Duration
		gotFirstKey                         bool
		vCodec, aCodec                      dahua.CodecType
		width, height, headerFPS            int
		sampleRate, audioCh, audioBPS       int
		vpsLen, spsLen, ppsLen              int
		firstTS, lastTS                     int64
		gotTS                               bool
		minPTS16, maxPTS16                  uint16
		firstEpoch, lastEpoch               uint32
		ptsSample                           []string
	)
	minPTS16 = 0xFFFF

	tReadStart := time.Now()
	for {
		f, err := sess.ReadFrame(readCtx)
		if err != nil {
			if readCtx.Err() != nil {
				break
			}
			_ = sess.Close()
			return fmt.Errorf("read after %d video / %d audio frames: %w", videoFrames, audioFrames, err)
		}

		if !gotTS {
			firstTS = f.TimestampMs
			firstEpoch = f.EpochSec
			gotTS = true
		}
		lastTS = f.TimestampMs
		lastEpoch = f.EpochSec
		if f.PTSMs < minPTS16 {
			minPTS16 = f.PTSMs
		}
		if f.PTSMs > maxPTS16 {
			maxPTS16 = f.PTSMs
		}
		if len(ptsSample) < 5 && f.Kind == dahua.FrameVideo {
			ptsSample = append(ptsSample, fmt.Sprintf("ep=%d/ms=%d/ts=%d", f.EpochSec, f.PTSMs, f.TimestampMs))
		}

		switch f.Kind {
		case dahua.FrameVideo:
			videoFrames++
			if f.Codec != dahua.CodecUnknown {
				vCodec = f.Codec
			}
			if f.Width > 0 {
				width = f.Width
			}
			if f.Height > 0 {
				height = f.Height
			}
			if f.FPS > 0 {
				headerFPS = f.FPS
			}
			if f.IsKeyframe {
				keyFrames++
				if !gotFirstKey {
					gotFirstKey = true
					firstKeyDur = time.Since(tStart)
				}
				switch f.Codec {
				case dahua.CodecH265:
					vps, sps, pps := dahua.ExtractH265Params(f.Payload)
					if len(vps) > 0 {
						vpsLen = len(vps)
					}
					if len(sps) > 0 {
						spsLen = len(sps)
					}
					if len(pps) > 0 {
						ppsLen = len(pps)
					}
				case dahua.CodecH264:
					sps, pps := dahua.ExtractH264Params(f.Payload)
					if len(sps) > 0 {
						spsLen = len(sps)
					}
					if len(pps) > 0 {
						ppsLen = len(pps)
					}
				}
			}

		case dahua.FrameAudio:
			audioFrames++
			if f.Codec != dahua.CodecUnknown {
				aCodec = f.Codec
			}
			if f.SampleRate > 0 {
				sampleRate = f.SampleRate
			}
			if f.Channels > 0 {
				audioCh = f.Channels
			}
			if f.BitsPerSample > 0 {
				audioBPS = f.BitsPerSample
			}
		}
	}

	readElapsed := time.Since(tReadStart)
	bytesRx := sess.BytesReceived()
	resyncB, skippedData := sess.DemuxerStats()

	tClose := time.Now()
	closeErr := sess.Close()
	closeElapsed := time.Since(tClose)

	obsFPS := 0.0
	if readElapsed > 0 {
		obsFPS = float64(videoFrames) / readElapsed.Seconds()
	}
	kbps := 0.0
	if readElapsed > 0 {
		kbps = float64(bytesRx*8) / readElapsed.Seconds() / 1000.0
	}

	fmt.Printf("  [PASS] ch=%d stream=%d path=%s open=%dms firstKey=%dms dur=%.2fs\n",
		channel, stream, sess.Path(), openElapsed.Milliseconds(), firstKeyDur.Milliseconds(), readElapsed.Seconds())
	fmt.Printf("         video=%s %dx%d hdrFPS=%d obsFPS=%.1f frames=%d (keyframes=%d) params(vps=%dB,sps=%dB,pps=%dB)\n",
		vCodec, width, height, headerFPS, obsFPS, videoFrames, keyFrames, vpsLen, spsLen, ppsLen)
	fmt.Printf("         audio=%s %dHz %dch %dbit frames=%d | bytes=%d (%.0f kbps) | resync=%dB skippedData=%d\n",
		aCodec, sampleRate, audioCh, audioBPS, audioFrames, bytesRx, kbps, resyncB, skippedData)
	fmt.Printf("         tsSpan=%dms epoch=%d..%d pts16=%d..%d sample=[%s] | close=%dms err=%v\n",
		lastTS-firstTS, firstEpoch, lastEpoch, minPTS16, maxPTS16, strings.Join(ptsSample, ", "), closeElapsed.Milliseconds(), closeErr)

	if videoFrames == 0 || !gotFirstKey {
		return fmt.Errorf("incomplete stream: videoFrames=%d keyFrames=%d", videoFrames, keyFrames)
	}
	return closeErr
}
