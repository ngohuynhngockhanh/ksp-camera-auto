package mcp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/csv"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/discovery"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/updater"
)

// RegisterW2Tools registers the 4 Wave 1 Slice W2 safe read/preview MCP tools.
func (m *Server) RegisterW2Tools() {
	m.registerW2Tools()
}

// registerW2Tools adds 4 Zero-Trust read/preview tools (strictly NO destructive
// restore, OTA apply, or secret-exposing tools):
//   - kspcam_list_nics
//   - kspcam_export_cameras_csv
//   - kspcam_ip_recovery_status
//   - kspcam_updater_check
func (m *Server) registerW2Tools() {
	if m == nil || m.registry == nil {
		return
	}

	// 1. kspcam_list_nics
	m.registry.Register(
		Tool{
			Name:        "kspcam_list_nics",
			Description: "Enumerate active non-loopback, non-virtual host network interfaces (IPv4 address, CIDR subnet, MAC) available for per-NIC LAN camera discovery.",
			InputSchema: ToolInputSchema{
				Type:       "object",
				Properties: map[string]any{},
			},
		},
		func(_ context.Context, _ json.RawMessage) (ToolResult, error) {
			ifaces, err := discovery.ListScanInterfaces()
			if err != nil {
				return NewErrorResult("failed to enumerate scan interfaces: " + err.Error()), nil
			}
			if ifaces == nil {
				ifaces = []discovery.ScanInterface{}
			}
			return NewJSONResult(map[string]any{
				"interfaces": ifaces,
				"count":      len(ifaces),
			})
		},
	)

	// 2. kspcam_export_cameras_csv (strictly password-free)
	m.registry.Register(
		Tool{
			Name:        "kspcam_export_cameras_csv",
			Description: "Export the camera inventory as a password-free CSV (columns: id,name,vendor,ip,port,rtsp_port,http_port,username,channel,location,tags). Strictly omits all passwords and proxy credentials.",
			InputSchema: ToolInputSchema{
				Type:       "object",
				Properties: map[string]any{},
			},
		},
		func(_ context.Context, _ json.RawMessage) (ToolResult, error) {
			var devices []config.Device
			if m.inv != nil {
				devices = m.inv.List()
			}
			csvText, err := buildPasswordFreeCSV(devices)
			if err != nil {
				return NewErrorResult("failed to generate CSV: " + err.Error()), nil
			}
			return NewJSONResult(map[string]any{
				"columns":            []string{"id", "name", "vendor", "ip", "port", "rtsp_port", "http_port", "username", "channel", "location", "tags"},
				"count":              len(devices),
				"passwords_included": false,
				"csv":                csvText,
			})
		},
	)

	// 3. kspcam_ip_recovery_status (read-only status + optional dry-run preview)
	m.registry.Register(
		Tool{
			Name:        "kspcam_ip_recovery_status",
			Description: "Inspect DHCP MAC/Serial auto-IP recovery configuration and optionally run a non-destructive dry-run preview against offline cameras (never mutates inventory).",
			InputSchema: ToolInputSchema{
				Type: "object",
				Properties: map[string]any{
					"dry_run_scan": map[string]any{
						"type":        "boolean",
						"description": "When true, runs a read-only LAN scan preview to list offline cameras that match by MAC/Serial without applying changes (default: false).",
					},
				},
			},
		},
		func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
			var params struct {
				DryRunScan bool `json:"dry_run_scan"`
			}
			if len(args) > 0 {
				_ = json.Unmarshal(args, &params)
			}

			var cfgRec config.IPRecoveryConfig
			if m.cfg != nil {
				cfgRec = m.cfg.IPRecovery
			}
			intervalMin := cfgRec.IntervalMinutes
			if intervalMin <= 0 {
				intervalMin = 10
			}

			rec := discovery.NewIPRecoverer(m.inv, discovery.RecoveryOptions{
				Enabled:   cfgRec.Enabled,
				AutoApply: cfgRec.AutoApply,
				Interval:  time.Duration(intervalMin) * time.Minute,
			})
			st := rec.Status()

			resp := map[string]any{
				"enabled":          st.Enabled,
				"auto_apply":       st.AutoApply,
				"interval_minutes": st.IntervalMinutes,
				"known_macs_count": st.KnownMACsCount,
				"read_only":        true,
			}

			if params.DryRunScan && m.inv != nil {
				scanCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				defer cancel()
				matches, err := rec.RunOnce(scanCtx, false) // STRICTLY dry-run (apply=false)
				if err != nil {
					return NewErrorResult("dry-run IP recovery scan failed: " + err.Error()), nil
				}
				if matches == nil {
					matches = []discovery.RecoveryRecord{}
				}
				resp["dry_run_matches"] = matches
				resp["dry_run_count"] = len(matches)
			}
			return NewJSONResult(resp)
		},
	)

	// 4. kspcam_updater_check (safe read-only OTA check; NEVER applies updates)
	m.registry.Register(
		Tool{
			Name:        "kspcam_updater_check",
			Description: "Perform a safe read-only check for signed Ed25519 + SHA-256 OTA updates and inspect local rollback health/blocklist. Applying updates is restricted to Web Admin only.",
			InputSchema: ToolInputSchema{
				Type:       "object",
				Properties: map[string]any{},
			},
		},
		func(ctx context.Context, _ json.RawMessage) (ToolResult, error) {
			var uCfg config.UpdaterConfig
			var cfgPath, boxID string
			if m.cfg != nil {
				uCfg = m.cfg.Updater
				cfgPath = m.cfg.ConfigPath
				boxID = m.cfg.Events.BoxID
			}
			channel := strings.TrimSpace(uCfg.Channel)
			if channel == "" {
				channel = "stable"
			}
			stateDir := filepath.Join(config.DefaultDataDir(cfgPath), "ota")

			var pubKey ed25519.PublicKey
			if rawPub := strings.TrimSpace(uCfg.Ed25519Pubkey); rawPub != "" {
				parsed, err := updater.ParseEd25519PublicKey(rawPub)
				if err != nil {
					return NewErrorResult("invalid configured updater.ed25519_pubkey: " + err.Error()), nil
				}
				pubKey = parsed
			}

			u := updater.New(updater.Options{
				StateDir:    stateDir,
				ManifestURL: strings.TrimSpace(uCfg.ManifestURL),
				Channel:     channel,
				DeviceID:    boxID,
				PubKey:      pubKey,
			})
			health, _ := u.ReadHealth()
			blocklist, _ := u.Blocklist()

			if strings.TrimSpace(uCfg.ManifestURL) == "" {
				return NewJSONResult(map[string]any{
					"configured": false,
					"enabled":    uCfg.Enabled,
					"channel":    channel,
					"available":  false,
					"blocklist":  blocklist,
					"health":     health,
					"read_only":  true,
				})
			}

			chkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			chk, err := u.Check(chkCtx)
			if err != nil {
				return NewErrorResult("OTA check failed: " + err.Error()), nil
			}
			return NewJSONResult(map[string]any{
				"configured":       true,
				"enabled":          uCfg.Enabled,
				"current_version":  chk.CurrentVersion,
				"latest_version":   chk.LatestVersion,
				"available":        chk.Available,
				"blocklisted":      chk.Blocklisted,
				"sha256":           chk.SHA256,
				"verified_ed25519": chk.VerifiedEd25519,
				"channel":          chk.Channel,
				"release_notes":    chk.ReleaseNotes,
				"blocklist":        chk.Blocklist,
				"health":           health,
				"checked_at":       chk.CheckedAt,
				"read_only":        true,
			})
		},
	)
}

func buildPasswordFreeCSV(devices []config.Device) (string, error) {
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	header := []string{"id", "name", "vendor", "ip", "port", "rtsp_port", "http_port", "username", "channel", "location", "tags"}
	if err := cw.Write(header); err != nil {
		return "", err
	}
	for _, d := range devices {
		var (
			httpPort int
			location string
			userTags []string
		)
		for _, raw := range d.Tags {
			t := strings.TrimSpace(raw)
			if t == "" {
				continue
			}
			low := strings.ToLower(t)
			switch {
			case strings.HasPrefix(low, "location:"):
				if location == "" {
					location = strings.TrimSpace(t[len("location:"):])
				}
			case strings.HasPrefix(low, "loc:"):
				if location == "" {
					location = strings.TrimSpace(t[len("loc:"):])
				}
			case strings.HasPrefix(low, "http_port:"):
				if p, err := strconv.Atoi(strings.TrimSpace(t[len("http_port:"):])); err == nil && p > 0 && p <= 65535 {
					httpPort = p
				}
			default:
				userTags = append(userTags, t)
			}
		}
		if httpPort == 0 && (d.Port == 80 || d.Port == 443 || d.Port == 8080 || d.Port == 8081) {
			httpPort = d.Port
		}
		rtspStr := ""
		if d.RTSPPort > 0 {
			rtspStr = strconv.Itoa(d.RTSPPort)
		}
		httpStr := ""
		if httpPort > 0 {
			httpStr = strconv.Itoa(httpPort)
		}
		chStr := ""
		if d.NVRChannel > 0 {
			chStr = strconv.Itoa(d.NVRChannel)
		}
		if err := cw.Write([]string{
			d.ID,
			d.Name,
			string(d.Vendor),
			d.Host,
			strconv.Itoa(d.Port),
			rtspStr,
			httpStr,
			d.Username,
			chStr,
			location,
			strings.Join(userTags, ";"),
		}); err != nil {
			return "", err
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return "", err
	}
	return buf.String(), nil
}
