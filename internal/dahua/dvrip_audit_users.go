package dahua

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ============================================================================
// 1. Device Audit & Event Logs (log.factory.instance lifecycle)
// ============================================================================

// DeviceLogEntry represents one audit/system log entry returned by
// log.doFind on Dahua/KBVision NVRs, XVRs, and IPCs.
type DeviceLogEntry struct {
	ID         int64          `json:"id,omitempty"`
	Time       string         `json:"time"`
	Type       string         `json:"type"`
	User       string         `json:"user,omitempty"`
	Detail     map[string]any `json:"detail,omitempty"`
	DetailText string         `json:"detailText,omitempty"`
}

const (
	nvrsysDefaultLogMaxCount = 100
	nvrsysHardLogMaxCount    = 5000
	nvrsysLogPageSize        = 100
)

// QueryDeviceLogs queries audit/system logs between start and end using the
// DVRIP log factory lifecycle:
//
//	log.factory.instance -> log.startFind -> log.getCount -> log.doFind
//	-> log.stopFind + log.destroy (always executed on return)
//
// Firmware quirks handled automatically (verified live across fleet):
//  1. Consumer Imou cameras where log.getCaps reports MaxSize == 0 return an
//     empty slice cleanly (nil error) instead of failing with "internal error".
//  2. NVRs require condition.StartTime/EndTime (rejecting BeginTime with code
//     268959743), while some IPCs require BeginTime/EndTime. We try
//     StartTime/EndTime first and fall back to BeginTime/EndTime on 268959743.
func (c *Client) QueryDeviceLogs(ctx context.Context, start, end time.Time, maxCount int) ([]DeviceLogEntry, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return nil, err
	}
	if end.IsZero() {
		end = time.Now()
	}
	if start.IsZero() {
		start = end.Add(-24 * time.Hour)
	}
	if end.Before(start) {
		return nil, fmt.Errorf("dahua: QueryDeviceLogs end (%s) is before start (%s)", end.Format(deviceTimeLayout), start.Format(deviceTimeLayout))
	}
	if maxCount <= 0 {
		maxCount = nvrsysDefaultLogMaxCount
	}
	if maxCount > nvrsysHardLogMaxCount {
		maxCount = nvrsysHardLogMaxCount
	}

	// Fast-path capability check: consumer Imou reports MaxSize == 0 (no local
	// persistent audit log). Best-effort; ignore errors if log.getCaps requires
	// an object instance or is absent.
	capsZero, capsErr := nvrsysCheckLogCapsZero(c, ctx, 0)
	if capsErr != nil {
		return nil, capsErr
	}
	if capsZero {
		return []DeviceLogEntry{}, nil
	}

	// Create log finder factory instance.
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return nil, err
	}
	instResp, err := c.Call("log.factory.instance", nil)
	if err != nil {
		return nil, err
	}
	if !instResp.ok() {
		return nil, nvrsysWrapRPCErr("log.factory.instance", instResp)
	}
	var objID int64
	_ = json.Unmarshal(instResp.Result, &objID)
	if objID == 0 {
		return nil, fmt.Errorf("dahua: log.factory.instance returned no object (result=%s)", string(instResp.Result))
	}

	started := false
	var token int64
	defer func() {
		if started {
			_, _ = c.CallObject("log.stopFind", objID, map[string]any{"token": token})
		}
		_, _ = c.CallObject("log.destroy", objID, nil)
	}()

	startStr := start.Format(deviceTimeLayout)
	endStr := end.Format(deviceTimeLayout)

	// Step 1: log.startFind — try NVR StartTime/EndTime first; fall back to
	// IPC BeginTime/EndTime on Dahua error code 268959743.
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return nil, err
	}
	sfResp, err := c.CallObject("log.startFind", objID, map[string]any{
		"condition": map[string]any{
			"StartTime": startStr,
			"EndTime":   endStr,
		},
	})
	if err != nil {
		return nil, err
	}
	if !sfResp.ok() && nvrsysIsInvalidParamErr(sfResp) {
		if err := nvrsysCheckClientCtx(c, ctx); err != nil {
			return nil, err
		}
		sfResp, err = c.CallObject("log.startFind", objID, map[string]any{
			"condition": map[string]any{
				"BeginTime": startStr,
				"EndTime":   endStr,
			},
		})
		if err != nil {
			return nil, err
		}
	}
	if !sfResp.ok() {
		// Some consumer Imou firmwares only expose log.getCaps on the log object
		// and return "internal error" on startFind when MaxSize == 0.
		if !nvrsysIsAuthorityErr(sfResp) {
			zero, cerr := nvrsysCheckLogCapsZero(c, ctx, objID)
			if cerr != nil {
				return nil, cerr
			}
			if zero {
				return []DeviceLogEntry{}, nil
			}
		}
		return nil, nvrsysWrapRPCErr("log.startFind", sfResp)
	}

	token = nvrsysParseLogToken(sfResp)
	started = true

	// Step 2: log.getCount — best-effort total count; short-circuit cleanly on 0.
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return nil, err
	}
	totalCount, hasTotal := 0, false
	if cntResp, err := c.CallObject("log.getCount", objID, map[string]any{"token": token}); err != nil {
		return nil, err
	} else if cntResp.ok() {
		totalCount, hasTotal = nvrsysParseLogCount(cntResp)
		if hasTotal && totalCount == 0 {
			return []DeviceLogEntry{}, nil
		}
	}

	target := maxCount
	if hasTotal && totalCount > 0 && totalCount < target {
		target = totalCount
	}

	// Step 3: page through log.doFind until target reached or device returns a short page.
	out := make([]DeviceLogEntry, 0, nvrsysMinInt(target, nvrsysLogPageSize))
	for len(out) < target {
		if err := nvrsysCheckClientCtx(c, ctx); err != nil {
			return nil, err
		}
		remaining := target - len(out)
		batch := nvrsysLogPageSize
		if remaining < batch {
			batch = remaining
		}
		dfResp, err := c.CallObject("log.doFind", objID, map[string]any{
			"token": token,
			"count": batch,
		})
		if err != nil {
			return nil, err
		}
		if !dfResp.ok() {
			if len(out) > 0 && !nvrsysIsAuthorityErr(dfResp) {
				break
			}
			return nil, nvrsysWrapRPCErr("log.doFind", dfResp)
		}
		found, items, err := nvrsysDecodeLogDoFind(dfResp.Params)
		if err != nil {
			return nil, fmt.Errorf("log.doFind decode: %w", err)
		}
		if len(items) == 0 {
			break
		}
		if len(out)+len(items) > target {
			items = items[:target-len(out)]
		}
		out = append(out, items...)
		if found == 0 || found < batch {
			break
		}
	}
	return out, nil
}

func nvrsysMinInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func nvrsysCheckLogCapsZero(c *Client, ctx context.Context, objID int64) (bool, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return false, err
	}
	var resp rpcResp
	var err error
	if objID != 0 {
		resp, err = c.CallObject("log.getCaps", objID, nil)
	} else {
		resp, err = c.Call("log.getCaps", nil)
	}
	if err != nil {
		return false, err
	}
	if !resp.ok() {
		return false, nil
	}
	var root map[string]any
	if len(resp.Params) == 0 || json.Unmarshal(resp.Params, &root) != nil || root == nil {
		return false, nil
	}
	node := root
	if nested, ok := root["caps"].(map[string]any); ok {
		node = nested
	} else if nested, ok := root["Caps"].(map[string]any); ok {
		node = nested
	}
	for _, k := range []string{"MaxSize", "maxSize"} {
		if v, exists := node[k]; exists {
			return nvrsysInt64(v) == 0, nil
		}
	}
	return false, nil
}

func nvrsysParseLogToken(resp rpcResp) int64 {
	var params map[string]any
	if len(resp.Params) > 0 && json.Unmarshal(resp.Params, &params) == nil && params != nil {
		for _, k := range []string{"token", "Token"} {
			if v, ok := params[k]; ok {
				return nvrsysInt64(v)
			}
		}
	}
	var direct any
	if len(resp.Result) > 0 && json.Unmarshal(resp.Result, &direct) == nil {
		switch direct.(type) {
		case float64, int, int64, json.Number:
			return nvrsysInt64(direct)
		}
	}
	return 0
}

func nvrsysParseLogCount(resp rpcResp) (int, bool) {
	var params map[string]any
	if len(resp.Params) > 0 && json.Unmarshal(resp.Params, &params) == nil && params != nil {
		for _, k := range []string{"count", "Count", "total", "Total"} {
			if v, ok := params[k]; ok {
				return int(nvrsysInt64(v)), true
			}
		}
	}
	var direct any
	if len(resp.Result) > 0 && json.Unmarshal(resp.Result, &direct) == nil {
		switch direct.(type) {
		case float64, int, int64, json.Number:
			return int(nvrsysInt64(direct)), true
		}
	}
	return 0, false
}

func nvrsysDecodeLogDoFind(raw json.RawMessage) (int, []DeviceLogEntry, error) {
	var root map[string]any
	if len(raw) == 0 {
		return 0, nil, nil
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		return 0, nil, err
	}
	found := anyInt(root["found"])
	if found == 0 {
		found = anyInt(root["Found"])
	}

	var list []any
	for _, k := range []string{"items", "Items", "logs", "Logs", "infos", "Infos"} {
		if arr, ok := root[k].([]any); ok {
			list = arr
			break
		}
	}
	if found == 0 && len(list) > 0 {
		found = len(list)
	}

	entries := make([]DeviceLogEntry, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		typ := nvrsysFirstStr(m, "Type", "type")
		if typ == "" {
			mainType := nvrsysFirstStr(m, "MainType", "mainType")
			subType := nvrsysFirstStr(m, "SubType", "subType")
			if mainType != "" && subType != "" {
				typ = mainType + "." + subType
			} else if mainType != "" {
				typ = mainType
			}
		}
		entry := DeviceLogEntry{
			ID:   nvrsysInt64(m["ID"]),
			Time: nvrsysFirstStr(m, "Time", "time", "LogTime", "logTime"),
			Type: typ,
			User: nvrsysFirstStr(m, "User", "user", "UserName", "userName"),
		}
		if entry.ID == 0 {
			entry.ID = nvrsysInt64(m["id"])
		}
		if entry.ID == 0 {
			entry.ID = nvrsysInt64(m["LogID"])
		}

		// Parse Detail / Data flexibly without leaking sensitive keys.
		for _, dk := range []string{"Detail", "detail", "Data", "data"} {
			v, exists := m[dk]
			if !exists || v == nil {
				continue
			}
			switch d := v.(type) {
			case map[string]any:
				sanitized := make(map[string]any, len(d))
				for k, val := range d {
					if nvrsysIsSensitiveKey(k) {
						continue
					}
					sanitized[k] = val
				}
				if len(sanitized) > 0 {
					entry.Detail = sanitized
				}
			case string:
				if s := strings.TrimSpace(d); s != "" {
					entry.DetailText = s
				}
			}
			if entry.Detail != nil || entry.DetailText != "" {
				break
			}
		}
		entries = append(entries, entry)
	}
	return found, entries, nil
}

func nvrsysIsSensitiveKey(k string) bool {
	low := strings.ToLower(strings.TrimSpace(k))
	return strings.Contains(low, "pass") || strings.Contains(low, "pwd") ||
		strings.Contains(low, "secret") || strings.Contains(low, "token")
}

// ============================================================================
// 2. Users, Groups & Active Sessions (userManager.*)
// ============================================================================

// DeviceUserInfo describes a configured device user account. Password hashes
// are intentionally omitted and never populated.
type DeviceUserInfo struct {
	ID            int      `json:"id,omitempty"`
	Name          string   `json:"name"`
	Group         string   `json:"group"`
	Memo          string   `json:"memo,omitempty"`
	AuthorityList []string `json:"authorityList,omitempty"`
	Reserved      bool     `json:"reserved,omitempty"`
	Sharable      bool     `json:"sharable,omitempty"`
}

// DeviceUserGroup describes a device permission group from
// userManager.getGroupInfoAll.
type DeviceUserGroup struct {
	Name          string   `json:"name"`
	Memo          string   `json:"memo,omitempty"`
	AuthorityList []string `json:"authorityList,omitempty"`
}

// ActiveUserSession describes one currently logged-in client session from
// userManager.getActiveUserInfoAll.
type ActiveUserSession struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Group         string `json:"group,omitempty"`
	ClientAddress string `json:"clientAddress"`
	ClientType    string `json:"clientType"`
	LoginTime     string `json:"loginTime"`
}

// UsersSessionsSnapshot aggregates device users, permission groups, and live
// active sessions without exposing any password hashes or credentials.
type UsersSessionsSnapshot struct {
	Users            []DeviceUserInfo    `json:"users"`
	Groups           []DeviceUserGroup   `json:"groups"`
	ActiveSessions   []ActiveUserSession `json:"activeSessions"`
	AuthorityLimited bool                `json:"authorityLimited,omitempty"`
	DeniedMethods    []string            `json:"deniedMethods,omitempty"`
}

// CreateUserRequest carries parameters for userManager.addUser.
type CreateUserRequest struct {
	Name          string   `json:"name"`
	Password      string   `json:"-"` // write-only secret; never serialized or logged
	Group         string   `json:"group"`
	Memo          string   `json:"memo,omitempty"`
	AuthorityList []string `json:"authorityList,omitempty"`
	Sharable      bool     `json:"sharable"`
}

// GetUsersAndSessions queries userManager.getUserInfoAll,
// userManager.getGroupInfoAll, and userManager.getActiveUserInfoAll over DVRIP.
// Password hashes are never included in the returned snapshot. Non-admin
// authority rejections (code 285278249) degrade gracefully per method.
func (c *Client) GetUsersAndSessions(ctx context.Context) (UsersSessionsSnapshot, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return UsersSessionsSnapshot{}, err
	}

	out := UsersSessionsSnapshot{
		Users:          []DeviceUserInfo{},
		Groups:         []DeviceUserGroup{},
		ActiveSessions: []ActiveUserSession{},
	}
	var firstErr error
	var okCount int

	// 1. userManager.getUserInfoAll
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return UsersSessionsSnapshot{}, err
	}
	if resp, err := c.Call("userManager.getUserInfoAll", nil); err != nil {
		return UsersSessionsSnapshot{}, err
	} else if resp.ok() {
		okCount++
		out.Users = nvrsysParseUserInfoAll(resp.Params)
	} else if nvrsysIsAuthorityErr(resp) {
		out.AuthorityLimited = true
		out.DeniedMethods = append(out.DeniedMethods, "userManager.getUserInfoAll")
	} else if firstErr == nil {
		firstErr = nvrsysWrapRPCErr("userManager.getUserInfoAll", resp)
	}

	// 2. userManager.getGroupInfoAll
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return UsersSessionsSnapshot{}, err
	}
	if resp, err := c.Call("userManager.getGroupInfoAll", nil); err != nil {
		return UsersSessionsSnapshot{}, err
	} else if resp.ok() {
		okCount++
		out.Groups = nvrsysParseGroupInfoAll(resp.Params)
	} else if nvrsysIsAuthorityErr(resp) {
		out.AuthorityLimited = true
		out.DeniedMethods = append(out.DeniedMethods, "userManager.getGroupInfoAll")
	} else if firstErr == nil {
		firstErr = nvrsysWrapRPCErr("userManager.getGroupInfoAll", resp)
	}

	// 3. userManager.getActiveUserInfoAll
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return UsersSessionsSnapshot{}, err
	}
	if resp, err := c.Call("userManager.getActiveUserInfoAll", map[string]any{}); err != nil {
		return UsersSessionsSnapshot{}, err
	} else if resp.ok() {
		okCount++
		out.ActiveSessions = nvrsysParseActiveSessions(resp.Params)
	} else if nvrsysIsAuthorityErr(resp) {
		out.AuthorityLimited = true
		out.DeniedMethods = append(out.DeniedMethods, "userManager.getActiveUserInfoAll")
	} else if firstErr == nil {
		firstErr = nvrsysWrapRPCErr("userManager.getActiveUserInfoAll", resp)
	}

	if okCount == 0 && !out.AuthorityLimited && firstErr != nil {
		return UsersSessionsSnapshot{}, firstErr
	}
	return out, nil
}

func nvrsysStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, elem := range arr {
		if s := strings.TrimSpace(nvrsysStr(elem)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func nvrsysParseUserInfoAll(raw json.RawMessage) []DeviceUserInfo {
	var root map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &root) != nil || root == nil {
		return []DeviceUserInfo{}
	}
	list, _ := root["users"].([]any)
	if list == nil {
		list, _ = root["Users"].([]any)
	}
	out := make([]DeviceUserInfo, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		// Explicitly ignore Password / Pwd / PasswordHash keys.
		u := DeviceUserInfo{
			ID:            anyInt(m["Id"]),
			Name:          strings.TrimSpace(nvrsysFirstStr(m, "Name", "name")),
			Group:         strings.TrimSpace(nvrsysFirstStr(m, "Group", "group")),
			Memo:          strings.TrimSpace(nvrsysFirstStr(m, "Memo", "memo")),
			AuthorityList: nvrsysStringSlice(m["AuthorityList"]),
			Reserved:      nvrsysBool(m["Reserved"]),
			Sharable:      nvrsysBool(m["Sharable"]),
		}
		if u.ID == 0 {
			u.ID = anyInt(m["ID"])
		}
		out = append(out, u)
	}
	return out
}

func nvrsysParseGroupInfoAll(raw json.RawMessage) []DeviceUserGroup {
	var root map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &root) != nil || root == nil {
		return []DeviceUserGroup{}
	}
	list, _ := root["groups"].([]any)
	if list == nil {
		list, _ = root["Groups"].([]any)
	}
	out := make([]DeviceUserGroup, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, DeviceUserGroup{
			Name:          strings.TrimSpace(nvrsysFirstStr(m, "Name", "name")),
			Memo:          strings.TrimSpace(nvrsysFirstStr(m, "Memo", "memo")),
			AuthorityList: nvrsysStringSlice(m["AuthorityList"]),
		})
	}
	return out
}

func nvrsysParseActiveSessions(raw json.RawMessage) []ActiveUserSession {
	var root map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &root) != nil || root == nil {
		return []ActiveUserSession{}
	}
	list, _ := root["users"].([]any)
	if list == nil {
		list, _ = root["Users"].([]any)
	}
	out := make([]ActiveUserSession, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := nvrsysInt64(m["Id"])
		if id == 0 {
			id = nvrsysInt64(m["ID"])
		}
		if id == 0 {
			id = nvrsysInt64(m["id"])
		}
		out = append(out, ActiveUserSession{
			ID:            id,
			Name:          strings.TrimSpace(nvrsysFirstStr(m, "Name", "name")),
			Group:         strings.TrimSpace(nvrsysFirstStr(m, "Group", "group")),
			ClientAddress: strings.TrimSpace(nvrsysFirstStr(m, "ClientAddress", "clientAddress", "IP")),
			ClientType:    strings.TrimSpace(nvrsysFirstStr(m, "ClientType", "clientType")),
			LoginTime:     strings.TrimSpace(nvrsysFirstStr(m, "LoginTime", "loginTime")),
		})
	}
	return out
}

// KickActiveSession forcibly disconnects an active client session by ID via
// userManager.kickOut. Returns a wrapped ErrDVRIPAuthorityDenied if the caller
// lacks admin privileges (code 285278249).
func (c *Client) KickActiveSession(ctx context.Context, sessionID int64) error {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return err
	}
	if sessionID <= 0 {
		return fmt.Errorf("dahua: invalid sessionID %d (must be > 0)", sessionID)
	}
	resp, err := c.Call("userManager.kickOut", map[string]any{"id": sessionID})
	if err != nil {
		return err
	}
	if !resp.ok() {
		return nvrsysWrapRPCErr("userManager.kickOut", resp)
	}
	return nil
}

// CreateUser creates a new device user via userManager.addUser. When a login
// realm was captured, it sends the modern gen2 hashed credential form first and
// falls back to the legacy plaintext form on non-authority rejection. Raw
// passwords are never echoed in error messages.
func (c *Client) CreateUser(ctx context.Context, req CreateUserRequest) error {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return errors.New("dahua: CreateUser requires a non-empty username")
	}
	if req.Password == "" {
		return errors.New("dahua: CreateUser requires a non-empty password")
	}
	group := strings.TrimSpace(req.Group)
	if group == "" {
		group = "user"
	}

	buildPayload := func(credValue string, withAuthType bool) map[string]any {
		u := map[string]any{
			"Name":     name,
			"Password": credValue,
			"Group":    group,
			"Memo":     req.Memo,
			"Sharable": req.Sharable,
			"Reserved": false,
		}
		if len(req.AuthorityList) > 0 {
			u["AuthorityList"] = req.AuthorityList
		} else {
			u["AuthorityList"] = []string{}
		}
		if withAuthType {
			u["AuthorityType"] = "Default"
		}
		return map[string]any{"user": u}
	}

	if c.realm != "" {
		resp, err := c.Call("userManager.addUser", buildPayload(passwordHash(name, c.realm, req.Password), true))
		if err != nil {
			return err
		}
		if resp.ok() {
			return nil
		}
		if nvrsysIsAuthorityErr(resp) {
			return nvrsysWrapRPCErr("userManager.addUser", resp)
		}
		// Fallback to legacy plaintext form for older firmware.
		if err := nvrsysCheckClientCtx(c, ctx); err != nil {
			return err
		}
		resp2, err := c.Call("userManager.addUser", buildPayload(req.Password, false))
		if err != nil {
			return err
		}
		if resp2.ok() {
			return nil
		}
		return nvrsysWrapRPCErr("userManager.addUser", resp2)
	}

	resp, err := c.Call("userManager.addUser", buildPayload(req.Password, false))
	if err != nil {
		return err
	}
	if !resp.ok() {
		return nvrsysWrapRPCErr("userManager.addUser", resp)
	}
	return nil
}

// DeleteUser removes a device user account via userManager.deleteUser.
// Returns a wrapped ErrDVRIPAuthorityDenied if rejected with code 285278249.
func (c *Client) DeleteUser(ctx context.Context, name string) error {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("dahua: DeleteUser requires a non-empty username")
	}
	resp, err := c.Call("userManager.deleteUser", map[string]any{"name": name})
	if err != nil {
		return err
	}
	if !resp.ok() {
		return nvrsysWrapRPCErr("userManager.deleteUser", resp)
	}
	return nil
}

// ============================================================================
// 3. Config Backup Export & Selective Restore (configManager.*)
// ============================================================================

// DefaultRestorePreserveTables lists the network, service-port, and user tables
// preserved by RestoreConfigExceptNetwork so remote management access is never
// severed during a factory reset.
var DefaultRestorePreserveTables = []string{
	"Network",
	"WLan",
	"DVRIP",
	"Web",
	"Https",
	"RTSP",
	"User",
}

// ConfigBackupMetadata holds sanitized/opaque metadata from
// configManager.exportPackConfig. Raw configuration blobs (which may contain
// stored credential hashes or Wi-Fi keys) are kept out of JSON serialization
// via json:"-".
type ConfigBackupMetadata struct {
	Format        string    `json:"format"` // "pack" | "file" | "json"
	FileName      string    `json:"fileName,omitempty"`
	SizeBytes     int       `json:"sizeBytes"`
	SHA256        string    `json:"sha256"`
	Sections      []string  `json:"sections,omitempty"`
	ExportedAt    time.Time `json:"exportedAt"`
	OpaquePayload []byte    `json:"-"` // never serialized to JSON or logged
}

// ExportConfigBackup invokes configManager.exportPackConfig and returns
// sanitized/opaque backup metadata (size, SHA-256 digest, section names only).
func (c *Client) ExportConfigBackup(ctx context.Context) (ConfigBackupMetadata, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return ConfigBackupMetadata{}, err
	}
	resp, err := c.Call("configManager.exportPackConfig", nil)
	if err != nil {
		return ConfigBackupMetadata{}, err
	}
	if !resp.ok() {
		return ConfigBackupMetadata{}, nvrsysWrapRPCErr("configManager.exportPackConfig", resp)
	}
	return nvrsysBuildBackupMetadata(resp.Params, resp.Binary, time.Now().UTC()), nil
}

func nvrsysBuildBackupMetadata(raw json.RawMessage, binaryAttachment []byte, now time.Time) ConfigBackupMetadata {
	meta := ConfigBackupMetadata{
		Format:     "pack",
		ExportedAt: now,
	}
	var root map[string]any
	if len(raw) > 0 && json.Unmarshal(raw, &root) == nil && root != nil {
		meta.FileName = nvrsysFirstStr(root, "fileName", "FileName", "file", "File", "path", "Path")

		// Prefer the DVRIP \xf6 binary attachment (header[20:24]) when present,
		// as real Dahua/KBVision NVRs stream the opaque packed config blob after
		// the {"params":{"length":N},"result":true} JSON envelope.
		if len(binaryAttachment) > 0 {
			cp := make([]byte, len(binaryAttachment))
			copy(cp, binaryAttachment)
			meta.OpaquePayload = cp
			meta.Format = "pack"
		}

		// Look for an inline packed config blob if no binary attachment was sent.
		if len(meta.OpaquePayload) == 0 {
			for _, k := range []string{"data", "Data", "config", "Config", "pack", "Pack", "content", "Content"} {
				v, exists := root[k]
				if !exists || v == nil {
					continue
				}
				switch val := v.(type) {
				case string:
					meta.OpaquePayload = []byte(val)
					meta.Format = "pack"
				default:
					if encoded, err := json.Marshal(val); err == nil {
						meta.OpaquePayload = encoded
						meta.Format = "json"
					}
					if obj, ok := val.(map[string]any); ok {
						meta.Sections = nvrsysSortedKeys(obj)
					}
				}
				if len(meta.OpaquePayload) > 0 {
					break
				}
			}
		}

		if len(meta.OpaquePayload) == 0 && meta.FileName != "" {
			meta.Format = "file"
		}
		if len(meta.Sections) == 0 && meta.Format != "file" {
			// If the opaque blob itself parses as a JSON object, expose only top-level section names.
			var inner map[string]any
			if len(meta.OpaquePayload) > 0 && json.Unmarshal(meta.OpaquePayload, &inner) == nil && len(inner) > 0 {
				meta.Sections = nvrsysSortedKeys(inner)
			}
		}
	} else if len(binaryAttachment) > 0 {
		cp := make([]byte, len(binaryAttachment))
		copy(cp, binaryAttachment)
		meta.OpaquePayload = cp
		meta.Format = "pack"
	}

	if len(meta.OpaquePayload) == 0 && len(raw) > 0 {
		// Fall back to hashing the opaque params payload (never exposing values).
		cp := make([]byte, len(raw))
		copy(cp, raw)
		meta.OpaquePayload = cp
		if meta.FileName == "" {
			meta.Format = "json"
		}
	}

	meta.SizeBytes = len(meta.OpaquePayload)
	sum := sha256.Sum256(meta.OpaquePayload)
	meta.SHA256 = hex.EncodeToString(sum[:])
	return meta
}

func nvrsysSortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		if nvrsysIsSensitiveKey(k) {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// RestoreConfigExceptNetwork invokes configManager.restoreExcept while
// preserving network interfaces, service ports, and user accounts
// (DefaultRestorePreserveTables).
func (c *Client) RestoreConfigExceptNetwork(ctx context.Context) error {
	return c.RestoreConfigExcept(ctx, DefaultRestorePreserveTables)
}

// RestoreConfigExcept invokes configManager.restoreExcept preserving the
// specified config table names. An empty preserveTables list is rejected to
// prevent accidental full wipe of network/user configs.
func (c *Client) RestoreConfigExcept(ctx context.Context, preserveTables []string) error {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return err
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(preserveTables))
	for _, name := range preserveTables {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		clean = append(clean, name)
	}
	if len(clean) == 0 {
		return errors.New("dahua: RestoreConfigExcept requires at least one preserved table name")
	}
	resp, err := c.Call("configManager.restoreExcept", map[string]any{
		"names": clean,
	})
	if err != nil {
		return err
	}
	if !resp.ok() {
		return nvrsysWrapRPCErr("configManager.restoreExcept", resp)
	}
	return nil
}
