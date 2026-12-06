package dahua

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFindRecordingsCGIAndStreamDavCGI(t *testing.T) {
	var closedCount int32
	var destroyedCount int32
	var lastFindChannel string
	var lastLoadChannel string

	mux := http.NewServeMux()
	mux.HandleFunc("/cgi-bin/mediaFileFind.cgi", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("action") {
		case "factory.create":
			fmt.Fprint(w, "result=987654\r\n")
		case "findFile":
			lastFindChannel = q.Get("condition.Channel")
			fmt.Fprint(w, "OK\r\n")
		case "findNextFile":
			fmt.Fprint(w, strings.Join([]string{
				"found=2",
				"items[0].Channel=13",
				"items[0].StartTime=2026-11-09 15:00:00",
				"items[0].EndTime=2026-11-09 16:00:00",
				"items[0].Length=275513344",
				"items[0].FilePath=/mnt/dvr/2026-11-09/013/dav/15.00.00-16.00.00.dav",
				"items[0].Type=dav",
				"items[1].Channel=13",
				"items[1].StartTime=2026-11-09 16:00:00",
				"items[1].EndTime=2026-11-09 17:00:00",
				"items[1].Length=274202624",
				"items[1].FilePath=/mnt/dvr/2026-11-09/013/dav/16.00.00-17.00.00.dav",
				"items[1].Type=dav",
			}, "\r\n"))
		case "close":
			atomic.AddInt32(&closedCount, 1)
			fmt.Fprint(w, "OK\r\n")
		case "destroy":
			atomic.AddInt32(&destroyedCount, 1)
			fmt.Fprint(w, "OK\r\n")
		}
	})
	var lastLoadRawQuery string
	mux.HandleFunc("/cgi-bin/loadfile.cgi", func(w http.ResponseWriter, r *http.Request) {
		lastLoadChannel = r.URL.Query().Get("channel")
		lastLoadRawQuery = r.URL.RawQuery
		payload := bytes.Repeat([]byte("DHII"), 512) // 2048 bytes
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	})

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.Contains(auth, `Digest username="root"`) {
			w.Header().Set("WWW-Authenticate", `Digest realm="Login to NVR4X", nonce="12345678", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer ts.Close()

	host, portStr, err := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)

	ctx := context.Background()
	start := time.Date(2026, 11, 9, 15, 0, 0, 0, time.Local)
	end := time.Date(2026, 11, 9, 17, 0, 0, 0, time.Local)

	// Pass 0-based channel=13 -> must query 1-based condition.Channel=14!
	recs, err := FindRecordingsCGI(ctx, host, port, "root", "1234abcd", 13, start, end)
	if err != nil {
		t.Fatalf("FindRecordingsCGI failed: %v", err)
	}
	if lastFindChannel != "14" {
		t.Fatalf("expected 1-based condition.Channel=14, got %q", lastFindChannel)
	}
	if len(recs) != 2 || recs[0].Duration != 3600 || recs[0].Channel != 13 {
		t.Fatalf("unexpected recs: %+v", recs)
	}
	if atomic.LoadInt32(&closedCount) != 1 || atomic.LoadInt32(&destroyedCount) != 1 {
		t.Fatalf("expected finder close+destroy=1, got %d/%d", closedCount, destroyedCount)
	}

	var buf bytes.Buffer
	if err := StreamDavCGI(ctx, &buf, host, port, "root", "1234abcd", 13, start, start.Add(5*time.Minute)); err != nil {
		t.Fatalf("StreamDavCGI failed: %v", err)
	}
	if lastLoadChannel != "14" {
		t.Fatalf("expected 1-based loadfile channel=14, got %q", lastLoadChannel)
	}
	if strings.Contains(lastLoadRawQuery, "+") || !strings.Contains(lastLoadRawQuery, "%20") {
		t.Fatalf("expected %%20 space encoding in loadfile RawQuery, got %q", lastLoadRawQuery)
	}
	if buf.Len() != 2048 {
		t.Fatalf("expected 2048 bytes, got %d", buf.Len())
	}
}

// TestSanitizeDahuaRecordingsDropsCorruptCamSDSlots reproduces the Wave 3B
// Node #9 (77.88.205.77 Zone+ Toktok) corrupt mediaFileFind entries on both
// DVRIP JSON (decodeFindNextFileParams) and HTTP CGI (parseCGIFindNextFile):
//  1. Phantom 14.3h open/corrupt slot (type="dav_", length=0, videoStream="", binary control-byte filePath)
//  2. Inverted timestamps (endTime < startTime) with uint32-underflow Duration=4294967221
//  3. Zero-duration record (startTime == endTime, duration=0)
//  4. Valid record with bogus uint32 Duration -> recomputed cleanly from EndTime-StartTime
//  5. Valid active dav record (videoStream="Main", length=0) and valid CGI NVR record (length>0, videoStream="") preserved
func TestSanitizeDahuaRecordingsDropsCorruptCamSDSlots(t *testing.T) {
	// 1. DVRIP mediaFileFind.findNextFile JSON path (including uint32 > MaxInt32
	//    Duration that would overflow 32-bit armv7 int if unmarshaled as int).
	rawJSON := json.RawMessage(`{
		"found": 7,
		"infos": [
			{
				"Channel": 0,
				"StartTime": "2026-12-05 15:45:00",
				"EndTime": "2026-12-06 06:06:03",
				"Duration": 26463,
				"Type": "dav_",
				"VideoStream": "",
				"Length": 0,
				"FilePath": "\u0013\u0010\u0017\u0019corrupt"
			},
			{
				"Channel": 0,
				"StartTime": "2026-12-05 16:50:09",
				"EndTime": "2026-12-05 16:48:54",
				"Duration": 4294967221,
				"Type": "dav",
				"VideoStream": "Main",
				"Length": 123456,
				"FilePath": "/mnt/sd/2026-12-05/001/dav/16/inverted.dav"
			},
			{
				"Channel": 0,
				"StartTime": "2026-12-05 11:20:00",
				"EndTime": "2026-12-05 11:20:00",
				"Duration": 0,
				"Type": "dav",
				"VideoStream": "Main",
				"Length": 4096,
				"FilePath": "/mnt/sd/2026-12-05/001/dav/11/zero.dav"
			},
			{
				"Channel": 0,
				"StartTime": "2026-12-05 12:00:00",
				"EndTime": "2026-12-05 12:05:00",
				"Duration": 300,
				"Type": "dav",
				"VideoStream": "",
				"Length": 0,
				"FilePath": "/mnt/sd/2026-12-05/001/dav/12/empty_meta.dav"
			},
			{
				"Channel": 0,
				"StartTime": "2026-12-06 03:35:00",
				"EndTime": "2026-12-06 03:40:53",
				"Duration": 4294967194,
				"Type": "dav",
				"VideoStream": "Main",
				"Length": 24800123,
				"FilePath": "/mnt/sd/2026-12-06/001/dav/03/valid_bad_dur.dav"
			},
			{
				"Channel": 0,
				"StartTime": "2026-12-06 03:40:53",
				"EndTime": "2026-12-06 03:45:00",
				"Duration": 247,
				"Type": "dav",
				"VideoStream": "Main",
				"Length": 0,
				"FilePath": "/mnt/sd/2026-12-06/001/dav/03/active_writing.dav"
			},
			{
				"Channel": 0,
				"StartTime": "2026-12-06 03:30:00",
				"EndTime": "2026-12-06 03:35:00",
				"Duration": 300,
				"Type": "dav",
				"VideoStream": "Main",
				"Length": 999999,
				"FilePath": "/mnt/sd/\u0007bell_corrupt.dav"
			}
		]
	}`)

	found, got, err := decodeFindNextFileParams(rawJSON, 0)
	if err != nil {
		t.Fatalf("decodeFindNextFileParams failed: %v", err)
	}
	if found != 7 {
		t.Fatalf("found=%d, want 7", found)
	}
	if len(got) != 2 {
		t.Fatalf("expected exactly 2 valid records (5 corrupt dropped), got %d: %+v", len(got), got)
	}
	if got[0].StartTime != "2026-12-06 03:35:00" || got[0].Duration != 353 {
		t.Fatalf("rec[0] = %+v, want StartTime=03:35:00 Duration=353 (recomputed from span)", got[0])
	}
	if got[1].StartTime != "2026-12-06 03:40:53" || got[1].Duration != 247 {
		t.Fatalf("rec[1] = %+v, want active valid Main stream record preserved", got[1])
	}

	// 2. HTTP CGI parseCGIFindNextFile path must enforce identical sanitization
	//    while preserving valid NVR CGI entries (Length > 0, empty VideoStream).
	rawCGI := strings.Join([]string{
		"found=5",
		// Corrupt phantom dav_ with control bytes
		"items[0].StartTime=2026-12-05 15:45:00",
		"items[0].EndTime=2026-12-06 06:06:03",
		"items[0].Duration=26463",
		"items[0].Type=dav_",
		"items[0].Length=0",
		"items[0].FilePath=\x13\x17\x19corrupt",
		// Inverted timestamps + uint32 underflow
		"items[1].StartTime=2026-12-05 16:50:09",
		"items[1].EndTime=2026-12-05 16:48:54",
		"items[1].Duration=4294967221",
		"items[1].Type=dav",
		"items[1].Length=50000",
		"items[1].FilePath=/mnt/dvr/inverted.dav",
		// Zero-duration
		"items[2].StartTime=2026-12-05 11:20:00",
		"items[2].EndTime=2026-12-05 11:20:00",
		"items[2].Duration=0",
		"items[2].Type=dav",
		"items[2].Length=50000",
		"items[2].FilePath=/mnt/dvr/zero.dav",
		// Valid NVR CGI record (no VideoStream, bogus uint32 Duration -> recomputed)
		"items[3].StartTime=2026-12-06 03:00:00",
		"items[3].EndTime=2026-12-06 03:05:00",
		"items[3].Duration=4294967221",
		"items[3].Type=dav",
		"items[3].Length=45000000",
		"items[3].FilePath=/mnt/dvr/2026-12-06/001/dav/03.00.00-03.05.00.dav",
		// Corrupt empty Length + empty VideoStream
		"items[4].StartTime=2026-12-06 04:00:00",
		"items[4].EndTime=2026-12-06 04:05:00",
		"items[4].Type=dav",
		"items[4].Length=0",
		"items[4].FilePath=/mnt/dvr/empty.dav",
	}, "\r\n")

	cgiFound, cgiGot := parseCGIFindNextFile(rawCGI, 2)
	if cgiFound != 5 {
		t.Fatalf("cgiFound=%d, want 5", cgiFound)
	}
	if len(cgiGot) != 1 {
		t.Fatalf("expected 1 valid CGI record (4 corrupt dropped), got %d: %+v", len(cgiGot), cgiGot)
	}
	if cgiGot[0].Channel != 2 || cgiGot[0].Duration != 300 || cgiGot[0].Length != 45000000 {
		t.Fatalf("unexpected valid CGI record: %+v", cgiGot[0])
	}
}
