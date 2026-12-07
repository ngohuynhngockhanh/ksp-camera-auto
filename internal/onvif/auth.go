package onvif

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

// buildWSSEHeader constructs an OASIS WS-Security 1.0 UsernameToken header
// with SHA-1 PasswordDigest = Base64(SHA1(nonce_raw + created + secret)).
func buildWSSEHeader(user, secret string, now time.Time) (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	created := now.UTC().Format("2006-01-02T15:04:05Z")
	h := sha1.New()
	h.Write(nonce[:])
	h.Write([]byte(created))
	h.Write([]byte(secret))
	digestB64 := base64.StdEncoding.EncodeToString(h.Sum(nil))
	nonceB64 := base64.StdEncoding.EncodeToString(nonce[:])

	return fmt.Sprintf(
		`<s:Header><Security s:mustUnderstand="1" xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd">`+
			`<UsernameToken>`+
			`<Username>%s</Username>`+
			`<Password Type="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest">%s</Password>`+
			`<Nonce EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary">%s</Nonce>`+
			`<Created xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">%s</Created>`+
			`</UsernameToken></Security></s:Header>`,
		xmlEscapeText(user), digestB64, nonceB64, created,
	), nil
}

// ClockOffset returns the cached (cameraUTC - localUTC) clock offset used to
// stamp WS-UsernameToken Created timestamps.
func (c *Client) ClockOffset() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clockOffset
}

func (c *Client) hasClockOffsetSynced() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clockSynced
}

func (c *Client) ensureClockSynced(ctx context.Context) {
	c.mu.Lock()
	synced := c.clockSynced
	c.mu.Unlock()
	if synced {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _ = c.SyncClock(sctx)
}

// SyncClock issues an unauthenticated Device.GetSystemDateAndTime request to
// measure the camera's UTC clock offset relative to the host before sending
// authenticated WS-UsernameToken calls. Prevents ter:NotAuthorized lockouts on
// clock-drifted cameras (verified live on Dahua/Imou and HeroSpeed cameras).
func (c *Client) SyncClock(ctx context.Context) (time.Duration, error) {
	paths := []string{"/onvif/device_service", "/onvif"}
	if xaddr, ok := c.cachedServiceXAddr(NSDevice); ok && xaddr != "" {
		// Use discovered device endpoint first if already known.
		return c.syncClockAtURL(ctx, xaddr)
	}
	base := c.BaseURL()
	var lastErr error
	for _, p := range paths {
		off, err := c.syncClockAtURL(ctx, base+p)
		if err == nil {
			return off, nil
		}
		lastErr = err
		if !isHTTPNotFound(err) {
			break
		}
	}
	// Mark synced even on failure so unauth-blocking cameras aren't hit twice per call.
	c.mu.Lock()
	c.clockSynced = true
	c.mu.Unlock()
	return 0, lastErr
}

func (c *Client) syncClockAtURL(ctx context.Context, targetURL string) (time.Duration, error) {
	t0 := time.Now().UTC()
	envelope := soapEnvelopePrefix + `<s:Body><tds:GetSystemDateAndTime/></s:Body></s:Envelope>`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, strings.NewReader(envelope))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")
	resp, err := c.getHTTPClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return 0, err
	}
	t1 := time.Now().UTC()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return 0, &SOAPError{Path: req.URL.RequestURI(), StatusCode: resp.StatusCode}
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("onvif syncClock HTTP %d", resp.StatusCode)
	}
	if _, _, isFault := parseSOAPFault(data); isFault {
		return 0, fmt.Errorf("onvif syncClock SOAP fault")
	}

	dt, err := parseSystemDateAndTimeXML(data)
	if err != nil {
		return 0, err
	}
	if dt.UTCTime.IsZero() {
		return 0, fmt.Errorf("onvif syncClock: missing UTCDateTime")
	}
	localMid := t0.Add(t1.Sub(t0) / 2)
	offset := dt.UTCTime.Sub(localMid)

	c.mu.Lock()
	c.clockOffset = offset
	c.clockSynced = true
	if dt.OffsetMinutes != 0 || dt.POSIXTZ != "" {
		c.devLoc = time.FixedZone(fmt.Sprintf("ONVIF%+03d:%02d", dt.OffsetMinutes/60, absInt(dt.OffsetMinutes%60)), dt.OffsetMinutes*60)
	}
	c.mu.Unlock()
	return offset, nil
}

// --- RFC 2617 / RFC 7616 HTTP Digest Authentication (MD5, MD5-sess, SHA-256, SHA-256-sess) ---

type digestChallenge struct {
	Realm     string
	Nonce     string
	QOP       string
	Opaque    string
	Algorithm string
	Stale     bool
}

func (c *Client) cacheDigestChallenge(ch digestChallenge) {
	c.mu.Lock()
	cp := ch
	c.digestChallenge = &cp
	c.digestNC = 1 // 00000001 used on the immediate retry
	c.mu.Unlock()
}

func (c *Client) clearDigestChallenge() {
	c.mu.Lock()
	c.digestChallenge = nil
	c.digestNC = 0
	c.mu.Unlock()
}

func (c *Client) nextCachedDigestAuth(method, uri string) string {
	c.mu.Lock()
	if c.digestChallenge == nil {
		c.mu.Unlock()
		return ""
	}
	chal := *c.digestChallenge
	c.digestNC++
	nc := fmt.Sprintf("%08x", c.digestNC)
	c.mu.Unlock()

	cnonce, err := randomHex(8)
	if err != nil {
		return ""
	}
	return buildDigestAuth(chal, method, uri, c.username, c.secret, cnonce, nc)
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func digestHashHex(alg, s string) string {
	switch strings.ToUpper(strings.TrimSpace(alg)) {
	case "SHA-256", "SHA-256-SESS", "SHA256", "SHA256-SESS":
		return sha256Hex(s)
	default:
		return md5Hex(s)
	}
}

func randomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func splitCSVQuoted(s string) []string {
	var parts []string
	var cur strings.Builder
	inQuotes := false
	for _, r := range s {
		switch r {
		case '"':
			inQuotes = !inQuotes
			cur.WriteRune(r)
		case ',':
			if inQuotes {
				cur.WriteRune(r)
			} else {
				parts = append(parts, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}

func parseDigestChallenge(header string) (digestChallenge, error) {
	var ch digestChallenge
	header = strings.TrimSpace(header)
	idx := strings.Index(strings.ToLower(header), "digest ")
	if idx < 0 {
		return ch, fmt.Errorf("not a Digest challenge")
	}
	rest := strings.TrimSpace(header[idx+len("digest"):])
	for _, part := range splitCSVQuoted(rest) {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		// Stop before concatenated second scheme (e.g. ", Basic realm=...").
		if strings.Contains(key, " ") {
			break
		}
		val := strings.Trim(strings.TrimSpace(kv[1]), `"`)
		switch key {
		case "realm":
			ch.Realm = val
		case "nonce":
			ch.Nonce = val
		case "qop":
			ch.QOP = val
		case "opaque":
			ch.Opaque = val
		case "algorithm":
			ch.Algorithm = val
		case "stale":
			ch.Stale = strings.EqualFold(val, "true")
		}
	}
	if ch.Realm == "" || ch.Nonce == "" {
		return ch, fmt.Errorf("incomplete Digest challenge")
	}
	return ch, nil
}

func buildDigestAuth(ch digestChallenge, method, uri, user, secret, cnonce, nc string) string {
	algUpper := strings.ToUpper(strings.TrimSpace(ch.Algorithm))
	ha1 := digestHashHex(algUpper, fmt.Sprintf("%s:%s:%s", user, ch.Realm, secret))
	if algUpper == "MD5-SESS" || algUpper == "SHA-256-SESS" || algUpper == "SHA256-SESS" {
		ha1 = digestHashHex(algUpper, fmt.Sprintf("%s:%s:%s", ha1, ch.Nonce, cnonce))
	}
	ha2 := digestHashHex(algUpper, fmt.Sprintf("%s:%s", method, uri))

	hasAuthQOP := false
	for _, q := range strings.Split(ch.QOP, ",") {
		if strings.EqualFold(strings.TrimSpace(q), "auth") {
			hasAuthQOP = true
			break
		}
	}

	var b strings.Builder
	if hasAuthQOP {
		const qop = "auth"
		resp := digestHashHex(algUpper, fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, ch.Nonce, nc, cnonce, qop, ha2))
		fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s", qop=%s, nc=%s, cnonce="%s"`,
			user, ch.Realm, ch.Nonce, uri, resp, qop, nc, cnonce)
	} else {
		resp := digestHashHex(algUpper, fmt.Sprintf("%s:%s:%s", ha1, ch.Nonce, ha2))
		fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s"`,
			user, ch.Realm, ch.Nonce, uri, resp)
	}
	if ch.Algorithm != "" {
		fmt.Fprintf(&b, `, algorithm=%s`, ch.Algorithm)
	}
	if ch.Opaque != "" {
		fmt.Fprintf(&b, `, opaque="%s"`, ch.Opaque)
	}
	return b.String()
}

// httpGetDigestBasic fetches targetURL supporting:
//  1. Unauthenticated HTTP 200 OK
//  2. RFC 2617/7616 HTTP Digest (MD5, MD5-sess, SHA-256, SHA-256-sess)
//  3. HTTP Basic fallback (essential when the same brand uses Basic on one
//     firmware and Digest on another, e.g. HeroSpeed FW 9.1.51.5 vs 20.1.33.1)
func (c *Client) httpGetDigestBasic(ctx context.Context, targetURL string) ([]byte, int, error) {
	const maxSnapBytes = 10 << 20

	doOnce := func(authHeader string, useBasic bool) ([]byte, int, []string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, 0, nil, err
		}
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		} else if useBasic {
			req.SetBasicAuth(c.username, c.secret)
		}
		resp, err := c.getHTTPClient().Do(req)
		if err != nil {
			return nil, 0, nil, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxSnapBytes))
		if err != nil {
			return nil, resp.StatusCode, nil, err
		}
		return body, resp.StatusCode, resp.Header.Values("WWW-Authenticate"), nil
	}

	// Attempt 1: unauthenticated GET (also captures WWW-Authenticate challenge).
	body, status, waHeaders, err := doOnce("", false)
	if err != nil {
		return nil, 0, err
	}
	if status == http.StatusOK {
		return body, status, nil
	}
	if status != http.StatusUnauthorized {
		return body, status, fmt.Errorf("onvif GET %s HTTP %d", targetURL, status)
	}

	// Attempt 2: HTTP Digest if any WWW-Authenticate header advertises Digest.
	for _, wa := range waHeaders {
		chal, perr := parseDigestChallenge(wa)
		if perr != nil {
			continue
		}
		cnonce, rerr := randomHex(8)
		if rerr != nil {
			return nil, status, rerr
		}
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if rerr != nil {
			return nil, status, rerr
		}
		authVal := buildDigestAuth(chal, http.MethodGet, req.URL.RequestURI(), c.username, c.secret, cnonce, "00000001")
		dBody, dStatus, _, derr := doOnce(authVal, false)
		if derr != nil {
			return nil, 0, derr
		}
		if dStatus == http.StatusOK {
			return dBody, dStatus, nil
		}
		status = dStatus
		body = dBody
		break
	}

	// Attempt 3: HTTP Basic fallback.
	if c.username != "" || c.secret != "" {
		bBody, bStatus, _, berr := doOnce("", true)
		if berr != nil {
			return nil, 0, berr
		}
		if bStatus == http.StatusOK {
			return bBody, bStatus, nil
		}
		status = bStatus
		body = bBody
	}

	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return body, status, fmt.Errorf("%w: HTTP %d on snapshot GET", ErrAuthFailed, status)
	}
	return body, status, fmt.Errorf("onvif GET %s HTTP %d", targetURL, status)
}

func isValidJPEG(b []byte) bool {
	return len(b) > 200 && b[0] == 0xff && b[1] == 0xd8
}

// parseSystemDateAndTimeXML parses a GetSystemDateAndTimeResponse payload.
func parseSystemDateAndTimeXML(data []byte) (SystemDateTime, error) {
	type dtPart struct {
		Time struct {
			Hour   int `xml:"Hour"`
			Minute int `xml:"Minute"`
			Second int `xml:"Second"`
		} `xml:"Time"`
		Date struct {
			Year  int `xml:"Year"`
			Month int `xml:"Month"`
			Day   int `xml:"Day"`
		} `xml:"Date"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Sys struct {
					DateTimeType    string `xml:"DateTimeType"`
					DaylightSavings bool   `xml:"DaylightSavings"`
					TimeZone        struct {
						TZ string `xml:"TZ"`
					} `xml:"TimeZone"`
					UTC   dtPart `xml:"UTCDateTime"`
					Local dtPart `xml:"LocalDateTime"`
				} `xml:"SystemDateAndTime"`
			} `xml:"GetSystemDateAndTimeResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return SystemDateTime{}, fmt.Errorf("onvif GetSystemDateAndTime decode: %w", err)
	}
	s := env.Body.Resp.Sys
	res := SystemDateTime{
		DateTimeType:    strings.TrimSpace(s.DateTimeType),
		DaylightSavings: s.DaylightSavings,
		POSIXTZ:         strings.TrimSpace(s.TimeZone.TZ),
	}
	if s.UTC.Date.Year >= 1970 {
		res.UTCTime = time.Date(s.UTC.Date.Year, time.Month(s.UTC.Date.Month), s.UTC.Date.Day,
			s.UTC.Time.Hour, s.UTC.Time.Minute, s.UTC.Time.Second, 0, time.UTC)
	}
	if s.Local.Date.Year >= 1970 {
		locAsUTC := time.Date(s.Local.Date.Year, time.Month(s.Local.Date.Month), s.Local.Date.Day,
			s.Local.Time.Hour, s.Local.Time.Minute, s.Local.Time.Second, 0, time.UTC)
		if !res.UTCTime.IsZero() {
			diffMin := int(math.Round(locAsUTC.Sub(res.UTCTime).Minutes()))
			if diffMin >= -14*60 && diffMin <= 14*60 {
				res.OffsetMinutes = diffMin
				loc := time.FixedZone(fmt.Sprintf("ONVIF%+03d:%02d", diffMin/60, absInt(diffMin%60)), diffMin*60)
				res.LocalTime = time.Date(s.Local.Date.Year, time.Month(s.Local.Date.Month), s.Local.Date.Day,
					s.Local.Time.Hour, s.Local.Time.Minute, s.Local.Time.Second, 0, loc)
			} else {
				res.LocalTime = locAsUTC
			}
		} else {
			res.LocalTime = locAsUTC
		}
	}
	return res, nil
}
