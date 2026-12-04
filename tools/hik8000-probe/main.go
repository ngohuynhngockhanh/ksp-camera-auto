// Command hik8000-probe is a strictly READ-ONLY diagnostic CLI that exercises
// internal/hik8000 (Pure-Go Hikvision/EZVIZ Port 8000 / TLS 8443 client)
// against live cameras configured in a kspcam inventory file.
//
// Passwords, verification codes, and session keys are NEVER printed or logged.
package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"flag"
	"fmt"
	"image/jpeg"
	"os"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
)

func main() {
	camerasPath := flag.String("cameras", "/opt/ksp-cam/cameras.yaml", "path to cameras.yaml inventory")
	keyPath := flag.String("key", "/opt/ksp-cam/.kspcam.key", "path to .kspcam.key file")
	idFilter := flag.String("id", "", "optional device ID filter from cameras.yaml")
	hostFilter := flag.String("host", "", "optional host IP filter (or direct target if --user is set)")
	portFlag := flag.Int("port", hik8000.DefaultPort, "plain TCP SDK port")
	tlsPortFlag := flag.Int("tls-port", hik8000.DefaultTLSPort, "SDK-over-TLS port")
	userFlag := flag.String("user", "", "optional direct username override (skips inventory)")
	passEnv := flag.String("pass-env", "", "optional env var name holding password for direct mode")
	channelFlag := flag.Int("channel", 0, "1-based channel (0 = auto from DeviceInfo)")
	durationFlag := flag.Duration("duration", 3*time.Second, "RealPlay capture duration per stream")
	timeoutFlag := flag.Duration("timeout", 8*time.Second, "per-command timeout")
	flag.Parse()

	if *keyPath != "" {
		_ = os.Setenv("KSPCAM_KEY_FILE", *keyPath)
	}

	var targets []config.Device
	if *userFlag != "" && *hostFilter != "" {
		pass := ""
		if *passEnv != "" {
			pass = os.Getenv(*passEnv)
		}
		targets = append(targets, config.Device{
			ID:       fmt.Sprintf("%s:%d", *hostFilter, *portFlag),
			Host:     *hostFilter,
			Port:     *portFlag,
			Username: *userFlag,
			Password: pass,
		})
	} else {
		inv, err := config.LoadInventory(*camerasPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "load inventory %s: %v\n", *camerasPath, err)
			os.Exit(1)
		}
		for _, d := range inv.List() {
			if *idFilter != "" && d.ID != *idFilter {
				continue
			}
			if *hostFilter != "" && d.Host != *hostFilter {
				continue
			}
			targets = append(targets, d)
		}
	}

	if len(targets) == 0 {
		fmt.Fprintf(os.Stderr, "no matching devices found (id=%q host=%q)\n", *idFilter, *hostFilter)
		os.Exit(1)
	}

	for _, dev := range targets {
		probeDevice(dev, *portFlag, *tlsPortFlag, *channelFlag, *durationFlag, *timeoutFlag)
	}
}

func probeDevice(dev config.Device, plainPort, tlsPort, reqCh int, dur, timeout time.Duration) {
	fmt.Printf("====================================================================\n")
	fmt.Printf("TARGET id=%s name=%q host=%s invPort=%d vendor=%s user=%s hasPass=%v\n",
		dev.ID, dev.Name, dev.Host, dev.Port, dev.Vendor, dev.Username, dev.Password != "")
	fmt.Printf("====================================================================\n")

	// 1. Test Plain TCP :8000 AND SDK-over-TLS :8443 Login
	var activeClient *hik8000.Client

	fmt.Printf("\n[1] LOGIN HANDSHAKE PROBE (Plain TCP :%d vs SDK-over-TLS :%d)\n", plainPort, tlsPort)
	tcpClient, tcpErr := tryLogin(dev.Host, plainPort, false, dev.Username, dev.Password, timeout)
	if tcpErr != nil {
		fmt.Printf("  TCP :%d  -> FAIL: %v\n", plainPort, tcpErr)
	} else {
		printLoginResult("TCP", tcpClient)
		activeClient = tcpClient
	}

	tlsClient, tlsErr := tryLogin(dev.Host, tlsPort, true, dev.Username, dev.Password, timeout)
	if tlsErr != nil {
		fmt.Printf("  TLS :%d  -> FAIL: %v\n", tlsPort, tlsErr)
	} else {
		printLoginResult("TLS", tlsClient)
		if activeClient == nil {
			activeClient = tlsClient
		} else {
			_ = tlsClient.Close()
		}
	}

	if activeClient == nil {
		fmt.Printf("\n[ABORT] Both TCP :%d and TLS :%d login failed; skipping post-login probes.\n", plainPort, tlsPort)
		return
	}
	defer func() {
		if err := activeClient.Close(); err != nil {
			fmt.Printf("\n[LOGOUT] Close err: %v\n", err)
		} else {
			fmt.Printf("\n[LOGOUT] Clean logout OK\n")
		}
	}()

	di := activeClient.DeviceInfo()
	ch := reqCh
	if ch <= 0 {
		ch = di.DefaultChannel()
	}
	fmt.Printf("\nUsing authenticated session (TLS=%v port=%d) channel=%d\n",
		activeClient.LoginInfo().UsedTLS, activeClient.LoginInfo().Port, ch)

	// 2. Test STDXMLConfig (ISAPI-over-8000/8443) READ-ONLY
	fmt.Printf("\n[2] STDXMLConfig (ISAPI-over-8000/8443) READ-ONLY\n")
	stdxmlPaths := []struct {
		path   string
		isJPEG bool
	}{
		{"/ISAPI/System/deviceInfo", false},
		{"/ISAPI/Streaming/channels", false},
		{fmt.Sprintf("/ISAPI/Streaming/channels/%d01/picture", ch), true},
		{fmt.Sprintf("/ISAPI/Security/channels/%d/streamEncryption", ch), false},
	}
	for _, tc := range stdxmlPaths {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		body, err := activeClient.STDXMLConfig(ctx, "GET", tc.path, nil)
		cancel()
		if err != nil {
			fmt.Printf("  GET %-48s -> FAIL: %v", tc.path, err)
			if len(body) > 0 {
				fmt.Printf(" | respBody=%q", compactSnippet(body, 220))
			}
			fmt.Println()
			continue
		}
		if tc.isJPEG {
			fmt.Printf("  GET %-48s -> PASS: %s\n", tc.path, describeJPEG(body))
		} else {
			fmt.Printf("  GET %-48s -> PASS (%dB): %s\n", tc.path, len(body), compactSnippet(body, 320))
		}
	}

	// 3. Test Legacy Binary READ-ONLY Commands
	fmt.Printf("\n[3] LEGACY BINARY READ-ONLY COMMANDS\n")
	probeBinaryReadOnly(activeClient, ch, timeout)

	// 4. Test Live RealPlay (Main stream=0 & Sub stream=1) on TCP :8000 AND TLS :8443
	fmt.Printf("\n[4] LIVE REALPLAY STREAMING OVER TCP :%d (Main=0 & Sub=1, dur=%s, pktFlags=0x%02x)\n",
		activeClient.LoginInfo().Port, dur, di.StreamPacketFlags)
	for _, stream := range []int{0, 1} {
		probeRealPlay(activeClient, ch, stream, dev.Password, dur, timeout)
	}
	if !activeClient.LoginInfo().UsedTLS {
		fmt.Printf("\n[4b] LIVE REALPLAY STREAMING OVER TLS :%d (Main=0 & Sub=1, dur=%s)\n", tlsPort, dur)
		tlsClient2, err := tryLogin(dev.Host, tlsPort, true, dev.Username, dev.Password, timeout)
		if err != nil {
			fmt.Printf("  TLS :%d login FAIL: %v\n", tlsPort, err)
		} else {
			for _, stream := range []int{0, 1} {
				probeRealPlay(tlsClient2, ch, stream, dev.Password, dur, timeout)
			}
			_ = tlsClient2.Close()
		}
	}
}

func tryLogin(host string, port int, useTLS bool, user, pass string, timeout time.Duration) (*hik8000.Client, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	opts := hik8000.Options{
		Host:     host,
		Port:     port,
		TLSPort:  port,
		UseTLS:   useTLS,
		Username: user,
		Password: pass,
		Timeout:  timeout,
	}
	return hik8000.Dial(ctx, opts)
}

func printLoginResult(label string, c *hik8000.Client) {
	li := c.LoginInfo()
	di := c.DeviceInfo()
	fmt.Printf("  %s :%d -> PASS!\n", label, li.Port)
	fmt.Printf("    Step1: rawStatus=0x%08x status=%d rsaBits=%d salted=%v sha256=%v chalLen=%d step1Tick=0x%08x\n",
		li.Step1RawStatus, li.Step1Status, li.RSABits, li.Salted, li.SHA256Mode, li.ChallengeLen, li.Step1Tick)
	fmt.Printf("    Step2: userID=0x%08x step2CS=0x%08x userIdxActive=%v match=%v seed=0x%08x msTick=%v msgEncrypt=%v\n",
		di.UserID, li.Step2CheckSum, li.UserIndexActive, li.UserIndexMatch, li.UserIndexSeed, li.MSTick, li.MsgEncrypt)
	fmt.Printf("    DevInfo: serial=%q devVer=0x%08x devType=0x%04x analogCh=%d(start=%d) ipCh=%d(start=%d) audio=%d disk=%d maxSegKB=%d\n",
		di.SerialNumber, di.DevVersion, di.DevType, di.AnalogChanNum, di.StartChan, di.IPChanNum, di.StartDChan, di.AudioChanNum, di.DiskNum, di.MaxSegmentLenKB)
	fmt.Printf("    Support: s0=0x%02x s1=0x%02x s2=0x%02x s3=0x%02x s4=0x%02x s5=0x%02x s6=0x%02x s7=0x%02x ext0@0x5C=0x%02x streamEnc@0x56=0x%02x\n",
		di.Support, di.Support1, di.Support2, di.Support3, di.Support4, di.Support5, di.Support6, di.Support7, di.SupportExt0, di.SupportStreamEncrypt)
	if len(di.RawReply) > 0x34 {
		fmt.Printf("    RawReplyLen=%dB tail[0x34:]=%s\n", len(di.RawReply), hex.EncodeToString(di.RawReply[0x34:]))
	}
}

func probeBinaryReadOnly(c *hik8000.Client, ch int, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	dcfg, err := c.GetDeviceCfg(ctx)
	cancel()
	if err != nil {
		fmt.Printf("  0x1110c2 GetDeviceCfg   -> FAIL: %v\n", err)
	} else {
		fmt.Printf("  0x1110c2 GetDeviceCfg   -> PASS: name=%q model=%q serial=%q fw=%s(%s) dsp=%s(%s) ch=%d(start=%d) ipCh=%d disk=%d\n",
			dcfg.DeviceName, dcfg.DevTypeName, dcfg.SerialNumber,
			hik8000.FormatSoftwareVersion(dcfg.SoftwareVersion), hik8000.FormatBuildDate(dcfg.SoftwareBuildDate),
			hik8000.FormatSoftwareVersion(dcfg.DSPSoftwareVersion), hik8000.FormatBuildDate(dcfg.DSPSoftwareBuildDate),
			dcfg.ChanNum, dcfg.StartChan, dcfg.IPChanNum, dcfg.DiskNum)
	}

	ctx, cancel = context.WithTimeout(context.Background(), timeout)
	ccfg, err := c.GetCompressCfg(ctx, ch)
	cancel()
	if err != nil {
		fmt.Printf("  0x110040 GetCompressCfg -> FAIL: %v\n", err)
	} else {
		fmt.Printf("  0x110040 GetCompressCfg -> PASS:\n")
		fmt.Printf("    Main: streamType=%d res=%d brType=%d br=0x%08x fps=%d gop=%d vEnc=%d aEnc=%d smart=0x%02x fmt=%d\n",
			ccfg.Main.StreamType, ccfg.Main.Resolution, ccfg.Main.BitrateType, ccfg.Main.VideoBitrate,
			ccfg.Main.VideoFrameRate, ccfg.Main.IntervalFrameI, ccfg.Main.VideoEncType, ccfg.Main.AudioEncType, ccfg.Main.SmartCodec, ccfg.Main.FormatType)
		fmt.Printf("    Sub:  streamType=%d res=%d brType=%d br=0x%08x fps=%d gop=%d vEnc=%d aEnc=%d smart=0x%02x fmt=%d\n",
			ccfg.Sub.StreamType, ccfg.Sub.Resolution, ccfg.Sub.BitrateType, ccfg.Sub.VideoBitrate,
			ccfg.Sub.VideoFrameRate, ccfg.Sub.IntervalFrameI, ccfg.Sub.VideoEncType, ccfg.Sub.AudioEncType, ccfg.Sub.SmartCodec, ccfg.Sub.FormatType)
	}

	ctx, cancel = context.WithTimeout(context.Background(), timeout)
	pcfg, err := c.GetPicCfg(ctx, ch)
	cancel()
	if err != nil {
		fmt.Printf("  0x110010 GetPicCfg      -> FAIL: %v\n", err)
	} else {
		fmt.Printf("  0x110010 GetPicCfg      -> PASS: chanName=%q showName=%d(%d,%d) showOSD=%d(%d,%d) osdType=%d hourType=%d font=%d\n",
			pcfg.ChanName, pcfg.ShowChanName, pcfg.NameTopLeftX, pcfg.NameTopLeftY,
			pcfg.ShowOSD, pcfg.OSDTopLeftX, pcfg.OSDTopLeftY, pcfg.OSDType, pcfg.HourOSDType, pcfg.FontSize)
	}

	ctx, cancel = context.WithTimeout(context.Background(), timeout)
	jpg, err := c.CaptureJPEG(ctx, ch, hik8000.PicSizeAuto, hik8000.PicQualityBest)
	cancel()
	if err != nil {
		fmt.Printf("  0x030009 CaptureJPEG    -> FAIL: %v\n", err)
	} else {
		fmt.Printf("  0x030009 CaptureJPEG    -> PASS: %s\n", describeJPEG(jpg))
	}

	ctx, cancel = context.WithTimeout(context.Background(), timeout)
	ve, err := c.GetVideoEffect(ctx, ch)
	cancel()
	if err != nil {
		fmt.Printf("  0x030007 GetVideoEffect -> FAIL: %v\n", err)
	} else {
		fmt.Printf("  0x030007 GetVideoEffect -> PASS: bright=%d contrast=%d sat=%d hue=%d\n",
			ve.Brightness, ve.Contrast, ve.Saturation, ve.Hue)
	}

	ctx, cancel = context.WithTimeout(context.Background(), timeout)
	tm, err := c.GetTime(ctx)
	cancel()
	if err != nil {
		fmt.Printf("  0x020500 GetTime        -> FAIL: %v\n", err)
	} else {
		fmt.Printf("  0x020500 GetTime        -> PASS: %04d-%02d-%02d %02d:%02d:%02d\n",
			tm.Year, tm.Month, tm.Day, tm.Hour, tm.Minute, tm.Second)
	}

	ctx, cancel = context.WithTimeout(context.Background(), timeout)
	ntp, err := c.GetNTP(ctx)
	cancel()
	if err != nil {
		fmt.Printf("  0x020112 GetNTP         -> FAIL: %v\n", err)
	} else {
		fmt.Printf("  0x020112 GetNTP         -> PASS: enable=%v server=%q port=%d interval=%d tz=%+03d:%02d\n",
			ntp.Enable, ntp.Server, ntp.Port, ntp.Interval, ntp.TimeDifferenceH, ntp.TimeDifferenceM)
	}

	ctx, cancel = context.WithTimeout(context.Background(), timeout)
	hd, err := c.GetHDCfg(ctx)
	cancel()
	if err != nil {
		fmt.Printf("  0x111050 GetHDCfg       -> FAIL: %v\n", err)
	} else {
		fmt.Printf("  0x111050 GetHDCfg       -> PASS: hdCount=%d parsed=%d\n", hd.HDCount, len(hd.Disks))
		for _, d := range hd.Disks {
			fmt.Printf("    disk#%d: cap=%dMB free=%dMB status=%d type=%d attr=%d recycling=%d\n",
				d.HDNo, d.CapacityMB, d.FreeSpaceMB, d.Status, d.Type, d.Attr, d.Recycling)
		}
	}
}

func probeRealPlay(c *hik8000.Client, ch, stream int, secret string, dur, timeout time.Duration) {
	openCtx, openCancel := context.WithTimeout(context.Background(), timeout)
	tStart := time.Now()
	sess, err := c.OpenRealPlay(openCtx, ch, stream, hik8000.RealPlayOptions{
		AllowEncryptedRaw: true,
		ReadIdleTimeout:   timeout,
	})
	openCancel()
	if err != nil {
		fmt.Printf("  stream=%d -> OPEN FAIL: %v\n", stream, err)
		return
	}
	openMs := time.Since(tStart).Milliseconds()
	hdr := sess.Header()
	fmt.Printf("  stream=%d -> OPEN PASS (%dms): IMKH ver=0x%08x sysFmt=%d vFmt=%d(%s) aFmt=0x%04x(%s) aRate=%d aCh=%d aBits=%d\n",
		stream, openMs, hdr.Version, hdr.SysFormat, hdr.VideoFormat, hdr.VideoCodec(),
		hdr.AudioFormat, hdr.AudioCodec(), hdr.AudioSampleRate, hdr.AudioChannels, hdr.AudioBitsPerSample)

	// Capture raw/clear stream for `dur`.
	readCtx, readCancel := context.WithTimeout(context.Background(), dur)
	defer readCancel()

	var (
		vFrames, kFrames, aFrames int
		vCodec, aCodec            dahua.CodecType
		width, height             int
		aRate, aCh                int
		vpsLen, spsLen, ppsLen    int
		firstKeyRaw               []byte
		firstKeyCodec             dahua.CodecType
	)
	tRead := time.Now()
	for {
		f, err := sess.ReadFrame(readCtx)
		if err != nil {
			if readCtx.Err() != nil {
				break
			}
			fmt.Printf("    read stopped early after v=%d a=%d: %v\n", vFrames, aFrames, err)
			break
		}
		switch f.Kind {
		case dahua.FrameVideo:
			vFrames++
			if f.Codec != dahua.CodecUnknown {
				vCodec = f.Codec
			}
			if f.Width > 0 {
				width = f.Width
			}
			if f.Height > 0 {
				height = f.Height
			}
			if len(firstKeyRaw) == 0 && len(f.Payload) >= 24 {
				firstKeyRaw = append([]byte(nil), f.Payload...)
				firstKeyCodec = vCodec
			}
			if f.IsKeyframe {
				kFrames++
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
			aFrames++
			if f.Codec != dahua.CodecUnknown {
				aCodec = f.Codec
			}
			if f.SampleRate > 0 {
				aRate = f.SampleRate
			}
			if f.Channels > 0 {
				aCh = f.Channels
			}
		}
	}
	elapsed := time.Since(tRead)
	encMode := sess.EncryptMode()
	bytesRx := sess.BytesReceived()
	resyncB := sess.DemuxerStats()
	_ = sess.Close()

	fps := 0.0
	kbps := 0.0
	if elapsed > 0 {
		fps = float64(vFrames) / elapsed.Seconds()
		kbps = float64(bytesRx*8) / elapsed.Seconds() / 1000.0
	}
	fmt.Printf("    capture %.2fs: encMode=%d v=%s %dx%d fps=%.1f frames=%d(key=%d) params(vps=%dB,sps=%dB,pps=%dB)\n",
		elapsed.Seconds(), encMode, vCodec, width, height, fps, vFrames, kFrames, vpsLen, spsLen, ppsLen)
	fmt.Printf("    audio=%s %dHz %dch frames=%d | bytes=%d (%.0f kbps) | resync=%dB\n",
		aCodec, aRate, aCh, aFrames, bytesRx, kbps, resyncB)

	// If encrypted PES was detected and we have a secret, test key derivation modes on the captured frame!
	if encMode != 0 && len(firstKeyRaw) > 0 && secret != "" {
		rounds := 3
		if encMode == 2 {
			rounds = 10
		}
		fmt.Printf("    [ENCRYPTED STREAM DETECTED: mode=%d (%dR)] Testing key derivation candidates (secret redacted)...\n", encMode, rounds)
		modes := []hik8000.StreamKeyDerivation{
			hik8000.StreamKeyRawZeroPad,
			hik8000.StreamKeyMD5Raw,
			hik8000.StreamKeyMD5HexLower16,
			hik8000.StreamKeyMD5HexUpper16,
			hik8000.StreamKeySHA256Raw16,
			hik8000.StreamKeySHA256HexLower16,
		}
		var matchedMode hik8000.StreamKeyDerivation
		for _, mode := range modes {
			k := hik8000.DeriveStreamKey(secret, mode)
			buf := append([]byte(nil), firstKeyRaw...)
			if firstKeyCodec == dahua.CodecH265 {
				hik8000.DecryptH265Frame(buf, k, rounds)
				vps, sps, pps := dahua.ExtractH265Params(buf)
				if len(sps) > 0 {
					if info, perr := fmp4.ParseH265SPS(sps); perr == nil && info.Width > 0 && info.Height > 0 {
						fmt.Printf("      CANDIDATE %-18s -> MATCH! H.265 %dx%d vps=%dB sps=%dB pps=%dB\n",
							mode, info.Width, info.Height, len(vps), len(sps), len(pps))
						matchedMode = mode
						continue
					}
				}
			} else {
				hik8000.DecryptH264Frame(buf, k, rounds)
				sps, pps := dahua.ExtractH264Params(buf)
				if len(sps) > 0 {
					if info, perr := fmp4.ParseH264SPS(sps); perr == nil && info.Width > 0 && info.Height > 0 {
						fmt.Printf("      CANDIDATE %-18s -> MATCH! H.264 %dx%d sps=%dB pps=%dB\n",
							mode, info.Width, info.Height, len(sps), len(pps))
						matchedMode = mode
						continue
					}
				}
			}
			fmt.Printf("      CANDIDATE %-18s -> no valid SPS\n", mode)
		}

		if matchedMode != "" {
			// Verify live decrypted stream end-to-end for 2s using matchedMode!
			verifyCtx, verifyCancel := context.WithTimeout(context.Background(), timeout)
			s2, err := c.OpenRealPlay(verifyCtx, ch, stream, hik8000.RealPlayOptions{
				StreamSecret:    secret,
				KeyDerivation:   matchedMode,
				ReadIdleTimeout: timeout,
			})
			verifyCancel()
			if err != nil {
				fmt.Printf("    [DECRYPT VERIFY] OpenRealPlay failed: %v\n", err)
			} else {
				rCtx, rCancel := context.WithTimeout(context.Background(), 2*time.Second)
				var dv, dk, dw, dh int
				for {
					f, rerr := s2.ReadFrame(rCtx)
					if rerr != nil {
						break
					}
					if f.Kind == dahua.FrameVideo {
						dv++
						if f.IsKeyframe {
							dk++
						}
						if f.Width > 0 {
							dw, dh = f.Width, f.Height
						}
					}
				}
				rCancel()
				_ = s2.Close()
				fmt.Printf("    [DECRYPT VERIFY] derivation=%s -> PASS: frames=%d keyframes=%d res=%dx%d\n",
					matchedMode, dv, dk, dw, dh)
			}
		}
	}
}

func describeJPEG(b []byte) string {
	if len(b) < 4 {
		return fmt.Sprintf("too short (%dB)", len(b))
	}
	magicOK := b[0] == 0xFF && b[1] == 0xD8
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return fmt.Sprintf("%dB magicFFd8=%v decodeErr=%v head=%x", len(b), magicOK, err, b[:min(16, len(b))])
	}
	return fmt.Sprintf("%dB magicFFd8=%v %dx%d", len(b), magicOK, cfg.Width, cfg.Height)
}

func compactSnippet(b []byte, max int) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) > max {
		return s[:max] + "..."
	}
	return s
}
