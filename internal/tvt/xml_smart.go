package tvt

import (
	"context"
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// DiskSMARTInfo aggregates NVMS-9000 storage metadata, live disk status,
// S.M.A.R.T. attributes, thermal reading, and derived health classification
// ("healthy" | "warning" | "critical") for one physical disk.
type DiskSMARTInfo struct {
	ID                   string                 `json:"id"`
	Name                 string                 `json:"name"`
	SlotIndex            int                    `json:"slotIndex,omitempty"`
	InterfaceType        string                 `json:"interfaceType,omitempty"`
	Model                string                 `json:"model,omitempty"`
	Serial               string                 `json:"serial,omitempty"`
	Firmware             string                 `json:"firmware,omitempty"`
	WorkGroup            string                 `json:"workGroup,omitempty"`
	DiskStatus           string                 `json:"diskStatus,omitempty"`
	EncryptStatus        string                 `json:"encryptStatus,omitempty"`
	HealthStatusRaw      string                 `json:"healthStatusRaw,omitempty"`
	Health               string                 `json:"health"` // "healthy" | "warning" | "critical"
	HealthReason         string                 `json:"healthReason,omitempty"`
	Warnings             []string               `json:"warnings,omitempty"`
	CapacityMB           int64                  `json:"capacityMB"`
	FreeSpaceMB          int64                  `json:"freeSpaceMB"`
	UsedMB               int64                  `json:"usedMB"`
	PowerOnDays          int                    `json:"powerOnDays,omitempty"`
	PowerOnHours         int64                  `json:"powerOnHours,omitempty"`
	TemperatureC         int                    `json:"temperatureC,omitempty"`
	ReallocatedSectors   int64                  `json:"reallocatedSectors,omitempty"`
	PendingSectors       int64                  `json:"pendingSectors,omitempty"`
	UncorrectableSectors int64                  `json:"uncorrectableSectors,omitempty"`
	ReadErrorRate        int64                  `json:"readErrorRate,omitempty"`
	CRCErrors            int64                  `json:"crcErrors,omitempty"`
	SmartSupported       bool                   `json:"smartSupported"`
	RecStartDate         string                 `json:"recStartDate,omitempty"`
	RecEndDate           string                 `json:"recEndDate,omitempty"`
	Attributes           []dahua.SMARTAttribute `json:"attributes,omitempty"`
}

func parseSMARTAttrID(raw string) int {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		if v, err := strconv.ParseInt(s[2:], 16, 32); err == nil {
			return int(v)
		}
	}
	if v, err := strconv.Atoi(s); err == nil {
		return v
	}
	if v, err := strconv.ParseInt(s, 16, 32); err == nil {
		return int(v)
	}
	return 0
}

func smartAttrStandardName(id int) string {
	switch id {
	case 1:
		return "Raw_Read_Error_Rate"
	case 3:
		return "Spin_Up_Time"
	case 4:
		return "Start_Stop_Count"
	case 5:
		return "Reallocated_Sector_Ct"
	case 7:
		return "Seek_Error_Rate"
	case 9:
		return "Power_On_Hours"
	case 10:
		return "Spin_Retry_Count"
	case 12:
		return "Power_Cycle_Count"
	case 184:
		return "End-to-End_Error"
	case 187:
		return "Reported_Uncorrect"
	case 188:
		return "Command_Timeout"
	case 190:
		return "Airflow_Temperature_Cel"
	case 192:
		return "Power-Off_Retract_Count"
	case 193:
		return "Load_Cycle_Count"
	case 194:
		return "Temperature_Celsius"
	case 196:
		return "Reallocated_Event_Count"
	case 197:
		return "Current_Pending_Sector"
	case 198:
		return "Offline_Uncorrectable"
	case 199:
		return "UDMA_CRC_Error_Count"
	case 200:
		return "Multi_Zone_Error_Rate"
	default:
		if id > 0 {
			return fmt.Sprintf("SMART_%d", id)
		}
		return ""
	}
}

func decodeSMARTRawTempC(raw int64) int {
	if raw > 0 && raw < 150 {
		return int(raw)
	}
	low := int(raw & 0xFF)
	if low > 0 && low < 150 {
		return low
	}
	return 0
}

// queryAllDisksHealthStatus calls POST /queryAllDisksHealthStatus and returns
// a map of opaque diskId -> raw health string (e.g. "normal", "advisory", "warning").
func (c *Client) queryAllDisksHealthStatus(ctx context.Context) (map[string]string, error) {
	data, err := c.CallXML(ctx, "queryAllDisksHealthStatus", "")
	if err != nil {
		return nil, err
	}
	type rawHealthItem struct {
		ID           string `xml:"id,attr"`
		DiskID       string `xml:"diskId"`
		HealthStatus string `xml:"healthStatus"`
		Status       string `xml:"status"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items    []rawHealthItem `xml:"item"`
			DiskList struct {
				Items []rawHealthItem `xml:"item"`
			} `xml:"diskList"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, err
	}
	if err := xmlStatusErr("queryAllDisksHealthStatus", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	items := env.Content.Items
	if len(items) == 0 {
		items = env.Content.DiskList.Items
	}
	out := make(map[string]string, len(items))
	for _, it := range items {
		id := strings.TrimSpace(it.ID)
		if id == "" {
			id = strings.TrimSpace(it.DiskID)
		}
		if id == "" {
			continue
		}
		hs := strings.TrimSpace(it.HealthStatus)
		if hs == "" {
			hs = strings.TrimSpace(it.Status)
		}
		out[id] = hs
	}
	return out, nil
}

type diskSmartPayload struct {
	DiskStatus   string
	PowerOnDays  int
	PowerOnHours int64
	TemperatureC int
	Attributes   []dahua.SMARTAttribute
}

func (c *Client) queryDiskSmartInfo(ctx context.Context, diskID string) (*diskSmartPayload, error) {
	data, err := c.CallXML(ctx, "queryDiskSmartInfo", fmt.Sprintf(`<condition><diskId>%s</diskId></condition>`, xmlEscapeText(diskID)))
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			DiskStatus   string `xml:"diskStatus"`
			PowerOnDays  string `xml:"powerOnDays"`
			PowerOnHours string `xml:"powerOnHours"`
			Temperature  string `xml:"temperature"`
			SmartItems   struct {
				Items []struct {
					ID          string `xml:"id,attr"`
					Name        string `xml:"name"`
					Value       string `xml:"value"`
					WorstValue  string `xml:"worstValue"`
					Threshold   string `xml:"threshold"`
					RawValue    string `xml:"rawValue"`
					SmartStatus string `xml:"smartStatus"`
				} `xml:"item"`
			} `xml:"smartItems"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, err
	}
	if err := xmlStatusErr("queryDiskSmartInfo", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	out := &diskSmartPayload{
		DiskStatus:   strings.TrimSpace(env.Content.DiskStatus),
		PowerOnDays:  parseFlexibleInt(env.Content.PowerOnDays),
		PowerOnHours: parseFlexibleInt64(env.Content.PowerOnHours),
		TemperatureC: parseFlexibleInt(env.Content.Temperature),
		Attributes:   make([]dahua.SMARTAttribute, 0, len(env.Content.SmartItems.Items)),
	}
	for _, it := range env.Content.SmartItems.Items {
		id := parseSMARTAttrID(it.ID)
		nm := strings.TrimSpace(it.Name)
		if nm == "" {
			nm = smartAttrStandardName(id)
		}
		out.Attributes = append(out.Attributes, dahua.SMARTAttribute{
			ID:        id,
			Name:      nm,
			Value:     parseFlexibleInt(it.Value),
			Worst:     parseFlexibleInt(it.WorstValue),
			Threshold: parseFlexibleInt(it.Threshold),
			Raw:       parseFlexibleInt64(it.RawValue),
			Status:    strings.TrimSpace(it.SmartStatus),
		})
	}
	return out, nil
}

type diskHealthDetailPayload struct {
	HealthStatus string
	TemperatureC int
	PowerOnDays  int
	Model        string
	Serial       string
	Firmware     string
}

func (c *Client) queryDiskHealthDetailInfo(ctx context.Context, diskID string) (*diskHealthDetailPayload, error) {
	data, err := c.CallXML(ctx, "queryDiskHealthDetailInfo", fmt.Sprintf(`<condition><diskId>%s</diskId></condition>`, xmlEscapeText(diskID)))
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			HealthStatus string `xml:"healthStatus"`
			Status       string `xml:"status"`
			Temperature  string `xml:"temperature"`
			PowerOnDays  string `xml:"powerOnDays"`
			Model        string `xml:"model"`
			SerialNum    string `xml:"serialNum"`
			Firmware     string `xml:"firmwareVersion"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, err
	}
	if err := xmlStatusErr("queryDiskHealthDetailInfo", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	hs := strings.TrimSpace(env.Content.HealthStatus)
	if hs == "" {
		hs = strings.TrimSpace(env.Content.Status)
	}
	return &diskHealthDetailPayload{
		HealthStatus: hs,
		TemperatureC: parseFlexibleInt(env.Content.Temperature),
		PowerOnDays:  parseFlexibleInt(env.Content.PowerOnDays),
		Model:        strings.TrimSpace(env.Content.Model),
		Serial:       strings.TrimSpace(env.Content.SerialNum),
		Firmware:     strings.TrimSpace(env.Content.Firmware),
	}, nil
}

// GetDisksSMART aggregates NVMS-9000 storage metadata, live disk status,
// per-disk S.M.A.R.T. attributes (queryDiskSmartInfo), fleet health status
// (queryAllDisksHealthStatus), and detailed health info (queryDiskHealthDetailInfo).
func (c *Client) GetDisksSMART(ctx context.Context) ([]DiskSMARTInfo, error) {
	storage, err := c.GetStorageDevInfo(ctx)
	if err != nil {
		return nil, err
	}
	statusMap, _ := c.GetDiskStatus(ctx)
	healthMap, _ := c.queryAllDisksHealthStatus(ctx)

	out := make([]DiskSMARTInfo, 0, len(storage.Disks))
	for _, d := range storage.Disks {
		capMB := int64(d.SizeMB)
		freeMB := int64(d.FreeSpaceMB)
		usedMB := capMB - freeMB
		if usedMB < 0 {
			usedMB = 0
		}
		info := DiskSMARTInfo{
			ID:            d.ID,
			Name:          d.Name,
			SlotIndex:     d.SlotIndex,
			InterfaceType: d.InterfaceType,
			Model:         d.Model,
			Serial:        d.SerialNum,
			Firmware:      d.Firmware,
			DiskStatus:    d.DiskStatus,
			EncryptStatus: d.EncryptStatus,
			CapacityMB:    capMB,
			FreeSpaceMB:   freeMB,
			UsedMB:        usedMB,
			RecStartDate:  d.RecStartDate,
			RecEndDate:    d.RecEndDate,
		}
		if ds, ok := statusMap[d.ID]; ok {
			if ds.DiskStatus != "" {
				info.DiskStatus = ds.DiskStatus
			}
			if ds.DiskEncryptStatus != "" {
				info.EncryptStatus = ds.DiskEncryptStatus
			}
			if ds.Property != "" {
				d.Property = ds.Property
			}
		}
		workType, _, _ := mapNVMSDiskWorkType(info.DiskStatus, d.Property)
		info.WorkGroup = workType

		if hs, ok := healthMap[d.ID]; ok && hs != "" {
			info.HealthStatusRaw = hs
		}

		if sm, serr := c.queryDiskSmartInfo(ctx, d.ID); serr == nil && sm != nil {
			info.SmartSupported = true
			if sm.DiskStatus != "" && info.DiskStatus == "" {
				info.DiskStatus = sm.DiskStatus
			} else if sm.DiskStatus != "" && (strings.EqualFold(sm.DiskStatus, "bad") || strings.EqualFold(sm.DiskStatus, "warning")) {
				info.DiskStatus = sm.DiskStatus
			}
			if sm.PowerOnDays > 0 {
				info.PowerOnDays = sm.PowerOnDays
			}
			if sm.PowerOnHours > 0 {
				info.PowerOnHours = sm.PowerOnHours
			}
			if sm.TemperatureC > 0 {
				info.TemperatureC = sm.TemperatureC
			}
			info.Attributes = sm.Attributes
			hasTemp194 := false
			for _, a := range sm.Attributes {
				switch a.ID {
				case 1:
					info.ReadErrorRate = a.Raw
				case 5:
					info.ReallocatedSectors = a.Raw
				case 9:
					if info.PowerOnHours == 0 && a.Raw > 0 {
						info.PowerOnHours = a.Raw
					}
				case 187:
					if a.Raw > info.UncorrectableSectors {
						info.UncorrectableSectors = a.Raw
					}
				case 190:
					if !hasTemp194 && info.TemperatureC == 0 {
						info.TemperatureC = decodeSMARTRawTempC(a.Raw)
					}
				case 194:
					hasTemp194 = true
					if info.TemperatureC == 0 {
						info.TemperatureC = decodeSMARTRawTempC(a.Raw)
					}
				case 196:
					if info.ReallocatedSectors == 0 && a.Raw > 0 {
						info.ReallocatedSectors = a.Raw
					}
				case 197:
					info.PendingSectors = a.Raw
				case 198:
					if a.Raw > info.UncorrectableSectors {
						info.UncorrectableSectors = a.Raw
					}
				case 199:
					info.CRCErrors = a.Raw
				}
			}
		}

		if hd, herr := c.queryDiskHealthDetailInfo(ctx, d.ID); herr == nil && hd != nil {
			if hd.HealthStatus != "" && info.HealthStatusRaw == "" {
				info.HealthStatusRaw = hd.HealthStatus
			}
			if hd.TemperatureC > 0 && info.TemperatureC == 0 {
				info.TemperatureC = hd.TemperatureC
			}
			if hd.PowerOnDays > 0 && info.PowerOnDays == 0 {
				info.PowerOnDays = hd.PowerOnDays
			}
			if hd.Model != "" && info.Model == "" {
				info.Model = hd.Model
			}
			if hd.Serial != "" && info.Serial == "" {
				info.Serial = hd.Serial
			}
			if hd.Firmware != "" && info.Firmware == "" {
				info.Firmware = hd.Firmware
			}
		}

		if info.PowerOnHours == 0 && info.PowerOnDays > 0 {
			info.PowerOnHours = int64(info.PowerOnDays) * 24
		}

		ClassifyDiskSMARTHealth(&info)
		out = append(out, info)
	}
	return out, nil
}

// ClassifyDiskSMARTHealth derives Health ("healthy" | "warning" | "critical")
// and Warnings/HealthReason consistently with kspcam's fleet HDD health rules.
func ClassifyDiskSMARTHealth(info *DiskSMARTInfo) {
	status := dahua.HDDHealthHealthy
	var warnings []string
	elevate := func(level, reason string) {
		warnings = append(warnings, reason)
		if level == dahua.HDDHealthCritical {
			status = dahua.HDDHealthCritical
		} else if level == dahua.HDDHealthWarning && status == dahua.HDDHealthHealthy {
			status = dahua.HDDHealthWarning
		}
	}

	dsLower := strings.ToLower(strings.TrimSpace(info.DiskStatus))
	switch {
	case strings.Contains(dsLower, "bad") || strings.Contains(dsLower, "error") ||
		strings.Contains(dsLower, "fail") || strings.Contains(dsLower, "damage") ||
		strings.Contains(dsLower, "offline") || strings.Contains(dsLower, "broken"):
		elevate(dahua.HDDHealthCritical, "disk_status:"+dsLower)
	case strings.Contains(dsLower, "warning") || strings.Contains(dsLower, "advisory") ||
		strings.Contains(dsLower, "unformat"):
		elevate(dahua.HDDHealthWarning, "disk_status:"+dsLower)
	}

	hsLower := strings.ToLower(strings.TrimSpace(info.HealthStatusRaw))
	switch {
	case strings.Contains(hsLower, "bad") || strings.Contains(hsLower, "critical") ||
		strings.Contains(hsLower, "fail") || strings.Contains(hsLower, "error"):
		elevate(dahua.HDDHealthCritical, "disk_health:"+hsLower)
	case strings.Contains(hsLower, "warning") || strings.Contains(hsLower, "advisory"):
		elevate(dahua.HDDHealthWarning, "disk_health:"+hsLower)
	}

	if info.TemperatureC >= 60 {
		elevate(dahua.HDDHealthCritical, fmt.Sprintf("critical_temperature:%dC", info.TemperatureC))
	} else if info.TemperatureC >= 55 {
		elevate(dahua.HDDHealthWarning, fmt.Sprintf("high_temperature:%dC", info.TemperatureC))
	}

	if info.UncorrectableSectors > 0 {
		elevate(dahua.HDDHealthCritical, fmt.Sprintf("uncorrectable_sectors:%d", info.UncorrectableSectors))
	}
	if info.ReallocatedSectors >= 100 {
		elevate(dahua.HDDHealthCritical, fmt.Sprintf("reallocated_sectors:%d", info.ReallocatedSectors))
	} else if info.ReallocatedSectors > 0 {
		elevate(dahua.HDDHealthWarning, fmt.Sprintf("reallocated_sectors:%d", info.ReallocatedSectors))
	}
	if info.PendingSectors >= 10 {
		elevate(dahua.HDDHealthCritical, fmt.Sprintf("pending_sectors:%d", info.PendingSectors))
	} else if info.PendingSectors > 0 {
		elevate(dahua.HDDHealthWarning, fmt.Sprintf("pending_sectors:%d", info.PendingSectors))
	}

	for _, a := range info.Attributes {
		if a.Threshold > 0 && a.Value > 0 && a.Value <= a.Threshold {
			elevate(dahua.HDDHealthCritical, fmt.Sprintf("smart_threshold_breach:id%d", a.ID))
		}
		al := strings.ToLower(strings.TrimSpace(a.Status))
		switch {
		case strings.Contains(al, "bad") || strings.Contains(al, "fail") ||
			strings.Contains(al, "critical") || strings.Contains(al, "abnormal"):
			elevate(dahua.HDDHealthCritical, fmt.Sprintf("smart_attr_status:id%d:%s", a.ID, al))
		case strings.Contains(al, "warn") || strings.Contains(al, "advisory"):
			elevate(dahua.HDDHealthWarning, fmt.Sprintf("smart_attr_status:id%d:%s", a.ID, al))
		}
	}

	info.Health = status
	info.Warnings = warnings
	if len(warnings) > 0 {
		info.HealthReason = strings.Join(warnings, "; ")
	} else {
		info.HealthReason = ""
	}
}
