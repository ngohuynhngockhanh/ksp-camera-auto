package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

const (
	// ActionTypePTZPatrol is the action type string for PTZPatrolAction.
	ActionTypePTZPatrol = "ptz_patrol"

	// Safety bounds protecting PTZ motors and scheduler resources.
	MinPatrolDwellSec    = 2
	MaxPatrolDwellSec    = 3600
	MinPatrolPreset      = 1
	MaxPatrolPreset      = 300
	MaxPatrolSteps       = 32
	MaxPatrolCycles      = 100
	MaxConcurrentPatrols = 32
)

var (
	patrolUnitMu sync.RWMutex
	patrolUnit   = time.Second
)

func getPatrolDwellUnit() time.Duration {
	patrolUnitMu.RLock()
	defer patrolUnitMu.RUnlock()
	if patrolUnit <= 0 {
		return time.Second
	}
	return patrolUnit
}

// setPatrolDwellUnit overrides the dwell time unit for fast deterministic tests.
func setPatrolDwellUnit(d time.Duration) func() {
	patrolUnitMu.Lock()
	prev := patrolUnit
	patrolUnit = d
	patrolUnitMu.Unlock()
	return func() {
		patrolUnitMu.Lock()
		patrolUnit = prev
		patrolUnitMu.Unlock()
	}
}

func init() {
	RegisterAction(ActionTypePTZPatrol, func() Action {
		return &PTZPatrolAction{}
	})
	RegisterAction("patrol", func() Action {
		return &PTZPatrolAction{}
	})
}

// PatrolStep defines one ordered PTZ preset stop and its dwell duration.
type PatrolStep struct {
	Preset   int `json:"preset"`
	DwellSec int `json:"dwell_sec"`
}

// UnmarshalJSON accepts both canonical snake_case ("dwell_sec") and camelCase ("dwellSec").
func (s *PatrolStep) UnmarshalJSON(data []byte) error {
	var raw struct {
		Preset   int  `json:"preset"`
		DwellSec *int `json:"dwell_sec"`
		DwellAlt *int `json:"dwellSec"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	s.Preset = raw.Preset
	if raw.DwellSec != nil {
		s.DwellSec = *raw.DwellSec
	} else if raw.DwellAlt != nil {
		s.DwellSec = *raw.DwellAlt
	}
	return nil
}

// PTZPatrolAction cycles a PTZ camera through an ordered list of preset dwell steps.
type PTZPatrolAction struct {
	DeviceID string       `json:"deviceId"`
	Channel  int          `json:"channel"`
	Steps    []PatrolStep `json:"steps"`
	Cycles   int          `json:"cycles,omitempty"` // 0 defaults to 1
}

// UnmarshalJSON accepts both deviceId and device_id.
func (a *PTZPatrolAction) UnmarshalJSON(data []byte) error {
	var raw struct {
		DeviceID  string       `json:"deviceId"`
		DeviceAlt string       `json:"device_id"`
		Channel   int          `json:"channel"`
		Steps     []PatrolStep `json:"steps"`
		Cycles    int          `json:"cycles"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	a.DeviceID = strings.TrimSpace(raw.DeviceID)
	if a.DeviceID == "" {
		a.DeviceID = strings.TrimSpace(raw.DeviceAlt)
	}
	a.Channel = raw.Channel
	a.Steps = raw.Steps
	a.Cycles = raw.Cycles
	return nil
}

func (a *PTZPatrolAction) Type() string {
	return ActionTypePTZPatrol
}

func (a *PTZPatrolAction) TargetDevices() []string {
	if strings.TrimSpace(a.DeviceID) == "" {
		return nil
	}
	return []string{strings.TrimSpace(a.DeviceID)}
}

// Validate enforces motor-safety and resource bounds on a PTZ patrol definition.
func (a *PTZPatrolAction) Validate() error {
	if strings.TrimSpace(a.DeviceID) == "" {
		return errors.New("deviceId is required")
	}
	if a.Channel < 0 {
		return errors.New("channel must be >= 0")
	}
	if len(a.Steps) == 0 {
		return errors.New("at least one patrol step is required")
	}
	if len(a.Steps) > MaxPatrolSteps {
		return fmt.Errorf("patrol cannot exceed %d steps", MaxPatrolSteps)
	}
	if a.Cycles < 0 || a.Cycles > MaxPatrolCycles {
		return fmt.Errorf("cycles must be between 0 and %d", MaxPatrolCycles)
	}
	for i, st := range a.Steps {
		if st.Preset < MinPatrolPreset || st.Preset > MaxPatrolPreset {
			return fmt.Errorf("step %d: preset %d out of range [%d..%d]", i+1, st.Preset, MinPatrolPreset, MaxPatrolPreset)
		}
		if st.DwellSec < MinPatrolDwellSec || st.DwellSec > MaxPatrolDwellSec {
			return fmt.Errorf("step %d: dwell_sec %d out of safety range [%d..%d]", i+1, st.DwellSec, MinPatrolDwellSec, MaxPatrolDwellSec)
		}
	}
	return nil
}

func (a *PTZPatrolAction) Summary() string {
	cycles := a.Cycles
	if cycles <= 0 {
		cycles = 1
	}
	return fmt.Sprintf("PTZ patrol on %s ch%d (%d step(s), %d cycle(s))", a.DeviceID, a.Channel, len(a.Steps), cycles)
}

func gotoPresetOnce(ctx context.Context, dev config.Device, channel, preset int, rpcTimeout time.Duration) error {
	if rpcTimeout <= 0 {
		rpcTimeout = 10 * time.Second
	}
	lock := getDeviceMutex(dev.ID)
	lock.Lock()
	defer lock.Unlock()

	cctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()

	cam, err := getCameraOpener()(cctx, dev, rpcTimeout)
	if err != nil {
		return fmt.Errorf("open camera %s: %w", dev.ID, err)
	}
	defer cam.Close()

	ptz, ok := cam.(camera.PTZControl)
	if !ok {
		return fmt.Errorf("camera %s (%s) does not support PTZ control", dev.ID, dev.Vendor)
	}
	effChannel := dev.ResolveChannel(channel)
	if err := ptz.PTZMove(cctx, effChannel, "GotoPreset", preset, true); err != nil {
		return fmt.Errorf("camera %s GotoPreset %d failed: %w", dev.ID, preset, err)
	}
	return nil
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Execute runs the bounded PTZ patrol sequence for a scheduled job.
func (a *PTZPatrolAction) Execute(ctx context.Context, inv *config.Inventory, timeout time.Duration) (string, error) {
	if inv == nil {
		return "", errors.New("scheduler: inventory is nil")
	}
	if err := a.Validate(); err != nil {
		return "", err
	}
	dev, ok := resolveDevice(inv, a.DeviceID)
	if !ok {
		return "", fmt.Errorf("device %q not found in inventory", a.DeviceID)
	}
	cycles := a.Cycles
	if cycles <= 0 {
		cycles = 1
	}
	rpcTimeout := 10 * time.Second
	if timeout > 0 && timeout < rpcTimeout {
		rpcTimeout = timeout
	}
	unit := getPatrolDwellUnit()

	visited := 0
	for c := 0; c < cycles; c++ {
		for _, step := range a.Steps {
			if err := ctx.Err(); err != nil {
				return fmt.Sprintf("PTZ patrol canceled after %d step(s)", visited), err
			}
			if err := gotoPresetOnce(ctx, dev, a.Channel, step.Preset, rpcTimeout); err != nil {
				return fmt.Sprintf("PTZ patrol stopped after %d step(s)", visited), err
			}
			visited++
			if err := sleepWithContext(ctx, time.Duration(step.DwellSec)*unit); err != nil {
				return fmt.Sprintf("PTZ patrol canceled during dwell after %d step(s)", visited), err
			}
		}
	}
	return fmt.Sprintf("Completed PTZ patrol on %s ch%d (%d cycle(s), %d preset move(s))", dev.ID, a.Channel, cycles, visited), nil
}

// PatrolStartConfig configures an active cancellable PTZ patrol managed by PatrolManager.
type PatrolStartConfig struct {
	DeviceID string       `json:"deviceId"`
	Channel  int          `json:"channel"`
	Steps    []PatrolStep `json:"steps"`
	Loop     bool         `json:"loop"`
	Cycles   int          `json:"cycles,omitempty"`
}

// PatrolStatus reports live execution state for one camera/channel patrol.
type PatrolStatus struct {
	DeviceID        string       `json:"deviceId"`
	DeviceName      string       `json:"deviceName,omitempty"`
	Channel         int          `json:"channel"`
	Running         bool         `json:"running"`
	Loop            bool         `json:"loop"`
	Cycles          int          `json:"cycles,omitempty"`
	Steps           []PatrolStep `json:"steps"`
	CurrentStep     int          `json:"currentStep"`
	CurrentPreset   int          `json:"currentPreset"`
	CompletedCycles int          `json:"completedCycles"`
	StartedAt       time.Time    `json:"startedAt"`
	LastMoveAt      *time.Time   `json:"lastMoveAt,omitempty"`
	LastError       string       `json:"lastError,omitempty"`
}

type activePatrol struct {
	cancel context.CancelFunc
	done   chan struct{}
	status PatrolStatus
}

// PatrolManager runs and cleanly cancels active PTZ preset patrols per (deviceId, channel).
type PatrolManager struct {
	mu      sync.Mutex
	patrols map[string]*activePatrol
}

// NewPatrolManager constructs an empty PatrolManager.
func NewPatrolManager() *PatrolManager {
	return &PatrolManager{
		patrols: make(map[string]*activePatrol),
	}
}

func patrolKey(deviceID string, channel int) string {
	return fmt.Sprintf("%s:%d", strings.TrimSpace(deviceID), channel)
}

func clonePatrolStatus(st PatrolStatus) PatrolStatus {
	out := st
	if len(st.Steps) > 0 {
		out.Steps = append([]PatrolStep(nil), st.Steps...)
	}
	if st.LastMoveAt != nil {
		t := *st.LastMoveAt
		out.LastMoveAt = &t
	}
	return out
}

// Start validates and launches a live cancellable PTZ patrol for (DeviceID, Channel).
// Any existing patrol on the same device/channel is stopped first.
func (pm *PatrolManager) Start(inv *config.Inventory, req PatrolStartConfig) (PatrolStatus, error) {
	if inv == nil {
		return PatrolStatus{}, errors.New("inventory is nil")
	}
	act := PTZPatrolAction{
		DeviceID: strings.TrimSpace(req.DeviceID),
		Channel:  req.Channel,
		Steps:    append([]PatrolStep(nil), req.Steps...),
		Cycles:   req.Cycles,
	}
	if err := act.Validate(); err != nil {
		return PatrolStatus{}, err
	}
	dev, ok := resolveDevice(inv, act.DeviceID)
	if !ok {
		return PatrolStatus{}, fmt.Errorf("device %q not found in inventory", act.DeviceID)
	}
	key := patrolKey(dev.ID, req.Channel)

	// Stop any existing patrol on the same device/channel cleanly outside the lock.
	pm.Stop(dev.ID, req.Channel)

	pm.mu.Lock()
	activeCount := 0
	for _, ap := range pm.patrols {
		if ap.status.Running {
			activeCount++
		}
	}
	if activeCount >= MaxConcurrentPatrols {
		pm.mu.Unlock()
		return PatrolStatus{}, fmt.Errorf("maximum concurrent PTZ patrols (%d) reached", MaxConcurrentPatrols)
	}

	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now().UTC()
	cycles := req.Cycles
	if !req.Loop && cycles <= 0 {
		cycles = 1
	}
	ap := &activePatrol{
		cancel: cancel,
		done:   make(chan struct{}),
		status: PatrolStatus{
			DeviceID:   dev.ID,
			DeviceName: dev.Name,
			Channel:    req.Channel,
			Running:    true,
			Loop:       req.Loop,
			Cycles:     cycles,
			Steps:      append([]PatrolStep(nil), req.Steps...),
			StartedAt:  now,
		},
	}
	pm.patrols[key] = ap
	snapshot := clonePatrolStatus(ap.status)
	pm.mu.Unlock()

	go pm.runLoop(ctx, key, ap, dev)
	return snapshot, nil
}

func (pm *PatrolManager) runLoop(ctx context.Context, key string, ap *activePatrol, dev config.Device) {
	defer close(ap.done)
	defer func() {
		pm.mu.Lock()
		ap.status.Running = false
		pm.mu.Unlock()
	}()

	unit := getPatrolDwellUnit()
	maxCycles := ap.status.Cycles
	loopForever := ap.status.Loop
	steps := append([]PatrolStep(nil), ap.status.Steps...)
	ch := ap.status.Channel

	for cycle := 0; loopForever || cycle < maxCycles; cycle++ {
		for idx, step := range steps {
			if ctx.Err() != nil {
				return
			}
			err := gotoPresetOnce(ctx, dev, ch, step.Preset, 10*time.Second)
			now := time.Now().UTC()

			pm.mu.Lock()
			ap.status.CurrentStep = idx + 1
			ap.status.CurrentPreset = step.Preset
			ap.status.LastMoveAt = &now
			if err != nil {
				ap.status.LastError = err.Error()
			} else {
				ap.status.LastError = ""
			}
			pm.mu.Unlock()

			if err := sleepWithContext(ctx, time.Duration(step.DwellSec)*unit); err != nil {
				return
			}
		}
		pm.mu.Lock()
		ap.status.CompletedCycles = cycle + 1
		pm.mu.Unlock()
	}
}

// Stop cancels a running patrol on (deviceID, channel) and waits for clean exit.
func (pm *PatrolManager) Stop(deviceID string, channel int) bool {
	key := patrolKey(deviceID, channel)
	pm.mu.Lock()
	ap, ok := pm.patrols[key]
	if !ok {
		pm.mu.Unlock()
		return false
	}
	cancel := ap.cancel
	done := ap.done
	pm.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	return true
}

// StopAll cancels all patrols and waits for every goroutine to terminate cleanly.
func (pm *PatrolManager) StopAll() int {
	pm.mu.Lock()
	list := make([]*activePatrol, 0, len(pm.patrols))
	for _, ap := range pm.patrols {
		list = append(list, ap)
	}
	pm.mu.Unlock()

	for _, ap := range list {
		if ap.cancel != nil {
			ap.cancel()
		}
	}
	for _, ap := range list {
		if ap.done != nil {
			<-ap.done
		}
	}
	return len(list)
}

// Get returns the status for one (deviceID, channel) patrol.
func (pm *PatrolManager) Get(deviceID string, channel int) (PatrolStatus, bool) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	ap, ok := pm.patrols[patrolKey(deviceID, channel)]
	if !ok {
		return PatrolStatus{}, false
	}
	return clonePatrolStatus(ap.status), true
}

// List returns statuses of all known patrols sorted by DeviceID then Channel.
func (pm *PatrolManager) List() []PatrolStatus {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	out := make([]PatrolStatus, 0, len(pm.patrols))
	for _, ap := range pm.patrols {
		out = append(out, clonePatrolStatus(ap.status))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DeviceID != out[j].DeviceID {
			return out[i].DeviceID < out[j].DeviceID
		}
		return out[i].Channel < out[j].Channel
	})
	return out
}
