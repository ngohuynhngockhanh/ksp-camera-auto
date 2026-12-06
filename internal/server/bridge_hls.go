package server

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/fmp4"
)

const (
	hlsMinWaitSegments     = 2
	hlsMinInitialBufferSec = 2.0
	hlsMinGraceBufferSec   = 0.5
	hlsFirstSegGraceWindow = 1500 * time.Millisecond
	hlsAbandonedIdleWindow = 4 * time.Second
	hlsMaxGOPFrames        = 600
	hlsMaxLeadFrames       = 900
	hlsIngestTimeout       = 4 * time.Minute
	hlsMaxIngestTimeout    = 22 * time.Minute
)

// clipIngestTimeout scales the ingest context deadline with clip duration so
// 5-20 minute 1x RTSP clips (TVT, Tiandy, Raysharp, or 1x Hikvision fallback)
// never time out prematurely at 4 minutes.
func clipIngestTimeout(dur time.Duration) time.Duration {
	t := dur + 90*time.Second
	if t < hlsIngestTimeout {
		return hlsIngestTimeout
	}
	if t > hlsMaxIngestTimeout {
		return hlsMaxIngestTimeout
	}
	return t
}

type clipSegMeta struct {
	idx      int
	filename string
	durSec   float64
	size     int64
	initVer  int
}

type clipSessionStatus struct {
	SID           string  `json:"sid"`
	State         string  `json:"state"`
	SegmentsReady int     `json:"segmentsReady"`
	BufferedSec   float64 `json:"bufferedSec"`
	TotalSec      int     `json:"totalSec"`
	Codec         string  `json:"codec"`
	Transport     string  `json:"transport"`
	SpeedX        float64 `json:"speedX"`
	Error         string  `json:"error"`
}

type clipSession struct {
	mgr        *clipSessionManager
	sid        string
	key        string
	dir        string
	dirName    string
	sourceID   string
	host       string
	channel    int
	isCamSD    bool
	start      time.Time
	end        time.Time
	totalSec   float64
	createdAt  time.Time
	lastAccess atomic.Int64 // unix nanos

	ctx    context.Context
	cancel context.CancelFunc

	mu            sync.Mutex
	cond          *sync.Cond
	state         string // "streaming" | "ready" | "error"
	err           error
	errMsg        string
	preempted     bool
	evicted       bool
	codecTag      string // "hvc1" | "avc1"
	transport     string
	speedX        float64
	initCfg        fmp4.InitConfig
	initBytes      []byte
	initVersions   [][]byte
	playlistServed bool
	initServed     bool
	segments       []clipSegMeta
	samples       []fmp4.IndexedSample
	bufferedSec   float64
	targetDur     int
	firstSegAt    time.Time
	completedAt   time.Time
	ingestStarted time.Time
	diskBytes     int64
	hasHostSlot   bool
	mp4Waiters    int
	activeReaders int
	jobIDs        []string
}

func (s *clipSession) touchAccess() {
	s.lastAccess.Store(time.Now().UnixNano())
}

func (s *clipSession) lastAccessTime() time.Time {
	ns := s.lastAccess.Load()
	if ns <= 0 {
		return s.createdAt
	}
	return time.Unix(0, ns)
}

func (s *clipSession) attachJob(jobID string) {
	if jobID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobIDs {
		if j == jobID {
			return
		}
	}
	s.jobIDs = append(s.jobIDs, jobID)
	total := int(math.Ceil(s.totalSec))
	if total < 1 {
		total = 1
	}
	done := int(s.bufferedSec)
	if s.state == "ready" {
		done = total
		setExportJob(jobID, func(j *exportJob) { j.Done, j.Total, j.Phase = total, total, "done" })
	} else if s.state == "error" {
		setExportJob(jobID, func(j *exportJob) { j.Phase, j.Error = "error", s.errMsg })
	} else {
		setExportJob(jobID, func(j *exportJob) { j.Done, j.Total, j.Phase = done, total, "fetch" })
	}
}

func (s *clipSession) updateJobsLocked(phase, errStr string) {
	if len(s.jobIDs) == 0 {
		return
	}
	total := int(math.Ceil(s.totalSec))
	if total < 1 {
		total = 1
	}
	done := int(s.bufferedSec)
	if phase == "done" {
		done = total
	} else if done > total {
		done = total
	}
	for _, jobID := range s.jobIDs {
		setExportJob(jobID, func(j *exportJob) {
			j.Done = done
			j.Total = total
			j.Phase = phase
			if errStr != "" {
				j.Error = errStr
			}
		})
	}
}

func (s *clipSession) pinReader() func() {
	s.touchAccess()
	s.mu.Lock()
	s.activeReaders++
	s.mu.Unlock()
	return func() {
		s.touchAccess()
		s.mu.Lock()
		s.activeReaders--
		cleanup := s.activeReaders <= 0 && s.mp4Waiters <= 0 && (s.preempted || s.evicted)
		s.mu.Unlock()
		if cleanup {
			_ = os.RemoveAll(s.dir)
		}
	}
}

func (s *clipSession) preempt() {
	s.mu.Lock()
	if s.state != "streaming" || s.preempted {
		s.mu.Unlock()
		return
	}
	s.preempted = true
	s.state = "error"
	s.err = context.Canceled
	s.errMsg = "preempted by newer clip request"
	s.updateJobsLocked("error", s.errMsg)
	s.cond.Broadcast()
	s.mu.Unlock()
	s.cancel()
}

func (s *clipSession) statusSnapshot() clipSessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clipSessionStatus{
		SID:           s.sid,
		State:         s.state,
		SegmentsReady: len(s.segments),
		BufferedSec:   math.Round(s.bufferedSec*100) / 100,
		TotalSec:      int(math.Round(s.totalSec)),
		Codec:         s.codecTag,
		Transport:     s.transport,
		SpeedX:        math.Round(s.speedX*100) / 100,
		Error:         s.errMsg,
	}
}

func (s *clipSession) waitForInitialPlaylist(ctx context.Context) error {
	s.touchAccess()
	stopCancel := context.AfterFunc(ctx, func() {
		s.mu.Lock()
		s.cond.Broadcast()
		s.mu.Unlock()
	})
	defer stopCancel()

	var graceTimer *time.Timer
	defer func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}()

	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n := len(s.segments)
		if n >= hlsMinWaitSegments || (n >= 1 && s.bufferedSec >= hlsMinInitialBufferSec) {
			return nil
		}
		if n >= 1 {
			if s.state == "ready" || s.state == "error" {
				return nil
			}
			// Never release a tiny sub-0.5s stub segment alone on grace-window expiry
			// while seg_001 is still being ingested (avoids 0.04s 1-frame playlists).
			if s.bufferedSec >= hlsMinGraceBufferSec {
				elapsed := time.Since(s.firstSegAt)
				if elapsed >= hlsFirstSegGraceWindow {
					return nil
				}
				if graceTimer == nil {
					rem := hlsFirstSegGraceWindow - elapsed
					graceTimer = time.AfterFunc(rem, func() {
						s.mu.Lock()
						s.cond.Broadcast()
						s.mu.Unlock()
					})
				}
			}
		} else if s.state == "ready" || s.state == "error" {
			if s.err != nil {
				return s.err
			}
			return errors.New("bridge hls: session finished with 0 segments")
		}
		s.cond.Wait()
	}
}

func (s *clipSession) waitForInit(ctx context.Context) ([]byte, error) {
	return s.waitForInitVersion(ctx, 0, false)
}

func (s *clipSession) waitForInitVersion(ctx context.Context, initVer int, hasVer bool) ([]byte, error) {
	s.touchAccess()
	stopCancel := context.AfterFunc(ctx, func() {
		s.mu.Lock()
		s.cond.Broadcast()
		s.mu.Unlock()
	})
	defer stopCancel()

	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if len(s.initVersions) > 0 {
			if !hasVer || initVer <= 0 {
				s.initServed = true
				return s.initVersions[0], nil
			}
			if initVer < len(s.initVersions) {
				s.initServed = true
				return s.initVersions[initVer], nil
			}
			if s.state == "ready" || s.state == "error" {
				s.initServed = true
				return s.initVersions[len(s.initVersions)-1], nil
			}
		} else if len(s.initBytes) > 0 {
			s.initServed = true
			return s.initBytes, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if s.state == "error" {
			if s.err != nil {
				return nil, s.err
			}
			return nil, errors.New("bridge hls: init segment unavailable")
		}
		if s.state == "ready" {
			return nil, errors.New("bridge hls: session ready without init segment")
		}
		s.cond.Wait()
	}
}

func (s *clipSession) waitForSegment(ctx context.Context, idx int) (clipSegMeta, bool, error) {
	s.touchAccess()
	stopCancel := context.AfterFunc(ctx, func() {
		s.mu.Lock()
		s.cond.Broadcast()
		s.mu.Unlock()
	})
	defer stopCancel()

	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if idx < len(s.segments) {
			return s.segments[idx], true, nil
		}
		if ctx.Err() != nil {
			return clipSegMeta{}, false, ctx.Err()
		}
		if s.state == "ready" {
			return clipSegMeta{}, false, nil // out of range (404)
		}
		if s.state == "error" {
			if s.err != nil {
				return clipSegMeta{}, false, s.err
			}
			return clipSegMeta{}, false, errors.New("bridge hls: segment failed")
		}
		s.cond.Wait()
	}
}

func (s *clipSession) waitForRange(ctx context.Context, needEndSec float64, requireComplete bool) error {
	s.touchAccess()
	stopCancel := context.AfterFunc(ctx, func() {
		s.mu.Lock()
		s.cond.Broadcast()
		s.mu.Unlock()
	})
	defer stopCancel()

	s.mu.Lock()
	s.mp4Waiters++
	defer func() {
		s.mp4Waiters--
		cleanup := s.activeReaders <= 0 && s.mp4Waiters <= 0 && (s.preempted || s.evicted)
		s.mu.Unlock()
		if cleanup {
			_ = os.RemoveAll(s.dir)
		}
	}()

	for {
		if !requireComplete && needEndSec > 0 && len(s.segments) > 0 && s.bufferedSec >= needEndSec+2.0 && len(s.initBytes) > 0 {
			return nil
		}
		if s.state == "ready" {
			if len(s.segments) == 0 || len(s.initBytes) == 0 {
				return errors.New("bridge hls: session finished with no segments")
			}
			return nil
		}
		if s.state == "error" {
			if s.err != nil {
				return s.err
			}
			return errors.New("bridge hls: session failed")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.cond.Wait()
	}
}

func (s *clipSession) renderPlaylist(startOffsetSec float64) (body string, ready bool, codec string, bufferedSec float64, totalSec int) {
	s.touchAccess()
	s.mu.Lock()
	defer s.mu.Unlock()

	s.playlistServed = true
	ready = s.state == "ready"
	codec = s.codecTag
	bufferedSec = s.bufferedSec
	totalSec = int(math.Round(s.totalSec))

	targetDur := s.targetDur
	if targetDur < 1 {
		targetDur = 4
	}
	for _, seg := range s.segments {
		if d := int(math.Ceil(seg.durSec)); d > targetDur {
			targetDur = d
		}
	}

	firstIdx := 0
	if startOffsetSec > 0 && len(s.segments) > 1 {
		cum := 0.0
		for i, seg := range s.segments {
			if cum > startOffsetSec {
				break
			}
			firstIdx = i
			cum += seg.durSec
		}
	}

	var b strings.Builder
	b.Grow(256 + len(s.segments)*48)
	b.WriteString("#EXTM3U\n")
	b.WriteString("#EXT-X-VERSION:7\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", targetDur)
	fmt.Fprintf(&b, "#EXT-X-MEDIA-SEQUENCE:%d\n", firstIdx)
	b.WriteString("#EXT-X-PLAYLIST-TYPE:EVENT\n")
	b.WriteString("#EXT-X-INDEPENDENT-SEGMENTS\n")
	b.WriteString("#EXT-X-START:TIME-OFFSET=0,PRECISE=YES\n")
	initMapURI := func(ver int) string {
		if ver <= 0 {
			return fmt.Sprintf("init.mp4?sid=%s", s.sid)
		}
		return fmt.Sprintf("init.mp4?sid=%s.v%d", s.sid, ver)
	}
	// When the session is ready (#EXT-X-ENDLIST), the latest init version is a
	// strict superset of all accumulated VPS/SPS/PPS parameter sets and decodes
	// every segment seg_000..seg_N with a single #EXT-X-MAP (required by FFmpeg's
	// HLS mov demuxer and optimal for Safari/hls.js). While streaming, keep the
	// EVENT playlist strictly append-only by emitting a new #EXT-X-MAP only where
	// initVer advances.
	if ready && len(s.initVersions) > 1 {
		latestVer := len(s.initVersions) - 1
		fmt.Fprintf(&b, "#EXT-X-MAP:URI=\"%s\"\n", initMapURI(latestVer))
		for _, seg := range s.segments[firstIdx:] {
			dur := seg.durSec
			if dur < 0.04 {
				dur = 0.04
			}
			fmt.Fprintf(&b, "#EXTINF:%.3f,\n", dur)
			fmt.Fprintf(&b, "%s?sid=%s\n", seg.filename, s.sid)
		}
	} else {
		firstVer := 0
		if firstIdx < len(s.segments) {
			firstVer = s.segments[firstIdx].initVer
		}
		fmt.Fprintf(&b, "#EXT-X-MAP:URI=\"%s\"\n", initMapURI(firstVer))
		curVer := firstVer
		for _, seg := range s.segments[firstIdx:] {
			if seg.initVer != curVer {
				fmt.Fprintf(&b, "#EXT-X-MAP:URI=\"%s\"\n", initMapURI(seg.initVer))
				curVer = seg.initVer
			}
			dur := seg.durSec
			if dur < 0.04 {
				dur = 0.04
			}
			fmt.Fprintf(&b, "#EXTINF:%.3f,\n", dur)
			fmt.Fprintf(&b, "%s?sid=%s\n", seg.filename, s.sid)
		}
	}
	if ready {
		b.WriteString("#EXT-X-ENDLIST\n")
	}
	return b.String(), ready, codec, bufferedSec, totalSec
}

// --- ClipSessionManager ---

type clipSessionManager struct {
	bridge  *nvrBridge
	mu      sync.Mutex
	byKey   map[string]*clipSession
	bySID   map[string]*clipSession
	gen     atomic.Uint64
	stopped atomic.Bool
}

func newClipSessionManager(b *nvrBridge) *clipSessionManager {
	return &clipSessionManager{
		bridge: b,
		byKey:  make(map[string]*clipSession),
		bySID:  make(map[string]*clipSession),
	}
}

func (m *clipSessionManager) Close() {
	m.stopped.Store(true)
	m.mu.Lock()
	list := make([]*clipSession, 0, len(m.bySID))
	for _, s := range m.bySID {
		list = append(list, s)
	}
	m.byKey = make(map[string]*clipSession)
	m.bySID = make(map[string]*clipSession)
	m.mu.Unlock()
	for _, s := range list {
		s.cancel()
		s.mu.Lock()
		s.cond.Broadcast()
		s.mu.Unlock()
		_ = os.RemoveAll(s.dir)
	}
}

func clipSessionKey(sourceID string, channel int, start, end time.Time) string {
	return fmt.Sprintf("%s|%d|%d|%d", sourceID, channel, start.Unix(), end.Unix())
}

func makeClipSID(key string, gen uint64) string {
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:6]) + "-" + strconv.FormatUint(gen, 36)
}

// spoolDirExists reports whether this session's backing /dev/shm spool directory
// (and its first published segment once any segment has been written) still
// exists on disk. External tmpfs cleanups or operator cache flushes can delete
// s.dir behind clipSessionManager's back, leaving a zombie cache entry that
// serves HTTP 200 playlists/init.mp4 followed by permanent HTTP 404 on segments.
func (s *clipSession) spoolDirExists() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	if s.evicted || s.preempted {
		s.mu.Unlock()
		return false
	}
	dir := s.dir
	firstSeg := ""
	if len(s.segments) > 0 {
		firstSeg = s.segments[0].filename
	}
	s.mu.Unlock()

	if dir == "" {
		return false
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return false
	}
	if firstSeg != "" {
		sfi, serr := os.Stat(filepath.Join(dir, firstSeg))
		if serr != nil || sfi.IsDir() {
			return false
		}
	}
	return true
}

// evictSession invalidates a session whose backing spool directory or segments
// were removed from disk, removing it from byKey/bySID, marking evicted=true,
// waking any waiters, and canceling any lingering ingest goroutine.
func (m *clipSessionManager) evictSession(s *clipSession) {
	if s == nil {
		return
	}
	m.mu.Lock()
	if cur, ok := m.bySID[s.sid]; ok && cur == s {
		delete(m.bySID, s.sid)
	}
	if cur, ok := m.byKey[s.key]; ok && cur == s {
		delete(m.byKey, s.key)
	}
	m.mu.Unlock()

	s.mu.Lock()
	s.evicted = true
	if s.state == "streaming" {
		s.state = "error"
		if s.err == nil {
			s.err = os.ErrNotExist
			s.errMsg = "spool session evicted from disk"
		}
		s.updateJobsLocked("error", s.errMsg)
	}
	if s.cond != nil {
		s.cond.Broadcast()
	}
	s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
}

func (m *clipSessionManager) getBySID(sid string) *clipSession {
	if sid == "" {
		return nil
	}
	m.mu.Lock()
	s := m.bySID[sid]
	m.mu.Unlock()
	if s == nil {
		return nil
	}
	s.mu.Lock()
	bad := s.evicted || s.preempted
	s.mu.Unlock()
	if bad {
		return nil
	}
	if !s.spoolDirExists() {
		m.evictSession(s)
		return nil
	}
	s.touchAccess()
	return s
}

func (m *clipSessionManager) getByKey(key string) *clipSession {
	m.mu.Lock()
	s := m.byKey[key]
	m.mu.Unlock()
	if s == nil {
		return nil
	}
	s.mu.Lock()
	bad := s.evicted || s.preempted || s.state == "error"
	s.mu.Unlock()
	if bad {
		return nil
	}
	if !s.spoolDirExists() {
		m.evictSession(s)
		return nil
	}
	return s
}

// findEnclosingSession finds an exact or enclosing active/ready ClipSession for
// (sourceID, channel, start, end) so /api/v1/bridge/clip.mp4 can serve full
// downloads and VAR sub-range cuts directly from cached .m4s segments!
func (m *clipSessionManager) findEnclosingSession(sourceID string, channel int, start, end time.Time) (sess *clipSession, relStartSec, relEndSec float64, exact bool) {
	exactKey := clipSessionKey(sourceID, channel, start, end)

	var zombies []*clipSession
	m.mu.Lock()

	if s := m.byKey[exactKey]; s != nil {
		s.mu.Lock()
		ok := !s.evicted && !s.preempted && s.state != "error"
		s.mu.Unlock()
		if ok {
			if s.spoolDirExists() {
				s.touchAccess()
				m.mu.Unlock()
				return s, 0, 0, true
			}
			delete(m.byKey, exactKey)
			if cur, ok := m.bySID[s.sid]; ok && cur == s {
				delete(m.bySID, s.sid)
			}
			zombies = append(zombies, s)
		}
	}

	var best *clipSession
	var bestReady bool
	var bestDur time.Duration
	for k, s := range m.byKey {
		if s.sourceID != sourceID || s.channel != channel {
			continue
		}
		if s.start.After(start) || s.end.Before(end) {
			continue
		}
		s.mu.Lock()
		ok := !s.evicted && !s.preempted && s.state != "error"
		isReady := s.state == "ready"
		s.mu.Unlock()
		if !ok {
			continue
		}
		if !s.spoolDirExists() {
			delete(m.byKey, k)
			if cur, ok := m.bySID[s.sid]; ok && cur == s {
				delete(m.bySID, s.sid)
			}
			zombies = append(zombies, s)
			continue
		}
		span := s.end.Sub(s.start)
		if best == nil || (isReady && !bestReady) || (isReady == bestReady && span < bestDur) {
			best = s
			bestReady = isReady
			bestDur = span
		}
	}
	if best != nil {
		best.touchAccess()
	}
	m.mu.Unlock()

	for _, z := range zombies {
		m.evictSession(z)
	}
	if best == nil {
		return nil, 0, 0, false
	}
	relStart := start.Sub(best.start).Seconds()
	if relStart < 0 {
		relStart = 0
	}
	relEnd := end.Sub(best.start).Seconds()
	return best, relStart, relEnd, false
}

// getOrStartForHLS resolves optional ?seek=T against any existing full-clip
// session (reusing it when already buffered past seek) or opens a seek-anchored
// session starting at clipStart + seek.
func (m *clipSessionManager) getOrStartForHLS(tgt resolvedBridgeTarget, clipStart, clipEnd time.Time, seekSec float64) (*clipSession, error) {
	dur := clipEnd.Sub(clipStart)
	if dur <= 0 {
		return nil, fmt.Errorf("end time must be after start time")
	}
	if maxDur := m.bridge.maxClipDuration(); dur > maxDur {
		return nil, fmt.Errorf("clip duration %s exceeds RAM spool safety limit (%s)", dur.Round(time.Second), maxDur)
	}

	if seekSec > 0 && seekSec < dur.Seconds()-1.0 {
		fullKey := clipSessionKey(tgt.Source.ID, tgt.Channel, clipStart, clipEnd)
		if existing := m.getByKey(fullKey); existing != nil {
			existing.mu.Lock()
			canReuse := existing.state == "ready" || existing.bufferedSec >= seekSec+2.0
			existing.mu.Unlock()
			if canReuse {
				existing.touchAccess()
				return existing, nil
			}
		}
		effStart := clipStart.Add(time.Duration(seekSec * float64(time.Second)))
		if effStart.Before(clipEnd) {
			return m.getOrStartSession(tgt, effStart, clipEnd, "")
		}
	}
	return m.getOrStartSession(tgt, clipStart, clipEnd, "")
}

func (m *clipSessionManager) getOrStartSession(tgt resolvedBridgeTarget, start, end time.Time, jobID string) (*clipSession, error) {
	if m.stopped.Load() {
		return nil, errors.New("bridge hls: manager closed")
	}
	dur := end.Sub(start)
	if dur <= 0 {
		return nil, fmt.Errorf("end time must be after start time")
	}
	if maxDur := m.bridge.maxClipDuration(); dur > maxDur {
		return nil, fmt.Errorf("clip duration %s exceeds RAM spool safety limit (%s)", dur.Round(time.Second), maxDur)
	}

	key := clipSessionKey(tgt.Source.ID, tgt.Channel, start, end)

	var zombie *clipSession
	m.mu.Lock()
	if existing, ok := m.byKey[key]; ok {
		existing.mu.Lock()
		reusable := !existing.evicted && !existing.preempted && existing.state != "error" && time.Since(existing.lastAccessTime()) < m.bridge.clipTTL
		existing.mu.Unlock()
		if reusable {
			if existing.spoolDirExists() {
				m.mu.Unlock()
				existing.touchAccess()
				existing.attachJob(jobID)
				return existing, nil
			}
			// Backing spool dir or segment vanished externally: evict zombie
			// from both maps and transparently create a fresh session.
			if cur, ok := m.bySID[existing.sid]; ok && cur == existing {
				delete(m.bySID, existing.sid)
			}
			zombie = existing
		}
		// Replace stale/errored/zombie entry.
		delete(m.byKey, key)
	}

	sid := makeClipSID(key, m.gen.Add(1))
	dirName := "hls-" + sid
	dir := filepath.Join(m.bridge.spoolDir, dirName)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		m.mu.Unlock()
		if zombie != nil {
			m.evictSession(zombie)
		}
		return nil, fmt.Errorf("bridge hls: create session dir: %w", err)
	}

	sCtx, sCancel := context.WithTimeout(context.Background(), clipIngestTimeout(dur))
	now := time.Now()
	sess := &clipSession{
		mgr:       m,
		sid:       sid,
		key:       key,
		dir:       dir,
		dirName:   dirName,
		sourceID:  tgt.Source.ID,
		host:      tgt.Source.Host,
		channel:   tgt.Channel,
		isCamSD:   tgt.IsCamSD,
		start:     start,
		end:       end,
		totalSec:  dur.Seconds(),
		createdAt: now,
		ctx:       sCtx,
		cancel:    sCancel,
		state:     "streaming",
		targetDur: 4,
	}
	sess.cond = sync.NewCond(&sess.mu)
	sess.touchAccess()
	if jobID != "" {
		sess.jobIDs = []string{jobID}
		total := int(math.Ceil(sess.totalSec))
		if total < 1 {
			total = 1
		}
		setExportJob(jobID, func(j *exportJob) { j.Done, j.Total, j.Phase = 0, total, "fetch" })
	}

	m.byKey[key] = sess
	m.bySID[sid] = sess
	m.mu.Unlock()

	if zombie != nil {
		m.evictSession(zombie)
	}

	go sess.runIngest(tgt)
	return sess, nil
}

// preemptAbandoned cancels one abandoned streaming session on host (no viewer
// access for >= 4s, < 75% buffered, and no active /clip.mp4 waiter) so rapid
// clip-switching never queues behind dead clicks.
func (m *clipSessionManager) preemptAbandoned(host, selfSID string) bool {
	m.mu.Lock()
	var victim *clipSession
	var oldestAccess time.Time
	now := time.Now()
	for _, s := range m.bySID {
		if s.sid == selfSID || s.host != host {
			continue
		}
		lastAcc := s.lastAccessTime()
		if now.Sub(lastAcc) < hlsAbandonedIdleWindow {
			continue
		}
		s.mu.Lock()
		eligible := s.hasHostSlot && s.state == "streaming" && !s.preempted && s.activeReaders == 0 && s.mp4Waiters == 0 && s.bufferedSec < 0.75*s.totalSec
		s.mu.Unlock()
		if !eligible {
			continue
		}
		if victim == nil || lastAcc.Before(oldestAccess) {
			victim = s
			oldestAccess = lastAcc
		}
	}
	if victim != nil {
		if cur, ok := m.byKey[victim.key]; ok && cur == victim {
			delete(m.byKey, victim.key)
		}
		delete(m.bySID, victim.sid)
	}
	m.mu.Unlock()

	if victim != nil {
		victim.preempt()
		return true
	}
	return false
}

func (m *clipSessionManager) acquireHostSlotForSession(ctx context.Context, sess *clipSession) (func(), error) {
	b := m.bridge
	capSlots := b.maxPerNVR
	if sess.isCamSD || capSlots < 1 {
		capSlots = 1
	}
	key := fmt.Sprintf("%s#%d", sess.host, capSlots)

	b.hostSemMu.Lock()
	sem, ok := b.hostSems[key]
	if !ok {
		sem = make(chan struct{}, capSlots)
		b.hostSems[key] = sem
	}
	b.hostSemMu.Unlock()

	// Fast path: non-blocking slot acquisition.
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	default:
	}

	// Slot busy: attempt to preempt an abandoned session on the same NVR host.
	m.preemptAbandoned(sess.host, sess.sid)

	tk := time.NewTicker(300 * time.Millisecond)
	defer tk.Stop()
	for {
		select {
		case sem <- struct{}{}:
			return func() { <-sem }, nil
		case <-tk.C:
			m.preemptAbandoned(sess.host, sess.sid)
		case <-ctx.Done():
			return nil, fmt.Errorf("bridge hls: waiting for NVR/Cam slot %s: %w", sess.host, ctx.Err())
		}
	}
}

func (m *clipSessionManager) isDirPinned(dirName string) bool {
	if !strings.HasPrefix(dirName, "hls-") {
		return false
	}
	sid := strings.TrimPrefix(dirName, "hls-")
	m.mu.Lock()
	s := m.bySID[sid]
	m.mu.Unlock()
	if s == nil {
		return false
	}
	s.mu.Lock()
	pinned := s.state == "streaming" || s.activeReaders > 0 || s.mp4Waiters > 0
	s.mu.Unlock()
	return pinned
}

func (m *clipSessionManager) dirLastAccess(dirName string, fallback time.Time) time.Time {
	if !strings.HasPrefix(dirName, "hls-") {
		return fallback
	}
	sid := strings.TrimPrefix(dirName, "hls-")
	m.mu.Lock()
	s := m.bySID[sid]
	m.mu.Unlock()
	if s == nil {
		return fallback
	}
	return s.lastAccessTime()
}

func (m *clipSessionManager) onDirEvicted(dirName string) {
	if !strings.HasPrefix(dirName, "hls-") {
		return
	}
	sid := strings.TrimPrefix(dirName, "hls-")
	m.mu.Lock()
	s := m.bySID[sid]
	m.mu.Unlock()
	if s != nil {
		m.evictSession(s)
	}
}

func (m *clipSessionManager) removeErroredSession(s *clipSession) {
	m.mu.Lock()
	if cur, ok := m.byKey[s.key]; ok && cur == s {
		delete(m.byKey, s.key)
	}
	delete(m.bySID, s.sid)
	m.mu.Unlock()
}

// --- Background Pure-Go Ingest & CMAF GOP Segmenter ---

func (s *clipSession) runIngest(tgt resolvedBridgeTarget) {
	defer s.cancel()

	b := s.mgr.bridge
	releaseSlot, err := s.mgr.acquireHostSlotForSession(s.ctx, s)
	if err != nil {
		s.failIngest(err)
		return
	}
	s.mu.Lock()
	s.hasHostSlot = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.hasHostSlot = false
		s.mu.Unlock()
		releaseSlot()
	}()

	// Make headroom in /dev/shm before writing new segments.
	b.evictSpool(32 << 20)

	lanes := b.buildIngestLanes(tgt, s.start, s.end)
	if len(lanes) == 0 {
		s.failIngest(errPureGoIngestUnsupported)
		return
	}

	var errs []string
	for _, lane := range lanes {
		if s.ctx.Err() != nil {
			s.failIngest(s.ctx.Err())
			return
		}
		reader, openErr := lane.open(s.ctx)
		if openErr != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", lane.name, openErr))
			continue
		}

		publishedAny, ingestErr := s.ingestFromReader(reader)
		_ = reader.Close()

		if ingestErr == nil {
			if !s.spoolDirExists() {
				s.failIngest(os.ErrNotExist)
				return
			}
			s.finishIngest()
			return
		}
		if publishedAny {
			// We already emitted valid segments and reached an error mid-stream:
			// if we already buffered meaningful video (>0 segments), were NOT
			// preempted/evicted/canceled, and our backing spool dir is still
			// intact, close cleanly as ready so the viewer finishes watching
			// buffered segments rather than crashing mid-playback!
			s.mu.Lock()
			wasPreempted := s.preempted
			wasEvicted := s.evicted
			segCount := len(s.segments)
			s.mu.Unlock()
			if !wasPreempted && !wasEvicted && segCount > 0 && s.ctx.Err() == nil && s.spoolDirExists() {
				s.finishIngest()
				return
			}
			s.failIngest(ingestErr)
			return
		}
		errs = append(errs, fmt.Sprintf("%s: %v", lane.name, ingestErr))
	}

	if len(errs) == 0 {
		s.failIngest(errors.New("bridge hls: all ingest lanes failed"))
		return
	}
	s.failIngest(fmt.Errorf("bridge hls: ingest failed (%s)", strings.Join(errs, "; ")))
}

func (s *clipSession) failIngest(err error) {
	s.mu.Lock()
	if s.state == "ready" {
		s.mu.Unlock()
		return
	}
	s.state = "error"
	s.err = err
	if err != nil {
		s.errMsg = err.Error()
	} else {
		s.errMsg = "ingest failed"
	}
	s.updateJobsLocked("error", s.errMsg)
	s.cond.Broadcast()
	canRemove := s.activeReaders <= 0 && s.mp4Waiters <= 0
	s.mu.Unlock()

	s.mgr.removeErroredSession(s)
	if canRemove {
		_ = os.RemoveAll(s.dir)
	}
}

func (s *clipSession) finishIngest() {
	s.mu.Lock()
	if s.preempted || s.evicted {
		s.mu.Unlock()
		return
	}
	s.state = "ready"
	s.completedAt = time.Now()
	if elapsed := time.Since(s.ingestStarted).Seconds(); elapsed > 0.05 && s.bufferedSec > 0 {
		s.speedX = s.bufferedSec / elapsed
	}
	s.updateJobsLocked("done", "")
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *clipSession) ingestFromReader(reader clipFrameReader) (publishedAny bool, err error) {
	mux := fmp4.NewMuxer()
	var (
		curGOP              []dahua.MediaFrame
		curGOPVideoCnt      int
		curGOPStartMs       int64
		lastVideoPayload    []byte
		lastRawVideoPayload []byte
		hasGOP              bool
		leadSkipped         int
		segIdx              int
		curInitVer          int
		bytesSinceEvic      int64
		cachedVPS           []byte
		cachedSPS           []byte
		cachedPPS           []byte
	)

	s.mu.Lock()
	s.transport = reader.Transport()
	if sp := reader.SpeedX(); sp > 0 {
		s.speedX = sp
	}
	s.ingestStarted = time.Now()
	s.mu.Unlock()

	flushGOP := func(nextVideoPTSMs int64) error {
		if curGOPVideoCnt == 0 {
			return nil
		}
		if !mux.Ready() {
			if err := configureMuxerFromGOP(mux, curGOP); err != nil {
				return err
			}
			initBytes, err := mux.InitSegment()
			if err != nil {
				return err
			}
			initPath := filepath.Join(s.dir, "init.mp4")
			if err := writeFileAtomicSimple(initPath, initBytes); err != nil {
				return err
			}
			initCfg := mux.InitConfig()
			s.mu.Lock()
			s.initCfg = initCfg
			s.initBytes = initBytes
			s.initVersions = [][]byte{initBytes}
			curInitVer = 0
			s.codecTag = initCfg.VideoFourCC
			s.diskBytes += int64(len(initBytes))
			s.cond.Broadcast()
			s.mu.Unlock()
		} else if changed, uerr := updateMuxerParamSetsFromGOP(mux, curGOP); uerr == nil && changed {
			// A subsequent GOP introduced a new VPS/SPS/PPS (e.g. HEVC cameras
			// alternating pps_id=0 and pps_id=1 across GOPs). If no client has
			// fetched playlist.m3u8 or init.mp4 yet, upgrade init.mp4 (v0) in
			// place so every segment shares a single complete init segment; if a
			// streaming client already observed v0, publish a new immutable
			// init_v<N>.mp4 snapshot so Cache-Control: immutable remains exact.
			if initBytes, ierr := mux.InitSegment(); ierr == nil {
				initCfg := mux.InitConfig()
				s.mu.Lock()
				alreadyObserved := s.playlistServed || s.initServed
				s.mu.Unlock()

				if !alreadyObserved {
					initPath := filepath.Join(s.dir, "init.mp4")
					if werr := writeFileAtomicSimple(initPath, initBytes); werr != nil {
						return werr
					}
					s.mu.Lock()
					if !s.playlistServed && !s.initServed && len(s.initVersions) == 1 {
						s.initCfg = initCfg
						s.initBytes = initBytes
						s.initVersions[0] = initBytes
						s.cond.Broadcast()
						s.mu.Unlock()
						alreadyObserved = false
					} else {
						s.mu.Unlock()
						alreadyObserved = true
					}
				}
				if alreadyObserved {
					nextVer := curInitVer + 1
					initPath := filepath.Join(s.dir, fmt.Sprintf("init_v%d.mp4", nextVer))
					if werr := writeFileAtomicSimple(initPath, initBytes); werr != nil {
						return werr
					}
					s.mu.Lock()
					s.initCfg = initCfg
					s.initBytes = initBytes
					s.initVersions = append(s.initVersions, initBytes)
					curInitVer = len(s.initVersions) - 1
					s.diskBytes += int64(len(initBytes))
					s.cond.Broadcast()
					s.mu.Unlock()
				}
			}
		}

		gs, err := mux.BuildGOPSegment(segIdx, curGOP, nextVideoPTSMs)
		if err != nil {
			return err
		}
		segName := fmt.Sprintf("seg_%03d.m4s", segIdx)
		segPath := filepath.Join(s.dir, segName)
		if err := writeFileAtomicSimple(segPath, gs.Bytes); err != nil {
			return err
		}

		durSec := float64(gs.VideoDurTicks) / float64(fmp4.VideoTimescale)
		if durSec < 0.04 {
			durSec = 0.04
		}
		segSz := int64(len(gs.Bytes))

		s.mu.Lock()
		if segIdx == 0 {
			s.firstSegAt = time.Now()
		}
		s.segments = append(s.segments, clipSegMeta{
			idx:      segIdx,
			filename: segName,
			durSec:   durSec,
			size:     segSz,
			initVer:  curInitVer,
		})
		s.samples = append(s.samples, gs.Samples...)
		s.bufferedSec = float64(gs.NextVideoDT) / float64(fmp4.VideoTimescale)
		if td := int(math.Ceil(durSec)); td > s.targetDur {
			s.targetDur = td
		}
		s.diskBytes += segSz
		if elapsed := time.Since(s.ingestStarted).Seconds(); elapsed > 0.05 && s.bufferedSec > 0 {
			s.speedX = s.bufferedSec / elapsed
		}
		s.updateJobsLocked("fetch", "")
		s.cond.Broadcast()
		s.mu.Unlock()

		publishedAny = true
		segIdx++
		bytesSinceEvic += segSz
		if bytesSinceEvic >= 8<<20 {
			bytesSinceEvic = 0
			s.mgr.bridge.evictSpool(0)
		}
		return nil
	}

	for {
		f, rerr := reader.ReadFrame(s.ctx)
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				if hasGOP && curGOPVideoCnt > 0 {
					if ferr := flushGOP(0); ferr != nil {
						return publishedAny, ferr
					}
				}
				if !publishedAny {
					return false, errors.New("stream ended with no decodable video GOP")
				}
				return true, nil
			}
			return publishedAny, rerr
		}

		if !hasGOP {
			if f.Kind == dahua.FrameVideo && len(f.Payload) > 0 {
				if f.Codec == dahua.CodecH265 {
					if v, sp, pp := dahua.ExtractH265Params(f.Payload); v != nil || sp != nil || pp != nil {
						if v != nil {
							cachedVPS = v
						}
						if sp != nil {
							cachedSPS = sp
						}
						if pp != nil {
							cachedPPS = pp
						}
					}
				} else if f.Codec == dahua.CodecH264 {
					if sp, pp := dahua.ExtractH264Params(f.Payload); sp != nil || pp != nil {
						if sp != nil {
							cachedSPS = sp
						}
						if pp != nil {
							cachedPPS = pp
						}
					}
				}
			}
			if f.Kind != dahua.FrameVideo || !f.IsKeyframe {
				leadSkipped++
				if leadSkipped > hlsMaxLeadFrames {
					return false, errors.New("no decodable video keyframe within lead-in window")
				}
				continue
			}
			rawLeadPayload := f.Payload
			if !hasVideoParamSets(f) {
				// Prepend any cached parameter sets received on an immediately preceding AU.
				f = prependCachedParamSets(f, cachedVPS, cachedSPS, cachedPPS)
				if !hasVideoParamSets(f) {
					leadSkipped++
					if leadSkipped > hlsMaxLeadFrames {
						return false, errors.New("no decodable video keyframe within lead-in window")
					}
					continue
				}
			}
			hasGOP = true
			curGOP = append(curGOP[:0], f)
			curGOPVideoCnt = 1
			curGOPStartMs = f.TimestampMs
			lastVideoPayload = f.Payload
			lastRawVideoPayload = rawLeadPayload
			continue
		}

		switch f.Kind {
		case dahua.FrameVideo:
			if len(f.Payload) == 0 {
				continue
			}
			// Guard against duplicate / back-to-back boundary IDRs with 0 P-frames
			// between them (e.g. Imou IPC-SD emitting the exact same IDR twice at
			// clip start 0.000s/0.040s and mid-clip .dav seams):
			//  - Drop byte-for-byte identical back-to-back IDRs so we never flush a
			//    1-frame 0.04s stub segment (which would also freeze init.mp4 as
			//    video-only before AAC audio frames arrive!).
			//  - Keep distinct back-to-back IDRs arriving <500ms after a 1-frame IDR
			//    in the current GOP instead of emitting 40ms micro-segments.
			if f.IsKeyframe && curGOPVideoCnt == 1 {
				if bytes.Equal(lastVideoPayload, f.Payload) || bytes.Equal(lastRawVideoPayload, f.Payload) {
					continue
				}
				if f.TimestampMs-curGOPStartMs < 500 {
					curGOP = append(curGOP, f)
					curGOPVideoCnt++
					lastVideoPayload = f.Payload
					lastRawVideoPayload = f.Payload
					continue
				}
			}
			isNewGOP := f.IsKeyframe && curGOPVideoCnt > 0 && (f.TimestampMs > curGOPStartMs || curGOPVideoCnt >= 5)
			if isNewGOP || curGOPVideoCnt >= hlsMaxGOPFrames {
				if err := flushGOP(f.TimestampMs); err != nil {
					return publishedAny, err
				}
				curGOP = append(curGOP[:0], f)
				curGOPVideoCnt = 1
				curGOPStartMs = f.TimestampMs
				lastVideoPayload = f.Payload
				lastRawVideoPayload = f.Payload
			} else {
				curGOP = append(curGOP, f)
				curGOPVideoCnt++
				lastVideoPayload = f.Payload
				lastRawVideoPayload = f.Payload
			}

		case dahua.FrameAudio:
			// Keep only AAC audio frames; safely ignore/drop G.711/PCM/G.726.
			if f.Codec != dahua.CodecAAC || len(f.Payload) == 0 {
				continue
			}
			if len(curGOP) < hlsMaxGOPFrames*4 {
				curGOP = append(curGOP, f)
			}
		}
	}
}

func configureMuxerFromGOP(mux *fmp4.Muxer, frames []dahua.MediaFrame) error {
	fps := estimateGOPFPS(frames)
	var (
		h265VPSs [][]byte
		h265SPSs [][]byte
		h265PPSs [][]byte
		h264SPSs [][]byte
		h264PPSs [][]byte
	)
	for _, f := range frames {
		if f.Kind != dahua.FrameVideo || len(f.Payload) == 0 {
			continue
		}
		isHEVC := f.Codec == dahua.CodecH265
		if !f.IsKeyframe && !fmp4.HasLeadingNonVCL(f.Payload, isHEVC) {
			continue
		}
		switch f.Codec {
		case dahua.CodecH265:
			vs, ss, ps := fmp4.ExtractAllH265ParamSets(f.Payload)
			h265VPSs = append(h265VPSs, vs...)
			h265SPSs = append(h265SPSs, ss...)
			h265PPSs = append(h265PPSs, ps...)
		case dahua.CodecH264:
			ss, ps := fmp4.ExtractAllH264ParamSets(f.Payload)
			h264SPSs = append(h264SPSs, ss...)
			h264PPSs = append(h264PPSs, ps...)
		}
	}
	configuredVideo := false
	if len(h265VPSs) > 0 && len(h265SPSs) > 0 && len(h265PPSs) > 0 {
		if err := mux.ConfigureVideoH265Multi(h265VPSs, h265SPSs, h265PPSs, fps); err != nil {
			return err
		}
		configuredVideo = true
	} else if len(h264SPSs) > 0 && len(h264PPSs) > 0 {
		if err := mux.ConfigureVideoH264Multi(h264SPSs, h264PPSs, fps); err != nil {
			return err
		}
		configuredVideo = true
	}
	if !configuredVideo {
		return errors.New("fmp4: GOP #0 lacks video parameter sets")
	}

	for _, f := range frames {
		if f.Kind != dahua.FrameAudio || f.Codec != dahua.CodecAAC || len(f.Payload) == 0 {
			continue
		}
		sr, ch := f.SampleRate, f.Channels
		if _, info, ok := fmp4.StripADTS(f.Payload); ok {
			if info.SampleRate > 0 {
				sr = info.SampleRate
			}
			if info.Channels > 0 {
				ch = info.Channels
			}
		}
		if sr <= 0 {
			continue
		}
		if ch <= 0 {
			ch = 1
		}
		_ = mux.ConfigureAudioAAC(fmp4.AudioConfig{SampleRate: sr, Channels: ch})
		break
	}
	return nil
}

func updateMuxerParamSetsFromGOP(mux *fmp4.Muxer, frames []dahua.MediaFrame) (bool, error) {
	isHEVC := mux.TrackInfo().VideoCodec == fmp4.VideoH265
	changed := false
	for _, f := range frames {
		if f.Kind != dahua.FrameVideo || len(f.Payload) == 0 {
			continue
		}
		if !f.IsKeyframe && !fmp4.HasLeadingNonVCL(f.Payload, isHEVC) {
			continue
		}
		c, err := mux.UpdateVideoParamSets(f.Payload)
		if err != nil {
			return changed, err
		}
		if c {
			changed = true
		}
	}
	return changed, nil
}

func estimateGOPFPS(frames []dahua.MediaFrame) int {
	var ts []int64
	var hintFPS int
	for _, f := range frames {
		if f.Kind == dahua.FrameVideo {
			ts = append(ts, f.TimestampMs)
			if f.FPS > 0 && hintFPS == 0 {
				hintFPS = f.FPS
			}
		}
	}
	var deltas []int64
	for i := 1; i < len(ts); i++ {
		if d := ts[i] - ts[i-1]; d > 0 && d <= 1000 {
			deltas = append(deltas, d)
		}
	}
	if len(deltas) == 0 {
		if hintFPS >= 1 && hintFPS <= 120 {
			return hintFPS
		}
		return 25
	}
	sort.Slice(deltas, func(i, j int) bool { return deltas[i] < deltas[j] })
	med := deltas[len(deltas)/2]
	fps := int((1000 + med/2) / med)
	if fps < 1 {
		fps = 1
	}
	if fps > 120 {
		fps = 120
	}
	return fps
}

func writeFileAtomicSimple(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// --- Per-request single-FD segment reader for FaststartMP4Reader ---

type segFileReader struct {
	dir     string
	lastIdx int
	lastF   *os.File
}

func newSegFileReader(dir string) *segFileReader {
	return &segFileReader{dir: dir, lastIdx: -1}
}

func (r *segFileReader) ReadAt(segIdx int, p []byte, off int64) (int, error) {
	if r.lastIdx != segIdx || r.lastF == nil {
		if r.lastF != nil {
			_ = r.lastF.Close()
			r.lastF = nil
			r.lastIdx = -1
		}
		f, err := os.Open(filepath.Join(r.dir, fmt.Sprintf("seg_%03d.m4s", segIdx)))
		if err != nil {
			return 0, err
		}
		r.lastF = f
		r.lastIdx = segIdx
	}
	return r.lastF.ReadAt(p, off)
}

func (r *segFileReader) Close() {
	if r.lastF != nil {
		_ = r.lastF.Close()
		r.lastF = nil
		r.lastIdx = -1
	}
}

// serveClipFromSession synthesizes a non-fragmented +faststart MP4 directly
// from a ClipSession's cached .m4s segments via FaststartMP4Reader with exact
// Content-Length, HTTP 206 Range support, zero ffmpeg, and zero /dev/shm copy.
func (s *Server) serveClipFromSession(w http.ResponseWriter, r *http.Request, sess *clipSession, relStartSec, relEndSec float64, dlFilename string, isDownload bool) error {
	if !sess.spoolDirExists() {
		s.bridge.hls.evictSession(sess)
		return os.ErrNotExist
	}
	unpin := sess.pinReader()
	defer unpin()

	sess.mu.Lock()
	initCfg := sess.initCfg
	samplesCopy := make([]fmp4.IndexedSample, len(sess.samples))
	copy(samplesCopy, sess.samples)
	modTime := sess.completedAt
	if modTime.IsZero() {
		modTime = sess.createdAt
	}
	dir := sess.dir
	sess.mu.Unlock()

	segReader := newSegFileReader(dir)
	defer segReader.Close()

	mp4Reader, err := fmp4.NewFaststartMP4RangeReader(initCfg, samplesCopy, relStartSec, relEndSec, segReader.ReadAt)
	if err != nil {
		return err
	}

	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Accept-Ranges", "bytes")
	if isDownload {
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, filepath.Base(dlFilename)))
	} else {
		w.Header().Set("Cache-Control", "public, max-age=600")
	}
	http.ServeContent(w, r, filepath.Base(dlFilename), modTime, mp4Reader)
	return nil
}

// --- Bridge HLS & Export Progress HTTP Handlers ---

func (s *Server) parseBridgeClipParams(r *http.Request) (tgt resolvedBridgeTarget, start, end time.Time, dlFilename string, status int, errMsg string) {
	q := r.URL.Query()
	chStr := strings.TrimSpace(q.Get("channel"))
	reqCh := 0
	hasExplicitCh := false
	if chStr != "" {
		if v, err := strconv.Atoi(chStr); err == nil && v >= 0 {
			reqCh = v
			hasExplicitCh = true
		}
	}
	tgt, ok := s.resolveBridgeTarget(q.Get("id"), q.Get("mid"), reqCh, hasExplicitCh)
	if !ok {
		return resolvedBridgeTarget{}, time.Time{}, time.Time{}, "", http.StatusNotFound, "camera/monitor not found in kspcam inventory"
	}

	dlFilename = strings.TrimSpace(q.Get("file"))
	if dlFilename != "" {
		st, en, valid := ParseVirtualNVRFilename(dlFilename)
		if !valid {
			return resolvedBridgeTarget{}, time.Time{}, time.Time{}, "", http.StatusBadRequest, "invalid virtual NVR filename"
		}
		return tgt, st, en, dlFilename, http.StatusOK, ""
	}
	var err error
	start, err = parseBridgeTime(q.Get("start"))
	if err != nil {
		return resolvedBridgeTarget{}, time.Time{}, time.Time{}, "", http.StatusBadRequest, err.Error()
	}
	end, err = parseBridgeTime(q.Get("end"))
	if err != nil {
		return resolvedBridgeTarget{}, time.Time{}, time.Time{}, "", http.StatusBadRequest, err.Error()
	}
	dlFilename = fmt.Sprintf("%s_%s.mp4", tgt.Mid, start.Format("20060102_150405"))
	return tgt, start, end, dlFilename, http.StatusOK, ""
}

// parseHLSSessionSID splits an optional ".v<N>" init-segment version suffix
// encoded in ?sid=<sid>.v<N> so proxies that only forward the sid query param
// (such as redbida-go /videos-hls/.../init.mp4) route versioned init maps with
// zero proxy changes.
func parseHLSSessionSID(raw string) (sid string, initVer int, hasVer bool) {
	raw = strings.TrimSpace(raw)
	if idx := strings.LastIndex(raw, ".v"); idx > 0 && idx+2 < len(raw) {
		if v, err := strconv.Atoi(raw[idx+2:]); err == nil && v >= 0 {
			return raw[:idx], v, true
		}
	}
	return raw, 0, false
}

// resolveOrEnsureHLSSession looks up a session by ?sid= or transparently
// re-ensures it from mid + (file | start/end) if the sid expired.
func (s *Server) resolveOrEnsureHLSSession(r *http.Request) (*clipSession, int, string) {
	q := r.URL.Query()
	sid, _, _ := parseHLSSessionSID(q.Get("sid"))
	if sid != "" {
		if sess := s.bridge.hls.getBySID(sid); sess != nil {
			return sess, http.StatusOK, ""
		}
	}
	if strings.TrimSpace(q.Get("mid")) == "" && strings.TrimSpace(q.Get("id")) == "" {
		return nil, http.StatusNotFound, "clip session not found or expired"
	}
	tgt, start, end, _, code, msg := s.parseBridgeClipParams(r)
	if code != http.StatusOK {
		return nil, code, msg
	}
	seekSec := 0.0
	if rawSeek := strings.TrimSpace(q.Get("seek")); rawSeek != "" {
		if v, err := strconv.ParseFloat(rawSeek, 64); err == nil && v > 0 {
			seekSec = v
		}
	}
	sess, err := s.bridge.hls.getOrStartForHLS(tgt, start, end, seekSec)
	if err != nil {
		return nil, http.StatusBadGateway, err.Error()
	}
	return sess, http.StatusOK, ""
}

// handleBridgeHLSPlaylist serves GET /api/v1/bridge/hls/playlist.m3u8?mid=...&file=...[&seek=...]
func (s *Server) handleBridgeHLSPlaylist(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeBridge(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized bridge key")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tgt, start, end, _, code, msg := s.parseBridgeClipParams(r)
	if code != http.StatusOK {
		writeErr(w, code, msg)
		return
	}
	seekSec := 0.0
	if rawSeek := strings.TrimSpace(r.URL.Query().Get("seek")); rawSeek != "" {
		if v, err := strconv.ParseFloat(rawSeek, 64); err == nil && v > 0 {
			seekSec = v
		}
	}

	sess, err := s.bridge.hls.getOrStartForHLS(tgt, start, end, seekSec)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	unpin := sess.pinReader()
	defer unpin()
	if err := sess.waitForInitialPlaylist(r.Context()); err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}

	// When reusing a full-clip session (sess.start == start) for a ?seek=T request,
	// slice the playlist window to begin at the segment covering seekSec so the
	// player starts directly at T without re-pulling from the NVR.
	playlistStartOffset := 0.0
	if seekSec > 0 && sess.start.Equal(start) {
		playlistStartOffset = seekSec
	}
	body, ready, codec, bufferedSec, totalSec := sess.renderPlaylist(playlistStartOffset)
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl; charset=utf-8")
	if ready {
		w.Header().Set("Cache-Control", "public, max-age=600")
		w.Header().Set("X-Clip-State", "ready")
	} else {
		w.Header().Set("Cache-Control", "no-store, no-cache")
		w.Header().Set("X-Clip-State", "streaming")
	}
	w.Header().Set("X-Clip-Session", sess.sid)
	if codec != "" {
		w.Header().Set("X-Clip-Codec", codec)
	}
	w.Header().Set("X-Clip-Total-Sec", strconv.Itoa(totalSec))
	w.Header().Set("X-Clip-Buffered-Sec", fmt.Sprintf("%.2f", bufferedSec))
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, body)
	}
}

// handleBridgeHLSInit serves GET /api/v1/bridge/hls/init.mp4?sid=...&mid=...&file=...
func (s *Server) handleBridgeHLSInit(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeBridge(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized bridge key")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	sess, code, msg := s.resolveOrEnsureHLSSession(r)
	if code != http.StatusOK {
		writeErr(w, code, msg)
		return
	}
	unpin := sess.pinReader()
	defer unpin()

	_, initVer, hasVer := parseHLSSessionSID(r.URL.Query().Get("sid"))
	initBytes, err := sess.waitForInitVersion(r.Context(), initVer, hasVer)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}

	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "public, max-age=600, immutable")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("X-Clip-Session", sess.sid)
	http.ServeContent(w, r, "init.mp4", sess.createdAt, bytes.NewReader(initBytes))
}

// handleBridgeHLSSegment serves GET /api/v1/bridge/hls/seg.m4s?sid=...&idx=<N>&mid=...&file=...
func (s *Server) handleBridgeHLSSegment(w http.ResponseWriter, r *http.Request) {
	s.serveHLSSegmentByIdx(w, r, strings.TrimSpace(r.URL.Query().Get("idx")))
}

// handleBridgeHLSRelative supports direct relative URIs from playlist.m3u8
// (e.g. /api/v1/bridge/hls/seg_000.m4s?sid=...) in addition to seg.m4s?idx=0.
func (s *Server) handleBridgeHLSRelative(w http.ResponseWriter, r *http.Request) {
	base := strings.TrimPrefix(r.URL.Path, "/api/v1/bridge/hls/")
	if strings.HasPrefix(base, "seg_") && strings.HasSuffix(base, ".m4s") {
		numStr := strings.TrimSuffix(strings.TrimPrefix(base, "seg_"), ".m4s")
		s.serveHLSSegmentByIdx(w, r, numStr)
		return
	}
	writeErr(w, http.StatusNotFound, "unknown bridge hls asset")
}

func (s *Server) serveHLSSegmentByIdx(w http.ResponseWriter, r *http.Request, idxStr string) {
	if !s.authorizeBridge(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized bridge key")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	idx, err := strconv.Atoi(idxStr)
	if err != nil || idx < 0 || idx > 100000 {
		writeErr(w, http.StatusBadRequest, "invalid segment idx")
		return
	}

	sess, code, msg := s.resolveOrEnsureHLSSession(r)
	if code != http.StatusOK {
		writeErr(w, code, msg)
		return
	}
	unpin := sess.pinReader()
	defer unpin()

	segMeta, found, werr := sess.waitForSegment(r.Context(), idx)
	if werr != nil {
		if r.Context().Err() != nil {
			return
		}
		writeErr(w, http.StatusBadGateway, werr.Error())
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "segment not found")
		return
	}

	f, err := os.Open(filepath.Join(sess.dir, segMeta.filename))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.bridge.hls.evictSession(sess)
		}
		writeErr(w, http.StatusNotFound, "segment file evicted")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		writeErr(w, http.StatusInternalServerError, "invalid segment file")
		return
	}

	w.Header().Set("Content-Type", "video/iso.segment")
	w.Header().Set("Cache-Control", "public, max-age=600, immutable")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("X-Clip-Session", sess.sid)
	http.ServeContent(w, r, segMeta.filename, fi.ModTime(), f)
}

// handleBridgeHLSStatus serves GET /api/v1/bridge/hls/status?mid=...&file=...[&sid=...]
func (s *Server) handleBridgeHLSStatus(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeBridge(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized bridge key")
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	q := r.URL.Query()
	if sid, _, _ := parseHLSSessionSID(q.Get("sid")); sid != "" {
		if sess := s.bridge.hls.getBySID(sid); sess != nil {
			writeJSON(w, http.StatusOK, sess.statusSnapshot())
			return
		}
	}

	tgt, start, end, _, code, msg := s.parseBridgeClipParams(r)
	if code != http.StatusOK {
		writeErr(w, code, msg)
		return
	}
	key := clipSessionKey(tgt.Source.ID, tgt.Channel, start, end)
	if sess := s.bridge.hls.getByKey(key); sess != nil {
		writeJSON(w, http.StatusOK, sess.statusSnapshot())
		return
	}

	writeJSON(w, http.StatusOK, clipSessionStatus{
		State:    "idle",
		TotalSec: int(math.Round(end.Sub(start).Seconds())),
	})
}

// handleBridgeExportProgress serves GET /api/v1/bridge/export-progress?job=...
// under X-Kspcam-Key bridge auth (fixing redbida-go bridge_cut.go 401 bug).
func (s *Server) handleBridgeExportProgress(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeBridge(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized bridge key")
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.handleExportProgress(w, r)
}
