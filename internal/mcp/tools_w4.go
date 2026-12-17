package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/reports"
)

// TopologyProvider returns the live hierarchical Site -> Box -> NVR -> Camera
// topology snapshot from internal/server without introducing a circular import.
type TopologyProvider func(ctx context.Context) any

var (
	w4StoresMu sync.RWMutex
	w4Stores   = make(map[*Server]*eventstore.Store)

	w4TopoMu sync.RWMutex
	w4Topos  = make(map[*Server]TopologyProvider)
)

// SetW4EventStore binds an open SQLite WAL eventstore.Store for W4 MCP tools
// without requiring structural edits to internal/mcp/server.go.
func (m *Server) SetW4EventStore(st *eventstore.Store) {
	if m == nil {
		return
	}
	w4StoresMu.Lock()
	if st == nil {
		delete(w4Stores, m)
	} else {
		w4Stores[m] = st
	}
	w4StoresMu.Unlock()
}

// SetW4TopologyProvider binds the live server topology builder for kspcam_topology.
func (m *Server) SetW4TopologyProvider(fn TopologyProvider) {
	if m == nil {
		return
	}
	w4TopoMu.Lock()
	if fn == nil {
		delete(w4Topos, m)
	} else {
		w4Topos[m] = fn
	}
	w4TopoMu.Unlock()
}

func (m *Server) withW4EventStore(fn func(st *eventstore.Store) (ToolResult, error)) (ToolResult, error) {
	w4StoresMu.RLock()
	bound := w4Stores[m]
	w4StoresMu.RUnlock()
	if bound != nil {
		return fn(bound)
	}
	// Standalone CLI --mcp fallback: open configured SQLite DB read-only/transiently if present on disk.
	if m.cfg != nil && (m.cfg.EventStore.Enabled || strings.TrimSpace(m.cfg.EventStore.DBPath) != "") {
		dbPath := strings.TrimSpace(m.cfg.EventStore.DBPath)
		if dbPath == "" && strings.TrimSpace(m.cfg.ConfigPath) != "" {
			dbPath = config.DefaultEventDBPath(m.cfg.ConfigPath)
		}
		if dbPath != "" && dbPath != ":memory:" {
			if _, err := os.Stat(dbPath); err == nil {
				st, err := eventstore.Open(dbPath, eventstore.Options{
					RetentionDays: m.cfg.EventStore.RetentionDays,
					MaxEvents:     m.cfg.EventStore.MaxEvents,
					MaxAuditRows:  m.cfg.EventStore.MaxAuditRows,
				})
				if err == nil {
					defer st.Close()
					return fn(st)
				}
			}
		}
	}
	return fn(nil)
}

// RegisterW4Tools is an exported wrapper around registerW4Tools for cross-package wiring & tests.
func (m *Server) RegisterW4Tools() {
	m.registerW4Tools()
}

// registerW4Tools registers the 4 safe read-only W4 MCP tools:
//  1. kspcam_emap_journey
//  2. kspcam_topology
//  3. kspcam_analytics_summary
//  4. kspcam_barrier_list
func (m *Server) registerW4Tools() {
	if m == nil || m.registry == nil {
		return
	}
	r := m.registry

	// 1. kspcam_emap_journey (read-only cross-camera path replay)
	r.Register(
		Tool{
			Name:        "kspcam_emap_journey",
			Description: "Query read-only cross-camera E-Map path replay (#1 -> #2 -> #3 stops) combining LPR license plates, ReID track_id, and pinned camera coordinates.",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]any{
					"plate": map[string]any{
						"type":        "string",
						"description": "License plate to trace across E-Map pinned cameras (e.g. '30A-123.45').",
					},
					"person": map[string]any{
						"type":        "string",
						"description": "Optional person name or ReID track identifier when tracing a person.",
					},
					"track_id": map[string]any{
						"type":        "string",
						"description": "Exact ReID track_id to trace.",
					},
					"event_type": map[string]any{
						"type":        "string",
						"description": "Optional canonical event_type filter (e.g. 'lpr_barrier', 'person').",
					},
					"from_unix": map[string]any{
						"type":        "integer",
						"description": "Optional inclusive window start (Unix seconds).",
					},
					"to_unix": map[string]any{
						"type":        "integer",
						"description": "Optional inclusive window end (Unix seconds).",
					},
					"max_gap_min": map[string]any{
						"type":        "integer",
						"description": "Maximum minutes between stops in the same journey segment (default: 15).",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Max stops to return (default: 200, max: 600).",
					},
				},
			},
		},
		func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
			var params struct {
				Plate     string `json:"plate"`
				Person    string `json:"person"`
				TrackID   string `json:"track_id"`
				EventType string `json:"event_type"`
				FromUnix  int64  `json:"from_unix"`
				ToUnix    int64  `json:"to_unix"`
				MaxGapMin int    `json:"max_gap_min"`
				Limit     int    `json:"limit"`
			}
			if len(args) > 0 {
				if err := json.Unmarshal(args, &params); err != nil {
					return NewErrorResult("invalid arguments: " + err.Error()), nil
				}
			}
			if params.MaxGapMin <= 0 {
				params.MaxGapMin = 15
			}
			return m.withW4EventStore(func(st *eventstore.Store) (ToolResult, error) {
				if st == nil {
					return NewJSONResult(map[string]any{
						"ok":           true,
						"count":        0,
						"stops":        []eventstore.JourneyStop{},
						"path_summary": "",
					})
				}
				jq := eventstore.JourneyQuery{
					Plate:         strings.TrimSpace(params.Plate),
					TrackID:       strings.TrimSpace(params.TrackID),
					EventType:     strings.TrimSpace(params.EventType),
					FromUnix:      params.FromUnix,
					ToUnix:        params.ToUnix,
					MaxGapMinutes: params.MaxGapMin,
					Limit:         params.Limit,
				}
				if jq.TrackID == "" && strings.TrimSpace(params.Person) != "" {
					jq.TrackID = strings.TrimSpace(params.Person)
				}
				stops, err := st.QueryJourney(ctx, jq)
				if err != nil {
					return NewErrorResult("query journey failed: " + err.Error()), nil
				}
				parts := make([]string, 0, len(stops))
				for _, stp := range stops {
					lbl := stp.Label
					if lbl == "" {
						lbl = stp.DeviceID
					}
					parts = append(parts, fmt.Sprintf("#%d %s", stp.Seq, lbl))
				}
				return NewJSONResult(map[string]any{
					"ok":           true,
					"count":        len(stops),
					"max_gap_min":  params.MaxGapMin,
					"stops":        stops,
					"path_summary": strings.Join(parts, " -> "),
				})
			})
		},
	)

	// 2. kspcam_topology (read-only hierarchical Site -> Box -> NVR -> Camera tree)
	r.Register(
		Tool{
			Name:        "kspcam_topology",
			Description: "Inspect the hierarchical Site/Location -> Edge Box -> NVR -> Camera topology tree with LiveHub and AI collector status (strictly password-free).",
			InputSchema: ToolInputSchema{
				Type:       "object",
				Properties: map[string]any{},
			},
		},
		func(ctx context.Context, _ json.RawMessage) (ToolResult, error) {
			w4TopoMu.RLock()
			provider := w4Topos[m]
			w4TopoMu.RUnlock()
			if provider != nil {
				return NewJSONResult(provider(ctx))
			}
			return NewJSONResult(m.buildFallbackTopology())
		},
	)

	// 3. kspcam_analytics_summary (read-only 24h analytics + optional 16x9 heatmap)
	r.Register(
		Tool{
			Name:        "kspcam_analytics_summary",
			Description: "Compute read-only 24-hour security analytics summary: hourly event buckets, AI verification accuracy from feedback, Tripwire IN/OUT totals, and optional 16x9 spatial heatmap.",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]any{
					"device_id": map[string]any{
						"type":        "string",
						"description": "Optional camera/device ID filter.",
					},
					"hours": map[string]any{
						"type":        "integer",
						"description": "Rolling lookback hours when from_unix/to_unix are omitted (default: 24, max: 720).",
					},
					"from_unix": map[string]any{
						"type":        "integer",
						"description": "Optional inclusive window start (Unix seconds).",
					},
					"to_unix": map[string]any{
						"type":        "integer",
						"description": "Optional inclusive window end (Unix seconds).",
					},
					"include_heatmap": map[string]any{
						"type":        "boolean",
						"description": "When true, also returns the 16x9 (144-cell) spatial activity heatmap.",
					},
					"channel": map[string]any{
						"type":        "integer",
						"description": "Optional channel filter for heatmap (-1 aggregates all channels).",
					},
				},
			},
		},
		func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
			var params struct {
				DeviceID       string `json:"device_id"`
				Hours          int    `json:"hours"`
				FromUnix       int64  `json:"from_unix"`
				ToUnix         int64  `json:"to_unix"`
				IncludeHeatmap bool   `json:"include_heatmap"`
				Channel        *int   `json:"channel"`
			}
			if len(args) > 0 {
				if err := json.Unmarshal(args, &params); err != nil {
					return NewErrorResult("invalid arguments: " + err.Error()), nil
				}
			}
			fromUnix, toUnix := params.FromUnix, params.ToUnix
			if fromUnix <= 0 && toUnix <= 0 && params.Hours > 0 {
				h := params.Hours
				if h > 720 {
					h = 720
				}
				toUnix = time.Now().UTC().Unix()
				fromUnix = toUnix - int64(h)*3600 + 1
			}
			return m.withW4EventStore(func(st *eventstore.Store) (ToolResult, error) {
				sum, err := reports.ComputeSummary(ctx, st, reports.SummaryQuery{
					DeviceID: strings.TrimSpace(params.DeviceID),
					FromUnix: fromUnix,
					ToUnix:   toUnix,
				})
				if err != nil {
					return NewErrorResult("compute analytics summary failed: " + err.Error()), nil
				}
				out := map[string]any{
					"ok":      true,
					"summary": sum,
				}
				if params.IncludeHeatmap {
					ch := -1
					if params.Channel != nil {
						ch = *params.Channel
					}
					if hm, hmErr := reports.ComputeHeatmap(ctx, st, strings.TrimSpace(params.DeviceID), ch, sum.FromUnix, sum.ToUnix); hmErr == nil {
						out["heatmap"] = hm
					}
				}
				return NewJSONResult(out)
			})
		},
	)

	// 4. kspcam_barrier_list (read-only canonical snake_case barrier plates list)
	r.Register(
		Tool{
			Name:        "kspcam_barrier_list",
			Description: "List LPR barrier whitelist, blacklist, and VIP plates in canonical snake_case format aligned with inut-ai-edge.",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]any{
					"list_type": map[string]any{
						"type":        "string",
						"description": "Optional filter: 'whitelist', 'blacklist', or 'vip'. Omit to list all.",
						"enum":        []string{"whitelist", "blacklist", "vip"},
					},
					"query": map[string]any{
						"type":        "string",
						"description": "Optional plate or owner substring filter.",
					},
				},
			},
		},
		func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
			var params struct {
				ListType string `json:"list_type"`
				Query    string `json:"query"`
			}
			if len(args) > 0 {
				if err := json.Unmarshal(args, &params); err != nil {
					return NewErrorResult("invalid arguments: " + err.Error()), nil
				}
			}
			lt := strings.ToLower(strings.TrimSpace(params.ListType))
			if lt != "" && !eventstore.ValidBarrierListType(lt) {
				return NewErrorResult("list_type must be whitelist, blacklist, or vip"), nil
			}
			return m.withW4EventStore(func(st *eventstore.Store) (ToolResult, error) {
				if st == nil {
					return NewJSONResult(map[string]any{
						"ok":     true,
						"total":  0,
						"plates": []eventstore.BarrierPlate{},
					})
				}
				plates, err := st.ListPlates(ctx, lt)
				if err != nil {
					return NewErrorResult("list barrier plates failed: " + err.Error()), nil
				}
				if q := strings.TrimSpace(params.Query); q != "" {
					normQ := eventstore.NormalizePlate(q)
					foldQ := eventstore.FoldVietnamese(q)
					filtered := make([]eventstore.BarrierPlate, 0, len(plates))
					for _, p := range plates {
						if (normQ != "" && strings.Contains(p.PlateNorm, normQ)) ||
							strings.Contains(eventstore.FoldVietnamese(p.OwnerName), foldQ) ||
							strings.Contains(eventstore.FoldVietnamese(p.Note), foldQ) {
							filtered = append(filtered, p)
						}
					}
					plates = filtered
				}
				return NewJSONResult(map[string]any{
					"ok":     true,
					"total":  len(plates),
					"plates": plates,
				})
			})
		},
	)
}

func (m *Server) buildFallbackTopology() map[string]any {
	boxID := "kspcam-box"
	if m.cfg != nil {
		if strings.TrimSpace(m.cfg.VMSUplink.BoxID) != "" {
			boxID = strings.TrimSpace(m.cfg.VMSUplink.BoxID)
		} else if strings.TrimSpace(m.cfg.Events.BoxID) != "" {
			boxID = strings.TrimSpace(m.cfg.Events.BoxID)
		}
	}
	var devs []config.Device
	if m.inv != nil {
		devs = m.inv.List()
	}
	nvrs := make([]map[string]any, 0)
	direct := make([]map[string]any, 0)
	for _, d := range devs {
		item := map[string]any{
			"id":          d.ID,
			"name":        d.Name,
			"vendor":      string(d.Vendor),
			"host":        d.Host,
			"port":        d.Port,
			"is_nvr":      d.IsNVR,
			"nvr_id":      d.NVRID,
			"nvr_channel": d.NVRChannel,
			"tags":        d.Tags,
		}
		if d.IsNVR {
			nvrs = append(nvrs, item)
		} else {
			direct = append(direct, item)
		}
	}
	sort.Slice(nvrs, func(i, j int) bool { return nvrs[i]["id"].(string) < nvrs[j]["id"].(string) })
	sort.Slice(direct, func(i, j int) bool { return direct[i]["id"].(string) < direct[j]["id"].(string) })

	return map[string]any{
		"ok":            true,
		"box_id":        boxID,
		"generated_at":  time.Now().UTC().Format(time.RFC3339),
		"total_devices": len(devs),
		"total_nvrs":    len(nvrs),
		"total_cameras": len(direct),
		"tree": []map[string]any{
			{
				"site": "Default Site",
				"boxes": []map[string]any{
					{
						"box_id":         boxID,
						"nvrs":           nvrs,
						"direct_cameras": direct,
					},
				},
			},
		},
	}
}
