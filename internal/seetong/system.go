package seetong

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// VersionInfo represents CTRL 1012 device firmware and hardware metadata.
type VersionInfo struct {
	KernelVersion      string `json:"kernelVersion"`
	FileSystemVersion  string `json:"fileSystemVersion"`
	DeviceIdentify     string `json:"deviceIdentify"`
	FileSystemIdentify string `json:"fileSystemIdentify"`
	HardVersion        string `json:"hardVersion"`
}

// DeviceCapabilities aggregates CTRL 1020 (SystemConfigString flags),
// CTRL 1030 (IPC_Type/DevType), and CTRL 1031 (MediaCapability).
type DeviceCapabilities struct {
	SystemConfigString string           `json:"systemConfigString"`
	Flags              map[string]bool  `json:"flags"`
	NoLocalStorage     bool             `json:"noLocalStorage"`
	NoPictureCapture   bool             `json:"noPictureCapture"`
	IPCType            int              `json:"ipcType"`
	DevType            int              `json:"devType"`
	Media              *MediaCapability `json:"media,omitempty"`
}

// HasFlag checks whether name appears in SystemConfigString (case-insensitive).
func (dc *DeviceCapabilities) HasFlag(name string) bool {
	if dc == nil || dc.Flags == nil {
		return false
	}
	return dc.Flags[strings.ToLower(strings.TrimSpace(name))]
}

// UptimeTemp represents GET 207 device uptime and SoC thermal sensor telemetry.
type UptimeTemp struct {
	UptimeSeconds  int64         `json:"uptimeSeconds"`
	Uptime         time.Duration `json:"uptime"`
	TemperatureC   float64       `json:"temperatureC"`
	HasTemperature bool          `json:"hasTemperature"`
}

// TimeConfig represents GET 202 (<TimeConfig>) enriched by CTRL 1048 live clock.
type TimeConfig struct {
	TimeMode           string `json:"timeMode"`      // "MANUAL" or "NTP"
	TimeZone           int    `json:"timeZone"`      // 720 + offsetMin (UTC+7 = 1140)
	OffsetMinutes      int    `json:"offsetMinutes"` // signed UTC offset minutes (+420)
	Time               string `json:"time"`          // device wall-clock timestamp
	NTPServer          string `json:"ntpServer"`
	NTPPort            int    `json:"ntpPort"`
	NTPRefreshInterval int    `json:"ntpRefreshInterval"`
	DSTEnable          bool   `json:"dstEnable"`
	DSTStartTime       string `json:"dstStartTime,omitempty"`
	DSTEndTime         string `json:"dstEndTime,omitempty"`
	DSTDelta           int    `json:"dstDelta"`
}

// TimeUpdate carries partial time/NTP/DST/timezone updates for SET 222 & CTRL 1005.
type TimeUpdate struct {
	TimeMode           *string `json:"timeMode,omitempty"`      // "MANUAL" or "NTP"
	OffsetMinutes      *int    `json:"offsetMinutes,omitempty"` // preferred: converted via 720+offsetMin
	TimeZone           *int    `json:"timeZone,omitempty"`      // raw Seetong timezone if OffsetMinutes nil
	Time               *string `json:"time,omitempty"`          // "YYYY-MM-DD HH:MM:SS"
	NTPServer          *string `json:"ntpServer,omitempty"`
	NTPPort            *int    `json:"ntpPort,omitempty"`
	NTPRefreshInterval *int    `json:"ntpRefreshInterval,omitempty"`
	DSTEnable          *bool   `json:"dstEnable,omitempty"`
	DSTStartTime       *string `json:"dstStartTime,omitempty"`
	DSTEndTime         *string `json:"dstEndTime,omitempty"`
	DSTDelta           *int    `json:"dstDelta,omitempty"`
}

// MaintainConfig represents GET 206 / SET 228 (<MaintainConfig>) auto-reboot schedule.
type MaintainConfig struct {
	Enable bool   `json:"enable"`
	Day    int    `json:"day"`  // 0..6 weekday, 7 = daily
	Time   string `json:"time"` // e.g. "03:00:00" or "03:00"
}

// UserAccount represents one <Account> from GET 203 with credentials redacted.
type UserAccount struct {
	Username    string `json:"username"`
	Group       string `json:"group"`
	Status      string `json:"status"`
	HasPassword bool   `json:"hasPassword"`
}

// StorageInfo represents one local storage device from CTRL 1014.
type StorageInfo struct {
	DevName string `json:"devName"`
	Mounted bool   `json:"mounted"`
	Total   int64  `json:"total"`
	Used    int64  `json:"used"`
	Free    int64  `json:"free"`
	Percent int    `json:"percent"`
}

// GetVersionInfo queries CTRL 1012 for kernel, filesystem, model, and hardware IDs.
func (c *Client) GetVersionInfo(ctx context.Context) (*VersionInfo, error) {
	env, err := c.doOK(ctx, MsgTypeControl, CodeCtrlVersionInfo, 0, `<REQUEST_PARAM ChannelId=""/>`)
	if err != nil {
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	info := &VersionInfo{
		KernelVersion:      findFieldValue(nodes, "KernelVersion"),
		FileSystemVersion:  findFieldValue(nodes, "FileSystemVersion"),
		DeviceIdentify:     findFieldValue(nodes, "DeviceIdentify"),
		FileSystemIdentify: findFieldValue(nodes, "FileSystemIdentify"),
		HardVersion:        findFieldValue(nodes, "HardVersion"),
	}
	return info, nil
}

// GetSerialNumber queries CTRL 1019 for the native 16-hex hardware serial number.
func (c *Client) GetSerialNumber(ctx context.Context) (string, error) {
	env, err := c.doOK(ctx, MsgTypeControl, CodeCtrlSerialNumber, 0, `<REQUEST_PARAM ChannelId=""/>`)
	if err != nil {
		return "", err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return "", err
	}
	sn := strings.TrimSpace(findFieldValue(nodes, "SerialNumber", "SerialNo", "SN"))
	if sn == "" {
		return "", fmt.Errorf("seetong: CTRL 1019 response missing SerialNumber")
	}
	return sn, nil
}

// GetCapabilities aggregates CTRL 1020 (SystemConfigString flags), CTRL 1030
// (IPC_Type/DevType), and CTRL 1031 (MediaCapability).
func (c *Client) GetCapabilities(ctx context.Context) (*DeviceCapabilities, error) {
	env, err := c.doOK(ctx, MsgTypeControl, CodeCtrlCapabilities, 0, `<REQUEST_PARAM ChannelId=""/>`)
	if err != nil {
		return nil, err
	}
	sysStr := extractSystemConfigString(env.Body.InnerXML)
	flags := parseSystemConfigFlags(sysStr)

	caps := &DeviceCapabilities{
		SystemConfigString: sysStr,
		Flags:              flags,
		NoLocalStorage:     flags["no_local_stoarge"] || flags["no_local_storage"] || flags["no_record"],
		NoPictureCapture:   flags["no_picture_capture"],
	}

	// Best-effort CTRL 1030 (IPC_Type, DevType).
	if env30, err30 := c.RoundTrip(ctx, MsgTypeControl, CodeCtrlDeviceType, `<REQUEST_PARAM ChannelId=""/>`); err30 == nil && env30.FlagInt() >= 0 {
		if nodes, perr := parseXMLFragment(env30.Body.InnerXML); perr == nil {
			if v, verr := strconv.Atoi(strings.TrimSpace(findFieldValue(nodes, "IPC_Type", "IPCType"))); verr == nil {
				caps.IPCType = v
			}
			if v, verr := strconv.Atoi(strings.TrimSpace(findFieldValue(nodes, "DevType"))); verr == nil {
				caps.DevType = v
			}
		}
	}

	// Best-effort CTRL 1031 (VideoCap / AudioCap / VideoBestParameter).
	if mc, merr := c.GetMediaCapability(ctx); merr == nil {
		caps.Media = mc
	}

	return caps, nil
}

func extractSystemConfigString(body []byte) string {
	nodes, err := parseXMLFragment(body)
	if err != nil {
		return strings.TrimSpace(string(sanitizeXMLBytes(body)))
	}
	if v := findFieldValue(nodes, "SystemConfigString", "ConfigString", "SystemConfig"); v != "" {
		return v
	}
	for _, n := range nodes {
		if n.Text != "" {
			return n.Text
		}
	}
	return ""
}

func parseSystemConfigFlags(sysStr string) map[string]bool {
	flags := make(map[string]bool)
	tokens := strings.FieldsFunc(sysStr, func(r rune) bool {
		return r == ',' || r == ';' || r == '|' || r == '+' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		// Handle optional key=val pairs like "no_record=1" or bare flags "NO_LOCAL_STOARGE".
		if eq := strings.IndexByte(tok, '='); eq > 0 {
			k := strings.ToLower(strings.TrimSpace(tok[:eq]))
			v := strings.TrimSpace(tok[eq+1:])
			if v != "0" && !strings.EqualFold(v, "false") {
				flags[k] = true
			}
			continue
		}
		flags[strings.ToLower(tok)] = true
	}
	return flags
}

// GetUptimeTemp queries GET 207 for MAX_UPTIME and TSENSOR SoC temperature.
func (c *Client) GetUptimeTemp(ctx context.Context) (*UptimeTemp, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetUptimeTemp, 0, "")
	if err != nil {
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	res := &UptimeTemp{}
	if rawUp := strings.TrimSpace(findFieldValue(nodes, "MAX_UPTIME", "Uptime", "UpTime")); rawUp != "" {
		if secs, serr := strconv.ParseInt(rawUp, 10, 64); serr == nil && secs >= 0 {
			res.UptimeSeconds = secs
			res.Uptime = time.Duration(secs) * time.Second
		}
	}
	if rawTemp := strings.TrimSpace(findFieldValue(nodes, "TSENSOR", "Temperature", "Temp")); rawTemp != "" {
		cleaned := strings.TrimRight(rawTemp, "°CcFf ")
		if f, ferr := strconv.ParseFloat(cleaned, 64); ferr == nil {
			res.TemperatureC = f
			res.HasTemperature = true
		}
	}
	return res, nil
}

// GetTimeConfig queries GET 202 (<TimeConfig>) and enriches the live device
// timestamp via CTRL 1048 when available.
func (c *Client) GetTimeConfig(ctx context.Context) (*TimeConfig, error) {
	timeEl, err := c.getTimeElem(ctx)
	if err != nil {
		return nil, err
	}
	cfg := parseTimeElem(timeEl)

	// Best-effort live clock read via CTRL 1048.
	if env, cerr := c.RoundTrip(ctx, MsgTypeControl, CodeCtrlGetTime, `<REQUEST_PARAM ChannelId=""/>`); cerr == nil && env.FlagInt() >= 0 {
		if nodes, perr := parseXMLFragment(env.Body.InnerXML); perr == nil {
			if liveTime := strings.TrimSpace(findFieldValue(nodes, "Time", "DateTime", "CurrentTime")); liveTime != "" {
				cfg.Time = liveTime
			} else if splitTime := parseSplitDateTime(nodes); splitTime != "" {
				cfg.Time = splitTime
			}
			if tzStr := strings.TrimSpace(findFieldValue(nodes, "TimeZone")); tzStr != "" {
				if tz, zerr := strconv.Atoi(tzStr); zerr == nil {
					cfg.TimeZone = tz
					cfg.OffsetMinutes = SeetongTZToOffsetMinutes(tz)
				}
			}
		}
	}

	return cfg, nil
}

// parseSplitDateTime formats split Year/Month/Day/Hour/Minute/Second attributes
// emitted by live Seetong CTRL 1048 responses into "YYYY-MM-DD HH:MM:SS".
func parseSplitDateTime(nodes []*xmlElem) string {
	yearStr := strings.TrimSpace(findFieldValue(nodes, "Year"))
	if yearStr == "" {
		return ""
	}
	year, errY := strconv.Atoi(yearStr)
	month, errMo := strconv.Atoi(strings.TrimSpace(findFieldValue(nodes, "Month")))
	day, errD := strconv.Atoi(strings.TrimSpace(findFieldValue(nodes, "Day")))
	if errY != nil || errMo != nil || errD != nil || year <= 0 || month < 1 || month > 12 || day < 1 || day > 31 {
		return ""
	}
	hour, _ := strconv.Atoi(strings.TrimSpace(findFieldValue(nodes, "Hour")))
	minute, _ := strconv.Atoi(strings.TrimSpace(findFieldValue(nodes, "Minute")))
	second, _ := strconv.Atoi(strings.TrimSpace(findFieldValue(nodes, "Second")))
	if hour < 0 || hour > 23 {
		hour = 0
	}
	if minute < 0 || minute > 59 {
		minute = 0
	}
	if second < 0 || second > 59 {
		second = 0
	}
	return fmt.Sprintf("%04d-%02d-%02d %02d:%02d:%02d", year, month, day, hour, minute, second)
}

func (c *Client) getTimeElem(ctx context.Context) (*xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetTime, 0, "")
	if err != nil {
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	timeEl := findElem(nodes, "TimeConfig")
	if timeEl == nil {
		return nil, fmt.Errorf("seetong: GET 202 response missing <TimeConfig>")
	}
	return timeEl, nil
}

func parseTimeElem(timeEl *xmlElem) *TimeConfig {
	tz := timeEl.AttrInt("TimeZone", TimeZoneEpochOffset)
	cfg := &TimeConfig{
		TimeMode:      strings.ToUpper(strings.TrimSpace(timeEl.AttrOr("TimeMode", "MANUAL"))),
		TimeZone:      tz,
		OffsetMinutes: SeetongTZToOffsetMinutes(tz),
		Time:          strings.TrimSpace(timeEl.AttrOr("Time", "")),
	}
	if ntpEl := timeEl.Child("NTPConfig"); ntpEl != nil {
		cfg.NTPServer = strings.TrimSpace(ntpEl.AttrOr("ServerIP", ""))
		cfg.NTPPort = ntpEl.AttrInt("ServerPort", 123)
		cfg.NTPRefreshInterval = ntpEl.AttrInt("RefreshInterval", 0)
	}
	if dstEl := timeEl.Child("DST"); dstEl != nil {
		cfg.DSTEnable = dstEl.AttrBool("Enable")
		cfg.DSTStartTime = strings.TrimSpace(dstEl.AttrOr("StartTime", ""))
		cfg.DSTEndTime = strings.TrimSpace(dstEl.AttrOr("EndTime", ""))
		cfg.DSTDelta = dstEl.AttrInt("Delta", 0)
	}
	return cfg
}

// SetTimeConfig performs a lossless read-modify-write via SET 222 and applies
// Time/TimeZone via CTRL 1005 (using TimeZone = 720 + offsetMin, e.g. UTC+7 = 1140).
func (c *Client) SetTimeConfig(ctx context.Context, update TimeUpdate) (*TimeConfig, error) {
	if update.TimeMode != nil {
		m := strings.ToUpper(strings.TrimSpace(*update.TimeMode))
		if m != "MANUAL" && m != "NTP" {
			return nil, fmt.Errorf("%w: timeMode must be MANUAL or NTP, got %q", ErrInvalidParam, *update.TimeMode)
		}
	}
	if update.OffsetMinutes != nil && (*update.OffsetMinutes < -720 || *update.OffsetMinutes > 840) {
		return nil, fmt.Errorf("%w: offsetMinutes out of range [-720,840]: %d", ErrInvalidParam, *update.OffsetMinutes)
	}
	if update.NTPPort != nil && (*update.NTPPort < 1 || *update.NTPPort > 65535) {
		return nil, fmt.Errorf("%w: ntpPort must be in 1..65535, got %d", ErrInvalidParam, *update.NTPPort)
	}

	timeEl, err := c.getTimeElem(ctx)
	if err != nil {
		return nil, err
	}

	if update.TimeMode != nil {
		timeEl.SetAttr("TimeMode", strings.ToUpper(strings.TrimSpace(*update.TimeMode)))
	}
	if update.OffsetMinutes != nil {
		timeEl.SetAttrInt("TimeZone", OffsetMinutesToSeetongTZ(*update.OffsetMinutes))
	} else if update.TimeZone != nil {
		timeEl.SetAttrInt("TimeZone", *update.TimeZone)
	}
	if update.Time != nil {
		timeEl.SetAttr("Time", strings.TrimSpace(*update.Time))
	}

	if update.NTPServer != nil || update.NTPPort != nil || update.NTPRefreshInterval != nil {
		ntpEl := timeEl.EnsureChild("NTPConfig")
		if update.NTPServer != nil {
			ntpEl.SetAttr("ServerIP", strings.TrimSpace(*update.NTPServer))
		}
		if update.NTPPort != nil {
			ntpEl.SetAttrInt("ServerPort", *update.NTPPort)
		}
		if update.NTPRefreshInterval != nil {
			ntpEl.SetAttrInt("RefreshInterval", *update.NTPRefreshInterval)
		}
	}

	if update.DSTEnable != nil || update.DSTStartTime != nil || update.DSTEndTime != nil || update.DSTDelta != nil {
		dstEl := timeEl.EnsureChild("DST")
		if update.DSTEnable != nil {
			dstEl.SetAttrBool("Enable", *update.DSTEnable)
		}
		if update.DSTStartTime != nil {
			dstEl.SetAttr("StartTime", strings.TrimSpace(*update.DSTStartTime))
		}
		if update.DSTEndTime != nil {
			dstEl.SetAttr("EndTime", strings.TrimSpace(*update.DSTEndTime))
		}
		if update.DSTDelta != nil {
			dstEl.SetAttrInt("Delta", *update.DSTDelta)
		}
	}

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetTime, 0, timeEl.Serialize()); err != nil {
		return nil, err
	}

	// Apply live wall-clock / timezone immediately via CTRL 1005 when either changed.
	if update.Time != nil || update.OffsetMinutes != nil || update.TimeZone != nil {
		ctrlEl := &xmlElem{Name: "TimeConfig"}
		if t := strings.TrimSpace(timeEl.AttrOr("Time", "")); t != "" {
			ctrlEl.SetAttr("Time", t)
		}
		ctrlEl.SetAttrInt("TimeZone", timeEl.AttrInt("TimeZone", TimeZoneEpochOffset))
		if _, err := c.doOK(ctx, MsgTypeControl, CodeCtrlSetTime, 0, ctrlEl.Serialize()); err != nil {
			return nil, err
		}
	}

	return parseTimeElem(timeEl), nil
}

// GetMaintain reads GET 206 (<MaintainConfig>) auto-reboot schedule.
func (c *Client) GetMaintain(ctx context.Context) (*MaintainConfig, error) {
	el, err := c.getMaintainElem(ctx)
	if err != nil {
		return nil, err
	}
	return parseMaintainElem(el), nil
}

func (c *Client) getMaintainElem(ctx context.Context) (*xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetMaintain, 0, "")
	if err != nil {
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	el := findElem(nodes, "MaintainConfig")
	if el == nil {
		return nil, fmt.Errorf("seetong: GET 206 response missing <MaintainConfig>")
	}
	return el, nil
}

func parseMaintainElem(el *xmlElem) *MaintainConfig {
	return &MaintainConfig{
		Enable: el.AttrBool("Enable"),
		Day:    el.AttrInt("Day", 7),
		Time:   normalizeMaintainTime(el.AttrOr("Time", "")),
	}
}

// normalizeMaintainTime cleans space-padded Seetong firmware timestamps such as
// " 0: 0: 0" or " 3: 5: 0" into canonical zero-padded "HH:MM:SS" (or "HH:MM").
func normalizeMaintainTime(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, raw)
	if cleaned == "" {
		return ""
	}
	parts := strings.Split(cleaned, ":")
	switch len(parts) {
	case 3:
		h, errH := strconv.Atoi(parts[0])
		m, errM := strconv.Atoi(parts[1])
		s, errS := strconv.Atoi(parts[2])
		if errH == nil && errM == nil && errS == nil &&
			h >= 0 && h <= 23 && m >= 0 && m <= 59 && s >= 0 && s <= 59 {
			return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
		}
	case 2:
		h, errH := strconv.Atoi(parts[0])
		m, errM := strconv.Atoi(parts[1])
		if errH == nil && errM == nil && h >= 0 && h <= 23 && m >= 0 && m <= 59 {
			return fmt.Sprintf("%02d:%02d", h, m)
		}
	}
	return cleaned
}

// SetMaintain updates the scheduled auto-reboot configuration via lossless RMW
// (GET 206 -> SET 228). Day is 0..6 (weekday) or 7 (daily).
func (c *Client) SetMaintain(ctx context.Context, cfg MaintainConfig) (*MaintainConfig, error) {
	if cfg.Day < 0 || cfg.Day > 7 {
		return nil, fmt.Errorf("%w: maintain day must be in 0..7, got %d", ErrInvalidParam, cfg.Day)
	}
	normTime := normalizeMaintainTime(cfg.Time)
	if cfg.Enable && normTime == "" {
		return nil, fmt.Errorf("%w: maintain time is required when enabled", ErrInvalidParam)
	}

	el, err := c.getMaintainElem(ctx)
	if err != nil {
		return nil, err
	}
	el.SetAttrBool("Enable", cfg.Enable)
	el.SetAttrInt("Day", cfg.Day)
	if normTime != "" {
		el.SetAttr("Time", normTime)
	}

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetMaintain, 0, el.Serialize()); err != nil {
		return nil, err
	}
	return parseMaintainElem(el), nil
}

// GetUsers queries GET 203 (<UserConfig>) and returns accounts with passwords
// strictly redacted (only HasPassword bool is exposed).
func (c *Client) GetUsers(ctx context.Context) ([]UserAccount, error) {
	ucEl, err := c.getUserConfigElem(ctx)
	if err != nil {
		return nil, err
	}
	accounts := ucEl.ChildrenNamed("Account")
	out := make([]UserAccount, 0, len(accounts))
	for _, acc := range accounts {
		rawPass := acc.AttrOr("Password", "")
		out = append(out, UserAccount{
			Username:    strings.TrimSpace(acc.AttrOr("Username", "")),
			Group:       strings.TrimSpace(acc.AttrOr("Group", "")),
			Status:      strings.TrimSpace(acc.AttrOr("Status", "")),
			HasPassword: rawPass != "",
		})
	}
	return out, nil
}

func (c *Client) getUserConfigElem(ctx context.Context) (*xmlElem, error) {
	env, err := c.doOK(ctx, MsgTypeConfigGet, CodeGetUsers, 0, "")
	if err != nil {
		return nil, err
	}
	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return nil, err
	}
	ucEl := findElem(nodes, "UserConfig")
	if ucEl == nil {
		return nil, fmt.Errorf("seetong: GET 203 response missing <UserConfig>")
	}
	return ucEl, nil
}

// ChangePassword updates the password of username via lossless read-modify-write
// (GET 203 -> SET 223), preserving all other <Account> entries and attributes.
// Never logs or includes the credential in errors.
func (c *Client) ChangePassword(ctx context.Context, username, newPass string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return fmt.Errorf("%w: username must not be empty", ErrInvalidParam)
	}
	if newPass == "" {
		return fmt.Errorf("%w: new credential must not be empty", ErrInvalidParam)
	}

	ucEl, err := c.getUserConfigElem(ctx)
	if err != nil {
		return err
	}

	var target *xmlElem
	for _, acc := range ucEl.ChildrenNamed("Account") {
		if strings.TrimSpace(acc.AttrOr("Username", "")) == username {
			target = acc
			break
		}
	}
	if target == nil {
		return fmt.Errorf("%w: user account %q not found on device", ErrInvalidParam, username)
	}

	target.SetAttr("Password", newPass)

	if _, err := c.doOK(ctx, MsgTypeConfigSet, CodeSetUsers, 0, ucEl.Serialize()); err != nil {
		// Sanitize error so the updated credential can never echo back in any detail string.
		if pe, ok := err.(*ProtocolError); ok {
			return &ProtocolError{
				MsgType: pe.MsgType,
				MsgCode: pe.MsgCode,
				MsgFlag: pe.MsgFlag,
			}
		}
		return fmt.Errorf("seetong: change password for %q failed", username)
	}

	// Keep the client's stored credential in sync for subsequent auto-reconnects.
	c.mu.Lock()
	if c.username == username {
		c.password = newPass
	}
	c.mu.Unlock()
	return nil
}

// Reboot triggers a controlled device reboot via CTRL 1007 and resets the local
// TCP session cleanly.
func (c *Client) Reboot(ctx context.Context) error {
	_, err := c.doOK(ctx, MsgTypeControl, CodeCtrlReboot, 0, `<REQUEST_PARAM ChannelId=""/>`)
	if err != nil {
		return err
	}
	_ = c.Close()
	return nil
}

// GetStorageInfo queries CTRL 1014 for local SD/HDD storage status.
// Returns a clean empty slice ([]StorageInfo{}, nil) on hardware without local
// storage (NO_LOCAL_STOARGE / Msg_flag="-1", e.g. TR38Y22 & TR38Y51), and parses
// <DeviceInfo DevName Mounted Total Used Free Percent/> on SD-equipped models.
func (c *Client) GetStorageInfo(ctx context.Context) ([]StorageInfo, error) {
	env, err := c.RoundTrip(ctx, MsgTypeControl, CodeCtrlStorageInfo, `<REQUEST_PARAM ChannelId=""/>`)
	if err != nil {
		return nil, err
	}
	rawBody := string(sanitizeXMLBytes(env.Body.InnerXML))
	if env.FlagInt() < 0 ||
		strings.Contains(strings.ToUpper(rawBody), "NO_LOCAL_STOARGE") ||
		strings.Contains(strings.ToUpper(rawBody), "NO_LOCAL_STORAGE") {
		return []StorageInfo{}, nil
	}

	nodes, err := parseXMLFragment(env.Body.InnerXML)
	if err != nil {
		return []StorageInfo{}, nil
	}
	devs := findAllElems(nodes, "DeviceInfo")
	if len(devs) == 0 {
		return []StorageInfo{}, nil
	}
	out := make([]StorageInfo, 0, len(devs))
	for _, d := range devs {
		total, _ := strconv.ParseInt(strings.TrimSpace(d.AttrOr("Total", "0")), 10, 64)
		used, _ := strconv.ParseInt(strings.TrimSpace(d.AttrOr("Used", "0")), 10, 64)
		free, _ := strconv.ParseInt(strings.TrimSpace(d.AttrOr("Free", "0")), 10, 64)
		pctStr := strings.TrimRight(strings.TrimSpace(d.AttrOr("Percent", "0")), "% ")
		pct, _ := strconv.Atoi(pctStr)
		out = append(out, StorageInfo{
			DevName: strings.TrimSpace(d.AttrOr("DevName", "")),
			Mounted: d.AttrBool("Mounted"),
			Total:   total,
			Used:    used,
			Free:    free,
			Percent: pct,
		})
	}
	return out, nil
}

// findFieldValue searches an XML element tree for the first matching attribute
// or child element text matching any of names (case-insensitive).
func findFieldValue(nodes []*xmlElem, names ...string) string {
	for _, n := range nodes {
		for _, want := range names {
			if v, ok := n.Attr(want); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
			if strings.EqualFold(n.Name, want) && strings.TrimSpace(n.Text) != "" {
				return strings.TrimSpace(n.Text)
			}
		}
		if v := findFieldValue(n.Children, names...); v != "" {
			return v
		}
	}
	return ""
}
