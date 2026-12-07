package dahua

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

const timeConfigLayout = "2006-01-02 15:04:05"

// DSTTimePoint describes a Daylight Saving Time transition rule in Dahua's
// Locales config table (Month/Week/Day/Hour/Minute).
type DSTTimePoint struct {
	Month  int `json:"month"`
	Week   int `json:"week"`
	Day    int `json:"day"`
	Hour   int `json:"hour"`
	Minute int `json:"minute"`
}

// ZoneAndDST carries Dahua DVRIP timezone index, DST toggle/bias/transitions,
// and date/time display format from the NTP and Locales configManager tables.
// Nested inside TimeConfig so callers embedding dahua.TimeConfig alongside
// camera.ZoneAndDSTUpdate never collide on field names or JSON tags.
type ZoneAndDST struct {
	TimeZoneIndex int           `json:"timeZoneIndex"`
	DSTEnable     bool          `json:"dstEnable"`
	DSTBiasMin    int           `json:"dstBiasMin,omitempty"`
	TimeFormat    string        `json:"timeFormat,omitempty"`
	DSTStart      *DSTTimePoint `json:"dstStart,omitempty"`
	DSTEnd        *DSTTimePoint `json:"dstEnd,omitempty"`
}

// NTPSyncStatus holds the last NTP synchronization result returned by
// netApp.getLastStatusWithNTP on Dahua/KBVision NVRs.
type NTPSyncStatus struct {
	LastStatus bool   `json:"lastStatus"`
	Time       string `json:"time"`
}

type TimeConfig struct {
	CurrentTime  string      `json:"currentTime"`
	NTPEnable    bool        `json:"ntpEnable"`
	NTPAddress   string      `json:"ntpAddress"`
	NTPPort      int         `json:"ntpPort"`
	UpdatePeriod int         `json:"updatePeriod"`
	TimeZone     int         `json:"timeZone"`
	TimeZoneDesc string      `json:"timeZoneDesc"`
	ZoneAndDST   *ZoneAndDST `json:"zoneAndDST,omitempty"`
}

// GetWebPort reads the device's configured HTTP web/CGI service port from the
// DVRIP configManager "Web" table (e.g. 80, 81, 8080).
func (c *Client) GetWebPort() (int, error) {
	table, err := c.getObjectTable("Web")
	if err != nil {
		return 0, err
	}
	port := anyInt(table["Port"])
	if port <= 0 || port > 65535 {
		return 0, fmt.Errorf("dahua: invalid Web port %v in Web config", table["Port"])
	}
	return port, nil
}

func resolveWebPort(c *Client) int {
	if c != nil {
		if p, err := c.GetWebPort(); err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return 80
}

func splitHostAndOptionalPort(host string) (bareHost string, port int, hasPort bool) {
	host = strings.TrimSpace(host)
	if h, pStr, err := net.SplitHostPort(host); err == nil {
		p, perr := strconv.Atoi(pStr)
		if perr == nil && p > 0 && p <= 65535 {
			return h, p, true
		}
		return h, 0, true
	}
	return strings.Trim(host, "[]"), 0, false
}

func formatHTTPHostPort(host string, port int) string {
	bare, explicit, hasPort := splitHostAndOptionalPort(host)
	if port > 0 && port <= 65535 {
		return net.JoinHostPort(bare, strconv.Itoa(port))
	}
	if hasPort && explicit > 0 {
		return net.JoinHostPort(bare, strconv.Itoa(explicit))
	}
	return net.JoinHostPort(bare, "80")
}

func anyBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case json.Number:
		i, _ := x.Int64()
		return i != 0
	case string:
		s := strings.TrimSpace(x)
		return strings.EqualFold(s, "true") || s == "1"
	}
	return false
}

func anyString(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func parseDSTTimePoint(v any) *DSTTimePoint {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	return &DSTTimePoint{
		Month:  anyInt(m["Month"]),
		Week:   anyInt(m["Week"]),
		Day:    anyInt(m["Day"]),
		Hour:   anyInt(m["Hour"]),
		Minute: anyInt(m["Minute"]),
	}
}

func mergeDSTTimePoint(dst map[string]any, key string, pt *DSTTimePoint) {
	if pt == nil {
		return
	}
	existing, _ := dst[key].(map[string]any)
	obj := make(map[string]any, len(existing)+5)
	for k, v := range existing {
		obj[k] = v
	}
	obj["Month"] = pt.Month
	obj["Week"] = pt.Week
	obj["Day"] = pt.Day
	obj["Hour"] = pt.Hour
	obj["Minute"] = pt.Minute
	dst[key] = obj
}

func parseLocalesZoneAndDST(loc map[string]any, tzIndex int) *ZoneAndDST {
	dstEnable := anyBool(loc["DSTEnable"])
	bias := anyInt(loc["DSTBias"])
	if bias == 0 {
		bias = anyInt(loc["DSTBiasMin"])
	}
	if bias == 0 {
		bias = anyInt(loc["DSTOffset"])
	}
	if bias == 0 && dstEnable {
		bias = 60
	}
	if tzIndex == 0 {
		if ltz := anyInt(loc["TimeZone"]); ltz != 0 {
			tzIndex = ltz
		}
	}
	return &ZoneAndDST{
		TimeZoneIndex: tzIndex,
		DSTEnable:     dstEnable,
		DSTBiasMin:    bias,
		TimeFormat:    anyString(loc["TimeFormat"]),
		DSTStart:      parseDSTTimePoint(loc["DSTStart"]),
		DSTEnd:        parseDSTTimePoint(loc["DSTEnd"]),
	}
}

// GetCurrentTime reads the device clock via pure DVRIP global.getCurrentTime.
func (c *Client) GetCurrentTime(ctx context.Context) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	resp, err := c.Call("global.getCurrentTime", nil)
	if err != nil {
		return "", err
	}
	if !resp.ok() {
		return "", fmt.Errorf("global.getCurrentTime failed: %s", respErr(resp))
	}
	var params map[string]any
	if len(resp.Params) > 0 && json.Unmarshal(resp.Params, &params) == nil {
		for _, k := range []string{"time", "Time", "currentTime"} {
			if s := anyString(params[k]); s != "" {
				return s, nil
			}
		}
	}
	var direct string
	if len(resp.Result) > 0 && json.Unmarshal(resp.Result, &direct) == nil && strings.TrimSpace(direct) != "" {
		return strings.TrimSpace(direct), nil
	}
	return "", fmt.Errorf("global.getCurrentTime returned empty time (params=%s)", string(resp.Params))
}

// SetCurrentTime sets the device clock via pure DVRIP global.setCurrentTime.
func (c *Client) SetCurrentTime(ctx context.Context, currentTime string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if _, err := time.ParseInLocation(timeConfigLayout, currentTime, time.Local); err != nil {
		return fmt.Errorf("invalid device datetime: %w", err)
	}
	resp, err := c.Call("global.setCurrentTime", map[string]any{"time": currentTime})
	if err != nil {
		return err
	}
	if !resp.ok() {
		return fmt.Errorf("global.setCurrentTime failed: %s", respErr(resp))
	}
	return nil
}

// GetTimeConfigDVRIP reads device time, NTP, and Locales (DST/TimeFormat) over
// pure DVRIP without opening any HTTP connection.
func (c *Client) GetTimeConfigDVRIP(ctx context.Context) (TimeConfig, error) {
	if ctx != nil && ctx.Err() != nil {
		return TimeConfig{}, ctx.Err()
	}
	clock, err := c.GetCurrentTime(ctx)
	if err != nil {
		return TimeConfig{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return TimeConfig{}, ctx.Err()
	}
	ntpTbl, err := c.getObjectTable("NTP")
	if err != nil {
		return TimeConfig{}, err
	}
	cfg := TimeConfig{
		CurrentTime:  clock,
		NTPEnable:    anyBool(ntpTbl["Enable"]),
		NTPAddress:   anyString(ntpTbl["Address"]),
		NTPPort:      anyInt(ntpTbl["Port"]),
		UpdatePeriod: anyInt(ntpTbl["UpdatePeriod"]),
		TimeZone:     anyInt(ntpTbl["TimeZone"]),
		TimeZoneDesc: anyString(ntpTbl["TimeZoneDesc"]),
	}
	if ctx == nil || ctx.Err() == nil {
		if locTbl, locErr := c.getObjectTable("Locales"); locErr == nil && len(locTbl) > 0 {
			cfg.ZoneAndDST = parseLocalesZoneAndDST(locTbl, cfg.TimeZone)
		}
	}
	return cfg, nil
}

// SetTimeConfigDVRIP writes device time (global.setCurrentTime), NTP
// (configManager.setConfig "NTP"), and optional Locales DST/TimeFormat
// (configManager.setConfig "Locales") over pure DVRIP.
func (c *Client) SetTimeConfigDVRIP(ctx context.Context, cfg TimeConfig) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if cfg.CurrentTime != "" {
		if err := c.SetCurrentTime(ctx, cfg.CurrentTime); err != nil {
			return err
		}
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if cfg.NTPAddress == "" {
		cfg.NTPAddress = "time.google.com"
	}
	if cfg.NTPPort == 0 {
		cfg.NTPPort = 123
	}
	if cfg.UpdatePeriod <= 0 {
		cfg.UpdatePeriod = 60
	}
	tz := cfg.TimeZone
	if tz == 0 && cfg.ZoneAndDST != nil && cfg.ZoneAndDST.TimeZoneIndex != 0 {
		tz = cfg.ZoneAndDST.TimeZoneIndex
	}

	ntpTbl, err := c.getObjectTable("NTP")
	if err != nil || ntpTbl == nil {
		ntpTbl = map[string]any{}
	}
	ntpTbl["Enable"] = cfg.NTPEnable
	ntpTbl["Address"] = cfg.NTPAddress
	ntpTbl["Port"] = cfg.NTPPort
	ntpTbl["UpdatePeriod"] = cfg.UpdatePeriod
	ntpTbl["TimeZone"] = tz
	if cfg.TimeZoneDesc != "" {
		ntpTbl["TimeZoneDesc"] = cfg.TimeZoneDesc
	}
	if err := c.setObjectTable("NTP", ntpTbl); err != nil {
		return err
	}

	if cfg.ZoneAndDST != nil {
		if err := c.setLocalesDVRIP(ctx, *cfg.ZoneAndDST); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) setLocalesDVRIP(ctx context.Context, z ZoneAndDST) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	locTbl, err := c.getObjectTable("Locales")
	if err != nil {
		return err
	}
	if locTbl == nil {
		locTbl = map[string]any{}
	}
	locTbl["DSTEnable"] = z.DSTEnable
	if z.TimeFormat != "" {
		locTbl["TimeFormat"] = z.TimeFormat
	}
	if z.DSTStart != nil {
		mergeDSTTimePoint(locTbl, "DSTStart", z.DSTStart)
	}
	if z.DSTEnd != nil {
		mergeDSTTimePoint(locTbl, "DSTEnd", z.DSTEnd)
	}
	if z.DSTBiasMin > 0 {
		if _, exists := locTbl["DSTBias"]; exists {
			locTbl["DSTBias"] = z.DSTBiasMin
		} else if _, exists := locTbl["DSTOffset"]; exists {
			locTbl["DSTOffset"] = z.DSTBiasMin
		}
	}
	return c.setObjectTable("Locales", locTbl)
}

// GetZoneAndDST reads timezone index (NTP.TimeZone) and Locales DST/TimeFormat
// over pure DVRIP.
func (c *Client) GetZoneAndDST(ctx context.Context) (ZoneAndDST, error) {
	if ctx != nil && ctx.Err() != nil {
		return ZoneAndDST{}, ctx.Err()
	}
	var tz int
	if ntpTbl, err := c.getObjectTable("NTP"); err == nil {
		tz = anyInt(ntpTbl["TimeZone"])
	}
	locTbl, err := c.getObjectTable("Locales")
	if err != nil {
		return ZoneAndDST{}, err
	}
	return *parseLocalesZoneAndDST(locTbl, tz), nil
}

// SetZoneAndDST updates timezone index (NTP.TimeZone) and Locales DST/TimeFormat
// over pure DVRIP, returning the live read-back state.
func (c *Client) SetZoneAndDST(ctx context.Context, z ZoneAndDST) (ZoneAndDST, error) {
	if ctx != nil && ctx.Err() != nil {
		return ZoneAndDST{}, ctx.Err()
	}
	if ntpTbl, err := c.getObjectTable("NTP"); err == nil && ntpTbl != nil {
		if anyInt(ntpTbl["TimeZone"]) != z.TimeZoneIndex {
			ntpTbl["TimeZone"] = z.TimeZoneIndex
			if err := c.setObjectTable("NTP", ntpTbl); err != nil {
				return ZoneAndDST{}, err
			}
		}
	}
	if err := c.setLocalesDVRIP(ctx, z); err != nil {
		return ZoneAndDST{}, err
	}
	return c.GetZoneAndDST(ctx)
}

// AdjustTimeWithNTP triggers an immediate on-demand NTP clock sync via
// netApp.adjustTimeWithNTP.
func (c *Client) AdjustTimeWithNTP(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	resp, err := c.Call("netApp.adjustTimeWithNTP", nil)
	if err != nil {
		return err
	}
	if !resp.ok() {
		return fmt.Errorf("netApp.adjustTimeWithNTP failed: %s", respErr(resp))
	}
	return nil
}

// GetLastNTPStatus queries netApp.getLastStatusWithNTP for the most recent NTP
// synchronization outcome and timestamp.
func (c *Client) GetLastNTPStatus(ctx context.Context) (NTPSyncStatus, error) {
	if ctx != nil && ctx.Err() != nil {
		return NTPSyncStatus{}, ctx.Err()
	}
	resp, err := c.Call("netApp.getLastStatusWithNTP", nil)
	if err != nil {
		return NTPSyncStatus{}, err
	}
	if !resp.ok() {
		return NTPSyncStatus{}, fmt.Errorf("netApp.getLastStatusWithNTP failed: %s", respErr(resp))
	}
	var raw map[string]any
	if err := json.Unmarshal(resp.Params, &raw); err != nil {
		return NTPSyncStatus{}, fmt.Errorf("netApp.getLastStatusWithNTP: decode: %w", err)
	}
	info := raw
	if sub, ok := raw["Info"].(map[string]any); ok {
		info = sub
	} else if sub, ok := raw["info"].(map[string]any); ok {
		info = sub
	}
	return NTPSyncStatus{
		LastStatus: anyBool(info["LastStatus"]),
		Time:       anyString(info["Time"]),
	}, nil
}

// GetTimeConfig reads device clock, NTP, and Locales over the existing DVRIP
// session first, falling back to HTTP CGI (using dynamically discovered
// Web.Port rather than hardcoded :80) only when DVRIP RPCs are unsupported.
func (c *Client) GetTimeConfig(ctx context.Context) (TimeConfig, error) {
	cfg, dvripErr := c.GetTimeConfigDVRIP(ctx)
	if dvripErr == nil {
		return cfg, nil
	}
	if ctx != nil && ctx.Err() != nil {
		return TimeConfig{}, ctx.Err()
	}
	if c.host == "" {
		return TimeConfig{}, dvripErr
	}
	webPort := resolveWebPort(c)
	cgiCfg, cgiErr := getTimeConfigCGI(ctx, formatHTTPHostPort(c.host, webPort), c.user, c.pass)
	if cgiErr == nil {
		return cgiCfg, nil
	}
	return TimeConfig{}, fmt.Errorf("dahua: getTimeConfig %s: dvrip: %v; cgi(port %d): %w", c.host, dvripErr, webPort, cgiErr)
}

// SetTimeConfig writes device clock, NTP, and optional Locales over the existing
// DVRIP session first, falling back to HTTP CGI (using dynamically discovered
// Web.Port rather than hardcoded :80) only when DVRIP RPCs are unsupported.
func (c *Client) SetTimeConfig(ctx context.Context, cfg TimeConfig) error {
	if cfg.CurrentTime != "" {
		if _, err := time.ParseInLocation(timeConfigLayout, cfg.CurrentTime, time.Local); err != nil {
			return fmt.Errorf("invalid device datetime: %w", err)
		}
	}
	dvripErr := c.SetTimeConfigDVRIP(ctx, cfg)
	if dvripErr == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if c.host == "" {
		return dvripErr
	}
	webPort := resolveWebPort(c)
	if cgiErr := setTimeConfigCGI(ctx, formatHTTPHostPort(c.host, webPort), c.user, c.pass, cfg); cgiErr == nil {
		return nil
	} else {
		return fmt.Errorf("dahua: setTimeConfig %s: dvrip: %v; cgi(port %d): %w", c.host, dvripErr, webPort, cgiErr)
	}
}

func dahuaCGI(ctx context.Context, host, user, pass, path string, q url.Values) (string, error) {
	u := url.URL{Scheme: "http", Host: host, Path: path, RawQuery: q.Encode()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Transport: isapi.NewDigestTransport(user, pass, proxy.HTTPTransport(nil))}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	body := strings.TrimSpace(string(b))
	if resp.StatusCode/100 != 2 || strings.HasPrefix(body, "Error") {
		return "", fmt.Errorf("dahua CGI %s: HTTP %d: %s", path, resp.StatusCode, body)
	}
	return body, nil
}

func parseConfigLines(body string) map[string]string {
	out := map[string]string{}
	s := bufio.NewScanner(strings.NewReader(body))
	for s.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(s.Text()), "=")
		if ok {
			out[strings.TrimPrefix(k, "table.NTP.")] = strings.TrimSpace(v)
		}
	}
	return out
}

func parsePrefixedConfigLines(body, prefix string) map[string]string {
	out := map[string]string{}
	s := bufio.NewScanner(strings.NewReader(body))
	for s.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(s.Text()), "=")
		if ok {
			out[strings.TrimPrefix(k, prefix)] = strings.TrimSpace(v)
		}
	}
	return out
}

func getTimeConfigCGI(ctx context.Context, hostPort, user, pass string) (TimeConfig, error) {
	clock, err := dahuaCGI(ctx, hostPort, user, pass, "/cgi-bin/global.cgi", url.Values{"action": {"getCurrentTime"}})
	if err != nil {
		return TimeConfig{}, err
	}
	ntp, err := dahuaCGI(ctx, hostPort, user, pass, "/cgi-bin/configManager.cgi", url.Values{"action": {"getConfig"}, "name": {"NTP"}})
	if err != nil {
		return TimeConfig{}, err
	}
	v := parseConfigLines(ntp)
	port, _ := strconv.Atoi(v["Port"])
	period, _ := strconv.Atoi(v["UpdatePeriod"])
	tz, _ := strconv.Atoi(v["TimeZone"])
	cfg := TimeConfig{
		CurrentTime:  strings.TrimPrefix(clock, "result="),
		NTPEnable:    strings.EqualFold(v["Enable"], "true"),
		NTPAddress:   v["Address"],
		NTPPort:      port,
		UpdatePeriod: period,
		TimeZone:     tz,
		TimeZoneDesc: v["TimeZoneDesc"],
	}
	if locBody, locErr := dahuaCGI(ctx, hostPort, user, pass, "/cgi-bin/configManager.cgi", url.Values{"action": {"getConfig"}, "name": {"Locales"}}); locErr == nil {
		lv := parsePrefixedConfigLines(locBody, "table.Locales.")
		if len(lv) > 0 {
			dstEnable := strings.EqualFold(lv["DSTEnable"], "true")
			bias := 0
			if dstEnable {
				bias = 60
			}
			cfg.ZoneAndDST = &ZoneAndDST{
				TimeZoneIndex: tz,
				DSTEnable:     dstEnable,
				DSTBiasMin:    bias,
				TimeFormat:    lv["TimeFormat"],
			}
		}
	}
	return cfg, nil
}

func setTimeConfigCGI(ctx context.Context, hostPort, user, pass string, cfg TimeConfig) error {
	if cfg.CurrentTime != "" {
		if _, err := time.ParseInLocation(timeConfigLayout, cfg.CurrentTime, time.Local); err != nil {
			return fmt.Errorf("invalid device datetime: %w", err)
		}
		if _, err := dahuaCGI(ctx, hostPort, user, pass, "/cgi-bin/global.cgi", url.Values{"action": {"setCurrentTime"}, "time": {cfg.CurrentTime}}); err != nil {
			return err
		}
	}
	if cfg.NTPAddress == "" {
		cfg.NTPAddress = "time.google.com"
	}
	if cfg.NTPPort == 0 {
		cfg.NTPPort = 123
	}
	if cfg.UpdatePeriod <= 0 {
		cfg.UpdatePeriod = 60
	}
	tz := cfg.TimeZone
	if tz == 0 && cfg.ZoneAndDST != nil && cfg.ZoneAndDST.TimeZoneIndex != 0 {
		tz = cfg.ZoneAndDST.TimeZoneIndex
	}
	q := url.Values{"action": {"setConfig"}}
	q.Set("NTP.Enable", strconv.FormatBool(cfg.NTPEnable))
	q.Set("NTP.Address", cfg.NTPAddress)
	q.Set("NTP.Port", strconv.Itoa(cfg.NTPPort))
	q.Set("NTP.UpdatePeriod", strconv.Itoa(cfg.UpdatePeriod))
	q.Set("NTP.TimeZone", strconv.Itoa(tz))
	if cfg.TimeZoneDesc != "" {
		q.Set("NTP.TimeZoneDesc", cfg.TimeZoneDesc)
	}
	if _, err := dahuaCGI(ctx, hostPort, user, pass, "/cgi-bin/configManager.cgi", q); err != nil {
		return err
	}
	if cfg.ZoneAndDST != nil {
		lq := url.Values{"action": {"setConfig"}}
		lq.Set("Locales.DSTEnable", strconv.FormatBool(cfg.ZoneAndDST.DSTEnable))
		if cfg.ZoneAndDST.TimeFormat != "" {
			lq.Set("Locales.TimeFormat", cfg.ZoneAndDST.TimeFormat)
		}
		_, _ = dahuaCGI(ctx, hostPort, user, pass, "/cgi-bin/configManager.cgi", lq)
	}
	return nil
}

func shouldTryDVRIPForHost(host string, port int) (bareHost string, dvripPort int, tryDVRIP bool) {
	bare, explicitPort, hasPort := splitHostAndOptionalPort(host)
	if port > 0 {
		return bare, port, true
	}
	if !hasPort {
		return bare, 37777, true
	}
	if explicitPort == 37777 || explicitPort == kbvisionFallbackPort {
		return bare, explicitPort, true
	}
	return bare, 0, false
}

// GetTimeConfig reads the device clock, NTP, and Locales config, trying pure
// DVRIP (:37777 / :8888 fallback) FIRST and falling back to HTTP CGI (using
// dynamically discovered Web.Port instead of hardcoded :80) only when DVRIP is
// unavailable or unsupported.
func GetTimeConfig(ctx context.Context, host, user, pass string) (TimeConfig, error) {
	return GetTimeConfigWithOptions(ctx, host, 0, user, pass, DialOptions{})
}

// GetTimeConfigWithPort is like GetTimeConfig with an explicit DVRIP port.
func GetTimeConfigWithPort(ctx context.Context, host string, port int, user, pass string) (TimeConfig, error) {
	return GetTimeConfigWithOptions(ctx, host, port, user, pass, DialOptions{})
}

// GetTimeConfigWithOptions is like GetTimeConfigWithPort with explicit DialOptions.
func GetTimeConfigWithOptions(ctx context.Context, host string, port int, user, pass string, opts DialOptions) (TimeConfig, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	bareHost, dvripPort, tryDVRIP := shouldTryDVRIPForHost(host, port)
	if tryDVRIP {
		dialOpts := opts
		if dialOpts.Timeout <= 0 {
			dialOpts.Timeout = 4 * time.Second
		}
		cli, _, dialErr := dialDahuaWithKBVisionFallback(ctx, bareHost, dvripPort, user, pass, dialOpts)
		if dialErr != nil {
			if errors.Is(dialErr, ErrAuthFailed) || errors.Is(dialErr, ErrAccountLocked) {
				return TimeConfig{}, dialErr
			}
			// DVRIP unreachable: fall back to HTTP CGI.
			return getTimeConfigCGI(ctx, formatHTTPHostPort(bareHost, 80), user, pass)
		}
		defer cli.Close()
		cfg, dvripErr := cli.GetTimeConfigDVRIP(ctx)
		if dvripErr == nil {
			return cfg, nil
		}
		if ctx.Err() != nil {
			return TimeConfig{}, ctx.Err()
		}
		webPort := resolveWebPort(cli)
		cgiCfg, cgiErr := getTimeConfigCGI(ctx, formatHTTPHostPort(bareHost, webPort), user, pass)
		if cgiErr == nil {
			return cgiCfg, nil
		}
		return TimeConfig{}, fmt.Errorf("dahua: getTimeConfig %s: dvrip: %v; cgi(port %d): %w", bareHost, dvripErr, webPort, cgiErr)
	}
	return getTimeConfigCGI(ctx, host, user, pass)
}

// SetTimeConfig writes the device clock, NTP, and optional Locales config,
// trying pure DVRIP (:37777 / :8888 fallback) FIRST and falling back to HTTP
// CGI (using dynamically discovered Web.Port instead of hardcoded :80) only
// when DVRIP is unavailable or unsupported.
func SetTimeConfig(ctx context.Context, host, user, pass string, cfg TimeConfig) error {
	return SetTimeConfigWithOptions(ctx, host, 0, user, pass, cfg, DialOptions{})
}

// SetTimeConfigWithPort is like SetTimeConfig with an explicit DVRIP port.
func SetTimeConfigWithPort(ctx context.Context, host string, port int, user, pass string, cfg TimeConfig) error {
	return SetTimeConfigWithOptions(ctx, host, port, user, pass, cfg, DialOptions{})
}

// SetTimeConfigWithOptions is like SetTimeConfigWithPort with explicit DialOptions.
func SetTimeConfigWithOptions(ctx context.Context, host string, port int, user, pass string, cfg TimeConfig, opts DialOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.CurrentTime != "" {
		if _, err := time.ParseInLocation(timeConfigLayout, cfg.CurrentTime, time.Local); err != nil {
			return fmt.Errorf("invalid device datetime: %w", err)
		}
	}
	bareHost, dvripPort, tryDVRIP := shouldTryDVRIPForHost(host, port)
	if tryDVRIP {
		dialOpts := opts
		if dialOpts.Timeout <= 0 {
			dialOpts.Timeout = 4 * time.Second
		}
		cli, _, dialErr := dialDahuaWithKBVisionFallback(ctx, bareHost, dvripPort, user, pass, dialOpts)
		if dialErr != nil {
			if errors.Is(dialErr, ErrAuthFailed) || errors.Is(dialErr, ErrAccountLocked) {
				return dialErr
			}
			return setTimeConfigCGI(ctx, formatHTTPHostPort(bareHost, 80), user, pass, cfg)
		}
		defer cli.Close()
		dvripErr := cli.SetTimeConfigDVRIP(ctx, cfg)
		if dvripErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		webPort := resolveWebPort(cli)
		if cgiErr := setTimeConfigCGI(ctx, formatHTTPHostPort(bareHost, webPort), user, pass, cfg); cgiErr == nil {
			return nil
		} else {
			return fmt.Errorf("dahua: setTimeConfig %s: dvrip: %v; cgi(port %d): %w", bareHost, dvripErr, webPort, cgiErr)
		}
	}
	return setTimeConfigCGI(ctx, host, user, pass, cfg)
}
