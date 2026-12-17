package mcp

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

const (
	// maxMCPRequestBodyBytes caps incoming JSON-RPC POST payloads at 1 MiB.
	maxMCPRequestBodyBytes int64 = 1 << 20
)

// Session represents an active MCP HTTP/SSE or Streamable HTTP client session.
type Session struct {
	ID              string
	ProtocolVersion string
	outgoing        chan []byte
	done            chan struct{}
	created         time.Time
	lastSeen        time.Time
	streamable      bool

	mu     sync.Mutex
	closed bool
}

func newSession(id, protocolVersion string, streamable bool) *Session {
	now := time.Now().UTC()
	return &Session{
		ID:              id,
		ProtocolVersion: protocolVersion,
		outgoing:        make(chan []byte, 64),
		done:            make(chan struct{}),
		created:         now,
		lastSeen:        now,
		streamable:      streamable,
	}
}

func (s *Session) touch() {
	s.mu.Lock()
	s.lastSeen = time.Now().UTC()
	s.mu.Unlock()
}

func (s *Session) protocolVersion() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ProtocolVersion == "" {
		return ProtocolVersionLatest
	}
	return s.ProtocolVersion
}

func (s *Session) enqueue(msg []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	select {
	case s.outgoing <- msg:
		return true
	default:
		return false
	}
}

func (s *Session) close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.done)
	}
	s.mu.Unlock()
}

// HTTPHandler implements the MCP 2025-03-26 Streamable HTTP transport and
// backward-compatible 2024-11-05 HTTP/SSE transport.
type HTTPHandler struct {
	server *Server
	cfg    config.MCPConfig
	mu     sync.RWMutex
}

// NewHTTPHandler creates a new HTTP transport handler for the MCP server.
func NewHTTPHandler(server *Server, cfg config.MCPConfig) *HTTPHandler {
	return &HTTPHandler{
		server: server,
		cfg:    cfg,
	}
}

// ServeHTTP routes incoming requests to Streamable HTTP, legacy SSE, DELETE teardown, or CORS preflight.
func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.Enabled {
		http.Error(w, "mcp server disabled", http.StatusNotFound)
		return
	}

	if !h.applyCORS(w, r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	path := strings.TrimRight(r.URL.Path, "/")
	switch {
	case path == "/mcp" && r.Method == http.MethodGet:
		h.ServeSSE(w, r)
	case path == "/mcp" && r.Method == http.MethodPost:
		h.ServeDirect(w, r)
	case path == "/mcp" && r.Method == http.MethodDelete:
		h.ServeDeleteSession(w, r)
	case path == "/mcp/messages" && r.Method == http.MethodPost:
		h.ServeMessages(w, r)
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

// applyCORS enforces strict origin validation (NEVER wildcard "*") per MCP 2025-03-26.
// Requests without an Origin header (non-browser clients) are permitted without CORS headers.
func (h *HTTPHandler) applyCORS(w http.ResponseWriter, r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	if !h.isOriginAllowed(origin, r) {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-MCP-Key, X-Session-ID, Mcp-Session-Id, MCP-Protocol-Version")
	w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id, MCP-Protocol-Version")
	return true
}

func (h *HTTPHandler) isOriginAllowed(origin string, r *http.Request) bool {
	parsed, err := url.Parse(origin)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return false
	}
	normOrigin := strings.ToLower(parsed.Scheme + "://" + parsed.Host)

	// 1. Check explicit configured allowlist (strictly ignore wildcard "*").
	for _, allowed := range h.cfg.AllowedOrigins {
		a := strings.TrimSpace(allowed)
		if a == "" || a == "*" {
			continue
		}
		if ap, err := url.Parse(a); err == nil && ap.Host != "" && (ap.Scheme == "http" || ap.Scheme == "https") {
			if strings.ToLower(ap.Scheme+"://"+ap.Host) == normOrigin {
				return true
			}
		} else if strings.EqualFold(strings.TrimRight(a, "/"), normOrigin) {
			return true
		}
	}

	// 2. Always allow exact same-origin requests matching request Host.
	if reqHost := strings.TrimSpace(r.Host); reqHost != "" && strings.EqualFold(parsed.Host, reqHost) {
		return true
	}

	// 3. When no explicit allowlist is configured and loopback access is enabled,
	// permit loopback browser origins (localhost / 127.0.0.1 / [::1]) only.
	if len(h.cfg.AllowedOrigins) == 0 && h.cfg.AllowUnauthenticatedLoopback && isLoopbackIP(parsed.Hostname()) {
		return true
	}

	return false
}

// checkAuth validates the request against configured MCP security policies.
func (h *HTTPHandler) checkAuth(r *http.Request) bool {
	// If loopback requests are allowed unauthenticated, verify direct loopback
	// (reject WAN requests arriving via local reverse proxies such as FRPC).
	if h.cfg.AllowUnauthenticatedLoopback && isDirectLoopback(r) {
		return true
	}

	// Never fail-open to remote/proxied callers when no API key is configured.
	if strings.TrimSpace(h.cfg.APIKey) == "" {
		return false
	}

	// Check header "X-MCP-Key"
	if key := r.Header.Get("X-MCP-Key"); key != "" {
		if subtle.ConstantTimeCompare([]byte(key), []byte(h.cfg.APIKey)) == 1 {
			return true
		}
	}

	// Check Bearer Token in "Authorization"
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		token := strings.TrimPrefix(authHeader, "Bearer ")
		if subtle.ConstantTimeCompare([]byte(token), []byte(h.cfg.APIKey)) == 1 {
			return true
		}
	}

	// Check query param "?key=" or "?apiKey="
	q := r.URL.Query()
	if key := q.Get("key"); key != "" {
		if subtle.ConstantTimeCompare([]byte(key), []byte(h.cfg.APIKey)) == 1 {
			return true
		}
	}
	if key := q.Get("apiKey"); key != "" {
		if subtle.ConstantTimeCompare([]byte(key), []byte(h.cfg.APIKey)) == 1 {
			return true
		}
	}

	return false
}

func isDirectLoopback(r *http.Request) bool {
	if !isLoopbackIP(clientIP(r)) {
		return false
	}
	if strings.TrimSpace(r.Header.Get("X-Forwarded-For")) != "" ||
		strings.TrimSpace(r.Header.Get("X-Real-IP")) != "" ||
		strings.TrimSpace(r.Header.Get("Forwarded")) != "" {
		return false
	}
	if hostHdr := strings.TrimSpace(r.Host); hostHdr != "" {
		h := hostHdr
		if sh, _, err := net.SplitHostPort(hostHdr); err == nil {
			h = sh
		}
		if !isLoopbackIP(h) {
			return false
		}
	}
	return true
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func isLoopbackIP(ipStr string) bool {
	ipStr = strings.Trim(ipStr, "[]")
	if ipStr == "localhost" {
		return true
	}
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

func generateSessionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) registerSession(sess *Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[sess.ID] = sess
}

func (s *Server) unregisterSession(id string) {
	s.mu.Lock()
	sess, ok := s.sessions[id]
	if ok {
		delete(s.sessions, id)
	}
	s.mu.Unlock()
	if ok && sess != nil {
		sess.close()
	}
}

func (s *Server) deleteSession(id string) bool {
	s.mu.Lock()
	sess, ok := s.sessions[id]
	if ok {
		delete(s.sessions, id)
	}
	s.mu.Unlock()
	if ok && sess != nil {
		sess.close()
	}
	return ok
}

func (s *Server) getSession(id string) (*Session, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.sessions[id]
	return sess, ok
}

func readBoundedMCPBody(w http.ResponseWriter, r *http.Request) ([]byte, int, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxMCPRequestBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, http.StatusRequestEntityTooLarge, fmt.Errorf("request body exceeds %d bytes limit", maxMCPRequestBodyBytes)
		}
		return nil, http.StatusBadRequest, fmt.Errorf("failed to read body: %w", err)
	}
	return body, http.StatusOK, nil
}

// ServeDeleteSession handles DELETE /mcp for MCP 2025-03-26 session teardown.
func (h *HTTPHandler) ServeDeleteSession(w http.ResponseWriter, r *http.Request) {
	if !h.checkAuth(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	sessionID := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	if sessionID == "" {
		sessionID = strings.TrimSpace(r.Header.Get("X-Session-ID"))
	}
	if sessionID == "" {
		http.Error(w, "missing Mcp-Session-Id header", http.StatusBadRequest)
		return
	}

	if !h.server.deleteSession(sessionID) {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"ok":true,"terminated":true}`))
}

// ServeSSE handles GET /mcp.
// When Mcp-Session-Id is supplied, it attaches to the existing Streamable HTTP (2025-03-26) session.
// Without Mcp-Session-Id, it establishes a legacy 2024-11-05 SSE stream and sends the endpoint event.
func (h *HTTPHandler) ServeSSE(w http.ResponseWriter, r *http.Request) {
	if !h.checkAuth(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	streamableID := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	var (
		sess       *Session
		legacyMode bool
	)
	if streamableID != "" {
		existing, found := h.server.getSession(streamableID)
		if !found {
			http.Error(w, "session not found or expired", http.StatusNotFound)
			return
		}
		existing.touch()
		sess = existing
	} else {
		legacyMode = true
		sessionID := generateSessionID()
		sess = newSession(sessionID, ProtocolVersion20241105, false)
		h.server.registerSession(sess)
		defer h.server.unregisterSession(sessionID)
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set(HeaderSessionID, sess.ID)
	w.Header().Set(HeaderProtocolVersion, sess.protocolVersion())
	w.WriteHeader(http.StatusOK)

	if legacyMode {
		// Legacy 2024-11-05 endpoint discovery event.
		endpointURL := fmt.Sprintf("/mcp/messages?sessionId=%s", sess.ID)
		_, _ = fmt.Fprintf(w, "event: endpoint\ndata: %s\n\n", endpointURL)
		flusher.Flush()
	} else {
		flusher.Flush()
	}

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sess.done:
			return
		case msg := <-sess.outgoing:
			_, writeErr := fmt.Fprintf(w, "event: message\ndata: %s\n\n", string(msg))
			if writeErr != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// ServeMessages handles legacy POST /mcp/messages?sessionId=... requests.
func (h *HTTPHandler) ServeMessages(w http.ResponseWriter, r *http.Request) {
	if !h.checkAuth(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	sessionID := r.URL.Query().Get("sessionId")
	if sessionID == "" {
		sessionID = r.URL.Query().Get("session_id")
	}
	if sessionID == "" {
		sessionID = r.Header.Get(HeaderSessionID)
	}
	if sessionID == "" {
		sessionID = r.Header.Get("X-Session-ID")
	}

	if sessionID == "" {
		http.Error(w, "missing sessionId parameter", http.StatusBadRequest)
		return
	}

	sess, ok := h.server.getSession(sessionID)
	if !ok {
		http.Error(w, "session not found or expired", http.StatusNotFound)
		return
	}
	sess.touch()

	body, statusCode, err := readBoundedMCPBody(w, r)
	if err != nil {
		http.Error(w, err.Error(), statusCode)
		return
	}

	respBytes, isNotification, err := h.server.ProcessMessage(r.Context(), body)
	if err != nil {
		log.Printf("mcp process message error: %v", err)
	}

	if isNotification {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	if len(respBytes) > 0 {
		if !sess.enqueue(respBytes) {
			log.Printf("mcp session %s outgoing buffer full or closed", sessionID)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"status":"accepted"}`))
}

// ServeDirect handles POST /mcp (MCP 2025-03-26 Streamable HTTP and backward-compatible stateless POST).
func (h *HTTPHandler) ServeDirect(w http.ResponseWriter, r *http.Request) {
	if !h.checkAuth(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	body, statusCode, err := readBoundedMCPBody(w, r)
	if err != nil {
		http.Error(w, err.Error(), statusCode)
		return
	}

	var req JSONRPCRequest
	if err := json.Unmarshal(body, &req); err != nil {
		errResp := JSONRPCResponse{
			JSONRPC: JSONRPCVersion,
			Error:   NewJSONRPCError(CodeParseError, "parse error: "+err.Error(), nil),
		}
		b, _ := json.Marshal(errResp)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(b)
		return
	}

	incomingSessionID := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	var activeSess *Session
	if incomingSessionID != "" && req.Method != "initialize" {
		sess, ok := h.server.getSession(incomingSessionID)
		if !ok {
			http.Error(w, "session not found or terminated", http.StatusNotFound)
			return
		}
		sess.touch()
		activeSess = sess
	}

	resp, isNotification := h.server.ProcessRequest(r.Context(), req)
	if isNotification {
		if activeSess != nil {
			w.Header().Set(HeaderSessionID, activeSess.ID)
			w.Header().Set(HeaderProtocolVersion, activeSess.protocolVersion())
		} else if pv := strings.TrimSpace(r.Header.Get(HeaderProtocolVersion)); pv != "" {
			w.Header().Set(HeaderProtocolVersion, NegotiateProtocolVersion(pv))
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}

	// Mint a Streamable HTTP session on successful initialize.
	if req.Method == "initialize" && resp.Error == nil {
		negotiated := ProtocolVersionLatest
		if initRes, ok := resp.Result.(InitializeResult); ok && initRes.ProtocolVersion != "" {
			negotiated = initRes.ProtocolVersion
		}
		sessID := generateSessionID()
		sess := newSession(sessID, negotiated, true)
		h.server.registerSession(sess)
		w.Header().Set(HeaderSessionID, sessID)
		w.Header().Set(HeaderProtocolVersion, negotiated)
	} else if activeSess != nil {
		w.Header().Set(HeaderSessionID, activeSess.ID)
		w.Header().Set(HeaderProtocolVersion, activeSess.protocolVersion())
	} else if pv := strings.TrimSpace(r.Header.Get(HeaderProtocolVersion)); pv != "" {
		w.Header().Set(HeaderProtocolVersion, NegotiateProtocolVersion(pv))
	} else {
		w.Header().Set(HeaderProtocolVersion, ProtocolVersionLatest)
	}

	respBytes, err := json.Marshal(resp)
	if err != nil {
		http.Error(w, "internal server error: "+err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(respBytes)
}
