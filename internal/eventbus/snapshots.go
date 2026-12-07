package eventbus

import (
	"container/list"
	"context"
	"encoding/base64"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultMaxSnapshotCache is the default maximum number of JPEG thumbnails
	// kept in RAM in the bounded snapshot LRU.
	DefaultMaxSnapshotCache = 20

	// DefaultMaxSnapshotBytes is the hard RAM cap (3 MiB) across all cached
	// event snapshots combined.
	DefaultMaxSnapshotBytes = 3 * 1024 * 1024

	snapshotWorkerCount  = 2
	snapshotQueueCap     = 32
	snapshotFetchTimeout = 3 * time.Second
)

type snapshotEntry struct {
	id   string
	data []byte
}

// snapshotLRU is a concurrency-safe bounded LRU cache enforcing both a maximum
// item count and a hard total-byte ceiling so snapshots never OOM 1GB edge boxes.
type snapshotLRU struct {
	mu            sync.Mutex
	maxItems      int
	maxTotalBytes int
	totalBytes    int
	ll            *list.List
	items         map[string]*list.Element
}

func newSnapshotLRU(maxItems, maxTotalBytes int) *snapshotLRU {
	if maxItems <= 0 {
		maxItems = DefaultMaxSnapshotCache
	}
	if maxTotalBytes <= 0 {
		maxTotalBytes = DefaultMaxSnapshotBytes
	}
	return &snapshotLRU{
		maxItems:      maxItems,
		maxTotalBytes: maxTotalBytes,
		ll:            list.New(),
		items:         make(map[string]*list.Element, maxItems),
	}
}

// Put stores a copy of data under eventID, evicting oldest entries to stay
// strictly within maxItems and maxTotalBytes. Returns false if data is empty or
// exceeds maxTotalBytes on its own.
func (c *snapshotLRU) Put(eventID string, data []byte) bool {
	if eventID == "" || len(data) == 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(data) > c.maxTotalBytes {
		return false
	}
	cp := make([]byte, len(data))
	copy(cp, data)

	if el, ok := c.items[eventID]; ok {
		ent := el.Value.(*snapshotEntry)
		c.totalBytes -= len(ent.data)
		ent.data = cp
		c.totalBytes += len(cp)
		c.ll.MoveToFront(el)
	} else {
		ent := &snapshotEntry{id: eventID, data: cp}
		el := c.ll.PushFront(ent)
		c.items[eventID] = el
		c.totalBytes += len(cp)
	}
	c.evictLocked()
	return true
}

// Get fetches a copy of the cached snapshot bytes for eventID, promoting it to
// most-recently-used.
func (c *snapshotLRU) Get(eventID string) ([]byte, bool) {
	if eventID == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	el, ok := c.items[eventID]
	if !ok {
		return nil, false
	}
	c.ll.MoveToFront(el)
	ent := el.Value.(*snapshotEntry)
	cp := make([]byte, len(ent.data))
	copy(cp, ent.data)
	return cp, true
}

// UpdateLimits dynamically updates maxItems and/or maxTotalBytes and evicts
// excess entries immediately.
func (c *snapshotLRU) UpdateLimits(maxItems, maxTotalBytes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if maxItems > 0 {
		c.maxItems = maxItems
	}
	if maxTotalBytes > 0 {
		c.maxTotalBytes = maxTotalBytes
	}
	c.evictLocked()
}

// Stats returns the current cached item count and total byte usage.
func (c *snapshotLRU) Stats() (count int, totalBytes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len(), c.totalBytes
}

func (c *snapshotLRU) evictLocked() {
	for c.ll.Len() > c.maxItems || c.totalBytes > c.maxTotalBytes {
		back := c.ll.Back()
		if back == nil {
			break
		}
		ent := back.Value.(*snapshotEntry)
		delete(c.items, ent.id)
		c.totalBytes -= len(ent.data)
		c.ll.Remove(back)
	}
}

// decodeSnapshotB64 decodes standard, raw, or data-URI base64 snapshot strings.
func decodeSnapshotB64(raw string) ([]byte, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		if idx := strings.Index(s, ","); idx >= 0 {
			s = strings.TrimSpace(s[idx+1:])
		}
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) > 0 {
		return b, true
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(b) > 0 {
		return b, true
	}
	if b, err := base64.URLEncoding.DecodeString(s); err == nil && len(b) > 0 {
		return b, true
	}
	return nil, false
}

type snapshotJob struct {
	eventID  string
	deviceID string
	channel  int
	ready    chan struct{}
}

// GetSnapshot returns the cached JPEG bytes for eventID if still present in
// the RAM-bounded snapshot LRU.
func (b *Bus) GetSnapshot(eventID string) ([]byte, bool) {
	if b == nil || b.snapshots == nil {
		return nil, false
	}
	return b.snapshots.Get(eventID)
}

// SetSnapshotFetcher configures the on-demand JPEG snapshot fetcher used by the
// bounded 2-worker capture pool when an event arrives without an embedded photo.
func (b *Bus) SetSnapshotFetcher(fn func(ctx context.Context, deviceID string, channel int) ([]byte, error)) {
	b.mu.Lock()
	b.snapshotFetcher = fn
	b.mu.Unlock()
}

func (b *Bus) startSnapshotWorkers(ctx context.Context) {
	for i := 0; i < snapshotWorkerCount; i++ {
		b.sinkWG.Add(1)
		go b.snapshotWorkerLoop(ctx)
	}
}

func (b *Bus) enqueueSnapshotCapture(ev Event) <-chan struct{} {
	ready := make(chan struct{})
	job := snapshotJob{
		eventID:  ev.ID,
		deviceID: ev.DeviceID,
		channel:  ev.Channel,
		ready:    ready,
	}
	if dropped, hadDropped := b.snapQueue.Push(job); hadDropped && dropped.ready != nil {
		// Unblock any sink waiting on the evicted job immediately.
		close(dropped.ready)
	}
	return ready
}

func (b *Bus) snapshotWorkerLoop(ctx context.Context) {
	defer b.sinkWG.Done()
	for {
		job, ok := b.snapQueue.Pop(ctx)
		if !ok {
			// Drain remaining queued jobs so waiting ready channels unblock on Close().
			for {
				rem, ok := b.snapQueue.TryPop()
				if !ok {
					return
				}
				if rem.ready != nil {
					close(rem.ready)
				}
			}
		}
		b.runSnapshotJob(ctx, job)
	}
}

func (b *Bus) runSnapshotJob(ctx context.Context, job snapshotJob) {
	if job.ready != nil {
		defer close(job.ready)
	}

	b.mu.RLock()
	fetcher := b.snapshotFetcher
	captureEnabled := b.cfg.CaptureSnapshots
	b.mu.RUnlock()
	if fetcher == nil || !captureEnabled || job.deviceID == "" {
		return
	}

	fetchCtx, cancel := context.WithTimeout(ctx, snapshotFetchTimeout)
	defer cancel()

	jpg, err := fetcher(fetchCtx, job.deviceID, job.channel)
	if err != nil || len(jpg) == 0 {
		return
	}
	if !b.snapshots.Put(job.eventID, jpg) {
		return
	}

	// Mark the retained ring entry (if still present) as having a snapshot.
	snapURL := "/api/events/snapshot?id=" + job.eventID
	b.mu.Lock()
	for i := len(b.events) - 1; i >= 0; i-- {
		if b.events[i].ID == job.eventID {
			b.events[i].HasSnapshot = true
			b.events[i].SnapshotURL = snapURL
			break
		}
	}
	b.mu.Unlock()
}
