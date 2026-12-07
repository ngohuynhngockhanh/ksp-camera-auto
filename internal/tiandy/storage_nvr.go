package tiandy

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// ============================================================================
// Storage: HDD / SD List, SMART Health, Format, Policy, Quota & Work Mode
// ============================================================================

// HDDInfo holds one parsed <hdd> entry from /ISAPI/ContentMgmt/Storage/hdd/.
type HDDInfo struct {
	ID           string `xml:"id"`
	Name         string `xml:"hddName"`
	Path         string `xml:"hddPath"`
	Type         string `xml:"hddType"`  // SATA | SD | NAS | USB
	Status       string `xml:"status"`   // ok | unformatted | error | sleeping
	CapacityMB   int64  `xml:"capacity"` // MB
	FreeSpaceMB  int64  `xml:"freeSpace"`
	Property     string `xml:"property"` // RW | RO | Redundancy
	Model        string `xml:"model"`
	Serial       string `xml:"serialNumber"`
	Firmware     string `xml:"firmwareVersion"`
	Group        string `xml:"group"`
	TemperatureC int    `xml:"temperature"`
}

// HDDSmartAttr holds one S.M.A.R.T. attribute from SMARTTest/status.
type HDDSmartAttr struct {
	ID        int
	Name      string
	Value     int
	Worst     int
	Threshold int
	Raw       int64
	Status    string
}

// HDDSmartStatus holds parsed SMART health for one disk.
type HDDSmartStatus struct {
	Supported            bool
	TemperatureC         int
	PowerOnHours         int64
	ReallocatedSectors   int64
	PendingSectors       int64
	UncorrectableSectors int64
	CRCErrors            int64
	Health               string // "healthy" | "warning" | "critical"
	Attributes           []HDDSmartAttr
}

// StoragePolicy mirrors GET/PUT /CGI/ContentMgmt/Storage/Policy.
type StoragePolicy struct {
	Overwrite bool // true = recycle/overwrite when full, false = stop
	RawXML    string
}

// StorageQuota mirrors GET/PUT /CGI/ContentMgmt/Storage/quota/1.
type StorageQuota struct {
	Supported bool
	PicRatio  int
	RecRatio  int
	RawXML    string
}

// GetHDDList reads /ISAPI/ContentMgmt/Storage/hdd/ (fallback /CGI/ContentMgmt/Storage/hdd/).
// Diskless IPCs return bare `<hddList/>` -> empty slice + nil error.
func (c *Client) GetHDDList(ctx context.Context) ([]HDDInfo, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/ContentMgmt/Storage/hdd/", nil)
	if err != nil && isNotFoundOrUnsupported(err) {
		data, err = c.Do(ctx, http.MethodGet, "/CGI/ContentMgmt/Storage/hdd/", nil)
	}
	if err != nil {
		return nil, err
	}
	var direct struct {
		Items []HDDInfo `xml:"hdd"`
	}
	_ = xml.Unmarshal(data, &direct)
	if len(direct.Items) > 0 {
		return direct.Items, nil
	}
	var nested struct {
		Items []HDDInfo `xml:"hddList>hdd"`
	}
	_ = xml.Unmarshal(data, &nested)
	if nested.Items == nil {
		return []HDDInfo{}, nil
	}
	return nested.Items, nil
}

// GetHDDSmartStatus reads /ISAPI/ContentMgmt/Storage/hdd/{id}/SMARTTest/status.
func (c *Client) GetHDDSmartStatus(ctx context.Context, diskID string) (HDDSmartStatus, error) {
	diskID = strings.TrimSpace(diskID)
	if diskID == "" {
		diskID = "1"
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/ISAPI/ContentMgmt/Storage/hdd/%s/SMARTTest/status", diskID), nil)
	if err != nil {
		return HDDSmartStatus{}, err
	}
	st := HDDSmartStatus{
		Supported:    true,
		Health:       dahua.HDDHealthHealthy,
		TemperatureC: parseIntLoose(firstNonEmpty(xmlField(data, "temperature"), xmlField(data, "temp"))),
		PowerOnHours: int64(parseIntLoose(firstNonEmpty(xmlField(data, "powerOnHours"), xmlField(data, "allEvaluatedTime")))),
	}
	type attrXML struct {
		ID        int    `xml:"id"`
		Name      string `xml:"name"`
		Value     int    `xml:"value"`
		Worst     int    `xml:"worst"`
		Threshold int    `xml:"threshold"`
		Raw       int64  `xml:"rawValue"`
		Status    string `xml:"status"`
	}
	var parsed struct {
		Attrs []attrXML `xml:"SMARTAttributeList>SMARTAttribute"`
	}
	_ = xml.Unmarshal(data, &parsed)
	for _, a := range parsed.Attrs {
		st.Attributes = append(st.Attributes, HDDSmartAttr{
			ID: a.ID, Name: a.Name, Value: a.Value, Worst: a.Worst, Threshold: a.Threshold, Raw: a.Raw, Status: a.Status,
		})
		switch a.ID {
		case 5:
			st.ReallocatedSectors = a.Raw
		case 9:
			if st.PowerOnHours == 0 {
				st.PowerOnHours = a.Raw
			}
		case 194:
			if st.TemperatureC == 0 {
				st.TemperatureC = int(a.Raw & 0xFF)
			}
		case 197:
			st.PendingSectors = a.Raw
		case 198:
			st.UncorrectableSectors = a.Raw
		case 199:
			st.CRCErrors = a.Raw
		}
	}
	if st.UncorrectableSectors > 0 || st.ReallocatedSectors > 10 || st.TemperatureC >= 60 {
		st.Health = dahua.HDDHealthCritical
	} else if st.PendingSectors > 0 || st.ReallocatedSectors > 0 || st.TemperatureC >= 55 {
		st.Health = dahua.HDDHealthWarning
	}
	return st, nil
}

// FormatHDD formats a disk via PUT /ISAPI/ContentMgmt/Storage/hdd/{id}/format.
func (c *Client) FormatHDD(ctx context.Context, diskID string) error {
	diskID = strings.TrimSpace(diskID)
	if diskID == "" {
		return fmt.Errorf("tiandy: disk ID required: %w", ErrInvalidParam)
	}
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/ISAPI/ContentMgmt/Storage/hdd/%s/format", diskID), nil)
	return err
}

// GetFormatStatus checks PUT/GET /ISAPI/ContentMgmt/Storage/hdd/{id}/formatStatus.
func (c *Client) GetFormatStatus(ctx context.Context, diskID string) (int, bool, error) {
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/ISAPI/ContentMgmt/Storage/hdd/%s/formatStatus", strings.TrimSpace(diskID)), nil)
	if err != nil {
		return 0, false, err
	}
	pct := parseIntLoose(xmlField(data, "percent"))
	formatting := parseBoolLoose(xmlField(data, "formatting"))
	return pct, formatting, nil
}

// GetStoragePolicy reads /CGI/ContentMgmt/Storage/Policy (overwrite / recycle mode).
func (c *Client) GetStoragePolicy(ctx context.Context) (StoragePolicy, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/ContentMgmt/Storage/Policy", nil)
	if err != nil {
		return StoragePolicy{}, err
	}
	v := firstNonEmpty(xmlField(data, "overwrite"), xmlField(data, "recycle"), xmlField(data, "policy"))
	ow := true
	if v != "" {
		low := strings.ToLower(strings.TrimSpace(v))
		ow = low == "true" || low == "1" || low == "overwrite" || low == "recycle" || low == "loop"
	}
	return StoragePolicy{Overwrite: ow, RawXML: string(data)}, nil
}

// SetStoragePolicy writes /CGI/ContentMgmt/Storage/Policy.
func (c *Client) SetStoragePolicy(ctx context.Context, overwrite bool) error {
	pol := "stop"
	if overwrite {
		pol = "overwrite"
	}
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><StoragePolicy><overwrite>%t</overwrite><policy>%s</policy></StoragePolicy>`, overwrite, pol)
	_, err := c.Do(ctx, http.MethodPut, "/CGI/ContentMgmt/Storage/Policy", []byte(body))
	return err
}

// GetStorageQuota reads /CGI/ContentMgmt/Storage/quota/1.
func (c *Client) GetStorageQuota(ctx context.Context) (StorageQuota, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/ContentMgmt/Storage/quota/1", nil)
	if err != nil {
		return StorageQuota{}, err
	}
	pic := parseIntLoose(firstNonEmpty(xmlField(data, "pictureCapacity"), xmlField(data, "picRatio"), xmlField(data, "pictureRatio")))
	rec := parseIntLoose(firstNonEmpty(xmlField(data, "videoCapacity"), xmlField(data, "recRatio"), xmlField(data, "recordRatio")))
	if pic == 0 && rec == 0 {
		pic, rec = 20, 80
	}
	return StorageQuota{
		Supported: true,
		PicRatio:  pic,
		RecRatio:  rec,
		RawXML:    string(data),
	}, nil
}

// SetStorageQuota writes /CGI/ContentMgmt/Storage/quota/1.
func (c *Client) SetStorageQuota(ctx context.Context, picRatio, recRatio int) error {
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><StorageQuota><id>1</id><pictureRatio>%d</pictureRatio><recordRatio>%d</recordRatio></StorageQuota>`, picRatio, recRatio)
	_, err := c.Do(ctx, http.MethodPut, "/CGI/ContentMgmt/Storage/quota/1", []byte(body))
	return err
}

// SetDiskWorkMode writes /CGI/ContentMgmt/Storage/ModeAndHddInfo to change a
// disk's ReadWrite / ReadOnly / Redundant property.
func (c *Client) SetDiskWorkMode(ctx context.Context, diskID, prop string) error {
	diskID = strings.TrimSpace(diskID)
	if diskID == "" {
		diskID = "1"
	}
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><ModeAndHddInfo><hddList><hdd><id>%s</id><property>%s</property></hdd></hddList></ModeAndHddInfo>`,
		xmlEscape(diskID), xmlEscape(prop),
	)
	_, err := c.Do(ctx, http.MethodPut, "/CGI/ContentMgmt/Storage/ModeAndHddInfo", []byte(body))
	return err
}

// ============================================================================
// Recording Schedule (/CGI/ContentMgmt/record/tracks/{ch1} + preAlarmRecord)
// ============================================================================

// RecordTimeSlot represents one recording schedule window on a weekday (1=Mon..7=Sun).
type RecordTimeSlot struct {
	DayOfWeek  int
	BeginTime  string // "00:00:00"
	EndTime    string // "24:00:00"
	ActionType string // "CMR" (continuous) | "MOTION" | "ALARM"
}

// RecordTrackConfig mirrors GET/PUT /CGI/ContentMgmt/record/tracks/{ch1}.
type RecordTrackConfig struct {
	Channel    int
	Enabled    bool
	StreamType int // 0=main, 1=sub
	Slots      []RecordTimeSlot
	RawXML     string
}

// PreAlarmRecordConfig mirrors GET/PUT /CGI/ContentMgmt/preAlarmRecord/channels/{ch1}.
type PreAlarmRecordConfig struct {
	PreRecordSeconds  int
	PostRecordSeconds int
	AudioEnabled      bool
	Redundancy        bool
	StreamType        int
	RawXML            string
}

// GetRecordTrack reads /CGI/ContentMgmt/record/tracks/{ch1}.
func (c *Client) GetRecordTrack(ctx context.Context, ch1 int) (RecordTrackConfig, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/CGI/ContentMgmt/record/tracks/%d", ch1), nil)
	if err != nil {
		return RecordTrackConfig{}, err
	}
	out := RecordTrackConfig{
		Channel: ch1,
		Enabled: parseBoolLoose(firstNonEmpty(xmlField(data, "enableSchedule"), xmlField(data, "enabled"))),
		RawXML:  string(data),
	}
	if st := xmlField(data, "streamType"); st != "" {
		if strings.EqualFold(st, "sub") || st == "1" || st == "2" {
			out.StreamType = 1
		}
	}
	type segXML struct {
		DayOfWeek int    `xml:"dayOfWeek"`
		BeginTime string `xml:"TimeRange>beginTime"`
		EndTime   string `xml:"TimeRange>endTime"`
		Action    string `xml:"ScheduleAction>ScheduleActionStartTime>ActionRecordingMode"`
		RecType   string `xml:"recordType"`
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var cur *RecordTimeSlot
	var curTag string
	for {
		tok, derr := dec.Token()
		if derr != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			low := strings.ToLower(t.Name.Local)
			if low == "scheduleblock" || low == "timeblock" || low == "scheduleaction" {
				if cur == nil {
					cur = &RecordTimeSlot{ActionType: "CMR"}
				}
			}
			curTag = low
		case xml.CharData:
			if cur == nil {
				continue
			}
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			switch curTag {
			case "dayofweek":
				cur.DayOfWeek = parseIntLoose(val)
			case "begintime":
				cur.BeginTime = val
			case "endtime":
				cur.EndTime = val
			case "actionrecordingmode", "recordtype", "mode":
				cur.ActionType = val
			}
		case xml.EndElement:
			low := strings.ToLower(t.Name.Local)
			if cur != nil && (low == "scheduleblock" || low == "timeblock" || low == "scheduleaction") {
				if cur.DayOfWeek >= 1 && cur.DayOfWeek <= 7 && cur.BeginTime != "" && cur.EndTime != "" {
					out.Slots = append(out.Slots, *cur)
				}
				cur = nil
			}
			curTag = ""
		}
	}
	_ = segXML{}
	return out, nil
}

// SetRecordTrack writes /CGI/ContentMgmt/record/tracks/{ch1}.
func (c *Client) SetRecordTrack(ctx context.Context, ch1 int, cfg RecordTrackConfig) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><Track>`)
	fmt.Fprintf(&b, `<id>%d</id><enableSchedule>%t</enableSchedule><enabled>%t</enabled><streamType>%d</streamType>`,
		ch1, cfg.Enabled, cfg.Enabled, cfg.StreamType)
	b.WriteString(`<ScheduleBlockList>`)
	for _, s := range cfg.Slots {
		act := firstNonEmpty(s.ActionType, "CMR")
		fmt.Fprintf(&b, `<ScheduleBlock><dayOfWeek>%d</dayOfWeek><TimeRange><beginTime>%s</beginTime><endTime>%s</endTime></TimeRange><recordType>%s</recordType></ScheduleBlock>`,
			s.DayOfWeek, xmlEscape(s.BeginTime), xmlEscape(s.EndTime), xmlEscape(act))
	}
	b.WriteString(`</ScheduleBlockList></Track>`)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/ContentMgmt/record/tracks/%d", ch1), []byte(b.String()))
	return err
}

// GetPreAlarmRecord reads /CGI/ContentMgmt/preAlarmRecord/channels/{ch1}.
func (c *Client) GetPreAlarmRecord(ctx context.Context, ch1 int) (PreAlarmRecordConfig, error) {
	if ch1 <= 0 {
		ch1 = 1
	}
	data, err := c.Do(ctx, http.MethodGet, fmt.Sprintf("/CGI/ContentMgmt/preAlarmRecord/channels/%d", ch1), nil)
	if err != nil {
		return PreAlarmRecordConfig{}, err
	}
	return PreAlarmRecordConfig{
		PreRecordSeconds:  parseIntLoose(firstNonEmpty(xmlField(data, "preRecordTimeSeconds"), xmlField(data, "preRecordTime"))),
		PostRecordSeconds: parseIntLoose(firstNonEmpty(xmlField(data, "postRecordTimeSeconds"), xmlField(data, "postRecordTime"))),
		AudioEnabled:      parseBoolLoose(firstNonEmpty(xmlField(data, "saveAudio"), xmlField(data, "audioEnabled"))),
		Redundancy:        parseBoolLoose(xmlField(data, "redundancyRecord")),
		StreamType:        parseIntLoose(xmlField(data, "streamType")),
		RawXML:            string(data),
	}, nil
}

// SetPreAlarmRecord writes /CGI/ContentMgmt/preAlarmRecord/channels/{ch1}.
func (c *Client) SetPreAlarmRecord(ctx context.Context, ch1 int, cfg PreAlarmRecordConfig) error {
	if ch1 <= 0 {
		ch1 = 1
	}
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><PreAlarmRecord><channelID>%d</channelID><preRecordTimeSeconds>%d</preRecordTimeSeconds><postRecordTimeSeconds>%d</postRecordTimeSeconds><saveAudio>%t</saveAudio><redundancyRecord>%t</redundancyRecord><streamType>%d</streamType></PreAlarmRecord>`,
		ch1, cfg.PreRecordSeconds, cfg.PostRecordSeconds, cfg.AudioEnabled, cfg.Redundancy, cfg.StreamType,
	)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/CGI/ContentMgmt/preAlarmRecord/channels/%d", ch1), []byte(body))
	return err
}

// ============================================================================
// NVR InputProxy Channels (Roster, Online Status, PoE PSE, Discovery & CRUD)
// ============================================================================

// InputProxyChannel holds one sanitized NVR IP camera slot (ZERO passwords).
type InputProxyChannel struct {
	ID             int
	Name           string
	Enabled        bool
	Protocol       string // "ONVIF" | "TIANDY" | "HIKVISION" | "RTSP"
	IP             string
	Port           int
	Username       string
	RemoteChannel  int
	Online         bool
	PoE            bool
	DeviceModel    string
	VideoStandard  string
}

// InputProxyManageItem carries write parameters for adding/updating an NVR slot.
type InputProxyManageItem struct {
	Channel       int // 1-based
	Name          string
	IP            string
	Port          int
	Protocol      string
	Username      string
	Secret        string // write-only; never logged or echoed
	RemoteChannel int
	Enabled       bool
}

// DiscoveredIPCamera describes one LAN camera discovered by an NVR via
// GET /ISAPI/ContentMgmt/InputProxy/search.
type DiscoveredIPCamera struct {
	IP          string
	Port        int
	HTTPPort    int
	RTSPPort    int
	Vendor      string
	Model       string
	MAC         string
	Serial      string
	Protocol    string
	Initialized bool
}

// GetInputProxyChannels reads /ISAPI/ContentMgmt/InputProxy/channels.
func (c *Client) GetInputProxyChannels(ctx context.Context) ([]InputProxyChannel, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/ContentMgmt/InputProxy/channels", nil)
	if err != nil {
		return nil, err
	}
	type srcXML struct {
		Protocol      string `xml:"proxyProtocol"`
		IP            string `xml:"ipAddress"`
		Port          int    `xml:"managePortNo"`
		InputPort     int    `xml:"srcInputPort"`
		Username      string `xml:"userName"`
		DeviceModel   string `xml:"deviceModel"`
		VideoStandard string `xml:"videoStandard"`
	}
	type chXML struct {
		ID          int    `xml:"id"`
		Name        string `xml:"name"`
		ChannelName string `xml:"channelName"`
		Enabled     string `xml:"enabled"`
		Src         srcXML `xml:"sourceInputPortDescriptor"`
	}
	var parsed struct {
		Items []chXML `xml:"InputProxyChannel"`
	}
	_ = xml.Unmarshal(data, &parsed)
	out := make([]InputProxyChannel, 0, len(parsed.Items))
	for _, it := range parsed.Items {
		if it.ID <= 0 {
			continue
		}
		out = append(out, InputProxyChannel{
			ID:            it.ID,
			Name:          firstNonEmpty(it.Name, it.ChannelName),
			Enabled:       it.Enabled == "" || parseBoolLoose(it.Enabled),
			Protocol:      it.Src.Protocol,
			IP:            strings.TrimSpace(it.Src.IP),
			Port:          it.Src.Port,
			Username:      it.Src.Username,
			RemoteChannel: it.Src.InputPort,
			DeviceModel:   it.Src.DeviceModel,
			VideoStandard: it.Src.VideoStandard,
		})
	}
	return out, nil
}

// GetInputProxyStatus reads /ISAPI/ContentMgmt/InputProxy/channels/status and
// returns map[channel1Based]online.
func (c *Client) GetInputProxyStatus(ctx context.Context) (map[int]bool, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/ContentMgmt/InputProxy/channels/status", nil)
	if err != nil {
		return nil, err
	}
	type stXML struct {
		ID     int    `xml:"id"`
		Online string `xml:"online"`
		Status string `xml:"status"`
	}
	var parsed struct {
		Items []stXML `xml:"InputProxyChannelStatus"`
	}
	_ = xml.Unmarshal(data, &parsed)
	out := make(map[int]bool, len(parsed.Items))
	for _, it := range parsed.Items {
		if it.ID <= 0 {
			continue
		}
		ol := parseBoolLoose(it.Online) || strings.EqualFold(it.Status, "online") || strings.EqualFold(it.Status, "connected")
		out[it.ID] = ol
	}
	return out, nil
}

// GetInputProxyPSEStatus reads /CGI/ContentMgmt/InputProxy/channels/pseStatus
// and returns map[channel1Based]poeActive.
func (c *Client) GetInputProxyPSEStatus(ctx context.Context) (map[int]bool, error) {
	data, err := c.Do(ctx, http.MethodGet, "/CGI/ContentMgmt/InputProxy/channels/pseStatus", nil)
	if err != nil {
		return nil, err
	}
	out := make(map[int]bool)
	dec := xml.NewDecoder(bytes.NewReader(data))
	var curID int
	var curOn bool
	var curTag string
	for {
		tok, derr := dec.Token()
		if derr != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			low := strings.ToLower(t.Name.Local)
			if low == "psestatus" || low == "channel" || low == "port" {
				curID = 0
				curOn = false
			}
			curTag = low
		case xml.CharData:
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			switch curTag {
			case "id", "channelid", "portid":
				curID = parseIntLoose(val)
			case "enabled", "status", "poe", "power":
				low := strings.ToLower(val)
				if parseBoolLoose(val) || low == "supply" || low == "active" || low == "working" || parseIntLoose(val) > 0 {
					curOn = true
				}
			}
		case xml.EndElement:
			low := strings.ToLower(t.Name.Local)
			if (low == "psestatus" || low == "channel" || low == "port") && curID > 0 {
				out[curID] = curOn
				curID = 0
				curOn = false
			}
			curTag = ""
		}
	}
	return out, nil
}

// SearchInputProxyDevices queries /ISAPI/ContentMgmt/InputProxy/search for LAN cameras.
func (c *Client) SearchInputProxyDevices(ctx context.Context) ([]DiscoveredIPCamera, error) {
	data, err := c.Do(ctx, http.MethodGet, "/ISAPI/ContentMgmt/InputProxy/search", nil)
	if err != nil {
		return nil, err
	}
	type devXML struct {
		IP       string `xml:"ipAddress"`
		Port     int    `xml:"portNo"`
		HTTPPort int    `xml:"httpPort"`
		RTSPPort int    `xml:"rtspPort"`
		Vendor   string `xml:"manufacturer"`
		Model    string `xml:"deviceModel"`
		MAC      string `xml:"macAddress"`
		Serial   string `xml:"serialNumber"`
		Protocol string `xml:"protocol"`
		Active   string `xml:"activated"`
	}
	var parsed struct {
		Items []devXML `xml:"SearchDevice"`
		Alt   []devXML `xml:"InputProxySearchResult>SearchDevice"`
	}
	_ = xml.Unmarshal(data, &parsed)
	list := parsed.Items
	if len(list) == 0 {
		list = parsed.Alt
	}
	out := make([]DiscoveredIPCamera, 0, len(list))
	for _, d := range list {
		if strings.TrimSpace(d.IP) == "" {
			continue
		}
		out = append(out, DiscoveredIPCamera{
			IP:          strings.TrimSpace(d.IP),
			Port:        d.Port,
			HTTPPort:    d.HTTPPort,
			RTSPPort:    d.RTSPPort,
			Vendor:      firstNonEmpty(d.Vendor, "Tiandy"),
			Model:       d.Model,
			MAC:         d.MAC,
			Serial:      d.Serial,
			Protocol:    firstNonEmpty(d.Protocol, "ONVIF"),
			Initialized: d.Active == "" || parseBoolLoose(d.Active),
		})
	}
	return out, nil
}

// AddInputProxyChannel adds an IP camera to an NVR channel slot via
// POST /ISAPI/ContentMgmt/InputProxy/channels/{ch1}.
func (c *Client) AddInputProxyChannel(ctx context.Context, item InputProxyManageItem) error {
	body := buildInputProxyChannelXML(item)
	_, err := c.Do(ctx, http.MethodPost, fmt.Sprintf("/ISAPI/ContentMgmt/InputProxy/channels/%d", maxInt(item.Channel, 1)), []byte(body))
	return err
}

// UpdateInputProxyChannel updates an NVR channel slot via
// PUT /ISAPI/ContentMgmt/InputProxy/channels/{ch1}.
func (c *Client) UpdateInputProxyChannel(ctx context.Context, item InputProxyManageItem) error {
	body := buildInputProxyChannelXML(item)
	_, err := c.Do(ctx, http.MethodPut, fmt.Sprintf("/ISAPI/ContentMgmt/InputProxy/channels/%d", maxInt(item.Channel, 1)), []byte(body))
	return err
}

// DeleteInputProxyChannel removes an IP camera from an NVR slot via
// DELETE /ISAPI/ContentMgmt/InputProxy/channels/{ch1}.
func (c *Client) DeleteInputProxyChannel(ctx context.Context, ch1 int) error {
	if ch1 <= 0 {
		return fmt.Errorf("tiandy: channel %d must be >= 1: %w", ch1, ErrInvalidParam)
	}
	_, err := c.Do(ctx, http.MethodDelete, fmt.Sprintf("/ISAPI/ContentMgmt/InputProxy/channels/%d", ch1), nil)
	return err
}

func buildInputProxyChannelXML(item InputProxyManageItem) string {
	proto := firstNonEmpty(item.Protocol, "ONVIF")
	port := item.Port
	if port <= 0 {
		port = DefaultHTTPPort
	}
	remoteCh := item.RemoteChannel
	if remoteCh <= 0 {
		remoteCh = 1
	}
	return fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><InputProxyChannel>`+
			`<id>%d</id><name>%s</name><channelName>%s</channelName><enabled>%t</enabled>`+
			`<sourceInputPortDescriptor>`+
			`<proxyProtocol>%s</proxyProtocol><addressingFormatType>ipaddress</addressingFormatType>`+
			`<ipAddress>%s</ipAddress><managePortNo>%d</managePortNo><srcInputPort>%d</srcInputPort>`+
			`<userName>%s</userName><password>%s</password>`+
			`</sourceInputPortDescriptor></InputProxyChannel>`,
		maxInt(item.Channel, 1), xmlEscape(item.Name), xmlEscape(item.Name), item.Enabled,
		xmlEscape(proto), xmlEscape(item.IP), port, remoteCh,
		xmlEscape(item.Username), xmlEscape(item.Secret),
	)
}

// ============================================================================
// Recording Search (/ISAPI/ContentMgmt/search + Synthetic RTSP Fallback)
// ============================================================================

// SearchRecordings queries POST /ISAPI/ContentMgmt/search using Tiandy's
// /xml/Playback/CMSearchDescription_record.xml template. When the device
// returns ErrUnsupported (e.g. legacy TC-R3440 NVR where ContentMgmt/search
// returns notSupport), it falls back to FindRecordingsContext (TCP :554 probe
// + synthetic window). channel is 0-based vendor-neutral.
func (c *Client) SearchRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error) {
	if !end.After(start) {
		return []dahua.Recording{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ch1 := tiandyChannel(channel)
	trackID := ch1*100 + 1
	body := fmt.Sprintf(
		`<?xml version="1.0" encoding="utf-8"?>`+
			`<CMSearchDescription>`+
			`<searchID>1</searchID>`+
			`<trackList><trackID>%d</trackID></trackList>`+
			`<timeSpanList><timeSpan><startTime>%s</startTime><endTime>%s</endTime></timeSpan></timeSpanList>`+
			`<maxResults>100</maxResults>`+
			`<searchResultPostion>0</searchResultPostion>`+
			`<metadataList><metadataDescriptor>//recordType.meta.std-cgi.com</metadataDescriptor></metadataList>`+
			`</CMSearchDescription>`,
		trackID,
		start.Format("2006-01-02T15:04:05Z"),
		end.Format("2006-01-02T15:04:05Z"),
	)
	data, err := c.Do(ctx, http.MethodPost, "/ISAPI/ContentMgmt/search", []byte(body))
	if err == nil {
		return parseRecordingSearchXML(data, channel), nil
	}
	if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrAuthorityDenied) {
		return nil, err
	}
	// Fallback to TCP :554 reachability + synthetic window for legacy NVRs.
	return c.FindRecordingsContext(ctx, channel, start, end)
}

func parseRecordingSearchXML(data []byte, channel int) []dahua.Recording {
	type spanXML struct {
		Start string `xml:"startTime"`
		End   string `xml:"endTime"`
	}
	type itemXML struct {
		TimeSpan spanXML `xml:"timeSpan"`
		Media    struct {
			PlaybackURI string `xml:"playbackURI"`
		} `xml:"mediaSegmentDescriptor"`
	}
	var doc struct {
		Items []itemXML `xml:"matchList>searchMatchItem"`
	}
	_ = xml.Unmarshal(data, &doc)
	const outFmt = "2006-01-02 15:04:05"
	out := make([]dahua.Recording, 0, len(doc.Items))
	for _, it := range doc.Items {
		sT, ok1 := parseTiandyTime(it.TimeSpan.Start)
		eT, ok2 := parseTiandyTime(it.TimeSpan.End)
		if !ok1 || !ok2 {
			continue
		}
		dur := int(eT.Sub(sT).Seconds())
		if dur < 0 {
			dur = 0
		}
		out = append(out, dahua.Recording{
			Channel:   channel,
			StartTime: sT.Format(outFmt),
			EndTime:   eT.Format(outFmt),
			Duration:  dur,
			Type:      "mp4",
			FilePath:  it.Media.PlaybackURI,
		})
	}
	return out
}

func parseTiandyTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{
		"2006-01-02T15:04:05Z",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		time.RFC3339,
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
