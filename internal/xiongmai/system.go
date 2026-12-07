package xiongmai

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// SystemInfoData represents Xiongmai's SystemInfo response block.
type SystemInfoData struct {
	SerialNo         string
	SoftWareVersion  string
	Hardware         string
	DeviceModel      string
	BuildTime        string
	VideoInChannel   int
	DigChannel       int
	AudioInChannel   int
	UpdataTime       string
	DeviceRunTimeMin int
}

// TotalChannels returns analog + digital channels reported by SystemInfo.
func (s SystemInfoData) TotalChannels() int {
	n := s.VideoInChannel + s.DigChannel
	if n <= 0 {
		return 1
	}
	return n
}

// GetSystemInfo reads and caches SystemInfo from the device.
func (c *Client) GetSystemInfo(ctx context.Context) (SystemInfoData, error) {
	c.mu.Lock()
	if c.sysInfo != nil {
		cached := *c.sysInfo
		c.mu.Unlock()
		return cached, nil
	}
	c.mu.Unlock()

	tr, err := c.Transport(ctx)
	if err != nil {
		return SystemInfoData{}, err
	}
	resp, err := tr.GetInfo(ctx, "SystemInfo")
	if err != nil {
		return SystemInfoData{}, err
	}
	m, _ := resp["SystemInfo"].(map[string]any)
	if m == nil {
		return SystemInfoData{}, fmt.Errorf("xiongmai: missing SystemInfo object")
	}
	data := SystemInfoData{
		SerialNo:         strings.TrimSpace(stringFieldAny(m, "SerialNo")),
		SoftWareVersion:  strings.TrimSpace(stringFieldAny(m, "SoftWareVersion")),
		Hardware:         strings.TrimSpace(stringFieldAny(m, "Hardware", "HardWare")),
		DeviceModel:      strings.TrimSpace(stringFieldAny(m, "DeviceModel")),
		BuildTime:        strings.TrimSpace(stringFieldAny(m, "BuildTime")),
		VideoInChannel:   intFieldAny(m, "VideoInChannel"),
		DigChannel:       intFieldAny(m, "DigChannel"),
		AudioInChannel:   intFieldAny(m, "AudioInChannel"),
		UpdataTime:       strings.TrimSpace(stringFieldAny(m, "UpdataTime")),
		DeviceRunTimeMin: intFieldAny(m, "DeviceRunTime"),
	}
	// Fallback to LoginInfo ChannelNum if both VideoInChannel and DigChannel are 0.
	if data.VideoInChannel == 0 && data.DigChannel == 0 {
		if li := tr.LoginInfo(); li != nil && li.ChannelNum > 0 {
			data.VideoInChannel = li.ChannelNum
		}
	}
	c.mu.Lock()
	c.sysInfo = &data
	c.mu.Unlock()
	return data, nil
}

// GetSerialNumber returns the hardware SerialNo from SystemInfo.
func (c *Client) GetSerialNumber(ctx context.Context) (string, error) {
	sys, err := c.GetSystemInfo(ctx)
	if err != nil {
		return "", err
	}
	return sys.SerialNo, nil
}

// GetUptime returns the NVR/camera uptime reported by SystemInfo.DeviceRunTime
// (in minutes, per Xiongmai Web/html/cfg/Info_Version.js:70).
func (c *Client) GetUptime(ctx context.Context) (time.Duration, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return 0, err
	}
	resp, err := tr.GetInfo(ctx, "SystemInfo")
	if err != nil {
		return 0, err
	}
	m, _ := resp["SystemInfo"].(map[string]any)
	if m == nil {
		return 0, fmt.Errorf("xiongmai: missing SystemInfo")
	}
	mins := intFieldAny(m, "DeviceRunTime")
	if mins < 0 {
		mins = 0
	}
	return time.Duration(mins) * time.Minute, nil
}

// GetRecordState reads Xiongmai's Record config table and maps per-channel
// recording schedules onto dahua.RecordChannelState for NVR Health & Watchdog.
func (c *Client) GetRecordState(ctx context.Context, channelCount int) ([]dahua.RecordChannelState, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := tr.GetConfig(ctx, "Record")
	if err != nil {
		return nil, err
	}
	arr, ok := resp["Record"].([]any)
	if !ok {
		return nil, fmt.Errorf("xiongmai: missing Record array")
	}
	if channelCount <= 0 || channelCount > len(arr) {
		channelCount = len(arr)
	}
	out := make([]dahua.RecordChannelState, 0, channelCount)
	for ch := range channelCount {
		st := dahua.RecordChannelState{Channel: ch}
		m, _ := arr[ch].(map[string]any)
		if m != nil {
			modeStr := strings.TrimSpace(stringFieldAny(m, "RecordMode"))
			has24x7Mask := hasXiongmai24x7Mask(m["Mask"])
			switch {
			case strings.EqualFold(modeStr, "ClosedRecord"):
				st.Enable = false
				st.Mode = 2
				st.Timing24x7 = false
			case strings.EqualFold(modeStr, "ManualRecord"):
				st.Enable = true
				st.Mode = 1
				st.Timing24x7 = true
			default: // "ConfigRecord" (or empty on older firmware when Mask is active)
				st.Enable = has24x7Mask || strings.EqualFold(modeStr, "ConfigRecord")
				st.Mode = 1
				st.Timing24x7 = has24x7Mask
			}
		}
		out = append(out, st)
	}
	return out, nil
}

func hasXiongmai24x7Mask(rawMask any) bool {
	days, ok := rawMask.([]any)
	if !ok || len(days) < 7 {
		return false
	}
	for day := range 7 {
		periods, ok := days[day].([]any)
		if !ok || len(periods) == 0 {
			return false
		}
		dayActive := false
		for _, p := range periods {
			if v, ok := parseIntOrHex(p); ok && v != 0 {
				dayActive = true
				break
			}
		}
		if !dayActive {
			return false
		}
	}
	return true
}

func buildXiongmai24x7Mask() [][]string {
	out := make([][]string, 7)
	for day := range 7 {
		out[day] = []string{"0x00000007", "0x00000000", "0x00000000", "0x00000000", "0x00000000", "0x00000000"}
	}
	return out
}

// EnableTimingRecord enables 24/7 continuous recording (ConfigRecord + 0x7 mask)
// on the specified 0-based channels.
func (c *Client) EnableTimingRecord(ctx context.Context, channels []int) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	resp, err := tr.GetConfig(ctx, "Record")
	if err != nil {
		return err
	}
	arr, ok := resp["Record"].([]any)
	if !ok {
		return fmt.Errorf("xiongmai: missing Record array")
	}
	for _, ch := range channels {
		if ch < 0 || ch >= len(arr) {
			continue
		}
		m, ok := arr[ch].(map[string]any)
		if !ok {
			continue
		}
		m["RecordMode"] = "ConfigRecord"
		m["Mask"] = buildXiongmai24x7Mask()
	}
	_, err = tr.SetConfig(ctx, "Record", arr)
	return err
}

// RestartRecording briefly toggles ClosedRecord -> ConfigRecord on stale channels.
func (c *Client) RestartRecording(ctx context.Context, channels []int) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	resp, err := tr.GetConfig(ctx, "Record")
	if err != nil {
		return err
	}
	arr, ok := resp["Record"].([]any)
	if !ok {
		return fmt.Errorf("xiongmai: missing Record array")
	}
	for _, ch := range channels {
		if ch >= 0 && ch < len(arr) {
			if m, ok := arr[ch].(map[string]any); ok {
				m["RecordMode"] = "ClosedRecord"
			}
		}
	}
	_, _ = tr.SetConfig(ctx, "Record", arr)
	return c.EnableTimingRecord(ctx, channels)
}

// Reboot triggers an immediate device restart via OPMachine Action="Reboot".
func (c *Client) Reboot(ctx context.Context) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	_, err = tr.OpDev(ctx, "OPMachine", map[string]any{"Action": "Reboot"})
	return err
}

// ChangePassword updates the password for user (defaults to current client username).
func (c *Client) ChangePassword(ctx context.Context, newUser, newPass string) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	targetUser := strings.TrimSpace(newUser)
	if targetUser == "" {
		targetUser = c.username
	}
	if err := tr.ModifyPassword(ctx, targetUser, c.password, newPass); err != nil {
		return err
	}
	c.password = newPass
	return nil
}

// parseHexOrDecMB parses Xiongmai StorageInfo Partition TotalSpace/RemainSpace
// (typically hex string in MB like "0x0000EC00" = 60,416 MB, or float64).
func parseHexOrDecBytesFromMB(v any) int64 {
	switch val := v.(type) {
	case float64:
		return int64(val) * 1024 * 1024
	case int:
		return int64(val) * 1024 * 1024
	case string:
		s := strings.TrimSpace(val)
		if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
			if n, err := strconv.ParseUint(s[2:], 16, 64); err == nil {
				return int64(n) * 1024 * 1024
			}
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n * 1024 * 1024
		}
	}
	return 0
}

// StoragePartitionDetail captures one partition reported by Xiongmai StorageInfo.
type StoragePartitionDetail struct {
	PartNo        int    `json:"partNo"`
	LogicSerialNo int    `json:"logicSerialNo"`
	DriverType    int    `json:"driverType"` // raw DirverType: 0=ReadWrite, 1=ReadOnly, 2=Redundant, 3=Snapshot
	WorkMode      string `json:"workMode"`   // "ReadWrite" | "ReadOnly" | "Redundant" | "Snapshot"
	IsCurrent     bool   `json:"isCurrent"`
	Status        int    `json:"status"` // 0=OK, non-zero=error/unformatted
	TotalBytes    int64  `json:"totalBytes"`
	RemainBytes   int64  `json:"remainBytes"`
	UsedBytes     int64  `json:"usedBytes"`
	OldStartTime  string `json:"oldStartTime,omitempty"`
	OldEndTime    string `json:"oldEndTime,omitempty"`
	NewStartTime  string `json:"newStartTime,omitempty"`
	NewEndTime    string `json:"newEndTime,omitempty"`
}

// StorageDiskInfo captures one physical disk from Xiongmai StorageInfo.
type StorageDiskInfo struct {
	PhysicalNo   int                      `json:"physicalNo"`
	PartNumber   int                      `json:"partNumber"`
	ModelNumber  string                   `json:"modelNumber,omitempty"`
	SerialNumber string                   `json:"serialNumber,omitempty"`
	WorkMode     string                   `json:"workMode"`
	Status       int                      `json:"status"`
	TotalBytes   int64                    `json:"totalBytes"`
	RemainBytes  int64                    `json:"remainBytes"`
	UsedBytes    int64                    `json:"usedBytes"`
	Partitions   []StoragePartitionDetail `json:"partitions"`
}

func storageWorkModeFromDriverType(dt int) string {
	switch dt {
	case 1:
		return "ReadOnly"
	case 2:
		return "Redundant"
	case 3:
		return "Snapshot"
	default:
		return "ReadWrite"
	}
}

func normalizeStorageWorkModeForOP(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "readwrite", "rw", "read_write", "0":
		return "ReadWrite", nil
	case "readonly", "ro", "read_only", "1":
		return "ReadOnly", nil
	case "redundant", "redundancy", "2":
		return "Redundant", nil
	case "snapshot", "snap", "3":
		return "SnapShot", nil
	default:
		return "", fmt.Errorf("xiongmai: unsupported storage work mode %q (want ReadWrite, ReadOnly, Redundant, or Snapshot)", mode)
	}
}

// GetStorageInfoDetailed queries StorageInfo and parses full physical disk and
// partition metadata including the firmware "DirverType" field, timestamps,
// ModelNumber, SerialNumber, IsCurrent, and Status.
func (c *Client) GetStorageInfoDetailed(ctx context.Context) ([]StorageDiskInfo, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := tr.GetInfo(ctx, "StorageInfo")
	if err != nil {
		if isUnsupportedErr(err) {
			return []StorageDiskInfo{}, nil
		}
		return nil, err
	}
	rawArr, ok := resp["StorageInfo"].([]any)
	if !ok || len(rawArr) == 0 {
		return []StorageDiskInfo{}, nil
	}
	out := make([]StorageDiskInfo, 0, len(rawArr))
	for i, item := range rawArr {
		disk, ok := item.(map[string]any)
		if !ok {
			continue
		}
		physNo := intFieldAny(disk, "PlysicalNo", "PhysicalNo")
		if physNo == 0 && i > 0 {
			physNo = i
		}
		di := StorageDiskInfo{
			PhysicalNo:   physNo,
			PartNumber:   intFieldAny(disk, "PartNumber"),
			ModelNumber:  strings.TrimSpace(stringFieldAny(disk, "ModelNumber")),
			SerialNumber: strings.TrimSpace(stringFieldAny(disk, "SerialNumber")),
			WorkMode:     "ReadWrite",
		}
		parts, _ := disk["Partition"].([]any)
		var firstMode, currentMode string
		for pIdx, pRaw := range parts {
			pm, ok := pRaw.(map[string]any)
			if !ok {
				continue
			}
			dt := intFieldAny(pm, "DirverType", "DriverType")
			mode := storageWorkModeFromDriverType(dt)
			tot := parseHexOrDecBytesFromMB(pm["TotalSpace"])
			rem := parseHexOrDecBytesFromMB(pm["RemainSpace"])
			used := tot - rem
			if used < 0 {
				used = 0
			}
			st := intFieldAny(pm, "Status")
			isCur := boolFieldAny(pm, "IsCurrent")
			pDetail := StoragePartitionDetail{
				PartNo:        pIdx,
				LogicSerialNo: intFieldAny(pm, "LogicSerialNo"),
				DriverType:    dt,
				WorkMode:      mode,
				IsCurrent:     isCur,
				Status:        st,
				TotalBytes:    tot,
				RemainBytes:   rem,
				UsedBytes:     used,
				OldStartTime:  strings.TrimSpace(stringFieldAny(pm, "OldStartTime")),
				OldEndTime:    strings.TrimSpace(stringFieldAny(pm, "OldEndTime")),
				NewStartTime:  strings.TrimSpace(stringFieldAny(pm, "NewStartTime")),
				NewEndTime:    strings.TrimSpace(stringFieldAny(pm, "NewEndTime")),
			}
			di.Partitions = append(di.Partitions, pDetail)
			di.TotalBytes += tot
			di.RemainBytes += rem
			di.UsedBytes += used
			if firstMode == "" {
				firstMode = mode
			}
			if isCur {
				currentMode = mode
			}
			if st != 0 && di.Status == 0 {
				di.Status = st
			}
		}
		if di.TotalBytes <= 0 {
			continue
		}
		if currentMode != "" {
			di.WorkMode = currentMode
		} else if firstMode != "" {
			di.WorkMode = firstMode
		}
		out = append(out, di)
	}
	return out, nil
}

// GetStorageInfo queries StorageInfo and maps partitions to dahua.StorageDevice.
func (c *Client) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	disks, err := c.GetStorageInfoDetailed(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dahua.StorageDevice, 0, len(disks))
	for _, d := range disks {
		health := "Success"
		if d.Status != 0 {
			health = fmt.Sprintf("Status:%d", d.Status)
		}
		diskName := fmt.Sprintf("Disk-%d", d.PhysicalNo)
		workMode := d.WorkMode
		if workMode == "" {
			workMode = "ReadWrite"
		}
		out = append(out, dahua.StorageDevice{
			Name:  diskName,
			State: health,
			Details: []dahua.StorageDetail{
				{
					Path:       diskName,
					Type:       workMode,
					TotalBytes: d.TotalBytes,
					UsedBytes:  d.UsedBytes,
					IsError:    d.Status != 0,
				},
			},
		})
	}
	return out, nil
}

// SetStorageWorkMode changes a disk partition's work mode (ReadWrite, ReadOnly,
// Redundant, or Snapshot) via OPStorageManager Action="SetType".
func (c *Client) SetStorageWorkMode(ctx context.Context, physicalNo, partNo int, mode string) error {
	if physicalNo < 0 {
		return fmt.Errorf("xiongmai: invalid physicalNo %d", physicalNo)
	}
	if partNo < 0 {
		return fmt.Errorf("xiongmai: invalid partNo %d", partNo)
	}
	xmType, err := normalizeStorageWorkModeForOP(mode)
	if err != nil {
		return err
	}
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	_, err = tr.OpDev(ctx, "OPStorageManager", map[string]any{
		"Action":   "SetType",
		"PartNo":   partNo,
		"SerialNo": physicalNo,
		"Type":     xmType,
	})
	return err
}

// FormatStorage clears partition 0 of the specified disk ("Disk-0" -> PartNo 0, SerialNo 0).
func (c *Client) FormatStorage(ctx context.Context, name string) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	serialNo := 0
	trimmed := strings.TrimPrefix(strings.TrimSpace(name), "Disk-")
	if n, nerr := strconv.Atoi(trimmed); nerr == nil && n >= 0 {
		serialNo = n
	}
	_, err = tr.OpDev(ctx, "OPStorageManager", map[string]any{
		"Action":   "Clear",
		"PartNo":   0,
		"SerialNo": serialNo,
	})
	return err
}

// GetNetworkConfig reads NetWork.NetCommon + NetWork.NetDHCP + NetWork.NetDNS.
func (c *Client) GetNetworkConfig(ctx context.Context) (dahua.NetworkConfig, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return dahua.NetworkConfig{}, err
	}
	resp, err := tr.GetConfig(ctx, "NetWork.NetCommon")
	if err != nil {
		return dahua.NetworkConfig{}, err
	}
	nc, ok := resp["NetWork.NetCommon"].(map[string]any)
	if !ok {
		return dahua.NetworkConfig{}, fmt.Errorf("xiongmai: missing NetWork.NetCommon")
	}

	ip, _ := HexIPToDecIP(stringFieldAny(nc, "HostIP"))
	mask, _ := HexIPToDecIP(stringFieldAny(nc, "Submask"))
	gw, _ := HexIPToDecIP(stringFieldAny(nc, "GateWay"))
	mac := stringFieldAny(nc, "MAC")

	dhcpEnable := false
	if dResp, derr := tr.GetConfig(ctx, "NetWork.NetDHCP"); derr == nil {
		if arr, ok := dResp["NetWork.NetDHCP"].([]any); ok && len(arr) > 0 {
			if m0, ok := arr[0].(map[string]any); ok {
				dhcpEnable = boolFieldAny(m0, "Enable")
			}
		}
	}

	var dns []string
	if dnsResp, derr := tr.GetConfig(ctx, "NetWork.NetDNS"); derr == nil {
		if dm, ok := dnsResp["NetWork.NetDNS"].(map[string]any); ok {
			if d1, err := HexIPToDecIP(stringFieldAny(dm, "Address")); err == nil && d1 != "0.0.0.0" {
				dns = append(dns, d1)
			}
			if d2, err := HexIPToDecIP(stringFieldAny(dm, "SpareAddress")); err == nil && d2 != "0.0.0.0" {
				dns = append(dns, d2)
			}
		}
	}

	return dahua.NetworkConfig{
		DefaultInterface: "eth0",
		Interfaces: map[string]map[string]any{
			"eth0": {
				"DhcpEnable":      dhcpEnable,
				"IPAddress":       ip,
				"SubnetMask":      mask,
				"DefaultGateway":  gw,
				"DnsServers":      dns,
				"PhysicalAddress": strings.ToLower(mac),
			},
		},
	}, nil
}

// SetStaticIP updates NetWork.NetCommon, NetWork.NetDHCP, and NetWork.NetDNS.
func (c *Client) SetStaticIP(ctx context.Context, _ string, dhcpEnable bool, ip, mask, gateway string, dns []string) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	if !dhcpEnable {
		hexIP, err := DecIPToHexIP(ip)
		if err != nil {
			return err
		}
		hexMask, err := DecIPToHexIP(mask)
		if err != nil {
			return err
		}
		hexGW, err := DecIPToHexIP(gateway)
		if err != nil {
			return err
		}
		resp, err := tr.GetConfig(ctx, "NetWork.NetCommon")
		if err != nil {
			return err
		}
		nc, ok := resp["NetWork.NetCommon"].(map[string]any)
		if !ok {
			return fmt.Errorf("xiongmai: missing NetWork.NetCommon")
		}
		nc["HostIP"] = hexIP
		nc["Submask"] = hexMask
		nc["GateWay"] = hexGW
		if _, err := tr.SetConfig(ctx, "NetWork.NetCommon", nc); err != nil {
			return err
		}
	}

	if dResp, derr := tr.GetConfig(ctx, "NetWork.NetDHCP"); derr == nil {
		if arr, ok := dResp["NetWork.NetDHCP"].([]any); ok && len(arr) > 0 {
			if m0, ok := arr[0].(map[string]any); ok {
				m0["Enable"] = dhcpEnable
				_, _ = tr.SetConfig(ctx, "NetWork.NetDHCP", arr)
			}
		}
	}

	if len(dns) > 0 {
		if dnsResp, derr := tr.GetConfig(ctx, "NetWork.NetDNS"); derr == nil {
			if dm, ok := dnsResp["NetWork.NetDNS"].(map[string]any); ok {
				if h1, err := DecIPToHexIP(dns[0]); err == nil {
					dm["Address"] = h1
				}
				if len(dns) > 1 {
					if h2, err := DecIPToHexIP(dns[1]); err == nil {
						dm["SpareAddress"] = h2
					}
				}
				_, _ = tr.SetConfig(ctx, "NetWork.NetDNS", dm)
			}
		}
	}
	return nil
}

// FormatTimeZoneMin converts Xiongmai's System.TimeZone.timeMin (minutes West
// of UTC, e.g. -420 for UTC+7, +300 for UTC-5) to a canonical offset label.
func FormatTimeZoneMin(timeMin int) string {
	eastMin := -timeMin
	sign := "+"
	if eastMin < 0 {
		sign = "-"
		eastMin = -eastMin
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, eastMin/60, eastMin%60)
}

// ParseTimeZoneToMin resolves a timezone descriptor (e.g. "UTC+07:00",
// "GMT-05:00", "Bangkok") or numeric timezone value into Xiongmai's timeMin
// (minutes West of UTC, range [-840..840]).
func ParseTimeZoneToMin(tz int, desc string) (int, bool) {
	d := strings.TrimSpace(desc)
	if d != "" {
		low := strings.ToLower(d)
		switch {
		case strings.Contains(low, "bangkok"), strings.Contains(low, "hanoi"),
			strings.Contains(low, "ho_chi_minh"), strings.Contains(low, "ho chi minh"),
			strings.Contains(low, "saigon"), strings.Contains(low, "jakarta"):
			return -420, true
		case low == "utc" || low == "gmt":
			return 0, true
		}
		s := strings.ToUpper(d)
		s = strings.TrimPrefix(s, "UTC")
		s = strings.TrimPrefix(s, "GMT")
		s = strings.TrimSpace(s)
		if s != "" && (strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-") || (s[0] >= '0' && s[0] <= '9')) {
			signEast := 1
			if strings.HasPrefix(s, "-") {
				signEast = -1
				s = s[1:]
			} else if strings.HasPrefix(s, "+") {
				s = s[1:]
			}
			if hStr, mStr, ok := strings.Cut(s, ":"); ok {
				h, errH := strconv.Atoi(strings.TrimSpace(hStr))
				m, errM := strconv.Atoi(strings.TrimSpace(mStr))
				if errH == nil && errM == nil && h >= 0 && h <= 14 && m >= 0 && m <= 59 {
					return -signEast * (h*60 + m), true
				}
			} else if h, errH := strconv.Atoi(strings.TrimSpace(s)); errH == nil && h >= 0 && h <= 14 {
				return -signEast * h * 60, true
			}
		}
	}
	// Xiongmai native timeMin is in minutes West of UTC (e.g. -420, +300).
	if tz <= -60 && tz >= -840 || tz >= 60 && tz <= 840 {
		return tz, true
	}
	// Small signed hour offset (-12..14 excluding 0 when unset) -> convert hours East to timeMin.
	if tz != 0 && tz >= -12 && tz <= 14 && d == "" {
		return -tz * 60, true
	}
	return 0, false
}

// GetTimeConfig queries OPTimeQuery, NetWork.NetNTP, and System.TimeZone.
func (c *Client) GetTimeConfig(ctx context.Context) (dahua.TimeConfig, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return dahua.TimeConfig{}, err
	}
	var out dahua.TimeConfig
	if tResp, terr := tr.OpDev(ctx, "OPTimeQuery", nil); terr == nil {
		out.CurrentTime = strings.TrimSpace(stringFieldAny(tResp, "OPTimeQuery"))
	}
	if nResp, nerr := tr.GetConfig(ctx, "NetWork.NetNTP"); nerr == nil {
		if nm, ok := nResp["NetWork.NetNTP"].(map[string]any); ok {
			out.NTPEnable = boolFieldAny(nm, "Enable")
			out.UpdatePeriod = intFieldAny(nm, "UpdatePeriod")
			if srv, ok := nm["Server"].(map[string]any); ok {
				out.NTPAddress = stringFieldAny(srv, "Name")
				if p := intFieldAny(srv, "Port"); p > 0 {
					out.NTPPort = p
				}
			}
			// Fallback if System.TimeZone is unavailable: some IPCs store timeMin on NetNTP.
			tzMin := intFieldAny(nm, "TimeZone")
			if tzMin <= -60 || tzMin >= 60 {
				out.TimeZone = tzMin
				out.TimeZoneDesc = FormatTimeZoneMin(tzMin)
			}
		}
	}
	// Authoritative timezone on live Xiongmai NVR/IPC: System.TimeZone.timeMin
	// (minutes West of UTC, e.g. -420 = UTC+07:00).
	if tzResp, tzErr := tr.GetConfig(ctx, "System.TimeZone"); tzErr == nil {
		if tzMap, ok := tzResp["System.TimeZone"].(map[string]any); ok {
			if rawMin, exists := tzMap["timeMin"]; exists {
				if timeMin, ok := parseIntOrHex(rawMin); ok {
					out.TimeZone = timeMin
					out.TimeZoneDesc = FormatTimeZoneMin(timeMin)
				}
			}
		}
	}
	return out, nil
}

// SetTimeConfig sets device clock (OPTimeSetting), NetWork.NetNTP, and/or System.TimeZone.timeMin.
func (c *Client) SetTimeConfig(ctx context.Context, cfg dahua.TimeConfig) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	if cfg.NTPAddress != "" || cfg.NTPEnable || cfg.NTPPort > 0 || cfg.UpdatePeriod > 0 {
		if nResp, nerr := tr.GetConfig(ctx, "NetWork.NetNTP"); nerr == nil {
			if nm, ok := nResp["NetWork.NetNTP"].(map[string]any); ok {
				nm["Enable"] = cfg.NTPEnable
				if cfg.UpdatePeriod > 0 {
					nm["UpdatePeriod"] = cfg.UpdatePeriod
				}
				srv, _ := nm["Server"].(map[string]any)
				if srv == nil {
					srv = map[string]any{}
					nm["Server"] = srv
				}
				if cfg.NTPAddress != "" {
					srv["Name"] = cfg.NTPAddress
				}
				if cfg.NTPPort > 0 {
					srv["Port"] = cfg.NTPPort
				}
				if _, werr := tr.SetConfig(ctx, "NetWork.NetNTP", nm); werr != nil && !isUnsupportedErr(werr) {
					return werr
				}
			}
		} else if !isUnsupportedErr(nerr) && cfg.NTPAddress != "" {
			return nerr
		}
	}
	if timeMin, ok := ParseTimeZoneToMin(cfg.TimeZone, cfg.TimeZoneDesc); ok {
		tzMap := map[string]any{"FirstUserTimeZone": false}
		if tzResp, tzErr := tr.GetConfig(ctx, "System.TimeZone"); tzErr == nil {
			if existing, ok := tzResp["System.TimeZone"].(map[string]any); ok {
				tzMap = existing
			}
		}
		tzMap["timeMin"] = timeMin
		if _, werr := tr.SetConfig(ctx, "System.TimeZone", tzMap); werr != nil && !isUnsupportedErr(werr) {
			return werr
		}
	}
	if strings.TrimSpace(cfg.CurrentTime) != "" {
		ts := strings.ReplaceAll(strings.TrimSpace(cfg.CurrentTime), "T", " ")
		if t, perr := time.Parse("2006-01-02 15:04:05", ts); perr == nil {
			ts = t.Format("2006-01-02 15:04:05")
		}
		if _, err := tr.OpDev(ctx, "OPTimeSetting", ts); err != nil {
			return err
		}
	}
	return nil
}

var xmShortWeekdays = [8]string{
	"Everyday", "Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday",
}

var xmEveryWeekdays = [8]string{
	"Everyday", "EverySunday", "EveryMonday", "EveryTuesday", "EveryWednesday", "EveryThursday", "EveryFriday", "EverySaturday",
}

func parseXMAutoRebootDay(dayStr string) (enable bool, day int) {
	s := strings.ToLower(strings.TrimSpace(dayStr))
	switch s {
	case "", "never":
		return false, 0
	case "everyday":
		return true, dahua.AutoRebootEveryday
	case "sunday", "everysunday":
		return true, 1
	case "monday", "everymonday":
		return true, 2
	case "tuesday", "everytuesday":
		return true, 3
	case "wednesday", "everywednesday":
		return true, 4
	case "thursday", "everythursday":
		return true, 5
	case "friday", "everyfriday":
		return true, 6
	case "saturday", "everysaturday":
		return true, 7
	default:
		return false, 0
	}
}

func formatXMAutoRebootDay(enable bool, day int, useEveryPrefix bool) string {
	if !enable {
		return "Never"
	}
	if day == 0 || day == 8 || day < 0 || day > 7 {
		return "Everyday"
	}
	if useEveryPrefix {
		return xmEveryWeekdays[day]
	}
	return xmShortWeekdays[day]
}

// GetAutoReboot reads General.AutoMaintain, supporting both short weekday names
// ("Tuesday", "Never", "Everyday") and legacy "Every*" names ("EveryTuesday").
func (c *Client) GetAutoReboot(ctx context.Context) (dahua.AutoReboot, error) {
	tr, err := c.Transport(ctx)
	if err != nil {
		return dahua.AutoReboot{}, err
	}
	resp, err := tr.GetConfig(ctx, "General.AutoMaintain")
	if err != nil {
		return dahua.AutoReboot{}, err
	}
	am, ok := resp["General.AutoMaintain"].(map[string]any)
	if !ok {
		return dahua.AutoReboot{}, fmt.Errorf("xiongmai: missing General.AutoMaintain")
	}
	dayStr := stringFieldAny(am, "AutoRebootDay")
	enable, dayIdx := parseXMAutoRebootDay(dayStr)
	return dahua.AutoReboot{
		Enable: enable,
		Day:    dayIdx,
		Hour:   intFieldAny(am, "AutoRebootHour"),
		Minute: intFieldAny(am, "AutoRebootMinute"),
	}, nil
}

// SetAutoReboot writes General.AutoMaintain via lossless read-modify-write,
// preserving the device's weekday naming style ("Tuesday" vs "EveryTuesday")
// and sibling fields such as AutoDeleteFilesDays.
func (c *Client) SetAutoReboot(ctx context.Context, ar dahua.AutoReboot) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	resp, err := tr.GetConfig(ctx, "General.AutoMaintain")
	if err != nil {
		return err
	}
	am, ok := resp["General.AutoMaintain"].(map[string]any)
	if !ok {
		am = map[string]any{}
	}
	origDay := strings.TrimSpace(stringFieldAny(am, "AutoRebootDay"))
	origLow := strings.ToLower(origDay)
	useEveryPrefix := strings.HasPrefix(origLow, "every") && origLow != "everyday"

	am["AutoRebootDay"] = formatXMAutoRebootDay(ar.Enable, ar.Day, useEveryPrefix)
	am["AutoRebootHour"] = ar.Hour
	if _, hadMin := am["AutoRebootMinute"]; hadMin || ar.Minute > 0 {
		am["AutoRebootMinute"] = ar.Minute
	}
	_, err = tr.SetConfig(ctx, "General.AutoMaintain", am)
	return err
}

func parsePTZPresetCall(code string, speed int) (xmCmd string, preset int, isPreset bool, err error) {
	raw := strings.TrimSpace(code)
	base := raw
	explicitPreset := 0
	if idx := strings.IndexByte(raw, ':'); idx >= 0 {
		base = strings.TrimSpace(raw[:idx])
		pStr := strings.TrimSpace(raw[idx+1:])
		if pStr != "" {
			n, perr := strconv.Atoi(pStr)
			if perr != nil {
				return "", 0, true, fmt.Errorf("xiongmai PTZ: invalid preset number %q", pStr)
			}
			explicitPreset = n
		}
	}
	switch strings.ToLower(base) {
	case "gotopreset":
		xmCmd = "GotoPreset"
		isPreset = true
	case "setpreset":
		xmCmd = "SetPreset"
		isPreset = true
	case "clearpreset", "removepreset", "deletepreset":
		xmCmd = "ClearPreset"
		isPreset = true
	default:
		return "", 0, false, nil
	}
	preset = explicitPreset
	if preset == 0 {
		preset = speed
	}
	if preset < 1 || preset > 255 {
		return "", 0, true, fmt.Errorf("xiongmai PTZ %s: preset %d out of range 1..255", xmCmd, preset)
	}
	return xmCmd, preset, true, nil
}

// PTZMove maps standard kspcam PTZ direction, zoom/focus/iris, and preset
// commands (GotoPreset, SetPreset, ClearPreset, presets 1..255) to Xiongmai OPPTZControl.
func (c *Client) PTZMove(ctx context.Context, channel int, code string, speed int, start bool) error {
	tr, err := c.Transport(ctx)
	if err != nil {
		return err
	}
	if xmCmd, preset, isPreset, perr := parsePTZPresetCall(code, speed); isPreset {
		if perr != nil {
			return perr
		}
		_, err = tr.PTZ(ctx, map[string]any{
			"Command": xmCmd,
			"Parameter": map[string]any{
				"AUX":      map[string]any{"Number": 0, "Status": "Off"},
				"Channel":  channel,
				"MenuOpts": "Enter",
				"POINT":    map[string]any{"bottom": 0, "left": 0, "right": 0, "top": 0},
				"Pattern":  "SetBegin",
				"Preset":   preset,
				"Step":     0,
				"Tour":     0,
			},
		})
		return err
	}

	if speed <= 0 {
		speed = 4
	}
	if speed > 8 {
		speed = 8
	}
	xmCmd := mapPTZCommand(code)
	step := speed
	if !start {
		step = 0
	}
	_, err = tr.PTZ(ctx, map[string]any{
		"Command": xmCmd,
		"Parameter": map[string]any{
			"AUX":      map[string]any{"Number": 0, "Status": "Off"},
			"Channel":  channel,
			"MenuOpts": "Enter",
			"POINT":    map[string]any{"bottom": 0, "left": 0, "right": 0, "top": 0},
			"Pattern":  "SetBegin",
			"Preset":   65535,
			"Step":     step,
			"Tour":     0,
		},
	})
	return err
}

func mapPTZCommand(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "up":
		return "DirectionUp"
	case "down":
		return "DirectionDown"
	case "left":
		return "DirectionLeft"
	case "right":
		return "DirectionRight"
	case "leftup":
		return "DirectionLeftUp"
	case "rightup":
		return "DirectionRightUp"
	case "leftdown":
		return "DirectionLeftDown"
	case "rightdown":
		return "DirectionRightDown"
	case "zoomtele", "zoomin":
		return "ZoomTile"
	case "zoomwide", "zoomout":
		return "ZoomWide"
	case "focusnear":
		return "FocusNear"
	case "focusfar":
		return "FocusFar"
	case "irislarge", "irisopen":
		return "IrisLarge"
	case "irissmall", "irisclose":
		return "IrisSmall"
	default:
		return code
	}
}

func isUnsupportedErr(err error) bool {
	return err != nil && errors.Is(err, ErrUnsupported)
}

func isAuthorityDeniedErr(err error) bool {
	return err != nil && errors.Is(err, ErrAuthorityDenied)
}
