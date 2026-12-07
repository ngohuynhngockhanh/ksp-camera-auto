package uniview

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"strings"
	"sync"
)

const digestPrefetchPath = "/LAPI/V1.0/System/DeviceBasicInfo"

// DigestChallenge represents parsed parameters from an RFC 2617 / RFC 7616
// WWW-Authenticate: Digest header.
type DigestChallenge struct {
	Realm     string
	Domain    string
	Nonce     string
	Opaque    string
	Stale     bool
	Algorithm string // MD5, MD5-sess, SHA-256, SHA-256-sess
	Qop       string // raw comma-separated list, e.g. "auth" or "auth,auth-int"
	Charset   string
}

// ParseDigestChallenges parses all Digest challenges from one or more
// WWW-Authenticate header values. RFC 7616 servers (including modern Uniview
// firmware) may advertise both SHA-256 and MD5 challenges; SelectBestChallenge
// prefers SHA-256 over MD5.
func ParseDigestChallenges(headers []string) []DigestChallenge {
	var out []DigestChallenge
	for _, raw := range headers {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		// Split potential comma-concatenated challenges (e.g. "Digest ..., Digest ...").
		parts := splitDigestHeaderSegments(raw)
		for _, seg := range parts {
			ch, ok := parseSingleDigestChallenge(seg)
			if ok {
				out = append(out, ch)
			}
		}
	}
	return out
}

// SelectBestChallenge picks the strongest supported Digest challenge from headers.
// Preference order: SHA-256 > SHA-256-sess > MD5 > MD5-sess.
func SelectBestChallenge(headers []string) (DigestChallenge, bool) {
	list := ParseDigestChallenges(headers)
	if len(list) == 0 {
		return DigestChallenge{}, false
	}
	best := list[0]
	bestRank := digestAlgorithmRank(best.Algorithm)
	for _, ch := range list[1:] {
		if r := digestAlgorithmRank(ch.Algorithm); r > bestRank {
			best = ch
			bestRank = r
		}
	}
	return best, true
}

func digestAlgorithmRank(alg string) int {
	switch normalizeDigestAlgorithm(alg) {
	case "SHA-256":
		return 4
	case "SHA-256-SESS":
		return 3
	case "MD5":
		return 2
	case "MD5-SESS":
		return 1
	default:
		return 0
	}
}

func normalizeDigestAlgorithm(alg string) string {
	s := strings.ToUpper(strings.TrimSpace(alg))
	switch s {
	case "", "MD5":
		return "MD5"
	case "MD5-SESS":
		return "MD5-SESS"
	case "SHA-256", "SHA256":
		return "SHA-256"
	case "SHA-256-SESS", "SHA256-SESS":
		return "SHA-256-SESS"
	default:
		return s
	}
}

func canonicalDigestAlgorithmHeader(alg string) string {
	switch normalizeDigestAlgorithm(alg) {
	case "MD5-SESS":
		return "MD5-sess"
	case "SHA-256":
		return "SHA-256"
	case "SHA-256-SESS":
		return "SHA-256-sess"
	default:
		return "MD5"
	}
}

// splitDigestHeaderSegments separates comma-joined WWW-Authenticate challenges
// without splitting inside quoted strings or between key=value parameters.
func splitDigestHeaderSegments(raw string) []string {
	var segments []string
	inQuote := false
	escaped := false
	start := 0
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if escaped {
			escaped = false
			continue
		}
		if inQuote {
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inQuote = false
			}
			continue
		}
		if ch == '"' {
			inQuote = true
			continue
		}
		if ch == ',' {
			rest := strings.TrimLeft(raw[i+1:], " \t")
			if hasSchemePrefix(rest) {
				segments = append(segments, strings.TrimSpace(raw[start:i]))
				start = i + 1
			}
		}
	}
	if tail := strings.TrimSpace(raw[start:]); tail != "" {
		segments = append(segments, tail)
	}
	return segments
}

func hasSchemePrefix(s string) bool {
	if len(s) < 6 {
		return false
	}
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "digest ") || strings.HasPrefix(lower, "basic ") || strings.HasPrefix(lower, "bearer ")
}

func parseSingleDigestChallenge(raw string) (DigestChallenge, bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) < 7 || !strings.EqualFold(raw[:6], "digest") || (raw[6] != ' ' && raw[6] != '\t') {
		return DigestChallenge{}, false
	}
	rest := strings.TrimSpace(raw[6:])
	var ch DigestChallenge
	i := 0
	n := len(rest)
	for i < n {
		for i < n && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == ',') {
			i++
		}
		if i >= n {
			break
		}
		keyStart := i
		for i < n && rest[i] != '=' && rest[i] != ',' {
			i++
		}
		key := strings.ToLower(strings.TrimSpace(rest[keyStart:i]))
		if i >= n || rest[i] != '=' {
			for i < n && rest[i] != ',' {
				i++
			}
			continue
		}
		i++ // skip '='
		for i < n && (rest[i] == ' ' || rest[i] == '\t') {
			i++
		}
		var val string
		if i < n && rest[i] == '"' {
			i++ // skip opening quote
			var sb strings.Builder
			for i < n {
				if rest[i] == '\\' && i+1 < n {
					sb.WriteByte(rest[i+1])
					i += 2
					continue
				}
				if rest[i] == '"' {
					i++
					break
				}
				sb.WriteByte(rest[i])
				i++
			}
			val = sb.String()
		} else {
			valStart := i
			for i < n && rest[i] != ',' {
				i++
			}
			val = strings.TrimSpace(rest[valStart:i])
		}
		switch key {
		case "realm":
			ch.Realm = val
		case "domain":
			ch.Domain = val
		case "nonce":
			ch.Nonce = val
		case "opaque":
			ch.Opaque = val
		case "stale":
			ch.Stale = strings.EqualFold(val, "true")
		case "algorithm":
			ch.Algorithm = val
		case "qop":
			ch.Qop = val
		case "charset":
			ch.Charset = val
		}
	}
	if ch.Nonce == "" {
		return DigestChallenge{}, false
	}
	return ch, true
}

func selectDigestQop(qopList string) string {
	if strings.TrimSpace(qopList) == "" {
		return ""
	}
	for _, tok := range strings.Split(qopList, ",") {
		if strings.EqualFold(strings.TrimSpace(tok), "auth") {
			return "auth"
		}
	}
	return ""
}

func digestHashHex(alg, data string) (string, error) {
	var h hash.Hash
	switch normalizeDigestAlgorithm(alg) {
	case "MD5", "MD5-SESS":
		h = md5.New()
	case "SHA-256", "SHA-256-SESS":
		h = sha256.New()
	default:
		return "", fmt.Errorf("uniview: unsupported digest algorithm %q", alg)
	}
	_, _ = io.WriteString(h, data)
	return hex.EncodeToString(h.Sum(nil)), nil
}

func randomCnonce() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "0a4f113b7e2c901d"
	}
	return hex.EncodeToString(b[:])
}

func escapeDigestQuoted(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

// BuildDigestAuthorization computes an RFC 2617 / RFC 7616 Authorization header
// for MD5, MD5-sess, SHA-256, and SHA-256-sess, supporting both qop=auth and
// legacy no-qop challenges.
func BuildDigestAuthorization(ch DigestChallenge, user, secret, method, uri string, nc uint32, cnonce string) (string, error) {
	normAlg := normalizeDigestAlgorithm(ch.Algorithm)
	ha1, err := digestHashHex(normAlg, user+":"+ch.Realm+":"+secret)
	if err != nil {
		return "", err
	}
	qop := selectDigestQop(ch.Qop)
	if (normAlg == "MD5-SESS" || normAlg == "SHA-256-SESS") || qop != "" {
		if cnonce == "" {
			cnonce = randomCnonce()
		}
	}
	if normAlg == "MD5-SESS" || normAlg == "SHA-256-SESS" {
		ha1, err = digestHashHex(normAlg, ha1+":"+ch.Nonce+":"+cnonce)
		if err != nil {
			return "", err
		}
	}
	ha2, err := digestHashHex(normAlg, method+":"+uri)
	if err != nil {
		return "", err
	}

	var resp string
	ncStr := fmt.Sprintf("%08x", nc)
	if qop != "" {
		resp, err = digestHashHex(normAlg, ha1+":"+ch.Nonce+":"+ncStr+":"+cnonce+":"+qop+":"+ha2)
	} else {
		resp, err = digestHashHex(normAlg, ha1+":"+ch.Nonce+":"+ha2)
	}
	if err != nil {
		return "", err
	}

	var sb strings.Builder
	sb.WriteString(`Digest username="`)
	sb.WriteString(escapeDigestQuoted(user))
	sb.WriteString(`", realm="`)
	sb.WriteString(escapeDigestQuoted(ch.Realm))
	sb.WriteString(`", nonce="`)
	sb.WriteString(escapeDigestQuoted(ch.Nonce))
	sb.WriteString(`", uri="`)
	sb.WriteString(escapeDigestQuoted(uri))
	sb.WriteString(`", response="`)
	sb.WriteString(resp)
	sb.WriteByte('"')

	if ch.Algorithm != "" {
		sb.WriteString(", algorithm=")
		sb.WriteString(canonicalDigestAlgorithmHeader(ch.Algorithm))
	}
	if ch.Opaque != "" {
		sb.WriteString(`, opaque="`)
		sb.WriteString(escapeDigestQuoted(ch.Opaque))
		sb.WriteByte('"')
	}
	if qop != "" {
		sb.WriteString(", qop=")
		sb.WriteString(qop)
		sb.WriteString(", nc=")
		sb.WriteString(ncStr)
		sb.WriteString(`, cnonce="`)
		sb.WriteString(escapeDigestQuoted(cnonce))
		sb.WriteByte('"')
	}
	return sb.String(), nil
}

type cachedHostChallenge struct {
	challenge DigestChallenge
	nc        uint32
}

// digestTransport is a pure-Go RFC 2617/7616 HTTP Digest RoundTripper with
// per-host challenge caching, atomic nc progression, lightweight challenge
// prefetch before first PUT/POST/DELETE, and single stale-nonce retry.
type digestTransport struct {
	base http.RoundTripper

	mu         sync.Mutex
	user       string
	secret     string
	challenges map[string]*cachedHostChallenge
}

func newDigestTransport(base http.RoundTripper, user, secret string) *digestTransport {
	if base == nil {
		base = http.DefaultTransport
	}
	return &digestTransport{
		base:       base,
		user:       user,
		secret:     secret,
		challenges: make(map[string]*cachedHostChallenge),
	}
}

func (dt *digestTransport) setCredentials(user, secret string) {
	dt.mu.Lock()
	dt.user = user
	dt.secret = secret
	dt.challenges = make(map[string]*cachedHostChallenge)
	dt.mu.Unlock()
}

func (dt *digestTransport) resetChallenges() {
	dt.mu.Lock()
	dt.challenges = make(map[string]*cachedHostChallenge)
	dt.mu.Unlock()
}

func (dt *digestTransport) setBase(base http.RoundTripper) {
	if base == nil {
		return
	}
	dt.mu.Lock()
	dt.base = base
	dt.mu.Unlock()
}

func (dt *digestTransport) getBase() http.RoundTripper {
	dt.mu.Lock()
	b := dt.base
	dt.mu.Unlock()
	return b
}

func (dt *digestTransport) creds() (string, string) {
	dt.mu.Lock()
	u, s := dt.user, dt.secret
	dt.mu.Unlock()
	return u, s
}

func (dt *digestTransport) nextChallenge(hostKey string) (DigestChallenge, uint32, bool) {
	dt.mu.Lock()
	defer dt.mu.Unlock()
	entry, ok := dt.challenges[hostKey]
	if !ok || entry == nil || entry.challenge.Nonce == "" {
		return DigestChallenge{}, 0, false
	}
	entry.nc++
	return entry.challenge, entry.nc, true
}

func (dt *digestTransport) storeChallenge(hostKey string, ch DigestChallenge) uint32 {
	dt.mu.Lock()
	defer dt.mu.Unlock()
	dt.challenges[hostKey] = &cachedHostChallenge{
		challenge: ch,
		nc:        1,
	}
	return 1
}

// prefetchChallenge issues a lightweight unauthenticated GET to DeviceBasicInfo
// before a write request (POST/PUT/DELETE) so Uniview NVRs don't reset the TCP
// connection mid-body when returning 401 Digest.
func (dt *digestTransport) prefetchChallenge(ctx context.Context, scheme, host string) {
	prefetchURL := scheme + "://" + host + digestPrefetchPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, prefetchURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "application/json")
	resp, err := dt.getBase().RoundTrip(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		if ch, ok := SelectBestChallenge(resp.Header.Values("WWW-Authenticate")); ok {
			dt.mu.Lock()
			dt.challenges[host] = &cachedHostChallenge{challenge: ch, nc: 0}
			dt.mu.Unlock()
		}
	}
}

func cloneRequestWithBody(req *http.Request, bodyBytes []byte) *http.Request {
	cp := req.Clone(req.Context())
	if bodyBytes != nil {
		cp.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		cp.ContentLength = int64(len(bodyBytes))
	} else {
		cp.Body = nil
		cp.ContentLength = 0
	}
	return cp
}

func drainAndClose(r io.ReadCloser) {
	if r == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r, 16*1024))
	_ = r.Close()
}

// RoundTrip executes req with RFC 2617/7616 Digest authentication.
func (dt *digestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := dt.getBase()
	user, secret := dt.creds()
	if user == "" && secret == "" {
		return base.RoundTrip(req)
	}

	var bodyBytes []byte
	if req.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("uniview: read request body: %w", err)
		}
	}

	hostKey := req.URL.Host
	reqURI := req.URL.RequestURI()

	// Prefetch challenge before first mutating request to prevent body-write RSTs.
	isWrite := req.Method != http.MethodGet && req.Method != http.MethodHead
	ch, nc, hasCached := dt.nextChallenge(hostKey)
	if !hasCached && isWrite {
		dt.prefetchChallenge(req.Context(), req.URL.Scheme, hostKey)
		ch, nc, hasCached = dt.nextChallenge(hostKey)
	}

	attempt1 := cloneRequestWithBody(req, bodyBytes)
	sentAuth := false
	if hasCached {
		authHdr, err := BuildDigestAuthorization(ch, user, secret, req.Method, reqURI, nc, randomCnonce())
		if err == nil {
			attempt1.Header.Set("Authorization", authHdr)
			sentAuth = true
		}
	}

	resp, err := base.RoundTrip(attempt1)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return resp, nil
	}

	nextCh, ok := SelectBestChallenge(resp.Header.Values("WWW-Authenticate"))
	if !ok {
		return resp, nil
	}

	// If we already authenticated with a fresh challenge (nc==1 or same nonce)
	// and the server did not flag stale=true, stop immediately to avoid lockout.
	if sentAuth && !nextCh.Stale && (nextCh.Nonce == ch.Nonce || nc == 1) {
		return resp, nil
	}

	// Single retry using the fresh challenge.
	drainAndClose(resp.Body)
	retryNC := dt.storeChallenge(hostKey, nextCh)
	authHdr, err := BuildDigestAuthorization(nextCh, user, secret, req.Method, reqURI, retryNC, randomCnonce())
	if err != nil {
		return nil, err
	}
	attempt2 := cloneRequestWithBody(req, bodyBytes)
	attempt2.Header.Set("Authorization", authHdr)
	return base.RoundTrip(attempt2)
}
