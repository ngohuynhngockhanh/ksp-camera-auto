package uniview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	lapiEventSubscriptionPath = "/LAPI/V1.0/System/Event/Subscription"
	defaultEventDurationSec   = 3600
	defaultEventTypeMask      = 65535 // subscribe to motion, UMD/VCA, exception, face/vehicle alarms
)

// AlarmEvent represents one normalized event decoded from an inbound Uniview /
// Uniarch LAPI V1.0 event notification webhook payload.
type AlarmEvent struct {
	Type        string         `json:"type"`                  // e.g. "MotionDetection", "UltraMotionDetection", "CrossLine", "Intrusion", "DiskFull"
	SubType     string         `json:"subType,omitempty"`     // optional sub-classification (e.g. "Human", "Vehicle", raw numeric code)
	Channel     int            `json:"channel"`               // channel ID as reported by LAPI (0 on IPC, 1..N on NVR, -1 if system)
	Active      bool           `json:"active"`                // true = triggered/active, false = cleared/inactive
	Time        time.Time      `json:"time"`                  // event timestamp
	SnapshotB64 string         `json:"snapshotB64,omitempty"` // optional Base64 JPEG from StructureInfo/ImageInfo
	Raw         map[string]any `json:"raw,omitempty"`
}

// SubscribeEventPush creates a LAPI V1.0 HTTP/HTTPS event push subscription via
// POST /LAPI/V1.0/System/Event/Subscription and returns the device-assigned
// subscription ID for subsequent RenewSubscription / DeleteSubscription calls.
func (c *Client) SubscribeEventPush(ctx context.Context, callbackIP string, callbackPort int, callbackPath string, durationSec int) (subID string, err error) {
	if c == nil {
		return "", fmt.Errorf("uniview SubscribeEventPush: nil client: %w", ErrInvalidParam)
	}
	callbackIP = strings.TrimSpace(callbackIP)
	if callbackIP == "" {
		return "", fmt.Errorf("uniview SubscribeEventPush: callbackIP is required: %w", ErrInvalidParam)
	}
	if callbackPort < 1 || callbackPort > 65535 {
		return "", fmt.Errorf("uniview SubscribeEventPush: invalid callbackPort %d: %w", callbackPort, ErrInvalidParam)
	}
	if durationSec <= 0 {
		durationSec = defaultEventDurationSec
	}

	addrType := 2 // domain / hostname
	if ip := net.ParseIP(callbackIP); ip != nil {
		if ip.To4() != nil {
			addrType = 0 // IPv4
		} else {
			addrType = 1 // IPv6
		}
	}

	reqBody := map[string]any{
		"AddressType": addrType,
		"IPAddress":   callbackIP,
		"Port":        callbackPort,
		"Duration":    durationSec,
		"Type":        defaultEventTypeMask,
	}
	callbackPath = strings.TrimSpace(callbackPath)
	if callbackPath != "" {
		if !strings.HasPrefix(callbackPath, "/") {
			callbackPath = "/" + callbackPath
		}
		reqBody["URL"] = callbackPath
	}

	var data struct {
		ID             FlexString `json:"ID"`
		SubscriptionID FlexString `json:"SubscriptionID"`
		Reference      string     `json:"Reference"`
	}
	rb, err := c.doJSON(ctx, http.MethodPost, lapiEventSubscriptionPath, reqBody, &data)
	if err != nil {
		return "", err
	}

	subID = strings.TrimSpace(string(data.ID))
	if subID == "" {
		subID = strings.TrimSpace(string(data.SubscriptionID))
	}
	if subID == "" && rb != nil && rb.CreatedID > 0 {
		subID = strconv.Itoa(rb.CreatedID)
	}
	if subID == "" && strings.TrimSpace(data.Reference) != "" {
		ref := strings.TrimRight(strings.TrimSpace(data.Reference), "/")
		if idx := strings.LastIndexByte(ref, '/'); idx >= 0 && idx+1 < len(ref) {
			subID = ref[idx+1:]
		} else {
			subID = ref
		}
	}
	if subID == "" {
		return "", errors.New("uniview SubscribeEventPush: device returned empty subscription ID")
	}
	return subID, nil
}

// RenewSubscription extends an active LAPI event push subscription via
// PUT /LAPI/V1.0/System/Event/Subscription/<subID>.
func (c *Client) RenewSubscription(ctx context.Context, subID string, durationSec int) error {
	if c == nil {
		return fmt.Errorf("uniview RenewSubscription: nil client: %w", ErrInvalidParam)
	}
	subID = strings.TrimSpace(subID)
	if subID == "" {
		return fmt.Errorf("uniview RenewSubscription: subID is required: %w", ErrInvalidParam)
	}
	if durationSec <= 0 {
		durationSec = defaultEventDurationSec
	}
	path := lapiEventSubscriptionPath + "/" + url.PathEscape(subID)
	_, err := c.doJSON(ctx, http.MethodPut, path, map[string]any{
		"Duration": durationSec,
	}, nil)
	return err
}

// DeleteSubscription tears down an active LAPI event push subscription via
// DELETE /LAPI/V1.0/System/Event/Subscription/<subID>.
func (c *Client) DeleteSubscription(ctx context.Context, subID string) error {
	if c == nil {
		return fmt.Errorf("uniview DeleteSubscription: nil client: %w", ErrInvalidParam)
	}
	subID = strings.TrimSpace(subID)
	if subID == "" {
		return fmt.Errorf("uniview DeleteSubscription: subID is required: %w", ErrInvalidParam)
	}
	path := lapiEventSubscriptionPath + "/" + url.PathEscape(subID)
	_, err := c.doJSON(ctx, http.MethodDelete, path, nil, nil)
	return err
}

// ParseLAPIEventNotification parses an inbound Uniview / Uniarch LAPI V1.0
// JSON webhook body into one or more normalized AlarmEvent entries.
// Supports single AlarmInfo objects, AlarmInfo/AlarmInfos/AlarmList/Events
// arrays, StructureInfo AI payloads (with optional Base64 snapshot images),
// and flat top-level alarm objects.
func ParseLAPIEventNotification(body []byte) ([]AlarmEvent, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return nil, errors.New("uniview: empty LAPI event notification body")
	}

	var top map[string]any
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return nil, fmt.Errorf("uniview: decode LAPI event notification: %w", err)
	}

	now := time.Now()
	var events []AlarmEvent

	// 1. Standard AlarmInfo (object or array) and common batch array wrappers.
	for _, key := range []string{"AlarmInfo", "AlarmInfos", "AlarmList", "Events", "NotificationList"} {
		v, ok := top[key]
		if !ok || v == nil {
			continue
		}
		switch x := v.(type) {
		case map[string]any:
			if ev, ok := decodeLAPIAlarmMap(x, top, now); ok {
				events = append(events, ev)
			}
		case []any:
			for _, item := range x {
				if m, ok := item.(map[string]any); ok {
					if ev, ok := decodeLAPIAlarmMap(m, top, now); ok {
						events = append(events, ev)
					}
				}
			}
		}
	}

	// 2. StructureInfo (AI UMD / Face / LPR / Smart detection notifications with optional snapshots).
	if structInfo, ok := top["StructureInfo"].(map[string]any); ok {
		events = append(events, decodeLAPIStructureInfo(structInfo, top, now)...)
	}

	// 3. Flat top-level alarm payload fallback.
	if len(events) == 0 {
		if ev, ok := decodeLAPIAlarmMap(top, top, now); ok {
			events = append(events, ev)
		}
	}

	if len(events) == 0 {
		return nil, errors.New("uniview: LAPI notification contained no recognizable alarm fields")
	}
	return events, nil
}

func decodeLAPIAlarmMap(m, root map[string]any, fallbackTime time.Time) (AlarmEvent, bool) {
	rawType, hasType := firstValue(m, "AlarmType", "EventType", "Type", "alarmType", "eventType")
	if !hasType {
		return AlarmEvent{}, false
	}
	evType, subType := normalizeLAPIAlarmType(rawType)
	if evType == "" {
		return AlarmEvent{}, false
	}

	if st := lapiFirstString(m, "SubType", "AlarmSubType", "TargetType", "ObjectType"); st != "" {
		subType = st
	}

	ch := -1
	for _, k := range []string{"AlarmSrcID", "ChannelID", "Channel", "RelatedID", "channelId", "channel"} {
		if v, ok := m[k]; ok {
			if n, ok := lapiAnyToInt(v); ok {
				ch = n
				break
			}
		}
	}
	if ch < 0 {
		for _, k := range []string{"ChannelID", "Channel", "AlarmSrcID"} {
			if v, ok := root[k]; ok {
				if n, ok := lapiAnyToInt(v); ok {
					ch = n
					break
				}
			}
		}
	}

	active := true
	if v, ok := firstValue(m, "Status", "AlarmState", "State", "Action", "Active", "status", "state"); ok {
		active = parseLAPIActive(v)
	}

	evTime := parseLAPITimestamp(m, root, fallbackTime)
	snap := extractLAPISnapshot(m)
	if snap == "" && root != nil {
		snap = extractLAPISnapshot(root)
	}

	return AlarmEvent{
		Type:        evType,
		SubType:     subType,
		Channel:     ch,
		Active:      active,
		Time:        evTime,
		SnapshotB64: snap,
		Raw:         m,
	}, true
}

func decodeLAPIStructureInfo(si, root map[string]any, fallbackTime time.Time) []AlarmEvent {
	objInfo, _ := si["ObjInfo"].(map[string]any)
	snap := extractLAPISnapshot(si)
	if snap == "" && objInfo != nil {
		snap = extractLAPISnapshot(objInfo)
	}
	evTime := parseLAPITimestamp(si, root, fallbackTime)

	ch := 0
	for _, src := range []map[string]any{objInfo, si, root} {
		if src == nil {
			continue
		}
		if v, ok := firstValue(src, "ChannelID", "AlarmSrcID", "Channel"); ok {
			if n, ok := lapiAnyToInt(v); ok {
				ch = n
				break
			}
		}
	}

	var out []AlarmEvent
	if objInfo != nil {
		if arr, ok := objInfo["FaceInfoList"].([]any); ok && len(arr) > 0 {
			out = append(out, AlarmEvent{
				Type:        "FaceDetection",
				SubType:     "Face",
				Channel:     ch,
				Active:      true,
				Time:        evTime,
				SnapshotB64: snap,
				Raw:         si,
			})
		}
		if arr, ok := objInfo["PersonInfoList"].([]any); ok && len(arr) > 0 {
			out = append(out, AlarmEvent{
				Type:        "UltraMotionDetection",
				SubType:     "Human",
				Channel:     ch,
				Active:      true,
				Time:        evTime,
				SnapshotB64: snap,
				Raw:         si,
			})
		}
		if arr, ok := objInfo["VehicleInfoList"].([]any); ok && len(arr) > 0 {
			out = append(out, AlarmEvent{
				Type:        "VehicleDetection",
				SubType:     "Vehicle",
				Channel:     ch,
				Active:      true,
				Time:        evTime,
				SnapshotB64: snap,
				Raw:         si,
			})
		}
		if arr, ok := objInfo["PlateInfoList"].([]any); ok && len(arr) > 0 {
			out = append(out, AlarmEvent{
				Type:        "PlateRecognition",
				SubType:     "LPR",
				Channel:     ch,
				Active:      true,
				Time:        evTime,
				SnapshotB64: snap,
				Raw:         si,
			})
		}
	}
	if len(out) == 0 && (snap != "" || objInfo != nil) {
		out = append(out, AlarmEvent{
			Type:        "SmartDetection",
			Channel:     ch,
			Active:      true,
			Time:        evTime,
			SnapshotB64: snap,
			Raw:         si,
		})
	}
	return out
}

func normalizeLAPIAlarmType(v any) (evType, subType string) {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if n, err := strconv.Atoi(s); err == nil {
			return mapLAPIAlarmCode(n), s
		}
		return s, ""
	case float64:
		code := int(x)
		return mapLAPIAlarmCode(code), strconv.Itoa(code)
	case int:
		return mapLAPIAlarmCode(x), strconv.Itoa(x)
	default:
		return "", ""
	}
}

func mapLAPIAlarmCode(code int) string {
	// Common Uniview LAPI V1.0 numeric AlarmType identifiers.
	switch code {
	case 1, 1001:
		return "MotionDetection"
	case 2, 1002:
		return "TamperDetection"
	case 3, 1003:
		return "VideoLoss"
	case 4, 1004:
		return "IOAlarm"
	case 5, 1005:
		return "DiskFull"
	case 6, 1006:
		return "DiskError"
	case 7, 1007:
		return "NetworkDisconnect"
	case 8, 1008:
		return "IPConflict"
	case 9, 1009:
		return "IllegalAccess"
	case 10, 1010:
		return "AudioAbnormal"
	case 1011, 2001:
		return "CrossLine"
	case 1012, 2002:
		return "Intrusion"
	case 1013, 2003:
		return "EnterArea"
	case 1014, 2004:
		return "LeaveArea"
	case 1015, 2005:
		return "UltraMotionDetection"
	case 1016, 2006:
		return "FaceDetection"
	case 1017, 2007:
		return "PlateRecognition"
	default:
		return fmt.Sprintf("Alarm_%d", code)
	}
}

func parseLAPIActive(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return int(x) != 0
	case int:
		return x != 0
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "0", "false", "off", "stop", "end", "inactive", "clear":
			return false
		default:
			return true
		}
	default:
		return true
	}
}

func parseLAPITimestamp(m, root map[string]any, fallback time.Time) time.Time {
	for _, src := range []map[string]any{m, root} {
		if src == nil {
			continue
		}
		for _, k := range []string{"TimeStamp", "Timestamp", "Time", "AlarmTime", "TriggerTime"} {
			v, ok := src[k]
			if !ok {
				continue
			}
			switch x := v.(type) {
			case float64:
				n := int64(x)
				if n > 1_000_000_000_000 {
					return time.UnixMilli(n)
				}
				if n > 1_000_000_000 {
					return time.Unix(n, 0)
				}
			case string:
				s := strings.TrimSpace(x)
				if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 1_000_000_000 {
					if n > 1_000_000_000_000 {
						return time.UnixMilli(n)
					}
					return time.Unix(n, 0)
				}
				for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
					if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
						return t
					}
				}
			}
		}
	}
	return fallback
}

func extractLAPISnapshot(m map[string]any) string {
	for _, k := range []string{"PicData", "SnapImage", "Picture", "ImageData"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	if arr, ok := m["ImageInfo"].([]any); ok {
		for _, item := range arr {
			if im, ok := item.(map[string]any); ok {
				if s := lapiFirstString(im, "Data", "PicData", "Base64"); s != "" {
					return s
				}
			}
		}
	}
	return ""
}

func firstValue(m map[string]any, keys ...string) (any, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v, true
		}
	}
	return nil, false
}

func lapiFirstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func lapiAnyToInt(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		return n, err == nil
	default:
		return 0, false
	}
}
