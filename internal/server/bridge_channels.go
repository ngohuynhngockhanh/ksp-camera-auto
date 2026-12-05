package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mpegts"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const (
	defaultBridgeChannelProbeTimeout = 4 * time.Second
	defaultBridgeChannelDialTimeout  = 8 * time.Second
	bridgeChannelAudioPeekTimeout    = 120 * time.Millisecond
)

// bridgeChannelInfo describes one discovered NVR/camera channel returned by
// GET /api/v1/bridge/channels. Never contains credentials.
type bridgeChannelInfo struct {
	Channel       int    `json:"channel"`
	Channel1      int    `json:"channel1"`
	Name          string `json:"name"`
	Permitted     bool   `json:"permitted"`
	Online        bool   `json:"online"`
	VideoCodec    string `json:"videoCodec,omitempty"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	AudioCodec    string `json:"audioCodec,omitempty"`
	RemoteAddress string `json:"remoteAddress,omitempty"`
	RemoteEnable  *bool  `json:"remoteEnable,omitempty"`
	Error         string `json:"error,omitempty"`
}

func normalizeBridgeCodecName(c dahua.CodecType) string {
	switch c {
	case dahua.CodecH264:
		return "h264"
	case dahua.CodecH265:
		return "h265"
	case dahua.CodecMPEG4:
		return "mpeg4"
	case dahua.CodecMJPEG:
		return "mjpeg"
	case dahua.CodecAAC:
		return "aac"
	case dahua.CodecG711A:
		return "g711a"
	case dahua.CodecG711U:
		return "g711u"
	case dahua.CodecPCM:
		return "pcm"
	case dahua.CodecG726:
		return "g726"
	default:
		return ""
	}
}

func normalizeEncodeCompression(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(low, "265") || strings.Contains(low, "hevc"):
		return "h265"
	case strings.Contains(low, "264") || strings.Contains(low, "avc"):
		return "h264"
	case strings.Contains(low, "aac"):
		return "aac"
	case strings.Contains(low, "g.711a") || strings.Contains(low, "g711a") || strings.Contains(low, "alaw"):
		return "g711a"
	case strings.Contains(low, "g.711u") || strings.Contains(low, "g711u") || strings.Contains(low, "mulaw"):
		return "g711u"
	case strings.Contains(low, "g.726") || strings.Contains(low, "g726"):
		return "g726"
	case strings.Contains(low, "pcm"):
		return "pcm"
	default:
		return ""
	}
}

func sanitizeBridgeError(err error, dev config.Device, extraProxyURLs ...string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if dev.Password != "" {
		msg = strings.ReplaceAll(msg, dev.Password, "[REDACTED]")
		if esc := url.QueryEscape(dev.Password); esc != "" && esc != dev.Password {
			msg = strings.ReplaceAll(msg, esc, "[REDACTED]")
		}
		if ui := url.UserPassword(dev.Username, dev.Password).String(); ui != "" {
			msg = strings.ReplaceAll(msg, ui, "[REDACTED]")
		}
	}
	if dev.Username != "" && strings.Contains(msg, dev.Username+":") {
		msg = strings.ReplaceAll(msg, dev.Username+":", "[REDACTED]:")
	}
	urls := make([]string, 0, 2+len(extraProxyURLs))
	urls = append(urls, dev.Proxy, proxy.Global().URL)
	urls = append(urls, extraProxyURLs...)
	msg = proxy.SanitizeString(msg, urls...)
	return msg
}

func parseBoolDefaultTrue(raw string) (bool, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "1", "true", "yes":
		return true, nil
	case "0", "false", "no":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean value %q (expected 0 or 1)", raw)
	}
}

// handleBridgeChannels serves GET /api/v1/bridge/channels?id=<deviceId>&probe_live=1&stream=0.
// Accessible via authorizeBridge (X-Kspcam-Key, Bearer, ?key=, loopback when key unset,
// or Admin session).
func (s *Server) handleBridgeChannels(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeBridge(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized bridge key")
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	q := r.URL.Query()
	idParam := strings.TrimSpace(q.Get("id"))
	midParam := strings.TrimSpace(q.Get("mid"))
	if idParam == "" && midParam == "" {
		writeErr(w, http.StatusBadRequest, "missing device id")
		return
	}

	probeLive, err := parseBoolDefaultTrue(q.Get("probe_live"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid probe_live: "+err.Error())
		return
	}

	streamIdx := 0
	if stRaw := strings.TrimSpace(q.Get("stream")); stRaw != "" {
		v, convErr := strconv.Atoi(stRaw)
		if convErr != nil || v < 0 || v > 3 {
			writeErr(w, http.StatusBadRequest, "invalid stream (must be 0..3)")
			return
		}
		streamIdx = v
	}

	var dev config.Device
	found := false
	if idParam != "" {
		dev, found = s.inv.Get(idParam)
	}
	if !found && midParam != "" {
		if tgt, ok := s.resolveBridgeTarget("", midParam, 0, false); ok {
			dev = tgt.Source
			found = true
		}
	}
	if !found {
		writeErr(w, http.StatusNotFound, "device not found in kspcam inventory")
		return
	}

	probeTimeout := defaultBridgeChannelProbeTimeout
	if s.bridgeChannelProbeTimeout > 0 {
		probeTimeout = s.bridgeChannelProbeTimeout
	}

	var channels []bridgeChannelInfo
	switch dev.Vendor {
	case config.VendorDahua:
		channels, err = s.probeDahuaBridgeChannels(r.Context(), dev, probeLive, streamIdx, probeTimeout)
	default:
		channels, err = s.probeGenericBridgeChannels(r.Context(), dev, probeLive, streamIdx, probeTimeout)
	}
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		code := http.StatusBadGateway
		if errors.Is(err, dahua.ErrAuthFailed) || errors.Is(err, dahua.ErrAccountLocked) {
			code = http.StatusForbidden
		}
		writeErr(w, code, sanitizeBridgeError(err, dev, s.proxyConfig().URL))
		return
	}
	if channels == nil {
		channels = []bridgeChannelInfo{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"deviceId":   dev.ID,
		"deviceName": dev.Name,
		"host":       dev.Host,
		"vendor":     string(dev.Vendor),
		"stream":     streamIdx,
		"probeLive":  probeLive,
		"channels":   channels,
	})
}

func (s *Server) probeDahuaBridgeChannels(
	ctx context.Context,
	dev config.Device,
	probeLive bool,
	streamIdx int,
	perChannelTimeout time.Duration,
) ([]bridgeChannelInfo, error) {
	dialOpts := s.dahuaDialOptions(dev, defaultBridgeChannelDialTimeout)
	dialCtx, dialCancel := context.WithTimeout(ctx, defaultBridgeChannelDialTimeout)
	cli, usedPort, err := dialDahuaClientWithPortFallback(dialCtx, dev, dialOpts)
	dialCancel()
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	// 1. Read ChannelTitle (all channels in 1 RPC), RemoteDevice (best-effort),
	//    and Encode (best-effort for fallback metadata).
	titles, _ := cli.GetChannelTitles()
	remotes, _ := cli.GetRemoteDevices()
	encInfos, _ := cli.ProbeAll()

	remoteByCh := make(map[int]dahua.RemoteChannel, len(remotes))
	maxCh := len(titles)
	for _, rc := range remotes {
		remoteByCh[rc.Channel] = rc
		if rc.Channel+1 > maxCh {
			maxCh = rc.Channel + 1
		}
	}

	wantStream := dahua.StreamMain
	switch streamIdx {
	case 1:
		wantStream = dahua.StreamSub1
	case 2:
		wantStream = dahua.StreamSub2
	}
	encByCh := make(map[int]dahua.StreamInfo)
	for _, info := range encInfos {
		ch0 := info.Channel - 1
		if ch0 < 0 {
			continue
		}
		if ch0+1 > maxCh {
			maxCh = ch0 + 1
		}
		if info.Stream == wantStream {
			encByCh[ch0] = info
		}
	}
	if maxCh == 0 {
		if dev.IsNVR {
			maxCh = 16
		} else {
			maxCh = 1
		}
	}
	if maxCh > 64 {
		maxCh = 64
	}

	channels := make([]bridgeChannelInfo, maxCh)
	for ch := 0; ch < maxCh; ch++ {
		info := bridgeChannelInfo{
			Channel:   ch,
			Channel1:  ch + 1,
			Permitted: true,
		}
		if ch < len(titles) {
			info.Name = strings.TrimSpace(titles[ch])
		}
		if rc, ok := remoteByCh[ch]; ok {
			if info.Name == "" {
				info.Name = strings.TrimSpace(rc.Name)
			}
			info.RemoteAddress = strings.TrimSpace(rc.Address)
			en := rc.Enable
			info.RemoteEnable = &en
			if !probeLive {
				info.Online = rc.Enable
			}
		} else if !probeLive {
			info.Online = true
		}
		if enc, ok := encByCh[ch]; ok {
			if info.Name == "" {
				info.Name = strings.TrimSpace(enc.Name)
			}
			if !probeLive {
				info.VideoCodec = normalizeEncodeCompression(enc.Compression)
				info.Width = enc.Width
				info.Height = enc.Height
				if enc.AudioEnable {
					info.AudioCodec = normalizeEncodeCompression(enc.AudioCodec)
				}
			}
		}
		channels[ch] = info
	}

	if !probeLive {
		return channels, nil
	}

	// 2. Sequentially live-probe each channel via RealPlay (reusing the logged-in
	//    control client over Path A, falling back to standalone OpenRealPlay on
	//    Path-B-only devices). Close each channel immediately on first video frame
	//    or error!
	pathBOnly := false
	for ch := 0; ch < maxCh; ch++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		probeCtx, probeCancel := context.WithTimeout(ctx, perChannelTimeout)
		res, fellBackPathB, fatalErr := probeOneDahuaChannel(probeCtx, cli, dev, usedPort, ch, streamIdx, pathBOnly, dialOpts, s.proxyConfig().URL)
		probeCancel()
		if fatalErr != nil {
			return nil, fatalErr
		}
		if fellBackPathB {
			pathBOnly = true
		}

		channels[ch].Permitted = res.permitted
		channels[ch].Online = res.online
		channels[ch].Error = res.errMsg
		if res.online {
			channels[ch].VideoCodec = res.videoCodec
			channels[ch].Width = res.width
			channels[ch].Height = res.height
			channels[ch].AudioCodec = res.audioCodec
			// Fill any missing metadata from Encode table if live frame omitted it.
			if enc, ok := encByCh[ch]; ok {
				if channels[ch].VideoCodec == "" {
					channels[ch].VideoCodec = normalizeEncodeCompression(enc.Compression)
				}
				if channels[ch].Width == 0 {
					channels[ch].Width = enc.Width
				}
				if channels[ch].Height == 0 {
					channels[ch].Height = enc.Height
				}
				if channels[ch].AudioCodec == "" && enc.AudioEnable {
					channels[ch].AudioCodec = normalizeEncodeCompression(enc.AudioCodec)
				}
			}
		}
	}

	return channels, nil
}

type channelProbeResult struct {
	permitted  bool
	online     bool
	videoCodec string
	width      int
	height     int
	audioCodec string
	errMsg     string
}

func probeOneDahuaChannel(
	ctx context.Context,
	cli *dahua.Client,
	dev config.Device,
	usedPort int,
	ch, streamIdx int,
	pathBOnly bool,
	dialOpts dahua.DialOptions,
	extraProxyURLs ...string,
) (channelProbeResult, bool, error) {
	var sess *dahua.RealPlaySession
	var err error
	switchedToPathB := false

	if !pathBOnly && cli != nil {
		sess, err = cli.RealPlayPathA(ctx, ch, streamIdx)
		if err != nil {
			if errors.Is(err, dahua.ErrNoPermission) {
				return channelProbeResult{permitted: false, online: false, errMsg: "no permission"}, false, nil
			}
			if errors.Is(err, dahua.ErrNetForbidden) {
				return channelProbeResult{permitted: false, online: false, errMsg: "network forbidden"}, false, nil
			}
			if errors.Is(err, dahua.ErrChannelOffline) {
				return channelProbeResult{permitted: true, online: false, errMsg: "channel offline"}, false, nil
			}
			if errors.Is(err, dahua.ErrAuthFailed) || errors.Is(err, dahua.ErrAccountLocked) {
				return channelProbeResult{}, false, err
			}
			if ctx.Err() == nil {
				// Fall back to standalone OpenRealPlay (supports Path B 0x11 / redial).
				sess, err = dahua.OpenRealPlay(ctx, dev.Host, usedPort, dev.Username, dev.Password, ch, streamIdx, dialOpts)
				if err == nil && sess.Path() == dahua.RealPlayPathB {
					switchedToPathB = true
				}
			}
		}
	} else {
		sess, err = dahua.OpenRealPlay(ctx, dev.Host, usedPort, dev.Username, dev.Password, ch, streamIdx, dialOpts)
	}

	if err != nil {
		if errors.Is(err, dahua.ErrAuthFailed) || errors.Is(err, dahua.ErrAccountLocked) {
			return channelProbeResult{}, switchedToPathB, err
		}
		return classifyChannelProbeError(err, dev, extraProxyURLs...), switchedToPathB, nil
	}
	defer sess.Close()

	res := channelProbeResult{permitted: true}
	gotVideo := false
	readCtx := ctx
	var audioPeekCancel context.CancelFunc

	for {
		fr, rerr := sess.ReadFrame(readCtx)
		if rerr != nil {
			if audioPeekCancel != nil {
				audioPeekCancel()
			}
			if gotVideo {
				res.online = true
				return res, switchedToPathB, nil
			}
			return classifyChannelProbeError(rerr, dev, extraProxyURLs...), switchedToPathB, nil
		}

		switch fr.Kind {
		case dahua.FrameAudio:
			if ac := normalizeBridgeCodecName(fr.Codec); ac != "" && res.audioCodec == "" {
				res.audioCodec = ac
			}
			if gotVideo && res.audioCodec != "" {
				if audioPeekCancel != nil {
					audioPeekCancel()
				}
				res.online = true
				return res, switchedToPathB, nil
			}

		case dahua.FrameVideo:
			vc, w, h := inspectVideoFrameMetadata(fr)
			if vc != "" {
				res.videoCodec = vc
			}
			if w > 0 {
				res.width = w
			}
			if h > 0 {
				res.height = h
			}
			gotVideo = true
			res.online = true
			if res.audioCodec != "" {
				if audioPeekCancel != nil {
					audioPeekCancel()
				}
				return res, switchedToPathB, nil
			}
			// Briefly peek up to 120ms for an interleaved audio frame so
			// audioCodec is detected without adding meaningful latency.
			if audioPeekCancel == nil {
				readCtx, audioPeekCancel = context.WithTimeout(ctx, bridgeChannelAudioPeekTimeout)
			}
		}
	}
}

func classifyChannelProbeError(err error, dev config.Device, extraProxyURLs ...string) channelProbeResult {
	switch {
	case errors.Is(err, dahua.ErrNoPermission):
		return channelProbeResult{permitted: false, online: false, errMsg: "no permission"}
	case errors.Is(err, dahua.ErrNetForbidden):
		return channelProbeResult{permitted: false, online: false, errMsg: "network forbidden"}
	case errors.Is(err, dahua.ErrChannelOffline):
		return channelProbeResult{permitted: true, online: false, errMsg: "channel offline"}
	case errors.Is(err, context.DeadlineExceeded):
		return channelProbeResult{permitted: true, online: false, errMsg: "probe timeout"}
	default:
		return channelProbeResult{permitted: true, online: false, errMsg: sanitizeBridgeError(err, dev, extraProxyURLs...)}
	}
}

func inspectVideoFrameMetadata(fr dahua.MediaFrame) (codec string, width, height int) {
	codec = normalizeBridgeCodecName(fr.Codec)
	width = fr.Width
	height = fr.Height

	if codec == "" && len(fr.Payload) > 0 {
		switch mpegts.InferVideoCodec(mpegts.SplitAnnexB(fr.Payload)) {
		case mpegts.VideoH264:
			codec = "h264"
		case mpegts.VideoH265:
			codec = "h265"
		}
	}

	if (width <= 0 || height <= 0) && len(fr.Payload) > 0 {
		switch codec {
		case "h264":
			if sps, _ := fmp4.ExtractH264ParamSets(fr.Payload); len(sps) > 0 {
				if info, err := fmp4.ParseH264SPS(sps); err == nil {
					width = info.Width
					height = info.Height
				}
			}
		case "h265":
			if _, sps, _ := fmp4.ExtractH265ParamSets(fr.Payload); len(sps) > 0 {
				if info, err := fmp4.ParseH265SPS(sps); err == nil {
					width = info.Width
					height = info.Height
				}
			}
		}
	}
	return codec, width, height
}

func dialDahuaClientWithPortFallback(ctx context.Context, dev config.Device, dialOpts dahua.DialOptions) (*dahua.Client, int, error) {
	port := dev.Port
	if port <= 0 {
		port = 37777
	}
	if dialOpts.Timeout <= 0 {
		dialOpts.Timeout = defaultBridgeChannelDialTimeout
	}
	cli, err := dahua.DialWithOptions(ctx, dev.Host, port, dev.Username, dev.Password, dialOpts)
	if err == nil {
		return cli, port, nil
	}
	if port == 37777 && errors.Is(err, dahua.ErrDialUnreachable) && ctx.Err() == nil {
		fbCli, fbErr := dahua.DialWithOptions(ctx, dev.Host, 8888, dev.Username, dev.Password, dialOpts)
		if fbErr == nil {
			if camera.OnDahuaPortFallback != nil && dev.ID != "" {
				camera.OnDahuaPortFallback(dev.ID, 8888)
			}
			return fbCli, 8888, nil
		}
		if errors.Is(fbErr, dahua.ErrAuthFailed) || errors.Is(fbErr, dahua.ErrAccountLocked) {
			return nil, 8888, fbErr
		}
	}
	return nil, port, err
}

func (s *Server) probeGenericBridgeChannels(
	ctx context.Context,
	dev config.Device,
	probeLive bool,
	streamIdx int,
	perChannelTimeout time.Duration,
) ([]bridgeChannelInfo, error) {
	var channels []bridgeChannelInfo

	if cam, err := camera.Open(ctx, dev, defaultBridgeChannelDialTimeout); err == nil {
		defer cam.Close()
		if lister, ok := cam.(camera.RemoteDeviceLister); ok {
			if remotes, rerr := lister.GetRemoteDevices(ctx); rerr == nil && len(remotes) > 0 {
				for _, rc := range remotes {
					en := rc.Enable
					channels = append(channels, bridgeChannelInfo{
						Channel:       rc.Channel,
						Channel1:      rc.Channel + 1,
						Name:          strings.TrimSpace(rc.Name),
						Permitted:     true,
						Online:        rc.Enable,
						RemoteAddress: strings.TrimSpace(rc.Address),
						RemoteEnable:  &en,
					})
				}
			}
		}
	}

	if len(channels) == 0 {
		ch := 0
		if dev.NVRChannel > 0 {
			ch = dev.NVRChannel - 1
		}
		channels = []bridgeChannelInfo{{
			Channel:   ch,
			Channel1:  ch + 1,
			Name:      strings.TrimSpace(dev.Name),
			Permitted: true,
			Online:    !probeLive,
		}}
	}

	if !probeLive || s.bridgeStream == nil {
		return channels, nil
	}

	for i := range channels {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pCtx, pCancel := context.WithTimeout(ctx, perChannelTimeout)
		src, err := s.bridgeStream.openSource(pCtx, dev, channels[i].Channel, streamIdx)
		if err != nil {
			pCancel()
			res := classifyChannelProbeError(err, dev, s.proxyConfig().URL)
			channels[i].Permitted = res.permitted
			channels[i].Online = res.online
			channels[i].Error = res.errMsg
			continue
		}
		gotVideo := false
		for !gotVideo {
			fr, rerr := src.ReadFrame(pCtx)
			if rerr != nil {
				res := classifyChannelProbeError(rerr, dev)
				channels[i].Permitted = res.permitted
				channels[i].Online = res.online
				channels[i].Error = res.errMsg
				break
			}
			if fr.Kind == dahua.FrameAudio {
				if ac := normalizeBridgeCodecName(fr.Codec); ac != "" && channels[i].AudioCodec == "" {
					channels[i].AudioCodec = ac
				}
				continue
			}
			if fr.Kind == dahua.FrameVideo {
				vc, w, h := inspectVideoFrameMetadata(fr)
				channels[i].Permitted = true
				channels[i].Online = true
				channels[i].VideoCodec = vc
				channels[i].Width = w
				channels[i].Height = h
				channels[i].Error = ""
				gotVideo = true
			}
		}
		_ = src.Close()
		pCancel()
	}
	return channels, nil
}
