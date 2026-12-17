package mcp

import (
	"fmt"
	"strings"
)

const (
	PromptDiagnoseOfflineCamera    = "diagnose_offline_camera"
	PromptInvestigateSecurityEvent = "investigate_security_event"
	PromptAuditRecordingHealth     = "audit_recording_health"
)

// listPrompts returns the 3 operational MCP prompt templates exposed by kspcam.
func (s *Server) listPrompts() []Prompt {
	return []Prompt{
		{
			Name:        PromptDiagnoseOfflineCamera,
			Description: "Step-by-step workflow to diagnose why an IP camera or NVR channel went offline and verify network, credentials, and event history.",
			Arguments: []PromptArgument{
				{
					Name:        "device_id",
					Description: "Target camera or NVR ID from kspcam://cameras.",
					Required:    true,
				},
				{
					Name:        "window_hours",
					Description: "Lookback window in hours for offline/network events (default 24).",
					Required:    false,
				},
			},
		},
		{
			Name:        PromptInvestigateSecurityEvent,
			Description: "Investigate a security or AI alert using Vietnamese FTS5 search, live snapshots, recordings, and operator feedback labeling.",
			Arguments: []PromptArgument{
				{
					Name:        "query",
					Description: "Vietnamese or ASCII search query (accent-insensitive, đ→d).",
					Required:    false,
				},
				{
					Name:        "device_id",
					Description: "Optional camera device ID filter.",
					Required:    false,
				},
				{
					Name:        "plate",
					Description: "Optional license plate string (e.g. 51A-123.45 or 51A12345).",
					Required:    false,
				},
				{
					Name:        "hours",
					Description: "Lookback window in hours (default 24).",
					Required:    false,
				},
			},
		},
		{
			Name:        PromptAuditRecordingHealth,
			Description: "Audit recording continuity, storage/HDD SMART health, NVR channels, and recent administrative audit logs.",
			Arguments: []PromptArgument{
				{
					Name:        "device_id",
					Description: "Optional camera or NVR ID to focus on (omit to audit the full fleet).",
					Required:    false,
				},
			},
		},
	}
}

// getPrompt validates arguments and renders the requested operational prompt.
func (s *Server) getPrompt(name string, args map[string]string) (PromptGetResult, *JSONRPCError) {
	n := strings.TrimSpace(name)
	if n == "" {
		return PromptGetResult{}, NewJSONRPCError(CodeInvalidParams, "prompt name is required", nil)
	}

	switch n {
	case PromptDiagnoseOfflineCamera:
		deviceID := strings.TrimSpace(args["device_id"])
		if deviceID == "" {
			return PromptGetResult{}, NewJSONRPCError(CodeInvalidParams, "required argument \"device_id\" is missing", nil)
		}
		windowHours := strings.TrimSpace(args["window_hours"])
		if windowHours == "" {
			windowHours = "24"
		}
		text := fmt.Sprintf(
			"Diagnose offline camera %q over the last %s hours:\n"+
				"1. Read resource %s to verify host, port, vendor, and NVR link metadata for %q.\n"+
				"2. Call kspcam_search_events with device_id=%q and event_type=\"camera_offline\" (plus \"net_error\" / \"videoloss\") to inspect outage frequency and timestamps.\n"+
				"3. Call kspcam_probe_camera for %q to test live protocol reachability and authentication.\n"+
				"4. If reachable, call kspcam_get_network and kspcam_get_nvr_health (when NVR-linked) to check IP conflicts, PoE/link instability, or recording gaps.\n"+
				"5. Summarize root cause and safe remediation steps without altering passwords or formatting storage.",
			deviceID, windowHours, ResourceURICameras, deviceID, deviceID, deviceID,
		)
		return PromptGetResult{
			Description: "Structured triage guide for an offline camera or NVR channel.",
			Messages: []PromptMessage{
				{
					Role: "user",
					Content: ContentItem{
						Type: "text",
						Text: text,
					},
				},
			},
		}, nil

	case PromptInvestigateSecurityEvent:
		query := strings.TrimSpace(args["query"])
		deviceID := strings.TrimSpace(args["device_id"])
		plate := strings.TrimSpace(args["plate"])
		hours := strings.TrimSpace(args["hours"])
		if hours == "" {
			hours = "24"
		}
		var filters []string
		if query != "" {
			filters = append(filters, fmt.Sprintf("query=%q", query))
		}
		if deviceID != "" {
			filters = append(filters, fmt.Sprintf("device_id=%q", deviceID))
		}
		if plate != "" {
			filters = append(filters, fmt.Sprintf("plate=%q", plate))
		}
		filterSummary := "all recent alerts"
		if len(filters) > 0 {
			filterSummary = strings.Join(filters, ", ")
		}
		text := fmt.Sprintf(
			"Investigate security events (%s) over the last %s hours:\n"+
				"1. Call kspcam_search_events (accent-insensitive Vietnamese FTS5 supporting đ→d) with the matching filters, or read %s.\n"+
				"2. For the highest-priority hits, inspect timestamps, camera ID, channel, license plate, and confidence.\n"+
				"3. Call kspcam_get_snapshot and kspcam_get_recordings around each event timestamp to verify visual evidence.\n"+
				"4. Present findings chronologically and offer to label confirmed vs false_alarm/family/guest events via kspcam_event_feedback once verified.",
			filterSummary, hours, ResourceURIEventsRecent,
		)
		return PromptGetResult{
			Description: "Security event investigation playbook with FTS5 search and operator feedback.",
			Messages: []PromptMessage{
				{
					Role: "user",
					Content: ContentItem{
						Type: "text",
						Text: text,
					},
				},
			},
		}, nil

	case PromptAuditRecordingHealth:
		deviceID := strings.TrimSpace(args["device_id"])
		scope := "all cameras and NVRs in the fleet"
		if deviceID != "" {
			scope = fmt.Sprintf("device %q", deviceID)
		}
		text := fmt.Sprintf(
			"Audit recording and operational health for %s:\n"+
				"1. Read resources %s and %s to inspect fleet totals, collector connectivity, and recent 24h alerts.\n"+
				"2. Check storage health with kspcam_get_storage, kspcam_get_hdd_smart, and kspcam_get_nvr_health (do NOT format any disk or SD card).\n"+
				"3. Call kspcam_audit_logs to review recent administrative changes, failed actions, or security-sensitive events.\n"+
				"4. Report storage utilization, SMART anomalies, recording gaps, and prioritized preventive actions.",
			scope, ResourceURIHealthSummary, ResourceURIStatus,
		)
		return PromptGetResult{
			Description: "Non-destructive recording, storage SMART, and audit log health check.",
			Messages: []PromptMessage{
				{
					Role: "user",
					Content: ContentItem{
						Type: "text",
						Text: text,
					},
				},
			},
		}, nil

	default:
		return PromptGetResult{}, NewJSONRPCError(CodeInvalidParams, fmt.Sprintf("unknown prompt %q", name), nil)
	}
}
