package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/pbkdf2"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

const (
	kioskPBKDF2Scheme    = "pbkdf2-sha256"
	kioskPBKDF2Iters     = 100_000
	kioskPBKDF2SaltBytes = 16
	kioskPBKDF2KeyBytes  = 32
	kioskMaxFailedPINs   = 5
	kioskLockoutDuration = 60 * time.Second
)

// HashKioskPIN hashes an operator Kiosk PIN using PBKDF2-HMAC-SHA256 with
// 100,000 iterations and a 16-byte cryptographic salt.
// Format: pbkdf2-sha256$100000$<saltHex>$<dkHex>
func HashKioskPIN(pin string) (string, error) {
	clean := strings.TrimSpace(pin)
	if len(clean) < 4 || len(clean) > 32 {
		return "", errors.New("mã PIN Kiosk phải dài từ 4 đến 32 ký tự")
	}
	if strings.ContainsAny(clean, " \t\r\n") {
		return "", errors.New("mã PIN Kiosk không được chứa khoảng trắng")
	}
	salt := make([]byte, kioskPBKDF2SaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate kiosk salt: %w", err)
	}
	dk := pbkdf2.Key([]byte(clean), salt, kioskPBKDF2Iters, kioskPBKDF2KeyBytes, sha256.New)
	return fmt.Sprintf("%s$%d$%s$%s",
		kioskPBKDF2Scheme,
		kioskPBKDF2Iters,
		hex.EncodeToString(salt),
		hex.EncodeToString(dk),
	), nil
}

// VerifyKioskPIN verifies pin against a stored PBKDF2-HMAC-SHA256 hash using
// constant-time comparison.
func VerifyKioskPIN(pin, storedHash string) bool {
	clean := strings.TrimSpace(pin)
	if clean == "" || strings.TrimSpace(storedHash) == "" {
		return false
	}
	parts := strings.Split(strings.TrimSpace(storedHash), "$")
	if len(parts) != 4 || parts[0] != kioskPBKDF2Scheme {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < kioskPBKDF2Iters || iters > 2_000_000 {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil || len(salt) < 8 {
		return false
	}
	expected, err := hex.DecodeString(parts[3])
	if err != nil || len(expected) != kioskPBKDF2KeyBytes {
		return false
	}
	actual := pbkdf2.Key([]byte(clean), salt, iters, len(expected), sha256.New)
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

type kioskConfigResponse struct {
	Enabled         bool `json:"enabled"`
	Locked          bool `json:"locked"`
	IdleLockMinutes int  `json:"idle_lock_minutes"`
	AutoLockMinutes int  `json:"autoLockMinutes"`
	HasPIN          bool `json:"has_pin"`
	HasPinCamel     bool `json:"hasPin"`
}

func (s *Server) snapshotKioskResponse() kioskConfigResponse {
	st := s.w1State()
	st.mu.RLock()
	cfg := st.kioskCfg
	locked := st.kioskLocked
	st.mu.RUnlock()

	mins := cfg.IdleLockMinutes
	if mins <= 0 {
		mins = 10
	}
	hasPin := strings.TrimSpace(cfg.PinHash) != ""
	return kioskConfigResponse{
		Enabled:         cfg.Enabled,
		Locked:          locked,
		IdleLockMinutes: mins,
		AutoLockMinutes: mins,
		HasPIN:          hasPin,
		HasPinCamel:     hasPin,
	}
}

type kioskConfigReq struct {
	Enabled         *bool  `json:"enabled"`
	IdleLockMinutes *int   `json:"idle_lock_minutes"`
	AutoLockMinutes *int   `json:"autoLockMinutes"`
	PIN             string `json:"pin"`
	Action          string `json:"action"` // "", "config", "lock", "unlock"
}

// handleKioskConfig serves GET/POST /api/kiosk/config and /api/kiosk.
func (s *Server) handleKioskConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.snapshotKioskResponse())
		return

	case http.MethodPost:
		var req kioskConfigReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		action := strings.ToLower(strings.TrimSpace(req.Action))
		if action == "unlock" {
			s.performKioskUnlock(w, r, req.PIN)
			return
		}

		// Config changes & manual lock require admin role.
		if s.sessionRole(r) != "admin" {
			writeErr(w, http.StatusForbidden, "chỉ quản trị viên mới được cấu hình chế độ Kiosk")
			return
		}

		st := s.w1State()
		st.mu.Lock()
		nextCfg := st.kioskCfg

		if req.Enabled != nil {
			nextCfg.Enabled = *req.Enabled
		}
		if req.IdleLockMinutes != nil {
			mins := *req.IdleLockMinutes
			if mins < 1 {
				mins = 1
			}
			if mins > 1440 {
				mins = 1440
			}
			nextCfg.IdleLockMinutes = mins
		} else if req.AutoLockMinutes != nil {
			mins := *req.AutoLockMinutes
			if mins < 1 {
				mins = 1
			}
			if mins > 1440 {
				mins = 1440
			}
			nextCfg.IdleLockMinutes = mins
		}
		if nextCfg.IdleLockMinutes <= 0 {
			nextCfg.IdleLockMinutes = 10
		}

		pinRotated := false
		if strings.TrimSpace(req.PIN) != "" {
			hash, err := HashKioskPIN(req.PIN)
			if err != nil {
				st.mu.Unlock()
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			nextCfg.PinHash = hash
			pinRotated = true
		}

		if action == "lock" {
			if strings.TrimSpace(nextCfg.PinHash) == "" {
				st.mu.Unlock()
				writeErr(w, http.StatusBadRequest, "cần thiết lập mã PIN trước khi khóa Kiosk")
				return
			}
			nextCfg.Enabled = true
			st.kioskLocked = true
		} else if !nextCfg.Enabled {
			st.kioskLocked = false
		}

		st.kioskCfg = nextCfg
		st.mu.Unlock()

		if cfgPath := strings.TrimSpace(s.cfg.ConfigPath); cfgPath != "" {
			fb := s.cfg
			fb.Kiosk = nextCfg
			if err := config.SaveSection(cfgPath, "kiosk", nextCfg, fb); err != nil {
				writeErr(w, http.StatusInternalServerError, "không thể lưu cấu hình Kiosk: "+err.Error())
				return
			}
		}

		auditAction := "kiosk.config"
		detail := fmt.Sprintf("enabled=%v idle_lock_minutes=%d pin_rotated=%v", nextCfg.Enabled, nextCfg.IdleLockMinutes, pinRotated)
		if action == "lock" {
			auditAction = "kiosk.lock"
			detail = "locked=true"
		}
		s.recordAudit(r, auditAction, "kiosk", true, detail)

		resp := s.snapshotKioskResponse()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                true,
			"enabled":           resp.Enabled,
			"locked":            resp.Locked,
			"idle_lock_minutes": resp.IdleLockMinutes,
			"autoLockMinutes":   resp.AutoLockMinutes,
			"has_pin":           resp.HasPIN,
			"hasPin":            resp.HasPinCamel,
		})
		return

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleKioskUnlock serves POST /api/kiosk/unlock with constant-time PBKDF2 verification.
func (s *Server) handleKioskUnlock(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		PIN string `json:"pin"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	s.performKioskUnlock(w, r, req.PIN)
}

func (s *Server) performKioskUnlock(w http.ResponseWriter, r *http.Request, pin string) {
	st := s.w1State()
	now := time.Now().UTC()

	st.mu.Lock()
	if !st.kioskLockoutUntil.IsZero() && now.Before(st.kioskLockoutUntil) {
		retryAfter := int(time.Until(st.kioskLockoutUntil).Seconds()) + 1
		st.mu.Unlock()
		s.recordAudit(r, "kiosk.unlock", "kiosk", false, "rate_limited")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"ok":                  false,
			"locked":              true,
			"retry_after_seconds": retryAfter,
			"error":               "nhập sai PIN quá nhiều lần, vui lòng thử lại sau ít giây",
		})
		return
	}
	pinHash := st.kioskCfg.PinHash
	st.mu.Unlock()

	if strings.TrimSpace(pinHash) == "" {
		writeErr(w, http.StatusBadRequest, "chưa thiết lập mã PIN Kiosk")
		return
	}

	if !VerifyKioskPIN(pin, pinHash) {
		st.mu.Lock()
		st.kioskFailedAttempts++
		if st.kioskFailedAttempts >= kioskMaxFailedPINs {
			st.kioskLockoutUntil = now.Add(kioskLockoutDuration)
			st.kioskFailedAttempts = 0
		}
		st.mu.Unlock()
		s.recordAudit(r, "kiosk.unlock", "kiosk", false, "invalid_pin")
		writeJSON(w, http.StatusForbidden, map[string]any{
			"ok":     false,
			"locked": true,
			"error":  "mã PIN Kiosk không đúng",
		})
		return
	}

	st.mu.Lock()
	st.kioskLocked = false
	st.kioskFailedAttempts = 0
	st.kioskLockoutUntil = time.Time{}
	st.mu.Unlock()

	s.recordAudit(r, "kiosk.unlock", "kiosk", true, "unlocked=true")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"locked": false,
	})
}
