package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

const (
	ResourceURIStatus        = "kspcam://status"
	ResourceURICameras       = "kspcam://cameras"
	ResourceURIEventsRecent  = "kspcam://events/recent"
	ResourceURIHealthSummary = "kspcam://health/summary"
)

// listResources returns the 4 read-only MCP resources exposed by kspcam.
func (s *Server) listResources() []Resource {
	return []Resource{
		{
			URI:         ResourceURIStatus,
			Name:        "kspcam Status",
			Description: "Live kspcam appliance status including MCP protocol versions, camera totals, EventBus, EventStore, MQTT Relay, Telegram bot, and HA discovery state (zero secrets).",
			MIMEType:    "application/json",
		},
		{
			URI:         ResourceURICameras,
			Name:        "Camera Inventory",
			Description: "Sanitized list of all IP cameras and NVRs in inventory (strictly zero passwords or credentials).",
			MIMEType:    "application/json",
		},
		{
			URI:         ResourceURIEventsRecent,
			Name:        "Recent Security Events",
			Description: "Up to 50 most recent persisted security and AI events from EventStore (falling back to live EventBus buffer).",
			MIMEType:    "application/json",
		},
		{
			URI:         ResourceURIHealthSummary,
			Name:        "Fleet Health Summary",
			Description: "Aggregated health overview across camera inventory, EventBus collectors, MQTT Relay brokers, and SQLite EventStore.",
			MIMEType:    "application/json",
		},
	}
}

// readResource resolves one MCP resource URI into a JSON ResourceReadResult.
func (s *Server) readResource(ctx context.Context, uri string) (ResourceReadResult, *JSONRPCError) {
	u := strings.TrimSpace(uri)
	if u == "" {
		return ResourceReadResult{}, NewJSONRPCError(CodeInvalidParams, "resource uri is required", nil)
	}

	var payload any
	switch u {
	case ResourceURIStatus:
		payload = s.buildStatusResource(ctx)
	case ResourceURICameras, "kspcam://cameras/inventory":
		payload = s.buildCamerasResource()
		u = ResourceURICameras
	case ResourceURIEventsRecent:
		payload = s.buildRecentEventsResource(ctx)
	case ResourceURIHealthSummary:
		payload = s.buildHealthSummaryResource(ctx)
	default:
		return ResourceReadResult{}, NewJSONRPCError(CodeInvalidParams, fmt.Sprintf("unknown resource URI %q", uri), nil)
	}

	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return ResourceReadResult{}, NewJSONRPCError(CodeInternalError, "marshal resource payload: "+err.Error(), nil)
	}
	return ResourceReadResult{
		Contents: []ResourceContent{
			{
				URI:      u,
				MIMEType: "application/json",
				Text:     string(b),
			},
		},
	}, nil
}

func (s *Server) buildStatusResource(ctx context.Context) map[string]any {
	devices := s.safeDeviceList()
	vendorCounts := make(map[string]int)
	nvrCount := 0
	for _, d := range devices {
		v := string(d.Vendor)
		if v == "" {
			v = "unknown"
		}
		vendorCounts[v]++
		if d.IsNVR {
			nvrCount++
		}
	}

	out := map[string]any{
		"server":            "kspcam",
		"protocol_versions": SupportedProtocolVersions(),
		"timestamp":         time.Now().UTC().Format(time.RFC3339),
		"cameras_total":     len(devices),
		"nvrs_total":        nvrCount,
		"vendors":           vendorCounts,
		"mcp_enabled":       s.cfg != nil && s.cfg.MCP.Enabled,
		"event_store": map[string]any{
			"enabled": s.EventStore() != nil,
		},
	}

	if bus := s.EventBus(); bus != nil {
		st := bus.Status()
		collConn := 0
		for _, c := range st.Collectors {
			if c.Connected {
				collConn++
			}
		}
		out["event_bus"] = map[string]any{
			"enabled":              st.Enabled,
			"box_id":               st.BoxID,
			"total_events":         st.TotalEvents,
			"retained_events":      st.RetainedCount,
			"collectors_total":     len(st.Collectors),
			"collectors_connected": collConn,
		}
	}

	if rel := s.MQTTRelay(); rel != nil {
		conn, tot := rel.ConnectedCount()
		out["mqtt_relay"] = map[string]any{
			"has_active_profiles": tot > 0,
			"connected":           conn,
			"total":               tot,
		}
	}

	out["telegram_bot"] = s.buildTelegramBotStatus()
	out["ha_discovery"] = s.buildHADiscoveryStatus()

	if st := s.EventStore(); st != nil {
		if res, err := st.SearchEvents(ctx, eventstore.SearchQuery{Limit: 1}); err == nil {
			out["event_store"] = map[string]any{
				"enabled":      true,
				"total_events": res.Total,
			}
		}
	}
	return out
}

type sanitizedCameraItem struct {
	ID          string   `json:"id"`
	Name        string   `json:"name,omitempty"`
	Vendor      string   `json:"vendor"`
	Host        string   `json:"host"`
	Port        int      `json:"port,omitempty"`
	Model       string   `json:"model,omitempty"`
	ChannelName string   `json:"channel_name,omitempty"`
	IsNVR       bool     `json:"is_nvr,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	NVRID       string   `json:"nvr_id,omitempty"`
	NVRChannel  int      `json:"nvr_channel,omitempty"`
}

func (s *Server) buildCamerasResource() map[string]any {
	devices := s.safeDeviceList()
	items := make([]sanitizedCameraItem, 0, len(devices))
	for _, d := range devices {
		items = append(items, sanitizedCameraItem{
			ID:          d.ID,
			Name:        d.Name,
			Vendor:      string(d.Vendor),
			Host:        d.Host,
			Port:        d.Port,
			Model:       d.Model,
			ChannelName: d.ChannelName,
			IsNVR:       d.IsNVR,
			Tags:        append([]string(nil), d.Tags...),
			NVRID:       d.NVRID,
			NVRChannel:  d.NVRChannel,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return map[string]any{
		"total":   len(items),
		"cameras": items,
	}
}

func (s *Server) buildRecentEventsResource(ctx context.Context) map[string]any {
	if st := s.EventStore(); st != nil {
		res, err := st.SearchEvents(ctx, eventstore.SearchQuery{Limit: 50})
		if err == nil {
			return map[string]any{
				"source": "event_store",
				"total":  res.Total,
				"items":  res.Items,
			}
		}
	}
	if bus := s.EventBus(); bus != nil {
		recent := bus.ListEvents("", "", 50)
		return map[string]any{
			"source": "event_bus",
			"total":  len(recent),
			"items":  recent,
		}
	}
	return map[string]any{
		"source": "none",
		"total":  0,
		"items":  []any{},
	}
}

func (s *Server) buildHealthSummaryResource(ctx context.Context) map[string]any {
	devices := s.safeDeviceList()
	nvrCount := 0
	for _, d := range devices {
		if d.IsNVR {
			nvrCount++
		}
	}

	summary := map[string]any{
		"timestamp":        time.Now().UTC().Format(time.RFC3339),
		"cameras_total":    len(devices),
		"nvrs_total":       nvrCount,
		"event_store_open": s.EventStore() != nil,
		"status":           "healthy",
	}

	var issues []string

	if bus := s.EventBus(); bus != nil {
		st := bus.Status()
		collConn := 0
		for _, c := range st.Collectors {
			if c.Connected {
				collConn++
			}
		}
		collTot := len(st.Collectors)
		summary["event_bus"] = map[string]any{
			"enabled":              st.Enabled,
			"collectors_connected": collConn,
			"collectors_total":     collTot,
			"total_events":         st.TotalEvents,
		}
		if collTot > 0 && collConn < collTot {
			issues = append(issues, fmt.Sprintf("%d/%d event collectors disconnected", collTot-collConn, collTot))
		}
	}

	if rel := s.MQTTRelay(); rel != nil {
		conn, tot := rel.ConnectedCount()
		summary["mqtt_relay"] = map[string]any{
			"connected": conn,
			"total":     tot,
		}
		if tot > 0 && conn < tot {
			issues = append(issues, fmt.Sprintf("%d/%d MQTT relay profiles disconnected", tot-conn, tot))
		}
	}

	if st := s.EventStore(); st != nil {
		since := time.Now().Add(-24 * time.Hour).Unix()
		if evRes, err := st.SearchEvents(ctx, eventstore.SearchQuery{FromUnix: since, Limit: 1}); err == nil {
			summary["events_last_24h"] = evRes.Total
		}
		if offlineRes, err := st.SearchEvents(ctx, eventstore.SearchQuery{EventType: "camera_offline", FromUnix: since, Limit: 1}); err == nil {
			summary["camera_offline_events_24h"] = offlineRes.Total
			if offlineRes.Total > 0 {
				issues = append(issues, fmt.Sprintf("%d camera_offline events in the last 24h", offlineRes.Total))
			}
		}
		if auditTotal, _, err := st.QueryAuditLogs(ctx, eventstore.AuditQuery{FromUnix: since, Limit: 1}); err == nil {
			summary["audit_entries_24h"] = auditTotal
		}
	}

	if fn := s.healthSummaryProvider(); fn != nil {
		if extra := fn(ctx); len(extra) > 0 {
			summary["runtime"] = extra
		}
	}

	if len(issues) > 0 {
		summary["status"] = "degraded"
		summary["issues"] = issues
	} else {
		summary["issues"] = []string{}
	}
	return summary
}
