package bidahub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultARLocalURL = "http://127.0.0.1:2095"
	mcpDefaultLimit   = 30
	mcpMaxLimit       = 250
)

// MCPToolAnnotations provides explicit MCP safety & behavior hints.
// IMPORTANT: Do NOT add `omitempty` to boolean fields; omitting `false` causes
// MCP clients (such as Gemini) to fall back to protocol defaults
// (`destructiveHint: true`, `openWorldHint: true`).
type MCPToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"readOnlyHint"`
	DestructiveHint bool   `json:"destructiveHint"`
	IdempotentHint  bool   `json:"idempotentHint"`
	OpenWorldHint   bool   `json:"openWorldHint"`
}

// MCPToolDefinition describes an MCP tool exposed by inut-bida-hub.
type MCPToolDefinition struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Mutating    bool               `json:"-"`
	Annotations MCPToolAnnotations `json:"annotations"`
	InputSchema map[string]any     `json:"inputSchema"`
}

// MCPToolSummary is a UI-friendly summary returned by GET /fleet/api/mcp/keys.
type MCPToolSummary struct {
	Name        string             `json:"name"`
	Title       string             `json:"title"`
	Description string             `json:"description"`
	Mutating    bool               `json:"mutating"`
	Annotations MCPToolAnnotations `json:"annotations"`
}

type mcpToolHandler func(ctx context.Context, reg *MCPToolRegistry, args map[string]any, rawArgs string) (any, string, error)

type registeredMCPTool struct {
	def     MCPToolDefinition
	handler mcpToolHandler
}

// MCPToolRegistry owns all 12 Bida Hub MCP tools and enforces zero-shell & read-only rules.
type MCPToolRegistry struct {
	hub            *Server
	order          []string
	tools          map[string]registeredMCPTool
	arLocalBaseURL string
}

var (
	reBoxShorthandDot   = regexp.MustCompile(`^(\d{1,3})\.(\d{1,3})$`)
	reBoxShorthandUnder = regexp.MustCompile(`^(\d{1,3})_(\d{1,3})$`)
	reBoxVPNIP          = regexp.MustCompile(`^77\.88\.(\d{1,3})\.(\d{1,3})$`)

	reSecretINI = regexp.MustCompile(`(?im)^(\s*(?:token|meta_token|metadatas\.token|auth\.token|password|pass|user_pass|privilege_token|secret_key|sk|api_key|shinobi_api_key|dl_hmac_key|box_secret)\s*[:=]\s*)(.+?)\s*$`)
	reURLPass   = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://[^:/@\s]+:)([^@\s]+)(@)`)
	reVNPhone0  = regexp.MustCompile(`(?:\b0[35789]\d{8}\b|\+84\d{9}\b|\b84[35789]\d{8}\b)`)
	reEmailPII  = regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}\b`)
)

var allowedEdgeReadonlyPaths = map[string]bool{
	"/healthz":              true,
	"/api/cameras":          true,
	"/api/shinobi/status":   true,
	"/api/shinobi/monitors": true,
	"/api/anti-a":           true,
	"/api/nvr/health":       true,
}

var sensitiveMapKeys = map[string]bool{
	"token":           true,
	"meta_token":      true,
	"metadatas.token": true,
	"auth.token":      true,
	"password":        true,
	"pass":            true,
	"user_pass":       true,
	"privilege_token": true,
	"secret_key":      true,
	"sk":              true,
	"shinobi_api_key": true,
	"api_key":         true,
	"dl_hmac_key":     true,
	"box_secret":      true,
	"admin_token":     true,
	"admin_pass":      true,
	"mqtt_pass":       true,
	"smtp_api_key":    true,
	"staff_secret":    true,
	"secret":          true,
}

var piiMapKeys = map[string]bool{
	"phone":            true,
	"mobile":           true,
	"sdt":              true,
	"email":            true,
	"customer_name":    true,
	"buyer_name":       true,
	"recipient_name":   true,
	"recipient_phone":  true,
	"shipping_address": true,
	"address_detail":   true,
	"zalo_phone":       true,
	"zalo":             true,
}

// NewMCPToolRegistry registers the full 12-tool Bida Hub catalog (and its 2-tool compact subset).
func NewMCPToolRegistry(hub *Server) *MCPToolRegistry {
	r := &MCPToolRegistry{
		hub:            hub,
		tools:          make(map[string]registeredMCPTool, 12),
		arLocalBaseURL: defaultARLocalURL,
	}
	r.registerAllTools()
	return r
}

func (r *MCPToolRegistry) add(def MCPToolDefinition, fn mcpToolHandler) {
	r.order = append(r.order, def.Name)
	r.tools[def.Name] = registeredMCPTool{def: def, handler: fn}
}

// DefinitionsForMode returns either the 1-2 tool Gemini Compact set or the 11-12 tool Full set.
// Read-only keys never see `bidahub_operate`.
func (r *MCPToolRegistry) DefinitionsForMode(compact bool, readOnly bool) []MCPToolDefinition {
	if compact {
		names := []string{"bidahub_snapshot"}
		if !readOnly {
			names = append(names, "bidahub_operate")
		}
		out := make([]MCPToolDefinition, 0, len(names))
		for _, name := range names {
			if item, ok := r.tools[name]; ok {
				out = append(out, item.def)
			}
		}
		return out
	}

	out := make([]MCPToolDefinition, 0, len(r.order))
	for _, name := range r.order {
		item := r.tools[name]
		if readOnly && item.def.Mutating {
			continue
		}
		out = append(out, item.def)
	}
	return out
}

// Summaries returns UI metadata for GET /fleet/api/mcp/keys.
func (r *MCPToolRegistry) Summaries(compact bool, readOnly bool) []MCPToolSummary {
	defs := r.DefinitionsForMode(compact, readOnly)
	out := make([]MCPToolSummary, 0, len(defs))
	for _, d := range defs {
		out = append(out, MCPToolSummary{
			Name:        d.Name,
			Title:       d.Annotations.Title,
			Description: d.Description,
			Mutating:    d.Mutating,
			Annotations: d.Annotations,
		})
	}
	return out
}

// Call enforces read-only scope, zero-disk-format guard, and dispatches the named MCP tool.
func (r *MCPToolRegistry) Call(ctx context.Context, name string, rawArgs json.RawMessage, readOnly bool) (any, string, error) {
	item, ok := r.tools[name]
	if !ok {
		return nil, "", fmt.Errorf("unknown tool: %s", name)
	}
	if readOnly && item.def.Mutating {
		return nil, name, fmt.Errorf("forbidden: key scope 'read_only' cannot execute mutating tool %q", name)
	}

	rawStr := strings.TrimSpace(string(rawArgs))
	if rawStr != "" && rawStr != "null" {
		if err := ValidateNoDiskFormat(rawStr); err != nil {
			return nil, name, err
		}
	}

	args := map[string]any{}
	if rawStr != "" && rawStr != "null" {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, "", fmt.Errorf("invalid arguments JSON: %w", err)
		}
	}

	return item.handler(ctx, r, args, rawStr)
}

func schemaObj(props map[string]any, required []string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	out := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func (r *MCPToolRegistry) registerAllTools() {
	roAnn := func(title string) MCPToolAnnotations {
		return MCPToolAnnotations{
			Title:           title,
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		}
	}

	// 1. bidahub_snapshot (Compact + Full)
	r.add(MCPToolDefinition{
		Name:        "bidahub_snapshot",
		Description: "Read-only fleet snapshot across KPI, clubs, edge boxes (supports shorthand like '204.38'), cameras, 8-step hardening & 17-rule RedBida audits, usage analytics, AI events, and AR BXH / Pro-Shop analytics. All secrets and PII are redacted.",
		Mutating:    false,
		Annotations: roAnn("Bida Hub Fleet Snapshot"),
		InputSchema: schemaObj(map[string]any{
			"sections": map[string]any{
				"type":        "array",
				"description": "Sections to include (default ['kpi','clubs','boxes'], or ['kpi','box_detail','cameras','audit'] when box_id is set).",
				"items": map[string]any{
					"type": "string",
					"enum": []string{"kpi", "clubs", "boxes", "box_detail", "cameras", "audit", "analytics", "ai_events", "ar_bxh"},
				},
			},
			"query":          map[string]any{"type": "string", "description": "Substring filter on box/club/camera ID, name, VPN IP, domain, vendor, or ggcode."},
			"club_id":        map[string]any{"type": "string", "description": "Filter by exact club ID."},
			"box_id":         map[string]any{"type": "string", "description": "Box ID or shorthand (e.g. 'inut_204_38', '204.38', '77.88.204.38')."},
			"branding":       map[string]any{"type": "string", "enum": []string{"all", "billiards", "pickleball"}, "description": "Filter by sport/branding."},
			"sport":          map[string]any{"type": "string", "enum": []string{"all", "billiards", "pickleball"}, "description": "Alias for branding."},
			"status":         map[string]any{"type": "string", "enum": []string{"all", "online", "offline", "issues"}, "description": "Filter boxes by health/online status."},
			"range":          map[string]any{"type": "string", "enum": []string{"24h", "7d", "30d", "90d"}, "description": "Time range for analytics and AR sections."},
			"limit":          map[string]any{"type": "integer", "description": "Max items per list (default 30, max 250)."},
			"include_qr_svg": map[string]any{"type": "boolean", "description": "Include raw QR SVG strings in box_detail handover pack (default false)."},
		}, nil),
	}, func(ctx context.Context, reg *MCPToolRegistry, args map[string]any, _ string) (any, string, error) {
		res, target, err := reg.execSnapshot(ctx, args)
		return res, target, err
	})

	// 2. bidahub_fleet_overview (Full)
	r.add(MCPToolDefinition{
		Name:        "bidahub_fleet_overview",
		Description: "Read-only KPI summary, clubs, and edge boxes overview (secrets redacted).",
		Mutating:    false,
		Annotations: roAnn("Fleet Overview"),
		InputSchema: schemaObj(map[string]any{
			"query":    map[string]any{"type": "string"},
			"club_id":  map[string]any{"type": "string"},
			"branding": map[string]any{"type": "string", "enum": []string{"all", "billiards", "pickleball"}},
			"status":   map[string]any{"type": "string", "enum": []string{"all", "online", "offline", "issues"}},
			"limit":    map[string]any{"type": "integer"},
		}, nil),
	}, func(ctx context.Context, reg *MCPToolRegistry, args map[string]any, _ string) (any, string, error) {
		clone := copyArgsWithSections(args, []string{"kpi", "clubs", "boxes"})
		return reg.execSnapshot(ctx, clone)
	})

	// 3. bidahub_box_inspect (Full)
	r.add(MCPToolDefinition{
		Name:        "bidahub_box_inspect",
		Description: "Inspect a single edge box (accepts 'inut_204_38', '204.38', or '77.88.204.38') with cameras, hardening report, RedBida report, handover URLs, and secret-free :2023 Virtual IP Live/Cut, ?nvr, rescue links, auto_takeover_vip, and per-camera URLs (nvr_links; secrets redacted).",
		Mutating:    false,
		Annotations: roAnn("Inspect Edge Box"),
		InputSchema: schemaObj(map[string]any{
			"box_id":         map[string]any{"type": "string", "description": "Box ID or shorthand (e.g. '204.38', '77.88.204.38', 'inut_204_38')."},
			"include_qr_svg": map[string]any{"type": "boolean"},
		}, []string{"box_id"}),
	}, func(ctx context.Context, reg *MCPToolRegistry, args map[string]any, _ string) (any, string, error) {
		boxID := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
		if boxID == "" {
			return nil, "", errors.New("box_id is required")
		}
		box, ok := reg.resolveBox(boxID)
		if !ok {
			return nil, boxID, fmt.Errorf("box %q not found", boxID)
		}
		res, err := reg.buildBoxDetailSection(box, mcpBoolArg(args, "include_qr_svg", false))
		return res, box.ID, err
	})

	// 4. bidahub_cameras_list (Full)
	r.add(MCPToolDefinition{
		Name:        "bidahub_cameras_list",
		Description: "List fleet IP cameras & NVR channels with codec, resolution, FPS, bitrate, and double-streaming audit.",
		Mutating:    false,
		Annotations: roAnn("List Fleet Cameras"),
		InputSchema: schemaObj(map[string]any{
			"box_id":   map[string]any{"type": "string"},
			"club_id":  map[string]any{"type": "string"},
			"vendor":   map[string]any{"type": "string"},
			"query":    map[string]any{"type": "string"},
			"branding": map[string]any{"type": "string", "enum": []string{"all", "billiards", "pickleball"}},
			"limit":    map[string]any{"type": "integer"},
		}, nil),
	}, func(_ context.Context, reg *MCPToolRegistry, args map[string]any, _ string) (any, string, error) {
		return reg.buildCamerasSection(args)
	})

	// 5. bidahub_hardening_audit (Full)
	r.add(MCPToolDefinition{
		Name:        "bidahub_hardening_audit",
		Description: "Read-only 8-Step Golden Hardening SOP audit for a box or the filtered fleet.",
		Mutating:    false,
		Annotations: roAnn("Golden Hardening Audit"),
		InputSchema: schemaObj(map[string]any{
			"box_id":   map[string]any{"type": "string"},
			"club_id":  map[string]any{"type": "string"},
			"branding": map[string]any{"type": "string", "enum": []string{"all", "billiards", "pickleball"}},
			"status":   map[string]any{"type": "string", "enum": []string{"all", "online", "offline", "issues"}},
			"query":    map[string]any{"type": "string"},
			"limit":    map[string]any{"type": "integer"},
		}, nil),
	}, func(_ context.Context, reg *MCPToolRegistry, args map[string]any, _ string) (any, string, error) {
		return reg.execHardeningAudit(args)
	})

	// 6. bidahub_redbida_audit (Full)
	r.add(MCPToolDefinition{
		Name:        "bidahub_redbida_audit",
		Description: "Read-only 17-Rule RedBida OTA-MQTT and FRPC subdomain conflict audit (all tokens/passwords masked).",
		Mutating:    false,
		Annotations: roAnn("RedBida & FRPC Audit"),
		InputSchema: schemaObj(map[string]any{
			"box_id":   map[string]any{"type": "string"},
			"club_id":  map[string]any{"type": "string"},
			"branding": map[string]any{"type": "string", "enum": []string{"all", "billiards", "pickleball"}},
			"status":   map[string]any{"type": "string", "enum": []string{"all", "online", "offline", "issues"}},
			"query":    map[string]any{"type": "string"},
			"limit":    map[string]any{"type": "integer"},
		}, nil),
	}, func(_ context.Context, reg *MCPToolRegistry, args map[string]any, _ string) (any, string, error) {
		return reg.execRedBidaAudit(args)
	})

	// 7. bidahub_usage_analytics (Full)
	r.add(MCPToolDefinition{
		Name:        "bidahub_usage_analytics",
		Description: "Read-only fleet usage analytics overview (QR views, HLS live, VOD, clips, AI studio) and GA4 realtime viewer counts.",
		Mutating:    false,
		Annotations: roAnn("Fleet Usage Analytics"),
		InputSchema: schemaObj(map[string]any{
			"range":    map[string]any{"type": "string", "enum": []string{"24h", "7d", "30d", "90d"}},
			"club_id":  map[string]any{"type": "string"},
			"box_id":   map[string]any{"type": "string"},
			"branding": map[string]any{"type": "string", "enum": []string{"all", "billiards", "pickleball"}},
			"sport":    map[string]any{"type": "string", "enum": []string{"all", "billiards", "pickleball"}},
		}, nil),
	}, func(_ context.Context, reg *MCPToolRegistry, args map[string]any, _ string) (any, string, error) {
		return reg.execUsageAnalytics(args)
	})

	// 8. bidahub_ai_events (Full)
	r.add(MCPToolDefinition{
		Name:        "bidahub_ai_events",
		Description: "Read-only AI/alarm event stream and MQTT subscriber status.",
		Mutating:    false,
		Annotations: roAnn("AI & Camera Events"),
		InputSchema: schemaObj(map[string]any{
			"club_id":    map[string]any{"type": "string"},
			"box_id":     map[string]any{"type": "string"},
			"device_id":  map[string]any{"type": "string"},
			"event_type": map[string]any{"type": "string"},
			"limit":      map[string]any{"type": "integer"},
		}, nil),
	}, func(_ context.Context, reg *MCPToolRegistry, args map[string]any, _ string) (any, string, error) {
		return reg.execAIEvents(args)
	})

	// 9. bidahub_ar_bxh_proshop (Full)
	r.add(MCPToolDefinition{
		Name:        "bidahub_ar_bxh_proshop",
		Description: "Read-only BXH leaderboard & Pro-Shop funnel analytics from AR service (0-PII, degrades gracefully when offline).",
		Mutating:    false,
		Annotations: roAnn("AR BXH & Pro-Shop Analytics"),
		InputSchema: schemaObj(map[string]any{
			"branding": map[string]any{"type": "string", "enum": []string{"all", "billiards", "pickleball"}},
			"sport":    map[string]any{"type": "string", "enum": []string{"all", "billiards", "pickleball"}},
			"range":    map[string]any{"type": "string", "enum": []string{"24h", "7d", "30d", "90d"}},
			"club_id":  map[string]any{"type": "string"},
		}, nil),
	}, func(ctx context.Context, reg *MCPToolRegistry, args map[string]any, _ string) (any, string, error) {
		return reg.execARBXHProshop(ctx, args)
	})

	// 10. bidahub_handover_pack (Full)
	r.add(MCPToolDefinition{
		Name:        "bidahub_handover_pack",
		Description: "Build read-only customer handover pack (Store/C-Store/Portal/Sample Clip URLs, :2023 Virtual IP Live/Cut & ?nvr + rescue nvr_links with per-camera URLs, and Zalo template). Omits heavy QR SVGs unless include_qr_svg=true; never exposes dl_hmac_key.",
		Mutating:    false,
		Annotations: roAnn("Customer Handover Pack"),
		InputSchema: schemaObj(map[string]any{
			"club_id":        map[string]any{"type": "string"},
			"box_id":         map[string]any{"type": "string"},
			"include_qr_svg": map[string]any{"type": "boolean"},
		}, nil),
	}, func(_ context.Context, reg *MCPToolRegistry, args map[string]any, _ string) (any, string, error) {
		return reg.execHandoverPack(args)
	})

	// 11. bidahub_edge_readonly_probe (Full)
	r.add(MCPToolDefinition{
		Name:        "bidahub_edge_readonly_probe",
		Description: "Strict GET-only read-only diagnostic probe against an edge box :2028 endpoint in the allowlist (/healthz, /api/cameras, /api/shinobi/status, /api/shinobi/monitors, /api/anti-a, /api/nvr/health). Responses are secret-redacted.",
		Mutating:    false,
		Annotations: roAnn("Edge Box Read-Only Probe"),
		InputSchema: schemaObj(map[string]any{
			"box_id": map[string]any{"type": "string", "description": "Box ID or shorthand (e.g. '204.38', 'inut_204_38')."},
			"path": map[string]any{
				"type": "string",
				"enum": []string{"/healthz", "/api/cameras", "/api/shinobi/status", "/api/shinobi/monitors", "/api/anti-a", "/api/nvr/health"},
			},
		}, []string{"box_id", "path"}),
	}, func(ctx context.Context, reg *MCPToolRegistry, args map[string]any, _ string) (any, string, error) {
		return reg.execEdgeReadonlyProbe(ctx, args)
	})

	// 12. bidahub_operate (Compact + Full, hidden & blocked for read_only keys)
	r.add(MCPToolDefinition{
		Name:        "bidahub_operate",
		Description: "Execute safe, zero-shell Bida Hub operations: poll_fleet, standardize_cameras_h265, remediate_hardening (never formats storage), update_redbida_config (preserves branding by default, blocks frpc/secret mutations), sign_clip_token, approve_enrollment, and probe_edge_box_readonly (strict GET allowlist on :2028).",
		Mutating:    true,
		Annotations: MCPToolAnnotations{
			Title:           "Bida Hub Safe Operator",
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   false,
		},
		InputSchema: schemaObj(map[string]any{
			"action": map[string]any{
				"type": "string",
				"enum": []string{
					"poll_fleet",
					"standardize_cameras_h265",
					"remediate_hardening",
					"update_redbida_config",
					"sign_clip_token",
					"approve_enrollment",
					"probe_edge_box_readonly",
				},
			},
			"box_id":                map[string]any{"type": "string", "description": "Target box ID or shorthand (e.g. '204.38')."},
			"club_id":               map[string]any{"type": "string"},
			"camera_ids":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"fps":                   map[string]any{"type": "integer"},
			"bitrate_kbps":          map[string]any{"type": "integer"},
			"rc_mode":               map[string]any{"type": "string"},
			"gop":                   map[string]any{"type": "integer"},
			"audio_codec":           map[string]any{"type": "string"},
			"resolve_double_stream": map[string]any{"type": "boolean"},
			"steps":                 map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
			"pillars":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"auto_fix":              map[string]any{"type": "boolean"},
			"overwrite_branding":    map[string]any{"type": "boolean", "description": "Default false (branding preserved unless explicitly true)."},
			"branding":              map[string]any{"type": "string", "enum": []string{"billiards", "pickleball"}},
			"shinobi_group_key":     map[string]any{"type": "string"},
			"ggcode":                map[string]any{"type": "string"},
			"virtual_ip":            map[string]any{"type": "string"},
			"store_domain":          map[string]any{"type": "string"},
			"cstore_domain":         map[string]any{"type": "string"},
			"keys":                  map[string]any{"type": "object"},
			"tabs":                  map[string]any{"type": "object"},
			"camera_id":             map[string]any{"type": "string"},
			"clip_path":             map[string]any{"type": "string"},
			"ttl_hours":             map[string]any{"type": "integer"},
			"include_qr_svg":        map[string]any{"type": "boolean"},
			"enrollment_id":         map[string]any{"type": "string"},
			"path":                  map[string]any{"type": "string", "description": "Read-only :2028 endpoint for probe_edge_box_readonly."},
		}, []string{"action"}),
	}, func(ctx context.Context, reg *MCPToolRegistry, args map[string]any, rawArgs string) (any, string, error) {
		return reg.execOperate(ctx, args, rawArgs)
	})
}

func copyArgsWithSections(args map[string]any, sections []string) map[string]any {
	out := make(map[string]any, len(args)+1)
	for k, v := range args {
		out[k] = v
	}
	out["sections"] = sections
	return out
}

// --- Secret & PII Redaction Helpers ---

func isSensitiveMapKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	if sensitiveMapKeys[k] {
		return true
	}
	// Catch common variants while keeping non-secret config keys like portal_token, shinobi_group_key, token_hint.
	if k == "portal_token" || k == "token_hint" || k == "shinobi_group_key" {
		return false
	}
	return strings.Contains(k, "password") ||
		strings.Contains(k, "passwd") ||
		strings.Contains(k, "secret") ||
		strings.HasSuffix(k, "_pass") ||
		strings.HasSuffix(k, ".pass") ||
		strings.HasSuffix(k, "_token") ||
		strings.HasSuffix(k, ".token") ||
		strings.Contains(k, "api_key") ||
		strings.Contains(k, "hmac_key")
}

func isPIIMapKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	return piiMapKeys[k]
}

func redactSecretLines(raw string) string {
	if raw == "" {
		return ""
	}
	out := reSecretINI.ReplaceAllString(raw, "${1}[REDACTED]")
	out = reURLPass.ReplaceAllString(out, "${1}[REDACTED]${3}")
	return out
}

func scrubPIIAndSecrets(raw string) string {
	if raw == "" {
		return ""
	}
	out := redactSecretLines(raw)
	out = reVNPhone0.ReplaceAllString(out, "[REDACTED-PHONE]")
	out = reEmailPII.ReplaceAllString(out, "[REDACTED-EMAIL]")
	return out
}

func redactArbitraryJSONForMCP(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			if isSensitiveMapKey(k) || isPIIMapKey(k) {
				out[k] = "[REDACTED]"
				continue
			}
			out[k] = redactArbitraryJSONForMCP(item)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = redactArbitraryJSONForMCP(item)
		}
		return out
	case string:
		return scrubPIIAndSecrets(val)
	default:
		return val
	}
}

func sanitizeClubForMCP(c *Club) *Club {
	if c == nil {
		return nil
	}
	cp := *c
	cp.DLHMACKey = "" // omitted via json:"dl_hmac_key,omitempty"
	cp.BoxIDs = append([]string(nil), c.BoxIDs...)
	return &cp
}

func sanitizeBoxForMCP(b *Box) *Box {
	if b == nil {
		return nil
	}
	cp := cloneBox(b)
	cp.ShinobiAPIKey = "" // omitted via json:"shinobi_api_key,omitempty"
	cp.FRPCConfig = redactSecretLines(cp.FRPCConfig)
	cp.RescuePeers = SanitizeRescuePeers(EffectiveBoxRescuePeers(cp))

	if cp.RedBidaKeys != nil {
		cleanKeys := make(map[string]string, len(cp.RedBidaKeys))
		for k, v := range cp.RedBidaKeys {
			if isSensitiveMapKey(k) {
				if strings.TrimSpace(v) != "" {
					cleanKeys[k] = "[REDACTED]"
				} else {
					cleanKeys[k] = ""
				}
			} else if strings.EqualFold(k, "rescue_box_json") {
				cleanKeys[k] = SanitizeRescueBoxJSON(v)
			} else {
				cleanKeys[k] = redactSecretLines(v)
			}
		}
		cp.RedBidaKeys = cleanKeys
	}
	if cp.RedBidaTabs != nil {
		cleanTabs := make(map[string]string, len(cp.RedBidaTabs))
		for k, v := range cp.RedBidaTabs {
			cleanTabs[k] = redactSecretLines(v)
		}
		cp.RedBidaTabs = cleanTabs
	}
	return cp
}

func sanitizeRedBidaReportForMCP(rep *RedBidaReport) *RedBidaReport {
	if rep == nil {
		return nil
	}
	cp := *rep
	cp.FRPCConfig = redactSecretLines(rep.FRPCConfig)
	if rep.Keys != nil {
		cleanKeys := make(map[string]string, len(rep.Keys))
		for k, v := range rep.Keys {
			if isSensitiveMapKey(k) {
				if strings.TrimSpace(v) != "" {
					cleanKeys[k] = "[REDACTED]"
				}
			} else if strings.EqualFold(k, "rescue_box_json") {
				cleanKeys[k] = SanitizeRescueBoxJSON(v)
			} else {
				cleanKeys[k] = redactSecretLines(v)
			}
		}
		cp.Keys = cleanKeys
	}
	if rep.Tabs != nil {
		cleanTabs := make(map[string]string, len(rep.Tabs))
		for k, v := range rep.Tabs {
			cleanTabs[k] = redactSecretLines(v)
		}
		cp.Tabs = cleanTabs
	}
	if rep.Rules != nil {
		cp.Rules = make([]RedBidaRule, len(rep.Rules))
		for i, rule := range rep.Rules {
			if isSensitiveMapKey(rule.Key) {
				rule.Actual = "[REDACTED]"
			} else {
				rule.Actual = redactSecretLines(rule.Actual)
			}
			cp.Rules[i] = rule
		}
	}
	return &cp
}

func sanitizeHandoverForMCP(pack *HandoverPack, includeQRSVG bool) map[string]any {
	if pack == nil {
		return nil
	}
	out := map[string]any{
		"id":            pack.ID,
		"club_id":       pack.ClubID,
		"club_name":     pack.ClubName,
		"branding":      pack.Branding,
		"box_ids":       pack.BoxIDs,
		"boxes_count":   pack.BoxesCount,
		"cameras_count": pack.CamerasCount,
		"store_url":     pack.StoreURL,
		"cstore_url":    pack.CStoreURL,
		"portal_token":  pack.PortalToken,
		"portal_url":    pack.PortalURL,
		"clip_token":    pack.ClipToken,
		"clip_url":      pack.ClipURL,
		"nvr_links":     pack.NVRLinks,
		"zalo_template": pack.ZaloTemplate,
	}
	if includeQRSVG {
		out["qr_store_svg"] = pack.QRStoreSVG
		out["qr_cstore_svg"] = pack.QRCStoreSVG
		out["qr_portal_svg"] = pack.QRPortalSVG
		out["qr_clip_svg"] = pack.QRClipSVG
	}
	return out
}

// --- Resolution & Filter Helpers ---

func (r *MCPToolRegistry) resolveBox(raw string) (*Box, bool) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return nil, false
	}
	if b, ok := r.hub.store.GetBox(q); ok {
		return b, true
	}

	candidates := []string{q}
	if m := reBoxShorthandDot.FindStringSubmatch(q); len(m) == 3 {
		candidates = append(candidates, "inut_"+m[1]+"_"+m[2], "77.88."+m[1]+"."+m[2])
	} else if m := reBoxShorthandUnder.FindStringSubmatch(q); len(m) == 3 {
		candidates = append(candidates, "inut_"+m[1]+"_"+m[2], "77.88."+m[1]+"."+m[2])
	} else if m := reBoxVPNIP.FindStringSubmatch(q); len(m) == 3 {
		candidates = append(candidates, "inut_"+m[1]+"_"+m[2])
	}

	for _, cand := range candidates {
		if b, ok := r.hub.store.GetBox(cand); ok {
			return b, true
		}
	}

	boxes := r.hub.store.Boxes()
	for _, cand := range candidates {
		for _, b := range boxes {
			if strings.EqualFold(b.ID, cand) ||
				strings.EqualFold(b.VPNIP, cand) ||
				strings.EqualFold(b.Name, cand) ||
				(b.GGCode != "" && strings.EqualFold(b.GGCode, cand)) {
				return b, true
			}
		}
	}
	return nil, false
}

func normalizeMCPBranding(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "all":
		return "all"
	case "bida", "billiard", "billiards":
		return "billiards"
	case "pickleball", "sport", "highlightsports":
		return "pickleball"
	default:
		return "all"
	}
}

func normalizeMCPStatus(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "online", "offline", "issues":
		return s
	default:
		return "all"
	}
}

func normalizeMCPRange(raw, def string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "24h", "7d", "30d", "90d":
		return s
	default:
		return def
	}
}

func mcpLimit(args map[string]any) int {
	n := mcpIntArg(args, "limit", mcpDefaultLimit)
	if n <= 0 {
		n = mcpDefaultLimit
	}
	if n > mcpMaxLimit {
		n = mcpMaxLimit
	}
	return n
}

func boxHasIssues(b *Box) bool {
	if b == nil {
		return false
	}
	if !b.Online || b.HardeningScore < 8 || b.RedBidaScore < 17 || b.SDUsedPct >= 85 || b.CorruptedMP4Count > 0 {
		return true
	}
	expFF := expectedFFmpegForBox(b)
	if expFF > 0 && b.FFmpegCount < expFF {
		return true
	}
	return false
}

func (r *MCPToolRegistry) filteredBoxes(args map[string]any) ([]*Box, *Box) {
	query := strings.ToLower(strings.TrimSpace(mcpStrArg(args, "query", "")))
	clubID := strings.TrimSpace(mcpStrArg(args, "club_id", ""))
	rawBox := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
	branding := normalizeMCPBranding(firstNonEmpty(mcpStrArg(args, "branding", ""), mcpStrArg(args, "sport", "")))
	status := normalizeMCPStatus(mcpStrArg(args, "status", ""))

	var resolvedTarget *Box
	if rawBox != "" {
		if b, ok := r.resolveBox(rawBox); ok {
			resolvedTarget = b
		}
	}

	all := r.hub.store.Boxes()
	out := make([]*Box, 0, len(all))
	for _, b := range all {
		if rawBox != "" {
			if resolvedTarget != nil {
				if b.ID != resolvedTarget.ID {
					continue
				}
			} else if !strings.Contains(strings.ToLower(b.ID), strings.ToLower(rawBox)) &&
				!strings.Contains(strings.ToLower(b.VPNIP), strings.ToLower(rawBox)) {
				continue
			}
		}
		if clubID != "" && !strings.EqualFold(b.ClubID, clubID) {
			continue
		}
		if branding != "all" && !strings.EqualFold(b.Branding, branding) {
			continue
		}
		switch status {
		case "online":
			if !b.Online {
				continue
			}
		case "offline":
			if b.Online {
				continue
			}
		case "issues":
			if !boxHasIssues(b) {
				continue
			}
		}
		if query != "" {
			hay := strings.ToLower(strings.Join([]string{
				b.ID, b.Name, b.ClubID, b.ClubName, b.VPNIP, b.LANIP, b.StoreDomain, b.CStoreDomain, b.GGCode, b.SoCModel,
			}, " "))
			if !strings.Contains(hay, query) {
				continue
			}
		}
		out = append(out, b)
	}
	return out, resolvedTarget
}

func (r *MCPToolRegistry) filteredClubs(args map[string]any) []*Club {
	query := strings.ToLower(strings.TrimSpace(mcpStrArg(args, "query", "")))
	clubID := strings.TrimSpace(mcpStrArg(args, "club_id", ""))
	branding := normalizeMCPBranding(firstNonEmpty(mcpStrArg(args, "branding", ""), mcpStrArg(args, "sport", "")))

	all := r.hub.store.Clubs()
	out := make([]*Club, 0, len(all))
	for _, c := range all {
		if clubID != "" && !strings.EqualFold(c.ID, clubID) {
			continue
		}
		if branding != "all" && !strings.EqualFold(c.Branding, branding) {
			continue
		}
		if query != "" {
			hay := strings.ToLower(strings.Join([]string{c.ID, c.Name, c.Address, c.StoreURL, c.CStoreURL}, " "))
			if !strings.Contains(hay, query) {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// --- Shared Section & Tool Executors ---

func (r *MCPToolRegistry) execSnapshot(ctx context.Context, args map[string]any) (map[string]any, string, error) {
	sections := mcpStringSliceArg(args, "sections")
	boxArg := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
	if len(sections) == 0 {
		if boxArg != "" {
			sections = []string{"kpi", "box_detail", "cameras", "audit"}
		} else {
			sections = []string{"kpi", "clubs", "boxes"}
		}
	}

	limit := mcpLimit(args)
	includeQR := mcpBoolArg(args, "include_qr_svg", false)
	boxes, resolvedBox := r.filteredBoxes(args)
	clubs := r.filteredClubs(args)

	result := map[string]any{
		"ok":       true,
		"sections": sections,
	}
	target := "fleet"
	if resolvedBox != nil {
		target = resolvedBox.ID
	} else if c := strings.TrimSpace(mcpStrArg(args, "club_id", "")); c != "" {
		target = c
	} else if q := strings.TrimSpace(mcpStrArg(args, "query", "")); q != "" {
		target = q
	}

	for _, sec := range sections {
		switch strings.ToLower(strings.TrimSpace(sec)) {
		case "kpi":
			sportFilter := normalizeMCPBranding(firstNonEmpty(mcpStrArg(args, "branding", ""), mcpStrArg(args, "sport", "")))
			if sportFilter == "all" {
				sportFilter = ""
			}
			rt := r.hub.QueryAnalyticsRealtime(analyticsRealtimeFilter{
				ClubID: strings.TrimSpace(mcpStrArg(args, "club_id", "")),
				Sport:  sportFilter,
			}, time.Now())
			result["kpi"] = map[string]any{
				"fleet":    r.hub.store.ComputeKPI(),
				"realtime": rt,
			}

		case "clubs":
			capped := clubs
			if len(capped) > limit {
				capped = capped[:limit]
			}
			sanitized := make([]*Club, 0, len(capped))
			for _, c := range capped {
				sanitized = append(sanitized, sanitizeClubForMCP(c))
			}
			result["clubs"] = map[string]any{
				"total_matched": len(clubs),
				"returned":      len(sanitized),
				"items":         sanitized,
			}

		case "boxes":
			capped := boxes
			if len(capped) > limit {
				capped = capped[:limit]
			}
			sanitized := make([]*Box, 0, len(capped))
			for _, b := range capped {
				sanitized = append(sanitized, sanitizeBoxForMCP(b))
			}
			result["boxes"] = map[string]any{
				"total_matched": len(boxes),
				"returned":      len(sanitized),
				"items":         sanitized,
			}

		case "box_detail":
			var tgt *Box
			if resolvedBox != nil {
				tgt = resolvedBox
			} else if len(boxes) > 0 {
				tgt = boxes[0]
			}
			if tgt == nil {
				result["box_detail"] = map[string]any{"found": false}
			} else {
				detail, _ := r.buildBoxDetailSection(tgt, includeQR)
				result["box_detail"] = detail
			}

		case "cameras":
			camRes, _, _ := r.buildCamerasSection(args)
			result["cameras"] = camRes

		case "audit":
			hardening, _, _ := r.execHardeningAudit(args)
			redbida, _, _ := r.execRedBidaAudit(args)
			result["audit"] = map[string]any{
				"hardening": hardening,
				"redbida":   redbida,
			}

		case "analytics":
			anRes, _, err := r.execUsageAnalytics(args)
			if err != nil {
				result["analytics"] = map[string]any{"ok": false, "error": err.Error()}
			} else {
				result["analytics"] = anRes
			}

		case "ai_events":
			evRes, _, _ := r.execAIEvents(args)
			result["ai_events"] = evRes

		case "ar_bxh":
			arRes, _, _ := r.execARBXHProshop(ctx, args)
			result["ar_bxh"] = arRes
		}
	}

	return result, target, nil
}

func (r *MCPToolRegistry) buildBoxDetailSection(box *Box, includeQR bool) (map[string]any, error) {
	if box == nil {
		return nil, errors.New("box not found")
	}
	club, _ := r.hub.store.GetClub(box.ClubID)
	allBoxes := r.hub.store.Boxes()
	hardening := Build8StepHardening(box)
	redbida := sanitizeRedBidaReportForMCP(BuildRedBidaReport(box, allBoxes))
	var handover map[string]any
	if club != nil {
		pack := BuildHandoverPack(club, r.hub.store.GetBoxesByClub(club.ID), "")
		handover = sanitizeHandoverForMCP(pack, includeQR)
	}
	cleanBox := sanitizeBoxForMCP(box)
	primaryNVR, rescueNVRs := BuildBoxNVRLinks(cleanBox)
	return map[string]any{
		"ok":        true,
		"found":     true,
		"box":       cleanBox,
		"club":      sanitizeClubForMCP(club),
		"cameras":   cleanBox.Cameras,
		"monitors":  cleanBox.Monitors,
		"hardening": hardening,
		"redbida":   redbida,
		"handover":  handover,
		"nvr_links": map[string]any{
			"primary": primaryNVR,
			"rescues": rescueNVRs,
		},
	}, nil
}

func (r *MCPToolRegistry) buildCamerasSection(args map[string]any) (map[string]any, string, error) {
	limit := mcpLimit(args)
	vendorFilter := strings.ToLower(strings.TrimSpace(mcpStrArg(args, "vendor", "")))
	query := strings.ToLower(strings.TrimSpace(mcpStrArg(args, "query", "")))
	boxes, resolvedBox := r.filteredBoxes(map[string]any{
		"box_id":   mcpStrArg(args, "box_id", ""),
		"club_id":  mcpStrArg(args, "club_id", ""),
		"branding": firstNonEmpty(mcpStrArg(args, "branding", ""), mcpStrArg(args, "sport", "")),
	})

	boxAllowed := make(map[string]bool, len(boxes))
	for _, b := range boxes {
		boxAllowed[b.ID] = true
	}

	allCams, _ := r.hub.store.AllCameras()
	matched := make([]*Camera, 0)
	onlineCount, recCount, h265Count, doubleCount := 0, 0, 0, 0

	for _, cam := range allCams {
		if !boxAllowed[cam.BoxID] {
			continue
		}
		if vendorFilter != "" && strings.ToLower(cam.Vendor) != vendorFilter {
			continue
		}
		if query != "" {
			hay := strings.ToLower(strings.Join([]string{cam.ID, cam.Name, cam.TableName, cam.Host, cam.Vendor, cam.BoxID, cam.ClubName}, " "))
			if !strings.Contains(hay, query) {
				continue
			}
		}
		if cam.Online {
			onlineCount++
		}
		if cam.Recording {
			recCount++
		}
		if strings.EqualFold(cam.Codec, "H.265") && cam.BitrateKbps <= 1536 {
			h265Count++
		}
		if cam.DoubleStreaming {
			doubleCount++
		}
		if len(matched) < limit {
			matched = append(matched, cam)
		}
	}

	target := "cameras"
	if resolvedBox != nil {
		target = resolvedBox.ID
	}
	total := len(matched)
	if total == limit {
		// Recompute exact total across matched filter if capped.
		total = 0
		for _, cam := range allCams {
			if !boxAllowed[cam.BoxID] {
				continue
			}
			if vendorFilter != "" && strings.ToLower(cam.Vendor) != vendorFilter {
				continue
			}
			if query != "" {
				hay := strings.ToLower(strings.Join([]string{cam.ID, cam.Name, cam.TableName, cam.Host, cam.Vendor, cam.BoxID, cam.ClubName}, " "))
				if !strings.Contains(hay, query) {
					continue
				}
			}
			total++
		}
	}

	return map[string]any{
		"ok":      true,
		"cameras": matched,
		"summary": map[string]any{
			"total_matched":    total,
			"returned":         len(matched),
			"online":           onlineCount,
			"recording":        recCount,
			"h265_compliant":   h265Count,
			"double_streaming": doubleCount,
		},
	}, target, nil
}

func (r *MCPToolRegistry) execHardeningAudit(args map[string]any) (map[string]any, string, error) {
	limit := mcpLimit(args)
	boxes, resolvedBox := r.filteredBoxes(args)
	if raw := strings.TrimSpace(mcpStrArg(args, "box_id", "")); raw != "" && resolvedBox == nil && len(boxes) == 0 {
		return nil, raw, fmt.Errorf("box %q not found", raw)
	}

	reports := make([]*HardeningReport, 0, minInt(len(boxes), limit))
	fullCount, needsCount := 0, 0
	for _, b := range boxes {
		rep := Build8StepHardening(b)
		if rep.Score >= 8 {
			fullCount++
		} else {
			needsCount++
		}
		if len(reports) < limit {
			reports = append(reports, rep)
		}
	}

	target := "fleet"
	if resolvedBox != nil {
		target = resolvedBox.ID
	}
	return map[string]any{
		"ok":    true,
		"boxes": reports,
		"summary": map[string]any{
			"total_matched":     len(boxes),
			"returned":          len(reports),
			"fully_hardened":    fullCount,
			"needs_remediation": needsCount,
		},
	}, target, nil
}

func (r *MCPToolRegistry) execRedBidaAudit(args map[string]any) (map[string]any, string, error) {
	limit := mcpLimit(args)
	boxes, resolvedBox := r.filteredBoxes(args)
	if raw := strings.TrimSpace(mcpStrArg(args, "box_id", "")); raw != "" && resolvedBox == nil && len(boxes) == 0 {
		return nil, raw, fmt.Errorf("box %q not found", raw)
	}

	allBoxes := r.hub.store.Boxes()
	reports := make([]*RedBidaReport, 0, minInt(len(boxes), limit))
	compliantCount := 0
	for _, b := range boxes {
		rep := sanitizeRedBidaReportForMCP(BuildRedBidaReport(b, allBoxes))
		if rep.Score == 17 && !rep.DomainConflict {
			compliantCount++
		}
		if len(reports) < limit {
			reports = append(reports, rep)
		}
	}

	domains, conflicts := computeFleetFRPCAudit(allBoxes)
	domainsOK := 0
	for _, d := range domains {
		if d.HTTPCode == 200 && !d.Conflict {
			domainsOK++
		}
	}
	if len(domains) > limit {
		domains = domains[:limit]
	}

	target := "fleet"
	if resolvedBox != nil {
		target = resolvedBox.ID
	}
	return map[string]any{
		"ok":        true,
		"boxes":     reports,
		"domains":   domains,
		"conflicts": conflicts,
		"summary": map[string]any{
			"total_matched":   len(boxes),
			"returned":        len(reports),
			"compliant_boxes": compliantCount,
			"domains_ok":      domainsOK,
			"conflicts_count": len(conflicts),
		},
	}, target, nil
}

func (r *MCPToolRegistry) execUsageAnalytics(args map[string]any) (map[string]any, string, error) {
	rng := normalizeMCPRange(mcpStrArg(args, "range", "7d"), "7d")
	clubID := strings.TrimSpace(mcpStrArg(args, "club_id", ""))
	rawBox := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
	if rawBox != "" {
		if b, ok := r.resolveBox(rawBox); ok {
			rawBox = b.ID
		}
	}
	branding := normalizeMCPBranding(firstNonEmpty(mcpStrArg(args, "branding", ""), mcpStrArg(args, "sport", "")))
	sportFilter := branding
	if sportFilter == "all" {
		sportFilter = ""
	}

	now := time.Now()
	rt := r.hub.QueryAnalyticsRealtime(analyticsRealtimeFilter{
		ClubID: clubID,
		BoxID:  rawBox,
		Sport:  sportFilter,
	}, now)

	var overview *AnalyticsOverviewResponse
	var ovErr string
	if r.hub.store.SQLiteDB() != nil {
		ov, err := r.hub.queryAnalyticsOverview(analyticsQueryParams{
			Range:  rng,
			ClubID: clubID,
			BoxID:  rawBox,
			Sport:  sportFilter,
		}, now)
		if err != nil {
			ovErr = err.Error()
		} else {
			overview = &ov
		}
	}

	target := firstNonEmpty(rawBox, clubID, rng)
	res := map[string]any{
		"ok":       true,
		"range":    rng,
		"realtime": rt,
		"overview": overview,
	}
	if ovErr != "" {
		res["overview_error"] = ovErr
	}
	return res, target, nil
}

func (r *MCPToolRegistry) execAIEvents(args map[string]any) (map[string]any, string, error) {
	clubID := strings.TrimSpace(mcpStrArg(args, "club_id", ""))
	rawBox := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
	if rawBox != "" {
		if b, ok := r.resolveBox(rawBox); ok {
			rawBox = b.ID
		}
	}
	deviceID := strings.TrimSpace(mcpStrArg(args, "device_id", ""))
	eventType := strings.TrimSpace(mcpStrArg(args, "event_type", ""))
	limit := mcpLimit(args)

	events := r.hub.store.ListAIEvents(clubID, rawBox, deviceID, eventType, limit)
	if events == nil {
		events = []*AIEvent{}
	}
	// Strip heavy base64 images & scrub any PII in metadata/names if present
	cleanEvents := make([]map[string]any, 0, len(events))
	for _, ev := range events {
		cleanEvents = append(cleanEvents, map[string]any{
			"id":           ev.ID,
			"box_id":       ev.BoxID,
			"box_name":     ev.BoxName,
			"club_id":      ev.ClubID,
			"club_name":    ev.ClubName,
			"device_id":    ev.DeviceID,
			"device_name":  ev.DeviceName,
			"vendor":       ev.Vendor,
			"host":         ev.Host,
			"channel":      ev.Channel,
			"channel_key":  ev.ChannelKey,
			"channel_name": ev.ChannelName,
			"event_type":   ev.EventType,
			"raw_sub_type": ev.RawSubType,
			"source":       ev.Source,
			"timestamp":    ev.Timestamp,
			"received_at":  ev.ReceivedAt,
			"metadata":     redactArbitraryJSONForMCP(ev.Metadata),
		})
	}
	target := firstNonEmpty(rawBox, clubID, eventType, "ai_events")
	return map[string]any{
		"ok":     true,
		"total":  len(cleanEvents),
		"events": cleanEvents,
		"mqtt":   r.hub.mqttSubscriberStatus(),
	}, target, nil
}

func (r *MCPToolRegistry) execARBXHProshop(ctx context.Context, args map[string]any) (map[string]any, string, error) {
	branding := normalizeMCPBranding(firstNonEmpty(mcpStrArg(args, "branding", ""), mcpStrArg(args, "sport", "")))
	sportParam := ""
	switch branding {
	case "billiards":
		sportParam = "bida"
	case "pickleball":
		sportParam = "pickleball"
	}
	rng := normalizeMCPRange(mcpStrArg(args, "range", "30d"), "30d")
	if rng == "24h" {
		rng = "7d" // AR analytics accepts 7d/30d/90d
	}
	clubID := strings.TrimSpace(mcpStrArg(args, "club_id", ""))

	var baseCandidates []string
	if strings.TrimSpace(r.arLocalBaseURL) != "" {
		baseCandidates = append(baseCandidates, strings.TrimRight(strings.TrimSpace(r.arLocalBaseURL), "/"))
	}
	if cfgBase := strings.TrimRight(strings.TrimSpace(r.hub.cfg.ARBaseURL), "/"); cfgBase != "" {
		dup := false
		for _, c := range baseCandidates {
			if c == cfgBase {
				dup = true
				break
			}
		}
		if !dup {
			baseCandidates = append(baseCandidates, cfgBase)
		}
	}

	adminToken, tokenErr := r.hub.resolveARAdminToken()
	httpClient := &http.Client{Timeout: 2500 * time.Millisecond}

	q := url.Values{}
	if sportParam != "" {
		q.Set("sport", sportParam)
	}
	q.Set("range", rng)
	if clubID != "" {
		q.Set("club_id", clubID)
	}
	querySuffix := "?" + q.Encode()

	var usedBase string
	var marketingData any
	var proshopData any
	var errs []string

	for _, base := range baseCandidates {
		mData, mErr := fetchRedactedARJSON(ctx, httpClient, base+"/api/v1/marketing/overview"+querySuffix, "")
		if mErr == nil {
			usedBase = base
			marketingData = mData
			break
		}
		errs = append(errs, base+" marketing: "+mErr.Error())
	}

	proshopBase := usedBase
	if proshopBase == "" && len(baseCandidates) > 0 {
		for _, base := range baseCandidates {
			if adminToken == "" {
				break
			}
			pData, pErr := fetchRedactedARJSON(ctx, httpClient, base+"/api/v1/admin/proshop-analytics"+querySuffix, adminToken)
			if pErr == nil {
				proshopBase = base
				proshopData = pData
				break
			}
			errs = append(errs, base+" proshop: "+pErr.Error())
		}
	} else if proshopBase != "" {
		if adminToken == "" {
			if tokenErr != nil {
				errs = append(errs, "proshop_analytics skipped: "+tokenErr.Error())
			}
		} else {
			pData, pErr := fetchRedactedARJSON(ctx, httpClient, proshopBase+"/api/v1/admin/proshop-analytics"+querySuffix, adminToken)
			if pErr != nil {
				errs = append(errs, proshopBase+" proshop: "+pErr.Error())
			} else {
				proshopData = pData
			}
		}
	}

	reachable := marketingData != nil || proshopData != nil
	out := map[string]any{
		"ok":                 true,
		"reachable":          reachable,
		"pii_redacted":       true,
		"range":              rng,
		"sport":              sportParam,
		"club_id":            clubID,
		"marketing_overview": marketingData,
		"proshop_analytics":  proshopData,
	}
	if len(errs) > 0 && !reachable {
		out["errors"] = errs
	} else if len(errs) > 0 {
		out["warnings"] = errs
	}
	if usedBase != "" {
		out["source_base"] = usedBase
	}

	target := firstNonEmpty(clubID, sportParam, rng)
	return out, target, nil
}

func fetchRedactedARJSON(ctx context.Context, client *http.Client, targetURL, adminToken string) (any, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if adminToken != "" {
		req.Header.Set("X-Admin-Token", adminToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	}
	var parsed any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("invalid json: %w", err)
	}
	return redactArbitraryJSONForMCP(parsed), nil
}

func (r *MCPToolRegistry) execHandoverPack(args map[string]any) (map[string]any, string, error) {
	clubID := strings.TrimSpace(mcpStrArg(args, "club_id", ""))
	boxArg := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
	includeQR := mcpBoolArg(args, "include_qr_svg", false)

	var club *Club
	if clubID != "" {
		if c, ok := r.hub.store.GetClub(clubID); ok {
			club = c
		} else if c, ok := r.hub.store.GetClubByPortalToken(clubID); ok {
			club = c
		}
	}
	if club == nil && boxArg != "" {
		if b, ok := r.resolveBox(boxArg); ok {
			if c, ok := r.hub.store.GetClub(b.ClubID); ok {
				club = c
			}
		}
	}
	if club == nil {
		target := firstNonEmpty(clubID, boxArg, "unknown")
		return nil, target, fmt.Errorf("handover target %q not found", target)
	}

	boxes := r.hub.store.GetBoxesByClub(club.ID)
	pack := BuildHandoverPack(club, boxes, "")
	return map[string]any{
		"ok":   true,
		"pack": sanitizeHandoverForMCP(pack, includeQR),
	}, club.ID, nil
}

func (r *MCPToolRegistry) execEdgeReadonlyProbe(ctx context.Context, args map[string]any) (map[string]any, string, error) {
	rawBox := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
	rawPath := strings.TrimSpace(mcpStrArg(args, "path", ""))
	if rawBox == "" || rawPath == "" {
		return nil, rawBox, errors.New("box_id and path are required")
	}

	box, ok := r.resolveBox(rawBox)
	if !ok {
		return nil, rawBox, fmt.Errorf("box %q not found", rawBox)
	}

	if err := ValidateNoDiskFormat(rawPath); err != nil {
		return nil, box.ID, err
	}
	if strings.Contains(rawPath, "..") || strings.ContainsAny(rawPath, "\\\r\n\x00") {
		return nil, box.ID, fmt.Errorf("invalid probe path %q", rawPath)
	}
	if !strings.HasPrefix(rawPath, "/") {
		rawPath = "/" + rawPath
	}
	parsedURL, err := url.ParseRequestURI(rawPath)
	if err != nil || parsedURL.Scheme != "" || parsedURL.Host != "" || parsedURL.RawQuery != "" || !allowedEdgeReadonlyPaths[parsedURL.Path] {
		return nil, box.ID, fmt.Errorf("path %q is not in the strict GET-only :2028 allowlist", rawPath)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	targetURL := fmt.Sprintf("http://%s:2028%s", box.ID, parsedURL.Path)
	outReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, box.ID, err
	}
	ts := time.Now().UTC().Unix()
	outReq.Header.Set("Accept", "application/json")
	outReq.Header.Set("X-Inut-Staff-Sig", r.hub.SignStaffRequest(box.ID, "mcp-readonly", "superadmin", ts))
	outReq.Header.Set("X-Inut-SSO-User", "mcp-readonly")
	outReq.Header.Set("X-Inut-SSO-Role", "superadmin")
	outReq.Header.Set("X-Inut-SSO-Ts", strconv.FormatInt(ts, 10))
	outReq.Header.Set("X-Inut-Box-ID", box.ID)

	tr := &http.Transport{
		DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
			return r.hub.DialBox(dCtx, box.ID, 2028)
		},
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: 5 * time.Second,
	}
	cl := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	resp, err := cl.Do(outReq)
	if err != nil {
		return nil, box.ID, fmt.Errorf("probe %s %s failed: %w", box.ID, parsedURL.Path, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, box.ID, err
	}

	var parsed any
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		parsed = scrubPIIAndSecrets(string(respBytes))
	} else {
		parsed = redactArbitraryJSONForMCP(parsed)
	}

	return map[string]any{
		"ok":          resp.StatusCode >= 200 && resp.StatusCode < 300,
		"box_id":      box.ID,
		"path":        parsedURL.Path,
		"status_code": resp.StatusCode,
		"data":        parsed,
	}, box.ID, nil
}

func (r *MCPToolRegistry) execOperate(ctx context.Context, args map[string]any, rawArgs string) (map[string]any, string, error) {
	if err := ValidateNoDiskFormat(rawArgs); err != nil {
		return nil, "disk_format_blocked", err
	}
	action := strings.ToLower(strings.TrimSpace(mcpStrArg(args, "action", "")))
	if action == "" {
		return nil, "", errors.New("action is required")
	}

	switch action {
	case "poll_fleet":
		rawBox := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
		resolvedID := ""
		if rawBox != "" {
			b, ok := r.resolveBox(rawBox)
			if !ok {
				return nil, rawBox, fmt.Errorf("box %q not found", rawBox)
			}
			resolvedID = b.ID
		}
		polled := r.hub.pollFleet(ctx, resolvedID)
		kpi := r.hub.store.ComputeKPI()
		r.hub.broadcastSSE("fleet_update", map[string]any{
			"type":         "mcp_poll",
			"box_id":       resolvedID,
			"polled_count": polled,
			"kpi":          kpi,
			"ts":           time.Now().UTC().Format(time.RFC3339),
		})
		return map[string]any{
			"ok":           true,
			"action":       action,
			"box_id":       resolvedID,
			"polled_count": polled,
			"kpi":          kpi,
		}, firstNonEmpty(resolvedID, "fleet"), nil

	case "standardize_cameras_h265":
		return r.execOperateStandardizeH265(args)

	case "remediate_hardening":
		return r.execOperateRemediateHardening(args, rawArgs)

	case "update_redbida_config":
		return r.execOperateUpdateRedBida(args)

	case "sign_clip_token":
		clubID := strings.TrimSpace(mcpStrArg(args, "club_id", ""))
		rawBox := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
		if rawBox != "" {
			if b, ok := r.resolveBox(rawBox); ok {
				rawBox = b.ID
			}
		}
		camID := strings.TrimSpace(mcpStrArg(args, "camera_id", ""))
		clipPath := strings.TrimSpace(mcpStrArg(args, "clip_path", ""))
		ttlHours := mcpIntArg(args, "ttl_hours", 720)
		if ttlHours <= 0 {
			ttlHours = 720
		}
		tok, err := r.hub.SignClipToken(clubID, rawBox, camID, clipPath, time.Now().UTC().Add(time.Duration(ttlHours)*time.Hour))
		if err != nil {
			return nil, firstNonEmpty(clubID, rawBox), err
		}
		res := map[string]any{
			"ok":         true,
			"action":     action,
			"clip_token": tok,
			"clip_url":   "/clip/" + tok,
		}
		if mcpBoolArg(args, "include_qr_svg", false) {
			res["qr_clip_svg"] = GenerateQRSVG("/clip/" + tok)
		}
		return res, firstNonEmpty(clubID, rawBox, "clip"), nil

	case "approve_enrollment":
		enrollID := strings.TrimSpace(firstNonEmpty(mcpStrArg(args, "enrollment_id", ""), mcpStrArg(args, "id", ""), mcpStrArg(args, "box_id", "")))
		if enrollID == "" {
			return nil, "", errors.New("enrollment_id is required")
		}
		clubID := strings.TrimSpace(mcpStrArg(args, "club_id", ""))
		box, err := r.hub.store.ApproveEnrollment(enrollID, clubID)
		if err != nil {
			return nil, enrollID, err
		}
		r.hub.broadcastSSE("fleet_update", map[string]any{
			"type":   "enrollment_approved",
			"box_id": box.ID,
			"kpi":    r.hub.store.ComputeKPI(),
		})
		return map[string]any{
			"ok":     true,
			"action": action,
			"box":    sanitizeBoxForMCP(box),
		}, box.ID, nil

	case "probe_edge_box_readonly":
		return r.execEdgeReadonlyProbe(ctx, args)

	default:
		return nil, action, fmt.Errorf("unsupported action %q", action)
	}
}

func (r *MCPToolRegistry) execOperateStandardizeH265(args map[string]any) (map[string]any, string, error) {
	rawBox := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
	targetBoxID := ""
	if rawBox != "" {
		b, ok := r.resolveBox(rawBox)
		if !ok {
			return nil, rawBox, fmt.Errorf("box %q not found", rawBox)
		}
		targetBoxID = b.ID
	}
	clubID := strings.TrimSpace(mcpStrArg(args, "club_id", ""))
	camIDs := mcpStringSliceArg(args, "camera_ids")
	camIDSet := make(map[string]bool, len(camIDs))
	for _, id := range camIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			camIDSet[trimmed] = true
		}
	}

	fps := mcpIntArg(args, "fps", 30)
	if fps <= 0 || fps > 60 {
		fps = 30
	}
	bitrate := mcpIntArg(args, "bitrate_kbps", 1536)
	if bitrate <= 0 || bitrate > 2048 {
		bitrate = 1536
	}
	rcMode := strings.ToUpper(strings.TrimSpace(mcpStrArg(args, "rc_mode", "CBR")))
	if rcMode == "" {
		rcMode = "CBR"
	}
	gop := mcpIntArg(args, "gop", 50)
	if gop <= 0 {
		gop = 50
	}
	audioCodec := strings.ToUpper(strings.TrimSpace(mcpStrArg(args, "audio_codec", "AAC")))
	if audioCodec == "" {
		audioCodec = "AAC"
	}
	resolveDouble := mcpBoolArg(args, "resolve_double_stream", true)

	now := time.Now().UTC()
	var updatedCams []*Camera
	boxes := r.hub.store.Boxes()

	for _, b := range boxes {
		if targetBoxID != "" && b.ID != targetBoxID {
			continue
		}
		if clubID != "" && !strings.EqualFold(b.ClubID, clubID) {
			continue
		}
		boxChanged := false
		_ = r.hub.store.UpdateBox(b.ID, func(box *Box) error {
			for _, cam := range box.Cameras {
				if len(camIDSet) > 0 && !camIDSet[cam.ID] && !camIDSet[cam.Name] {
					continue
				}
				cam.Codec = "H.265"
				cam.SmartCodec = true
				cam.FPS = fps
				cam.BitrateKbps = bitrate
				cam.RCMode = rcMode
				cam.GOP = gop
				cam.AudioCodec = audioCodec
				if resolveDouble && cam.DoubleStreaming {
					cam.DoubleStreaming = false
					if cam.NVRHost != "" {
						cam.StreamSource = "nvr"
					} else {
						cam.StreamSource = "direct"
					}
				}
				cam.LastProbedAt = now
				cp := *cam
				updatedCams = append(updatedCams, &cp)
				boxChanged = true
			}
			if boxChanged {
				box.RXMbps = float64(int(float64(len(box.Cameras))*float64(bitrate)/1000.0*0.65*10)) / 10.0
				box.LastSeen = now
			}
			return nil
		})
	}

	_, remainingDouble := r.hub.store.AllCameras()
	r.hub.broadcastSSE("fleet_update", map[string]any{
		"type":                "cameras_bulk_applied",
		"updated_count":       len(updatedCams),
		"double_stream_count": remainingDouble,
		"kpi":                 r.hub.store.ComputeKPI(),
	})

	return map[string]any{
		"ok":                  true,
		"action":              "standardize_cameras_h265",
		"updated_count":       len(updatedCams),
		"double_stream_count": remainingDouble,
		"profile": map[string]any{
			"codec":        "H.265",
			"smart_codec":  true,
			"fps":          fps,
			"bitrate_kbps": bitrate,
			"rc_mode":      rcMode,
			"gop":          gop,
			"audio_codec":  audioCodec,
		},
		"cameras": updatedCams,
	}, firstNonEmpty(targetBoxID, clubID, "fleet"), nil
}

func (r *MCPToolRegistry) execOperateRemediateHardening(args map[string]any, rawArgs string) (map[string]any, string, error) {
	rawBox := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
	if rawBox == "" {
		return nil, "", errors.New("box_id is required")
	}
	box, ok := r.resolveBox(rawBox)
	if !ok {
		return nil, rawBox, fmt.Errorf("box %q not found", rawBox)
	}

	steps := mcpIntSliceArg(args, "steps")
	pillars := mcpStringSliceArg(args, "pillars")
	for _, pid := range pillars {
		if st, ok := pillarIDToStep[strings.ToLower(strings.TrimSpace(pid))]; ok {
			steps = append(steps, st)
		} else {
			return nil, box.ID, fmt.Errorf("invalid hardening pillar %q", pid)
		}
	}

	var report *HardeningReport
	var remErr error
	if err := r.hub.store.UpdateBox(box.ID, func(b *Box) error {
		report, remErr = RemediateBoxHardening(b, steps, rawArgs)
		return remErr
	}); err != nil {
		return nil, box.ID, err
	}

	r.hub.broadcastSSE("fleet_update", map[string]any{
		"type":            "hardening_remediated",
		"box_id":          box.ID,
		"hardening_score": report.Score,
		"kpi":             r.hub.store.ComputeKPI(),
	})

	return map[string]any{
		"ok":        true,
		"action":    "remediate_hardening",
		"box_id":    box.ID,
		"score":     report.Score,
		"max_score": report.MaxScore,
		"pillars":   report.Pillars,
		"report":    report,
	}, box.ID, nil
}

var brandingProtectedKeys = map[string]bool{
	"ui_title":         true,
	"company_name":     true,
	"hashtag":          true,
	"table_prefix":     true,
	"logo_header":      true,
	"logo_header_text": true,
	"logo_livestream":  true,
	"ui_bg":            true,
	"custom_hashtags":  true,
}

func (r *MCPToolRegistry) execOperateUpdateRedBida(args map[string]any) (map[string]any, string, error) {
	rawBox := strings.TrimSpace(mcpStrArg(args, "box_id", ""))
	if rawBox == "" {
		return nil, "", errors.New("box_id is required")
	}
	box, ok := r.resolveBox(rawBox)
	if !ok {
		return nil, rawBox, fmt.Errorf("box %q not found", rawBox)
	}

	// Reject any attempt to mutate frpc_config or secret fields via MCP
	if _, hasFRPC := args["frpc_config"]; hasFRPC {
		return nil, box.ID, errors.New("forbidden: frpc_config mutations are blocked via MCP to protect tunnel secrets")
	}
	callerKeys := mcpStringMapArg(args, "keys")
	for k := range callerKeys {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl == "frpc_config" || isSensitiveMapKey(kl) {
			return nil, box.ID, fmt.Errorf("forbidden: key %q mutation is blocked via MCP", k)
		}
	}
	callerTabs := mcpStringMapArg(args, "tabs")

	overwriteBranding := mcpBoolArg(args, "overwrite_branding", false)
	preserveBranding := !overwriteBranding
	if _, hasPreserve := args["preserve_branding"]; hasPreserve && !overwriteBranding {
		preserveBranding = mcpBoolArg(args, "preserve_branding", true)
	}

	autoFix := mcpBoolArg(args, "auto_fix", false)
	reqBranding := strings.ToLower(strings.TrimSpace(mcpStrArg(args, "branding", "")))
	reqGroupKey := strings.TrimSpace(mcpStrArg(args, "shinobi_group_key", ""))
	reqGGCode := strings.TrimSpace(mcpStrArg(args, "ggcode", ""))
	reqVIP := strings.TrimSpace(mcpStrArg(args, "virtual_ip", ""))
	reqStoreDom := strings.TrimSpace(mcpStrArg(args, "store_domain", ""))
	reqCStoreDom := strings.TrimSpace(mcpStrArg(args, "cstore_domain", ""))

	err := r.hub.store.UpdateBox(box.ID, func(b *Box) error {
		if b.RedBidaKeys == nil {
			b.RedBidaKeys = DefaultRedBidaKeys(b.ClubName, b.Branding, b.VirtualIP, b.ShinobiGroupKey, b.GGCode, b.FRPCConfig)
		}
		if b.RedBidaTabs == nil {
			b.RedBidaTabs = make(map[string]string)
		}

		isPickleVenue := strings.EqualFold(b.Branding, "pickleball") || strings.Contains(strings.ToLower(b.ClubName), "pickleball")
		origBranding := b.Branding

		for k, v := range callerKeys {
			kl := strings.ToLower(strings.TrimSpace(k))
			if preserveBranding && brandingProtectedKeys[kl] {
				continue
			}
			if kl == "rescue_box_json" {
				b.RescuePeers = ParseRescuePeersJSON(v)
				b.RedBidaKeys["rescue_box_json"] = SanitizeRescueBoxJSON(v)
				continue
			}
			b.RedBidaKeys[k] = v
		}
		for k, v := range callerTabs {
			b.RedBidaTabs[k] = v
		}

		if reqGroupKey != "" {
			b.ShinobiGroupKey = reqGroupKey
			b.RedBidaKeys["shinobi_group_key"] = reqGroupKey
		} else if v := callerKeys["shinobi_group_key"]; v != "" {
			b.ShinobiGroupKey = v
		}

		if reqGGCode != "" {
			b.GGCode = reqGGCode
			b.RedBidaKeys["ggcode"] = reqGGCode
		} else if v := callerKeys["ggcode"]; v != "" {
			b.GGCode = v
		}

		if reqVIP != "" {
			b.VirtualIP = reqVIP
			b.RedBidaKeys["eth0_virtual_ip"] = reqVIP
			b.RedBidaKeys["end0_virtual_ip"] = reqVIP
			b.RedBidaKeys["wifi_ip"] = reqVIP
			b.RedBidaKeys["qr_ip"] = reqVIP
		}

		if reqStoreDom != "" {
			if !strings.Contains(reqStoreDom, ".") {
				reqStoreDom += ".video.io.vn"
			}
			b.StoreDomain = reqStoreDom
		}
		if reqCStoreDom != "" {
			if !strings.Contains(reqCStoreDom, ".") {
				reqCStoreDom += ".video.io.vn"
			}
			b.CStoreDomain = reqCStoreDom
		}

		if autoFix {
			defaults := DefaultRedBidaKeys(b.ClubName, b.Branding, b.VirtualIP, b.ShinobiGroupKey, b.GGCode, b.FRPCConfig)
			for k, v := range defaults {
				if preserveBranding && brandingProtectedKeys[k] && strings.TrimSpace(b.RedBidaKeys[k]) != "" {
					continue
				}
				b.RedBidaKeys[k] = v
			}
			b.StoreHTTPCode = 200
			b.CStoreHTTPCode = 200
		}

		if isPickleVenue {
			b.Branding = "pickleball"
			if !preserveBranding || b.RedBidaKeys["company_name"] == "" {
				b.RedBidaKeys["company_name"] = "Pickleball Live"
			}
			if !preserveBranding || b.RedBidaKeys["hashtag"] == "" {
				b.RedBidaKeys["hashtag"] = "#PickleballLive"
			}
			if !preserveBranding || b.RedBidaKeys["table_prefix"] == "" {
				b.RedBidaKeys["table_prefix"] = "Sân"
			}
		} else if !preserveBranding && (reqBranding == "billiards" || reqBranding == "pickleball") {
			b.Branding = reqBranding
		} else if origBranding != "" {
			b.Branding = origBranding
		} else if b.Branding == "" {
			b.Branding = "billiards"
		}

		b.LastSeen = time.Now().UTC()
		return nil
	})
	if err != nil {
		return nil, box.ID, err
	}

	allBoxes := r.hub.store.Boxes()
	updatedBox, _ := r.hub.store.GetBox(box.ID)
	report := BuildRedBidaReport(updatedBox, allBoxes)
	_ = r.hub.store.UpdateBox(box.ID, func(b *Box) error {
		b.RedBidaScore = report.Score
		return nil
	})
	updatedBox, _ = r.hub.store.GetBox(box.ID)
	_, conflicts := computeFleetFRPCAudit(allBoxes)

	r.hub.broadcastSSE("fleet_update", map[string]any{
		"type":          "redbida_applied",
		"box_id":        box.ID,
		"redbida_score": report.Score,
		"branding":      report.Branding,
		"kpi":           r.hub.store.ComputeKPI(),
	})

	return map[string]any{
		"ok":                true,
		"action":            "update_redbida_config",
		"box_id":            box.ID,
		"preserve_branding": preserveBranding,
		"branding":          report.Branding,
		"score":             report.Score,
		"max_score":         report.MaxScore,
		"domain_conflict":   report.DomainConflict,
		"conflicts":         conflicts,
		"report":            sanitizeRedBidaReportForMCP(report),
		"box":               sanitizeBoxForMCP(updatedBox),
	}, box.ID, nil
}

// --- Arg Parsing Helpers ---

func mcpStrArg(args map[string]any, key, def string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func mcpBoolArg(args map[string]any, key string, def bool) bool {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func mcpIntArg(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return parsed
		}
		return def
	default:
		return def
	}
}

func mcpStringSliceArg(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	switch raw := v.(type) {
	case []string:
		return raw
	case []any:
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func mcpIntSliceArg(args map[string]any, key string) []int {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	raw, ok := v.([]any)
	if !ok {
		if ii, ok2 := v.([]int); ok2 {
			return ii
		}
		return nil
	}
	out := make([]int, 0, len(raw))
	for _, item := range raw {
		switch n := item.(type) {
		case float64:
			out = append(out, int(n))
		case int:
			out = append(out, n)
		}
	}
	return out
}

func mcpStringMapArg(args map[string]any, key string) map[string]string {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	switch m := v.(type) {
	case map[string]string:
		return m
	case map[string]any:
		out := make(map[string]string, len(m))
		for k, val := range m {
			if val == nil {
				out[k] = ""
			} else if s, ok := val.(string); ok {
				out[k] = s
			} else {
				out[k] = fmt.Sprint(val)
			}
		}
		return out
	default:
		return nil
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
