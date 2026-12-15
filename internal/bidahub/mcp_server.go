package bidahub

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

const (
	mcpServerName          = "inut-bida-hub"
	mcpServerVersion       = "1.1.0"
	defaultProtocolVersion = "2025-03-26"
	maxMCPActivityEntries  = 50
)

var supportedMCPProtocolVersions = map[string]bool{
	"2025-06-18": true,
	"2025-03-26": true,
	"2024-11-05": true,
}

// MCPActivityEntry captures a recent MCP tool execution for the admin audit log.
type MCPActivityEntry struct {
	Timestamp  string `json:"timestamp"`
	KeyID      string `json:"key_id,omitempty"`
	KeyName    string `json:"key_name"`
	Tool       string `json:"tool"`
	Target     string `json:"target"`
	DurationMs int64  `json:"duration_ms"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
}

type mcpRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

type mcpSSEClient struct {
	ch       chan []byte
	done     chan struct{}
	compact  bool
	readOnly bool
	keyID    string
	keyName  string
}

// MCPServer handles MCP Streamable HTTP and Legacy HTTP+SSE requests for inut-bida-hub.
type MCPServer struct {
	hub      *Server
	registry *MCPToolRegistry

	calls    atomic.Int64
	errors   atomic.Int64
	sessions atomic.Int64

	sessMu      sync.Mutex
	sessionIDs  map[string]time.Time
	sseSessions map[string]*mcpSSEClient

	actMu    sync.Mutex
	activity []MCPActivityEntry
}

// NewMCPServer constructs an MCPServer wired to the Bida Hub Server and Store.
func NewMCPServer(hub *Server) *MCPServer {
	return &MCPServer{
		hub:         hub,
		registry:    NewMCPToolRegistry(hub),
		sessionIDs:  make(map[string]time.Time),
		sseSessions: make(map[string]*mcpSSEClient),
	}
}

// StatsSnapshot returns total tool calls, error count, and active/created session count.
func (s *MCPServer) StatsSnapshot() (calls, errs, sessions int64) {
	return s.calls.Load(), s.errors.Load(), s.sessions.Load()
}

// RecentActivity returns up to 50 most recent tool calls, newest first.
func (s *MCPServer) RecentActivity() []MCPActivityEntry {
	s.actMu.Lock()
	defer s.actMu.Unlock()
	out := make([]MCPActivityEntry, len(s.activity))
	for i := range s.activity {
		out[i] = s.activity[len(s.activity)-1-i]
	}
	return out
}

// ToolSummaries exposes compact or full tool metadata for the admin REST API.
func (s *MCPServer) ToolSummaries(compact bool, readOnly bool) []MCPToolSummary {
	return s.registry.Summaries(compact, readOnly)
}

func isWellKnownOAuthPath(p string) bool {
	for _, base := range []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-authorization-server",
		"/.well-known/openid-configuration",
	} {
		if p == base || strings.HasPrefix(p, base+"/") {
			return true
		}
	}
	return false
}

func isMCPRoutePath(p string) bool {
	return p == "/mcp" ||
		strings.HasPrefix(p, "/mcp/") ||
		p == "/mcp-compact" ||
		strings.HasPrefix(p, "/mcp-compact/") ||
		p == "/sse" ||
		strings.HasPrefix(p, "/sse/") ||
		p == "/messages" ||
		strings.HasPrefix(p, "/messages/")
}

func handleWellKnownOAuth(w http.ResponseWriter, r *http.Request) {
	setMCPCORSHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write([]byte(`{"error":"not_found"}`))
}

// ServeHTTP dispatches Streamable HTTP (/mcp*, /mcp-compact*) and Legacy SSE (/sse/*, /messages/*).
func (s *MCPServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	rec := &mcpStatusRecorder{ResponseWriter: w, status: http.StatusOK}
	defer func() {
		if rec.isLongSSE {
			return
		}
		durMs := time.Since(started).Milliseconds()
		if rec.status >= 400 || durMs >= 5000 {
			log.Printf("[bidahub-mcp] status=%d method=%s route=%s duration_ms=%d", rec.status, r.Method, redactMCPRoute(r.URL.Path), durMs)
		}
	}()

	setMCPCORSHeaders(rec)
	if r.Method == http.MethodOptions {
		rec.WriteHeader(http.StatusNoContent)
		return
	}

	p := r.URL.Path
	switch {
	case p == "/mcp" || strings.HasPrefix(p, "/mcp/") || p == "/mcp-compact" || strings.HasPrefix(p, "/mcp-compact/"):
		forceCompact := p == "/mcp-compact" || strings.HasPrefix(p, "/mcp-compact/")
		var pathToken string
		if strings.HasPrefix(p, "/mcp/") {
			pathToken = strings.TrimPrefix(p, "/mcp/")
		} else if strings.HasPrefix(p, "/mcp-compact/") {
			pathToken = strings.TrimPrefix(p, "/mcp-compact/")
		}
		if strings.Contains(pathToken, "/") {
			writeJSON(rec, http.StatusNotFound, map[string]any{"error": "not_found"})
			return
		}
		key, ok := s.authenticate(r, pathToken)
		if !ok {
			rec.Header().Set("Cache-Control", "no-store")
			writeJSON(rec, http.StatusUnauthorized, map[string]any{
				"error":   "unauthorized",
				"message": "invalid or missing MCP key",
			})
			return
		}
		compact, readOnly := resolveMCPModeAndScope(r, forceCompact, key)
		if r.Method == http.MethodGet {
			rec.isLongSSE = true
		}
		s.handleStreamableMCP(rec, r, key, compact, readOnly)

	case p == "/sse" || strings.HasPrefix(p, "/sse/"):
		pathToken := ""
		if strings.HasPrefix(p, "/sse/") {
			pathToken = strings.TrimPrefix(p, "/sse/")
		}
		if strings.Contains(pathToken, "/") {
			writeJSON(rec, http.StatusNotFound, map[string]any{"error": "not_found"})
			return
		}
		key, ok := s.authenticate(r, pathToken)
		if !ok {
			rec.Header().Set("Cache-Control", "no-store")
			writeJSON(rec, http.StatusUnauthorized, map[string]any{
				"error":   "unauthorized",
				"message": "invalid or missing MCP key",
			})
			return
		}
		compact, readOnly := resolveMCPModeAndScope(r, false, key)
		if r.Method == http.MethodGet {
			rec.isLongSSE = true
		}
		s.handleLegacySSE(rec, r, pathToken, key, compact, readOnly)

	case p == "/messages" || strings.HasPrefix(p, "/messages/"):
		pathToken := ""
		if strings.HasPrefix(p, "/messages/") {
			pathToken = strings.TrimPrefix(p, "/messages/")
		}
		if strings.Contains(pathToken, "/") {
			writeJSON(rec, http.StatusNotFound, map[string]any{"error": "not_found"})
			return
		}
		key, ok := s.authenticate(r, pathToken)
		if !ok {
			rec.Header().Set("Cache-Control", "no-store")
			writeJSON(rec, http.StatusUnauthorized, map[string]any{
				"error":   "unauthorized",
				"message": "invalid or missing MCP key",
			})
			return
		}
		s.handleLegacyMessages(rec, r, key)

	default:
		writeJSON(rec, http.StatusNotFound, map[string]any{"error": "not_found"})
	}
}

func (s *MCPServer) authenticate(r *http.Request, pathToken string) (*MCPKey, bool) {
	token := extractMCPToken(r, pathToken)
	if token == "" {
		return nil, false
	}
	return s.hub.store.AuthenticateMCPKey(token)
}

func extractMCPToken(r *http.Request, pathToken string) string {
	if tok := strings.TrimSpace(pathToken); tok != "" {
		return tok
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		if tok := strings.TrimSpace(auth[7:]); tok != "" {
			return tok
		}
	}
	if tok := strings.TrimSpace(r.Header.Get("X-MCP-Key")); tok != "" {
		return tok
	}
	if tok := strings.TrimSpace(r.URL.Query().Get("token")); tok != "" {
		return tok
	}
	return ""
}

func resolveMCPModeAndScope(r *http.Request, forceCompact bool, key *MCPKey) (compact bool, readOnly bool) {
	if forceCompact {
		compact = true
	} else {
		switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode"))) {
		case mcpKeyModeCompact:
			compact = true
		case mcpKeyModeFull:
			compact = false
		default:
			compact = key.DefaultMode != mcpKeyModeFull
		}
	}
	readOnly = key.Scope == mcpKeyScopeReadOnly
	return compact, readOnly
}

func (s *MCPServer) handleStreamableMCP(w http.ResponseWriter, r *http.Request, key *MCPKey, compact bool, readOnly bool) {
	switch r.Method {
	case http.MethodDelete:
		sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
		if sid != "" {
			s.sessMu.Lock()
			delete(s.sessionIDs, sid)
			s.sessMu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)

	case http.MethodGet:
		if !strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
			w.Header().Set("Allow", "GET, POST, DELETE, OPTIONS")
			http.Error(w, "Method Not Allowed: Accept text/event-stream required for GET", http.StatusMethodNotAllowed)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		if sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id")); sid != "" {
			s.touchSession(sid)
			w.Header().Set("Mcp-Session-Id", sid)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, ": ready\n\n")
		flusher.Flush()

		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
				_, _ = io.WriteString(w, ": keepalive\n\n")
				flusher.Flush()
			}
		}

	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, mcpRPCErrorResponse(nil, -32700, "failed to read request body"))
			return
		}
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) == 0 {
			writeJSON(w, http.StatusBadRequest, mcpRPCErrorResponse(nil, -32700, "empty JSON-RPC payload"))
			return
		}

		sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
		if sid != "" {
			s.touchSession(sid)
		}

		isBatch := trimmed[0] == '['
		var requests []mcpRPCRequest
		if isBatch {
			if err := json.Unmarshal(trimmed, &requests); err != nil {
				writeJSON(w, http.StatusBadRequest, mcpRPCErrorResponse(nil, -32700, "invalid JSON-RPC batch"))
				return
			}
			if len(requests) == 0 {
				writeJSON(w, http.StatusBadRequest, mcpRPCErrorResponse(nil, -32600, "empty JSON-RPC batch"))
				return
			}
		} else {
			var single mcpRPCRequest
			if err := json.Unmarshal(trimmed, &single); err != nil {
				writeJSON(w, http.StatusBadRequest, mcpRPCErrorResponse(nil, -32700, "invalid JSON-RPC payload"))
				return
			}
			requests = []mcpRPCRequest{single}
		}

		clientIP := clientIPFromRequest(r)
		responses := make([]mcpRPCResponse, 0, len(requests))
		assignedSession := ""
		for _, req := range requests {
			resp, newSID := s.dispatchRPC(r.Context(), req, compact, readOnly, key, clientIP)
			if newSID != "" {
				assignedSession = newSID
			}
			if resp != nil {
				responses = append(responses, *resp)
			}
		}

		if len(responses) == 0 {
			// Per MCP Streamable HTTP spec: notifications yield HTTP 202 Accepted with 0-byte body.
			w.WriteHeader(http.StatusAccepted)
			return
		}

		if assignedSession != "" {
			w.Header().Set("Mcp-Session-Id", assignedSession)
		} else if sid != "" {
			w.Header().Set("Mcp-Session-Id", sid)
		}

		var outBytes []byte
		if isBatch {
			outBytes, _ = json.Marshal(responses)
		} else {
			outBytes, _ = json.Marshal(responses[0])
		}

		if prefersSSEOnly(r.Header.Get("Accept")) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("X-Accel-Buffering", "no")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", outBytes)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(outBytes)

	default:
		w.Header().Set("Allow", "GET, POST, DELETE, OPTIONS")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

func (s *MCPServer) handleLegacySSE(w http.ResponseWriter, r *http.Request, pathToken string, key *MCPKey, compact bool, readOnly bool) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, OPTIONS")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	sid := s.newSessionID()
	client := &mcpSSEClient{
		ch:       make(chan []byte, 32),
		done:     make(chan struct{}),
		compact:  compact,
		readOnly: readOnly,
		keyID:    key.ID,
		keyName:  key.Name,
	}
	s.sessMu.Lock()
	s.sseSessions[sid] = client
	s.sessionIDs[sid] = time.Now()
	s.sessMu.Unlock()
	s.sessions.Add(1)

	defer func() {
		s.sessMu.Lock()
		delete(s.sseSessions, sid)
		s.sessMu.Unlock()
		close(client.done)
	}()

	prefix := sanitizeForwardedPrefix(r.Header.Get("X-Forwarded-Prefix"))
	endpointPath := prefix + "/messages"
	if pathToken != "" {
		endpointPath += "/" + pathToken
	}
	if qMode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode"))); qMode == mcpKeyModeCompact || qMode == mcpKeyModeFull {
		endpointPath += "?sessionId=" + sid + "&mode=" + qMode
	} else {
		endpointPath += "?sessionId=" + sid
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, "event: endpoint\ndata: %s\n\n", endpointPath)
	flusher.Flush()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case payload := <-client.ch:
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload)
			flusher.Flush()
		case <-ticker.C:
			_, _ = io.WriteString(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

func (s *MCPServer) handleLegacyMessages(w http.ResponseWriter, r *http.Request, key *MCPKey) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST, OPTIONS")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	s.sessMu.Lock()
	client := s.sseSessions[sid]
	s.sessMu.Unlock()
	if client == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "unknown_sse_session"})
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 8*1024*1024))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "read_failed"})
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "empty_json"})
		return
	}

	compact := client.compact
	if qMode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode"))); qMode == mcpKeyModeCompact {
		compact = true
	} else if qMode == mcpKeyModeFull {
		compact = false
	}
	readOnly := key.Scope == mcpKeyScopeReadOnly
	clientIP := clientIPFromRequest(r)

	isBatch := trimmed[0] == '['
	var requests []mcpRPCRequest
	if isBatch {
		if err := json.Unmarshal(trimmed, &requests); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
			return
		}
	} else {
		var req mcpRPCRequest
		if err := json.Unmarshal(trimmed, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json"})
			return
		}
		requests = []mcpRPCRequest{req}
	}

	responses := make([]mcpRPCResponse, 0, len(requests))
	for _, req := range requests {
		resp, _ := s.dispatchRPC(r.Context(), req, compact, readOnly, key, clientIP)
		if resp != nil {
			responses = append(responses, *resp)
		}
	}

	if len(responses) > 0 {
		var payload []byte
		if isBatch {
			payload, _ = json.Marshal(responses)
		} else {
			payload, _ = json.Marshal(responses[0])
		}
		select {
		case client.ch <- payload:
		case <-client.done:
		default:
		}
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *MCPServer) dispatchRPC(ctx context.Context, req mcpRPCRequest, compact bool, readOnly bool, key *MCPKey, clientIP string) (*mcpRPCResponse, string) {
	trimmedID := bytes.TrimSpace(req.ID)
	isNotification := len(trimmedID) == 0 || string(trimmedID) == "null"

	if req.Method == "notifications/initialized" || req.Method == "notifications/cancelled" || strings.HasPrefix(req.Method, "notifications/") {
		return nil, ""
	}

	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		proto := defaultProtocolVersion
		if supportedMCPProtocolVersions[params.ProtocolVersion] {
			proto = params.ProtocolVersion
		}
		sid := s.newSessionID()
		s.sessMu.Lock()
		s.sessionIDs[sid] = time.Now()
		s.sessMu.Unlock()
		s.sessions.Add(1)

		modeLabel := "full"
		if compact {
			modeLabel = "compact"
		}
		scopeLabel := "operator"
		if readOnly {
			scopeLabel = "read_only"
		}
		var instructions string
		if readOnly {
			instructions = fmt.Sprintf(
				"Connected to %s v%s (mode=%s, scope=%s, zeroShell=true, zeroDiskFormat=true, secretRedaction=true). "+
					"Use bidahub_snapshot to inspect fleet KPIs, clubs, boxes (shorthand '204.38'), cameras, audits, analytics, AI events, and AR BXH.",
				mcpServerName, mcpServerVersion, modeLabel, scopeLabel,
			)
		} else {
			instructions = fmt.Sprintf(
				"Connected to %s v%s (mode=%s, scope=%s, zeroShell=true, zeroDiskFormat=true, secretRedaction=true). "+
					"Use bidahub_snapshot for read-only fleet inspection and bidahub_operate for safe H.265/hardening/RedBida/clip operations.",
				mcpServerName, mcpServerVersion, modeLabel, scopeLabel,
			)
		}

		res := map[string]any{
			"protocolVersion": proto,
			"capabilities": map[string]any{
				"tools": map[string]any{
					"listChanged": false,
				},
			},
			"serverInfo": map[string]any{
				"name":    mcpServerName,
				"version": mcpServerVersion,
			},
			"instructions": instructions,
		}
		if isNotification {
			return nil, sid
		}
		return &mcpRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: res}, sid

	case "ping":
		if isNotification {
			return nil, ""
		}
		return &mcpRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, ""

	case "tools/list":
		if isNotification {
			return nil, ""
		}
		defs := s.registry.DefinitionsForMode(compact, readOnly)
		mcpTools := make([]map[string]any, 0, len(defs))
		for _, d := range defs {
			mcpTools = append(mcpTools, map[string]any{
				"name":        d.Name,
				"description": d.Description,
				"inputSchema": d.InputSchema,
				"annotations": d.Annotations,
			})
		}
		return &mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": mcpTools},
		}, ""

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			s.errors.Add(1)
			if isNotification {
				return nil, ""
			}
			return mcpRPCErrorResponse(req.ID, -32602, "invalid tools/call params: name is required"), ""
		}

		s.calls.Add(1)
		if key != nil {
			s.hub.store.TouchMCPKeyUsage(key.ID, clientIP)
		}

		started := time.Now()
		res, target, callErr := s.registry.Call(ctx, params.Name, params.Arguments, readOnly)
		durMs := time.Since(started).Milliseconds()

		keyID, keyName := "", ""
		if key != nil {
			keyID = key.ID
			keyName = key.Name
		}

		if callErr != nil {
			s.errors.Add(1)
			s.recordActivity(MCPActivityEntry{
				Timestamp:  time.Now().UTC().Format(time.RFC3339),
				KeyID:      keyID,
				KeyName:    keyName,
				Tool:       params.Name,
				Target:     target,
				DurationMs: durMs,
				Status:     "error",
				Error:      callErr.Error(),
			})
			if isNotification {
				return nil, ""
			}
			return &mcpRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": "Error: " + callErr.Error()},
					},
					"isError": true,
				},
			}, ""
		}

		s.recordActivity(MCPActivityEntry{
			Timestamp:  time.Now().UTC().Format(time.RFC3339),
			KeyID:      keyID,
			KeyName:    keyName,
			Tool:       params.Name,
			Target:     target,
			DurationMs: durMs,
			Status:     "ok",
		})
		if isNotification {
			return nil, ""
		}

		textBytes, _ := json.MarshalIndent(res, "", "  ")
		resultObj := map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": string(textBytes)},
			},
		}
		if m, ok := res.(map[string]any); ok {
			resultObj["structuredContent"] = m
		}
		return &mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  resultObj,
		}, ""

	default:
		if isNotification {
			return nil, ""
		}
		return mcpRPCErrorResponse(req.ID, -32601, fmt.Sprintf("method not found: %s", req.Method)), ""
	}
}

func (s *MCPServer) touchSession(sid string) {
	s.sessMu.Lock()
	_, exists := s.sessionIDs[sid]
	if !exists {
		s.sessions.Add(1)
	}
	s.sessionIDs[sid] = time.Now()
	s.sessMu.Unlock()
}

func (s *MCPServer) recordActivity(entry MCPActivityEntry) {
	s.actMu.Lock()
	defer s.actMu.Unlock()
	if len(s.activity) >= maxMCPActivityEntries {
		copy(s.activity, s.activity[1:])
		s.activity[len(s.activity)-1] = entry
		return
	}
	s.activity = append(s.activity, entry)
}

func (s *MCPServer) newSessionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func prefersSSEOnly(accept string) bool {
	lower := strings.ToLower(accept)
	return strings.Contains(lower, "text/event-stream") && !strings.Contains(lower, "application/json")
}

// sanitizeForwardedPrefix validates an optional X-Forwarded-Prefix header for legacy SSE endpoint advertisement.
func sanitizeForwardedPrefix(raw string) string {
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return ""
	}
	if idx := strings.IndexByte(raw, ','); idx >= 0 {
		raw = raw[:idx]
	}
	v := strings.Trim(raw, " \t")
	if v == "" || !strings.HasPrefix(v, "/") {
		return ""
	}
	v = strings.TrimRight(v, "/")
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "//") || strings.Contains(v, "://") || strings.Contains(v, "..") || strings.ContainsAny(v, "\\?#") {
		return ""
	}
	for _, r := range v {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) || unicode.IsControl(r) {
			return ""
		}
	}
	return v
}

func redactMCPRoute(p string) string {
	switch {
	case p == "/mcp" || strings.HasPrefix(p, "/mcp/"):
		return "/mcp"
	case p == "/mcp-compact" || strings.HasPrefix(p, "/mcp-compact/"):
		return "/mcp-compact"
	case p == "/sse" || strings.HasPrefix(p, "/sse/"):
		return "/sse"
	case p == "/messages" || strings.HasPrefix(p, "/messages/"):
		return "/messages"
	default:
		return p
	}
}

func setMCPCORSHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-MCP-Key, Mcp-Session-Id, MCP-Protocol-Version, Accept")
	w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id, MCP-Protocol-Version")
}

func mcpRPCErrorResponse(id json.RawMessage, code int, msg string) *mcpRPCResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &mcpRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &mcpRPCError{Code: code, Message: msg},
	}
}

type mcpStatusRecorder struct {
	http.ResponseWriter
	status    int
	isLongSSE bool
}

func (sr *mcpStatusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *mcpStatusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (sr *mcpStatusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}
