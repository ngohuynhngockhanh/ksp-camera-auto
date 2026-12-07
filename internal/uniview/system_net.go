package uniview

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. Device Identity, Capabilities & Diagnostics
// ============================================================================

// DeviceBasicInfo holds identity metadata from GET /LAPI/V1.0/System/DeviceBasicInfo.
type DeviceBasicInfo struct {
	Manufacturer    string `json:"Manufacturer"`
	DeviceModel     string `json:"DeviceModel"`
	DeviceName      string `json:"DeviceName"`
	DeviceType      string `json:"DeviceType,omitempty"`
	SerialNumber    string `json:"SerialNumber"`
	FirmwareVersion string `json:"FirmwareVersion"`
	HardwareVersion string `json:"HardwareVersion"`
	MAC             string `json:"MAC"`
	DeviceCode      string `json:"DeviceCode,omitempty"`
}

// GetDeviceBasicInfo fetches /LAPI/V1.0/System/DeviceBasicInfo and caches it.
func (c *Client) GetDeviceBasicInfo(ctx context.Context) (DeviceBasicInfo, error) {
	var raw struct {
		Manufacturer    string `json:"Manufacturer"`
		DeviceModel     string `json:"DeviceModel"`
		Model           string `json:"Model"`
		DeviceName      string `json:"DeviceName"`
		DeviceType      string `json:"DeviceType"`
		SerialNumber    string `json:"SerialNumber"`
		SerialNo        string `json:"SerialNo"`
		FirmwareVersion string `json:"FirmwareVersion"`
		SoftwareVersion string `json:"SoftwareVersion"`
		HardwareVersion string `json:"HardwareVersion"`
		MAC             string `json:"MAC"`
		MACAddress      string `json:"MACAddress"`
		DeviceCode      string `json:"DeviceCode"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/DeviceBasicInfo", nil, &raw); err != nil {
		return DeviceBasicInfo{}, err
	}
	info := DeviceBasicInfo{
		Manufacturer:    strings.TrimSpace(raw.Manufacturer),
		DeviceModel:     firstNonEmpty(raw.DeviceModel, raw.Model),
		DeviceName:      strings.TrimSpace(raw.DeviceName),
		DeviceType:      strings.TrimSpace(raw.DeviceType),
		SerialNumber:    firstNonEmpty(raw.SerialNumber, raw.SerialNo),
		FirmwareVersion: firstNonEmpty(raw.FirmwareVersion, raw.SoftwareVersion),
		HardwareVersion: strings.TrimSpace(raw.HardwareVersion),
		MAC:             firstNonEmpty(raw.MAC, raw.MACAddress),
		DeviceCode:      strings.TrimSpace(raw.DeviceCode),
	}
	if info.Manufacturer == "" {
		info.Manufacturer = "Uniview"
	}
	c.mu.Lock()
	cp := info
	c.basicInfo = &cp
	c.mu.Unlock()
	return info, nil
}

// GetSerialNumber returns the device's hardware serial number.
func (c *Client) GetSerialNumber(ctx context.Context) (string, error) {
	info, err := c.GetDeviceBasicInfo(ctx)
	if err != nil {
		return "", err
	}
	if info.SerialNumber != "" {
		return info.SerialNumber, nil
	}
	if info.DeviceCode != "" {
		return info.DeviceCode, nil
	}
	return info.MAC, nil
}

// SystemCapabilities summarizes GET /LAPI/V1.0/System/Capabilities.
type SystemCapabilities struct {
	MaxChannels      int            `json:"maxChannels"`
	HasPTZ           bool           `json:"hasPTZ"`
	MaxPresets       int            `json:"maxPresets"`
	HasWiFi          bool           `json:"hasWiFi"`
	HasAudio         bool           `json:"hasAudio"`
	HasTwoWayAudio   bool           `json:"hasTwoWayAudio"`
	HasWDR           bool           `json:"hasWDR"`
	HasHLC           bool           `json:"hasHLC"`
	HasSmartIR       bool           `json:"hasSmartIR"`
	HasPrivacyMask   bool           `json:"hasPrivacyMask"`
	HasMotion        bool           `json:"hasMotion"`
	HasUMD           bool           `json:"hasUMD"`
	HasSMART         bool           `json:"hasSMART"`
	HasDeterrence    bool           `json:"hasDeterrence"`
	HasWhiteLight    bool           `json:"hasWhiteLight"`
	HasSpeaker       bool           `json:"hasSpeaker"`
	HasAutoTracking  bool           `json:"hasAutoTracking"`
	HasEZCloud       bool           `json:"hasEZCloud"`
	HasRecordSched   bool           `json:"hasRecordSchedule"`
	MaxOSDFields     int            `json:"maxOSDFields"`
	Raw              map[string]any `json:"raw,omitempty"`
}

// GetCapabilities queries GET /LAPI/V1.0/System/Capabilities.
func (c *Client) GetCapabilities(ctx context.Context) (SystemCapabilities, error) {
	raw := make(map[string]any)
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/Capabilities", nil, &raw); err != nil {
		return SystemCapabilities{}, err
	}
	caps := SystemCapabilities{
		MaxPresets:     255,
		HasMotion:      true,
		HasPrivacyMask: true,
		HasWDR:         true,
		HasSmartIR:     true,
		HasRecordSched: true,
		HasEZCloud:     true,
		MaxOSDFields:   4,
		Raw:            raw,
	}
	if n, ok := mapInt(raw, "MaxChannels", "ChannelNum", "VideoChannelNum", "MaxChannelNum"); ok && n > 0 {
		caps.MaxChannels = n
	}
	if n, ok := mapInt(raw, "MaxPresets", "MaxPTZPresets", "PresetMaxNum"); ok && n > 0 {
		caps.MaxPresets = n
	}
	if n, ok := mapInt(raw, "MaxOSDFields", "MaxOSDCount", "OSDNum"); ok && n > 0 {
		caps.MaxOSDFields = n
	}
	if b, ok := mapBool(raw, "PTZ", "SupportPTZ", "PTZSupport", "HasPTZ"); ok {
		caps.HasPTZ = b
	}
	if b, ok := mapBool(raw, "WiFi", "SupportWiFi", "WLAN", "HasWiFi"); ok {
		caps.HasWiFi = b
	}
	if b, ok := mapBool(raw, "Audio", "SupportAudio", "AudioInput"); ok {
		caps.HasAudio = b
	}
	if b, ok := mapBool(raw, "TwoWayAudio", "AudioOutput", "SupportTalk"); ok {
		caps.HasTwoWayAudio = b
	}
	if b, ok := mapBool(raw, "WDR", "SupportWDR"); ok {
		caps.HasWDR = b
	}
	if b, ok := mapBool(raw, "HLC", "SupportHLC"); ok {
		caps.HasHLC = b
	}
	if b, ok := mapBool(raw, "SmartIR", "SupportSmartIR"); ok {
		caps.HasSmartIR = b
	}
	if b, ok := mapBool(raw, "PrivacyMask", "SupportPrivacyMask"); ok {
		caps.HasPrivacyMask = b
	}
	if b, ok := mapBool(raw, "MotionDetection", "SupportMotion"); ok {
		caps.HasMotion = b
	}
	if b, ok := mapBool(raw, "UMD", "UltraMotionDetection", "SMD", "SupportUMD", "SmartMotion"); ok {
		caps.HasUMD = b
	}
	if b, ok := mapBool(raw, "SMART", "HDDHealth", "SupportSMART"); ok {
		caps.HasSMART = b
	}
	if b, ok := mapBool(raw, "WhiteLight", "SupportWhiteLight", "LightAlarm"); ok {
		caps.HasWhiteLight = b
	}
	if b, ok := mapBool(raw, "SoundAlarm", "SoundLightAlarm", "SupportSpeaker", "AudioAlarm"); ok {
		caps.HasSpeaker = b
	}
	if b, ok := mapBool(raw, "Deterrence", "TriGuard", "ActiveDeterrence"); ok {
		caps.HasDeterrence = b
		if b {
			caps.HasWhiteLight = true
			caps.HasSpeaker = true
		}
	}
	if b, ok := mapBool(raw, "AutoTracking", "SupportAutoTracking", "SmartTrack"); ok {
		caps.HasAutoTracking = b
	}
	if b, ok := mapBool(raw, "EZCloud", "SupportEZCloud"); ok {
		caps.HasEZCloud = b
	}
	return caps, nil
}

// DiagnoseInfo holds live CPU/RAM/Uptime telemetry from GET /LAPI/V1.0/System/DiagnoseInfo
// (or /LAPI/V1.0/System/Status fallback).
type DiagnoseInfo struct {
	CPUUsagePercent   int
	MemoryTotalMB     int64
	MemoryFreeMB      int64
	MemoryUsedMB      int64
	MemoryUsedPercent float64
	UptimeSeconds     int64
}

// GetDiagnoseInfo reads CPU, memory, and uptime telemetry, automatically
// falling back from /System/DiagnoseInfo to /System/Status on ErrUnsupported.
func (c *Client) GetDiagnoseInfo(ctx context.Context) (DiagnoseInfo, error) {
	raw := make(map[string]any)
	_, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/DiagnoseInfo", nil, &raw)
	if err != nil && errors.Is(err, ErrUnsupported) {
		raw = make(map[string]any)
		_, err = c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/Status", nil, &raw)
	}
	if err != nil {
		return DiagnoseInfo{}, err
	}
	var out DiagnoseInfo
	if v, ok := mapFloat(raw, "CPUUsage", "CPUPercent", "CpuRate", "CPU"); ok {
		out.CPUUsagePercent = int(v + 0.5)
	}
	if v, ok := mapInt64(raw, "MemoryTotalMB", "MemTotalMB"); ok {
		out.MemoryTotalMB = v
	} else if v, ok := mapInt64(raw, "MemoryTotalKB", "MemTotalKB", "MemTotal", "MemoryTotal"); ok {
		if v > 65536 {
			out.MemoryTotalMB = v / 1024
		} else {
			out.MemoryTotalMB = v
		}
	}
	if v, ok := mapInt64(raw, "MemoryFreeMB", "MemFreeMB"); ok {
		out.MemoryFreeMB = v
	} else if v, ok := mapInt64(raw, "MemoryFreeKB", "MemFreeKB", "MemFree", "MemoryFree"); ok {
		if v > 65536 {
			out.MemoryFreeMB = v / 1024
		} else {
			out.MemoryFreeMB = v
		}
	}
	if v, ok := mapInt64(raw, "MemoryUsedMB", "MemUsedMB"); ok {
		out.MemoryUsedMB = v
	} else if out.MemoryTotalMB > 0 && out.MemoryFreeMB >= 0 && out.MemoryTotalMB >= out.MemoryFreeMB {
		out.MemoryUsedMB = out.MemoryTotalMB - out.MemoryFreeMB
	}
	if v, ok := mapFloat(raw, "MemoryUsage", "MemoryUsagePercent", "MemPercent", "MemRate"); ok {
		out.MemoryUsedPercent = v
	} else if out.MemoryTotalMB > 0 {
		out.MemoryUsedPercent = float64(out.MemoryUsedMB) * 100.0 / float64(out.MemoryTotalMB)
	}
	if v, ok := mapInt64(raw, "UptimeSeconds", "UptimeSec", "Uptime", "RunTime"); ok {
		out.UptimeSeconds = v
	}
	return out, nil
}

// ============================================================================
// 2. Time, NTP, DST, Reboot & AutoMaintain
// ============================================================================

// SystemTimeConfig maps GET/PUT /LAPI/V1.0/System/Time.
type SystemTimeConfig struct {
	TimeZone   string  `json:"TimeZone"`
	LocalTime  string  `json:"LocalTime"`
	UTCTime    int64   `json:"UTCTime,omitempty"`
	TimeMode   FlexInt `json:"TimeMode"` // 0=Manual, 1=NTP
	DateFormat string  `json:"DateFormat,omitempty"`
	TimeFormat string  `json:"TimeFormat,omitempty"`
}

func (c *Client) GetTime(ctx context.Context) (SystemTimeConfig, error) {
	var out SystemTimeConfig
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/Time", nil, &out); err != nil {
		return SystemTimeConfig{}, err
	}
	return out, nil
}

func (c *Client) SetTime(ctx context.Context, cfg SystemTimeConfig) error {
	payload := map[string]any{
		"TimeZone":  cfg.TimeZone,
		"LocalTime": cfg.LocalTime,
		"TimeMode":  int(cfg.TimeMode),
	}
	if cfg.UTCTime > 0 {
		payload["UTCTime"] = cfg.UTCTime
	}
	if cfg.DateFormat != "" {
		payload["DateFormat"] = cfg.DateFormat
	}
	if cfg.TimeFormat != "" {
		payload["TimeFormat"] = cfg.TimeFormat
	}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/System/Time", payload, nil)
	return err
}

// NTPConfig maps GET/PUT /LAPI/V1.0/System/Time/NTP.
type NTPConfig struct {
	Enabled  FlexBool `json:"Enabled"`
	Address  string   `json:"Address"`
	Port     FlexInt  `json:"Port"`
	Interval FlexInt  `json:"Interval"` // minutes
}

func (c *Client) GetNTP(ctx context.Context) (NTPConfig, error) {
	var raw struct {
		Enabled       FlexBool `json:"Enabled"`
		Address       string   `json:"Address"`
		ServerAddress string   `json:"ServerAddress"`
		Port          FlexInt  `json:"Port"`
		Interval      FlexInt  `json:"Interval"`
		SyncInterval  FlexInt  `json:"SyncInterval"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/Time/NTP", nil, &raw); err != nil {
		return NTPConfig{}, err
	}
	interval := raw.Interval
	if interval == 0 {
		interval = raw.SyncInterval
	}
	port := raw.Port
	if port == 0 {
		port = 123
	}
	return NTPConfig{
		Enabled:  raw.Enabled,
		Address:  firstNonEmpty(raw.Address, raw.ServerAddress),
		Port:     port,
		Interval: interval,
	}, nil
}

func (c *Client) SetNTP(ctx context.Context, cfg NTPConfig) error {
	port := int(cfg.Port)
	if port <= 0 {
		port = 123
	}
	interval := int(cfg.Interval)
	if interval <= 0 {
		interval = 60
	}
	payload := map[string]any{
		"Enabled":  bool(cfg.Enabled),
		"Address":  strings.TrimSpace(cfg.Address),
		"Port":     port,
		"Interval": interval,
	}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/System/Time/NTP", payload, nil)
	return err
}

// DSTTimePoint describes a Uniview DST transition rule.
type DSTTimePoint struct {
	Month     FlexInt `json:"Month"`     // 1..12
	Week      FlexInt `json:"Week"`      // 1..5 (5=last)
	DayOfWeek FlexInt `json:"DayOfWeek"` // 0=Sun..6=Sat
	Hour      FlexInt `json:"Hour"`      // 0..23
	Minute    FlexInt `json:"Minute"`    // 0..59
}

// DSTConfig maps GET/PUT /LAPI/V1.0/System/Time/DST.
type DSTConfig struct {
	Enabled   FlexBool      `json:"Enabled"`
	Offset    FlexInt       `json:"Offset"` // minutes (e.g. 60)
	StartTime *DSTTimePoint `json:"StartTime,omitempty"`
	EndTime   *DSTTimePoint `json:"EndTime,omitempty"`
}

func (c *Client) GetDST(ctx context.Context) (DSTConfig, error) {
	var out DSTConfig
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/Time/DST", nil, &out); err != nil {
		return DSTConfig{}, err
	}
	return out, nil
}

func (c *Client) SetDST(ctx context.Context, cfg DSTConfig) error {
	payload := map[string]any{
		"Enabled": bool(cfg.Enabled),
		"Offset":  int(cfg.Offset),
	}
	if cfg.StartTime != nil {
		payload["StartTime"] = map[string]any{
			"Month":     int(cfg.StartTime.Month),
			"Week":      int(cfg.StartTime.Week),
			"DayOfWeek": int(cfg.StartTime.DayOfWeek),
			"Hour":      int(cfg.StartTime.Hour),
			"Minute":    int(cfg.StartTime.Minute),
		}
	}
	if cfg.EndTime != nil {
		payload["EndTime"] = map[string]any{
			"Month":     int(cfg.EndTime.Month),
			"Week":      int(cfg.EndTime.Week),
			"DayOfWeek": int(cfg.EndTime.DayOfWeek),
			"Hour":      int(cfg.EndTime.Hour),
			"Minute":    int(cfg.EndTime.Minute),
		}
	}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/System/Time/DST", payload, nil)
	return err
}

// Reboot sends PUT /LAPI/V1.0/System/Reboot.
func (c *Client) Reboot(ctx context.Context) error {
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/System/Reboot", map[string]any{}, nil)
	return err
}

// AutoMaintainConfig maps GET/PUT /LAPI/V1.0/System/AutoMaintain.
type AutoMaintainConfig struct {
	Enabled   FlexBool `json:"Enabled"`
	Mode      FlexInt  `json:"Mode"`      // 0=Everyday, 1=Weekly (firmware dependent)
	DayOfWeek FlexInt  `json:"DayOfWeek"` // 0=Everyday/Sun..6=Sat
	Time      string   `json:"Time"`      // "HH:MM"
}

func (c *Client) GetAutoMaintain(ctx context.Context) (AutoMaintainConfig, error) {
	var out AutoMaintainConfig
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/AutoMaintain", nil, &out); err != nil {
		return AutoMaintainConfig{}, err
	}
	return out, nil
}

func (c *Client) SetAutoMaintain(ctx context.Context, cfg AutoMaintainConfig) error {
	payload := map[string]any{
		"Enabled":   bool(cfg.Enabled),
		"Mode":      int(cfg.Mode),
		"DayOfWeek": int(cfg.DayOfWeek),
		"Time":      strings.TrimSpace(cfg.Time),
	}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/System/AutoMaintain", payload, nil)
	return err
}

// ============================================================================
// 3. Users, Audit Logs, Backup & Safe Factory Reset
// ============================================================================

// UserInfo represents a sanitized LAPI user account (ZERO passwords or hashes).
type UserInfo struct {
	ID      int      `json:"ID"`
	Name    string   `json:"Name"`
	Level   int      `json:"Level"` // 0=Admin, 1=Operator, 2=User (or string mapped)
	Role    string   `json:"Role,omitempty"`
	Enabled bool     `json:"Enabled"`
	Memo    string   `json:"Memo,omitempty"`
}

// CreateUserReq carries write-only credentials for POST /LAPI/V1.0/System/Security/Users.
type CreateUserReq struct {
	Name    string
	Secret  string // write-only; never logged or returned on GET
	Level   int    // 0=Admin, 1=Operator, 2=User
	Enabled bool
	Memo    string
}

func (c *Client) GetUsers(ctx context.Context) ([]UserInfo, error) {
	var raw struct {
		Num      FlexInt `json:"Num"`
		UserList []struct {
			ID       FlexInt    `json:"ID"`
			Id       FlexInt    `json:"Id"`
			Name     string     `json:"Name"`
			UserName string     `json:"UserName"`
			Level    FlexString `json:"Level"`
			Role     string     `json:"Role"`
			Enabled  *FlexBool  `json:"Enabled"`
			Memo     string     `json:"Memo"`
		} `json:"UserList"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/Security/Users", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]UserInfo, 0, len(raw.UserList))
	for i, u := range raw.UserList {
		id := int(u.ID)
		if id == 0 {
			id = int(u.Id)
		}
		if id == 0 {
			id = i + 1
		}
		en := true
		if u.Enabled != nil {
			en = bool(*u.Enabled)
		}
		lvl, role := parseUserLevel(string(u.Level), u.Role)
		out = append(out, UserInfo{
			ID:      id,
			Name:    firstNonEmpty(u.Name, u.UserName),
			Level:   lvl,
			Role:    role,
			Enabled: en,
			Memo:    strings.TrimSpace(u.Memo),
		})
	}
	return out, nil
}

func parseUserLevel(rawLevel, rawRole string) (int, string) {
	s := strings.TrimSpace(rawLevel)
	if n, err := strconv.Atoi(s); err == nil {
		switch n {
		case 0:
			return 0, firstNonEmpty(rawRole, "Administrator")
		case 1:
			return 1, firstNonEmpty(rawRole, "Operator")
		default:
			return n, firstNonEmpty(rawRole, "User")
		}
	}
	low := strings.ToLower(firstNonEmpty(s, rawRole))
	switch {
	case strings.Contains(low, "admin"):
		return 0, "Administrator"
	case strings.Contains(low, "oper"):
		return 1, "Operator"
	default:
		return 2, firstNonEmpty(rawRole, "User")
	}
}

func (c *Client) CreateUser(ctx context.Context, req CreateUserReq) error {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return fmt.Errorf("uniview CreateUser: username is required: %w", ErrInvalidParam)
	}
	if req.Secret == "" {
		return fmt.Errorf("uniview CreateUser: credential is required: %w", ErrInvalidParam)
	}
	payload := map[string]any{
		"Name":     name,
		"Password": req.Secret,
		"Level":    req.Level,
		"Enabled":  req.Enabled,
	}
	if strings.TrimSpace(req.Memo) != "" {
		payload["Memo"] = strings.TrimSpace(req.Memo)
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/LAPI/V1.0/System/Security/Users", payload, nil)
	return err
}

// ChangePassword updates the password for targetUser (defaults to the active
// session username) via PUT /LAPI/V1.0/System/Security/Users/<id>.
func (c *Client) ChangePassword(ctx context.Context, targetUser, newSecret string) error {
	if newSecret == "" {
		return fmt.Errorf("uniview ChangePassword: new credential is required: %w", ErrInvalidParam)
	}
	curUser, _ := c.credentials()
	name := strings.TrimSpace(targetUser)
	if name == "" {
		name = curUser
	}
	if name == "" {
		name = "admin"
	}

	userID := 1
	level := 0
	if users, err := c.GetUsers(ctx); err == nil {
		for _, u := range users {
			if strings.EqualFold(u.Name, name) {
				userID = u.ID
				level = u.Level
				break
			}
		}
	}
	payload := map[string]any{
		"ID":       userID,
		"Name":     name,
		"Password": newSecret,
		"Level":    level,
		"Enabled":  true,
	}
	path := fmt.Sprintf("/LAPI/V1.0/System/Security/Users/%d", userID)
	if _, err := c.doJSON(ctx, http.MethodPut, path, payload, nil); err != nil {
		return err
	}
	if strings.EqualFold(name, curUser) {
		c.updateCredentials(name, newSecret)
	}
	return nil
}

func (c *Client) DeleteUser(ctx context.Context, userID int) error {
	if userID <= 0 {
		return fmt.Errorf("uniview DeleteUser: invalid user id %d: %w", userID, ErrInvalidParam)
	}
	path := fmt.Sprintf("/LAPI/V1.0/System/Security/Users/%d", userID)
	_, err := c.doJSON(ctx, http.MethodDelete, path, nil, nil)
	return err
}

// LogQueryReq describes parameters for POST /LAPI/V1.0/System/Log/Query.
type LogQueryReq struct {
	BeginTime int64
	EndTime   int64
	MainType  int
	SubType   int
	Offset    int
	Limit     int
}

// LogEntry holds one sanitized audit log record from LAPI.
type LogEntry struct {
	ID       int64
	Time     string
	MainType string
	SubType  string
	User     string
	RemoteIP string
	Detail   string
}

func (c *Client) QueryLogs(ctx context.Context, req LogQueryReq) ([]LogEntry, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	payload := map[string]any{
		"BeginTime": req.BeginTime,
		"EndTime":   req.EndTime,
		"MainType":  req.MainType,
		"SubType":   req.SubType,
		"Offset":    req.Offset,
		"Limit":     limit,
	}
	var raw struct {
		Total   FlexInt `json:"Total"`
		Num     FlexInt `json:"Num"`
		LogList []struct {
			ID       FlexInt64  `json:"ID"`
			Time     FlexString `json:"Time"`
			MainType FlexString `json:"MainType"`
			SubType  FlexString `json:"SubType"`
			User     string     `json:"User"`
			UserName string     `json:"UserName"`
			RemoteIP string     `json:"RemoteIP"`
			IP       string     `json:"IP"`
			Detail   string     `json:"Detail"`
			Content  string     `json:"Content"`
		} `json:"LogList"`
	}
	if _, err := c.doJSON(ctx, http.MethodPost, "/LAPI/V1.0/System/Log/Query", payload, &raw); err != nil {
		return nil, err
	}
	out := make([]LogEntry, 0, len(raw.LogList))
	for i, it := range raw.LogList {
		id := int64(it.ID)
		if id <= 0 {
			id = int64(req.Offset + i + 1)
		}
		out = append(out, LogEntry{
			ID:       id,
			Time:     formatLAPITimestamp(string(it.Time)),
			MainType: strings.TrimSpace(string(it.MainType)),
			SubType:  strings.TrimSpace(string(it.SubType)),
			User:     firstNonEmpty(it.User, it.UserName),
			RemoteIP: firstNonEmpty(it.RemoteIP, it.IP),
			Detail:   firstNonEmpty(it.Detail, it.Content),
		})
	}
	return out, nil
}

// ConfigBackupMeta holds sanitized export metadata — raw bytes are NEVER returned.
type ConfigBackupMeta struct {
	Format     string
	FileName   string
	SizeBytes  int
	SHA256     string
	Sections   []string
	ExportedAt time.Time
}

// ExportConfigBackup fetches GET /LAPI/V1.0/System/Config/Export, computes
// SHA-256 and section metadata, and discards raw bytes immediately.
func (c *Client) ExportConfigBackup(ctx context.Context) (ConfigBackupMeta, error) {
	status, hdr, data, err := c.doRaw(ctx, http.MethodGet, "/LAPI/V1.0/System/Config/Export", nil, "*/*")
	if err != nil {
		return ConfigBackupMeta{}, err
	}
	if status >= 400 {
		var env Envelope
		if len(data) > 0 && bytes.TrimSpace(data)[0] == '{' && json.Unmarshal(data, &env) == nil {
			return ConfigBackupMeta{}, mapLAPIError("GET /LAPI/V1.0/System/Config/Export", status, &env, string(data))
		}
		return ConfigBackupMeta{}, mapLAPIError("GET /LAPI/V1.0/System/Config/Export", status, nil, string(data))
	}
	if len(data) == 0 {
		return ConfigBackupMeta{}, fmt.Errorf("uniview ExportConfigBackup: empty config export")
	}

	// If device returned a LAPI error envelope with HTTP 200, honor it.
	trimmed := bytes.TrimSpace(data)
	format := "uniview-lapi-binary"
	sections := []string{"uniview-lapi-config"}
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var env Envelope
		if json.Unmarshal(trimmed, &env) == nil && bytes.Contains(trimmed, []byte(`"Response"`)) {
			if lerr := mapLAPIError("GET /LAPI/V1.0/System/Config/Export", status, &env, string(trimmed)); lerr != nil {
				return ConfigBackupMeta{}, lerr
			}
			format = "uniview-lapi-json"
			var obj map[string]any
			if len(env.Response.Data) > 0 && json.Unmarshal(env.Response.Data, &obj) == nil && len(obj) > 0 {
				sections = sortedMapKeys(obj)
			}
		} else {
			var obj map[string]any
			if json.Unmarshal(trimmed, &obj) == nil && len(obj) > 0 {
				format = "uniview-lapi-json"
				sections = sortedMapKeys(obj)
			}
		}
	}

	sum := sha256.Sum256(data)
	fileName := "uniview-config-backup.bin"
	if format == "uniview-lapi-json" {
		fileName = "uniview-config-backup.json"
	}
	if cd := hdr.Get("Content-Disposition"); cd != "" {
		if idx := strings.Index(strings.ToLower(cd), "filename="); idx >= 0 {
			fn := strings.Trim(strings.TrimSpace(cd[idx+len("filename="):]), `"; `)
			if fn != "" {
				fileName = fn
			}
		}
	}
	return ConfigBackupMeta{
		Format:     format,
		FileName:   fileName,
		SizeBytes:  len(data),
		SHA256:     hex.EncodeToString(sum[:]),
		Sections:   sections,
		ExportedAt: time.Now().UTC(),
	}, nil
}

// FactoryDefaultSafe performs a soft, network-preserving factory restore via
// PUT /LAPI/V1.0/System/FactoryDefault with hardcoded {"Mode": 1}.
// Safety invariant: Mode:0 (full wipe) is NEVER emitted.
func (c *Client) FactoryDefaultSafe(ctx context.Context) error {
	payload := struct {
		Mode int `json:"Mode"`
	}{Mode: 1}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/System/FactoryDefault", payload, nil)
	return err
}

// ============================================================================
// 4. Network Interfaces, Ports, UPnP, EZCloud, Security & Wi-Fi
// ============================================================================

// NetworkInterface describes one LAPI network interface entry.
type NetworkInterface struct {
	ID         string
	Name       string
	Enabled    bool
	DHCPEnable bool
	IPAddress  string
	SubnetMask string
	Gateway    string
	DNS1       string
	DNS2       string
	MTU        int
	MAC        string
}

// GetNetworkInterfaces reads GET /LAPI/V1.0/Network/Interfaces.
// Handles both single-object IPC responses and multi-NIC InterfaceList[] NVR responses.
func (c *Client) GetNetworkInterfaces(ctx context.Context) ([]NetworkInterface, error) {
	var raw json.RawMessage
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/Network/Interfaces", nil, &raw); err != nil {
		return nil, err
	}
	type rawIface struct {
		ID             FlexString `json:"ID"`
		Id             FlexString `json:"Id"`
		Name           string     `json:"Name"`
		InterfaceName  string     `json:"InterfaceName"`
		Enabled        *FlexBool  `json:"Enabled"`
		DHCPEnable     FlexBool   `json:"DHCPEnable"`
		DHCP           FlexBool   `json:"DHCP"`
		AddressType    FlexInt    `json:"AddressType"` // 0=Static, 1=DHCP on some FW
		IPAddress      string     `json:"IPAddress"`
		IPv4Address    string     `json:"IPv4Address"`
		SubnetMask     string     `json:"SubnetMask"`
		Netmask        string     `json:"Netmask"`
		Gateway        string     `json:"Gateway"`
		DefaultGateway string     `json:"DefaultGateway"`
		DNS1           string     `json:"DNS1"`
		DNS2           string     `json:"DNS2"`
		PrimaryDNS     string     `json:"PrimaryDNS"`
		SecondaryDNS   string     `json:"SecondaryDNS"`
		DNSServers     []string   `json:"DNSServers"`
		MTU            FlexInt    `json:"MTU"`
		MAC            string     `json:"MAC"`
		MACAddress     string     `json:"MACAddress"`
		IPv4           *struct {
			AddressType    FlexInt  `json:"AddressType"`
			DHCPEnable     FlexBool `json:"DHCPEnable"`
			IPAddress      string   `json:"IPAddress"`
			SubnetMask     string   `json:"SubnetMask"`
			DefaultGateway string   `json:"DefaultGateway"`
			Gateway        string   `json:"Gateway"`
			DNS1           string   `json:"DNS1"`
			DNS2           string   `json:"DNS2"`
		} `json:"IPv4"`
	}
	convert := func(idx int, r rawIface) NetworkInterface {
		id := firstNonEmpty(string(r.ID), string(r.Id), r.Name, r.InterfaceName)
		if id == "" {
			id = fmt.Sprintf("eth%d", idx)
		}
		name := firstNonEmpty(r.Name, r.InterfaceName, id)
		en := true
		if r.Enabled != nil {
			en = bool(*r.Enabled)
		}
		dhcp := bool(r.DHCPEnable) || bool(r.DHCP) || int(r.AddressType) == 1
		ip := firstNonEmpty(r.IPAddress, r.IPv4Address)
		mask := firstNonEmpty(r.SubnetMask, r.Netmask)
		gw := firstNonEmpty(r.Gateway, r.DefaultGateway)
		dns1 := firstNonEmpty(r.DNS1, r.PrimaryDNS)
		dns2 := firstNonEmpty(r.DNS2, r.SecondaryDNS)
		if len(r.DNSServers) >= 1 && dns1 == "" {
			dns1 = r.DNSServers[0]
		}
		if len(r.DNSServers) >= 2 && dns2 == "" {
			dns2 = r.DNSServers[1]
		}
		if r.IPv4 != nil {
			if bool(r.IPv4.DHCPEnable) || int(r.IPv4.AddressType) == 1 {
				dhcp = true
			}
			ip = firstNonEmpty(r.IPv4.IPAddress, ip)
			mask = firstNonEmpty(r.IPv4.SubnetMask, mask)
			gw = firstNonEmpty(r.IPv4.DefaultGateway, r.IPv4.Gateway, gw)
			dns1 = firstNonEmpty(r.IPv4.DNS1, dns1)
			dns2 = firstNonEmpty(r.IPv4.DNS2, dns2)
		}
		mtu := int(r.MTU)
		if mtu <= 0 {
			mtu = 1500
		}
		return NetworkInterface{
			ID:         id,
			Name:       name,
			Enabled:    en,
			DHCPEnable: dhcp,
			IPAddress:  strings.TrimSpace(ip),
			SubnetMask: strings.TrimSpace(mask),
			Gateway:    strings.TrimSpace(gw),
			DNS1:       strings.TrimSpace(dns1),
			DNS2:       strings.TrimSpace(dns2),
			MTU:        mtu,
			MAC:        firstNonEmpty(r.MAC, r.MACAddress),
		}
	}

	var listWrap struct {
		InterfaceList []rawIface `json:"InterfaceList"`
		Interfaces    []rawIface `json:"Interfaces"`
		NICList       []rawIface `json:"NICList"`
	}
	if err := json.Unmarshal(raw, &listWrap); err == nil {
		items := listWrap.InterfaceList
		if len(items) == 0 {
			items = listWrap.Interfaces
		}
		if len(items) == 0 {
			items = listWrap.NICList
		}
		if len(items) > 0 {
			out := make([]NetworkInterface, 0, len(items))
			for i, it := range items {
				out = append(out, convert(i, it))
			}
			return out, nil
		}
	}

	var single rawIface
	if err := json.Unmarshal(raw, &single); err != nil {
		return nil, fmt.Errorf("uniview GetNetworkInterfaces decode: %w", err)
	}
	return []NetworkInterface{convert(0, single)}, nil
}

// ValidIPv4 validates strict dotted-decimal IPv4 syntax.
func ValidIPv4(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() != nil
}

// SetNetworkInterface writes static IP / DHCP / MTU settings via PUT /LAPI/V1.0/Network/Interfaces.
func (c *Client) SetNetworkInterface(ctx context.Context, cfg NetworkInterface) error {
	if !cfg.DHCPEnable {
		if !ValidIPv4(cfg.IPAddress) {
			return fmt.Errorf("uniview SetNetworkInterface: invalid IPv4 %q: %w", cfg.IPAddress, ErrInvalidParam)
		}
		if !ValidIPv4(cfg.SubnetMask) {
			return fmt.Errorf("uniview SetNetworkInterface: invalid subnet mask %q: %w", cfg.SubnetMask, ErrInvalidParam)
		}
		if strings.TrimSpace(cfg.Gateway) != "" && !ValidIPv4(cfg.Gateway) {
			return fmt.Errorf("uniview SetNetworkInterface: invalid gateway %q: %w", cfg.Gateway, ErrInvalidParam)
		}
	}
	if strings.TrimSpace(cfg.DNS1) != "" && !ValidIPv4(cfg.DNS1) {
		return fmt.Errorf("uniview SetNetworkInterface: invalid DNS1 %q: %w", cfg.DNS1, ErrInvalidParam)
	}
	if strings.TrimSpace(cfg.DNS2) != "" && !ValidIPv4(cfg.DNS2) {
		return fmt.Errorf("uniview SetNetworkInterface: invalid DNS2 %q: %w", cfg.DNS2, ErrInvalidParam)
	}
	if cfg.MTU != 0 && (cfg.MTU < 576 || cfg.MTU > 9000) {
		return fmt.Errorf("uniview SetNetworkInterface: MTU %d out of range [576..9000]: %w", cfg.MTU, ErrInvalidParam)
	}

	addrType := 0
	if cfg.DHCPEnable {
		addrType = 1
	}
	ifaceID := strings.TrimSpace(cfg.ID)
	if ifaceID == "" {
		ifaceID = "eth0"
	}
	mtu := cfg.MTU
	if mtu <= 0 {
		mtu = 1500
	}
	payload := map[string]any{
		"ID":             ifaceID,
		"Name":           firstNonEmpty(cfg.Name, ifaceID),
		"Enabled":        true,
		"DHCPEnable":     cfg.DHCPEnable,
		"AddressType":    addrType,
		"IPAddress":      strings.TrimSpace(cfg.IPAddress),
		"SubnetMask":     strings.TrimSpace(cfg.SubnetMask),
		"Gateway":        strings.TrimSpace(cfg.Gateway),
		"DefaultGateway": strings.TrimSpace(cfg.Gateway),
		"DNS1":           strings.TrimSpace(cfg.DNS1),
		"DNS2":           strings.TrimSpace(cfg.DNS2),
		"MTU":            mtu,
	}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/Network/Interfaces", payload, nil)
	return err
}

// NetworkPorts maps GET/PUT /LAPI/V1.0/Network/Ports.
type NetworkPorts struct {
	HTTPPort     int
	HTTPSPort    int
	RTSPPort     int
	ServerPort   int
	WebEnabled   *bool
	HTTPSEnabled *bool
	RTSPEnabled  *bool
}

func (c *Client) GetPorts(ctx context.Context) (NetworkPorts, error) {
	var raw struct {
		HTTP         FlexInt   `json:"HTTP"`
		HTTPPort     FlexInt   `json:"HTTPPort"`
		HTTPS        FlexInt   `json:"HTTPS"`
		HTTPSPort    FlexInt   `json:"HTTPSPort"`
		RTSP         FlexInt   `json:"RTSP"`
		RTSPPort     FlexInt   `json:"RTSPPort"`
		Server       FlexInt   `json:"Server"`
		ServerPort   FlexInt   `json:"ServerPort"`
		WebEnabled   *FlexBool `json:"WebEnabled"`
		HTTPSEnabled *FlexBool `json:"HTTPSEnabled"`
		RTSPEnabled  *FlexBool `json:"RTSPEnabled"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/Network/Ports", nil, &raw); err != nil {
		return NetworkPorts{}, err
	}
	out := NetworkPorts{
		HTTPPort:   firstPositive(int(raw.HTTP), int(raw.HTTPPort), DefaultHTTPPort),
		HTTPSPort:  firstPositive(int(raw.HTTPS), int(raw.HTTPSPort), DefaultHTTPSPort),
		RTSPPort:   firstPositive(int(raw.RTSP), int(raw.RTSPPort), DefaultRTSPPort),
		ServerPort: firstPositive(int(raw.Server), int(raw.ServerPort), 0),
	}
	if raw.WebEnabled != nil {
		v := bool(*raw.WebEnabled)
		out.WebEnabled = &v
	}
	if raw.HTTPSEnabled != nil {
		v := bool(*raw.HTTPSEnabled)
		out.HTTPSEnabled = &v
	}
	if raw.RTSPEnabled != nil {
		v := bool(*raw.RTSPEnabled)
		out.RTSPEnabled = &v
	}
	return out, nil
}

func (c *Client) SetPorts(ctx context.Context, cfg NetworkPorts) error {
	payload := map[string]any{
		"HTTP":   cfg.HTTPPort,
		"HTTPS":  cfg.HTTPSPort,
		"RTSP":   cfg.RTSPPort,
		"Server": cfg.ServerPort,
	}
	if cfg.WebEnabled != nil {
		payload["WebEnabled"] = *cfg.WebEnabled
	}
	if cfg.HTTPSEnabled != nil {
		payload["HTTPSEnabled"] = *cfg.HTTPSEnabled
	}
	if cfg.RTSPEnabled != nil {
		payload["RTSPEnabled"] = *cfg.RTSPEnabled
	}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/Network/Ports", payload, nil)
	return err
}

// UPnPPortEntry represents one mapped UPnP port entry.
type UPnPPortEntry struct {
	ServiceName string
	Protocol    string
	InnerPort   int
	OuterPort   int
	Status      string
}

// UPnPConfig maps GET/PUT /LAPI/V1.0/Network/UPnP.
type UPnPConfig struct {
	Enabled bool
	Mode    int // 0=Auto, 1=Manual
	InnerIP string
	OuterIP string
	Ports   []UPnPPortEntry
}

func (c *Client) GetUPnP(ctx context.Context) (UPnPConfig, error) {
	var raw struct {
		Enabled  FlexBool `json:"Enabled"`
		Mode     FlexInt  `json:"Mode"`
		InnerIP  string   `json:"InnerIP"`
		OuterIP  string   `json:"OuterIP"`
		PortList []struct {
			ServiceName  string  `json:"ServiceName"`
			Type         string  `json:"Type"`
			Protocol     string  `json:"Protocol"`
			InnerPort    FlexInt `json:"InnerPort"`
			InternalPort FlexInt `json:"InternalPort"`
			OuterPort    FlexInt `json:"OuterPort"`
			ExternalPort FlexInt `json:"ExternalPort"`
			Status       string  `json:"Status"`
		} `json:"PortList"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/Network/UPnP", nil, &raw); err != nil {
		return UPnPConfig{}, err
	}
	ports := make([]UPnPPortEntry, 0, len(raw.PortList))
	for _, p := range raw.PortList {
		ports = append(ports, UPnPPortEntry{
			ServiceName: firstNonEmpty(p.ServiceName, p.Type),
			Protocol:    firstNonEmpty(p.Protocol, "TCP"),
			InnerPort:   firstPositive(int(p.InnerPort), int(p.InternalPort), 0),
			OuterPort:   firstPositive(int(p.OuterPort), int(p.ExternalPort), 0),
			Status:      strings.TrimSpace(p.Status),
		})
	}
	return UPnPConfig{
		Enabled: bool(raw.Enabled),
		Mode:    int(raw.Mode),
		InnerIP: strings.TrimSpace(raw.InnerIP),
		OuterIP: strings.TrimSpace(raw.OuterIP),
		Ports:   ports,
	}, nil
}

func (c *Client) SetUPnP(ctx context.Context, cfg UPnPConfig) error {
	payload := map[string]any{
		"Enabled": cfg.Enabled,
		"Mode":    cfg.Mode,
	}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/Network/UPnP", payload, nil)
	return err
}

// EZCloudConfig is the sanitized read view of GET /LAPI/V1.0/Network/EZCloud.
// Security invariant: raw bind/register codes are NEVER stored or exposed on GET.
type EZCloudConfig struct {
	Enabled         bool
	Online          bool
	Status          int
	ServerAddress   string
	Bound           bool
	HasRegisterCode bool
}

// EZCloudUpdate carries partial write fields for PUT /LAPI/V1.0/Network/EZCloud.
type EZCloudUpdate struct {
	Enabled       *bool
	ServerAddress *string
	RegisterCode  *string // write-only; never echoed on GET
}

func (c *Client) GetEZCloud(ctx context.Context) (EZCloudConfig, error) {
	var raw struct {
		Enabled       FlexBool   `json:"Enabled"`
		Online        *FlexBool  `json:"Online"`
		Status        FlexInt    `json:"Status"`
		ConnectStatus FlexString `json:"ConnectStatus"`
		ServerAddress string     `json:"ServerAddress"`
		Domain        string     `json:"Domain"`
		Server        string     `json:"Server"`
		Bound         FlexBool   `json:"Bound"`
		IsBound       FlexBool   `json:"IsBound"`
		RegisterCode  string     `json:"RegisterCode"`
		BindCode      string     `json:"BindCode"`
		VerifCode     string     `json:"VerificationCode"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/Network/EZCloud", nil, &raw); err != nil {
		return EZCloudConfig{}, err
	}
	online := false
	if raw.Online != nil {
		online = bool(*raw.Online)
	} else {
		cs := strings.ToLower(strings.TrimSpace(string(raw.ConnectStatus)))
		online = int(raw.Status) == 1 || cs == "online" || cs == "connected" || cs == "1"
	}
	hasCode := strings.TrimSpace(raw.RegisterCode) != "" ||
		strings.TrimSpace(raw.BindCode) != "" ||
		strings.TrimSpace(raw.VerifCode) != ""
	status := int(raw.Status)
	if online && status == 0 {
		status = 1
	}
	return EZCloudConfig{
		Enabled:         bool(raw.Enabled),
		Online:          online,
		Status:          status,
		ServerAddress:   firstNonEmpty(raw.ServerAddress, raw.Domain, raw.Server),
		Bound:           bool(raw.Bound) || bool(raw.IsBound),
		HasRegisterCode: hasCode,
	}, nil
}

func (c *Client) SetEZCloud(ctx context.Context, upd EZCloudUpdate) error {
	cur, err := c.GetEZCloud(ctx)
	if err != nil {
		return err
	}
	enabled := cur.Enabled
	if upd.Enabled != nil {
		enabled = *upd.Enabled
	}
	srv := cur.ServerAddress
	if upd.ServerAddress != nil && strings.TrimSpace(*upd.ServerAddress) != "" {
		srv = strings.TrimSpace(*upd.ServerAddress)
	}
	payload := map[string]any{
		"Enabled":       enabled,
		"ServerAddress": srv,
	}
	if upd.RegisterCode != nil && strings.TrimSpace(*upd.RegisterCode) != "" {
		payload["RegisterCode"] = strings.TrimSpace(*upd.RegisterCode)
	}
	_, err = c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/Network/EZCloud", payload, nil)
	return err
}

// IPFilterConfig maps GET/PUT /LAPI/V1.0/System/Security/IPFilter.
type IPFilterConfig struct {
	Enabled    bool
	FilterType string // "allow" | "deny"
	IPList     []string
}

func (c *Client) GetIPFilter(ctx context.Context) (IPFilterConfig, error) {
	var raw struct {
		Enabled    FlexBool   `json:"Enabled"`
		FilterType FlexString `json:"FilterType"`
		Mode       FlexString `json:"Mode"`
		IPList     []string   `json:"IPList"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/Security/IPFilter", nil, &raw); err != nil {
		return IPFilterConfig{}, err
	}
	ft := strings.ToLower(strings.TrimSpace(firstNonEmpty(string(raw.FilterType), string(raw.Mode))))
	switch ft {
	case "0", "allow", "whitelist":
		ft = "allow"
	case "1", "deny", "blacklist":
		ft = "deny"
	}
	return IPFilterConfig{
		Enabled:    bool(raw.Enabled),
		FilterType: ft,
		IPList:     append([]string(nil), raw.IPList...),
	}, nil
}

func (c *Client) SetIPFilter(ctx context.Context, cfg IPFilterConfig) error {
	ft := cfg.FilterType
	if ft == "" {
		ft = "allow"
	}
	list := cfg.IPList
	if list == nil {
		list = []string{}
	}
	payload := map[string]any{
		"Enabled":    cfg.Enabled,
		"FilterType": ft,
		"IPList":     list,
	}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/System/Security/IPFilter", payload, nil)
	return err
}

// SecurityAccessConfig maps /LAPI/V1.0/System/Security/AccessControl (or LoginLock).
type SecurityAccessConfig struct {
	LoginLockEnabled     bool
	MaxFailTimes         int
	LockDurationSec      int
	TelnetEnabled        bool
	SSHEnabled           bool
	ONVIFEnabled         *bool
	WebAuthMode          int // 0=None, 1=Digest, 2=Basic
	RTSPAuthMode         int // 0=None, 1=Basic, 2=Digest, 3=Digest/Basic
	StreamEncryptEnabled bool
}

func (c *Client) GetSecurityAccess(ctx context.Context) (SecurityAccessConfig, error) {
	var raw struct {
		LoginLockEnabled     FlexBool  `json:"LoginLockEnabled"`
		IllegalLoginLock     FlexBool  `json:"IllegalLoginLock"`
		MaxFailTimes         FlexInt   `json:"MaxFailTimes"`
		LockDuration         FlexInt   `json:"LockDuration"`
		TelnetEnabled        FlexBool  `json:"TelnetEnabled"`
		SSHEnabled           FlexBool  `json:"SSHEnabled"`
		ONVIFEnabled         *FlexBool `json:"ONVIFEnabled"`
		WebAuthMode          FlexInt   `json:"WebAuthMode"`
		RTSPAuthMode         FlexInt   `json:"RTSPAuthMode"`
		StreamEncryptEnabled FlexBool  `json:"StreamEncryptEnabled"`
	}
	_, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/Security/AccessControl", nil, &raw)
	if err != nil && errors.Is(err, ErrUnsupported) {
		_, err = c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/System/Security/LoginLock", nil, &raw)
	}
	if err != nil {
		return SecurityAccessConfig{}, err
	}
	out := SecurityAccessConfig{
		LoginLockEnabled:     bool(raw.LoginLockEnabled) || bool(raw.IllegalLoginLock),
		MaxFailTimes:         int(raw.MaxFailTimes),
		LockDurationSec:      int(raw.LockDuration),
		TelnetEnabled:        bool(raw.TelnetEnabled),
		SSHEnabled:           bool(raw.SSHEnabled),
		WebAuthMode:          int(raw.WebAuthMode),
		RTSPAuthMode:         int(raw.RTSPAuthMode),
		StreamEncryptEnabled: bool(raw.StreamEncryptEnabled),
	}
	if raw.ONVIFEnabled != nil {
		v := bool(*raw.ONVIFEnabled)
		out.ONVIFEnabled = &v
	}
	return out, nil
}

func (c *Client) SetSecurityAccess(ctx context.Context, cfg SecurityAccessConfig) error {
	payload := map[string]any{
		"LoginLockEnabled":     cfg.LoginLockEnabled,
		"MaxFailTimes":         cfg.MaxFailTimes,
		"LockDuration":         cfg.LockDurationSec,
		"TelnetEnabled":        cfg.TelnetEnabled,
		"SSHEnabled":           cfg.SSHEnabled,
		"WebAuthMode":          cfg.WebAuthMode,
		"RTSPAuthMode":         cfg.RTSPAuthMode,
		"StreamEncryptEnabled": cfg.StreamEncryptEnabled,
	}
	if cfg.ONVIFEnabled != nil {
		payload["ONVIFEnabled"] = *cfg.ONVIFEnabled
	}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/System/Security/AccessControl", payload, nil)
	if err != nil && errors.Is(err, ErrUnsupported) {
		_, err = c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/System/Security/LoginLock", payload, nil)
	}
	return err
}

// WiFiConfig maps GET/PUT /LAPI/V1.0/Network/WiFi.
type WiFiConfig struct {
	Enabled        bool
	Interface      string
	SSID           string
	Encryption     string
	Connected      bool
	IPAddress      string
	SignalStrength int
}

// WiFiAP describes one scanned wireless access point from GET /LAPI/V1.0/Network/WiFi/APList.
type WiFiAP struct {
	SSID        string
	BSSID       string
	AuthMode    string
	LinkQuality int
}

func (c *Client) GetWiFi(ctx context.Context) (WiFiConfig, error) {
	var raw struct {
		Enabled        FlexBool   `json:"Enabled"`
		Interface      string     `json:"Interface"`
		SSID           string     `json:"SSID"`
		Encryption     FlexString `json:"Encryption"`
		AuthMode       FlexString `json:"AuthMode"`
		Connected      FlexBool   `json:"Connected"`
		IPAddress      string     `json:"IPAddress"`
		SignalStrength FlexInt    `json:"SignalStrength"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/Network/WiFi", nil, &raw); err != nil {
		return WiFiConfig{}, err
	}
	return WiFiConfig{
		Enabled:        bool(raw.Enabled),
		Interface:      firstNonEmpty(raw.Interface, "wlan0"),
		SSID:           strings.TrimSpace(raw.SSID),
		Encryption:     firstNonEmpty(string(raw.Encryption), string(raw.AuthMode), "WPA2-PSK"),
		Connected:      bool(raw.Connected),
		IPAddress:      strings.TrimSpace(raw.IPAddress),
		SignalStrength: int(raw.SignalStrength),
	}, nil
}

func (c *Client) SetWiFi(ctx context.Context, enabled bool, iface, ssid, key, encryption string) error {
	if enabled && strings.TrimSpace(ssid) == "" {
		return fmt.Errorf("uniview SetWiFi: SSID is required when enabling Wi-Fi: %w", ErrInvalidParam)
	}
	if iface == "" {
		iface = "wlan0"
	}
	if encryption == "" {
		encryption = "WPA2-PSK"
	}
	payload := map[string]any{
		"Enabled":    enabled,
		"Interface":  iface,
		"SSID":       strings.TrimSpace(ssid),
		"Encryption": encryption,
	}
	if key != "" {
		payload["Key"] = key
	}
	_, err := c.doJSON(ctx, http.MethodPut, "/LAPI/V1.0/Network/WiFi", payload, nil)
	return err
}

func (c *Client) ScanWiFi(ctx context.Context) ([]WiFiAP, error) {
	var raw struct {
		APList []struct {
			SSID           string     `json:"SSID"`
			BSSID          string     `json:"BSSID"`
			MAC            string     `json:"MAC"`
			Encryption     FlexString `json:"Encryption"`
			AuthMode       FlexString `json:"AuthMode"`
			SignalStrength FlexInt    `json:"SignalStrength"`
			LinkQuality    FlexInt    `json:"LinkQuality"`
		} `json:"APList"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/LAPI/V1.0/Network/WiFi/APList", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]WiFiAP, 0, len(raw.APList))
	for _, ap := range raw.APList {
		q := int(ap.SignalStrength)
		if q == 0 {
			q = int(ap.LinkQuality)
		}
		out = append(out, WiFiAP{
			SSID:        strings.TrimSpace(ap.SSID),
			BSSID:       firstNonEmpty(ap.BSSID, ap.MAC),
			AuthMode:    firstNonEmpty(string(ap.AuthMode), string(ap.Encryption), "WPA2-PSK"),
			LinkQuality: q,
		})
	}
	return out, nil
}

// ============================================================================
// Internal helpers
// ============================================================================

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func firstPositive(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func mapInt(m map[string]any, keys ...string) (int, bool) {
	if v, ok := mapFloat(m, keys...); ok {
		return int(v), true
	}
	return 0, false
}

func mapInt64(m map[string]any, keys ...string) (int64, bool) {
	if v, ok := mapFloat(m, keys...); ok {
		return int64(v), true
	}
	return 0, false
}

func mapFloat(m map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		val, exists := m[k]
		if !exists || val == nil {
			continue
		}
		switch t := val.(type) {
		case float64:
			return t, true
		case int:
			return float64(t), true
		case int64:
			return float64(t), true
		case json.Number:
			if f, err := t.Float64(); err == nil {
				return f, true
			}
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

func mapBool(m map[string]any, keys ...string) (bool, bool) {
	for _, k := range keys {
		val, exists := m[k]
		if !exists || val == nil {
			continue
		}
		switch t := val.(type) {
		case bool:
			return t, true
		case float64:
			return t != 0, true
		case int:
			return t != 0, true
		case string:
			switch strings.ToLower(strings.TrimSpace(t)) {
			case "1", "true", "yes", "on":
				return true, true
			case "0", "false", "no", "off":
				return false, true
			}
		}
	}
	return false, false
}

func formatLAPITimestamp(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 100000000 {
		return time.Unix(n, 0).UTC().Format("2006-01-02 15:04:05")
	}
	return s
}
