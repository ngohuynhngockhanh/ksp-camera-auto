package shinobi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/onvif"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/seetong"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tiandy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tplink"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/tvt"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/uniview"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/xiongmai"
)

// resolveONVIFStreamURI queries a Generic ONVIF device's live RTSP URI during
// context-aware Shinobi sync; swappable in tests for deterministic behavior.
var resolveONVIFStreamURI = defaultResolveONVIFStreamURI

func defaultResolveONVIFStreamURI(ctx context.Context, d config.Device, channel1Based int) string {
	if ctx == nil || strings.TrimSpace(d.Host) == "" {
		return ""
	}
	port := d.Port
	if port <= 0 {
		port = onvif.DefaultPort
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cl := onvif.New(d.Host, port, d.Username, d.Password, 3*time.Second)
	if d.RTSPPort > 0 && d.RTSPPort <= 65535 {
		cl.SetRTSPPort(d.RTSPPort)
	}
	defer cl.Close()
	ch0 := channel1Based - 1
	if ch0 < 0 {
		ch0 = 0
	}
	u, err := cl.GetStreamUri(probeCtx, ch0, 0)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(u)
}

var (
	shortChannelRe    = regexp.MustCompile(`^/(\d+)/\d+/?$`)
	hikChannelRe      = regexp.MustCompile(`(?i)/streaming/channels/(\d+)`)
	seetongMD5HexRe   = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)
	sanitizerRe       = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
	cameraNameRe      = regexp.MustCompile(`(?i)^camera\s*0*(\d+)$`)
	cameraPrefixRe    = regexp.MustCompile(`(?i)^camera0*(\d+)(?:\s|$)`)
	cameraCustomMidRe = regexp.MustCompile(`(?i)^(camera\d+_[a-zA-Z0-9_]+)(?:\s|$)`)
)

// GoldenCustRecordFlags enforces H.265 hvc1 tag and per-segment movflags=+faststart so
// each completed MP4 segment has a full moov atom at byte 0x1C (loads in 1 Range request on mobile/iOS).
const GoldenCustRecordFlags = "-tag:v hvc1 -segment_format_options movflags=+faststart"

// DefaultInputMapChoices returns the mandatory Shinobi input_map_choices structure
// so Shinobi's builders.js:398 never throws TypeError reading 'stream'.
func DefaultInputMapChoices() map[string][]string {
	return map[string][]string{
		"stream":              {},
		"snap":                {},
		"record":              {},
		"record_timelapse":    {},
		"detector":            {},
		"detector_object":     {},
		"detector_sip_buffer": {},
	}
}

// MarshalJSON ensures MonitorDetails always serializes the Golden SOP fields
// (input_map_choices, input_maps, snap, wall_clock_timestamp_ignore) required by Shinobi.
func (d MonitorDetails) MarshalJSON() ([]byte, error) {
	type Alias MonitorDetails
	if d.WallClockTimestampIgnore == "" {
		d.WallClockTimestampIgnore = "0"
	}
	if cutoffMin, err := strconv.Atoi(strings.TrimSpace(d.Cutoff)); err != nil || cutoffMin < 5 {
		d.Cutoff = "5"
	}
	payload := struct {
		Alias
		Snap            string              `json:"snap"`
		InputMaps       string              `json:"input_maps"`
		InputMapChoices map[string][]string `json:"input_map_choices"`
	}{
		Alias:           Alias(d),
		Snap:            "0",
		InputMaps:       "",
		InputMapChoices: DefaultInputMapChoices(),
	}
	return json.Marshal(payload)
}

// DeviceToMid generates a URL-safe, deterministic Shinobi monitor ID from a config.Device.
func DeviceToMid(d config.Device) string {
	trimmed := strings.TrimSpace(d.Name)
	if m := cameraCustomMidRe.FindStringSubmatch(trimmed); len(m) > 1 {
		return strings.ToLower(m[1])
	}
	if m := cameraNameRe.FindStringSubmatch(trimmed); len(m) > 1 {
		if num, err := strconv.Atoi(m[1]); err == nil && num > 0 {
			return fmt.Sprintf("camera%02d", num)
		}
	}
	if m := cameraPrefixRe.FindStringSubmatch(trimmed); len(m) > 1 {
		if num, err := strconv.Atoi(m[1]); err == nil && num > 0 {
			return fmt.Sprintf("camera%02d", num)
		}
	}
	sanitizedHost := sanitizerRe.ReplaceAllString(d.Host, "_")
	if d.NVRChannel > 0 {
		return fmt.Sprintf("cam_%s_c%d", sanitizedHost, d.NVRChannel)
	}
	if d.Port > 0 {
		return fmt.Sprintf("cam_%s_%d", sanitizedHost, d.Port)
	}
	return fmt.Sprintf("cam_%s", sanitizedHost)
}

// BuildMonitorConfig builds a Shinobi MonitorConfig from an inventory Device.
func (c *Client) BuildMonitorConfig(d config.Device) MonitorConfig {
	return c.BuildMonitorConfigWithContext(nil, d)
}

// BuildMonitorConfigWithContext builds a Shinobi MonitorConfig from an inventory
// Device. When ctx is non-nil and d.Vendor is VendorONVIF, it performs a
// best-effort ONVIF GetStreamUri query and falls back to "/0" if unreachable.
func (c *Client) BuildMonitorConfigWithContext(ctx context.Context, d config.Device) MonitorConfig {
	mid := DeviceToMid(d)
	name := strings.TrimSpace(d.Name)
	if name == "" {
		name = d.ID
	}

	channel := 1
	if d.NVRChannel > 0 {
		channel = d.NVRChannel
	}
	isNVR := d.IsNVR || d.NVRChannel > 0

	rtspPort := 554
	if d.RTSPPort > 0 && d.RTSPPort <= 65535 {
		rtspPort = d.RTSPPort
	}

	var path string
	switch d.Vendor {
	case config.VendorDahua:
		path = fmt.Sprintf("/cam/realmonitor?channel=%d&subtype=0", channel)
	case config.VendorHikvision:
		path = fmt.Sprintf("/Streaming/Channels/%d", channel*100+1)
	case config.VendorTiandy:
		path = tiandy.BuildRTSPLivePath(isNVR, channel, 0)
	case config.VendorRaysharp:
		path = fmt.Sprintf("/rtsp/streaming?channel=%d&subtype=0", channel)
	case config.VendorXiongmai:
		path = xiongmai.BuildRTSPPath(d.Username, d.Password, channel, 0)
	case config.VendorTVT:
		path = tvt.BuildRTSPLivePath(channel, 0)
	case config.VendorSeetong:
		path = seetong.BuildRTSPPath(d.Username, d.Password, 0)
	case config.VendorUniview:
		path = uniview.BuildRTSPLivePath(isNVR, channel, 0)
	case config.VendorTPLink:
		path = tplink.BuildRTSPLivePath(isNVR, channel, 0)
	case config.VendorONVIF:
		path = "/0"
		if ctx != nil {
			if rawURI := resolveONVIFStreamURI(ctx, d, channel); rawURI != "" {
				if parsed, perr := url.Parse(rawURI); perr == nil && parsed.Path != "" {
					path = parsed.RequestURI()
					if d.RTSPPort <= 0 {
						if pStr := strings.TrimSpace(parsed.Port()); pStr != "" {
							if p, aerr := strconv.Atoi(pStr); aerr == nil && p > 0 && p <= 65535 {
								rtspPort = p
							}
						}
					}
				}
			}
		}
	default:
		// Default to Dahua/Hik standard path
		path = fmt.Sprintf("/cam/realmonitor?channel=%d&subtype=0", channel)
	}

	rtspPortStr := strconv.Itoa(rtspPort)

	var autoHost string
	if d.Vendor == config.VendorSeetong {
		// Seetong / Topsee LIVE555 authenticates via ?username=...&password=<md5>
		// query parameters rather than RTSP URL userinfo.
		autoHost = seetong.BuildRTSPURL(d.Host, rtspPort, d.Username, d.Password, 0)
	} else if d.Username != "" && d.Password != "" {
		autoHost = fmt.Sprintf("rtsp://%s:%s@%s:%d%s",
			url.QueryEscape(d.Username),
			url.QueryEscape(d.Password),
			d.Host,
			rtspPort,
			path)
	} else if d.Username != "" {
		autoHost = fmt.Sprintf("rtsp://%s@%s:%d%s",
			url.QueryEscape(d.Username),
			d.Host,
			rtspPort,
			path)
	} else {
		autoHost = fmt.Sprintf("rtsp://%s:%d%s", d.Host, rtspPort, path)
	}

	acodec := "copy"
	streamAcodec := "copy"
	recordAcodec := "copy"
	switch d.Vendor {
	case config.VendorRaysharp, config.VendorXiongmai, config.VendorTVT, config.VendorSeetong,
		config.VendorTiandy, config.VendorUniview, config.VendorTPLink, config.VendorONVIF:
		// Raysharp, Xiongmai Sofia, TVT, Seetong/Topsee, Tiandy, Uniview,
		// TP-Link VIGI/Tapo, and Generic ONVIF commonly emit G.711A/G.711U
		// (8kHz) by default; disable audio copy to preserve 0% CPU zero-transcoding.
		acodec = "no"
		streamAcodec = "no"
		recordAcodec = "no"
	}

	return MonitorConfig{
		Mid:      mid,
		Ke:       c.groupKey,
		Name:     name,
		Type:     "h264",
		Mode:     "record",
		Host:     d.Host,
		Port:     rtspPortStr,
		Protocol: "rtsp",
		Path:     path,
		Ext:      "mp4",
		Details: MonitorDetails{
			AutoHost:                 autoHost,
			Muser:                    d.Username,
			Mpass:                    d.Password,
			Port:                     rtspPortStr,
			Protocol:                 "rtsp",
			StreamType:               "hls",
			StreamFlvType:            "ws",
			StreamVcodec:             "copy",
			StreamAcodec:             streamAcodec,
			Vcodec:                   "copy",
			Acodec:                   acodec,
			RecordVcodec:             "copy",
			RecordAcodec:             recordAcodec,
			CustInput:                "",                    // Input flag để trống
			CustStream:               "",                    // Stream flag để trống
			CustRecord:               GoldenCustRecordFlags, // Recording flag chuẩn H.265 Fragmented MP4
			WallClockTimestampIgnore: "0",                   // Luôn bật -use_wallclock_as_timestamps 1 ngăn ngừa lệch timescale
			Cutoff:                   "5",                   // Tối thiểu 5 phút / clip (-segment_time 300)
			Detector:                 "0",
		},
	}
}

// SyncToShinobi pushes all cameras from the inventory to Shinobi monitors.
// (Manual trigger: cameras.yaml -> Shinobi monitors)
func (c *Client) SyncToShinobi(ctx context.Context, inv *config.Inventory) (*SyncReport, error) {
	if inv == nil {
		return nil, fmt.Errorf("inventory is nil")
	}

	report := &SyncReport{
		Direction: "to_shinobi",
		Errors:    make([]string, 0),
	}

	existingMons, err := c.ListMonitors(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch existing monitors from shinobi: %w", err)
	}

	existingByMid := make(map[string]Monitor, len(existingMons))
	for _, m := range existingMons {
		existingByMid[m.Mid] = m
	}

	devices := inv.List()
	for _, d := range devices {
		monCfg := c.BuildMonitorConfigWithContext(ctx, d)
		existing, found := existingByMid[monCfg.Mid]

		if !found {
			if err := c.AddMonitor(ctx, monCfg); err != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("add monitor %s (%s): %v", monCfg.Mid, d.Host, err))
			} else {
				report.Created++
			}
			continue
		}

		// Check if config has changed
		existingDet := existing.ParseDetails()
		changed := existing.Name != monCfg.Name ||
			existing.Host != monCfg.Host ||
			existing.Path != monCfg.Path ||
			existingDet.AutoHost != monCfg.Details.AutoHost ||
			existingDet.Muser != monCfg.Details.Muser ||
			existingDet.Mpass != monCfg.Details.Mpass ||
			existingDet.CustRecord != monCfg.Details.CustRecord ||
			existingDet.WallClockTimestampIgnore != monCfg.Details.WallClockTimestampIgnore

		if changed {
			if err := c.EditMonitor(ctx, monCfg.Mid, monCfg); err != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("edit monitor %s (%s): %v", monCfg.Mid, d.Host, err))
			} else {
				report.Updated++
			}
		} else {
			report.Unchanged++
		}
	}

	return report, nil
}

// SyncFromShinobi pulls all monitors from Shinobi and imports/updates cameras in the inventory.
// (Manual trigger: Shinobi monitors -> cameras.yaml)
func (c *Client) SyncFromShinobi(ctx context.Context, inv *config.Inventory) (*SyncReport, error) {
	if inv == nil {
		return nil, fmt.Errorf("inventory is nil")
	}

	report := &SyncReport{
		Direction: "from_shinobi",
		Errors:    make([]string, 0),
	}

	mons, err := c.ListMonitors(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch monitors from shinobi: %w", err)
	}

	type parsedItem struct {
		dev         config.Device
		nvrChannel  int
		sawRTSPPort bool
	}

	var candidates []parsedItem

	for _, m := range mons {
		det := m.ParseDetails()
		host := strings.TrimSpace(m.Host)
		user := strings.TrimSpace(det.Muser)
		pass := strings.TrimSpace(det.Mpass)
		path := strings.TrimSpace(m.Path)
		pathForVendor := path

		if det.AutoHost != "" {
			if u, err := url.Parse(strings.TrimSpace(det.AutoHost)); err == nil && u.Host != "" {
				if h := u.Hostname(); h != "" {
					host = h
				}
				if u.Path != "" {
					path = u.Path
					pathForVendor = u.RequestURI()
				}
				if u.User != nil {
					user = u.User.Username()
					if p, ok := u.User.Password(); ok {
						pass = p
					}
				} else if user == "" {
					if qu := strings.TrimSpace(u.Query().Get("username")); qu != "" {
						user = qu
					}
				}
			}
		} else if user == "" && path != "" {
			if u, err := url.Parse(path); err == nil {
				if qu := strings.TrimSpace(u.Query().Get("username")); qu != "" {
					user = qu
				}
			}
		}

		if host == "" {
			report.Skipped++
			continue
		}

		vendor := detectVendorFromPath(pathForVendor)
		configPort := config.DefaultPortForVendor(vendor)
		// Check if host already exists in inventory with a different port (e.g. 8888 fallback)
		if existing, ok := inv.FindByHost(host, 0); ok && existing.Port > 0 {
			configPort = existing.Port
		}

		nvrChannel := parseChannelFromURLAndPath(det.AutoHost, path)
		rtspPort := ExtractMonitorRTSPPort(m)
		devRTSPPort := 0
		if rtspPort > 0 && rtspPort != 554 {
			devRTSPPort = rtspPort
		}

		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = m.Mid
		}

		candidates = append(candidates, parsedItem{
			dev: config.Device{
				Name:       name,
				Host:       host,
				Port:       configPort,
				RTSPPort:   devRTSPPort,
				Vendor:     vendor,
				Username:   user,
				Password:   pass,
				NVRChannel: nvrChannel,
			},
			nvrChannel:  nvrChannel,
			sawRTSPPort: rtspPort > 0,
		})
	}

	// Group candidates by host:port
	byAddr := make(map[string][]int)
	for i := range candidates {
		addr := candidates[i].dev.Addr()
		byAddr[addr] = append(byAddr[addr], i)
	}

	for addr, idxs := range byAddr {
		if len(idxs) >= 2 {
			// Multi-channel host
			for seq, i := range idxs {
				item := &candidates[i]
				ch := item.nvrChannel
				if ch <= 0 {
					ch = seq + 1
				}
				item.dev.NVRChannel = ch
				item.dev.ID = fmt.Sprintf("%s-c%d", addr, ch)
			}
		} else {
			// Single monitor for this host
			item := &candidates[idxs[0]]
			// If existing in inventory with ID = addr, or with -c1
			if existing, ok := inv.Get(addr); ok {
				item.dev.ID = existing.ID
				item.dev.NVRChannel = existing.NVRChannel
			} else if item.nvrChannel > 1 {
				item.dev.ID = fmt.Sprintf("%s-c%d", addr, item.nvrChannel)
			} else if existing, ok := inv.FindByHost(item.dev.Host, item.dev.Port); ok {
				item.dev.ID = existing.ID
				item.dev.NVRChannel = existing.NVRChannel
			} else {
				item.dev.ID = addr
				if item.nvrChannel == 1 {
					item.dev.NVRChannel = 0 // single camera default
				}
			}
		}
	}

	for _, item := range candidates {
		dev := item.dev
		existingDev, found := inv.Get(dev.ID)
		if !found {
			if fallback, ok := inv.FindByHost(dev.Host, dev.Port); ok && fallback.NVRChannel == dev.NVRChannel {
				existingDev = fallback
				found = true
				dev.ID = fallback.ID
			}
		}

		if found {
			// Preserve existing NVR linking settings
			dev.ID = existingDev.ID
			dev.NVRID = existingDev.NVRID
			dev.NVRName = existingDev.NVRName
			dev.NoStorage = existingDev.NoStorage
			dev.IsNVR = existingDev.IsNVR
			dev.NVRWatchdog = existingDev.NVRWatchdog
			dev.NVRSyncTimeFromHost = existingDev.NVRSyncTimeFromHost
			if dev.Password == "" {
				dev.Password = existingDev.Password
			}
			if dev.Username == "" {
				dev.Username = existingDev.Username
			}
			if dev.RTSPPort == 0 && !item.sawRTSPPort && existingDev.RTSPPort > 0 {
				dev.RTSPPort = existingDev.RTSPPort
			}
			if err := inv.Upsert(dev); err != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("update device %s: %v", dev.ID, err))
			} else {
				report.Skipped++
			}
		} else {
			if err := inv.Upsert(dev); err != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("insert device %s: %v", dev.ID, err))
			} else {
				report.Added++
			}
		}
	}

	return report, nil
}

// ExtractMonitorHostAndRTSPPort extracts the camera/NVR host and RTSP port from
// a Shinobi Monitor (preferring the URL port in details.auto_host, then m.Port,
// then details.port). Non-RTSP monitors (e.g. HTTP bridge/rescued streams)
// return port 0 so HTTP ports are never mistaken for RTSP ports.
func ExtractMonitorHostAndRTSPPort(m Monitor) (host string, rtspPort int) {
	det := m.ParseDetails()
	host = strings.TrimSpace(m.Host)

	autoHost := strings.TrimSpace(det.AutoHost)
	hasRTSPAutoHost := false
	if autoHost != "" {
		if u, err := url.Parse(autoHost); err == nil {
			scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
			if scheme != "" && scheme != "rtsp" && scheme != "rtsps" {
				return "", 0
			}
			if scheme == "rtsp" || scheme == "rtsps" {
				hasRTSPAutoHost = true
			}
			if h := strings.TrimSpace(u.Hostname()); h != "" {
				host = h
			}
			if pStr := strings.TrimSpace(u.Port()); pStr != "" {
				if p, err := strconv.Atoi(pStr); err == nil && p > 0 && p <= 65535 {
					return host, p
				}
			}
		}
	}

	proto := strings.ToLower(strings.TrimSpace(m.Protocol))
	if proto == "" {
		proto = strings.ToLower(strings.TrimSpace(det.Protocol))
	}
	if !hasRTSPAutoHost && proto != "" && proto != "rtsp" && proto != "rtsps" {
		return "", 0
	}

	for _, rawPort := range []string{m.Port.String(), det.Port} {
		if p, err := strconv.Atoi(strings.TrimSpace(rawPort)); err == nil && p > 0 && p <= 65535 {
			return host, p
		}
	}
	return host, 0
}

// ExtractMonitorRTSPPort extracts the configured RTSP port from a Shinobi
// Monitor, returning 0 if unavailable or if the monitor is not RTSP.
func ExtractMonitorRTSPPort(m Monitor) int {
	_, p := ExtractMonitorHostAndRTSPPort(m)
	return p
}

func detectVendorFromPath(path string) config.Vendor {
	p := strings.ToLower(path)
	switch {
	case strings.Contains(p, "/cam/realmonitor"):
		return config.VendorDahua
	case strings.Contains(p, "/rtsp/streaming"):
		return config.VendorRaysharp
	case strings.Contains(p, "real_stream") || strings.Contains(p, "_stream=") || (strings.Contains(p, "user=") && strings.Contains(p, "_password=")):
		return config.VendorXiongmai
	case tvt.IsTVTRTSPPath(p):
		return config.VendorTVT
	case isSeetongRTSPPath(path):
		return config.VendorSeetong
	case strings.Contains(p, "/streaming/channels"):
		return config.VendorHikvision
	case uniview.IsUniviewRTSPPath(path):
		return config.VendorUniview
	case tiandy.IsTiandyRTSPPath(path):
		return config.VendorTiandy
	case tplink.IsTPLinkRTSPPath(path):
		return config.VendorTPLink
	case isGenericONVIFRTSPPath(path):
		return config.VendorONVIF
	default:
		return config.VendorHikvision
	}
}

func isGenericONVIFRTSPPath(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil {
			s = u.Path
		}
	}
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	clean := strings.ToLower(strings.TrimRight(s, "/"))
	switch clean {
	case "/0", "/1", "/onvif1", "/onvif2", "/live/ch0", "/live/ch00_0", "/live/ch00_1":
		return true
	default:
		return false
	}
}

func isSeetongRTSPPath(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if u, err := url.Parse(s); err == nil {
		cleanPath := strings.ToLower(strings.TrimRight(u.Path, "/"))
		if cleanPath == "/mpeg4" || cleanPath == "/mpeg4cif" {
			return true
		}
		if u.RawQuery != "" {
			q := u.Query()
			if strings.TrimSpace(q.Get("username")) != "" && seetongMD5HexRe.MatchString(strings.TrimSpace(q.Get("password"))) {
				return true
			}
		}
	}
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "/mpeg4?") || strings.HasPrefix(lower, "/mpeg4cif?") ||
		lower == "/mpeg4" || lower == "/mpeg4cif"
}

func parseChannelFromURLAndPath(rawURL, path string) int {
	if ch, ok := tvt.ParseChannelFromRTSP(rawURL, path); ok {
		return ch
	}
	if ch, ok := uniview.ParseChannelFromRTSP(rawURL, path); ok {
		return ch
	}
	if ch, ok := tiandy.ParseChannelFromRTSP(rawURL, path); ok {
		return ch
	}
	if ch, ok := tplink.ParseChannelFromRTSP(rawURL, path); ok {
		return ch
	}
	if rawURL != "" {
		if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
			if n, err := strconv.Atoi(u.Query().Get("channel")); err == nil && n > 0 {
				return n
			}
		}
	}
	if path != "" {
		if m := shortChannelRe.FindStringSubmatch(path); m != nil {
			if n, _ := strconv.Atoi(m[1]); n > 0 {
				return n
			}
		}
		if m := hikChannelRe.FindStringSubmatch(path); m != nil {
			if id, _ := strconv.Atoi(m[1]); id >= 100 {
				return id / 100
			} else if id > 0 {
				return id
			}
		}
	}
	return 0
}
