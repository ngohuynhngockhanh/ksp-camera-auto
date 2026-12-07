package tvt

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// xmlBool parses NVMS-9000 boolean strings ("true", "1", "on", "yes", "open").
func xmlBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "on", "yes", "open":
		return true
	default:
		return false
	}
}

func boolToXML(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func xmlStatusErr(action, status, errCode string) error {
	if strings.EqualFold(strings.TrimSpace(status), "success") {
		return nil
	}
	return mapNVMSError(action, errCode)
}

func parseFlexibleFloat(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

func parseFlexibleInt(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if i, err := strconv.Atoi(s); err == nil {
		return i
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return int(f)
	}
	return 0
}

func parseFlexibleInt64(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		if v, err := strconv.ParseInt(s[2:], 16, 64); err == nil {
			return v
		}
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return int64(f)
	}
	return 0
}

func (c *Client) getBasicCfgXML(ctx context.Context) (DeviceInfo, error) {
	data, err := c.CallXML(ctx, "queryBasicCfg", "")
	if err != nil {
		return DeviceInfo{}, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Name            string `xml:"name"`
			ProductModel    string `xml:"productModel"`
			FirmwareVersion string `xml:"softwareVersion"`
			HardwareVersion string `xml:"hardwareVersion"`
			SerialNumber    string `xml:"sn"`
			DeviceNumber    string `xml:"deviceNumber"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return DeviceInfo{}, err
	}
	if err := xmlStatusErr("queryBasicCfg", env.Status, env.ErrorCode); err != nil {
		return DeviceInfo{}, err
	}
	sn := strings.TrimSpace(env.Content.SerialNumber)
	if sn == "" {
		sn = strings.TrimSpace(env.Content.DeviceNumber)
	}
	return DeviceInfo{
		Name:            strings.TrimSpace(env.Content.Name),
		Manufacturer:    "TVT",
		Model:           strings.TrimSpace(env.Content.ProductModel),
		FirmwareVersion: strings.TrimSpace(env.Content.FirmwareVersion),
		SerialNumber:    sn,
		HardwareID:      strings.TrimSpace(env.Content.HardwareVersion),
	}, nil
}

func parseResString(res string) (int, int) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(res)), "x")
	if len(parts) != 2 {
		return 0, 0
	}
	w, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
	return w, h
}

func parseXMLCodec(enct string) (codec string, smart bool) {
	raw := strings.ToUpper(strings.TrimSpace(enct))
	switch raw {
	case "H265S", "H265+", "H.265+", "H265P":
		return "H.265", true
	case "H265", "H.265", "HEVC":
		return "H.265", false
	case "H264S", "H264+", "H.264+", "H264P":
		return "H.264", true
	case "H264", "H.264", "AVC":
		return "H.264", false
	case "MJPEG", "MJPG", "JPEG":
		return "MJPEG", false
	default:
		return raw, false
	}
}

func formatXMLCodec(codec string, smart bool) string {
	base := strings.ToUpper(strings.TrimSpace(codec))
	switch base {
	case "H.265", "H265", "HEVC":
		if smart {
			return "H265S"
		}
		return "H265"
	default:
		if smart {
			return "H264S"
		}
		return "H264"
	}
}

func (c *Client) probeAllXML(ctx context.Context) ([]StreamInfo, error) {
	var out []StreamInfo
	mainXML, err := c.CallXML(ctx, "queryNodeEncodeInfo", `<requireField><name/><chlType/><chlIndex/><chlNum/><index/><main/><an/><mn/></requireField>`)
	if err != nil {
		return nil, err
	}
	type streamAttr struct {
		Res     string `xml:"res,attr"`
		FPS     int    `xml:"fps,attr"`
		QoI     int    `xml:"QoI,attr"`
		Audio   string `xml:"audio,attr"`
		BitType string `xml:"bitType,attr"`
		Enct    string `xml:"enct,attr"`
		GOP     int    `xml:"GOP,attr"`
		AGOP    int    `xml:"aGOP,attr"`
		MGOP    int    `xml:"mGOP,attr"`
	}
	var mainEnv struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items []struct {
				ID       string     `xml:"id,attr"`
				Name     string     `xml:"name"`
				ChlIndex int        `xml:"chlIndex"`
				ChlNum   int        `xml:"chlNum"`
				Index    int        `xml:"index"`
				Main     streamAttr `xml:"main"`
				AN       streamAttr `xml:"an"`
				MN       streamAttr `xml:"mn"`
			} `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(mainXML, &mainEnv); err != nil {
		return nil, err
	}
	if err := xmlStatusErr("queryNodeEncodeInfo", mainEnv.Status, mainEnv.ErrorCode); err != nil {
		return nil, err
	}
	for idx, it := range mainEnv.Content.Items {
		st := it.AN
		if st.Res == "" {
			st = it.MN
		}
		w, h := parseResString(st.Res)
		if w <= 0 || strings.TrimSpace(it.ID) == "" {
			continue
		}
		explicitIdx := it.ChlIndex
		if explicitIdx <= 0 {
			explicitIdx = it.ChlNum
		}
		if explicitIdx <= 0 {
			explicitIdx = it.Index
		}
		ch1 := c.resolveChannelNumFromID(ctx, it.ID, explicitIdx, idx)

		codec, smart := parseXMLCodec(it.Main.Enct)
		gop := it.Main.AGOP
		if gop <= 0 {
			gop = it.Main.MGOP
		}
		if gop <= 0 {
			gop = st.FPS * 2
		}
		mode := strings.ToUpper(strings.TrimSpace(st.BitType))
		if mode == "" {
			mode = "VBR"
		}
		out = append(out, StreamInfo{
			Channel:        ch1,
			Stream:         0,
			Width:          w,
			Height:         h,
			FPS:            st.FPS,
			Compression:    codec,
			SmartCodec:     smart,
			AudioCodec:     "G.711A",
			AudioEnable:    xmlBool(st.Audio),
			GOP:            gop,
			BitRate:        st.QoI,
			BitRateControl: mode,
			Name:           strings.TrimSpace(it.Name),
		})
	}

	if subXML, err := c.CallXML(ctx, "queryNetworkNodeEncodeInfo", `<requireField><name/><chlIndex/><chlNum/><index/><sub/></requireField>`); err == nil {
		var subEnv struct {
			Status  string `xml:"status"`
			Content struct {
				Items []struct {
					ID       string     `xml:"id,attr"`
					Name     string     `xml:"name"`
					ChlIndex int        `xml:"chlIndex"`
					ChlNum   int        `xml:"chlNum"`
					Index    int        `xml:"index"`
					Sub      streamAttr `xml:"sub"`
				} `xml:"item"`
			} `xml:"content"`
		}
		if xml.Unmarshal(subXML, &subEnv) == nil && (subEnv.Status == "" || strings.EqualFold(subEnv.Status, "success")) {
			for idx, it := range subEnv.Content.Items {
				w, h := parseResString(it.Sub.Res)
				if w <= 0 || strings.TrimSpace(it.ID) == "" {
					continue
				}
				explicitIdx := it.ChlIndex
				if explicitIdx <= 0 {
					explicitIdx = it.ChlNum
				}
				if explicitIdx <= 0 {
					explicitIdx = it.Index
				}
				ch1 := c.resolveChannelNumFromID(ctx, it.ID, explicitIdx, idx)

				codec, smart := parseXMLCodec(it.Sub.Enct)
				mode := strings.ToUpper(strings.TrimSpace(it.Sub.BitType))
				if mode == "" {
					mode = "CBR"
				}
				out = append(out, StreamInfo{
					Channel:        ch1,
					Stream:         1,
					Width:          w,
					Height:         h,
					FPS:            it.Sub.FPS,
					Compression:    codec,
					SmartCodec:     smart,
					GOP:            it.Sub.GOP,
					BitRate:        it.Sub.QoI,
					BitRateControl: mode,
					Name:           strings.TrimSpace(it.Name),
				})
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Channel != out[j].Channel {
			return out[i].Channel < out[j].Channel
		}
		return out[i].Stream < out[j].Stream
	})
	return out, nil
}

func (c *Client) getStreamInfoXML(ctx context.Context, channel0Based, stream int) (StreamInfo, error) {
	all, err := c.probeAllXML(ctx)
	if err != nil {
		return StreamInfo{}, err
	}
	ch1 := channel0Based + 1
	for _, s := range all {
		if s.Channel == ch1 && s.Stream == stream {
			return s, nil
		}
	}
	return StreamInfo{}, fmt.Errorf("tvt xml stream not found ch=%d stream=%d", ch1, stream)
}

// SetStreamConfig updates codec, resolution, framerate, GOP, bitrate, or smart codec via NVMS-9000 XML.
func (c *Client) SetStreamConfig(ctx context.Context, channel0Based, stream int, mutate func(*StreamInfo)) error {
	cur, err := c.GetStreamInfo(ctx, channel0Based, stream)
	if err != nil {
		return err
	}
	mutate(&cur)
	chID := c.ChannelID(ctx, channel0Based)
	enct := formatXMLCodec(cur.Compression, cur.SmartCodec)
	resStr := fmt.Sprintf("%dx%d", cur.Width, cur.Height)
	mode := cur.BitRateControl
	if mode == "" {
		mode = "VBR"
	}
	gop := cur.GOP
	if gop <= 0 {
		gop = cur.FPS * 2
	}
	if stream > 0 {
		inner := fmt.Sprintf(`<content type="list" total="1"><item id="%s"><sub res="%s" fps="%d" QoI="%d" bitType="%s" enct="%s" GOP="%d"></sub></item></content>`,
			xmlEscapeText(chID), resStr, cur.FPS, cur.BitRate, xmlEscapeText(mode), xmlEscapeText(enct), gop)
		resp, err := c.CallXML(ctx, "editNetworkNodeEncodeInfo", inner)
		if err != nil {
			return err
		}
		return checkXMLSuccess("editNetworkNodeEncodeInfo", resp)
	}
	aud := boolToXML(cur.AudioEnable)
	inner := fmt.Sprintf(`<content type="list" total="1"><item id="%s"><an res="%s" fps="%d" QoI="%d" audio="%s" bitType="%s"></an><main enct="%s" aGOP="%d"></main></item></content>`,
		xmlEscapeText(chID), resStr, cur.FPS, cur.BitRate, aud, xmlEscapeText(mode), xmlEscapeText(enct), gop)
	resp, err := c.CallXML(ctx, "editNodeEncodeInfo", inner)
	if err != nil {
		return err
	}
	return checkXMLSuccess("editNodeEncodeInfo", resp)
}

// DevListItem describes one parsed device entry from NVMS-9000 /queryDevList.
type DevListItem struct {
	ID           string `json:"id"`
	Channel      int    `json:"channel"` // 1-based channel slot
	Name         string `json:"name"`
	IP           string `json:"ip"`
	Port         int    `json:"port"`
	HTTPPort     int    `json:"httpPort,omitempty"`
	RTSPPort     int    `json:"rtspPort,omitempty"`
	UserName     string `json:"username,omitempty"`
	ProtocolType string `json:"protocolType,omitempty"`
	ProductModel string `json:"productModel,omitempty"`
	Enable       bool   `json:"enable"`
}

// GetDevListDetailed queries /queryDevList and returns full opaque-ID channel metadata
// while refreshing the Client's channel ID cache.
func (c *Client) GetDevListDetailed(ctx context.Context) ([]DevListItem, error) {
	data, err := c.CallXML(ctx, "queryDevList", `<requireField><name/><ip/><port/><httpPort/><rtspPort/><userName/><protocolType/><productModel/><chlIndex/><chlNum/><index/><enable/></requireField>`)
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items []struct {
				ID           string `xml:"id,attr"`
				Name         string `xml:"name"`
				IP           string `xml:"ip"`
				Port         int    `xml:"port"`
				HTTPPort     int    `xml:"httpPort"`
				RTSPPort     int    `xml:"rtspPort"`
				UserName     string `xml:"userName"`
				ProtocolType string `xml:"protocolType"`
				ProductModel string `xml:"productModel"`
				ChlIndex     int    `xml:"chlIndex"`
				ChlNum       int    `xml:"chlNum"`
				Index        int    `xml:"index"`
				Enable       string `xml:"enable"`
			} `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, err
	}
	if err := xmlStatusErr("queryDevList", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	var out []DevListItem
	for idx, it := range env.Content.Items {
		id := strings.TrimSpace(it.ID)
		if id == "" {
			continue
		}
		ch1 := it.ChlIndex
		if ch1 <= 0 {
			ch1 = it.ChlNum
		}
		if ch1 <= 0 {
			ch1 = it.Index
		}
		if ch1 <= 0 {
			if n, err := strconv.Atoi(id); err == nil && n > 0 {
				ch1 = n
			} else {
				ch1 = idx + 1
			}
		}
		c.cacheChannelIDMapping(ch1-1, id)
		en := true
		if strings.TrimSpace(it.Enable) != "" {
			en = xmlBool(it.Enable)
		}
		out = append(out, DevListItem{
			ID:           id,
			Channel:      ch1,
			Name:         strings.TrimSpace(it.Name),
			IP:           strings.TrimSpace(it.IP),
			Port:         it.Port,
			HTTPPort:     it.HTTPPort,
			RTSPPort:     it.RTSPPort,
			UserName:     strings.TrimSpace(it.UserName),
			ProtocolType: strings.TrimSpace(it.ProtocolType),
			ProductModel: strings.TrimSpace(it.ProductModel),
			Enable:       en,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out, nil
}

func (c *Client) getDevListXML(ctx context.Context) ([]dahua.RemoteChannel, error) {
	items, err := c.GetDevListDetailed(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dahua.RemoteChannel, 0, len(items))
	for _, it := range items {
		out = append(out, dahua.RemoteChannel{
			Channel: it.Channel - 1,
			Address: it.IP,
			Port:    it.Port,
			Name:    it.Name,
			Enable:  it.Enable,
		})
	}
	return out, nil
}

// parseDualWatermark extracts text and switch from either NVMS-9000 watermark
// representation: <watermark><value>/<switch> (osd.js) OR
// <waterMark><switch>/<customText> (waterMark.js).
func parseDualWatermark(wmLower struct {
	Switch string `xml:"switch"`
	Value  string `xml:"value"`
}, wmCamel struct {
	Switch     string `xml:"switch"`
	CustomText string `xml:"customText"`
	Value      string `xml:"value"`
}) (text string, enabled bool, found bool) {
	if strings.TrimSpace(wmCamel.CustomText) != "" || strings.TrimSpace(wmCamel.Switch) != "" || strings.TrimSpace(wmCamel.Value) != "" {
		txt := strings.TrimSpace(wmCamel.CustomText)
		if txt == "" {
			txt = strings.TrimSpace(wmCamel.Value)
		}
		return txt, xmlBool(wmCamel.Switch), true
	}
	if strings.TrimSpace(wmLower.Value) != "" || strings.TrimSpace(wmLower.Switch) != "" {
		return strings.TrimSpace(wmLower.Value), xmlBool(wmLower.Switch), true
	}
	return "", false, false
}

// GetChannelOSD reads channel title and watermark text for 0-based channel.
func (c *Client) GetChannelOSD(ctx context.Context, channel0Based int) (name string, lines []string, enabled []bool, supported bool, err error) {
	ch1 := channel0Based + 1
	if err := c.ensureAuth(ctx); err != nil {
		return "", nil, nil, false, err
	}
	if !c.IsXMLAuthed() {
		return fmt.Sprintf("Channel %02d", ch1), nil, nil, false, nil
	}
	chID := c.ChannelID(ctx, channel0Based)
	data, err := c.CallXML(ctx, "queryIPChlORChlOSD", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return "", nil, nil, false, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Chl struct {
				ChlName struct {
					Switch string `xml:"switch"`
					Name   string `xml:"name"`
				} `xml:"chlName"`
				Watermark struct {
					Switch string `xml:"switch"`
					Value  string `xml:"value"`
				} `xml:"watermark"`
				WaterMark struct {
					Switch     string `xml:"switch"`
					CustomText string `xml:"customText"`
					Value      string `xml:"value"`
				} `xml:"waterMark"`
			} `xml:"chl"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return "", nil, nil, false, err
	}
	if err := xmlStatusErr("queryIPChlORChlOSD", env.Status, env.ErrorCode); err != nil {
		return "", nil, nil, false, err
	}
	name = strings.TrimSpace(env.Content.Chl.ChlName.Name)
	show := xmlBool(env.Content.Chl.ChlName.Switch)
	lines = []string{name}
	enabled = []bool{show}
	if wmText, wmOn, ok := parseDualWatermark(env.Content.Chl.Watermark, env.Content.Chl.WaterMark); ok && (wmText != "" || wmOn) {
		lines = append(lines, wmText)
		enabled = append(enabled, wmOn)
	}
	return name, lines, enabled, true, nil
}

// SetChannelName updates a channel's display name via NVMS-9000 /editDev using its opaque string ID.
func (c *Client) SetChannelName(ctx context.Context, channel0Based int, name string) error {
	chID := c.ChannelID(ctx, channel0Based)
	resp, err := c.CallXML(ctx, "editDev", fmt.Sprintf(`<content><id>%s</id><name><![CDATA[%s]]></name></content>`,
		xmlEscapeText(chID), xmlEscapeCDATA(name)))
	if err != nil {
		return err
	}
	return checkXMLSuccess("editDev", resp)
}

// SetOSD updates channel watermark / OSD overlay lines via NVMS-9000 XML,
// emitting both <watermark> (osd.js) and <waterMark> (waterMark.js) tags.
func (c *Client) SetOSD(ctx context.Context, channel0Based int, lines []string, enabled []bool) (int, error) {
	chID := c.ChannelID(ctx, channel0Based)
	text := ""
	if len(lines) > 0 {
		text = strings.TrimSpace(lines[0])
	}
	sw := "true"
	if len(enabled) > 0 && !enabled[0] {
		sw = "false"
	}
	escapedText := xmlEscapeText(text)
	inner := fmt.Sprintf(
		`<content><chl id="%s"><watermark><value>%s</value><switch>%s</switch></watermark><waterMark><switch>%s</switch><customText>%s</customText></waterMark></chl></content>`,
		xmlEscapeText(chID), escapedText, sw, sw, escapedText,
	)
	resp, err := c.CallXML(ctx, "editChlWaterMark", inner)
	if err != nil {
		return 0, err
	}
	if err := checkXMLSuccess("editChlWaterMark", resp); err != nil {
		return 0, err
	}
	return 1, nil
}

func (c *Client) snapshotXML(ctx context.Context, channel0Based int) ([]byte, error) {
	chID := c.ChannelID(ctx, channel0Based)
	data, err := c.CallXML(ctx, "snapChlPicture", fmt.Sprintf(`<condition><chlId>%s</chlId></condition>`, xmlEscapeText(chID)))
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Item string `xml:"item"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt snapChlPicture decode: %w", err)
	}
	if err := xmlStatusErr("snapChlPicture", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(env.Content.Item)
	if idx := strings.Index(raw, ","); idx >= 0 {
		raw = raw[idx+1:]
	}
	if raw == "" {
		return nil, fmt.Errorf("tvt snapChlPicture empty")
	}
	return base64.StdEncoding.DecodeString(raw)
}

func (c *Client) findRecordingsXML(ctx context.Context, channel0Based int, start, end time.Time) ([]dahua.Recording, error) {
	chID := c.ChannelID(ctx, channel0Based)
	inner := fmt.Sprintf(`<requireField><chl/><recList><item><recType/><startTime/><endTime/><size/></item></recList></requireField><condition><modeType>TIME</modeType><startTime>%s</startTime><endTime>%s</endTime><startTimeEx>%s</startTimeEx><endTimeEx>%s</endTimeEx><chl id="%s"></chl></condition>`,
		start.In(time.Local).Format("2006-01-02 15:04:05"),
		end.In(time.Local).Format("2006-01-02 15:04:05"),
		start.UTC().Format("2006-01-02 15:04:05"),
		end.UTC().Format("2006-01-02 15:04:05"),
		xmlEscapeText(chID),
	)
	data, err := c.CallXML(ctx, "queryChlRecLog", inner)
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			RecList struct {
				Items []struct {
					RecType   string `xml:"recType"`
					StartTime string `xml:"startTime"`
					EndTime   string `xml:"endTime"`
					Size      int64  `xml:"size"`
				} `xml:"item"`
			} `xml:"recList"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryChlRecLog decode: %w", err)
	}
	if err := xmlStatusErr("queryChlRecLog", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	var out []dahua.Recording
	for _, it := range env.Content.RecList.Items {
		st, err1 := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(it.StartTime), time.UTC)
		et, err2 := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(it.EndTime), time.UTC)
		if err1 != nil || err2 != nil || !et.After(st) {
			continue
		}
		out = append(out, makeDahuaRecording(channel0Based, st, et, it.Size*1024*1024))
	}
	return coalesceRecordings(out), nil
}

// --- Real NVMS-9000 Storage Endpoints (replaces broken /queryDiskInfo) ---

// StorageDiskItem describes one physical disk from /queryStorageDevInfo.
type StorageDiskItem struct {
	ID            string  `json:"id"`
	Name          string  `json:"name,omitempty"`
	InterfaceType string  `json:"interfaceType,omitempty"`
	SlotIndex     int     `json:"slotIndex,omitempty"`
	SerialNum     string  `json:"serialNum,omitempty"`
	Model         string  `json:"model,omitempty"`
	Firmware      string  `json:"firmware,omitempty"`
	SizeMB        float64 `json:"sizeMB"`
	FreeSpaceMB   float64 `json:"freeSpaceMB"`
	RecStartDate  string  `json:"recStartDate,omitempty"`
	RecEndDate    string  `json:"recEndDate,omitempty"`
	DiskStatus    string  `json:"diskStatus,omitempty"`
	EncryptStatus string  `json:"encryptStatus,omitempty"`
	Property      string  `json:"property,omitempty"`
	DiskGroup     string  `json:"diskGroup,omitempty"`
}

// StorageRAIDItem describes one RAID array entry from /queryStorageDevInfo.
type StorageRAIDItem struct {
	ID          string   `json:"id"`
	Name        string   `json:"name,omitempty"`
	Level       string   `json:"level,omitempty"`
	Status      string   `json:"status,omitempty"`
	SizeMB      float64  `json:"sizeMB"`
	FreeSpaceMB float64  `json:"freeSpaceMB"`
	DiskIDs     []string `json:"diskIds,omitempty"`
}

// StorageDevInfo is the aggregated response of /queryStorageDevInfo.
type StorageDevInfo struct {
	CycleRecord bool              `json:"cycleRecord"`
	Disks       []StorageDiskItem `json:"disks"`
	RAIDs       []StorageRAIDItem `json:"raids,omitempty"`
}

// DiskStatusItem holds one disk's live R/W & encryption status from /queryDiskStatus.
type DiskStatusItem struct {
	ID                string `json:"id"`
	DiskStatus        string `json:"diskStatus"`
	DiskEncryptStatus string `json:"diskEncryptStatus,omitempty"`
	Property          string `json:"property,omitempty"`
}

// DiskDetailInfo holds extended metadata for one disk from /queryDiskDetailInfo.
type DiskDetailInfo struct {
	ID            string  `json:"id"`
	Name          string  `json:"name,omitempty"`
	Model         string  `json:"model,omitempty"`
	SerialNum     string  `json:"serialNum,omitempty"`
	Firmware      string  `json:"firmware,omitempty"`
	InterfaceType string  `json:"interfaceType,omitempty"`
	SlotIndex     int     `json:"slotIndex,omitempty"`
	SizeMB        float64 `json:"sizeMB"`
	FreeSpaceMB   float64 `json:"freeSpaceMB"`
	DiskStatus    string  `json:"diskStatus,omitempty"`
	Property      string  `json:"property,omitempty"`
	DiskGroup     string  `json:"diskGroup,omitempty"`
	RecStartDate  string  `json:"recStartDate,omitempty"`
	RecEndDate    string  `json:"recEndDate,omitempty"`
}

// DiskModeItem holds one disk's work mode / group assignment for /queryDiskMode & /editDiskMode.
type DiskModeItem struct {
	ID        string `json:"id"`
	Property  string `json:"property"` // "read/write" | "read" | "redundant"
	DiskGroup string `json:"diskGroup,omitempty"`
}

// DiskModeConfig holds RAID/storage work mode settings from /queryDiskMode.
type DiskModeConfig struct {
	DiskMode   string         `json:"diskMode"` // e.g. "normal" | "raid"
	RAIDSwitch bool           `json:"raidSwitch"`
	Disks      []DiskModeItem `json:"disks,omitempty"`
}

// GetStorageDevInfo queries /queryStorageDevInfo for physical disks, cycleRecord, and RAID list.
func (c *Client) GetStorageDevInfo(ctx context.Context) (*StorageDevInfo, error) {
	data, err := c.CallXML(ctx, "queryStorageDevInfo", "")
	if err != nil {
		return nil, err
	}
	type rawDisk struct {
		ID                string `xml:"id,attr"`
		IDTag             string `xml:"id"`
		Name              string `xml:"name"`
		DiskInterfaceType string `xml:"diskInterfaceType"`
		SlotIndex         int    `xml:"slotIndex"`
		SerialNum         string `xml:"serialNum"`
		Model             string `xml:"model"`
		Firmware          string `xml:"firmwareVersion"`
		Size              string `xml:"size"`
		FreeSpace         string `xml:"freeSpace"`
		RecStartDate      string `xml:"recStartDate"`
		RecEndDate        string `xml:"recEndDate"`
		DiskStatus        string `xml:"diskStatus"`
		DiskEncryptStatus string `xml:"diskEncryptStatus"`
		Property          string `xml:"property"`
		DiskGroup         string `xml:"diskGroup"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			CycleRecord string `xml:"cycleRecord"`
			DiskList    struct {
				Items []rawDisk `xml:"item"`
			} `xml:"diskList"`
			DirectItems []rawDisk `xml:"item"`
			RaidList    struct {
				Items []struct {
					ID        string `xml:"id,attr"`
					Name      string `xml:"name"`
					Level     string `xml:"raidType"`
					Status    string `xml:"status"`
					Size      string `xml:"size"`
					FreeSpace string `xml:"freeSpace"`
					DiskIDs   struct {
						Items []string `xml:"item"`
					} `xml:"diskList"`
				} `xml:"item"`
			} `xml:"raidList"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryStorageDevInfo decode: %w", err)
	}
	if err := xmlStatusErr("queryStorageDevInfo", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	rawDisks := env.Content.DiskList.Items
	if len(rawDisks) == 0 {
		rawDisks = env.Content.DirectItems
	}
	res := &StorageDevInfo{
		CycleRecord: xmlBool(env.Content.CycleRecord),
		Disks:       make([]StorageDiskItem, 0, len(rawDisks)),
	}
	for i, d := range rawDisks {
		id := strings.TrimSpace(d.ID)
		if id == "" {
			id = strings.TrimSpace(d.IDTag)
		}
		if id == "" {
			id = strconv.Itoa(i + 1)
		}
		nm := strings.TrimSpace(d.Name)
		if nm == "" {
			if d.SlotIndex > 0 {
				iface := strings.TrimSpace(d.DiskInterfaceType)
				if iface == "" {
					iface = "SATA"
				}
				nm = fmt.Sprintf("%s-%d", iface, d.SlotIndex)
			} else {
				nm = fmt.Sprintf("HDD-%d", i+1)
			}
		}
		res.Disks = append(res.Disks, StorageDiskItem{
			ID:            id,
			Name:          nm,
			InterfaceType: strings.TrimSpace(d.DiskInterfaceType),
			SlotIndex:     d.SlotIndex,
			SerialNum:     strings.TrimSpace(d.SerialNum),
			Model:         strings.TrimSpace(d.Model),
			Firmware:      strings.TrimSpace(d.Firmware),
			SizeMB:        parseFlexibleFloat(d.Size),
			FreeSpaceMB:   parseFlexibleFloat(d.FreeSpace),
			RecStartDate:  strings.TrimSpace(d.RecStartDate),
			RecEndDate:    strings.TrimSpace(d.RecEndDate),
			DiskStatus:    strings.TrimSpace(d.DiskStatus),
			EncryptStatus: strings.TrimSpace(d.DiskEncryptStatus),
			Property:      strings.TrimSpace(d.Property),
			DiskGroup:     strings.TrimSpace(d.DiskGroup),
		})
	}
	for _, r := range env.Content.RaidList.Items {
		res.RAIDs = append(res.RAIDs, StorageRAIDItem{
			ID:          strings.TrimSpace(r.ID),
			Name:        strings.TrimSpace(r.Name),
			Level:       strings.TrimSpace(r.Level),
			Status:      strings.TrimSpace(r.Status),
			SizeMB:      parseFlexibleFloat(r.Size),
			FreeSpaceMB: parseFlexibleFloat(r.FreeSpace),
			DiskIDs:     r.DiskIDs.Items,
		})
	}
	return res, nil
}

// GetDiskStatus queries /queryDiskStatus and returns a map keyed by opaque disk ID.
func (c *Client) GetDiskStatus(ctx context.Context) (map[string]DiskStatusItem, error) {
	data, err := c.CallXML(ctx, "queryDiskStatus", "")
	if err != nil {
		return nil, err
	}
	type rawStatus struct {
		ID                string `xml:"id,attr"`
		DiskID            string `xml:"diskId"`
		DiskStatus        string `xml:"diskStatus"`
		DiskEncryptStatus string `xml:"diskEncryptStatus"`
		Property          string `xml:"property"`
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Items    []rawStatus `xml:"item"`
			DiskList struct {
				Items []rawStatus `xml:"item"`
			} `xml:"diskList"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryDiskStatus decode: %w", err)
	}
	if err := xmlStatusErr("queryDiskStatus", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	items := env.Content.Items
	if len(items) == 0 {
		items = env.Content.DiskList.Items
	}
	out := make(map[string]DiskStatusItem, len(items))
	for _, it := range items {
		id := strings.TrimSpace(it.ID)
		if id == "" {
			id = strings.TrimSpace(it.DiskID)
		}
		if id == "" {
			continue
		}
		out[id] = DiskStatusItem{
			ID:                id,
			DiskStatus:        strings.TrimSpace(it.DiskStatus),
			DiskEncryptStatus: strings.TrimSpace(it.DiskEncryptStatus),
			Property:          strings.TrimSpace(it.Property),
		}
	}
	return out, nil
}

// GetDiskDetailInfo queries /queryDiskDetailInfo for one opaque disk ID.
func (c *Client) GetDiskDetailInfo(ctx context.Context, diskID string) (*DiskDetailInfo, error) {
	diskID = strings.TrimSpace(diskID)
	if diskID == "" {
		return nil, fmt.Errorf("tvt queryDiskDetailInfo: %w: empty diskId", ErrInvalidParam)
	}
	data, err := c.CallXML(ctx, "queryDiskDetailInfo", fmt.Sprintf(`<condition><diskId>%s</diskId></condition>`, xmlEscapeText(diskID)))
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			Name          string `xml:"name"`
			Model         string `xml:"model"`
			SerialNum     string `xml:"serialNum"`
			Firmware      string `xml:"firmwareVersion"`
			InterfaceType string `xml:"diskInterfaceType"`
			SlotIndex     int    `xml:"slotIndex"`
			Size          string `xml:"size"`
			FreeSpace     string `xml:"freeSpace"`
			DiskStatus    string `xml:"diskStatus"`
			Property      string `xml:"property"`
			DiskGroup     string `xml:"diskGroup"`
			RecStartDate  string `xml:"recStartDate"`
			RecEndDate    string `xml:"recEndDate"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryDiskDetailInfo decode: %w", err)
	}
	if err := xmlStatusErr("queryDiskDetailInfo", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	ct := env.Content
	return &DiskDetailInfo{
		ID:            diskID,
		Name:          strings.TrimSpace(ct.Name),
		Model:         strings.TrimSpace(ct.Model),
		SerialNum:     strings.TrimSpace(ct.SerialNum),
		Firmware:      strings.TrimSpace(ct.Firmware),
		InterfaceType: strings.TrimSpace(ct.InterfaceType),
		SlotIndex:     ct.SlotIndex,
		SizeMB:        parseFlexibleFloat(ct.Size),
		FreeSpaceMB:   parseFlexibleFloat(ct.FreeSpace),
		DiskStatus:    strings.TrimSpace(ct.DiskStatus),
		Property:      strings.TrimSpace(ct.Property),
		DiskGroup:     strings.TrimSpace(ct.DiskGroup),
		RecStartDate:  strings.TrimSpace(ct.RecStartDate),
		RecEndDate:    strings.TrimSpace(ct.RecEndDate),
	}, nil
}

func mapNVMSDiskWorkType(diskStatus, prop string) (workType string, isError, isNeedFormat bool) {
	combined := strings.ToLower(strings.TrimSpace(diskStatus) + " " + strings.TrimSpace(prop))
	switch {
	case strings.Contains(combined, "bad") || strings.Contains(combined, "error") || strings.Contains(combined, "damage") || strings.Contains(combined, "offline"):
		isError = true
	}
	if strings.Contains(combined, "unformat") || strings.Contains(combined, "needformat") {
		isNeedFormat = true
	}
	switch {
	case strings.Contains(combined, "redundant"):
		workType = "Redundant"
	case strings.Contains(combined, "read/write") || strings.Contains(combined, "readwrite") || strings.Contains(combined, "rw"):
		workType = "ReadWrite"
	case strings.Contains(combined, "read"):
		workType = "ReadOnly"
	default:
		workType = "ReadWrite"
	}
	return workType, isError, isNeedFormat
}

// GetStorageInfo queries NVR HDD capacity and status via the real NVMS-9000
// endpoints: /queryStorageDevInfo + /queryDiskStatus + /queryDiskDetailInfo.
func (c *Client) GetStorageInfo(ctx context.Context) ([]dahua.StorageDevice, error) {
	info, err := c.GetStorageDevInfo(ctx)
	if err != nil {
		return nil, err
	}
	statusMap, _ := c.GetDiskStatus(ctx)

	out := make([]dahua.StorageDevice, 0, len(info.Disks))
	for _, d := range info.Disks {
		stStr := d.DiskStatus
		prop := d.Property
		if ds, ok := statusMap[d.ID]; ok {
			if ds.DiskStatus != "" {
				stStr = ds.DiskStatus
			}
			if ds.Property != "" {
				prop = ds.Property
			}
		}
		sizeMB := d.SizeMB
		freeMB := d.FreeSpaceMB
		if sizeMB <= 0 || stStr == "" {
			if det, derr := c.GetDiskDetailInfo(ctx, d.ID); derr == nil && det != nil {
				if sizeMB <= 0 && det.SizeMB > 0 {
					sizeMB = det.SizeMB
				}
				if freeMB <= 0 && det.FreeSpaceMB > 0 {
					freeMB = det.FreeSpaceMB
				}
				if stStr == "" && det.DiskStatus != "" {
					stStr = det.DiskStatus
				}
				if prop == "" && det.Property != "" {
					prop = det.Property
				}
			}
		}
		if stStr == "" {
			stStr = "read/write"
		}
		tot := int64(sizeMB * 1024 * 1024)
		free := int64(freeMB * 1024 * 1024)
		used := tot - free
		if used < 0 {
			used = 0
		}
		workType, isErr, isNeedFmt := mapNVMSDiskWorkType(stStr, prop)
		out = append(out, dahua.StorageDevice{
			Name:  d.Name,
			State: stStr,
			Details: []dahua.StorageDetail{{
				Path:         d.ID,
				Type:         workType,
				TotalBytes:   tot,
				UsedBytes:    used,
				IsError:      isErr,
				IsNeedFormat: isNeedFmt,
			}},
		})
	}
	return out, nil
}

// FormatDisk formats one storage disk by opaque disk ID (or matching display name)
// via POST /formatDisk with the required NVMS-9000 high-privilege <auth> block.
func (c *Client) FormatDisk(ctx context.Context, diskID string) error {
	diskID = strings.TrimSpace(diskID)
	if diskID == "" {
		return fmt.Errorf("tvt formatDisk: %w: empty diskId", ErrInvalidParam)
	}
	// Resolve human-friendly name (e.g. "SATA-1") to opaque disk ID when possible.
	if info, err := c.GetStorageDevInfo(ctx); err == nil && info != nil {
		for _, d := range info.Disks {
			if d.ID == diskID || strings.EqualFold(d.Name, diskID) {
				diskID = d.ID
				break
			}
		}
	}
	resp, err := c.callXMLBuilder(ctx, "formatDisk", func() string {
		return fmt.Sprintf(`<content><diskIds type="list"><item>%s</item></diskIds></content>%s`,
			xmlEscapeText(diskID), c.AuthBlockXML())
	})
	if err != nil {
		return err
	}
	return checkXMLSuccess("formatDisk", resp)
}

// GetDiskMode queries RAID / disk work mode configuration via POST /queryDiskMode.
func (c *Client) GetDiskMode(ctx context.Context) (*DiskModeConfig, error) {
	data, err := c.CallXML(ctx, "queryDiskMode", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			DiskMode   string `xml:"diskMode"`
			RAIDSwitch string `xml:"raidSwitch"`
			DiskList   struct {
				Items []struct {
					ID        string `xml:"id,attr"`
					Property  string `xml:"property"`
					DiskGroup string `xml:"diskGroup"`
				} `xml:"item"`
			} `xml:"diskList"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt queryDiskMode decode: %w", err)
	}
	if err := xmlStatusErr("queryDiskMode", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}
	cfg := &DiskModeConfig{
		DiskMode:   strings.TrimSpace(env.Content.DiskMode),
		RAIDSwitch: xmlBool(env.Content.RAIDSwitch),
	}
	for _, it := range env.Content.DiskList.Items {
		cfg.Disks = append(cfg.Disks, DiskModeItem{
			ID:        strings.TrimSpace(it.ID),
			Property:  strings.TrimSpace(it.Property),
			DiskGroup: strings.TrimSpace(it.DiskGroup),
		})
	}
	return cfg, nil
}

// SetDiskMode updates RAID / disk work mode configuration via POST /editDiskMode
// with the required NVMS-9000 high-privilege <auth> block.
func (c *Client) SetDiskMode(ctx context.Context, cfg DiskModeConfig) error {
	var b strings.Builder
	b.WriteString(`<content>`)
	if cfg.DiskMode != "" {
		fmt.Fprintf(&b, `<diskMode>%s</diskMode>`, xmlEscapeText(cfg.DiskMode))
	}
	fmt.Fprintf(&b, `<raidSwitch>%s</raidSwitch>`, boolToXML(cfg.RAIDSwitch))
	if len(cfg.Disks) > 0 {
		fmt.Fprintf(&b, `<diskList type="list" count="%d">`, len(cfg.Disks))
		for _, d := range cfg.Disks {
			fmt.Fprintf(&b, `<item id="%s">`, xmlEscapeText(d.ID))
			if d.Property != "" {
				fmt.Fprintf(&b, `<property>%s</property>`, xmlEscapeText(d.Property))
			}
			if d.DiskGroup != "" {
				fmt.Fprintf(&b, `<diskGroup>%s</diskGroup>`, xmlEscapeText(d.DiskGroup))
			}
			b.WriteString(`</item>`)
		}
		b.WriteString(`</diskList>`)
	}
	b.WriteString(`</content>`)
	contentXML := b.String()

	resp, err := c.callXMLBuilder(ctx, "editDiskMode", func() string {
		return contentXML + c.AuthBlockXML()
	})
	if err != nil {
		return err
	}
	return checkXMLSuccess("editDiskMode", resp)
}

func (c *Client) rebootXML(ctx context.Context) error {
	resp, err := c.CallXML(ctx, "reboot", "")
	if err != nil {
		return err
	}
	return checkXMLSuccess("reboot", resp)
}

func checkXMLSuccess(action string, raw []byte) error {
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
	}
	if err := xml.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("tvt %s decode: %w", action, err)
	}
	if !strings.EqualFold(env.Status, "success") {
		return mapNVMSError(action, env.ErrorCode)
	}
	return nil
}
