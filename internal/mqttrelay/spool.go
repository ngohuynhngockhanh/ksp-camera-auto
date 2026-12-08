package mqttrelay

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
)

const (
	prioLow      = 0
	prioNormal   = 1
	prioCritical = 2
)

// queuedItem is a single pending outbound publish unit in the Tier-1 RAM ring.
type queuedItem struct {
	Priority   int
	EnqueuedAt time.Time
	NoSpool    bool // Never spilled to Tier-2 disk (heartbeats, inventory, binary-only)

	// Rendered indicates Topic/Payload are already rendered. When false,
	// Event/Device/Decision/SnapReady/GetSnap are resolved right before publish
	// or disk spill.
	Rendered bool

	Topic          string
	Payload        []byte
	QoS            byte
	Retain         bool
	ScalarTopic    string
	ScalarPayload  []byte
	SnapshotTopic  string
	SnapshotBinary []byte

	// Pending snapshot resolution fields (used only when Rendered == false).
	Event     eventbus.Event
	Device    *config.Device
	Decision  RouteDecision
	SnapReady <-chan struct{}
	GetSnap   func(string) ([]byte, bool)
}

type diskRecord struct {
	EnqueuedAt    time.Time `json:"t"`
	Priority      int       `json:"p,omitempty"`
	Topic         string    `json:"topic"`
	Payload       string    `json:"payload"`
	QoS           byte      `json:"qos,omitempty"`
	Retain        bool      `json:"retain,omitempty"`
	ScalarTopic   string    `json:"st,omitempty"`
	ScalarPayload string    `json:"sp,omitempty"`
}

func eventPriority(ev eventbus.Event) int {
	if eventbus.NormalizeEventState(ev.State) == eventbus.StateEnd {
		return prioLow
	}
	switch eventbus.NormalizeEventType(ev.EventType) {
	case eventbus.EventMotion:
		return prioLow
	case eventbus.EventHuman,
		eventbus.EventVehicle,
		eventbus.EventIntrusion,
		eventbus.EventLineCross,
		eventbus.EventRegionEnter,
		eventbus.EventRegionExit,
		eventbus.EventFace,
		eventbus.EventLPR,
		eventbus.EventTamper,
		eventbus.EventIOAlarm,
		eventbus.EventCameraOffline,
		eventbus.EventCameraOnline,
		eventbus.EventDiskError,
		eventbus.EventDiskFull,
		eventbus.EventVideoLoss,
		eventbus.EventIllegalAccess,
		eventbus.EventNetError:
		return prioCritical
	default:
		return prioNormal
	}
}

// twoTierSpool implements Tier-1 priority RAM ring + optional Tier-2 wear-safe
// 2-file rotating JSONL disk spool (seg_a.jsonl, seg_b.jsonl).
type twoTierSpool struct {
	mu           sync.Mutex
	ramCap       int
	ram          []queuedItem
	droppedTotal int64
	notify       chan struct{}

	diskEnabled bool
	dir         string
	segPaths    [2]string
	maxBytes    int64
	ttl         time.Duration

	activeSeg  int // 0=seg_a.jsonl, 1=seg_b.jsonl
	readSeg    int
	readOffset int64
	segSizes   [2]int64
	segCounts  [2]int
	diskCount  int
	diskWrites int64 // telemetry & test observability (zero while connected)
}

func newTwoTierSpool(ramCap int, diskEnabled bool, baseSpoolDir, profileID string, maxKB, ttlSec int) *twoTierSpool {
	if ramCap < 1 {
		ramCap = 16
	}
	if maxKB < 64 {
		maxKB = 64
	}
	if ttlSec < 60 {
		ttlSec = 60
	}
	slug := sanitizeClientSlug(profileID)
	if slug == "" {
		slug = "default"
	}
	dir := ""
	var paths [2]string
	if diskEnabled && strings.TrimSpace(baseSpoolDir) != "" {
		dir = filepath.Join(strings.TrimSpace(baseSpoolDir), slug)
		paths = [2]string{
			filepath.Join(dir, "seg_a.jsonl"),
			filepath.Join(dir, "seg_b.jsonl"),
		}
	} else {
		diskEnabled = false
	}

	sp := &twoTierSpool{
		ramCap:      ramCap,
		ram:         make([]queuedItem, 0, minInt(ramCap, 64)),
		notify:      make(chan struct{}, 1),
		diskEnabled: diskEnabled,
		dir:         dir,
		segPaths:    paths,
		maxBytes:    int64(maxKB) * 1024,
		ttl:         time.Duration(ttlSec) * time.Second,
	}
	if diskEnabled {
		sp.scanExistingDiskLocked()
	}
	return sp
}

func (s *twoTierSpool) Notify() <-chan struct{} {
	return s.notify
}

func (s *twoTierSpool) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// PushRAM enqueues item non-blockingly into Tier-1 RAM ring. When full, it
// evicts the oldest lowest-priority item first (or drops item if every queued
// item has strictly higher priority). Returns true if an item was dropped.
func (s *twoTierSpool) PushRAM(item queuedItem) (dropped bool) {
	s.mu.Lock()
	if len(s.ram) >= s.ramCap {
		evictIdx := -1
		minPrio := item.Priority
		for i, cur := range s.ram {
			if cur.Priority < minPrio {
				minPrio = cur.Priority
				evictIdx = i
				if minPrio == prioLow {
					break
				}
			}
		}
		if evictIdx < 0 {
			// No strictly lower-priority item; try oldest equal-priority item.
			for i, cur := range s.ram {
				if cur.Priority <= item.Priority {
					evictIdx = i
					break
				}
			}
		}
		if evictIdx < 0 {
			// Every item in RAM has higher priority than item -> drop incoming.
			s.droppedTotal++
			s.mu.Unlock()
			return true
		}
		copy(s.ram[evictIdx:], s.ram[evictIdx+1:])
		s.ram[len(s.ram)-1] = item
		s.droppedTotal++
		dropped = true
	} else {
		s.ram = append(s.ram, item)
	}
	s.mu.Unlock()
	s.signal()
	return dropped
}

// PopRAM pops the oldest live item from the Tier-1 RAM ring (FIFO).
func (s *twoTierSpool) PopRAM() (queuedItem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ram) == 0 {
		return queuedItem{}, false
	}
	item := s.ram[0]
	copy(s.ram, s.ram[1:])
	s.ram[len(s.ram)-1] = queuedItem{}
	s.ram = s.ram[:len(s.ram)-1]
	return item, true
}

// PushFrontRAM returns an unsent live item to the front of RAM (e.g. when a
// publish failed due to sudden mid-flight disconnect) without losing order.
func (s *twoTierSpool) PushFrontRAM(item queuedItem) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ram) >= s.ramCap {
		// Evict lowest priority from tail/middle before dropping.
		evictIdx := -1
		for i := len(s.ram) - 1; i >= 0; i-- {
			if s.ram[i].Priority <= item.Priority {
				evictIdx = i
				break
			}
		}
		if evictIdx < 0 {
			s.droppedTotal++
			return false
		}
		copy(s.ram[evictIdx:], s.ram[evictIdx+1:])
		s.ram = s.ram[:len(s.ram)-1]
		s.droppedTotal++
	}
	s.ram = append(s.ram, queuedItem{})
	copy(s.ram[1:], s.ram)
	s.ram[0] = item
	return true
}

// Stats returns (ramDepth, diskDepth, droppedTotal, diskWrites).
func (s *twoTierSpool) Stats() (ramLen int, diskLen int, dropped int64, writes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.ram), s.diskCount, s.droppedTotal, s.diskWrites
}

// RAMFillPercent returns 0..100 percentage occupancy of Tier-1 RAM ring.
func (s *twoTierSpool) RAMFillPercent() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ramCap <= 0 {
		return 0
	}
	return (len(s.ram) * 100) / s.ramCap
}

// PopBatchForSpill extracts up to maxItems oldest spoolable (!NoSpool) items
// from RAM for a batched Tier-2 disk write. If all=true, extracts all spoolable
// items (used on graceful shutdown).
func (s *twoTierSpool) PopBatchForSpill(maxItems int, all bool) []queuedItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.diskEnabled || len(s.ram) == 0 {
		return nil
	}
	var out []queuedItem
	keep := s.ram[:0]
	for _, it := range s.ram {
		if !it.NoSpool && (all || len(out) < maxItems) {
			out = append(out, it)
		} else {
			keep = append(keep, it)
		}
	}
	// Clear trailing references for GC.
	for i := len(keep); i < len(s.ram); i++ {
		s.ram[i] = queuedItem{}
	}
	s.ram = keep
	return out
}

// AppendDiskBatch writes a batch of pre-rendered spoolable items to the Tier-2
// rotating 2-file JSONL spool in one buffered write per segment (no per-event
// fsync). Binary snapshots and NoSpool items are strictly excluded.
func (s *twoTierSpool) AppendDiskBatch(items []queuedItem) error {
	if len(items) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.diskEnabled || s.dir == "" {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o750); err != nil {
		return err
	}

	segCap := s.maxBytes / 2
	if segCap < 4096 {
		segCap = 4096
	}

	var curBuf bytes.Buffer
	curLines := 0

	flushBuf := func() error {
		if curBuf.Len() == 0 {
			return nil
		}
		f, err := os.OpenFile(s.segPaths[s.activeSeg], os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		n, wErr := f.Write(curBuf.Bytes())
		cErr := f.Close()
		if wErr != nil {
			return wErr
		}
		if cErr != nil {
			return cErr
		}
		s.segSizes[s.activeSeg] += int64(n)
		s.segCounts[s.activeSeg] += curLines
		s.diskCount += curLines
		s.diskWrites++
		curBuf.Reset()
		curLines = 0
		return nil
	}

	for _, it := range items {
		if it.NoSpool || it.Topic == "" {
			continue
		}
		rec := diskRecord{
			EnqueuedAt:    it.EnqueuedAt.UTC(),
			Priority:      it.Priority,
			Topic:         it.Topic,
			Payload:       string(it.Payload),
			QoS:           it.QoS,
			Retain:        it.Retain,
			ScalarTopic:   it.ScalarTopic,
			ScalarPayload: string(it.ScalarPayload),
		}
		line, err := json.Marshal(rec)
		if err != nil {
			continue
		}
		line = append(line, '\n')
		if int64(len(line)) > segCap {
			s.droppedTotal++
			continue
		}

		// Rotate to the other segment when the active segment exceeds segCap.
		if s.segSizes[s.activeSeg]+int64(curBuf.Len())+int64(len(line)) > segCap {
			if err := flushBuf(); err != nil {
				return err
			}
			nextSeg := 1 - s.activeSeg
			// Discard any unread data in nextSeg (oldest rolled-over segment).
			if s.segCounts[nextSeg] > 0 {
				s.droppedTotal += int64(s.segCounts[nextSeg])
				s.diskCount -= s.segCounts[nextSeg]
				if s.diskCount < 0 {
					s.diskCount = 0
				}
			}
			_ = os.Remove(s.segPaths[nextSeg])
			s.segSizes[nextSeg] = 0
			s.segCounts[nextSeg] = 0
			// If reader was still on nextSeg, advance reader to the surviving older segment (s.activeSeg).
			if s.readSeg == nextSeg {
				s.readSeg = s.activeSeg
				s.readOffset = 0
			}
			s.activeSeg = nextSeg
		}

		curBuf.Write(line)
		curLines++
	}

	return flushBuf()
}

// PopDisk reads the oldest unexpired record from Tier-2 rotating JSONL disk
// spool, skipping and discarding entries older than SpoolTTLSec. Truncates
// completed segments to reclaim disk space.
func (s *twoTierSpool) PopDisk(now time.Time) (queuedItem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.diskEnabled || s.diskCount <= 0 {
		return queuedItem{}, false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	for attempts := 0; attempts < 2; attempts++ {
		if s.segCounts[s.readSeg] <= 0 && s.segSizes[s.readSeg] == 0 {
			other := 1 - s.readSeg
			if s.segCounts[other] > 0 || s.segSizes[other] > 0 {
				s.readSeg = other
				s.readOffset = 0
			} else {
				s.diskCount = 0
				return queuedItem{}, false
			}
		}

		f, err := os.Open(s.segPaths[s.readSeg])
		if err != nil {
			s.segSizes[s.readSeg] = 0
			s.segCounts[s.readSeg] = 0
			s.recomputeDiskCountLocked()
			s.readSeg = 1 - s.readSeg
			s.readOffset = 0
			continue
		}

		if s.readOffset > 0 {
			if _, sErr := f.Seek(s.readOffset, io.SeekStart); sErr != nil {
				_ = f.Close()
				s.resetSegmentLocked(s.readSeg)
				continue
			}
		}

		reader := bufio.NewReader(f)
		for {
			line, rErr := reader.ReadBytes('\n')
			if len(line) > 0 {
				s.readOffset += int64(len(line))
				if s.segCounts[s.readSeg] > 0 {
					s.segCounts[s.readSeg]--
				}
				if s.diskCount > 0 {
					s.diskCount--
				}

				trimmed := bytes.TrimSpace(line)
				if len(trimmed) > 0 {
					var rec diskRecord
					if jErr := json.Unmarshal(trimmed, &rec); jErr == nil && rec.Topic != "" {
						// Enforce TTL expiration.
						if !rec.EnqueuedAt.IsZero() && now.Sub(rec.EnqueuedAt) > s.ttl {
							s.droppedTotal++
							if rErr == io.EOF {
								break
							}
							continue
						}
						// If we hit EOF on this read, reclaim the segment file now.
						eofReached := rErr == io.EOF || s.readOffset >= s.segSizes[s.readSeg]
						_ = f.Close()
						if eofReached {
							s.finishReadSegmentLocked()
						}
						return queuedItem{
							Priority:      rec.Priority,
							EnqueuedAt:    rec.EnqueuedAt,
							Rendered:      true,
							Topic:         rec.Topic,
							Payload:       []byte(rec.Payload),
							QoS:           rec.QoS,
							Retain:        rec.Retain,
							ScalarTopic:   rec.ScalarTopic,
							ScalarPayload: []byte(rec.ScalarPayload),
						}, true
					}
				}
			}
			if rErr != nil {
				break
			}
		}

		_ = f.Close()
		s.finishReadSegmentLocked()
	}

	return queuedItem{}, false
}

func (s *twoTierSpool) finishReadSegmentLocked() {
	seg := s.readSeg
	_ = os.Remove(s.segPaths[seg])
	s.segSizes[seg] = 0
	s.segCounts[seg] = 0
	s.readOffset = 0
	other := 1 - seg
	if s.segCounts[other] > 0 || s.segSizes[other] > 0 {
		s.readSeg = other
	} else {
		s.activeSeg = 0
		s.readSeg = 0
	}
	s.recomputeDiskCountLocked()
}

func (s *twoTierSpool) resetSegmentLocked(seg int) {
	_ = os.Remove(s.segPaths[seg])
	s.segSizes[seg] = 0
	s.segCounts[seg] = 0
	s.readOffset = 0
	s.recomputeDiskCountLocked()
}

func (s *twoTierSpool) recomputeDiskCountLocked() {
	s.diskCount = s.segCounts[0] + s.segCounts[1]
}

// Flush clears both Tier-1 RAM ring and Tier-2 disk spool segments cleanly.
func (s *twoTierSpool) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.ram {
		s.ram[i] = queuedItem{}
	}
	s.ram = s.ram[:0]

	var firstErr error
	if s.diskEnabled {
		for i := 0; i < 2; i++ {
			if err := os.Remove(s.segPaths[i]); err != nil && !os.IsNotExist(err) && firstErr == nil {
				firstErr = err
			}
			s.segSizes[i] = 0
			s.segCounts[i] = 0
		}
		s.activeSeg = 0
		s.readSeg = 0
		s.readOffset = 0
		s.diskCount = 0
	}
	return firstErr
}

// scanExistingDiskLocked inspects pre-existing segment files on startup
// without performing any writes.
func (s *twoTierSpool) scanExistingDiskLocked() {
	var mtimes [2]time.Time
	for i := 0; i < 2; i++ {
		st, err := os.Stat(s.segPaths[i])
		if err != nil || st.IsDir() || st.Size() == 0 {
			continue
		}
		s.segSizes[i] = st.Size()
		mtimes[i] = st.ModTime()
		s.segCounts[i] = countFileLines(s.segPaths[i])
	}
	s.recomputeDiskCountLocked()
	switch {
	case s.segCounts[0] > 0 && s.segCounts[1] > 0:
		// Read older segment first, write to newer segment.
		if mtimes[0].Before(mtimes[1]) {
			s.readSeg = 0
			s.activeSeg = 1
		} else {
			s.readSeg = 1
			s.activeSeg = 0
		}
	case s.segCounts[1] > 0:
		s.readSeg = 1
		s.activeSeg = 1
	default:
		s.readSeg = 0
		s.activeSeg = 0
	}
}

func countFileLines(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 512*1024)
	count := 0
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) > 0 {
			count++
		}
	}
	return count
}

// drainLimiter is a lightweight token bucket pacing Tier-2 disk drain on reconnect.
type drainLimiter struct {
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func newDrainLimiter(ratePerSec int) *drainLimiter {
	if ratePerSec < 1 {
		ratePerSec = 1
	}
	burst := float64(ratePerSec * 2)
	if burst < 2 {
		burst = 2
	}
	if burst > 20 {
		burst = 20
	}
	return &drainLimiter{
		rate:   float64(ratePerSec),
		burst:  burst,
		tokens: 1, // allow immediate first drained message, then pace smoothly
	}
}

func (l *drainLimiter) Reset(now time.Time) {
	l.tokens = 1
	l.last = now
}

func (l *drainLimiter) Allow(now time.Time) (bool, time.Duration) {
	if l.last.IsZero() {
		l.last = now
	}
	elapsed := now.Sub(l.last).Seconds()
	if elapsed > 0 {
		l.tokens += elapsed * l.rate
		if l.tokens > l.burst {
			l.tokens = l.burst
		}
		l.last = now
	}
	if l.tokens >= 1.0 {
		l.tokens -= 1.0
		return true, 0
	}
	need := (1.0 - l.tokens) / l.rate
	wait := time.Duration(need * float64(time.Second))
	if wait < time.Millisecond {
		wait = time.Millisecond
	}
	return false, wait
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
