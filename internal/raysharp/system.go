package raysharp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// SystemBaseInfo holds device identity metadata from /API/SystemInfo/Base/Get.
type SystemBaseInfo struct {
	DeviceID        string `json:"device_id"`
	DeviceName      string `json:"device_name"`
	DeviceType      string `json:"device_type"`
	HardwareVersion string `json:"hardware_version"`
	SoftwareVersion string `json:"software_version"`
	IEClientVersion string `json:"ie_client_version"`
	MACAddress      string `json:"mac_address"`
	P2PID           string `json:"p2p_id"`
	QRCodeStr       string `json:"qrcode_str"`
	HDDVolume       string `json:"hdd_volume"`
	Language        string `json:"language"`
	NetworkState    string `json:"network_state"`
	FlashWriteCnt   int64  `json:"flash_write_cnt"`
}

// GetSystemBase queries /API/SystemInfo/Base/Get.
func (c *Client) GetSystemBase(ctx context.Context) (SystemBaseInfo, error) {
	env, err := c.Call(ctx, "SystemInfo/Base/Get", map[string]any{})
	if err != nil {
		return SystemBaseInfo{}, err
	}
	var info SystemBaseInfo
	if err := json.Unmarshal(env.Data, &info); err != nil {
		return SystemBaseInfo{}, fmt.Errorf("raysharp SystemInfo/Base/Get decode: %w", err)
	}
	return info, nil
}

// GetSerialNumber returns the stable hardware serial/P2P ID (or MAC if P2P ID is empty).
func (c *Client) GetSerialNumber(ctx context.Context) (string, error) {
	info, err := c.GetSystemBase(ctx)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(info.P2PID) != "" {
		return strings.TrimSpace(info.P2PID), nil
	}
	if strings.TrimSpace(info.MACAddress) != "" {
		return strings.TrimSpace(info.MACAddress), nil
	}
	return strings.TrimSpace(info.DeviceID), nil
}

// GetChannelOSD reads channel name and OSD overlay lines from /API/ChannelConfig/OSD/Get.
func (c *Client) GetChannelOSD(ctx context.Context, channel int) (name string, lines []string, enabled []bool, supported bool, err error) {
	env, err := c.Call(ctx, "ChannelConfig/OSD/Get", map[string]any{})
	if err != nil {
		return "", nil, nil, false, err
	}
	var payload struct {
		ChannelInfo map[string]struct {
			Reason string `json:"reason"`
			Name   struct {
				Show bool   `json:"show"`
				Text string `json:"text"`
			} `json:"name"`
			Alarm struct {
				Show bool   `json:"show"`
				Text string `json:"text"`
			} `json:"alarm"`
		} `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return "", nil, nil, false, fmt.Errorf("raysharp OSD/Get decode: %w", err)
	}
	chKey := ChannelKey(channel)
	chData, ok := payload.ChannelInfo[chKey]
	if !ok || (chData.Reason != "" && chData.Name.Text == "") {
		return "", nil, nil, false, nil
	}
	name = chData.Name.Text
	lines = []string{chData.Name.Text, chData.Alarm.Text}
	enabled = []bool{chData.Name.Show, chData.Alarm.Show}
	return name, lines, enabled, true, nil
}

// SetChannelName updates the channel name in /API/ChannelConfig/OSD/Set and
// (when supported on NVR) /API/ChannelConfig/IPChannel/Set.
func (c *Client) SetChannelName(ctx context.Context, channel int, name string) error {
	env, err := c.Call(ctx, "ChannelConfig/OSD/Get", map[string]any{})
	if err != nil {
		return err
	}
	var payload struct {
		ChannelInfo map[string]map[string]any `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return fmt.Errorf("raysharp OSD/Get decode: %w", err)
	}
	chKey := ChannelKey(channel)
	chMap, ok := payload.ChannelInfo[chKey]
	if !ok {
		return fmt.Errorf("raysharp OSD/Get: channel %s not found", chKey)
	}
	nameObj, _ := chMap["name"].(map[string]any)
	if nameObj == nil {
		nameObj = map[string]any{"pos": map[string]any{"x": 290, "y": 0}}
	}
	nameObj["text"] = name
	nameObj["show"] = strings.TrimSpace(name) != ""
	chMap["name"] = nameObj

	_, err = c.Call(ctx, "ChannelConfig/OSD/Set", map[string]any{
		"channel_info": map[string]any{chKey: chMap},
	})
	return err
}

// SetOSDLines writes up to 2 OSD text slots (name.text and alarm.text) on a Raysharp channel.
func (c *Client) SetOSDLines(ctx context.Context, channel int, lines []string, enabled []bool) (int, error) {
	env, err := c.Call(ctx, "ChannelConfig/OSD/Get", map[string]any{})
	if err != nil {
		return 0, err
	}
	var payload struct {
		ChannelInfo map[string]map[string]any `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return 0, fmt.Errorf("raysharp OSD/Get decode: %w", err)
	}
	chKey := ChannelKey(channel)
	chMap, ok := payload.ChannelInfo[chKey]
	if !ok {
		return 0, fmt.Errorf("raysharp OSD/Get: channel %s not found", chKey)
	}

	applied := 0
	if len(lines) > 0 {
		nameObj, _ := chMap["name"].(map[string]any)
		if nameObj == nil {
			nameObj = map[string]any{"pos": map[string]any{"x": 290, "y": 0}}
		}
		nameObj["text"] = lines[0]
		en := strings.TrimSpace(lines[0]) != ""
		if len(enabled) > 0 {
			en = enabled[0]
		}
		nameObj["show"] = en
		chMap["name"] = nameObj
		applied++
	}
	if len(lines) > 1 {
		alarmObj, _ := chMap["alarm"].(map[string]any)
		if alarmObj != nil {
			alarmObj["text"] = lines[1]
			en := strings.TrimSpace(lines[1]) != ""
			if len(enabled) > 1 {
				en = enabled[1]
			}
			alarmObj["show"] = en
			chMap["alarm"] = alarmObj
			applied++
		}
	}

	if _, err := c.Call(ctx, "ChannelConfig/OSD/Set", map[string]any{
		"channel_info": map[string]any{chKey: chMap},
	}); err != nil {
		return 0, err
	}
	return applied, nil
}

// Snapshot fetches a single JPEG frame via POST /API/Snapshot/Get and decodes
// its Base64 img_data payload.
func (c *Client) Snapshot(ctx context.Context, channel int) ([]byte, error) {
	chKey := ChannelKey(channel)
	req := map[string]any{
		"channel":               chKey,
		"snapshot_resolution":   "720 x 480",
		"reset_session_timeout": false,
	}
	env, err := c.Call(ctx, "Snapshot/Get", req)
	if err != nil {
		// Retry with "704 x 480" (used by NVR main.js) if 720 x 480 failed
		req["snapshot_resolution"] = "704 x 480"
		env, err = c.Call(ctx, "Snapshot/Get", req)
		if err != nil {
			return nil, err
		}
	}
	var snap struct {
		ImgFormat string `json:"img_format"`
		ImgData   string `json:"img_data"`
	}
	if err := json.Unmarshal(env.Data, &snap); err != nil {
		return nil, fmt.Errorf("raysharp Snapshot/Get decode: %w", err)
	}
	rawB64 := strings.TrimSpace(snap.ImgData)
	if idx := strings.Index(rawB64, ","); idx >= 0 {
		rawB64 = rawB64[idx+1:]
	}
	if rawB64 == "" {
		return nil, fmt.Errorf("raysharp Snapshot/Get returned empty img_data")
	}
	jpg, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil {
		// Try RawStdEncoding if padding is omitted
		jpg, err = base64.RawStdEncoding.DecodeString(rawB64)
		if err != nil {
			return nil, fmt.Errorf("raysharp Snapshot/Get base64 decode: %w", err)
		}
	}
	return jpg, nil
}

// GetRemoteDevices lists connected IP cameras on a Raysharp NVR via
// /API/ChannelConfig/IPChannel/Get.
func (c *Client) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	if err := c.ensureNVRDevice(ctx); err != nil {
		return nil, err
	}
	env, err := c.Call(ctx, "ChannelConfig/IPChannel/Get", map[string]any{})
	if err != nil {
		return nil, err
	}
	var payload struct {
		ChannelInfo map[string]struct {
			State       string `json:"state"`
			IPAddress   string `json:"ip_address"`
			Port        int    `json:"port"`
			ForwardPort int    `json:"forward_port"`
			ChannelName string `json:"channel_name"`
			DeviceType  string `json:"device_type"`
		} `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return nil, fmt.Errorf("raysharp IPChannel/Get decode: %w", err)
	}
	var out []dahua.RemoteChannel
	for k, v := range payload.ChannelInfo {
		chIdx, ok := ParseChannelKey(k)
		if !ok {
			continue
		}
		ip := NormalizeIPv4(v.IPAddress)
		enabled := !strings.EqualFold(v.State, "NotConfigured") && ip != "" && ip != "0.0.0.0"
		if !enabled && ip == "" {
			continue
		}
		name := strings.TrimSpace(v.ChannelName)
		if name == "" {
			name = v.DeviceType
		}
		port := v.Port
		if port <= 0 {
			port = 80
		}
		out = append(out, dahua.RemoteChannel{
			Channel: chIdx,
			Address: ip,
			Port:    port,
			Name:    name,
			Enable:  strings.EqualFold(v.State, "Online") || enabled,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out, nil
}

// GetNetworkConfig reads /API/NetworkConfig/NetBase/Get and converts both IPC
// ("wan") and NVR ("lan1", "lan2") structures into dahua.NetworkConfig.
func (c *Client) GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	env, err := c.Call(ctx, "NetworkConfig/NetBase/Get", map[string]any{})
	if err != nil {
		return dahua.NetworkConfig{}, err
	}
	var raw map[string]any
	if err := json.Unmarshal(env.Data, &raw); err != nil {
		return dahua.NetworkConfig{}, fmt.Errorf("raysharp NetBase/Get decode: %w", err)
	}

	cfg := dahua.NetworkConfig{
		Interfaces: make(map[string]map[string]any),
	}
	topDNS1, _ := raw["dns1"].(string)
	topDNS2, _ := raw["dns2"].(string)

	normalizeIface := func(m map[string]any) map[string]any {
		out := make(map[string]any, len(m)+6)
		for k, v := range m {
			out[k] = v
		}
		dhcp, _ := m["dhcp"].(bool)
		ip, _ := m["ip_address"].(string)
		mask, _ := m["subnet_mask"].(string)
		gw, _ := m["gateway"].(string)
		mac, _ := m["mac_address"].(string)
		d1, _ := m["dns1"].(string)
		d2, _ := m["dns2"].(string)
		if d1 == "" {
			d1 = topDNS1
		}
		if d2 == "" {
			d2 = topDNS2
		}
		var dns []string
		if d1 != "" {
			dns = append(dns, NormalizeIPv4(d1))
		}
		if d2 != "" {
			dns = append(dns, NormalizeIPv4(d2))
		}
		out["DhcpEnable"] = dhcp
		out["IPAddress"] = NormalizeIPv4(ip)
		out["SubnetMask"] = NormalizeIPv4(mask)
		out["DefaultGateway"] = NormalizeIPv4(gw)
		out["DnsServers"] = dns
		if mac != "" {
			out["PhysicalAddress"] = strings.ReplaceAll(strings.ToLower(mac), "-", ":")
		}
		return out
	}

	if wan, ok := raw["wan"].(map[string]any); ok {
		cfg.DefaultInterface = "wan"
		cfg.Interfaces["wan"] = normalizeIface(wan)
	}
	for _, k := range []string{"lan1", "lan2"} {
		if lan, ok := raw[k].(map[string]any); ok {
			if cfg.DefaultInterface == "" {
				cfg.DefaultInterface = k
			}
			cfg.Interfaces[k] = normalizeIface(lan)
		}
	}
	return cfg, nil
}

// SetStaticIP updates an interface ("wan", "lan1", "lan2", or "eth0" mapped to default)
// via GET-Modify-SET on /API/NetworkConfig/NetBase/Set.
func (c *Client) SetStaticIP(ctx context.Context, iface string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	env, err := c.Call(ctx, "NetworkConfig/NetBase/Get", map[string]any{})
	if err != nil {
		return err
	}
	var raw map[string]any
	if err := json.Unmarshal(env.Data, &raw); err != nil {
		return err
	}
	target := strings.TrimSpace(iface)
	if target == "" || target == "eth0" {
		if _, ok := raw["wan"]; ok {
			target = "wan"
		} else if _, ok := raw["lan1"]; ok {
			target = "lan1"
		}
	}
	ifMap, ok := raw[target].(map[string]any)
	if !ok {
		return fmt.Errorf("raysharp NetBase: interface %q not found", target)
	}
	ifMap["dhcp"] = dhcpEnable
	if !dhcpEnable {
		if ip != "" {
			ifMap["ip_address"] = NormalizeIPv4(ip)
		}
		if mask != "" {
			ifMap["subnet_mask"] = NormalizeIPv4(mask)
		}
		if gateway != "" {
			ifMap["gateway"] = NormalizeIPv4(gateway)
		}
	}
	if len(dns) > 0 && dns[0] != "" {
		if _, hasTopDNS := raw["dns1"]; hasTopDNS {
			raw["dns1"] = NormalizeIPv4(dns[0])
		} else {
			ifMap["dns1"] = NormalizeIPv4(dns[0])
		}
	}
	if len(dns) > 1 && dns[1] != "" {
		if _, hasTopDNS := raw["dns2"]; hasTopDNS {
			raw["dns2"] = NormalizeIPv4(dns[1])
		} else {
			ifMap["dns2"] = NormalizeIPv4(dns[1])
		}
	}
	raw[target] = ifMap
	_, err = c.Call(ctx, "NetworkConfig/NetBase/Set", raw)
	return err
}

// Reboot triggers an immediate device reboot via /API/Maintenance/DeviceReboot/Set.
func (c *Client) Reboot(ctx context.Context) error {
	if _, err := c.Call(ctx, "Maintenance/DeviceReboot/Set", map[string]any{}); err != nil {
		_, err2 := c.Call(ctx, "Maintenance/DeviceReboot", map[string]any{})
		return err2
	}
	return nil
}

// DiskInfo represents one physical HDD / SD / eSATA / USB / Network / RAID
// volume returned by POST /API/StorageConfig/Disk/Get using live Raysharp keys.
type DiskInfo struct {
	ID           int    `json:"id"`
	DisplayID    string `json:"display_id"`
	SlotNo       int    `json:"slot_no"`
	Model        string `json:"model"`
	SerialNo     string `json:"serial_no"`
	Firmware     string `json:"firmware"`
	DeviceType   string `json:"device_type"` // Normal | Sd | Esata | Usb | Network | Raid
	Status       string `json:"status"`
	TotalSizeMB  int64  `json:"total_size"`
	FreeSizeMB   int64  `json:"free_size"`
	DiskType     string `json:"disk_type"` // ReadAndWriteDisk | RedundantDisk | ReadOnlyDisk
	FormatEnable bool   `json:"format_enable"`
	Name         string `json:"name"`
}

// StorageDiskList holds the decoded /API/StorageConfig/Disk/Get response.
type StorageDiskList struct {
	Disks         []DiskInfo
	OverWrite     string // Off | Auto | 1Day..90Days
	HDDFormatType string
}

func flexAnyString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", x))
	}
}

func flexAnyInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	default:
		return 0
	}
}

func formatRaysharpDiskName(d DiskInfo, idx int) string {
	if strings.TrimSpace(d.Name) != "" {
		return strings.TrimSpace(d.Name)
	}
	prefix := "HDD"
	if strings.EqualFold(d.DeviceType, "Sd") {
		prefix = "SD"
	} else if strings.EqualFold(d.DeviceType, "Usb") {
		prefix = "USB"
	} else if strings.EqualFold(d.DeviceType, "Esata") {
		prefix = "ESATA"
	} else if strings.EqualFold(d.DeviceType, "Raid") {
		prefix = "RAID"
	}
	if d.DisplayID != "" {
		up := strings.ToUpper(d.DisplayID)
		if strings.HasPrefix(up, "HDD") || strings.HasPrefix(up, "SD") || strings.HasPrefix(up, "DISK") || strings.HasPrefix(up, "USB") || strings.HasPrefix(up, "RAID") {
			return d.DisplayID
		}
		return fmt.Sprintf("%s-%s", prefix, d.DisplayID)
	}
	if d.ID > 0 {
		return fmt.Sprintf("%s-%d", prefix, d.ID)
	}
	return fmt.Sprintf("%s-%d", prefix, idx+1)
}

func normalizeRaysharpDiskWorkMode(diskType string) string {
	switch strings.ToLower(strings.TrimSpace(diskType)) {
	case "readonlydisk", "readonly", "ro", "read_only":
		return "ReadOnly"
	case "redundantdisk", "redundant", "redundancy":
		return "Redundant"
	default:
		return "ReadWrite"
	}
}

// GetStorageDisks queries /API/StorageConfig/Disk/Get and decodes the live
// Raysharp disk_info[] schema (id, display_id, slot_no, model, serial_no,
// firmware, device_type, status, total_size, free_size, disk_type, over_write,
// format_enable), with fallback for legacy field aliases.
func (c *Client) GetStorageDisks(ctx context.Context) (StorageDiskList, error) {
	env, err := c.Call(ctx, "StorageConfig/Disk/Get", map[string]any{})
	if err != nil {
		return StorageDiskList{}, err
	}
	var payload struct {
		OverWrite     string `json:"over_write"`
		HDDFormatType string `json:"hdd_format_type"`
		DiskInfo      []struct {
			ID           int    `json:"id"`
			DisplayID    any    `json:"display_id"`
			SlotNo       int    `json:"slot_no"`
			Model        string `json:"model"`
			SerialNo     string `json:"serial_no"`
			Firmware     string `json:"firmware"`
			DeviceType   string `json:"device_type"`
			Status       string `json:"status"`
			TotalSize    int64  `json:"total_size"`
			FreeSize     int64  `json:"free_size"`
			DiskType     string `json:"disk_type"`
			FormatEnable bool   `json:"format_enable"`
			// Legacy field aliases kept as fallback for older firmware/mocks
			LegacyDiskID     any    `json:"disk_id"`
			LegacyDiskName   string `json:"disk_name"`
			LegacyProperty   string `json:"property"`
			LegacyTotalSpace int64  `json:"total_space"`
			LegacyFreeSpace  int64  `json:"free_space"`
		} `json:"disk_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return StorageDiskList{}, fmt.Errorf("raysharp StorageConfig/Disk/Get decode: %w", err)
	}
	res := StorageDiskList{
		OverWrite:     strings.TrimSpace(payload.OverWrite),
		HDDFormatType: strings.TrimSpace(payload.HDDFormatType),
		Disks:         make([]DiskInfo, 0, len(payload.DiskInfo)),
	}
	for i, raw := range payload.DiskInfo {
		id := raw.ID
		if id <= 0 {
			id = flexAnyInt(raw.LegacyDiskID)
		}
		if id <= 0 {
			id = i + 1
		}
		totalMB := raw.TotalSize
		freeMB := raw.FreeSize
		if totalMB == 0 && raw.LegacyTotalSpace > 0 {
			totalMB = raw.LegacyTotalSpace
			if totalMB >= 100*1024*1024 {
				totalMB /= (1024 * 1024)
			}
		}
		if freeMB == 0 && raw.LegacyFreeSpace > 0 {
			freeMB = raw.LegacyFreeSpace
			if freeMB >= 100*1024*1024 {
				freeMB /= (1024 * 1024)
			}
		}
		diskType := strings.TrimSpace(raw.DiskType)
		if diskType == "" {
			diskType = strings.TrimSpace(raw.LegacyProperty)
		}
		devType := strings.TrimSpace(raw.DeviceType)
		if devType == "" {
			devType = "Normal"
		}
		d := DiskInfo{
			ID:           id,
			DisplayID:    flexAnyString(raw.DisplayID),
			SlotNo:       raw.SlotNo,
			Model:        strings.TrimSpace(raw.Model),
			SerialNo:     strings.TrimSpace(raw.SerialNo),
			Firmware:     strings.TrimSpace(raw.Firmware),
			DeviceType:   devType,
			Status:       strings.TrimSpace(raw.Status),
			TotalSizeMB:  totalMB,
			FreeSizeMB:   freeMB,
			DiskType:     diskType,
			FormatEnable: raw.FormatEnable,
			Name:         strings.TrimSpace(raw.LegacyDiskName),
		}
		d.Name = formatRaysharpDiskName(d, i)
		res.Disks = append(res.Disks, d)
	}
	return res, nil
}

// GetStorageInfo queries /API/StorageConfig/Disk/Get and converts disk_info[]
// into []dahua.StorageDevice.
func (c *Client) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	list, err := c.GetStorageDisks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dahua.StorageDevice, 0, len(list.Disks))
	for _, d := range list.Disks {
		totalBytes := d.TotalSizeMB * 1024 * 1024
		freeBytes := d.FreeSizeMB * 1024 * 1024
		usedBytes := totalBytes - freeBytes
		if usedBytes < 0 {
			usedBytes = 0
		}
		rwType := normalizeRaysharpDiskWorkMode(d.DiskType)
		st := strings.ToLower(d.Status)
		isErr := strings.Contains(st, "err") || strings.Contains(st, "bad") || strings.Contains(st, "fail") || strings.Contains(st, "abnormal")
		needFmt := strings.Contains(st, "unformat") || strings.Contains(st, "noformat")
		out = append(out, dahua.StorageDevice{
			Name:  d.Name,
			State: d.Status,
			Details: []dahua.StorageDetail{
				{
					Path:         d.Name,
					Type:         rwType,
					TotalBytes:   totalBytes,
					UsedBytes:    usedBytes,
					IsError:      isErr,
					IsNeedFormat: needFmt,
				},
			},
		})
	}
	return out, nil
}

// ParseDiskID extracts a 1-based Raysharp disk ID from selectors such as
// "HDD-1", "SD-1", "Disk-2", "/dev/sda" (->1), or "1".
func ParseDiskID(selector string) (int, bool) {
	s := strings.TrimSpace(selector)
	if s == "" {
		return 0, false
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "/dev/sd") && len(low) == len("/dev/sd")+1 && low[len(low)-1] >= 'a' && low[len(low)-1] <= 'z' {
		return int(low[len(low)-1]-'a') + 1, true
	}
	for _, p := range []string{"hdd-", "hdd_", "hdd", "sd-", "sd_", "sd", "disk-", "disk_", "disk", "esata-", "usb-", "raid-"} {
		if strings.HasPrefix(low, p) {
			rem := strings.TrimSpace(low[len(p):])
			if n, err := strconv.Atoi(rem); err == nil && n > 0 {
				return n, true
			}
		}
	}
	if n, err := strconv.Atoi(low); err == nil && n > 0 {
		return n, true
	}
	return 0, false
}

func (c *Client) resolveDiskID(ctx context.Context, name string) (int, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, fmt.Errorf("raysharp: disk name is required: %w", ErrInvalidParam)
	}
	if list, err := c.GetStorageDisks(ctx); err == nil && len(list.Disks) > 0 {
		for _, d := range list.Disks {
			if strings.EqualFold(d.Name, name) ||
				(d.DisplayID != "" && strings.EqualFold(d.DisplayID, name)) ||
				(d.SerialNo != "" && strings.EqualFold(d.SerialNo, name)) ||
				strconv.Itoa(d.ID) == name {
				return d.ID, nil
			}
		}
	}
	if id, ok := ParseDiskID(name); ok {
		return id, nil
	}
	return 0, fmt.Errorf("raysharp: invalid or unknown disk %q: %w", name, ErrInvalidParam)
}

// FormatStorage formats a storage disk on the Raysharp NVR/IPC via
// POST /API/StorageConfig/Disk/Format with PBKDF2 SecondaryAuth.
func (c *Client) FormatStorage(ctx context.Context, name string) error {
	diskID, err := c.resolveDiskID(ctx, name)
	if err != nil {
		return err
	}
	req := map[string]any{
		"hdd_id":          []int{diskID},
		"hdd_format_type": "AllHddData",
	}
	auth, authErr := c.SecondaryAuth(ctx, "")
	if authErr == nil {
		req["base_secondary_authentication"] = auth
	} else if !errors.Is(authErr, ErrUnsupported) {
		return authErr
	}
	_, err = c.Call(ctx, "StorageConfig/Disk/Format", req)
	return err
}

// GetFormatProgress polls POST /API/StorageConfig/Disk/Format/Progress.
func (c *Client) GetFormatProgress(ctx context.Context) (map[string]any, error) {
	env, err := c.Call(ctx, "StorageConfig/Disk/Format/Progress", map[string]any{})
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(env.Data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ChangePasswordEncrypted changes a device account password using Raysharp's
// TransKey encrypted flow (base_secondary_authentication + base_enc_password)
// with graceful fallback to legacy plaintext /API/Login/Password/Set when
// Maintenance/TransKey/Get returns HTTP 404 / not_found.
func (c *Client) ChangePasswordEncrypted(ctx context.Context, username, newPass string) error {
	if newPass == "" {
		return fmt.Errorf("raysharp: new password cannot be empty: %w", ErrInvalidParam)
	}
	targetUser := strings.TrimSpace(username)
	if targetUser == "" {
		targetUser = c.Username()
	}
	if targetUser == "" {
		targetUser = "admin"
	}

	secAuth, encPass, err := c.EncryptPassword(ctx, newPass, "")
	if err == nil {
		req := map[string]any{
			"username":                      targetUser,
			"base_secondary_authentication": secAuth,
			"base_enc_password":             encPass,
		}
		_, callErr := c.Call(ctx, "Login/Password/Set", req)
		if callErr != nil && errors.Is(callErr, ErrUnsupported) {
			// Some firmware exposes password change via SystemConfig/User/Set.
			slot := "ADMIN"
			if !strings.EqualFold(targetUser, "admin") {
				slot = targetUser
			}
			_, callErr = c.Call(ctx, "SystemConfig/User/Set", map[string]any{
				"type":                          "SavePassword",
				"user_level":                    slot,
				"username":                      targetUser,
				"base_secondary_authentication": secAuth,
				"base_enc_password":             encPass,
			})
		}
		if callErr != nil {
			return callErr
		}
		if strings.EqualFold(targetUser, c.Username()) {
			c.SetPassword(newPass)
		}
		return nil
	}
	if !errors.Is(err, ErrUnsupported) {
		return err
	}

	// Legacy firmware without TransKey/Get: fall back to plaintext Login/Password/Set.
	if _, err := c.Call(ctx, "Login/Password/Set", map[string]any{
		"username": targetUser,
		"password": newPass,
	}); err != nil {
		return err
	}
	if strings.EqualFold(targetUser, c.Username()) {
		c.SetPassword(newPass)
	}
	return nil
}

// GetAutoReboot queries /API/Maintenance/AutoReboot/Get.
func (c *Client) GetAutoReboot(ctx context.Context) (dahua.AutoReboot, error) {
	env, err := c.Call(ctx, "Maintenance/AutoReboot/Get", map[string]any{})
	if err != nil {
		return dahua.AutoReboot{}, err
	}
	var p struct {
		AutoReboot          bool   `json:"auto_reboot"`
		MaintenanceInterval string `json:"maintenance_interval"`
		MaintenanceTime     string `json:"maintenance_time"`
	}
	if err := json.Unmarshal(env.Data, &p); err != nil {
		return dahua.AutoReboot{}, err
	}
	hour := 0
	min := 0
	if parts := strings.Split(p.MaintenanceTime, "-"); len(parts) > 0 {
		hm := strings.Split(strings.TrimSpace(parts[0]), ":")
		if len(hm) >= 2 {
			hour, _ = strconv.Atoi(hm[0])
			min, _ = strconv.Atoi(hm[1])
		}
	}
	return dahua.AutoReboot{
		Enable: p.AutoReboot,
		Day:    0,
		Hour:   hour,
		Minute: min,
	}, nil
}

// SetAutoReboot updates /API/Maintenance/AutoReboot/Set.
func (c *Client) SetAutoReboot(ctx context.Context, ar dahua.AutoReboot) error {
	env, err := c.Call(ctx, "Maintenance/AutoReboot/Get", map[string]any{})
	if err != nil {
		return err
	}
	var raw map[string]any
	if err := json.Unmarshal(env.Data, &raw); err != nil {
		raw = map[string]any{}
	}
	raw["auto_reboot"] = ar.Enable
	if ar.Enable {
		endHour := (ar.Hour + 2) % 24
		raw["maintenance_time"] = fmt.Sprintf("%02d:%02d-%02d:00", ar.Hour, ar.Minute, endHour)
		if _, ok := raw["maintenance_interval"]; !ok {
			raw["maintenance_interval"] = "7 Day"
		}
	}
	_, err = c.Call(ctx, "Maintenance/AutoReboot/Set", raw)
	return err
}

// GetTimeConfig queries /API/SystemConfig/DateTime/Get and /API/SystemConfig/NTP/Get.
func (c *Client) GetTimeConfig(ctx context.Context) (dahua.TimeConfig, error) {
	dtEnv, err := c.Call(ctx, "SystemConfig/DateTime/Get", map[string]any{})
	if err != nil {
		return dahua.TimeConfig{}, err
	}
	var dt struct {
		Date     string `json:"date"`
		Time     string `json:"time"`
		TimeZone string `json:"time_zone"`
	}
	_ = json.Unmarshal(dtEnv.Data, &dt)

	var ntp struct {
		NTPEnable    bool   `json:"ntp_enable"`
		Server       string `json:"server"`
		CustomServer string `json:"custom_server"`
	}
	if ntpEnv, err := c.Call(ctx, "SystemConfig/NTP/Get", map[string]any{}); err == nil {
		_ = json.Unmarshal(ntpEnv.Data, &ntp)
	}
	srv := ntp.Server
	if strings.EqualFold(srv, "Custom") && ntp.CustomServer != "" {
		srv = ntp.CustomServer
	}
	return dahua.TimeConfig{
		CurrentTime:  strings.TrimSpace(dt.Date + " " + dt.Time),
		NTPEnable:    ntp.NTPEnable,
		NTPAddress:   srv,
		NTPPort:      123,
		TimeZoneDesc: dt.TimeZone,
	}, nil
}

// SetTimeConfig writes /API/SystemConfig/DateTime/Set and /API/SystemConfig/NTP/Set.
func (c *Client) SetTimeConfig(ctx context.Context, cfg dahua.TimeConfig) error {
	if cfg.CurrentTime != "" {
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", cfg.CurrentTime, time.Local); err == nil {
			if dtEnv, err := c.Call(ctx, "SystemConfig/DateTime/Get", map[string]any{}); err == nil {
				var raw map[string]any
				if json.Unmarshal(dtEnv.Data, &raw) == nil {
					df, _ := raw["date_format"].(string)
					if strings.EqualFold(df, "MM/DD/YYYY") {
						raw["date"] = t.Format("01/02/2006")
					} else {
						raw["date"] = t.Format("2006-01-02")
					}
					raw["time"] = t.Format("15:04:05")
					_, _ = c.Call(ctx, "SystemConfig/DateTime/Set", raw)
				}
			}
		}
	}
	if ntpEnv, err := c.Call(ctx, "SystemConfig/NTP/Get", map[string]any{}); err == nil {
		var raw map[string]any
		if json.Unmarshal(ntpEnv.Data, &raw) == nil {
			raw["ntp_enable"] = cfg.NTPEnable
			if cfg.NTPAddress != "" {
				raw["server"] = cfg.NTPAddress
			}
			_, err = c.Call(ctx, "SystemConfig/NTP/Set", raw)
			return err
		}
	}
	return nil
}

// GetPicture reads /API/ChannelConfig/Color/Get and /API/ChannelConfig/ImageControl/Get.
func (c *Client) GetPicture(ctx context.Context, channel int) (color, options map[string]any, err error) {
	chKey := ChannelKey(channel)
	color = map[string]any{}
	options = map[string]any{}
	if cEnv, err := c.Call(ctx, "ChannelConfig/Color/Get", map[string]any{}); err == nil {
		var p struct {
			ChannelInfo map[string]map[string]any `json:"channel_info"`
		}
		if json.Unmarshal(cEnv.Data, &p) == nil && p.ChannelInfo[chKey] != nil {
			color = p.ChannelInfo[chKey]
		}
	}
	if iEnv, err := c.Call(ctx, "ChannelConfig/ImageControl/Get", map[string]any{}); err == nil {
		var p struct {
			ChannelInfo map[string]map[string]any `json:"channel_info"`
		}
		if json.Unmarshal(iEnv.Data, &p) == nil && p.ChannelInfo[chKey] != nil {
			options = p.ChannelInfo[chKey]
		}
	}
	return color, options, nil
}

// SetPicture merges colorChanges and optionsChanges into Color/Set and ImageControl/Set.
func (c *Client) SetPicture(ctx context.Context, channel int, colorChanges, optionsChanges map[string]any) (color, options map[string]any, err error) {
	chKey := ChannelKey(channel)
	curColor, curOpts, err := c.GetPicture(ctx, channel)
	if err != nil {
		return nil, nil, err
	}
	if len(colorChanges) > 0 {
		for k, v := range colorChanges {
			curColor[k] = v
		}
		if _, err := c.Call(ctx, "ChannelConfig/Color/Set", map[string]any{
			"channel_info": map[string]any{chKey: curColor},
		}); err != nil {
			return nil, nil, err
		}
	}
	if len(optionsChanges) > 0 {
		for k, v := range optionsChanges {
			curOpts[k] = v
		}
		if _, err := c.Call(ctx, "ChannelConfig/ImageControl/Set", map[string]any{
			"channel_info": map[string]any{chKey: curOpts},
		}); err != nil {
			return nil, nil, err
		}
	}
	return c.GetPicture(ctx, channel)
}

// GetPictureCaps reads /API/ChannelConfig/ImageControl/Range.
func (c *Client) GetPictureCaps(ctx context.Context, channel int) (map[string]any, error) {
	env, err := c.Call(ctx, "ChannelConfig/ImageControl/Range", map[string]any{})
	if err != nil {
		return map[string]any{}, nil
	}
	var out map[string]any
	_ = json.Unmarshal(env.Data, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

// PTZMove maps standard PTZ movement and preset codes to /API/PreviewChannel/PTZ/Control.
// Live PreviewChannel/PTZ/Range requires Ptz_Cmd_ZoomMinus/Add, FocusMinus/Add,
// IrisMinus/Add, and Ptz_Cmd_CallPreset/AddPreset/ClearPreset.
func (c *Client) PTZMove(ctx context.Context, channel int, code string, speed int, start bool) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return fmt.Errorf("raysharp PTZ: empty code: %w", ErrInvalidParam)
	}
	chKey := ChannelKey(channel)

	// Handle preset commands ("GotoPreset", "SetPreset", "ClearPreset", or "GotoPreset:5").
	baseCode := code
	presetNo := speed
	if prefix, suffix, hasColon := strings.Cut(code, ":"); hasColon {
		baseCode = strings.TrimSpace(prefix)
		n, err := strconv.Atoi(strings.TrimSpace(suffix))
		if err != nil {
			return fmt.Errorf("raysharp PTZ: invalid PTZ preset %q: %w", code, ErrInvalidParam)
		}
		presetNo = n
	}
	switch baseCode {
	case "GotoPreset", "SetPreset", "ClearPreset":
		if presetNo < 1 || presetNo > 255 {
			return fmt.Errorf("raysharp PTZ: preset %d out of range [1..255]: %w", presetNo, ErrInvalidParam)
		}
		req := map[string]any{
			"channel":         chKey,
			"preset_point_no": presetNo,
			"state":           "Start",
		}
		switch baseCode {
		case "GotoPreset":
			req["cmd"] = "Ptz_Cmd_CallPreset"
		case "SetPreset":
			req["cmd"] = "Ptz_Cmd_AddPreset"
			req["preset_point_name"] = fmt.Sprintf("Preset%d", presetNo)
			req["preset_point_time"] = 10
		case "ClearPreset":
			req["cmd"] = "Ptz_Cmd_ClearPreset"
		}
		_, err := c.Call(ctx, "PreviewChannel/PTZ/Control", req)
		return err
	}

	if speed < 1 {
		speed = 1
	}
	if speed > 8 {
		speed = 8
	}
	// Map canonical PTZ codes to live-verified Raysharp Ptz_Cmd_* names.
	cmdMap := map[string]string{
		"Up":        "Ptz_Cmd_Up",
		"Down":      "Ptz_Cmd_Down",
		"Left":      "Ptz_Cmd_Left",
		"Right":     "Ptz_Cmd_Right",
		"LeftUp":    "Ptz_Cmd_UpLeft",
		"LeftDown":  "Ptz_Cmd_DownLeft",
		"RightUp":   "Ptz_Cmd_UpRight",
		"RightDown": "Ptz_Cmd_DownRight",
		"ZoomWide":  "Ptz_Cmd_ZoomMinus",
		"ZoomTele":  "Ptz_Cmd_ZoomAdd",
		"FocusNear": "Ptz_Cmd_FocusMinus",
		"FocusFar":  "Ptz_Cmd_FocusAdd",
		"IrisLarge": "Ptz_Cmd_IrisAdd",
		"IrisSmall": "Ptz_Cmd_IrisMinus",
	}
	rsCmd := cmdMap[code]
	if rsCmd == "" {
		if strings.HasPrefix(code, "Ptz_Cmd_") {
			rsCmd = code
		} else {
			return fmt.Errorf("raysharp PTZ: unknown PTZ code %q: %w", code, ErrInvalidParam)
		}
	}
	state := "Start"
	if !start {
		state = "Stop"
	}
	_, err := c.Call(ctx, "PreviewChannel/PTZ/Control", map[string]any{
		"channel": chKey,
		"cmd":     rsCmd,
		"speed":   speed * 10,
		"state":   state,
	})
	return err
}

// FindRecordings queries /API/Playback/SearchRecord/Search for recorded video segments.
func (c *Client) FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	chKey := ChannelKey(channel)
	dateFmt := "MM/DD/YYYY"
	if rngEnv, rErr := c.Call(ctx, "Playback/SearchRecord/Range", map[string]any{}); rErr == nil {
		var rng struct {
			DateFormat string `json:"date_format"`
			StartDate  struct {
				Format string `json:"format"`
			} `json:"start_date"`
		}
		if json.Unmarshal(rngEnv.Data, &rng) == nil {
			if f := strings.TrimSpace(rng.StartDate.Format); f != "" {
				dateFmt = f
			} else if f := strings.TrimSpace(rng.DateFormat); f != "" {
				dateFmt = f
			}
		}
	}

	buildReq := func(df string) map[string]any {
		return map[string]any{
			"channel":             []string{chKey},
			"start_date":          formatRaysharpLogDate(start, df),
			"start_time":          start.Format("15:04:05"),
			"end_date":            formatRaysharpLogDate(end, df),
			"end_time":            end.Format("15:04:05"),
			"stream_mode":         "Mainstream",
			"record_type":         0,
			"record_type_ex":      []string{},
			"enable_smart_search": 0,
			"smart_region":        []int{},
			"record_type_arr":     []string{"normal", "motion", "io", "sound", "pd&vd", "fd", "lcd", "sod", "cc", "cd", "qd", "lpd", "rsd", "intrusion"},
		}
	}

	env, err := c.Call(ctx, "Playback/SearchRecord/Search", buildReq(dateFmt))
	if err != nil && errors.Is(err, ErrInvalidParam) {
		if dtEnv, dErr := c.Call(ctx, "SystemConfig/DateTime/Get", map[string]any{}); dErr == nil {
			var dt struct {
				DateFormat string `json:"date_format"`
			}
			if json.Unmarshal(dtEnv.Data, &dt) == nil {
				if altFmt := strings.TrimSpace(dt.DateFormat); altFmt != "" && !strings.EqualFold(altFmt, dateFmt) {
					env, err = c.Call(ctx, "Playback/SearchRecord/Search", buildReq(altFmt))
				}
			}
		}
		if err != nil && errors.Is(err, ErrInvalidParam) {
			if disks, dErr := c.GetStorageDisks(ctx); dErr == nil && len(disks.Disks) == 0 {
				return []dahua.Recording{}, nil
			}
		}
	}
	if err != nil {
		return nil, err
	}
	var payload struct {
		ChannelInfo map[string]struct {
			RecordInfos []struct {
				StartTime string `json:"start_time"`
				EndTime   string `json:"end_time"`
				Size      int64  `json:"size"`
				Type      string `json:"type"`
			} `json:"record_infos"`
		} `json:"channel_info"`
	}
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		return nil, nil
	}
	chRecs := payload.ChannelInfo[chKey].RecordInfos
	out := make([]dahua.Recording, 0, len(chRecs))
	for _, r := range chRecs {
		out = append(out, dahua.Recording{
			Channel:     channel,
			StartTime:   r.StartTime,
			EndTime:     r.EndTime,
			Type:        "mp4",
			VideoStream: "Main",
			Length:      r.Size,
			Events:      []string{r.Type},
		})
	}
	return out, nil
}

// LiveRTSPURL builds the verified Raysharp 1-based RTSP URL:
// rtsp://user:pass@host:554/rtsp/streaming?channel=<1..N>&subtype=<0|1|2>
func LiveRTSPURL(host, user, pass string, channel0, stream int) string {
	ch1 := channel0 + 1
	if ch1 <= 0 {
		ch1 = 1
	}
	if stream < 0 || stream > 2 {
		stream = 0
	}
	u := url.URL{
		Scheme:   "rtsp",
		User:     url.UserPassword(user, pass),
		Host:     fmt.Sprintf("%s:554", host),
		Path:     "/rtsp/streaming",
		RawQuery: fmt.Sprintf("channel=%d&subtype=%d", ch1, stream),
	}
	return u.String()
}

// StreamPlayback streams a fragmented MP4 from the Raysharp RTSP endpoint.
func StreamPlayback(ctx context.Context, w io.Writer, host, user, pass string, channel int, start, end time.Time) error {
	dur := end.Sub(start)
	if dur <= 0 || dur > 20*time.Minute {
		dur = 60 * time.Second
	}
	rtsp := LiveRTSPURL(host, user, pass, channel, 0)
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-nostdin",
		"-rtsp_transport", "tcp",
		"-i", rtsp,
		"-t", strconv.Itoa(int(dur.Seconds())),
		"-map", "0:v:0",
		"-c:v", "copy",
		"-tag:v", "hvc1",
		"-an",
		"-fflags", "+genpts",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4",
		"-y", "pipe:1",
	)
	cmd.Stdout = w
	return cmd.Run()
}
