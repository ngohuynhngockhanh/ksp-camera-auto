package dahua

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strings"
)

// NVRChannelCountInfo describes the NVR/XVR video input channel capacity
// returned by LogicDeviceManager.getVideoInputChannels.
type NVRChannelCountInfo struct {
	CurLocal  int `json:"curLocal"`
	CurRemote int `json:"curRemote"`
	MaxTotal  int `json:"maxTotal"`
}

// NVRChannelState is the live per-channel diagnostic view of an NVR/XVR
// channel, merging LogicDeviceManager.getCameraAll,
// LogicDeviceManager.getCameraState, and
// LogicDeviceManager.getVideoInputChannels.
//
// Security invariant: NVRChannelState intentionally omits any password field
// so remote camera credentials can never leak through JSON or logs.
type NVRChannelState struct {
	Channel            int    `json:"channel"`
	DeviceID           string `json:"deviceId,omitempty"`
	Name               string `json:"name,omitempty"`
	Address            string `json:"address,omitempty"`
	Port               int    `json:"port,omitempty"`
	HttpPort           int    `json:"httpPort,omitempty"`
	RtspPort           int    `json:"rtspPort,omitempty"`
	ProtocolType       string `json:"protocolType,omitempty"`
	DeviceType         string `json:"deviceType,omitempty"`
	Vendor             string `json:"vendor,omitempty"`
	UserName           string `json:"userName,omitempty"`
	Enable             bool   `json:"enable"`
	PoE                bool   `json:"poe"`
	PoEPort            int    `json:"poePort,omitempty"`
	AudioInputChannels int    `json:"audioInputChannels,omitempty"`
	ConnectionState    string `json:"connectionState"` // "Connected" | "Disconnected" | "Unconfigured"
	CurLocal           int    `json:"curLocal"`
	CurRemote          int    `json:"curRemote"`
	MaxTotal           int    `json:"maxTotal"`
}

// NVRCameraSpec describes an IP camera slot to add or update on a Dahua/KBVision
// NVR via LogicDeviceManager.addCamera / setCamera (or RemoteDevice fallback).
type NVRCameraSpec struct {
	Channel       int    `json:"channel"`
	Address       string `json:"address"`
	Port          int    `json:"port,omitempty"`
	HttpPort      int    `json:"httpPort,omitempty"`
	RtspPort      int    `json:"rtspPort,omitempty"`
	ProtocolType  string `json:"protocolType,omitempty"` // "Private" | "ONVIF" | "RTSP"
	DeviceType    string `json:"deviceType,omitempty"`
	Vendor        string `json:"vendor,omitempty"`
	Name          string `json:"name,omitempty"`
	UserName      string `json:"userName,omitempty"`
	Password      string `json:"-"` // write-only secret; never serialized or logged
	RemoteChannel int    `json:"remoteChannel,omitempty"`
	Enable        bool   `json:"enable"`
}

// NVRDiscoveredDevice is one camera discovered on the NVR's LAN via
// deviceDiscovery.ipScan.
type NVRDiscoveredDevice struct {
	Address      string `json:"address"`
	Port         int    `json:"port,omitempty"`
	HttpPort     int    `json:"httpPort,omitempty"`
	RtspPort     int    `json:"rtspPort,omitempty"`
	MAC          string `json:"mac,omitempty"`
	DeviceType   string `json:"deviceType,omitempty"`
	Vendor       string `json:"vendor,omitempty"`
	SerialNo     string `json:"serialNo,omitempty"`
	ProtocolType string `json:"protocolType,omitempty"`
	Initialized  bool   `json:"initialized"`
}

// GetNVRChannelCount queries LogicDeviceManager.getVideoInputChannels for the
// NVR/XVR's local, remote, and max channel capacity.
func (c *Client) GetNVRChannelCount(ctx context.Context) (NVRChannelCountInfo, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return NVRChannelCountInfo{}, err
	}
	resp, err := c.Call("LogicDeviceManager.getVideoInputChannels", nil)
	if err != nil {
		return NVRChannelCountInfo{}, err
	}
	if !resp.ok() {
		return NVRChannelCountInfo{}, nvrsysWrapRPCErr("LogicDeviceManager.getVideoInputChannels", resp)
	}
	return nvrsysParseChannelCount(resp.Params), nil
}

func nvrsysParseChannelCount(raw json.RawMessage) NVRChannelCountInfo {
	var root map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &root) != nil || root == nil {
		return NVRChannelCountInfo{}
	}
	node := root
	if nested, ok := root["channelCountInfo"].(map[string]any); ok {
		node = nested
	} else if nested, ok := root["ChannelCountInfo"].(map[string]any); ok {
		node = nested
	}
	return NVRChannelCountInfo{
		CurLocal:  anyInt(node["CurLocal"]),
		CurRemote: anyInt(node["CurRemote"]),
		MaxTotal:  anyInt(node["MaxTotal"]),
	}
}

func nvrsysNormalizeConnState(raw string, hasAddress bool) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "connected", "online", "ok":
		return "Connected"
	case "disconnected", "offline", "disconnect", "error", "failed", "connecting":
		return "Disconnected"
	case "unconfigured", "empty", "noconfig", "none", "unconfig", "idle":
		return "Unconfigured"
	case "":
		if hasAddress {
			return "Disconnected"
		}
		return "Unconfigured"
	default:
		if strings.Contains(s, "unconfig") || strings.Contains(s, "empty") {
			return "Unconfigured"
		}
		if strings.Contains(s, "disconnect") || strings.Contains(s, "offline") {
			return "Disconnected"
		}
		if strings.Contains(s, "connect") {
			return "Connected"
		}
		if hasAddress {
			return "Disconnected"
		}
		return "Unconfigured"
	}
}

// GetNVRChannelsLive queries LogicDeviceManager.getCameraAll,
// LogicDeviceManager.getCameraState({"uniqueChannels":[-1]}), and
// LogicDeviceManager.getVideoInputChannels to assemble the full per-channel
// live diagnostic list sorted by Channel ascending. Passwords are NEVER
// returned.
func (c *Client) GetNVRChannelsLive(ctx context.Context) ([]NVRChannelState, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return nil, err
	}

	byCh := map[int]NVRChannelState{}
	gotCameras := false
	var firstErr error

	// 1. Fetch full camera metadata via LogicDeviceManager.getCameraAll.
	respAll, err := c.Call("LogicDeviceManager.getCameraAll", nil)
	if err != nil {
		return nil, err
	}
	if respAll.ok() {
		gotCameras = true
		for _, cam := range nvrsysParseCameraAll(respAll.Params) {
			byCh[cam.Channel] = cam
		}
	} else {
		firstErr = nvrsysWrapRPCErr("LogicDeviceManager.getCameraAll", respAll)
		// Fallback to RemoteDevice config table when LogicDeviceManager is unavailable
		// (unless rejected by authority check).
		if !nvrsysIsAuthorityErr(respAll) {
			if err := nvrsysCheckClientCtx(c, ctx); err != nil {
				return nil, err
			}
			if rdevs, rerr := c.GetRemoteDevices(); rerr == nil {
				gotCameras = true
				for _, rd := range rdevs {
					byCh[rd.Channel] = NVRChannelState{
						Channel:  rd.Channel,
						DeviceID: fmt.Sprintf("uuid:System_CONFIG_NETCAMERA_INFO_%d", rd.Channel),
						Name:     rd.Name,
						Address:  rd.Address,
						Port:     rd.Port,
						Enable:   rd.Enable,
					}
				}
			}
		}
	}

	// 2. Fetch live connection states via LogicDeviceManager.getCameraState.
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return nil, err
	}
	statesMap := map[int]string{}
	respState, err := c.Call("LogicDeviceManager.getCameraState", map[string]any{
		"uniqueChannels": []int{-1},
	})
	if err != nil {
		return nil, err
	}
	if respState.ok() {
		statesMap = nvrsysParseCameraStates(respState.Params)
		if !gotCameras && len(statesMap) > 0 {
			gotCameras = true
		}
	} else if firstErr == nil {
		firstErr = nvrsysWrapRPCErr("LogicDeviceManager.getCameraState", respState)
	}

	// 3. Fetch channel capacity summary via LogicDeviceManager.getVideoInputChannels.
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return nil, err
	}
	var countInfo NVRChannelCountInfo
	respCount, err := c.Call("LogicDeviceManager.getVideoInputChannels", nil)
	if err != nil {
		return nil, err
	}
	if respCount.ok() {
		countInfo = nvrsysParseChannelCount(respCount.Params)
	}

	if !gotCameras && firstErr != nil {
		return nil, firstErr
	}

	// Merge any channels that appeared only in getCameraState (e.g. Unconfigured slots).
	for ch, rawState := range statesMap {
		entry, exists := byCh[ch]
		if !exists {
			entry = NVRChannelState{Channel: ch}
		}
		entry.ConnectionState = nvrsysNormalizeConnState(rawState, entry.Address != "")
		byCh[ch] = entry
	}

	out := make([]NVRChannelState, 0, len(byCh))
	for ch, entry := range byCh {
		if entry.ConnectionState == "" {
			entry.ConnectionState = nvrsysNormalizeConnState("", entry.Address != "")
		}
		entry.Channel = ch
		entry.CurLocal = countInfo.CurLocal
		entry.CurRemote = countInfo.CurRemote
		entry.MaxTotal = countInfo.MaxTotal
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out, nil
}

func nvrsysParseCameraAll(raw json.RawMessage) []NVRChannelState {
	var root map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &root) != nil || root == nil {
		return nil
	}
	var list []any
	for _, k := range []string{"camera", "Camera", "cameras", "Cameras", "list", "List"} {
		if arr, ok := root[k].([]any); ok {
			list = arr
			break
		}
	}
	out := make([]NVRChannelState, 0, len(list))
	for idx, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ch := idx
		if v, exists := m["Channel"]; exists {
			ch = anyInt(v)
		} else if v, exists := m["UniqueChannel"]; exists {
			ch = anyInt(v)
		} else if v, exists := m["channel"]; exists {
			ch = anyInt(v)
		}

		st := NVRChannelState{
			Channel:  ch,
			DeviceID: strings.TrimSpace(nvrsysFirstStr(m, "DeviceID", "deviceID", "deviceId")),
			Name:     strings.TrimSpace(nvrsysFirstStr(m, "Name", "name")),
			Enable:   nvrsysBool(m["Enable"]),
		}

		devInfo, _ := m["DeviceInfo"].(map[string]any)
		if devInfo == nil {
			devInfo, _ = m["deviceInfo"].(map[string]any)
		}
		if devInfo != nil {
			st.Address = strings.TrimSpace(nvrsysFirstStr(devInfo, "Address", "address", "IP", "ip"))
			st.Port = nvrsysFirstPosInt(devInfo, "Port", "port", "TCPPort")
			st.HttpPort = nvrsysFirstPosInt(devInfo, "HttpPort", "httpPort", "HTTPPort")
			st.RtspPort = nvrsysFirstPosInt(devInfo, "RtspPort", "rtspPort", "RTSPPort")
			st.ProtocolType = strings.TrimSpace(nvrsysFirstStr(devInfo, "ProtocolType", "protocolType"))
			st.DeviceType = strings.TrimSpace(nvrsysFirstStr(devInfo, "DeviceType", "deviceType"))
			st.Vendor = strings.TrimSpace(nvrsysFirstStr(devInfo, "Vendor", "vendor"))
			st.UserName = strings.TrimSpace(nvrsysFirstStr(devInfo, "UserName", "userName", "User"))
			if st.Name == "" {
				st.Name = strings.TrimSpace(nvrsysFirstStr(devInfo, "Name", "name"))
			}
			if v, ok := devInfo["Enable"]; ok {
				st.Enable = nvrsysBool(v)
			}
			st.PoE = nvrsysBool(devInfo["PoE"])
			st.PoEPort = anyInt(devInfo["PoEPort"])
			st.AudioInputChannels = anyInt(devInfo["AudioInputChannels"])
			// Explicitly ignore devInfo["Password"] — never read or stored.
		}
		out = append(out, st)
	}
	return out
}

func nvrsysParseCameraStates(raw json.RawMessage) map[int]string {
	out := map[int]string{}
	var root map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &root) != nil || root == nil {
		return out
	}
	var list []any
	for _, k := range []string{"states", "States", "list", "List"} {
		if arr, ok := root[k].([]any); ok {
			list = arr
			break
		}
	}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		var ch int
		hasCh := false
		for _, k := range []string{"channel", "Channel", "uniqueChannel", "UniqueChannel"} {
			if v, exists := m[k]; exists {
				ch = anyInt(v)
				hasCh = true
				break
			}
		}
		if !hasCh {
			continue
		}
		state := nvrsysFirstStr(m, "connectionState", "ConnectionState", "state", "State")
		out[ch] = state
	}
	return out
}

func nvrsysNormalizeCameraSpec(spec NVRCameraSpec, requireAddress bool) (NVRCameraSpec, error) {
	if spec.Channel < 0 {
		return NVRCameraSpec{}, fmt.Errorf("dahua: invalid NVR channel %d (must be >= 0)", spec.Channel)
	}
	spec.Address = strings.TrimSpace(spec.Address)
	if requireAddress && !validIPv4(spec.Address) {
		return NVRCameraSpec{}, fmt.Errorf("dahua: invalid camera IPv4 address %q", spec.Address)
	}
	if spec.Address != "" && !validIPv4(spec.Address) {
		return NVRCameraSpec{}, fmt.Errorf("dahua: invalid camera IPv4 address %q", spec.Address)
	}
	if spec.Port != 0 {
		if err := nvrsysValidatePort("Port", spec.Port); err != nil {
			return NVRCameraSpec{}, err
		}
	}
	if spec.HttpPort != 0 {
		if err := nvrsysValidatePort("HttpPort", spec.HttpPort); err != nil {
			return NVRCameraSpec{}, err
		}
	}
	if spec.RtspPort != 0 {
		if err := nvrsysValidatePort("RtspPort", spec.RtspPort); err != nil {
			return NVRCameraSpec{}, err
		}
	}
	if spec.RemoteChannel < 0 {
		return NVRCameraSpec{}, fmt.Errorf("dahua: invalid remote channel %d", spec.RemoteChannel)
	}
	return spec, nil
}

func nvrsysBuildCameraPayload(spec NVRCameraSpec) map[string]any {
	port := spec.Port
	if port <= 0 {
		port = 37777
	}
	httpPort := spec.HttpPort
	if httpPort <= 0 {
		httpPort = 80
	}
	rtspPort := spec.RtspPort
	if rtspPort <= 0 {
		rtspPort = 554
	}
	proto := strings.TrimSpace(spec.ProtocolType)
	if proto == "" {
		proto = "Private"
	}
	vendor := strings.TrimSpace(spec.Vendor)
	if vendor == "" {
		vendor = "Dahua"
	}
	devInfo := map[string]any{
		"Address":      spec.Address,
		"Port":         port,
		"HttpPort":     httpPort,
		"RtspPort":     rtspPort,
		"ProtocolType": proto,
		"Vendor":       vendor,
		"Enable":       spec.Enable,
	}
	if spec.DeviceType != "" {
		devInfo["DeviceType"] = spec.DeviceType
	}
	if spec.Name != "" {
		devInfo["Name"] = spec.Name
	}
	if spec.UserName != "" {
		devInfo["UserName"] = spec.UserName
	}
	if spec.Password != "" {
		devInfo["Password"] = spec.Password
	}

	return map[string]any{
		"Channel":       spec.Channel,
		"UniqueChannel": spec.Channel,
		"DeviceID":      fmt.Sprintf("uuid:System_CONFIG_NETCAMERA_INFO_%d", spec.Channel),
		"Enable":        spec.Enable,
		"DeviceInfo":    devInfo,
		"VideoInputs": []map[string]any{
			{
				"Channel": spec.RemoteChannel,
				"Enable":  spec.Enable,
			},
		},
	}
}

func nvrsysWriteRemoteDeviceFallback(c *Client, ctx context.Context, ch int, spec NVRCameraSpec, mergeExisting bool) error {
	table, _, err := nvrsysGetObjectTable(c, ctx, "RemoteDevice")
	if err != nil {
		return err
	}
	key := fmt.Sprintf("uuid:System_CONFIG_NETCAMERA_INFO_%d", ch)
	// Reuse existing key casing/prefix if one already maps to this channel.
	for k := range table {
		if channelFromRemoteKey(k) == ch {
			key = k
			break
		}
	}

	entry := map[string]any{}
	if mergeExisting {
		if existing, ok := table[key].(map[string]any); ok {
			for k, v := range existing {
				entry[k] = v
			}
		}
	}

	if spec.Address != "" {
		entry["Address"] = spec.Address
	}
	if spec.Port > 0 {
		entry["Port"] = spec.Port
	} else if _, exists := entry["Port"]; !exists {
		entry["Port"] = 37777
	}
	if spec.HttpPort > 0 {
		entry["HttpPort"] = spec.HttpPort
	} else if _, exists := entry["HttpPort"]; !exists {
		entry["HttpPort"] = 80
	}
	if spec.RtspPort > 0 {
		entry["RtspPort"] = spec.RtspPort
	} else if _, exists := entry["RtspPort"]; !exists {
		entry["RtspPort"] = 554
	}
	if spec.ProtocolType != "" {
		entry["ProtocolType"] = spec.ProtocolType
	} else if _, exists := entry["ProtocolType"]; !exists {
		entry["ProtocolType"] = "Private"
	}
	if spec.Vendor != "" {
		entry["Vendor"] = spec.Vendor
	}
	if spec.Name != "" {
		entry["Name"] = spec.Name
	}
	if spec.UserName != "" {
		entry["UserName"] = spec.UserName
	}
	if spec.Password != "" {
		entry["Password"] = spec.Password
	}
	entry["Enable"] = spec.Enable
	table[key] = entry
	return nvrsysSetObjectTable(c, ctx, "RemoteDevice", table)
}

// AddNVRCamera adds an IP camera to an NVR channel using
// LogicDeviceManager.addCamera, falling back to configManager RemoteDevice on
// non-authority failure.
func (c *Client) AddNVRCamera(ctx context.Context, spec NVRCameraSpec) error {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return err
	}
	norm, err := nvrsysNormalizeCameraSpec(spec, true)
	if err != nil {
		return err
	}
	camObj := nvrsysBuildCameraPayload(norm)
	resp, err := c.Call("LogicDeviceManager.addCamera", map[string]any{
		"cameras": []any{camObj},
	})
	if err != nil {
		return err
	}
	if resp.ok() {
		return nil
	}
	if nvrsysIsAuthorityErr(resp) {
		return nvrsysWrapRPCErr("LogicDeviceManager.addCamera", resp)
	}
	if fbErr := nvrsysWriteRemoteDeviceFallback(c, ctx, norm.Channel, norm, false); fbErr != nil {
		return fmt.Errorf("LogicDeviceManager.addCamera failed (%s); RemoteDevice fallback: %w", respErr(resp), fbErr)
	}
	return nil
}

// UpdateNVRCamera updates an existing IP camera on NVR channel ch via
// LogicDeviceManager.setCamera, falling back to configManager RemoteDevice
// lossless RMW on non-authority failure. If spec.Password is empty, the device's
// existing credential is preserved.
func (c *Client) UpdateNVRCamera(ctx context.Context, ch int, spec NVRCameraSpec) error {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return err
	}
	spec.Channel = ch
	norm, err := nvrsysNormalizeCameraSpec(spec, false)
	if err != nil {
		return err
	}

	// Best-effort merge with existing channel metadata so omitted fields are not clobbered.
	if respAll, rerr := c.Call("LogicDeviceManager.getCameraAll", nil); rerr == nil && respAll.ok() {
		for _, existing := range nvrsysParseCameraAll(respAll.Params) {
			if existing.Channel != ch {
				continue
			}
			if norm.Address == "" {
				norm.Address = existing.Address
			}
			if norm.Port == 0 {
				norm.Port = existing.Port
			}
			if norm.HttpPort == 0 {
				norm.HttpPort = existing.HttpPort
			}
			if norm.RtspPort == 0 {
				norm.RtspPort = existing.RtspPort
			}
			if norm.ProtocolType == "" {
				norm.ProtocolType = existing.ProtocolType
			}
			if norm.DeviceType == "" {
				norm.DeviceType = existing.DeviceType
			}
			if norm.Vendor == "" {
				norm.Vendor = existing.Vendor
			}
			if norm.Name == "" {
				norm.Name = existing.Name
			}
			if norm.UserName == "" {
				norm.UserName = existing.UserName
			}
			break
		}
	}

	camObj := nvrsysBuildCameraPayload(norm)
	resp, err := c.Call("LogicDeviceManager.setCamera", map[string]any{
		"cameras": []any{camObj},
	})
	if err != nil {
		return err
	}
	if resp.ok() {
		return nil
	}
	if nvrsysIsAuthorityErr(resp) {
		return nvrsysWrapRPCErr("LogicDeviceManager.setCamera", resp)
	}
	if fbErr := nvrsysWriteRemoteDeviceFallback(c, ctx, ch, norm, true); fbErr != nil {
		return fmt.Errorf("LogicDeviceManager.setCamera failed (%s); RemoteDevice fallback: %w", respErr(resp), fbErr)
	}
	return nil
}

// DeleteNVRCamera removes the IP camera bound to 0-based NVR channel ch via
// LogicDeviceManager.deleteCameraByGroup, falling back to removing the slot
// from configManager RemoteDevice on non-authority failure.
func (c *Client) DeleteNVRCamera(ctx context.Context, ch int) error {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return err
	}
	if ch < 0 {
		return fmt.Errorf("dahua: invalid NVR channel %d (must be >= 0)", ch)
	}
	resp, err := c.Call("LogicDeviceManager.deleteCameraByGroup", map[string]any{
		"uniqueChannels": []int{ch},
	})
	if err != nil {
		return err
	}
	if resp.ok() {
		return nil
	}
	if nvrsysIsAuthorityErr(resp) {
		return nvrsysWrapRPCErr("LogicDeviceManager.deleteCameraByGroup", resp)
	}

	table, _, fbErr := nvrsysGetObjectTable(c, ctx, "RemoteDevice")
	if fbErr != nil {
		return fmt.Errorf("LogicDeviceManager.deleteCameraByGroup failed (%s); RemoteDevice fallback: %w", respErr(resp), fbErr)
	}
	for k := range table {
		if channelFromRemoteKey(k) == ch {
			delete(table, k)
		}
	}
	if fbErr := nvrsysSetObjectTable(c, ctx, "RemoteDevice", table); fbErr != nil {
		return fmt.Errorf("LogicDeviceManager.deleteCameraByGroup failed (%s); RemoteDevice fallback: %w", respErr(resp), fbErr)
	}
	return nil
}

// ScanNVRNetwork discovers IP cameras reachable from the NVR over LAN using
// deviceDiscovery.ipScan. When the NVR's default Network interface has an IPv4
// address, it scans that /24 subnet; otherwise it invokes ipScan with default
// parameters.
func (c *Client) ScanNVRNetwork(ctx context.Context) ([]NVRDiscoveredDevice, error) {
	ipBegin, ipEnd := "", ""
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return nil, err
	}
	if tbl, _, err := nvrsysGetObjectTable(c, ctx, "Network"); err == nil {
		_, ifaceObj := nvrsysSelectDefaultIface(tbl)
		if ifaceObj != nil {
			if ip := net.ParseIP(strings.TrimSpace(nvrsysStr(ifaceObj["IPAddress"]))).To4(); ip != nil {
				ipBegin = fmt.Sprintf("%d.%d.%d.1", ip[0], ip[1], ip[2])
				ipEnd = fmt.Sprintf("%d.%d.%d.254", ip[0], ip[1], ip[2])
			}
		}
	}
	return c.ScanNVRNetworkRange(ctx, ipBegin, ipEnd, 5)
}

// ScanNVRNetworkRange triggers deviceDiscovery.ipScan for an explicit IPv4
// range (or default range when ipBegin/ipEnd are empty). It tries the
// object-oriented deviceDiscovery.factory.instance lifecycle first (always
// destroying the instance) and falls back to direct deviceDiscovery.ipScan.
func (c *Client) ScanNVRNetworkRange(ctx context.Context, ipBegin, ipEnd string, timeoutSec int) ([]NVRDiscoveredDevice, error) {
	if err := nvrsysCheckClientCtx(c, ctx); err != nil {
		return nil, err
	}
	ipBegin = strings.TrimSpace(ipBegin)
	ipEnd = strings.TrimSpace(ipEnd)
	if (ipBegin != "" || ipEnd != "") && (!validIPv4(ipBegin) || !validIPv4(ipEnd)) {
		return nil, fmt.Errorf("dahua: invalid scan IP range %q..%q", ipBegin, ipEnd)
	}
	if timeoutSec <= 0 {
		timeoutSec = 5
	}

	params := map[string]any{"timeout": timeoutSec}
	if ipBegin != "" && ipEnd != "" {
		params["ipBegin"] = ipBegin
		params["ipEnd"] = ipEnd
	}

	// Prefer factory instance lifecycle (verified on Dahua NVRs), always destroying.
	var resp rpcResp
	var err error
	usedFactory := false

	instResp, instErr := c.Call("deviceDiscovery.factory.instance", nil)
	if instErr != nil {
		return nil, instErr
	}
	var objID int64
	if instResp.ok() {
		_ = json.Unmarshal(instResp.Result, &objID)
	}
	if objID != 0 {
		usedFactory = true
		defer func() {
			_, _ = c.CallObject("deviceDiscovery.destroy", objID, nil)
		}()
		if err := nvrsysCheckClientCtx(c, ctx); err != nil {
			return nil, err
		}
		resp, err = c.CallObject("deviceDiscovery.ipScan", objID, params)
	} else {
		if nvrsysIsAuthorityErr(instResp) {
			return nil, nvrsysWrapRPCErr("deviceDiscovery.factory.instance", instResp)
		}
		if err := nvrsysCheckClientCtx(c, ctx); err != nil {
			return nil, err
		}
		resp, err = c.Call("deviceDiscovery.ipScan", params)
	}
	if err != nil {
		return nil, err
	}
	if !resp.ok() {
		if usedFactory && !nvrsysIsAuthorityErr(resp) {
			// Some firmware exposes ipScan directly without object scoping.
			if err := nvrsysCheckClientCtx(c, ctx); err != nil {
				return nil, err
			}
			resp2, err2 := c.Call("deviceDiscovery.ipScan", params)
			if err2 != nil {
				return nil, err2
			}
			if resp2.ok() {
				return nvrsysParseDiscoveredDevices(resp2.Params), nil
			}
		}
		return nil, nvrsysWrapRPCErr("deviceDiscovery.ipScan", resp)
	}
	return nvrsysParseDiscoveredDevices(resp.Params), nil
}

func nvrsysParseDiscoveredDevices(raw json.RawMessage) []NVRDiscoveredDevice {
	var root map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &root) != nil || root == nil {
		return []NVRDiscoveredDevice{}
	}
	var list []any
	for _, k := range []string{"devices", "Devices", "deviceList", "DeviceList", "list", "List", "infos", "Infos", "info", "Info"} {
		if arr, ok := root[k].([]any); ok {
			list = arr
			break
		}
	}
	out := make([]NVRDiscoveredDevice, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		addr := nvrsysFirstStr(m, "Address", "address", "IP", "ip", "IPAddress", "ipAddress")
		if addr == "" {
			if ipv4, ok := m["IPv4Address"].(map[string]any); ok {
				addr = nvrsysFirstStr(ipv4, "IPAddress", "ipAddress", "Address", "address")
			}
		}
		dev := NVRDiscoveredDevice{
			Address:      addr,
			Port:         nvrsysFirstPosInt(m, "Port", "port", "TCPPort", "tcpPort"),
			HttpPort:     nvrsysFirstPosInt(m, "HttpPort", "httpPort", "HTTPPort"),
			RtspPort:     nvrsysFirstPosInt(m, "RtspPort", "rtspPort", "RTSPPort"),
			MAC:          nvrsysFirstStr(m, "Mac", "MAC", "mac", "PhysicalAddress"),
			DeviceType:   nvrsysFirstStr(m, "DeviceType", "deviceType", "Model", "model"),
			Vendor:       nvrsysFirstStr(m, "Vendor", "vendor", "Manufacturer", "manufacturer"),
			SerialNo:     nvrsysFirstStr(m, "SerialNo", "serialNo", "SerialNumber", "SN", "sn"),
			ProtocolType: nvrsysFirstStr(m, "ProtocolType", "protocolType"),
		}
		if v, exists := m["Initialized"]; exists {
			dev.Initialized = nvrsysBool(v)
		} else if v, exists := m["Init"]; exists {
			dev.Initialized = nvrsysBool(v)
		} else if v, exists := m["init"]; exists {
			dev.Initialized = nvrsysBool(v)
		}
		out = append(out, dev)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}
