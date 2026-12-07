package dahua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Well-known Dahua DVRIP JSON-RPC error codes verified live across NVR/XVR/IPC
// firmware families.
const (
	DVRIPCodeAuthorityDenied = 285278249 // Authority:check failure (non-admin user)
	DVRIPCodeInvalidParam    = 268959743 // Invalid param (e.g. StartTime vs BeginTime quirk)
)

// ErrDVRIPAuthorityDenied is returned (wrapped) when a DVRIP RPC rejects an
// operation with Dahua error code 285278249 (Authority:check failure), e.g.
// when a non-admin account such as "live" invokes an admin-only service or
// write operation.
var ErrDVRIPAuthorityDenied = errors.New("dahua: authority check failure (code 285278249)")

// --- Shared internal helpers (nvrsys-prefixed to avoid package symbol collisions) ---

func nvrsysCheckClientCtx(c *Client, ctx context.Context) error {
	if c == nil {
		return errors.New("dahua: nil client")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

func nvrsysRPCErr(r rpcResp) (int, string) {
	raw := strings.TrimSpace(string(r.Error))
	if raw == "" || raw == "null" {
		return 0, ""
	}
	var obj struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(r.Error, &obj); err == nil && (obj.Code != 0 || obj.Message != "") {
		return obj.Code, obj.Message
	}
	var s string
	if err := json.Unmarshal(r.Error, &s); err == nil {
		return 0, s
	}
	return 0, raw
}

func nvrsysIsAuthorityErr(r rpcResp) bool {
	code, msg := nvrsysRPCErr(r)
	if code == DVRIPCodeAuthorityDenied {
		return true
	}
	low := strings.ToLower(msg)
	return strings.Contains(low, "authority") && (strings.Contains(low, "fail") || strings.Contains(low, "denied") || strings.Contains(low, "check"))
}

func nvrsysIsInvalidParamErr(r rpcResp) bool {
	code, _ := nvrsysRPCErr(r)
	return code == DVRIPCodeInvalidParam
}

func nvrsysWrapRPCErr(op string, r rpcResp) error {
	if nvrsysIsAuthorityErr(r) {
		return fmt.Errorf("%s: %w (%s)", op, ErrDVRIPAuthorityDenied, respErr(r))
	}
	return fmt.Errorf("%s failed: %s", op, respErr(r))
}

func nvrsysGetObjectTable(c *Client, ctx context.Context, name string) (map[string]any, rpcResp, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return nil, rpcResp{}, err
	}
	resp, err := c.Call("configManager.getConfig", map[string]any{"name": name})
	if err != nil {
		return nil, rpcResp{}, err
	}
	if !resp.ok() {
		return nil, resp, nvrsysWrapRPCErr("getConfig "+name, resp)
	}
	var p struct {
		Table map[string]any `json:"table"`
	}
	if err := json.Unmarshal(resp.Params, &p); err != nil {
		return nil, resp, fmt.Errorf("getConfig %s: decode table: %w", name, err)
	}
	if p.Table == nil {
		p.Table = map[string]any{}
	}
	return p.Table, resp, nil
}

func nvrsysSetObjectTable(c *Client, ctx context.Context, name string, table map[string]any) error {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return err
	}
	resp, err := c.Call("configManager.setConfig", map[string]any{"name": name, "table": table})
	if err != nil {
		return err
	}
	if !resp.ok() {
		return nvrsysWrapRPCErr("setConfig "+name, resp)
	}
	return nil
}

func nvrsysBool(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case float64:
		return b != 0
	case int:
		return b != 0
	case int64:
		return b != 0
	case json.Number:
		n, _ := b.Int64()
		return n != 0
	case string:
		s := strings.TrimSpace(strings.ToLower(b))
		return s == "true" || s == "1" || s == "yes" || s == "on"
	}
	return false
}

func nvrsysStr(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case json.Number:
		return s.String()
	}
	return ""
}

func nvrsysInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	case string:
		s := strings.TrimSpace(strings.TrimSuffix(n, "%"))
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

func nvrsysValidatePort(field string, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("dahua: invalid %s %d (must be 1..65535)", field, port)
	}
	return nil
}

func nvrsysSelectDefaultIface(table map[string]any) (string, map[string]any) {
	if def := strings.TrimSpace(nvrsysStr(table["DefaultInterface"])); def != "" {
		if m, ok := table[def].(map[string]any); ok {
			return def, m
		}
	}
	if m, ok := table["eth0"].(map[string]any); ok {
		return "eth0", m
	}
	keys := make([]string, 0, len(table))
	for k, v := range table {
		if nonInterfaceNetworkKeys[k] {
			continue
		}
		if _, ok := v.(map[string]any); ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		if m, ok := table[keys[0]].(map[string]any); ok {
			return keys[0], m
		}
	}
	return "", nil
}

// ============================================================================
// 1. Cloud / P2P (DMSS / Easy4ip / Imou Lechange): VSP_PaaS + T2UServer
// ============================================================================

// CloudP2PDVRIP describes the device's DMSS / Easy4ip / Imou Cloud (VSP_PaaS)
// and legacy P2P (T2UServer) state read over DVRIP.
type CloudP2PDVRIP struct {
	Enable           bool   `json:"enable"`
	Online           bool   `json:"online"`
	DevBind          bool   `json:"devBind"`
	Type             string `json:"type"`       // "easy4ip" | "lechange"
	RsServerIP       string `json:"rsServerIP"` // e.g. "devaccess.easy4ipcloud.com"
	TimeSync         bool   `json:"timeSync"`
	T2UEnable        bool   `json:"t2uEnable"`
	HasVSPPaaS       bool   `json:"hasVspPaas"`
	HasT2UServer     bool   `json:"hasT2uServer"`
	AuthorityLimited bool   `json:"authorityLimited,omitempty"`
}

// CloudP2PUpdate carries partial updates for SetCloudP2P. Nil pointers leave
// the corresponding device field unchanged.
type CloudP2PUpdate struct {
	Enable     *bool   `json:"enable,omitempty"`
	Type       *string `json:"type,omitempty"` // "easy4ip" | "lechange"
	RsServerIP *string `json:"rsServerIP,omitempty"`
	TimeSync   *bool   `json:"timeSync,omitempty"`
	T2UEnable  *bool   `json:"t2uEnable,omitempty"`
}

// GetCloudP2P reads the device's VSP_PaaS (DMSS/Easy4ip/Imou Cloud) and
// T2UServer (P2P) tables over DVRIP without touching HTTP port 80.
func (c *Client) GetCloudP2P(ctx context.Context) (CloudP2PDVRIP, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return CloudP2PDVRIP{}, err
	}

	var out CloudP2PDVRIP
	var firstErr error
	var okCount int

	vsp, resp, err := nvrsysGetObjectTable(c, ctx, "VSP_PaaS")
	if err == nil {
		okCount++
		out.HasVSPPaaS = true
		out.Enable = nvrsysBool(vsp["Enable"])
		out.Online = nvrsysBool(vsp["Online"])
		out.DevBind = nvrsysBool(vsp["DevBind"])
		out.Type = strings.TrimSpace(nvrsysStr(vsp["Type"]))
		out.RsServerIP = strings.TrimSpace(nvrsysStr(vsp["RsServerIP"]))
		out.TimeSync = nvrsysBool(vsp["TimeSync"])
	} else {
		if len(resp.Result) == 0 && len(resp.Error) == 0 {
			return CloudP2PDVRIP{}, err // transport or ctx error
		}
		if nvrsysIsAuthorityErr(resp) {
			out.AuthorityLimited = true
		}
		firstErr = err
	}

	t2u, resp2, err2 := nvrsysGetObjectTable(c, ctx, "T2UServer")
	if err2 == nil {
		okCount++
		out.HasT2UServer = true
		out.T2UEnable = nvrsysBool(t2u["Enable"])
		if !out.HasVSPPaaS {
			out.Enable = out.T2UEnable
		}
	} else {
		if len(resp2.Result) == 0 && len(resp2.Error) == 0 {
			return CloudP2PDVRIP{}, err2
		}
		if nvrsysIsAuthorityErr(resp2) {
			out.AuthorityLimited = true
		}
		if firstErr == nil {
			firstErr = err2
		}
	}

	if okCount == 0 {
		if out.AuthorityLimited {
			return out, nil
		}
		return CloudP2PDVRIP{}, firstErr
	}
	return out, nil
}

// SetCloudP2P applies lossless GET-modify-SET updates to VSP_PaaS and/or
// T2UServer and returns the verified read-back state.
func (c *Client) SetCloudP2P(ctx context.Context, upd CloudP2PUpdate) (CloudP2PDVRIP, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return CloudP2PDVRIP{}, err
	}
	if upd.Type != nil {
		typ := strings.ToLower(strings.TrimSpace(*upd.Type))
		if typ != "easy4ip" && typ != "lechange" {
			return CloudP2PDVRIP{}, fmt.Errorf("dahua: invalid cloud type %q (want \"easy4ip\" or \"lechange\")", *upd.Type)
		}
	}

	wantVSP := upd.Enable != nil || upd.Type != nil || upd.RsServerIP != nil || upd.TimeSync != nil
	fallbackEnableToT2U := false

	if wantVSP {
		tbl, resp, err := nvrsysGetObjectTable(c, ctx, "VSP_PaaS")
		if err != nil {
			// If VSP_PaaS is absent on an older P2P-only device and only Enable
			// was requested, fall back cleanly to T2UServer.
			if upd.Enable != nil && upd.Type == nil && upd.RsServerIP == nil && upd.TimeSync == nil &&
				!nvrsysIsAuthorityErr(resp) && (len(resp.Result) > 0 || len(resp.Error) > 0) {
				fallbackEnableToT2U = true
			} else {
				return CloudP2PDVRIP{}, err
			}
		} else {
			if upd.Enable != nil {
				tbl["Enable"] = *upd.Enable
			}
			if upd.Type != nil {
				tbl["Type"] = strings.ToLower(strings.TrimSpace(*upd.Type))
			}
			if upd.RsServerIP != nil {
				tbl["RsServerIP"] = strings.TrimSpace(*upd.RsServerIP)
			}
			if upd.TimeSync != nil {
				tbl["TimeSync"] = *upd.TimeSync
			}
			if err := nvrsysSetObjectTable(c, ctx, "VSP_PaaS", tbl); err != nil {
				return CloudP2PDVRIP{}, err
			}
		}
	}

	if upd.T2UEnable != nil || fallbackEnableToT2U {
		val := false
		if upd.T2UEnable != nil {
			val = *upd.T2UEnable
		} else if upd.Enable != nil {
			val = *upd.Enable
		}
		tbl, _, err := nvrsysGetObjectTable(c, ctx, "T2UServer")
		if err != nil {
			return CloudP2PDVRIP{}, err
		}
		tbl["Enable"] = val
		if err := nvrsysSetObjectTable(c, ctx, "T2UServer", tbl); err != nil {
			return CloudP2PDVRIP{}, err
		}
	}

	return c.GetCloudP2P(ctx)
}

// ============================================================================
// 2. Network Advanced (Ports / MTU / UPnP + Live UPnP Status)
// ============================================================================

// UPnPPortMapping describes one active port mapping reported by
// netApp.getUPnPStatus (or UPnPPortmap.getUPnPStatus).
type UPnPPortMapping struct {
	ServiceName string `json:"serviceName,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	InnerPort   int    `json:"innerPort"`
	OuterPort   int    `json:"outerPort"`
	Status      string `json:"status,omitempty"`
}

// NetworkAdvancedDVRIP aggregates Dahua service ports (DVRIP TCP, Web HTTP,
// HTTPS, RTSP), default-interface MTU, UPnP enable toggle, and live UPnP
// mapping status over pure DVRIP.
type NetworkAdvancedDVRIP struct {
	TCPPort           int               `json:"tcpPort"`
	UDPPort           int               `json:"udpPort,omitempty"`
	MaxConnections    int               `json:"maxConnections,omitempty"`
	WebPort           int               `json:"webPort"`
	WebEnable         bool              `json:"webEnable"`
	HTTPSPort         int               `json:"httpsPort"`
	HTTPSEnable       bool              `json:"httpsEnable"`
	RTSPPort          int               `json:"rtspPort"`
	RTSPEnable        bool              `json:"rtspEnable"`
	DefaultInterface  string            `json:"defaultInterface"`
	MTU               int               `json:"mtu"`
	UPnPEnable        bool              `json:"upnpEnable"`
	UPnPWorking       bool              `json:"upnpWorking"`
	UPnPInnerIP       string            `json:"upnpInnerIP,omitempty"`
	UPnPOuterIP       string            `json:"upnpOuterIP,omitempty"`
	UPnPMappings      []UPnPPortMapping `json:"upnpMappings,omitempty"`
	RebootRecommended bool              `json:"rebootRecommended,omitempty"`
	AuthorityLimited  bool              `json:"authorityLimited,omitempty"`
}

// NetworkAdvancedDVRIPUpdate carries partial updates for
// SetNetworkAdvancedDVRIP. Only non-nil fields are modified.
type NetworkAdvancedDVRIPUpdate struct {
	TCPPort     *int  `json:"tcpPort,omitempty"`
	WebPort     *int  `json:"webPort,omitempty"`
	WebEnable   *bool `json:"webEnable,omitempty"`
	HTTPSPort   *int  `json:"httpsPort,omitempty"`
	HTTPSEnable *bool `json:"httpsEnable,omitempty"`
	RTSPPort    *int  `json:"rtspPort,omitempty"`
	RTSPEnable  *bool `json:"rtspEnable,omitempty"`
	MTU         *int  `json:"mtu,omitempty"`
	UPnPEnable  *bool `json:"upnpEnable,omitempty"`
}

// GetNetworkAdvancedDVRIP reads DVRIP, Web, Https, RTSP, Network.<defaultIface>.MTU,
// UPnP, and live UPnP status (netApp.getUPnPStatus) over pure DVRIP.
func (c *Client) GetNetworkAdvancedDVRIP(ctx context.Context) (NetworkAdvancedDVRIP, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return NetworkAdvancedDVRIP{}, err
	}

	var out NetworkAdvancedDVRIP
	var firstErr error
	var okCount int

	readTbl := func(name string, fn func(map[string]any)) error {
		tbl, resp, err := nvrsysGetObjectTable(c, ctx, name)
		if err != nil {
			if len(resp.Result) == 0 && len(resp.Error) == 0 {
				return err // transport or ctx failure
			}
			if nvrsysIsAuthorityErr(resp) {
				out.AuthorityLimited = true
			}
			if firstErr == nil {
				firstErr = err
			}
			return nil
		}
		okCount++
		fn(tbl)
		return nil
	}

	if err := readTbl("DVRIP", func(t map[string]any) {
		out.TCPPort = anyInt(t["TCPPort"])
		out.UDPPort = anyInt(t["UDPPort"])
		out.MaxConnections = anyInt(t["MaxConnections"])
	}); err != nil {
		return NetworkAdvancedDVRIP{}, err
	}

	if err := readTbl("Web", func(t map[string]any) {
		out.WebPort = anyInt(t["Port"])
		if _, ok := t["Enable"]; ok {
			out.WebEnable = nvrsysBool(t["Enable"])
		} else if out.WebPort > 0 {
			out.WebEnable = true
		}
	}); err != nil {
		return NetworkAdvancedDVRIP{}, err
	}

	if err := readTbl("Https", func(t map[string]any) {
		out.HTTPSPort = anyInt(t["Port"])
		out.HTTPSEnable = nvrsysBool(t["Enable"])
	}); err != nil {
		return NetworkAdvancedDVRIP{}, err
	}

	if err := readTbl("RTSP", func(t map[string]any) {
		out.RTSPPort = anyInt(t["Port"])
		if _, ok := t["Enable"]; ok {
			out.RTSPEnable = nvrsysBool(t["Enable"])
		} else if out.RTSPPort > 0 {
			out.RTSPEnable = true
		}
	}); err != nil {
		return NetworkAdvancedDVRIP{}, err
	}

	if err := readTbl("Network", func(t map[string]any) {
		ifaceName, ifaceObj := nvrsysSelectDefaultIface(t)
		out.DefaultInterface = ifaceName
		if ifaceObj != nil {
			out.MTU = anyInt(ifaceObj["MTU"])
		}
	}); err != nil {
		return NetworkAdvancedDVRIP{}, err
	}

	if err := readTbl("UPnP", func(t map[string]any) {
		out.UPnPEnable = nvrsysBool(t["Enable"])
	}); err != nil {
		return NetworkAdvancedDVRIP{}, err
	}

	// Best-effort live UPnP status via netApp.getUPnPStatus (fallback UPnPPortmap.getUPnPStatus).
	if err := c.nvrsysFetchUPnPStatus(ctx, &out); err != nil {
		return NetworkAdvancedDVRIP{}, err
	}

	if okCount == 0 {
		if out.AuthorityLimited {
			return out, nil
		}
		return NetworkAdvancedDVRIP{}, firstErr
	}
	return out, nil
}

func (c *Client) nvrsysFetchUPnPStatus(ctx context.Context, out *NetworkAdvancedDVRIP) error {
	for _, method := range []string{"netApp.getUPnPStatus", "UPnPPortmap.getUPnPStatus"} {
		if err := nvrsysCheckClientCtx(c, ctx); err != nil {
			return err
		}
		resp, err := c.Call(method, nil)
		if err != nil {
			return err
		}
		if !resp.ok() {
			if nvrsysIsAuthorityErr(resp) {
				out.AuthorityLimited = true
				return nil
			}
			continue
		}
		nvrsysParseUPnPStatusParams(resp.Params, out)
		return nil
	}
	return nil
}

func nvrsysParseUPnPStatusParams(raw json.RawMessage, out *NetworkAdvancedDVRIP) {
	if len(raw) == 0 {
		return
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil || root == nil {
		return
	}
	node := root
	if nested, ok := root["status"].(map[string]any); ok {
		node = nested
	} else if nested, ok := root["Status"].(map[string]any); ok {
		node = nested
	}

	for _, k := range []string{"working", "Working", "enable", "Enable"} {
		if v, ok := node[k]; ok {
			out.UPnPWorking = nvrsysBool(v)
			break
		}
	}
	if s := strings.TrimSpace(nvrsysStr(node["status"])); s != "" {
		low := strings.ToLower(s)
		if low == "working" || low == "ok" || low == "success" || low == "connected" {
			out.UPnPWorking = true
		}
	}
	for _, k := range []string{"innerIP", "InnerIP", "internalIP", "InternalIP"} {
		if s := strings.TrimSpace(nvrsysStr(node[k])); s != "" {
			out.UPnPInnerIP = s
			break
		}
	}
	for _, k := range []string{"outerIP", "OuterIP", "externalIP", "ExternalIP"} {
		if s := strings.TrimSpace(nvrsysStr(node[k])); s != "" {
			out.UPnPOuterIP = s
			break
		}
	}

	var list []any
	for _, k := range []string{"portMap", "PortMap", "MapTable", "mapTable", "list", "List"} {
		if arr, ok := node[k].([]any); ok {
			list = arr
			break
		}
	}
	if len(list) == 0 {
		return
	}
	mappings := make([]UPnPPortMapping, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		pm := UPnPPortMapping{
			ServiceName: nvrsysFirstStr(m, "ServiceName", "serviceName", "Name", "name"),
			Protocol:    nvrsysFirstStr(m, "Protocol", "protocol"),
			InnerPort:   nvrsysFirstPosInt(m, "InnerPort", "innerPort", "InternalPort", "internalPort"),
			OuterPort:   nvrsysFirstPosInt(m, "OuterPort", "outerPort", "ExternalPort", "externalPort"),
			Status:      nvrsysFirstStr(m, "Status", "status"),
		}
		mappings = append(mappings, pm)
	}
	out.UPnPMappings = mappings
}

func nvrsysFirstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(nvrsysStr(m[k])); s != "" {
			return s
		}
	}
	return ""
}

func nvrsysFirstPosInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if n := anyInt(m[k]); n > 0 {
			return n
		}
	}
	return 0
}

// SetNetworkAdvancedDVRIP validates and writes requested service port, MTU, and
// UPnP updates using lossless GET-modify-SET on each affected config table,
// then reads back the updated state.
func (c *Client) SetNetworkAdvancedDVRIP(ctx context.Context, upd NetworkAdvancedDVRIPUpdate) (NetworkAdvancedDVRIP, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return NetworkAdvancedDVRIP{}, err
	}
	if upd.TCPPort != nil {
		if err := nvrsysValidatePort("TCPPort", *upd.TCPPort); err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
	}
	if upd.WebPort != nil {
		if err := nvrsysValidatePort("WebPort", *upd.WebPort); err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
	}
	if upd.HTTPSPort != nil {
		if err := nvrsysValidatePort("HTTPSPort", *upd.HTTPSPort); err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
	}
	if upd.RTSPPort != nil {
		if err := nvrsysValidatePort("RTSPPort", *upd.RTSPPort); err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
	}
	if upd.MTU != nil && (*upd.MTU < 576 || *upd.MTU > 9000) {
		return NetworkAdvancedDVRIP{}, fmt.Errorf("dahua: invalid MTU %d (must be 576..9000)", *upd.MTU)
	}

	portChanged := false

	if upd.TCPPort != nil {
		tbl, _, err := nvrsysGetObjectTable(c, ctx, "DVRIP")
		if err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
		if anyInt(tbl["TCPPort"]) != *upd.TCPPort {
			portChanged = true
		}
		tbl["TCPPort"] = *upd.TCPPort
		if err := nvrsysSetObjectTable(c, ctx, "DVRIP", tbl); err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
	}

	if upd.WebPort != nil || upd.WebEnable != nil {
		tbl, _, err := nvrsysGetObjectTable(c, ctx, "Web")
		if err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
		if upd.WebPort != nil {
			if anyInt(tbl["Port"]) != *upd.WebPort {
				portChanged = true
			}
			tbl["Port"] = *upd.WebPort
		}
		if upd.WebEnable != nil {
			tbl["Enable"] = *upd.WebEnable
		}
		if err := nvrsysSetObjectTable(c, ctx, "Web", tbl); err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
	}

	if upd.HTTPSPort != nil || upd.HTTPSEnable != nil {
		tbl, _, err := nvrsysGetObjectTable(c, ctx, "Https")
		if err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
		if upd.HTTPSPort != nil {
			if anyInt(tbl["Port"]) != *upd.HTTPSPort {
				portChanged = true
			}
			tbl["Port"] = *upd.HTTPSPort
		}
		if upd.HTTPSEnable != nil {
			tbl["Enable"] = *upd.HTTPSEnable
		}
		if err := nvrsysSetObjectTable(c, ctx, "Https", tbl); err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
	}

	if upd.RTSPPort != nil || upd.RTSPEnable != nil {
		tbl, _, err := nvrsysGetObjectTable(c, ctx, "RTSP")
		if err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
		if upd.RTSPPort != nil {
			if anyInt(tbl["Port"]) != *upd.RTSPPort {
				portChanged = true
			}
			tbl["Port"] = *upd.RTSPPort
		}
		if upd.RTSPEnable != nil {
			tbl["Enable"] = *upd.RTSPEnable
		}
		if err := nvrsysSetObjectTable(c, ctx, "RTSP", tbl); err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
	}

	if upd.MTU != nil {
		tbl, _, err := nvrsysGetObjectTable(c, ctx, "Network")
		if err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
		_, ifaceObj := nvrsysSelectDefaultIface(tbl)
		if ifaceObj == nil {
			return NetworkAdvancedDVRIP{}, errors.New("dahua: Network table has no configurable interface")
		}
		ifaceObj["MTU"] = *upd.MTU
		if err := nvrsysSetObjectTable(c, ctx, "Network", tbl); err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
	}

	if upd.UPnPEnable != nil {
		tbl, _, err := nvrsysGetObjectTable(c, ctx, "UPnP")
		if err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
		tbl["Enable"] = *upd.UPnPEnable
		if err := nvrsysSetObjectTable(c, ctx, "UPnP", tbl); err != nil {
			return NetworkAdvancedDVRIP{}, err
		}
	}

	res, err := c.GetNetworkAdvancedDVRIP(ctx)
	if err != nil {
		return NetworkAdvancedDVRIP{}, err
	}
	res.RebootRecommended = portChanged
	return res, nil
}

// ============================================================================
// 3. Security & Hardening Services
// ============================================================================

// SecurityDVRIP captures device identity, login lockout policy, and network
// service hardening flags (ONVIF, CGI, SSH, Telnet, AccessFilter) over DVRIP.
// When queried by a non-admin account, tables rejected with code 285278249
// (Authority:check failure) degrade gracefully into DeniedTables with
// AuthorityLimited=true instead of failing the whole snapshot.
type SecurityDVRIP struct {
	MachineName        string   `json:"machineName"`
	LockLoginEnable    bool     `json:"lockLoginEnable"`
	LockLoginTimes     int      `json:"lockLoginTimes"`
	LoginFailLockTime  int      `json:"loginFailLockTime"`
	ONVIFEnable        bool     `json:"onvifEnable"`        // VSP_ONVIF.ServiceStart
	CGIEnable          bool     `json:"cgiEnable"`          // VSP_CGI.ServiceStart
	SSHEnable          bool     `json:"sshEnable"`          // SSHD.Enable
	TelnetEnable       bool     `json:"telnetEnable"`       // Telnet.Enable
	AccessFilterEnable bool     `json:"accessFilterEnable"` // AccessFilter.Enable
	AccessFilterType   string   `json:"accessFilterType,omitempty"`
	AuthorityLimited   bool     `json:"authorityLimited,omitempty"`
	DeniedTables       []string `json:"deniedTables,omitempty"`
}

// SecurityDVRIPUpdate carries partial updates for SetSecurityDVRIP.
type SecurityDVRIPUpdate struct {
	MachineName        *string `json:"machineName,omitempty"`
	LockLoginEnable    *bool   `json:"lockLoginEnable,omitempty"`
	LockLoginTimes     *int    `json:"lockLoginTimes,omitempty"`
	LoginFailLockTime  *int    `json:"loginFailLockTime,omitempty"`
	ONVIFEnable        *bool   `json:"onvifEnable,omitempty"`
	CGIEnable          *bool   `json:"cgiEnable,omitempty"`
	SSHEnable          *bool   `json:"sshEnable,omitempty"`
	TelnetEnable       *bool   `json:"telnetEnable,omitempty"`
	AccessFilterEnable *bool   `json:"accessFilterEnable,omitempty"`
}

// GetSecurityDVRIP reads General, VSP_ONVIF, VSP_CGI, SSHD, Telnet, and
// AccessFilter over DVRIP, tolerating 285278249 (Authority:check failure) on
// non-admin sessions.
func (c *Client) GetSecurityDVRIP(ctx context.Context) (SecurityDVRIP, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return SecurityDVRIP{}, err
	}

	var out SecurityDVRIP
	var firstErr error
	var okCount int

	readSecTbl := func(name string, fn func(map[string]any)) error {
		tbl, resp, err := nvrsysGetObjectTable(c, ctx, name)
		if err != nil {
			if len(resp.Result) == 0 && len(resp.Error) == 0 {
				return err // transport or ctx error
			}
			if nvrsysIsAuthorityErr(resp) {
				out.AuthorityLimited = true
				out.DeniedTables = append(out.DeniedTables, name)
				return nil
			}
			if firstErr == nil {
				firstErr = err
			}
			return nil
		}
		okCount++
		fn(tbl)
		return nil
	}

	if err := readSecTbl("General", func(t map[string]any) {
		out.MachineName = nvrsysStr(t["MachineName"])
		out.LockLoginEnable = nvrsysBool(t["LockLoginEnable"])
		out.LockLoginTimes = anyInt(t["LockLoginTimes"])
		out.LoginFailLockTime = anyInt(t["LoginFailLockTime"])
	}); err != nil {
		return SecurityDVRIP{}, err
	}

	if err := readSecTbl("VSP_ONVIF", func(t map[string]any) {
		out.ONVIFEnable = nvrsysBool(t["ServiceStart"])
	}); err != nil {
		return SecurityDVRIP{}, err
	}

	if err := readSecTbl("VSP_CGI", func(t map[string]any) {
		out.CGIEnable = nvrsysBool(t["ServiceStart"])
	}); err != nil {
		return SecurityDVRIP{}, err
	}

	if err := readSecTbl("SSHD", func(t map[string]any) {
		out.SSHEnable = nvrsysBool(t["Enable"])
	}); err != nil {
		return SecurityDVRIP{}, err
	}

	if err := readSecTbl("Telnet", func(t map[string]any) {
		out.TelnetEnable = nvrsysBool(t["Enable"])
	}); err != nil {
		return SecurityDVRIP{}, err
	}

	if err := readSecTbl("AccessFilter", func(t map[string]any) {
		out.AccessFilterEnable = nvrsysBool(t["Enable"])
		out.AccessFilterType = strings.TrimSpace(nvrsysStr(t["Type"]))
	}); err != nil {
		return SecurityDVRIP{}, err
	}

	if okCount == 0 && !out.AuthorityLimited {
		return SecurityDVRIP{}, firstErr
	}
	return out, nil
}

// SetSecurityDVRIP applies lossless GET-modify-SET updates to each touched
// security table and returns the read-back SecurityDVRIP state. Write
// rejections due to insufficient authority return a wrapped
// ErrDVRIPAuthorityDenied error.
func (c *Client) SetSecurityDVRIP(ctx context.Context, upd SecurityDVRIPUpdate) (SecurityDVRIP, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return SecurityDVRIP{}, err
	}
	if upd.LockLoginTimes != nil && (*upd.LockLoginTimes < 1 || *upd.LockLoginTimes > 100) {
		return SecurityDVRIP{}, fmt.Errorf("dahua: invalid LockLoginTimes %d (must be 1..100)", *upd.LockLoginTimes)
	}
	if upd.LoginFailLockTime != nil && (*upd.LoginFailLockTime < 10 || *upd.LoginFailLockTime > 86400) {
		return SecurityDVRIP{}, fmt.Errorf("dahua: invalid LoginFailLockTime %d (must be 10..86400 seconds)", *upd.LoginFailLockTime)
	}

	if upd.MachineName != nil || upd.LockLoginEnable != nil || upd.LockLoginTimes != nil || upd.LoginFailLockTime != nil {
		tbl, _, err := nvrsysGetObjectTable(c, ctx, "General")
		if err != nil {
			return SecurityDVRIP{}, err
		}
		if upd.MachineName != nil {
			tbl["MachineName"] = *upd.MachineName
		}
		if upd.LockLoginEnable != nil {
			tbl["LockLoginEnable"] = *upd.LockLoginEnable
		}
		if upd.LockLoginTimes != nil {
			tbl["LockLoginTimes"] = *upd.LockLoginTimes
		}
		if upd.LoginFailLockTime != nil {
			tbl["LoginFailLockTime"] = *upd.LoginFailLockTime
		}
		if err := nvrsysSetObjectTable(c, ctx, "General", tbl); err != nil {
			return SecurityDVRIP{}, err
		}
	}

	writeToggle := func(tableName, field string, val *bool) error {
		if val == nil {
			return nil
		}
		tbl, _, err := nvrsysGetObjectTable(c, ctx, tableName)
		if err != nil {
			return err
		}
		tbl[field] = *val
		return nvrsysSetObjectTable(c, ctx, tableName, tbl)
	}

	if err := writeToggle("VSP_ONVIF", "ServiceStart", upd.ONVIFEnable); err != nil {
		return SecurityDVRIP{}, err
	}
	if err := writeToggle("VSP_CGI", "ServiceStart", upd.CGIEnable); err != nil {
		return SecurityDVRIP{}, err
	}
	if err := writeToggle("SSHD", "Enable", upd.SSHEnable); err != nil {
		return SecurityDVRIP{}, err
	}
	if err := writeToggle("Telnet", "Enable", upd.TelnetEnable); err != nil {
		return SecurityDVRIP{}, err
	}
	if err := writeToggle("AccessFilter", "Enable", upd.AccessFilterEnable); err != nil {
		return SecurityDVRIP{}, err
	}

	return c.GetSecurityDVRIP(ctx)
}

// ============================================================================
// 4. System Telemetry (CPU%, RAM Free/Total MB, Processor, hasRTC)
// ============================================================================

// SystemTelemetryDVRIP holds live device CPU, memory, and hardware/SoC
// telemetry gathered via magicBox.getCPUUsage, magicBox.getMemoryInfo, and
// magicBox.getSystemInfoNew (with magicBox.getSystemInfo fallback).
type SystemTelemetryDVRIP struct {
	CPUUsagePercent  int    `json:"cpuUsagePercent"`
	HasCPUUsage      bool   `json:"hasCpuUsage"`
	MemoryTotalMB    int64  `json:"memoryTotalMB"`
	MemoryFreeMB     int64  `json:"memoryFreeMB"`
	MemoryUsedMB     int64  `json:"memoryUsedMB"`
	MemoryTotalBytes int64  `json:"memoryTotalBytes,omitempty"`
	MemoryFreeBytes  int64  `json:"memoryFreeBytes,omitempty"`
	HasMemoryInfo    bool   `json:"hasMemoryInfo"`
	Processor        string `json:"processor,omitempty"`
	DeviceType       string `json:"deviceType,omitempty"`
	HardwareVersion  string `json:"hardwareVersion,omitempty"`
	SerialNumber     string `json:"serialNumber,omitempty"`
	HasRTC           bool   `json:"hasRTC"`
	AuthorityLimited bool   `json:"authorityLimited,omitempty"`
}

// GetSystemTelemetry queries magicBox.getCPUUsage, magicBox.getMemoryInfo, and
// magicBox.getSystemInfoNew (falling back to magicBox.getSystemInfo) over DVRIP.
func (c *Client) GetSystemTelemetry(ctx context.Context) (SystemTelemetryDVRIP, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return SystemTelemetryDVRIP{}, err
	}

	var out SystemTelemetryDVRIP
	var firstErr error
	var okCount int

	// 1. CPU usage
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return SystemTelemetryDVRIP{}, err
	}
	if resp, err := c.Call("magicBox.getCPUUsage", nil); err != nil {
		return SystemTelemetryDVRIP{}, err
	} else if resp.ok() {
		if pct, ok := nvrsysParseCPUUsageResp(resp); ok {
			out.CPUUsagePercent = pct
			out.HasCPUUsage = true
			okCount++
		}
	} else {
		if nvrsysIsAuthorityErr(resp) {
			out.AuthorityLimited = true
		}
		firstErr = nvrsysWrapRPCErr("magicBox.getCPUUsage", resp)
	}

	// 2. Memory info
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return SystemTelemetryDVRIP{}, err
	}
	if resp, err := c.Call("magicBox.getMemoryInfo", nil); err != nil {
		return SystemTelemetryDVRIP{}, err
	} else if resp.ok() {
		if nvrsysParseMemoryInfoResp(resp.Params, &out) {
			out.HasMemoryInfo = true
			okCount++
		}
	} else {
		if nvrsysIsAuthorityErr(resp) {
			out.AuthorityLimited = true
		}
		if firstErr == nil {
			firstErr = nvrsysWrapRPCErr("magicBox.getMemoryInfo", resp)
		}
	}

	// 3. System info (try getSystemInfoNew, fall back to getSystemInfo)
	sysOK := false
	for _, method := range []string{"magicBox.getSystemInfoNew", "magicBox.getSystemInfo"} {
		if err := nvrsysCheckClientCtx(c, ctx); err != nil {
			return SystemTelemetryDVRIP{}, err
		}
		resp, err := c.Call(method, nil)
		if err != nil {
			return SystemTelemetryDVRIP{}, err
		}
		if resp.ok() {
			nvrsysParseSystemInfoResp(resp.Params, &out)
			sysOK = true
			okCount++
			break
		}
		if nvrsysIsAuthorityErr(resp) {
			out.AuthorityLimited = true
			break
		}
		if firstErr == nil {
			firstErr = nvrsysWrapRPCErr(method, resp)
		}
	}
	_ = sysOK

	if okCount == 0 {
		if out.AuthorityLimited {
			return out, nil
		}
		return SystemTelemetryDVRIP{}, firstErr
	}
	return out, nil
}

func nvrsysParseCPUUsageResp(resp rpcResp) (int, bool) {
	var params map[string]any
	if len(resp.Params) > 0 && json.Unmarshal(resp.Params, &params) == nil && params != nil {
		for _, k := range []string{"usage", "Usage", "cpuUsage", "CPUUsage", "cpu", "CPU", "percent", "Percent"} {
			if v, ok := params[k]; ok {
				pct := int(nvrsysInt64(v))
				if pct < 0 {
					pct = 0
				}
				if pct > 100 {
					pct = 100
				}
				return pct, true
			}
		}
	}
	var direct any
	if len(resp.Result) > 0 && json.Unmarshal(resp.Result, &direct) == nil {
		switch direct.(type) {
		case float64, int, int64, json.Number, string:
			pct := int(nvrsysInt64(direct))
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			return pct, true
		}
	}
	return 0, false
}

func nvrsysParseMemoryInfoResp(raw json.RawMessage, out *SystemTelemetryDVRIP) bool {
	var params map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &params) != nil || params == nil {
		return false
	}
	var rawTotal, rawFree int64
	var hasTotal, hasFree bool
	for _, k := range []string{"total", "Total", "totalMemory", "TotalMemory"} {
		if v, ok := params[k]; ok {
			rawTotal = nvrsysInt64(v)
			hasTotal = true
			break
		}
	}
	for _, k := range []string{"free", "Free", "freeMemory", "FreeMemory"} {
		if v, ok := params[k]; ok {
			rawFree = nvrsysInt64(v)
			hasFree = true
			break
		}
	}
	if !hasTotal && !hasFree {
		return false
	}
	// Dahua returns bytes (e.g. 580911104 for 554 MB). Older variants may report
	// KiB (e.g. 567296 for 554 MB). Any Linux IPC/NVR has >=16 MiB RAM, so values
	// below 16 MiB (16*1024*1024) but >= 16384 are normalized from KiB.
	const minBytesThreshold = 16 * 1024 * 1024
	const minKiBThreshold = 16 * 1024
	switch {
	case rawTotal >= minBytesThreshold || rawFree >= minBytesThreshold:
		out.MemoryTotalBytes = rawTotal
		out.MemoryFreeBytes = rawFree
		out.MemoryTotalMB = rawTotal / (1024 * 1024)
		out.MemoryFreeMB = rawFree / (1024 * 1024)
	case rawTotal >= minKiBThreshold || rawFree >= minKiBThreshold:
		out.MemoryTotalBytes = rawTotal * 1024
		out.MemoryFreeBytes = rawFree * 1024
		out.MemoryTotalMB = rawTotal / 1024
		out.MemoryFreeMB = rawFree / 1024
	default:
		// Already in MB (or tiny mock value)
		out.MemoryTotalMB = rawTotal
		out.MemoryFreeMB = rawFree
	}
	if out.MemoryTotalMB >= out.MemoryFreeMB {
		out.MemoryUsedMB = out.MemoryTotalMB - out.MemoryFreeMB
	}
	return true
}

func nvrsysParseSystemInfoResp(raw json.RawMessage, out *SystemTelemetryDVRIP) {
	var params map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &params) != nil || params == nil {
		return
	}
	node := params
	if nested, ok := params["info"].(map[string]any); ok {
		node = nested
	}
	out.Processor = nvrsysFirstStr(node, "processor", "Processor", "cpuType", "CPUType")
	out.DeviceType = nvrsysFirstStr(node, "deviceType", "DeviceType")
	out.HardwareVersion = nvrsysFirstStr(node, "hardwareVersion", "HardwareVersion")
	out.SerialNumber = nvrsysFirstStr(node, "serialNumber", "SerialNumber", "serialNo", "SerialNo")
	for _, k := range []string{"hasRTC", "HasRTC", "hasRtc"} {
		if v, ok := node[k]; ok {
			out.HasRTC = nvrsysBool(v)
			break
		}
	}
}
