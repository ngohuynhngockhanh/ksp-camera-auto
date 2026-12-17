package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/talk"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/vmsuplink"
)

// VMSUplinkStatusProvider returns a live, strictly read-only VMS uplink status
// snapshot (zero pairing/session tokens, zero private keys).
type VMSUplinkStatusProvider func() vmsuplink.StatusSnapshot

// Per-MCP-Server provider map (avoids modifying internal/mcp/server.go during Wave 1).
var (
	w3StatusProviders sync.Map // map[*Server]VMSUplinkStatusProvider

	// Injectable opener & frame pacing for deterministic unit tests.
	w3MCPTalkOpener            talk.OpenerFunc = talk.OpenDeviceTalk
	w3MCPTalkToneFrameInterval                 = 20 * time.Millisecond
)

// SetVMSUplinkStatusProvider binds a live vmsuplink.Service status provider to this MCP server.
func (m *Server) SetVMSUplinkStatusProvider(fn VMSUplinkStatusProvider) {
	if m == nil {
		return
	}
	if fn == nil {
		w3StatusProviders.Delete(m)
		return
	}
	w3StatusProviders.Store(m, fn)
}

func (m *Server) vmsUplinkStatus() vmsuplink.StatusSnapshot {
	if m != nil {
		if v, ok := w3StatusProviders.Load(m); ok {
			if fn, ok := v.(VMSUplinkStatusProvider); ok && fn != nil {
				return fn()
			}
		}
	}
	// Fallback when MCP server runs standalone (e.g. stdio --mcp or unit test):
	// compute read-only identity & pubkey fingerprint without ever echoing tokens.
	var cfg config.Config
	if m != nil && m.cfg != nil {
		cfg = *m.cfg
	}
	id, err := vmsuplink.LoadOrCreateIdentity(vmsuplink.IdentityOptions{
		ConfigPath:     cfg.ConfigPath,
		BoxID:          cfg.VMSUplink.BoxID,
		BoxName:        cfg.VMSUplink.BoxName,
		EventsBoxID:    cfg.Events.BoxID,
		Ed25519KeyPath: cfg.VMSUplink.Ed25519KeyPath,
		BoxCertPath:    cfg.VMSUplink.BoxCertPath,
	})
	if err != nil {
		return vmsuplink.StatusSnapshot{
			Enabled: cfg.VMSUplink.Enabled,
		}
	}
	ttlHours := cfg.VMSUplink.SessionTTLHours
	if ttlHours <= 0 {
		ttlHours = vmsuplink.DefaultSessionTTLHours
	}
	return vmsuplink.StatusSnapshot{
		Enabled:           cfg.VMSUplink.Enabled,
		BoxID:             id.BoxID,
		BoxName:           id.BoxName,
		MachineID:         id.MachineID,
		HWClass:           id.HWClass,
		KspcamVersion:     "v2.0.0",
		BoxPubKeyEd25519:  id.PubKeyEd25519B64,
		PubKeyFingerprint: id.PubKeyFingerprint,
		HasPairingToken:   strings.TrimSpace(cfg.VMSUplink.PairingToken) != "",
		HasBoxCert:        id.BoxCertB64 != "",
		ActiveSessions:    0,
		SessionTTLHours:   ttlHours,
		Capabilities:      append([]string(nil), vmsuplink.DefaultCapabilities...),
	}
}

// RegisterW3Tools exposes registerW3Tools for cross-package integration tests and wiring.
func (m *Server) RegisterW3Tools() {
	m.registerW3Tools()
}

// registerW3Tools registers the 2 safe Wave-1 W3 MCP tools:
//  1. kspcam_vms_uplink_status (read-only identity, pubkey fingerprint, active sessions; ZERO pairing token echo/mint!)
//  2. kspcam_talk_broadcast_tone (pure-Go deterrence alert tone broadcast)
func (m *Server) registerW3Tools() {
	if m == nil || m.registry == nil {
		return
	}

	// Tool 1: Read-only Hardware-Locked VMS Uplink Status (Zero-Trust: NEVER mints/echoes tokens!)
	m.registry.Register(
		Tool{
			Name:        "kspcam_vms_uplink_status",
			Description: "Inspect read-only status of the Hardware-Locked KSP VMS Uplink feeder (box_id, machine_id, Ed25519 public key fingerprint, active VMS session count, capabilities). Never mints or exposes pairing tokens or session tokens.",
			InputSchema: ToolInputSchema{
				Type:       "object",
				Properties: map[string]any{},
			},
		},
		func(_ context.Context, _ json.RawMessage) (ToolResult, error) {
			snap := m.vmsUplinkStatus()
			return NewJSONResult(snap)
		},
	)

	// Tool 2: Pure-Go Multi-Camera Deterrence Alert Tone Broadcast
	m.registry.Register(
		Tool{
			Name:        "kspcam_talk_broadcast_tone",
			Description: "Broadcast a pure-Go deterrence alert tone (default 587 Hz, 1500ms) over 2-way audio (ONVIF RTSP Backchannel / Hikvision ISAPI / Dahua DVRIP / XMeye OPTalk) to one or more configured cameras concurrently.",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]any{
					"device_id": map[string]any{
						"type":        "string",
						"description": "Single camera ID from inventory (optional if device_ids is provided).",
					},
					"device_ids": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "List of camera IDs to broadcast to concurrently (bounded by talk.max_broadcast_targets, default 16).",
					},
					"channel": map[string]any{
						"type":        "integer",
						"description": "0-based camera channel (default: 0).",
					},
					"freq_hz": map[string]any{
						"type":        "number",
						"description": "Alert tone frequency in Hz (200-3400, default: 587).",
					},
					"duration_ms": map[string]any{
						"type":        "integer",
						"description": "Alert tone duration in milliseconds (100-15000, default: 1500).",
					},
					"transport": map[string]any{
						"type":        "string",
						"description": "Optional explicit transport override: rtsp_backchannel, hik_isapi, dahua_dvrip, or xmeye_optalk.",
					},
				},
			},
		},
		func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
			var params struct {
				DeviceID   string   `json:"device_id"`
				DeviceIDs  []string `json:"device_ids"`
				Channel    int      `json:"channel"`
				FreqHz     float64  `json:"freq_hz"`
				DurationMs int      `json:"duration_ms"`
				Transport  string   `json:"transport"`
			}
			if len(args) > 0 {
				if err := json.Unmarshal(args, &params); err != nil {
					return NewErrorResult("invalid arguments: " + err.Error()), nil
				}
			}

			ids := append([]string(nil), params.DeviceIDs...)
			if strings.TrimSpace(params.DeviceID) != "" {
				ids = append(ids, strings.TrimSpace(params.DeviceID))
			}
			if len(ids) == 0 {
				return NewErrorResult("device_id or device_ids is required"), nil
			}
			if m.inv == nil {
				return NewErrorResult("camera inventory unavailable"), nil
			}

			seen := make(map[string]struct{}, len(ids))
			var devices []config.Device
			var missing []string
			for _, raw := range ids {
				id := strings.TrimSpace(raw)
				if id == "" {
					continue
				}
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
				d, ok := m.inv.Get(id)
				if !ok {
					missing = append(missing, id)
					continue
				}
				devices = append(devices, d)
			}
			if len(devices) == 0 {
				return NewErrorResult(fmt.Sprintf("device(s) not found: %s", strings.Join(missing, ", "))), nil
			}

			maxTargets := talk.DefaultMaxBroadcastTargets
			if m.cfg != nil {
				maxTargets = talk.ClampMaxTargets(m.cfg.Talk.MaxBroadcastTargets)
			}
			if len(devices) > maxTargets {
				return NewErrorResult(fmt.Sprintf("too many broadcast targets (%d > max %d)", len(devices), maxTargets)), nil
			}

			freqHz, durMs, _ := talk.ClampToneParams(params.FreqHz, params.DurationMs, talk.DefaultSampleRate)
			callCtx, cancel := context.WithTimeout(ctx, time.Duration(durMs)*time.Millisecond+15*time.Second)
			defer cancel()

			openOpts := talk.OpenOptions{
				Channel:            params.Channel,
				PreferredTransport: talk.TransportKind(strings.TrimSpace(params.Transport)),
				Timeout:            8 * time.Second,
			}
			results, err := talk.BroadcastTone(callCtx, devices, openOpts, freqHz, durMs, maxTargets, w3MCPTalkToneFrameInterval, w3MCPTalkOpener)
			for _, mid := range missing {
				results = append(results, talk.TargetStatus{ID: mid, OK: false, Error: "device not found"})
			}
			if err != nil && !errors.Is(err, talk.ErrNoActiveTargets) {
				return NewErrorResult(err.Error()), nil
			}
			return NewJSONResult(map[string]any{
				"ok":          err == nil,
				"freq_hz":     freqHz,
				"duration_ms": durMs,
				"results":     results,
			})
		},
	)
}
