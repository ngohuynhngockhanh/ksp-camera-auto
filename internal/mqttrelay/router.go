package mqttrelay

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
)

// RouteDecision describes the outcome of evaluating a profile's Routes[]
// against an event.
type RouteDecision struct {
	Matched               bool
	Throttled             bool
	RuleIndex             int
	RuleName              string
	TopicOverride         string
	PayloadPresetOverride string
}

// RouteEngine evaluates a profile's MQTTRouteRule slice with per-rule
// (device, channel, canonical_type) cooldown and sliding-window MaxPerMin rate
// limits.
type RouteEngine struct {
	mu       sync.Mutex
	rules    []config.MQTTRouteRule
	cooldown map[string]time.Time
	windows  map[int][]time.Time
}

// NewRouteEngine constructs a RouteEngine cloned from rules.
func NewRouteEngine(rules []config.MQTTRouteRule) *RouteEngine {
	cp := make([]config.MQTTRouteRule, len(rules))
	for i, r := range rules {
		rc := r
		if len(r.EventTypes) > 0 {
			rc.EventTypes = append([]string(nil), r.EventTypes...)
		}
		if len(r.States) > 0 {
			rc.States = append([]string(nil), r.States...)
		}
		if len(r.Vendors) > 0 {
			rc.Vendors = append([]string(nil), r.Vendors...)
		}
		if len(r.DeviceIDs) > 0 {
			rc.DeviceIDs = append([]string(nil), r.DeviceIDs...)
		}
		if len(r.Tags) > 0 {
			rc.Tags = append([]string(nil), r.Tags...)
		}
		if len(r.Channels) > 0 {
			rc.Channels = append([]int(nil), r.Channels...)
		}
		cp[i] = rc
	}
	return &RouteEngine{
		rules:    cp,
		cooldown: make(map[string]time.Time),
		windows:  make(map[int][]time.Time),
	}
}

// PreviewMatch evaluates route filters without updating cooldown or rate-limit state.
func (re *RouteEngine) PreviewMatch(ev eventbus.Event, dev *config.Device) RouteDecision {
	return re.matchFilterOnly(ev, dev)
}

// Match evaluates route filters and enforces per-rule cooldown and MaxPerMin
// sliding-window limits. Connectivity transitions (camera_offline/camera_online)
// and "end" states (when subscribed by the matched rule) always bypass cooldown
// and rate limits so downstream SCADA alarm coils never stick ON.
func (re *RouteEngine) Match(ev eventbus.Event, dev *config.Device, now time.Time) RouteDecision {
	dec := re.matchFilterOnly(ev, dev)
	if !dec.Matched || dec.RuleIndex < 0 {
		return dec
	}

	rule := re.rules[dec.RuleIndex]
	if rule.CooldownSec <= 0 && rule.MaxPerMin <= 0 {
		return dec
	}

	canon := eventbus.NormalizeEventType(ev.EventType)
	state := eventbus.NormalizeEventState(ev.State)

	// Always pass camera_offline/camera_online and state=="end" (already matched
	// against rule.States above) so SCADA coils never stick ON.
	if state == eventbus.StateEnd || canon == eventbus.EventCameraOffline || canon == eventbus.EventCameraOnline {
		return dec
	}

	if now.IsZero() {
		now = time.Now().UTC()
	}

	devKey := strings.TrimSpace(ev.DeviceID)
	if devKey == "" {
		devKey = strings.TrimSpace(ev.Host)
	}
	cdKey := fmt.Sprintf("%d|%s|%d|%s", dec.RuleIndex, devKey, ev.Channel, canon)

	re.mu.Lock()
	defer re.mu.Unlock()

	// 1. Per-rule (device, channel, canonical_type) cooldown check.
	if rule.CooldownSec > 0 {
		cdWindow := time.Duration(rule.CooldownSec) * time.Second
		if last, ok := re.cooldown[cdKey]; ok && now.Sub(last) < cdWindow {
			dec.Matched = false
			dec.Throttled = true
			return dec
		}
	}

	// 2. Per-rule sliding 60-second MaxPerMin rate limit.
	if rule.MaxPerMin > 0 {
		cutoff := now.Add(-time.Minute)
		win := re.windows[dec.RuleIndex]
		keep := win[:0]
		for _, ts := range win {
			if ts.After(cutoff) {
				keep = append(keep, ts)
			}
		}
		if len(keep) >= rule.MaxPerMin {
			re.windows[dec.RuleIndex] = keep
			dec.Matched = false
			dec.Throttled = true
			return dec
		}
		re.windows[dec.RuleIndex] = append(keep, now)
	}

	if rule.CooldownSec > 0 {
		if len(re.cooldown) > 2048 {
			staleCutoff := now.Add(-time.Hour)
			for k, ts := range re.cooldown {
				if ts.Before(staleCutoff) {
					delete(re.cooldown, k)
				}
			}
		}
		re.cooldown[cdKey] = now
	}

	return dec
}

func (re *RouteEngine) matchFilterOnly(ev eventbus.Event, dev *config.Device) RouteDecision {
	if len(re.rules) == 0 {
		return RouteDecision{
			Matched:   true,
			RuleIndex: -1,
			RuleName:  "default",
		}
	}

	canonType := eventbus.NormalizeEventType(ev.EventType)
	normState := eventbus.NormalizeEventState(ev.State)

	vendor := strings.TrimSpace(ev.Vendor)
	if vendor == "" && dev != nil {
		vendor = string(dev.Vendor)
	}
	devID := strings.TrimSpace(ev.DeviceID)
	if devID == "" && dev != nil {
		devID = dev.ID
	}
	if devID == "" {
		devID = strings.TrimSpace(ev.Host)
	}
	var devTags []string
	if dev != nil {
		devTags = dev.Tags
	}

	for idx, r := range re.rules {
		if !r.Enabled {
			continue
		}
		if !matchesDeviceIDs(devID, ev.Host, r.DeviceIDs) {
			continue
		}
		if !matchesStringsCI(vendor, r.Vendors) {
			continue
		}
		if !matchesTags(devTags, r.Tags) {
			continue
		}
		if !matchesChannels(ev.Channel, r.Channels) {
			continue
		}
		if !matchesEventTypes(ev.EventType, canonType, r.EventTypes) {
			continue
		}
		if !matchesStates(normState, r.States) {
			continue
		}

		name := r.Name
		if name == "" {
			name = fmt.Sprintf("rule-%d", idx+1)
		}
		return RouteDecision{
			Matched:               true,
			RuleIndex:             idx,
			RuleName:              name,
			TopicOverride:         r.TopicOverride,
			PayloadPresetOverride: r.PayloadPresetOverride,
		}
	}

	return RouteDecision{Matched: false, RuleIndex: -1}
}

func matchesDeviceIDs(devID, host string, patterns []string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, raw := range patterns {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		if pat == "*" {
			return true
		}
		if devID != "" && globMatchCI(pat, devID) {
			return true
		}
		if host != "" && globMatchCI(pat, host) {
			return true
		}
	}
	return false
}

func matchesStringsCI(val string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	v := strings.TrimSpace(val)
	for _, raw := range allowed {
		a := strings.TrimSpace(raw)
		if a == "" {
			continue
		}
		if a == "*" || strings.EqualFold(a, "all") || strings.EqualFold(v, a) {
			return true
		}
	}
	return false
}

func matchesTags(devTags []string, required []string) bool {
	if len(required) == 0 {
		return true
	}
	if len(devTags) == 0 {
		return false
	}
	for _, reqRaw := range required {
		req := strings.TrimSpace(reqRaw)
		if req == "" {
			continue
		}
		if req == "*" {
			return true
		}
		for _, dt := range devTags {
			if strings.EqualFold(strings.TrimSpace(dt), req) {
				return true
			}
		}
	}
	return false
}

func matchesChannels(ch int, allowed []int) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, a := range allowed {
		if a == ch {
			return true
		}
	}
	return false
}

func matchesEventTypes(rawType, canonType string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, raw := range allowed {
		f := strings.TrimSpace(raw)
		if f == "" {
			continue
		}
		if f == "*" || strings.EqualFold(f, "all") {
			return true
		}
		if strings.EqualFold(rawType, f) || strings.EqualFold(canonType, f) {
			return true
		}
		if eventbus.NormalizeEventType(f) == canonType {
			return true
		}
	}
	return false
}

func matchesStates(normState string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, raw := range allowed {
		f := strings.TrimSpace(raw)
		if f == "" {
			continue
		}
		if f == "*" || strings.EqualFold(f, "all") {
			return true
		}
		if eventbus.NormalizeEventState(f) == normState {
			return true
		}
	}
	return false
}

// globMatchCI matches pattern against s case-insensitively with '*' matching
// any sequence of runes (including '/' and ':') and '?' matching any single rune.
func globMatchCI(pattern, s string) bool {
	p := []rune(strings.ToLower(pattern))
	t := []rune(strings.ToLower(s))

	pi, ti := 0, 0
	starIdx, matchIdx := -1, 0
	for ti < len(t) {
		if pi < len(p) && (p[pi] == '?' || p[pi] == t[ti]) {
			pi++
			ti++
		} else if pi < len(p) && p[pi] == '*' {
			starIdx = pi
			matchIdx = ti
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			ti = matchIdx
		} else {
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}
