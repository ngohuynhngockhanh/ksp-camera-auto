package dahua

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// deviceTimeLayout is Dahua's device-local timestamp format used by
// mediaFileFind conditions and file infos ("2026-07-18 21:31:07").
const deviceTimeLayout = "2006-01-02 15:04:05"

func hasControlOrInvalidBytes(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// sanitizeRecording filters out corrupt/unclosed Dahua mediaFileFind entries
// (e.g. Cam-SD dirty FAT slots with type="dav_", control-byte FilePath,
// Length==0 && VideoStream=="", inverted timestamps endTime<=startTime,
// uint32-underflowed Duration, or impossible tiny full-day/future stubs)
// while preserving all valid NVR & Cam-SD records.
func sanitizeRecording(r Recording, rawDur int64) (Recording, bool) {
	return sanitizeRecordingAt(r, rawDur, time.Now())
}

func sanitizeRecordingAt(r Recording, rawDur int64, now time.Time) (Recording, bool) {
	r.Type = strings.TrimSpace(r.Type)
	r.StartTime = strings.TrimSpace(r.StartTime)
	r.EndTime = strings.TrimSpace(r.EndTime)
	r.VideoStream = strings.TrimSpace(r.VideoStream)

	if strings.HasSuffix(r.Type, "_") {
		return Recording{}, false
	}
	if hasControlOrInvalidBytes(r.FilePath) {
		return Recording{}, false
	}
	if r.Length < 0 || (r.Length == 0 && r.VideoStream == "") {
		return Recording{}, false
	}
	if r.StartTime == "" || r.EndTime == "" {
		return Recording{}, false
	}
	st, err1 := time.ParseInLocation(deviceTimeLayout, r.StartTime, time.Local)
	et, err2 := time.ParseInLocation(deviceTimeLayout, r.EndTime, time.Local)
	if err1 != nil || err2 != nil || !et.After(st) {
		return Recording{}, false
	}
	spanSec := int64(et.Sub(st).Seconds())
	if spanSec <= 0 {
		return Recording{}, false
	}
	// Drop obvious corrupt Cam-SD/FAT stub entries such as full-day
	// 00.00.00-23.59.50[R][0@0][0].dav placeholders (86390s, ~195 KB):
	//  1. >12h span with non-zero <1 MiB payload (<24 B/s — impossible for video).
	//  2. >2h span ending >15m in the future with non-zero <1 MiB payload
	//     (preserves valid active 1h NVR slots, Length==0 writing entries, and
	//     valid clips from cameras with minor clock skew).
	const (
		corruptStubLongSpanSec   = 12 * 3600
		corruptStubFutureSpanSec = 2 * 3600
		corruptStubMaxBytes      = 1 << 20 // 1 MiB
		corruptStubFutureMargin  = 15 * time.Minute
	)
	if r.Length > 0 && r.Length < corruptStubMaxBytes {
		if spanSec > corruptStubLongSpanSec {
			return Recording{}, false
		}
		if spanSec > corruptStubFutureSpanSec && !now.IsZero() && et.After(now.Add(corruptStubFutureMargin)) {
			return Recording{}, false
		}
	}
	if rawDur <= 0 || rawDur < spanSec-60 || rawDur > spanSec+60 {
		rawDur = spanSec
	}
	const maxSafeDur = int64(1<<31 - 1)
	if rawDur > maxSafeDur {
		rawDur = maxSafeDur
	}
	r.Duration = int(rawDur)
	return r, true
}

// Recording is one recorded file segment on the device, as returned by
// mediaFileFind.findNextFile. Times are the device's own local times (no
// timezone). FilePath is the on-device path (e.g. under /mnt/sd) — kept for
// reference/debugging; playback is by time range over RTSP, not by path.
type Recording struct {
	Channel     int      `json:"channel"`
	StartTime   string   `json:"startTime"`
	EndTime     string   `json:"endTime"`
	Duration    int      `json:"duration"` // seconds
	Type        string   `json:"type"`     // "dav"
	VideoStream string   `json:"videoStream"`
	Length      int64    `json:"length"` // bytes
	FilePath    string   `json:"filePath"`
	Events      []string `json:"events"`
}

func decodeFindNextFileParams(params json.RawMessage, channel int) (int, []Recording, error) {
	var p struct {
		Found int `json:"found"`
		Infos []struct {
			Channel     int      `json:"Channel"`
			StartTime   string   `json:"StartTime"`
			EndTime     string   `json:"EndTime"`
			Duration    int64    `json:"Duration"`
			Type        string   `json:"Type"`
			VideoStream string   `json:"VideoStream"`
			Length      int64    `json:"Length"`
			FilePath    string   `json:"FilePath"`
			Events      []string `json:"Events"`
		} `json:"infos"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return 0, nil, err
	}
	out := make([]Recording, 0, len(p.Infos))
	for _, in := range p.Infos {
		if in.Channel != channel {
			continue
		}
		clean, ok := sanitizeRecording(Recording{
			Channel:     in.Channel,
			StartTime:   in.StartTime,
			EndTime:     in.EndTime,
			Type:        in.Type,
			VideoStream: in.VideoStream,
			Length:      in.Length,
			FilePath:    in.FilePath,
			Events:      in.Events,
		}, in.Duration)
		if !ok {
			continue
		}
		out = append(out, clean)
	}
	return p.Found, out, nil
}

// FindRecordings lists recorded files on a channel between start and end via
// the mediaFileFind interface: create a finder object, run findFile with the
// time-range condition, then page through findNextFile until the device
// reports fewer than the requested count. The finder is always closed and
// destroyed. channel is 0-based (matching Profile.Channel and the device's own
// Channel field). It rides the existing DVRIP session — no HTTP/CGI needed.
func (c *Client) FindRecordings(channel int, start, end time.Time) ([]Recording, error) {
	cr, err := c.Call("mediaFileFind.factory.create", nil)
	if err != nil {
		return nil, err
	}
	var objID int64
	_ = json.Unmarshal(cr.Result, &objID)
	if objID == 0 {
		return nil, fmt.Errorf("dahua: mediaFileFind.factory.create returned no object (result=%s)", string(cr.Result))
	}
	defer func() {
		_, _ = c.CallObject("mediaFileFind.close", objID, nil)
		_, _ = c.CallObject("mediaFileFind.destroy", objID, nil)
	}()

	fr, err := c.CallObject("mediaFileFind.findFile", objID, map[string]any{
		"condition": map[string]any{
			"Channel":   channel,
			"Types":     []string{"dav"},
			"Flags":     []string{"Timing", "Event", "Manual"},
			"StartTime": start.Format(deviceTimeLayout),
			"EndTime":   end.Format(deviceTimeLayout),
		},
	})
	if err != nil {
		return nil, err
	}
	if !fr.ok() {
		// A range with no recordings returns a non-OK "no data" — surface it as
		// an empty list rather than an error so the timeline just shows nothing.
		return nil, nil
	}

	const pageSize = 100
	var out []Recording
	for page := 0; page < 500; page++ {
		nr, err := c.CallObject("mediaFileFind.findNextFile", objID, map[string]any{"count": pageSize})
		if err != nil {
			return out, nil // return what we have; a mid-page error ends paging
		}
		found, items, err := decodeFindNextFileParams(nr.Params, channel)
		if err != nil {
			return out, nil
		}
		out = append(out, items...)
		if found < pageSize {
			break
		}
		// Safety bound: a full day of dense event recordings is a few hundred
		// segments; stop far above that rather than loop forever on a device
		// that never reports a short page.
		if len(out) >= 20000 {
			break
		}
	}
	return out, nil
}
