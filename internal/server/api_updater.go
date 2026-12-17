package server

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/updater"
)

func (s *Server) buildUpdaterInstance(requirePubKey bool) (*updater.Updater, error) {
	st := s.w2State()
	st.mu.Lock()
	factory := st.updaterFactory
	st.mu.Unlock()
	if factory != nil {
		return factory(s)
	}

	uCfg := s.cfg.Updater
	var pubKey ed25519.PublicKey
	if strings.TrimSpace(uCfg.Ed25519Pubkey) != "" {
		parsed, err := updater.ParseEd25519PublicKey(uCfg.Ed25519Pubkey)
		if err != nil {
			return nil, fmt.Errorf("invalid updater.ed25519_pubkey: %w", err)
		}
		pubKey = parsed
	} else if requirePubKey {
		return nil, errors.New("updater.ed25519_pubkey must be configured before applying OTA updates")
	}

	stateDir := filepath.Join(config.DefaultDataDir(s.cfg.ConfigPath), "ota")
	exePath, _ := os.Executable()
	channel := strings.TrimSpace(uCfg.Channel)
	if channel == "" {
		channel = "stable"
	}

	return updater.New(updater.Options{
		StateDir:         stateDir,
		TargetBinaryPath: exePath,
		CurrentVersion:   s.version,
		ManifestURL:      strings.TrimSpace(uCfg.ManifestURL),
		Channel:          channel,
		DeviceID:         s.cfg.Events.BoxID,
		PubKey:           pubKey,
	}), nil
}

// handleUpdaterCheck handles GET /api/updater/check (safe read-only).
func (s *Server) handleUpdaterCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireAdminRole(w, r) {
		return
	}

	u, err := s.buildUpdaterInstance(false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	health, _ := u.ReadHealth()
	blocklist, _ := u.Blocklist()

	// Check if manifest URL is configured (factory tests may supply manifestURL internally).
	st := s.w2State()
	st.mu.Lock()
	hasCustomFactory := st.updaterFactory != nil
	st.mu.Unlock()
	if !hasCustomFactory && strings.TrimSpace(s.cfg.Updater.ManifestURL) == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"configured":      false,
			"enabled":         s.cfg.Updater.Enabled,
			"current_version": s.version,
			"channel":         s.cfg.Updater.Channel,
			"available":       false,
			"blocklist":       blocklist,
			"health":          health,
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	chk, err := u.Check(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"configured":       true,
		"enabled":          s.cfg.Updater.Enabled,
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
		"error":            chk.Error,
	})
}

// handleUpdaterApply handles POST /api/updater/apply (Web Admin ONLY — NEVER exposed to MCP).
func (s *Server) handleUpdaterApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireAdminRole(w, r) {
		return
	}

	var req struct {
		Confirm         bool   `json:"confirm"`
		ExpectedVersion string `json:"expected_version,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if !req.Confirm {
		writeErr(w, http.StatusBadRequest, "explicit confirm:true is required to apply OTA update")
		return
	}

	u, err := s.buildUpdaterInstance(true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	chk, err := u.Check(ctx)
	if err != nil {
		s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "updater.apply", "", false, "check failed: "+err.Error())
		writeErr(w, http.StatusBadGateway, "manifest check failed: "+err.Error())
		return
	}
	if chk.Blocklisted {
		s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "updater.apply", chk.LatestVersion, false, "blocklisted")
		writeErr(w, http.StatusConflict, fmt.Sprintf("version %s is blocklisted", chk.LatestVersion))
		return
	}
	if !chk.Available || chk.Manifest == nil {
		writeErr(w, http.StatusConflict, "no newer verified OTA update available")
		return
	}
	if !chk.VerifiedEd25519 {
		s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "updater.apply", chk.LatestVersion, false, "signature verification failed")
		writeErr(w, http.StatusBadRequest, "manifest Ed25519 signature verification failed")
		return
	}
	if exp := strings.TrimSpace(req.ExpectedVersion); exp != "" && exp != chk.Manifest.Version {
		writeErr(w, http.StatusConflict, fmt.Sprintf("manifest version %s does not match expected_version %s", chk.Manifest.Version, exp))
		return
	}

	res, err := u.Apply(ctx, *chk.Manifest)
	if err != nil {
		s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "updater.apply", chk.Manifest.Version, false, err.Error())
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}

	s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "updater.apply", res.NewVersion, true,
		fmt.Sprintf("previous=%s sha256=%s", res.PreviousVersion, res.SHA256))

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"result": res,
	})
}
