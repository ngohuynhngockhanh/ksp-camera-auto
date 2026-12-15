package bidahub

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	mcpKeyScopeOperator = "operator"
	mcpKeyScopeReadOnly = "read_only"

	mcpKeyModeCompact = "compact"
	mcpKeyModeFull    = "full"

	mcpKeyTokenPrefix = "bmcp_"
	mcpKeyIDPrefix    = "mcpk_"
)

var (
	errMCPKeyNotFound = errors.New("mcp key not found")
	errInvalidMCPKey  = errors.New("invalid mcp key parameter")
)

// MCPKey represents a named, hashed capability credential for the Bida Hub MCP server.
// TokenHash is never serialized to JSON (`json:"-"`) and is persisted directly in SQLite.
type MCPKey struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	TokenHash   string     `json:"-"`
	TokenHint   string     `json:"token_hint"`
	Scope       string     `json:"scope"`
	DefaultMode string     `json:"default_mode"`
	Enabled     bool       `json:"enabled"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at"`
	LastUsedIP  string     `json:"last_used_ip"`
	CallsCount  int64      `json:"calls_count"`
}

// MCPKeyPatch describes optional partial updates to an MCPKey.
type MCPKeyPatch struct {
	Name        *string `json:"name"`
	Scope       *string `json:"scope"`
	DefaultMode *string `json:"default_mode"`
	Enabled     *bool   `json:"enabled"`
}

func cloneMCPKey(k *MCPKey) *MCPKey {
	if k == nil {
		return nil
	}
	cp := *k
	if k.LastUsedAt != nil {
		t := *k.LastUsedAt
		cp.LastUsedAt = &t
	}
	return &cp
}

func hashMCPToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func generateMCPKeyID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return mcpKeyIDPrefix + hex.EncodeToString(b[:]), nil
}

func generateMCPToken() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return mcpKeyTokenPrefix + hex.EncodeToString(b[:]), nil
}

func formatMCPTokenHint(token string) string {
	if len(token) < 13 {
		return mcpKeyTokenPrefix + "****"
	}
	return token[:9] + "..." + token[len(token)-4:]
}

func normalizeMCPKeyName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	n := utf8.RuneCountInString(trimmed)
	if n < 1 || n > 120 {
		return "", fmt.Errorf("%w: name must be 1..120 characters", errInvalidMCPKey)
	}
	return trimmed, nil
}

func normalizeMCPKeyScope(scope string, defaultOnEmpty bool) (string, error) {
	s := strings.ToLower(strings.TrimSpace(scope))
	if s == "" && defaultOnEmpty {
		return mcpKeyScopeOperator, nil
	}
	switch s {
	case mcpKeyScopeOperator, mcpKeyScopeReadOnly:
		return s, nil
	default:
		return "", fmt.Errorf("%w: scope must be 'operator' or 'read_only'", errInvalidMCPKey)
	}
}

func normalizeMCPKeyMode(mode string, defaultOnEmpty bool) (string, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" && defaultOnEmpty {
		return mcpKeyModeCompact, nil
	}
	switch m {
	case mcpKeyModeCompact, mcpKeyModeFull:
		return m, nil
	default:
		return "", fmt.Errorf("%w: default_mode must be 'compact' or 'full'", errInvalidMCPKey)
	}
}

// CreateMCPKey generates a new named MCP capability key, persists only its SHA-256 hash,
// and returns the key metadata alongside the one-time plaintext token.
func (s *Store) CreateMCPKey(name, scope, defaultMode, createdBy string) (*MCPKey, string, error) {
	cleanName, err := normalizeMCPKeyName(name)
	if err != nil {
		return nil, "", err
	}
	cleanScope, err := normalizeMCPKeyScope(scope, true)
	if err != nil {
		return nil, "", err
	}
	cleanMode, err := normalizeMCPKeyMode(defaultMode, true)
	if err != nil {
		return nil, "", err
	}
	createdBy = strings.TrimSpace(createdBy)
	if createdBy == "" {
		createdBy = "admin"
	}

	id, err := generateMCPKeyID()
	if err != nil {
		return nil, "", fmt.Errorf("generate key id: %w", err)
	}
	rawToken, err := generateMCPToken()
	if err != nil {
		return nil, "", fmt.Errorf("generate token: %w", err)
	}

	now := time.Now().UTC()
	key := &MCPKey{
		ID:          id,
		Name:        cleanName,
		TokenHash:   hashMCPToken(rawToken),
		TokenHint:   formatMCPTokenHint(rawToken),
		Scope:       cleanScope,
		DefaultMode: cleanMode,
		Enabled:     true,
		CreatedBy:   createdBy,
		CreatedAt:   now,
		LastUsedAt:  nil,
		LastUsedIP:  "",
		CallsCount:  0,
	}

	rawJSON, err := json.Marshal(key)
	if err != nil {
		return nil, "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mcpKeys == nil {
		s.mcpKeys = make(map[string]*MCPKey)
	}

	if s.db != nil {
		s.dbMu.Lock()
		_, err = s.db.Exec(`
			INSERT INTO mcp_keys (
				id, name, token_hash, token_hint, scope, default_mode, enabled,
				created_by, created_at, last_used_at, last_used_ip, calls_count, payload_json
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)
		`, key.ID, key.Name, key.TokenHash, key.TokenHint, key.Scope, key.DefaultMode, 1,
			key.CreatedBy, key.CreatedAt, key.LastUsedIP, key.CallsCount, string(rawJSON))
		s.dbMu.Unlock()
		if err != nil {
			return nil, "", fmt.Errorf("insert mcp_key: %w", err)
		}
	}

	s.mcpKeys[key.ID] = key
	return cloneMCPKey(key), rawToken, nil
}

// ListMCPKeys returns a snapshot of all configured MCP keys (newest first).
func (s *Store) ListMCPKeys() []*MCPKey {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*MCPKey, 0, len(s.mcpKeys))
	for _, k := range s.mcpKeys {
		if k != nil {
			out = append(out, cloneMCPKey(k))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// UpdateMCPKey mutates an MCP key's name, scope, default_mode, or enabled flag in-place
// and persists the single-row update to SQLite.
func (s *Store) UpdateMCPKey(id string, patch MCPKeyPatch) (*MCPKey, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: id is required", errInvalidMCPKey)
	}

	var nextName *string
	if patch.Name != nil {
		v, err := normalizeMCPKeyName(*patch.Name)
		if err != nil {
			return nil, err
		}
		nextName = &v
	}
	var nextScope *string
	if patch.Scope != nil {
		v, err := normalizeMCPKeyScope(*patch.Scope, false)
		if err != nil {
			return nil, err
		}
		nextScope = &v
	}
	var nextMode *string
	if patch.DefaultMode != nil {
		v, err := normalizeMCPKeyMode(*patch.DefaultMode, false)
		if err != nil {
			return nil, err
		}
		nextMode = &v
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.mcpKeys[id]
	if !ok || cur == nil {
		return nil, errMCPKeyNotFound
	}

	updated := cloneMCPKey(cur)
	if nextName != nil {
		updated.Name = *nextName
	}
	if nextScope != nil {
		updated.Scope = *nextScope
	}
	if nextMode != nil {
		updated.DefaultMode = *nextMode
	}
	if patch.Enabled != nil {
		updated.Enabled = *patch.Enabled
	}

	rawJSON, err := json.Marshal(updated)
	if err != nil {
		return nil, err
	}

	if s.db != nil {
		enabledInt := 0
		if updated.Enabled {
			enabledInt = 1
		}
		s.dbMu.Lock()
		_, err = s.db.Exec(`
			UPDATE mcp_keys
			SET name = ?, scope = ?, default_mode = ?, enabled = ?, payload_json = ?
			WHERE id = ?
		`, updated.Name, updated.Scope, updated.DefaultMode, enabledInt, string(rawJSON), updated.ID)
		s.dbMu.Unlock()
		if err != nil {
			return nil, fmt.Errorf("update mcp_key: %w", err)
		}
	}

	s.mcpKeys[id] = updated
	return cloneMCPKey(updated), nil
}

// DeleteMCPKey permanently revokes and deletes an MCP key by ID.
func (s *Store) DeleteMCPKey(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: id is required", errInvalidMCPKey)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.mcpKeys[id]; !ok {
		return errMCPKeyNotFound
	}

	if s.db != nil {
		s.dbMu.Lock()
		_, err := s.db.Exec("DELETE FROM mcp_keys WHERE id = ?", id)
		s.dbMu.Unlock()
		if err != nil {
			return fmt.Errorf("delete mcp_key: %w", err)
		}
	}

	delete(s.mcpKeys, id)
	return nil
}

// AuthenticateMCPKey validates a plaintext bmcp_ token using SHA-256 + constant-time comparison.
func (s *Store) AuthenticateMCPKey(token string) (*MCPKey, bool) {
	token = strings.TrimSpace(token)
	if len(token) != len(mcpKeyTokenPrefix)+48 || !strings.HasPrefix(token, mcpKeyTokenPrefix) {
		return nil, false
	}
	candidateHash := hashMCPToken(token)

	s.mu.RLock()
	defer s.mu.RUnlock()

	var matched *MCPKey
	for _, k := range s.mcpKeys {
		if k == nil || len(k.TokenHash) != len(candidateHash) {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(k.TokenHash), []byte(candidateHash)) == 1 {
			if k.Enabled {
				matched = cloneMCPKey(k)
			}
		}
	}
	if matched == nil {
		return nil, false
	}
	return matched, true
}

// TouchMCPKeyUsage increments calls_count and records last_used_at + last_used_ip in SQLite.
func (s *Store) TouchMCPKeyUsage(id, ip string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	ip = strings.TrimSpace(ip)
	now := time.Now().UTC()

	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.mcpKeys[id]
	if !ok || k == nil {
		return
	}
	k.CallsCount++
	k.LastUsedAt = &now
	if ip != "" {
		k.LastUsedIP = ip
	}
	rawJSON, _ := json.Marshal(k)

	if s.db != nil {
		var lastUsed sql.NullTime
		if k.LastUsedAt != nil {
			lastUsed = sql.NullTime{Time: *k.LastUsedAt, Valid: true}
		}
		s.dbMu.Lock()
		_, _ = s.db.Exec(`
			UPDATE mcp_keys
			SET calls_count = ?, last_used_at = ?, last_used_ip = ?, payload_json = ?
			WHERE id = ?
		`, k.CallsCount, lastUsed, k.LastUsedIP, string(rawJSON), k.ID)
		s.dbMu.Unlock()
	}
}

func requireAdminPrincipal(w http.ResponseWriter, principal *authPrincipal) bool {
	if principal == nil || (principal.Role != "superadmin" && principal.Role != "admin") {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"ok":      false,
			"error":   "forbidden",
			"message": "Chỉ tài khoản quản trị (admin) mới có quyền quản lý MCP Keys.",
		})
		return false
	}
	return true
}

func (s *Server) handleMCPKeysRoute(w http.ResponseWriter, r *http.Request, principal *authPrincipal) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireAdminPrincipal(w, principal) {
		return
	}

	p := r.URL.Path
	switch {
	case p == "/fleet/api/mcp/keys" || p == "/api/mcp/keys":
		switch r.Method {
		case http.MethodGet:
			s.handleMCPKeysList(w, r)
		case http.MethodPost:
			s.handleMCPKeysCreate(w, r, principal)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
		}

	case p == "/fleet/api/mcp/keys/update" || p == "/api/mcp/keys/update":
		if r.Method != http.MethodPost && r.Method != http.MethodPatch {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		s.handleMCPKeysUpdate(w, r, "")

	case p == "/fleet/api/mcp/keys/delete" || p == "/api/mcp/keys/delete":
		if r.Method != http.MethodPost && r.Method != http.MethodDelete {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		s.handleMCPKeysDelete(w, r, "")

	case strings.HasPrefix(p, "/fleet/api/mcp/keys/") || strings.HasPrefix(p, "/api/mcp/keys/"):
		id := strings.TrimPrefix(p, "/fleet/api/mcp/keys/")
		id = strings.TrimPrefix(id, "/api/mcp/keys/")
		id = strings.Trim(id, "/")
		if id == "" || strings.Contains(id, "/") {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_key_id"})
			return
		}
		switch r.Method {
		case http.MethodPatch:
			s.handleMCPKeysUpdate(w, r, id)
		case http.MethodDelete:
			s.handleMCPKeysDelete(w, r, id)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
		}

	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
	}
}

func (s *Server) handleMCPKeysList(w http.ResponseWriter, r *http.Request) {
	keys := s.store.ListMCPKeys()
	if keys == nil {
		keys = []*MCPKey{}
	}

	var calls, errs, sessions int64
	var recent []MCPActivityEntry
	var compactTools, fullTools []MCPToolSummary
	if s.mcp != nil {
		calls, errs, sessions = s.mcp.StatsSnapshot()
		recent = s.mcp.RecentActivity()
		compactTools = s.mcp.ToolSummaries(true, false)
		fullTools = s.mcp.ToolSummaries(false, false)
	}
	if recent == nil {
		recent = []MCPActivityEntry{}
	}
	if compactTools == nil {
		compactTools = []MCPToolSummary{}
	}
	if fullTools == nil {
		fullTools = []MCPToolSummary{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"server_name":     "inut-bida-hub-mcp",
		"public_base_url": requestBaseURL(r),
		"security_policy": map[string]any{
			"shell_execution":  false,
			"disk_format":      false,
			"secret_redaction": true,
			"pii_redaction":    true,
		},
		"stats": map[string]any{
			"calls":    calls,
			"errors":   errs,
			"sessions": sessions,
		},
		"tools_compact":   compactTools,
		"tools_full":      fullTools,
		"recent_activity": recent,
		"keys":            keys,
	})
}

func (s *Server) handleMCPKeysCreate(w http.ResponseWriter, r *http.Request, principal *authPrincipal) {
	var req struct {
		Name        string `json:"name"`
		Scope       string `json:"scope"`
		DefaultMode string `json:"default_mode"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "read_failed"})
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_json", "message": err.Error()})
		return
	}

	createdBy := "admin"
	if principal != nil && principal.Username != "" {
		createdBy = principal.Username
	}
	key, rawToken, err := s.store.CreateMCPKey(req.Name, req.Scope, req.DefaultMode, createdBy)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errInvalidMCPKey) {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": "create_failed", "message": err.Error()})
		return
	}

	baseURL := requestBaseURL(r)
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":              true,
		"key":             key,
		"token":           rawToken,
		"mcp_url":         baseURL + "/mcp/" + rawToken,
		"mcp_compact_url": baseURL + "/mcp-compact/" + rawToken,
		"mcp_full_url":    baseURL + "/mcp/" + rawToken + "?mode=full",
		"sse_url":         baseURL + "/sse/" + rawToken,
	})
}

func (s *Server) handleMCPKeysUpdate(w http.ResponseWriter, r *http.Request, pathID string) {
	var req struct {
		ID          string  `json:"id"`
		KeyID       string  `json:"key_id"`
		Name        *string `json:"name"`
		Scope       *string `json:"scope"`
		DefaultMode *string `json:"default_mode"`
		Enabled     *bool   `json:"enabled"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "read_failed"})
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_json", "message": err.Error()})
		return
	}

	targetID := strings.TrimSpace(pathID)
	if targetID == "" {
		targetID = strings.TrimSpace(req.ID)
	}
	if targetID == "" {
		targetID = strings.TrimSpace(req.KeyID)
	}
	if targetID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing_key_id"})
		return
	}

	updated, err := s.store.UpdateMCPKey(targetID, MCPKeyPatch{
		Name:        req.Name,
		Scope:       req.Scope,
		DefaultMode: req.DefaultMode,
		Enabled:     req.Enabled,
	})
	if err != nil {
		status := http.StatusInternalServerError
		errCode := "update_failed"
		if errors.Is(err, errMCPKeyNotFound) {
			status = http.StatusNotFound
			errCode = "not_found"
		} else if errors.Is(err, errInvalidMCPKey) {
			status = http.StatusBadRequest
			errCode = "invalid_request"
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": errCode, "message": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":  true,
		"key": updated,
	})
}

func (s *Server) handleMCPKeysDelete(w http.ResponseWriter, r *http.Request, pathID string) {
	targetID := strings.TrimSpace(pathID)
	if targetID == "" {
		targetID = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if targetID == "" && r.Body != nil {
		var req struct {
			ID    string `json:"id"`
			KeyID string `json:"key_id"`
		}
		if body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20)); err == nil && len(strings.TrimSpace(string(body))) > 0 {
			_ = json.Unmarshal(body, &req)
			targetID = strings.TrimSpace(req.ID)
			if targetID == "" {
				targetID = strings.TrimSpace(req.KeyID)
			}
		}
	}
	if targetID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "missing_key_id"})
		return
	}

	if err := s.store.DeleteMCPKey(targetID); err != nil {
		status := http.StatusInternalServerError
		errCode := "delete_failed"
		if errors.Is(err, errMCPKeyNotFound) {
			status = http.StatusNotFound
			errCode = "not_found"
		} else if errors.Is(err, errInvalidMCPKey) {
			status = http.StatusBadRequest
			errCode = "invalid_request"
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": errCode, "message": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"deleted": targetID,
	})
}
