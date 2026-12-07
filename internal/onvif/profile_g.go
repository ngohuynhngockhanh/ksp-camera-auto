package onvif

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mediaexport"
)

// RecordingTrack summarizes one track inside an ONVIF Profile G recording.
type RecordingTrack struct {
	TrackToken  string
	TrackType   string // "Video" | "Audio" | "Metadata"
	Description string
}

// RecordingItem describes one recording container returned by Recording.GetRecordings.
type RecordingItem struct {
	Token    string
	SourceID string
	Name     string
	Location string
	Content  string
	Tracks   []RecordingTrack
}

// RecordingSummary summarizes the global archive span from Search.GetRecordingSummary.
type RecordingSummary struct {
	DataFrom         time.Time
	DataUntil        time.Time
	NumberRecordings int
}

// RecordingInfo holds per-recording time bounds from Search.GetRecordingInformation.
type RecordingInfo struct {
	RecordingToken    string
	EarliestRecording time.Time
	LatestRecording   time.Time
	Status            string // "Initiated" | "Recording" | "Stopped" | "Removing" | "Removed"
	Content           string
}

// HasProfileG reports whether the device advertised ONVIF Profile G Recording,
// Search, and Replay services.
func (c *Client) HasProfileG(ctx context.Context) bool {
	return c.HasService(ctx, NSRecording) && c.HasService(ctx, NSSearch) && c.HasService(ctx, NSReplay)
}

// GetRecordings enumerates ONVIF Profile G recording tokens via Recording.GetRecordings.
func (c *Client) GetRecordings(ctx context.Context) ([]RecordingItem, error) {
	if !c.HasService(ctx, NSRecording) {
		return nil, fmt.Errorf("%w: Profile G Recording service not advertised", ErrUnsupported)
	}
	data, err := c.callService(ctx, NSRecording, `<trc:GetRecordings/>`, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Items []struct {
					Token         string `xml:"RecordingToken"`
					Configuration struct {
						Source struct {
							SourceId string `xml:"SourceId"`
							Name     string `xml:"Name"`
							Location string `xml:"Location"`
						} `xml:"Source"`
						Content string `xml:"Content"`
					} `xml:"Configuration"`
					Tracks struct {
						Track []struct {
							TrackToken    string `xml:"TrackToken"`
							Configuration struct {
								TrackType   string `xml:"TrackType"`
								Description string `xml:"Description"`
							} `xml:"Configuration"`
						} `xml:"Track"`
					} `xml:"Tracks"`
				} `xml:"RecordingItem"`
			} `xml:"GetRecordingsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetRecordings decode: %w", err)
	}
	out := make([]RecordingItem, 0, len(env.Body.Resp.Items))
	for _, it := range env.Body.Resp.Items {
		tok := strings.TrimSpace(it.Token)
		if tok == "" {
			continue
		}
		tracks := make([]RecordingTrack, 0, len(it.Tracks.Track))
		for _, tr := range it.Tracks.Track {
			tracks = append(tracks, RecordingTrack{
				TrackToken:  strings.TrimSpace(tr.TrackToken),
				TrackType:   strings.TrimSpace(tr.Configuration.TrackType),
				Description: strings.TrimSpace(tr.Configuration.Description),
			})
		}
		out = append(out, RecordingItem{
			Token:    tok,
			SourceID: strings.TrimSpace(it.Configuration.Source.SourceId),
			Name:     strings.TrimSpace(it.Configuration.Source.Name),
			Location: strings.TrimSpace(it.Configuration.Source.Location),
			Content:  strings.TrimSpace(it.Configuration.Content),
			Tracks:   tracks,
		})
	}
	return out, nil
}

// GetRecordingSummary queries Search.GetRecordingSummary.
func (c *Client) GetRecordingSummary(ctx context.Context) (RecordingSummary, error) {
	if !c.HasService(ctx, NSSearch) {
		return RecordingSummary{}, fmt.Errorf("%w: Profile G Search service not advertised", ErrUnsupported)
	}
	data, err := c.callService(ctx, NSSearch, `<tse:GetRecordingSummary/>`, true, false)
	if err != nil {
		return RecordingSummary{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Summary struct {
					DataFrom         string `xml:"DataFrom"`
					DataUntil        string `xml:"DataUntil"`
					NumberRecordings int    `xml:"NumberRecordings"`
				} `xml:"Summary"`
			} `xml:"GetRecordingSummaryResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return RecordingSummary{}, fmt.Errorf("onvif GetRecordingSummary decode: %w", err)
	}
	s := env.Body.Resp.Summary
	out := RecordingSummary{
		NumberRecordings: s.NumberRecordings,
	}
	if t, perr := parseONVIFTimestamp(s.DataFrom); perr == nil {
		out.DataFrom = t.UTC()
	}
	if t, perr := parseONVIFTimestamp(s.DataUntil); perr == nil {
		out.DataUntil = t.UTC()
	}
	return out, nil
}

// GetRecordingInformation queries Search.GetRecordingInformation for recToken.
func (c *Client) GetRecordingInformation(ctx context.Context, recToken string) (RecordingInfo, error) {
	if !c.HasService(ctx, NSSearch) {
		return RecordingInfo{}, fmt.Errorf("%w: Profile G Search service not advertised", ErrUnsupported)
	}
	recToken = strings.TrimSpace(recToken)
	if recToken == "" {
		return RecordingInfo{}, fmt.Errorf("%w: empty recording token", ErrInvalidParam)
	}
	body := fmt.Sprintf(`<tse:GetRecordingInformation><tse:RecordingToken>%s</tse:RecordingToken></tse:GetRecordingInformation>`,
		xmlEscapeText(recToken))
	data, err := c.callService(ctx, NSSearch, body, true, false)
	if err != nil {
		return RecordingInfo{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Info struct {
					RecordingToken string `xml:"RecordingToken"`
					Earliest       string `xml:"EarliestRecording"`
					Latest         string `xml:"LatestRecording"`
					Status         string `xml:"RecordingStatus"`
					Content        string `xml:"Content"`
				} `xml:"RecordingInformation"`
			} `xml:"GetRecordingInformationResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return RecordingInfo{}, fmt.Errorf("onvif GetRecordingInformation decode: %w", err)
	}
	inf := env.Body.Resp.Info
	out := RecordingInfo{
		RecordingToken: strings.TrimSpace(inf.RecordingToken),
		Status:         strings.TrimSpace(inf.Status),
		Content:        strings.TrimSpace(inf.Content),
	}
	if out.RecordingToken == "" {
		out.RecordingToken = recToken
	}
	if t, perr := parseONVIFTimestamp(inf.Earliest); perr == nil {
		out.EarliestRecording = t.UTC()
	}
	if t, perr := parseONVIFTimestamp(inf.Latest); perr == nil {
		out.LatestRecording = t.UTC()
	}
	return out, nil
}

func parseONVIFTimestamp(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, fmt.Errorf("empty timestamp")
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q", raw)
}

// isEmptyRecordingSpan detects empty SD/HDD archive bounds such as HeroSpeed
// FW 20.1.33.1 returning 1970-01-01T00:00:00Z when no recordings exist yet.
func isEmptyRecordingSpan(earliest, latest time.Time) bool {
	if earliest.IsZero() || latest.IsZero() {
		return true
	}
	if latest.Year() <= 1970 {
		return true
	}
	return !latest.After(earliest)
}

// resolveRecordingToken resolves the Profile G RecordingToken for 0-based channel ch0.
func (c *Client) resolveRecordingToken(ctx context.Context, ch0 int) (string, error) {
	if ch0 < 0 {
		return "", fmt.Errorf("%w: channel %d must be >= 0", ErrInvalidParam, ch0)
	}
	items, err := c.GetRecordings(ctx)
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", nil
	}

	// 1. Try matching against channel topology VideoSourceToken / VideoSourceConfigToken.
	if ch, terr := c.ResolveChannel(ctx, ch0); terr == nil {
		for _, it := range items {
			if it.SourceID != "" && (it.SourceID == ch.VideoSourceToken || it.SourceID == ch.VideoSourceConfigToken) {
				return it.Token, nil
			}
		}
	}

	// 2. Match explicit 1-based channel number encoded inside RecordingToken (e.g. Record_1_0, RecordingToken-1).
	ch1 := ch0 + 1
	for _, it := range items {
		if n, ok := extractTrailingOrFirstNum(it.Token); ok && n == ch1 {
			return it.Token, nil
		}
	}

	// 3. Positional fallback.
	if ch0 < len(items) {
		return items[ch0].Token, nil
	}
	return "", fmt.Errorf("%w: no recording token for channel %d (found %d recording(s))", ErrInvalidParam, ch0, len(items))
}

// FindRecordings queries ONVIF Profile G recorded intervals on 0-based channel
// ch0 over [start, end]:
//  1. Gates on Profile G Recording/Search services (returns ErrUnsupported when absent).
//  2. Resolves RecordingToken dynamically via GetRecordings.
//  3. Checks GetRecordingInformation with an epoch-1970 empty guard (empty SD -> nil, nil).
//  4. Queries FindEvents (tns1:RecordingHistory/Recording/State) in <=24h reverse-
//     chronological chunks with guaranteed defer EndSearch cleanup.
//  5. Falls back to Search.FindRecordings if FindEvents is unsupported, and finally
//     clamped hourly slicing only when confirmed archive footage exists.
func (c *Client) FindRecordings(ctx context.Context, ch0 int, start, end time.Time) ([]dahua.Recording, error) {
	if !c.HasService(ctx, NSRecording) || !c.HasService(ctx, NSSearch) {
		return nil, fmt.Errorf("%w: Profile G Recording/Search services not advertised", ErrUnsupported)
	}
	if ch0 < 0 {
		return nil, fmt.Errorf("%w: channel %d must be >= 0", ErrInvalidParam, ch0)
	}
	if !end.After(start) {
		return nil, nil
	}

	recToken, err := c.resolveRecordingToken(ctx, ch0)
	if err != nil {
		return nil, err
	}
	if recToken == "" {
		return nil, nil
	}

	info, err := c.GetRecordingInformation(ctx, recToken)
	if err != nil {
		if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrAccountLocked) || errors.Is(err, ErrUnsupported) {
			return nil, err
		}
		// Some cameras reject GetRecordingInformation but still support FindRecordings; try FindRecordings.
		if fr, ferr := c.findRecordingsSearchFallback(ctx, ch0, recToken, start, end); ferr == nil {
			return fr, nil
		}
		return nil, err
	}
	if isEmptyRecordingSpan(info.EarliestRecording, info.LatestRecording) {
		return nil, nil
	}

	winStart := start
	if info.EarliestRecording.After(winStart) {
		winStart = info.EarliestRecording.In(time.Local)
	}
	winEnd := end
	if info.LatestRecording.Before(winEnd) {
		winEnd = info.LatestRecording.In(time.Local)
	}
	if !winEnd.After(winStart) {
		return nil, nil
	}

	// Extreme > 7-day queries degrade directly to clamped hourly intervals.
	if winEnd.Sub(winStart) > 7*24*time.Hour {
		return sliceHourlyRecordings(ch0, recToken, winStart, winEnd), nil
	}

	// Primary path: FindEvents in <= 24h reverse-chronological chunks (newest first).
	const chunkSpan = 24 * time.Hour
	var (
		allRecs       []dahua.Recording
		anyChunkOK    bool
		chunksAttempt int
	)
	for curEnd := winEnd; curEnd.After(winStart); {
		curStart := curEnd.Add(-chunkSpan)
		if curStart.Before(winStart) {
			curStart = winStart
		}
		if anyChunkOK {
			if dl, ok := ctx.Deadline(); ok && time.Until(dl) < 4*time.Second {
				break
			}
		}
		chunksAttempt++
		recs, validResp, ferr := c.findEventsChunk(ctx, ch0, recToken, curStart, curEnd)
		if ferr == nil && validResp {
			anyChunkOK = true
			allRecs = append(allRecs, recs...)
		} else if !anyChunkOK && chunksAttempt == 1 {
			if errors.Is(ferr, ErrAuthFailed) || errors.Is(ferr, ErrAccountLocked) {
				return nil, ferr
			}
			// FindEvents unsupported on this camera -> try FindRecordings fallback,
			// then clamped hourly slicing for the verified archive span.
			if fr, rerr := c.findRecordingsSearchFallback(ctx, ch0, recToken, winStart, winEnd); rerr == nil && len(fr) > 0 {
				return fr, nil
			}
			return sliceHourlyRecordings(ch0, recToken, winStart, winEnd), nil
		}
		curEnd = curStart
	}

	if !anyChunkOK {
		return sliceHourlyRecordings(ch0, recToken, winStart, winEnd), nil
	}
	if len(allRecs) == 0 {
		return nil, nil
	}
	sort.Slice(allRecs, func(i, j int) bool {
		if allRecs[i].StartTime != allRecs[j].StartTime {
			return allRecs[i].StartTime < allRecs[j].StartTime
		}
		return allRecs[i].EndTime < allRecs[j].EndTime
	})
	return coalesceRecordings(allRecs), nil
}

func (c *Client) endSearchBestEffort(searchTok string) {
	if strings.TrimSpace(searchTok) == "" {
		return
	}
	ectx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	body := fmt.Sprintf(`<tse:EndSearch><tse:SearchToken>%s</tse:SearchToken></tse:EndSearch>`, xmlEscapeText(searchTok))
	_, _ = c.callService(ectx, NSSearch, body, true, false)
}

func (c *Client) findEventsChunk(ctx context.Context, ch0 int, recToken string, winStart, winEnd time.Time) ([]dahua.Recording, bool, error) {
	findBody := fmt.Sprintf(
		`<tse:FindEvents><tse:StartPoint>%s</tse:StartPoint><tse:EndPoint>%s</tse:EndPoint>`+
			`<tse:Scope><tt:IncludedRecordings>%s</tt:IncludedRecordings></tse:Scope>`+
			`<tse:SearchFilter><tt:TopicExpression Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:RecordingHistory/Recording/State</tt:TopicExpression></tse:SearchFilter>`+
			`<tse:IncludeStartState>true</tse:IncludeStartState><tse:KeepAliveTime>PT10S</tse:KeepAliveTime></tse:FindEvents>`,
		winStart.UTC().Format("2006-01-02T15:04:05Z"),
		winEnd.UTC().Format("2006-01-02T15:04:05Z"),
		xmlEscapeText(recToken),
	)
	feData, err := c.callService(ctx, NSSearch, findBody, true, false)
	if err != nil {
		return nil, false, err
	}
	var feEnv struct {
		Body struct {
			Resp struct {
				SearchToken string `xml:"SearchToken"`
			} `xml:"FindEventsResponse"`
		} `xml:"Body"`
	}
	if xml.Unmarshal(feData, &feEnv) != nil || strings.TrimSpace(feEnv.Body.Resp.SearchToken) == "" {
		return nil, false, fmt.Errorf("onvif FindEvents missing SearchToken")
	}
	searchTok := strings.TrimSpace(feEnv.Body.Resp.SearchToken)
	defer c.endSearchBestEffort(searchTok)

	type stateEv struct {
		at          time.Time
		isRecording bool
	}
	var (
		events       []stateEv
		gotValidPage bool
		startedAt    = time.Now()
	)
	for page := 0; page < 40; page++ {
		if page > 0 && time.Since(startedAt) > 10*time.Second {
			break
		}
		resBody := fmt.Sprintf(`<tse:GetEventSearchResults><tse:SearchToken>%s</tse:SearchToken><tse:MinResults>1</tse:MinResults><tse:MaxResults>200</tse:MaxResults><tse:WaitTime>PT2S</tse:WaitTime></tse:GetEventSearchResults>`,
			xmlEscapeText(searchTok))
		rData, err := c.callService(ctx, NSSearch, resBody, true, false)
		if err != nil {
			break
		}
		var rEnv struct {
			Body struct {
				Resp struct {
					List struct {
						State   string `xml:"SearchState"`
						Results []struct {
							Time  string `xml:"Time"`
							Event struct {
								Topic   string `xml:"Topic"`
								Message struct {
									Inner struct {
										Data struct {
											Items []struct {
												Name  string `xml:"Name,attr"`
												Value string `xml:"Value,attr"`
											} `xml:"SimpleItem"`
										} `xml:"Data"`
									} `xml:"Message"`
								} `xml:"Message"`
							} `xml:"Event"`
						} `xml:"Result"`
					} `xml:"ResultList"`
				} `xml:"GetEventSearchResultsResponse"`
			} `xml:"Body"`
		}
		if xml.Unmarshal(rData, &rEnv) != nil {
			break
		}
		gotValidPage = true
		for _, item := range rEnv.Body.Resp.List.Results {
			if item.Event.Topic != "" && !strings.Contains(item.Event.Topic, "Recording/State") {
				continue
			}
			tm, perr := parseONVIFTimestamp(item.Time)
			if perr != nil {
				continue
			}
			for _, si := range item.Event.Message.Inner.Data.Items {
				if si.Name == "IsRecording" {
					events = append(events, stateEv{
						at:          tm.In(time.Local),
						isRecording: strings.EqualFold(si.Value, "true"),
					})
				}
			}
		}
		st := strings.TrimSpace(rEnv.Body.Resp.List.State)
		if strings.EqualFold(st, "Completed") || strings.EqualFold(st, "Unknown") || (st == "" && len(rEnv.Body.Resp.List.Results) == 0) {
			break
		}
	}

	if !gotValidPage {
		return nil, false, fmt.Errorf("onvif GetEventSearchResults returned no valid pages")
	}
	if len(events) == 0 {
		return nil, true, nil
	}

	sort.Slice(events, func(i, j int) bool { return events[i].at.Before(events[j].at) })
	var out []dahua.Recording
	var curStart time.Time
	recording := false
	for _, ev := range events {
		t := ev.at
		if t.Before(winStart) {
			t = winStart
		}
		if t.After(winEnd) {
			t = winEnd
		}
		if ev.isRecording {
			if !recording {
				curStart = t
				recording = true
			}
		} else if recording {
			if t.After(curStart) {
				out = append(out, makeRecording(ch0, recToken, curStart, t, 0))
			}
			recording = false
		}
	}
	if recording && winEnd.After(curStart) {
		out = append(out, makeRecording(ch0, recToken, curStart, winEnd, 0))
	}
	return coalesceRecordings(out), true, nil
}

// findRecordingsSearchFallback invokes Search.FindRecordings +
// GetRecordingSearchResults (with defer EndSearch) when FindEvents is not
// supported by the camera.
func (c *Client) findRecordingsSearchFallback(ctx context.Context, ch0 int, recToken string, winStart, winEnd time.Time) ([]dahua.Recording, error) {
	body := fmt.Sprintf(`<tse:FindRecordings><tse:Scope><tt:IncludedRecordings>%s</tt:IncludedRecordings></tse:Scope><tse:MaxMatches>200</tse:MaxMatches><tse:KeepAliveTime>PT10S</tse:KeepAliveTime></tse:FindRecordings>`,
		xmlEscapeText(recToken))
	data, err := c.callService(ctx, NSSearch, body, true, false)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				SearchToken string `xml:"SearchToken"`
			} `xml:"FindRecordingsResponse"`
		} `xml:"Body"`
	}
	if xml.Unmarshal(data, &env) != nil || strings.TrimSpace(env.Body.Resp.SearchToken) == "" {
		return nil, fmt.Errorf("onvif FindRecordings missing SearchToken")
	}
	searchTok := strings.TrimSpace(env.Body.Resp.SearchToken)
	defer c.endSearchBestEffort(searchTok)

	resBody := fmt.Sprintf(`<tse:GetRecordingSearchResults><tse:SearchToken>%s</tse:SearchToken><tse:MinResults>1</tse:MinResults><tse:MaxResults>200</tse:MaxResults><tse:WaitTime>PT2S</tse:WaitTime></tse:GetRecordingSearchResults>`,
		xmlEscapeText(searchTok))
	rData, err := c.callService(ctx, NSSearch, resBody, true, false)
	if err != nil {
		return nil, err
	}
	var rEnv struct {
		Body struct {
			Resp struct {
				List struct {
					State string `xml:"SearchState"`
					Items []struct {
						RecordingToken string `xml:"RecordingToken"`
						Earliest       string `xml:"EarliestRecording"`
						Latest         string `xml:"LatestRecording"`
					} `xml:"RecordingInformation"`
				} `xml:"ResultList"`
			} `xml:"GetRecordingSearchResultsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(rData, &rEnv); err != nil {
		return nil, err
	}
	var out []dahua.Recording
	for _, it := range rEnv.Body.Resp.List.Items {
		ear, e1 := parseONVIFTimestamp(it.Earliest)
		lat, e2 := parseONVIFTimestamp(it.Latest)
		if e1 != nil || e2 != nil || isEmptyRecordingSpan(ear, lat) {
			continue
		}
		st := ear.In(time.Local)
		if st.Before(winStart) {
			st = winStart
		}
		et := lat.In(time.Local)
		if et.After(winEnd) {
			et = winEnd
		}
		if et.After(st) {
			tok := strings.TrimSpace(it.RecordingToken)
			if tok == "" {
				tok = recToken
			}
			out = append(out, makeRecording(ch0, tok, st, et, 0))
		}
	}
	return coalesceRecordings(out), nil
}

func makeRecording(ch0 int, recToken string, start, end time.Time, length int64) dahua.Recording {
	st := start.In(time.Local)
	et := end.In(time.Local)
	dur := int(et.Sub(st).Seconds() + 0.5)
	if dur < 1 {
		dur = 1
	}
	return dahua.Recording{
		Channel:     ch0,
		StartTime:   st.Format("2006-01-02 15:04:05"),
		EndTime:     et.Format("2006-01-02 15:04:05"),
		Duration:    dur,
		Type:        "dav",
		VideoStream: "Main",
		Length:      length,
		FilePath:    fmt.Sprintf("onvif://ch%d/%s/%d-%d", ch0+1, recToken, st.Unix(), et.Unix()),
	}
}

func sliceHourlyRecordings(ch0 int, recToken string, start, end time.Time) []dahua.Recording {
	var out []dahua.Recording
	for t := start; t.Before(end); {
		next := t.Add(time.Hour)
		if next.After(end) {
			next = end
		}
		out = append(out, makeRecording(ch0, recToken, t, next, 0))
		t = next
	}
	return out
}

func coalesceRecordings(in []dahua.Recording) []dahua.Recording {
	if len(in) <= 1 {
		return in
	}
	out := make([]dahua.Recording, 0, len(in))
	cur := in[0]
	for _, r := range in[1:] {
		curEnd, err1 := time.ParseInLocation("2006-01-02 15:04:05", cur.EndTime, time.Local)
		rStart, err2 := time.ParseInLocation("2006-01-02 15:04:05", r.StartTime, time.Local)
		rEnd, err3 := time.ParseInLocation("2006-01-02 15:04:05", r.EndTime, time.Local)
		curStart, err4 := time.ParseInLocation("2006-01-02 15:04:05", cur.StartTime, time.Local)
		if err1 == nil && err2 == nil && err3 == nil && err4 == nil && rStart.Sub(curEnd) <= 3*time.Second {
			if rEnd.After(curEnd) {
				cur.EndTime = r.EndTime
				cur.Duration = int(rEnd.Sub(curStart).Seconds() + 0.5)
			}
			cur.Length += r.Length
			continue
		}
		out = append(out, cur)
		cur = r
	}
	out = append(out, cur)
	return out
}

// GetReplayUri returns the sanitized Profile G RTSP replay URI for 0-based channel ch0.
func (c *Client) GetReplayUri(ctx context.Context, ch0 int) (string, error) {
	if !c.HasService(ctx, NSReplay) {
		return "", fmt.Errorf("%w: Profile G Replay service not advertised", ErrUnsupported)
	}
	recToken, err := c.resolveRecordingToken(ctx, ch0)
	if err != nil {
		return "", err
	}
	if recToken == "" {
		return "", fmt.Errorf("%w: no Profile G recording token available for channel %d", ErrUnsupported, ch0)
	}
	return c.GetReplayUriForToken(ctx, recToken)
}

// GetReplayUriForToken invokes Replay.GetReplayUri for an explicit RecordingToken
// and rewrites the host onto c.host (fixing placeholder hosts like Camera-IP).
func (c *Client) GetReplayUriForToken(ctx context.Context, recToken string) (string, error) {
	if !c.HasService(ctx, NSReplay) {
		return "", fmt.Errorf("%w: Profile G Replay service not advertised", ErrUnsupported)
	}
	recToken = strings.TrimSpace(recToken)
	if recToken == "" {
		return "", fmt.Errorf("%w: empty recording token", ErrInvalidParam)
	}
	body := fmt.Sprintf(`<trp:GetReplayUri><trp:StreamSetup><tt:Stream>RTP-Unicast</tt:Stream><tt:Transport><tt:Protocol>RTSP</tt:Protocol></tt:Transport></trp:StreamSetup><trp:RecordingToken>%s</trp:RecordingToken></trp:GetReplayUri>`,
		xmlEscapeText(recToken))
	data, err := c.callService(ctx, NSReplay, body, true, false)
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				Uri string `xml:"Uri"`
			} `xml:"GetReplayUriResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return "", fmt.Errorf("onvif GetReplayUri decode: %w", err)
	}
	rawURI := strings.TrimSpace(env.Body.Resp.Uri)
	if rawURI == "" {
		return "", fmt.Errorf("onvif GetReplayUri returned empty URI")
	}
	return c.rewriteRTSPURI(rawURI, false), nil
}

// GetAuthenticatedReplayUri returns the Profile G RTSP replay URI with
// credentials embedded for ffmpeg/mediaexport playback.
func (c *Client) GetAuthenticatedReplayUri(ctx context.Context, ch0 int) (string, error) {
	u, err := c.GetReplayUri(ctx, ch0)
	if err != nil {
		return "", err
	}
	return c.rewriteRTSPURI(u, true), nil
}

// StreamPlayback streams [start, end] on 0-based channel ch0 to w as a
// zero-CPU fragmented MP4 via Profile G Replay.GetReplayUri.
func (c *Client) StreamPlayback(ctx context.Context, w io.Writer, ch0 int, start, end time.Time) error {
	if !end.After(start) {
		return fmt.Errorf("%w: end time must be after start time", ErrInvalidParam)
	}
	replayURL, err := c.GetAuthenticatedReplayUri(ctx, ch0)
	if err != nil {
		return err
	}
	durSec := int(end.Sub(start).Seconds() + 0.5)
	if durSec < 1 {
		durSec = 1
	}
	return mediaexport.StreamFragmentedMP4(ctx, w, func(useHVC1Tag bool) []string {
		return mediaexport.BuildFragmentedMP4Args(replayURL, durSec, true, useHVC1Tag)
	})
}

// StreamPlaybackFast exports [start, end] on 0-based channel ch0 as a
// +faststart MP4 via mediaexport.FastMP4Range using Profile G Replay.GetReplayUri.
func (c *Client) StreamPlaybackFast(ctx context.Context, w io.Writer, ch0 int, start, end time.Time) error {
	if !end.After(start) {
		return fmt.Errorf("%w: end time must be after start time", ErrInvalidParam)
	}
	replayURL, err := c.GetAuthenticatedReplayUri(ctx, ch0)
	if err != nil {
		return err
	}
	durSec := int(end.Sub(start).Seconds() + 0.5)
	if durSec < 1 {
		durSec = 1
	}
	// Single-session Replay URI range export (ONVIF Profile G RTSP replay
	// positions via PLAY Range / session time; chunkSec = full range avoids
	// restarting from t=0 across chunks when the replay URI carries no start query).
	return mediaexport.FastMP4Range(ctx, w, start, end, durSec+1, func(_, _ time.Time) string {
		return replayURL
	}, true, 1)
}

// StreamNative exports [start, end] on 0-based channel ch0 as an MKV with both
// video and audio bitstreams copied untouched (0% CPU).
func (c *Client) StreamNative(ctx context.Context, w io.Writer, ch0 int, start, end time.Time) error {
	if !end.After(start) {
		return fmt.Errorf("%w: end time must be after start time", ErrInvalidParam)
	}
	replayURL, err := c.GetAuthenticatedReplayUri(ctx, ch0)
	if err != nil {
		return err
	}
	durSec := int(end.Sub(start).Seconds() + 0.5)
	if durSec < 1 {
		durSec = 1
	}
	return mediaexport.FastNativeRange(ctx, w, start, end, durSec+1, func(_, _ time.Time) string {
		return replayURL
	}, 1)
}
