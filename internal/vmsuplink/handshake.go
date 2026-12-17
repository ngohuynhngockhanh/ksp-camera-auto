package vmsuplink

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// UplinkProtocolVersion matches ksp-vms-desktop/internal/boxclient.UplinkProtocolVersion byte-for-byte.
	UplinkProtocolVersion = "ksp-vms-uplink/1"
	// CanonicalPrefix is the exact Ed25519 signing domain separator.
	CanonicalPrefix = "kspvms-v1"
	// PairingTokenPrefix prefixes all box-issued pairing tokens.
	PairingTokenPrefix = "kspvms_"
	// DefaultSessionTTLHours is the default Bearer session lifetime (12 hours).
	DefaultSessionTTLHours = 12
)

// DefaultCapabilities lists the uplink features exposed by this kspcam node.
var DefaultCapabilities = []string{
	"live_fmp4",
	"live_ws",
	"events_sse",
	"snapshot",
	"ptz",
	"talk_ws",
	"deterrence",
	"playback",
	"recordings",
}

// Sentinel errors returned by Service handshake and Bearer auth checks.
var (
	ErrPairingNotConfigured = errors.New("vmsuplink: no active pairing token configured")
	ErrPairingTokenInvalid  = errors.New("vmsuplink: invalid pairing token")
	ErrPairingTokenExpired  = errors.New("vmsuplink: pairing token expired")
	ErrInvalidNonce         = errors.New("vmsuplink: nonce must be 8..128 characters")
	ErrQueryTokenForbidden  = errors.New("vmsuplink: query-string token auth is strictly forbidden; use Authorization: Bearer header")
	ErrMissingBearerToken   = errors.New("vmsuplink: missing Authorization: Bearer token")
	ErrInvalidSessionToken  = errors.New("vmsuplink: invalid or expired VMS session token")
)

// CanonicalHandshakePayload constructs the exact canonical signing payload verified by
// ksp-vms-desktop/internal/boxclient/attest.go:
//
//	"kspvms-v1|" + box_id + "|" + machine_id + "|" + nonce + "|" + strconv.FormatInt(ts, 10)
func CanonicalHandshakePayload(boxID, machineID, nonce string, ts int64) []byte {
	return []byte(CanonicalPrefix + "|" + boxID + "|" + machineID + "|" + nonce + "|" + strconv.FormatInt(ts, 10))
}

// PairTokenInfo is returned by POST/GET /api/vms/pair-token (Box Admin ONLY).
// PairingToken is populated ONLY when freshly minted via POST; GET never echoes it.
type PairTokenInfo struct {
	BoxID            string `json:"box_id"`
	BoxName          string `json:"box_name"`
	MachineID        string `json:"machine_id"`
	BoxPubKeyEd25519 string `json:"box_pubkey_ed25519"`
	HasToken         bool   `json:"has_token"`
	PairingToken     string `json:"pairing_token,omitempty"`
	Label            string `json:"label,omitempty"`
	ExpiresAt        int64  `json:"expires_at"` // 0 = persistent rotatable token
	ActiveSessions   int    `json:"active_sessions"`
}

// HandshakeRequest matches ksp-vms-desktop/internal/boxclient.HandshakeRequest.
type HandshakeRequest struct {
	ClientID     string `json:"client_id"`
	ClientName   string `json:"client_name"`
	Nonce        string `json:"nonce"`
	PairingToken string `json:"pairing_token"`
}

// HandshakeResponse matches ksp-vms-desktop/internal/boxclient.HandshakeResponse
// byte-for-byte (with signature_ed25519 alias mirroring sig_ed25519).
type HandshakeResponse struct {
	Protocol         string   `json:"protocol"`
	BoxID            string   `json:"box_id"`
	BoxName          string   `json:"box_name"`
	MachineID        string   `json:"machine_id"`
	HWClass          string   `json:"hw_class"`
	KspcamVersion    string   `json:"kspcam_version"`
	BoxPubKeyEd25519 string   `json:"box_pubkey_ed25519"`
	BoxCert          string   `json:"box_cert,omitempty"`
	Nonce            string   `json:"nonce"`
	TS               int64    `json:"ts"`
	SigEd25519       string   `json:"sig_ed25519"`
	SignatureEd25519 string   `json:"signature_ed25519"`
	SessionToken     string   `json:"session_token"`
	ExpiresAt        int64    `json:"expires_at"`
	Capabilities     []string `json:"capabilities"`
}

// SessionClaims encodes the HMAC-SHA256 authenticated claims inside a VMS session token.
type SessionClaims struct {
	SessionID  string `json:"sid"`
	ClientID   string `json:"cid"`
	ClientName string `json:"cname,omitempty"`
	BoxID      string `json:"box"`
	IssuedAt   int64  `json:"iat"`
	ExpiresAt  int64  `json:"exp"`
}

// StatusSnapshot is a strictly read-only summary safe for UI and MCP tools.
// It NEVER contains pairing tokens, session tokens, or Ed25519 private keys.
type StatusSnapshot struct {
	Enabled           bool     `json:"enabled"`
	BoxID             string   `json:"box_id"`
	BoxName           string   `json:"box_name"`
	MachineID         string   `json:"machine_id"`
	HWClass           string   `json:"hw_class"`
	KspcamVersion     string   `json:"kspcam_version"`
	BoxPubKeyEd25519  string   `json:"box_pubkey_ed25519"`
	PubKeyFingerprint string   `json:"pubkey_fingerprint"`
	HasPairingToken   bool     `json:"has_pairing_token"`
	HasBoxCert        bool     `json:"has_box_cert"`
	ActiveSessions    int      `json:"active_sessions"`
	SessionTTLHours   int      `json:"session_ttl_hours"`
	Capabilities      []string `json:"capabilities"`
}

// ServiceOptions initializes a VMS uplink Service.
type ServiceOptions struct {
	Identity         Identity
	Enabled          bool
	KspcamVersion    string
	InitialToken     string // decrypted pairing token loaded from config.yaml (if any)
	SessionTTLHours  int
	HMACKey          []byte // optional 32-byte HMAC secret (random if omitted)
	SavePairingToken func(token string) error
	NowFunc          func() time.Time
}

type activeSession struct {
	claims SessionClaims
}

// Service manages VMS Uplink pairing tokens, Ed25519 challenge-response handshakes,
// and 12h HMAC-SHA256 Bearer session verification.
type Service struct {
	id               Identity
	enabled          bool
	version          string
	sessionTTL       time.Duration
	hmacKey          []byte
	savePairingToken func(token string) error
	nowFunc          func() time.Time

	mu           sync.RWMutex
	pairingToken string
	pairingExp   time.Time // zero = persistent rotatable
	pairingLabel string
	sessions     map[string]activeSession
}

// NewService constructs a VMS uplink Service.
func NewService(opts ServiceOptions) (*Service, error) {
	if len(opts.Identity.PrivKey) != ed25519.PrivateKeySize || len(opts.Identity.PubKey) != ed25519.PublicKeySize {
		return nil, errors.New("vmsuplink: valid Ed25519 identity is required")
	}
	ttlHours := opts.SessionTTLHours
	if ttlHours <= 0 {
		ttlHours = DefaultSessionTTLHours
	}
	hmacKey := make([]byte, 32)
	if len(opts.HMACKey) >= 32 {
		copy(hmacKey, opts.HMACKey[:32])
	} else {
		if _, err := rand.Read(hmacKey); err != nil {
			return nil, fmt.Errorf("vmsuplink: generate hmac key: %w", err)
		}
	}
	nowFn := opts.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}
	ver := strings.TrimSpace(opts.KspcamVersion)
	if ver == "" {
		ver = "v2.0.0"
	}

	return &Service{
		id:               opts.Identity,
		enabled:          opts.Enabled,
		version:          ver,
		sessionTTL:       time.Duration(ttlHours) * time.Hour,
		hmacKey:          hmacKey,
		savePairingToken: opts.SavePairingToken,
		nowFunc:          nowFn,
		pairingToken:     strings.TrimSpace(opts.InitialToken),
		sessions:         make(map[string]activeSession),
	}, nil
}

// Identity returns the box's immutable cryptographic & hardware identity.
func (s *Service) Identity() Identity {
	return s.id
}

// MintPairingToken generates a new high-entropy pairing token (`kspvms_<32-hex>`),
// replaces any previous pairing token, optionally persists it encrypted at rest,
// and returns the token once for Box Web Admin display.
func (s *Service) MintPairingToken(ttlMinutes int, label string) (PairTokenInfo, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return PairTokenInfo{}, fmt.Errorf("vmsuplink: generate pairing token: %w", err)
	}
	tok := PairingTokenPrefix + hex.EncodeToString(raw)

	now := s.nowFunc()
	var exp time.Time
	var expUnix int64
	if ttlMinutes > 0 {
		exp = now.Add(time.Duration(ttlMinutes) * time.Minute)
		expUnix = exp.Unix()
	}

	if s.savePairingToken != nil {
		if err := s.savePairingToken(tok); err != nil {
			return PairTokenInfo{}, fmt.Errorf("vmsuplink: persist pairing token: %w", err)
		}
	}

	s.mu.Lock()
	s.pairingToken = tok
	s.pairingExp = exp
	s.pairingLabel = strings.TrimSpace(label)
	s.pruneExpiredLocked(now)
	active := len(s.sessions)
	s.mu.Unlock()

	return PairTokenInfo{
		BoxID:            s.id.BoxID,
		BoxName:          s.id.BoxName,
		MachineID:        s.id.MachineID,
		BoxPubKeyEd25519: s.id.PubKeyEd25519B64,
		HasToken:         true,
		PairingToken:     tok,
		Label:            strings.TrimSpace(label),
		ExpiresAt:        expUnix,
		ActiveSessions:   active,
	}, nil
}

// PairingInfo returns current pairing metadata WITHOUT ever echoing the secret token.
func (s *Service) PairingInfo() PairTokenInfo {
	now := s.nowFunc()
	s.mu.Lock()
	s.pruneExpiredLocked(now)
	hasTok := s.pairingToken != "" && (s.pairingExp.IsZero() || now.Before(s.pairingExp))
	var expUnix int64
	if hasTok && !s.pairingExp.IsZero() {
		expUnix = s.pairingExp.Unix()
	}
	label := s.pairingLabel
	active := len(s.sessions)
	s.mu.Unlock()

	return PairTokenInfo{
		BoxID:            s.id.BoxID,
		BoxName:          s.id.BoxName,
		MachineID:        s.id.MachineID,
		BoxPubKeyEd25519: s.id.PubKeyEd25519B64,
		HasToken:         hasTok,
		Label:            label,
		ExpiresAt:        expUnix,
		ActiveSessions:   active,
	}
}

// RevokePairingToken clears the pairing token and invalidates all active VMS sessions.
func (s *Service) RevokePairingToken() error {
	if s.savePairingToken != nil {
		if err := s.savePairingToken(""); err != nil {
			return fmt.Errorf("vmsuplink: revoke persisted pairing token: %w", err)
		}
	}
	s.mu.Lock()
	s.pairingToken = ""
	s.pairingExp = time.Time{}
	s.pairingLabel = ""
	s.sessions = make(map[string]activeSession)
	s.mu.Unlock()
	return nil
}

// Handshake validates the pairing token in constant time, signs the canonical
// hardware attestation payload using the box's Ed25519 private key, and issues
// a 12-hour HMAC-SHA256 session token.
func (s *Service) Handshake(req HandshakeRequest) (HandshakeResponse, error) {
	nonce := strings.TrimSpace(req.Nonce)
	if len(nonce) < 8 || len(nonce) > 128 {
		return HandshakeResponse{}, ErrInvalidNonce
	}
	provided := strings.TrimSpace(req.PairingToken)
	if provided == "" {
		return HandshakeResponse{}, ErrPairingTokenInvalid
	}

	now := s.nowFunc()

	s.mu.Lock()
	activeToken := s.pairingToken
	tokExp := s.pairingExp
	s.pruneExpiredLocked(now)
	s.mu.Unlock()

	if activeToken == "" {
		return HandshakeResponse{}, ErrPairingNotConfigured
	}
	if !tokExp.IsZero() && now.After(tokExp) {
		return HandshakeResponse{}, ErrPairingTokenExpired
	}
	if subtle.ConstantTimeCompare([]byte(provided), []byte(activeToken)) != 1 {
		return HandshakeResponse{}, ErrPairingTokenInvalid
	}

	ts := now.Unix()
	canonical := CanonicalHandshakePayload(s.id.BoxID, s.id.MachineID, nonce, ts)
	sig := ed25519.Sign(s.id.PrivKey, canonical)
	sigB64 := base64.StdEncoding.EncodeToString(sig)

	sidRaw := make([]byte, 16)
	if _, err := rand.Read(sidRaw); err != nil {
		return HandshakeResponse{}, fmt.Errorf("vmsuplink: generate session id: %w", err)
	}
	exp := now.Add(s.sessionTTL)
	claims := SessionClaims{
		SessionID:  hex.EncodeToString(sidRaw),
		ClientID:   firstNonEmpty(req.ClientID, "ksp-vms-client"),
		ClientName: strings.TrimSpace(req.ClientName),
		BoxID:      s.id.BoxID,
		IssuedAt:   ts,
		ExpiresAt:  exp.Unix(),
	}
	sessTok, err := s.signSessionClaims(claims)
	if err != nil {
		return HandshakeResponse{}, err
	}

	s.mu.Lock()
	// Bound in-memory sessions table against flood while keeping recent clients.
	if len(s.sessions) >= 256 {
		s.pruneExpiredLocked(now)
		if len(s.sessions) >= 256 {
			for k := range s.sessions {
				delete(s.sessions, k)
				break
			}
		}
	}
	s.sessions[claims.SessionID] = activeSession{claims: claims}
	s.mu.Unlock()

	caps := append([]string(nil), DefaultCapabilities...)
	return HandshakeResponse{
		Protocol:         UplinkProtocolVersion,
		BoxID:            s.id.BoxID,
		BoxName:          s.id.BoxName,
		MachineID:        s.id.MachineID,
		HWClass:          s.id.HWClass,
		KspcamVersion:    s.version,
		BoxPubKeyEd25519: s.id.PubKeyEd25519B64,
		BoxCert:          s.id.BoxCertB64,
		Nonce:            nonce,
		TS:               ts,
		SigEd25519:       sigB64,
		SignatureEd25519: sigB64,
		SessionToken:     sessTok,
		ExpiresAt:        exp.Unix(),
		Capabilities:     caps,
	}, nil
}

func (s *Service) signSessionClaims(claims SessionClaims) (string, error) {
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, s.hmacKey)
	_, _ = mac.Write([]byte(payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payloadB64 + "." + sigB64, nil
}

// VerifySessionToken validates an HMAC-SHA256 session token and checks active/expiry state.
func (s *Service) VerifySessionToken(token string) (*SessionClaims, error) {
	token = strings.TrimSpace(token)
	dot := strings.IndexByte(token, '.')
	if dot <= 0 || dot >= len(token)-1 {
		return nil, ErrInvalidSessionToken
	}
	payloadB64 := token[:dot]
	sigB64 := token[dot+1:]

	gotSig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil || len(gotSig) != sha256.Size {
		return nil, ErrInvalidSessionToken
	}
	mac := hmac.New(sha256.New, s.hmacKey)
	_, _ = mac.Write([]byte(payloadB64))
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(gotSig, expectedSig) {
		return nil, ErrInvalidSessionToken
	}

	rawJSON, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, ErrInvalidSessionToken
	}
	var claims SessionClaims
	if err := json.Unmarshal(rawJSON, &claims); err != nil {
		return nil, ErrInvalidSessionToken
	}
	if claims.BoxID != s.id.BoxID || claims.SessionID == "" {
		return nil, ErrInvalidSessionToken
	}
	nowUnix := s.nowFunc().Unix()
	if claims.ExpiresAt <= nowUnix {
		s.mu.Lock()
		delete(s.sessions, claims.SessionID)
		s.mu.Unlock()
		return nil, ErrInvalidSessionToken
	}

	s.mu.RLock()
	_, active := s.sessions[claims.SessionID]
	s.mu.RUnlock()
	if !active {
		return nil, ErrInvalidSessionToken
	}
	return &claims, nil
}

// ExtractBearerToken enforces Bearer-header-only authentication and STRICTLY
// rejects any ?token=, ?access_token=, or ?session_token= query parameter.
func ExtractBearerToken(r *http.Request) (string, error) {
	if r == nil {
		return "", ErrMissingBearerToken
	}
	q := r.URL.Query()
	if q.Has("token") || q.Has("access_token") || q.Has("session_token") {
		return "", ErrQueryTokenForbidden
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 8 || !strings.EqualFold(auth[:7], "Bearer ") {
		return "", ErrMissingBearerToken
	}
	tok := strings.TrimSpace(auth[7:])
	if tok == "" {
		return "", ErrMissingBearerToken
	}
	return tok, nil
}

type sessionClaimsCtxKey struct{}

// ClaimsFromContext retrieves verified VMS SessionClaims stored by RequireSession.
func ClaimsFromContext(ctx context.Context) (*SessionClaims, bool) {
	if ctx == nil {
		return nil, false
	}
	c, ok := ctx.Value(sessionClaimsCtxKey{}).(*SessionClaims)
	return c, ok && c != nil
}

// RequireSession wraps next with strict Authorization: Bearer VMS session auth,
// rejecting ?token= query parameters with HTTP 401 Unauthorized.
func (s *Service) RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, err := ExtractBearerToken(r)
		if err != nil {
			writeVMSError(w, http.StatusUnauthorized, err.Error())
			return
		}
		claims, err := s.VerifySessionToken(tok)
		if err != nil {
			writeVMSError(w, http.StatusUnauthorized, err.Error())
			return
		}
		ctx := context.WithValue(r.Context(), sessionClaimsCtxKey{}, claims)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Status returns a read-only, secret-free summary safe for MCP tools and dashboards.
func (s *Service) Status() StatusSnapshot {
	now := s.nowFunc()
	s.mu.Lock()
	s.pruneExpiredLocked(now)
	hasTok := s.pairingToken != "" && (s.pairingExp.IsZero() || now.Before(s.pairingExp))
	active := len(s.sessions)
	s.mu.Unlock()

	return StatusSnapshot{
		Enabled:           s.enabled,
		BoxID:             s.id.BoxID,
		BoxName:           s.id.BoxName,
		MachineID:         s.id.MachineID,
		HWClass:           s.id.HWClass,
		KspcamVersion:     s.version,
		BoxPubKeyEd25519:  s.id.PubKeyEd25519B64,
		PubKeyFingerprint: s.id.PubKeyFingerprint,
		HasPairingToken:   hasTok,
		HasBoxCert:        s.id.BoxCertB64 != "",
		ActiveSessions:    active,
		SessionTTLHours:   int(s.sessionTTL / time.Hour),
		Capabilities:      append([]string(nil), DefaultCapabilities...),
	}
}

func (s *Service) pruneExpiredLocked(now time.Time) {
	nowUnix := now.Unix()
	for sid, sess := range s.sessions {
		if sess.claims.ExpiresAt <= nowUnix {
			delete(s.sessions, sid)
		}
	}
}

func writeVMSError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
