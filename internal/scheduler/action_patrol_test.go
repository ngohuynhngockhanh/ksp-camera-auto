package scheduler

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

type mockPTZCamera struct {
	camera.Camera
	mu    sync.Mutex
	moves []int
}

func (m *mockPTZCamera) Close() error { return nil }
func (m *mockPTZCamera) PTZMove(_ context.Context, _ int, code string, speed int, start bool) error {
	if code == "GotoPreset" && start {
		m.mu.Lock()
		m.moves = append(m.moves, speed)
		m.mu.Unlock()
	}
	return nil
}
func (m *mockPTZCamera) snapshotMoves() []int {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]int, len(m.moves))
	copy(out, m.moves)
	return out
}

func TestPTZPatrolValidationBounds(t *testing.T) {
	bad := []PTZPatrolAction{
		{DeviceID: "", Steps: []PatrolStep{{Preset: 1, DwellSec: 5}}},
		{DeviceID: "cam1", Channel: -1, Steps: []PatrolStep{{Preset: 1, DwellSec: 5}}},
		{DeviceID: "cam1", Steps: nil},
		{DeviceID: "cam1", Steps: []PatrolStep{{Preset: 0, DwellSec: 5}}},
		{DeviceID: "cam1", Steps: []PatrolStep{{Preset: 301, DwellSec: 5}}},
		{DeviceID: "cam1", Steps: []PatrolStep{{Preset: 1, DwellSec: 1}}},    // below MinPatrolDwellSec
		{DeviceID: "cam1", Steps: []PatrolStep{{Preset: 1, DwellSec: 3601}}}, // above MaxPatrolDwellSec
		{DeviceID: "cam1", Steps: []PatrolStep{{Preset: 1, DwellSec: 5}}, Cycles: MaxPatrolCycles + 1},
	}
	for i, a := range bad {
		if err := a.Validate(); err == nil {
			t.Errorf("case %d: expected validation error for %+v", i, a)
		}
	}

	// Verify ParseAction round-trip with snake_case JSON.
	raw := json.RawMessage(`{"device_id":"cam1","channel":0,"cycles":2,"steps":[{"preset":1,"dwell_sec":3},{"preset":4,"dwell_sec":5}]}`)
	act, err := ParseAction(ActionTypePTZPatrol, raw)
	if err != nil {
		t.Fatalf("ParseAction(ptz_patrol): %v", err)
	}
	pa, ok := act.(*PTZPatrolAction)
	if !ok || pa.DeviceID != "cam1" || len(pa.Steps) != 2 || pa.Steps[1].Preset != 4 || pa.Steps[1].DwellSec != 5 {
		t.Fatalf("unexpected parsed action: %+v", act)
	}
}

func TestPTZPatrolExecuteAndCancel(t *testing.T) {
	restoreUnit := setPatrolDwellUnit(5 * time.Millisecond)
	defer restoreUnit()

	inv, err := config.LoadInventory(filepath.Join(t.TempDir(), "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	_ = inv.Upsert(config.Device{
		ID:     "ptz-1",
		Name:   "Dome 1",
		Host:   "192.168.1.50",
		Port:   37777,
		Vendor: config.VendorDahua,
	})

	mockCam := &mockPTZCamera{}
	SetCameraOpener(func(_ context.Context, _ config.Device, _ time.Duration) (camera.Camera, error) {
		return mockCam, nil
	})
	defer ResetCameraOpener()

	act := &PTZPatrolAction{
		DeviceID: "ptz-1",
		Channel:  0,
		Cycles:   2,
		Steps: []PatrolStep{
			{Preset: 1, DwellSec: 2},
			{Preset: 3, DwellSec: 2},
			{Preset: 7, DwellSec: 2},
		},
	}

	summary, err := act.Execute(context.Background(), inv, 5*time.Second)
	if err != nil {
		t.Fatalf("Execute failed: %v (summary=%s)", err, summary)
	}
	got := mockCam.snapshotMoves()
	want := []int{1, 3, 7, 1, 3, 7}
	if len(got) != len(want) {
		t.Fatalf("moves = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("moves[%d] = %d, want %d (full=%v)", i, got[i], want[i], got)
		}
	}

	// Test clean cancellation mid-dwell.
	cancelCtx, cancel := context.WithCancel(context.Background())
	longAct := &PTZPatrolAction{
		DeviceID: "ptz-1",
		Channel:  0,
		Steps:    []PatrolStep{{Preset: 2, DwellSec: 3600}},
	}
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err = longAct.Execute(cancelCtx, inv, 5*time.Second)
	if err == nil {
		t.Fatal("expected context.Canceled error")
	}
	if time.Since(start) > 1*time.Second {
		t.Fatalf("cancellation took too long: %v", time.Since(start))
	}
}

func TestPatrolManagerLifecycleAndSchedulerPersistence(t *testing.T) {
	restoreUnit := setPatrolDwellUnit(5 * time.Millisecond)
	defer restoreUnit()

	dir := t.TempDir()
	inv, err := config.LoadInventory(filepath.Join(dir, "cameras.yaml"))
	if err != nil {
		t.Fatalf("LoadInventory: %v", err)
	}
	_ = inv.Upsert(config.Device{
		ID:     "ptz-2",
		Name:   "Yard PTZ",
		Host:   "192.168.1.51",
		Port:   37777,
		Vendor: config.VendorDahua,
	})

	mockCam := &mockPTZCamera{}
	SetCameraOpener(func(_ context.Context, _ config.Device, _ time.Duration) (camera.Camera, error) {
		return mockCam, nil
	})
	defer ResetCameraOpener()

	pm := NewPatrolManager()
	defer pm.StopAll()

	st, err := pm.Start(inv, PatrolStartConfig{
		DeviceID: "ptz-2",
		Channel:  0,
		Loop:     true,
		Steps: []PatrolStep{
			{Preset: 1, DwellSec: 2},
			{Preset: 2, DwellSec: 2},
		},
	})
	if err != nil {
		t.Fatalf("PatrolManager.Start: %v", err)
	}
	if !st.Running || st.DeviceID != "ptz-2" {
		t.Fatalf("unexpected start status: %+v", st)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cur, ok := pm.Get("ptz-2", 0); ok && cur.CompletedCycles >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cur, ok := pm.Get("ptz-2", 0)
	if !ok || cur.CompletedCycles < 1 {
		t.Fatalf("expected >= 1 completed cycle, got %+v", cur)
	}

	if !pm.Stop("ptz-2", 0) {
		t.Fatal("expected Stop to return true")
	}
	cur, _ = pm.Get("ptz-2", 0)
	if cur.Running {
		t.Fatal("expected patrol Running=false after Stop")
	}

	// Verify Scheduler persists & reloads a ptz_patrol job cleanly.
	schedPath := filepath.Join(dir, "schedules.json")
	sched, err := NewScheduler(schedPath, inv)
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	err = sched.AddJob(&Job{
		ID:       "patrol-yard-1",
		Name:     "Yard Night Patrol",
		Enabled:  true,
		Schedule: Schedule{Time: "22:00"},
		Action: &PTZPatrolAction{
			DeviceID: "ptz-2",
			Channel:  0,
			Cycles:   1,
			Steps:    []PatrolStep{{Preset: 1, DwellSec: 5}, {Preset: 2, DwellSec: 5}},
		},
	})
	if err != nil {
		t.Fatalf("AddJob ptz_patrol: %v", err)
	}

	// Reload from disk.
	sched2, err := NewScheduler(schedPath, inv)
	if err != nil {
		t.Fatalf("reload NewScheduler: %v", err)
	}
	gotJob, exists := sched2.GetJob("patrol-yard-1")
	if !exists || gotJob.ActionType != ActionTypePTZPatrol {
		t.Fatalf("reloaded job = %+v, exists=%v", gotJob, exists)
	}
}
