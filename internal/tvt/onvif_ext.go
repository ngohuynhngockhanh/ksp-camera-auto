package tvt

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	onvifDevicePaths    = []string{"/onvif/device_service"}
	onvifMedia1Paths    = []string{"/onvif/Media1", "/onvif/media", "/onvif/media_service"}
	onvifMedia2Paths    = []string{"/onvif/Media2", "/onvif/media2"}
	onvifImagingPaths   = []string{"/onvif/Imaging", "/onvif/imaging", "/onvif/imaging_service"}
	onvifPTZPaths       = []string{"/onvif/PTZ", "/onvif/ptz", "/onvif/ptz_service"}
	onvifSearchPaths    = []string{"/onvif/SearchRecording", "/onvif/search", "/onvif/search_service"}
	onvifRecordingPaths = []string{"/onvif/Recording", "/onvif/recording", "/onvif/recording_service"}
	onvifDeviceIOPaths  = []string{"/onvif/DeviceIO", "/onvif/deviceio", "/onvif/deviceio_service", "/onvif/device_service"}

	onvifGenericChanRe = regexp.MustCompile(`(?i)(?:^|[_-])(?:ch|chl|channel|vsc|vs|osd|src|source|profile|record|entities|videosource|videosourceconfig|videosourceconfigurationtoken|audio|enc)[_-]?(\d+)(?:[_-]|$)`)
	onvifPrefixNumRe   = regexp.MustCompile(`(?i)^[a-z]+[_-](\d+)(?:[_-]|$)`)
	onvifOnlyNumRe     = regexp.MustCompile(`^(\d+)$`)
	onvifAnyNumRe      = regexp.MustCompile(`(\d+)`)
)

// --- HTTP Digest (RFC 2617 MD5) + HTTP Basic Auth Helper (unexported) ---

type onvifDigestChallenge struct {
	Realm     string
	Nonce     string
	QOP       string
	Opaque    string
	Algorithm string
}

func onvifMD5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func onvifRandomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func onvifSplitCSVQuoted(s string) []string {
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

func parseONVIFDigestChallenge(header string) (onvifDigestChallenge, error) {
	var ch onvifDigestChallenge
	header = strings.TrimSpace(header)
	const prefix = "Digest"
	idx := strings.Index(strings.ToLower(header), "digest ")
	if idx < 0 {
		return ch, fmt.Errorf("not a Digest challenge: %q", header)
	}
	rest := strings.TrimSpace(header[idx+len(prefix):])
	// If a server concatenated another auth scheme after Digest (e.g. ", Basic realm=..."),
	// stop before the next scheme token without "=".
	for _, part := range onvifSplitCSVQuoted(rest) {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		// Guard against concatenated "Basic realm=..." overwriting Digest realm.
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
		}
	}
	if ch.Realm == "" || ch.Nonce == "" {
		return ch, fmt.Errorf("incomplete Digest challenge: %q", header)
	}
	return ch, nil
}

func buildONVIFDigestAuth(ch onvifDigestChallenge, method, uri, user, pass, cnonce, nc string) string {
	ha1 := onvifMD5Hex(fmt.Sprintf("%s:%s:%s", user, ch.Realm, pass))
	alg := strings.ToUpper(strings.TrimSpace(ch.Algorithm))
	if alg == "MD5-SESS" {
		ha1 = onvifMD5Hex(fmt.Sprintf("%s:%s:%s", ha1, ch.Nonce, cnonce))
	}
	ha2 := onvifMD5Hex(fmt.Sprintf("%s:%s", method, uri))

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
		resp := onvifMD5Hex(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, ch.Nonce, nc, cnonce, qop, ha2))
		fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s", qop=%s, nc=%s, cnonce="%s"`,
			user, ch.Realm, ch.Nonce, uri, resp, qop, nc, cnonce)
	} else {
		resp := onvifMD5Hex(fmt.Sprintf("%s:%s:%s", ha1, ch.Nonce, ha2))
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

// httpGetDigestBasic performs an HTTP GET against targetURL, seamlessly supporting:
//  1. Unauthenticated 200 OK
//  2. RFC 2617 HTTP Digest (MD5 / MD5-sess, with or without qop="auth")
//  3. HTTP Basic authentication fallback (including when the server challenges with
//     Basic, omits WWW-Authenticate on 401, or rejects Digest)
func (c *Client) httpGetDigestBasic(ctx context.Context, targetURL string) ([]byte, int, error) {
	const maxSnapBytes = 8 << 20

	doOnce := func(authHeader string, useBasic bool) ([]byte, int, []string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, 0, nil, err
		}
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		} else if useBasic {
			req.SetBasicAuth(c.username, c.password)
		}
		resp, err := c.httpClient.Do(req)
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

	// Attempt 1: unauthenticated probe (avoids sending Basic credentials in clear to Digest NVRs).
	body, status, waHeaders, err := doOnce("", false)
	if err != nil {
		return nil, 0, err
	}
	if status == http.StatusOK {
		return body, status, nil
	}
	if status != http.StatusUnauthorized {
		return body, status, fmt.Errorf("tvt http GET %s status %d", targetURL, status)
	}

	// Attempt 2: HTTP Digest (RFC 2617 MD5) if any WWW-Authenticate header offers Digest.
	for _, wa := range waHeaders {
		chal, perr := parseONVIFDigestChallenge(wa)
		if perr != nil {
			continue
		}
		cnonce, rerr := onvifRandomHex(8)
		if rerr != nil {
			return nil, status, rerr
		}
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if rerr != nil {
			return nil, status, rerr
		}
		authVal := buildONVIFDigestAuth(chal, http.MethodGet, req.URL.RequestURI(), c.username, c.password, cnonce, "00000001")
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

	// Attempt 3: HTTP Basic fallback (for Basic-only devices or dual-scheme fallbacks).
	if c.username != "" || c.password != "" {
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
		return body, status, fmt.Errorf("%w: HTTP %d on %s", ErrAuthFailed, status, targetURL)
	}
	return body, status, fmt.Errorf("tvt http GET %s status %d", targetURL, status)
}

// --- Shared ONVIF Parsing Helpers ---

func onvifParseChannelToken(tokens ...string) int {
	for _, raw := range tokens {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if m := onvifEntityTokenRe.FindStringSubmatch(s); len(m) == 3 {
			if n, _ := strconv.Atoi(m[1]); n > 0 {
				return n
			}
		}
		if m := onvifProfileRe.FindStringSubmatch(s); len(m) == 3 {
			if n, _ := strconv.Atoi(m[1]); n > 0 {
				return n
			}
		}
		if m := onvifRecordTokenRe.FindStringSubmatch(s); len(m) == 2 {
			if n, _ := strconv.Atoi(m[1]); n > 0 {
				return n
			}
		}
		if m := onvifGenericChanRe.FindStringSubmatch(s); len(m) == 2 {
			if n, _ := strconv.Atoi(m[1]); n > 0 {
				return n
			}
		}
		if m := onvifPrefixNumRe.FindStringSubmatch(s); len(m) == 2 {
			if n, _ := strconv.Atoi(m[1]); n > 0 {
				return n
			}
		}
		if m := onvifOnlyNumRe.FindStringSubmatch(s); len(m) == 2 {
			if n, _ := strconv.Atoi(m[1]); n > 0 {
				return n
			}
		}
	}
	return 0
}

func onvifDenormCodec(enc string) string {
	switch strings.ToUpper(strings.TrimSpace(enc)) {
	case "H.265", "H265", "HEVC":
		return "H265"
	case "H.264", "H264", "AVC":
		return "H264"
	case "MJPEG", "MJPG", "JPEG":
		return "JPEG"
	default:
		return strings.TrimSpace(enc)
	}
}

func onvifDenormAudio(enc, existingRaw string) string {
	switch strings.ToUpper(strings.TrimSpace(enc)) {
	case "AAC", "MPEG4-GENERIC":
		return "AAC"
	case "G.711U", "G711U", "PCMU":
		return "PCMU"
	case "G.711A", "G711A", "PCMA":
		if strings.EqualFold(strings.TrimSpace(existingRaw), "G711") {
			return "G711"
		}
		return "PCMA"
	case "G711":
		return "G711"
	default:
		return strings.TrimSpace(enc)
	}
}

func onvifFormatFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func onvifClampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func onvifPrefixToMask(prefix int) string {
	if prefix <= 0 || prefix > 32 {
		return ""
	}
	m := net.CIDRMask(prefix, 32)
	return fmt.Sprintf("%d.%d.%d.%d", m[0], m[1], m[2], m[3])
}

func onvifMaskToPrefix(mask string) int {
	ip := net.ParseIP(strings.TrimSpace(mask))
	if ip == nil {
		return 0
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return 0
	}
	ones, bits := net.IPMask(ip4).Size()
	if bits != 32 || ones <= 0 {
		return 0
	}
	return ones
}

func onvifValidIPv4(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() != nil
}

func onvifParseIntSpaceList(s string) []int {
	var out []int
	for _, f := range strings.Fields(strings.TrimSpace(s)) {
		if n, err := strconv.Atoi(f); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func onvifParseFloatSpaceList(s string) []float64 {
	var out []float64
	for _, f := range strings.Fields(strings.TrimSpace(s)) {
		if v, err := strconv.ParseFloat(f, 64); err == nil {
			out = append(out, v)
		}
	}
	return out
}

// --- 1. Services & Capabilities ---

// ONVIFService summarizes one ONVIF service advertised by Device.GetServices.
type ONVIFService struct {
	Namespace string
	XAddr     string
	Major     int
	Minor     int
	Version   string
	RawCaps   string
}

// GetServicesONVIF calls Device.GetServices(IncludeCapability=true) on /onvif/device_service.
func (c *Client) GetServicesONVIF(ctx context.Context) ([]ONVIFService, error) {
	data, err := c.soapCallPaths(ctx, onvifDevicePaths,
		`<tds:GetServices><tds:IncludeCapability>true</tds:IncludeCapability></tds:GetServices>`)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Services []struct {
					Namespace string `xml:"Namespace"`
					XAddr     string `xml:"XAddr"`
					Version   struct {
						Major int `xml:"Major"`
						Minor int `xml:"Minor"`
					} `xml:"Version"`
					Capabilities struct {
						Inner string `xml:",innerxml"`
					} `xml:"Capabilities"`
				} `xml:"Service"`
			} `xml:"GetServicesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt onvif GetServices decode: %w", err)
	}
	out := make([]ONVIFService, 0, len(env.Body.Resp.Services))
	for _, s := range env.Body.Resp.Services {
		ns := strings.TrimSpace(s.Namespace)
		if ns == "" {
			continue
		}
		out = append(out, ONVIFService{
			Namespace: ns,
			XAddr:     strings.TrimSpace(s.XAddr),
			Major:     s.Version.Major,
			Minor:     s.Version.Minor,
			Version:   fmt.Sprintf("%d.%d", s.Version.Major, s.Version.Minor),
			RawCaps:   strings.TrimSpace(s.Capabilities.Inner),
		})
	}
	return out, nil
}

// GetScopesONVIF returns ONVIF scope URIs advertised by Device.GetScopes.
func (c *Client) GetScopesONVIF(ctx context.Context) ([]string, error) {
	data, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:GetScopes/>`)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Scopes []struct {
					ScopeItems []string `xml:"ScopeItem"`
				} `xml:"Scopes"`
			} `xml:"GetScopesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt onvif GetScopes decode: %w", err)
	}
	out := make([]string, 0, len(env.Body.Resp.Scopes))
	for _, sc := range env.Body.Resp.Scopes {
		for _, item := range sc.ScopeItems {
			if v := strings.TrimSpace(item); v != "" {
				out = append(out, v)
			}
		}
	}
	return out, nil
}

// GetHostnameONVIF returns the device hostname from Device.GetHostname.
func (c *Client) GetHostnameONVIF(ctx context.Context) (string, error) {
	data, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:GetHostname/>`)
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				Info struct {
					Name string `xml:"Name"`
				} `xml:"HostnameInformation"`
			} `xml:"GetHostnameResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return "", fmt.Errorf("tvt onvif GetHostname decode: %w", err)
	}
	return strings.TrimSpace(env.Body.Resp.Info.Name), nil
}

// GetDiscoveryModeONVIF returns "Discoverable" or "NonDiscoverable" from Device.GetDiscoveryMode.
func (c *Client) GetDiscoveryModeONVIF(ctx context.Context) (string, error) {
	data, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:GetDiscoveryMode/>`)
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				Mode string `xml:"DiscoveryMode"`
			} `xml:"GetDiscoveryModeResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return "", fmt.Errorf("tvt onvif GetDiscoveryMode decode: %w", err)
	}
	return strings.TrimSpace(env.Body.Resp.Mode), nil
}

// ONVIFResolution represents a width x height video resolution.
type ONVIFResolution struct {
	Width  int
	Height int
}

// ONVIFIntRange represents an inclusive [Min, Max] integer range.
type ONVIFIntRange struct {
	Min int
	Max int
}

// ONVIFFloatRange represents an inclusive [Min, Max] floating-point range.
type ONVIFFloatRange struct {
	Min float64
	Max float64
}

// ONVIFCodecOption holds Media2 encoder options for one video codec (e.g. H.265 or H.264).
type ONVIFCodecOption struct {
	Encoding       string
	RawEncoding    string
	Profiles       []string
	Resolutions    []ONVIFResolution
	FrameRates     []float64
	MinFPS         int
	MaxFPS         int
	GovLengthRange ONVIFIntRange
	BitrateRange   ONVIFIntRange
	QualityRange   ONVIFIntRange
	CBRSupported   bool
}

// ONVIFVideoEncoderOptions aggregates Media2.GetVideoEncoderConfigurationOptions for a stream.
type ONVIFVideoEncoderOptions struct {
	ConfigToken string
	Codecs      []string
	Resolutions []ONVIFResolution
	MinFPS      int
	MaxFPS      int
	GovLength   ONVIFIntRange
	Bitrate     ONVIFIntRange
	ByCodec     []ONVIFCodecOption
}

// ONVIFVideoEncoderUpdate carries partial updates for Media2.SetVideoEncoderConfiguration.
type ONVIFVideoEncoderUpdate struct {
	Encoding    *string // "H.265" | "H265" | "H.264" | "H264" | "MJPEG" | "JPEG"
	Profile     *string // e.g. "Main", "Main10", "High"
	Width       *int
	Height      *int
	FPS         *float64
	BitrateKbps *int
	ConstantBR  *bool
	GovLength   *int
	Quality     *float64
}

type onvifRawVideoEncoderConfig struct {
	Token               string `xml:"token,attr"`
	GovLength           int    `xml:"GovLength,attr"`
	Profile             string `xml:"Profile,attr"`
	GuaranteedFrameRate string `xml:"GuaranteedFrameRate,attr"`
	Name                string `xml:"Name"`
	UseCount            int    `xml:"UseCount"`
	Encoding            string `xml:"Encoding"`
	Resolution          struct {
		Width  int `xml:"Width"`
		Height int `xml:"Height"`
	} `xml:"Resolution"`
	RateControl struct {
		CBR          string  `xml:"ConstantBitRate,attr"`
		FrameRate    float64 `xml:"FrameRateLimit"`
		BitrateLimit int     `xml:"BitrateLimit"`
	} `xml:"RateControl"`
	Quality float64 `xml:"Quality"`
}

func (c *Client) findVideoEncoderConfigONVIF(ctx context.Context, ch0, stream int) (onvifRawVideoEncoderConfig, error) {
	ch1 := ch0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	if stream < 0 {
		stream = 0
	}
	data, err := c.soapCallPaths(ctx, onvifMedia2Paths, `<tr2:GetVideoEncoderConfigurations/>`)
	if err != nil {
		return onvifRawVideoEncoderConfig{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Configs []onvifRawVideoEncoderConfig `xml:"Configurations"`
			} `xml:"GetVideoEncoderConfigurationsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return onvifRawVideoEncoderConfig{}, fmt.Errorf("tvt onvif GetVideoEncoderConfigurations decode: %w", err)
	}
	for _, cfg := range env.Body.Resp.Configs {
		if m := onvifEntityTokenRe.FindStringSubmatch(strings.TrimSpace(cfg.Token)); len(m) == 3 {
			cCh, _ := strconv.Atoi(m[1])
			cSt, _ := strconv.Atoi(m[2])
			if cCh == ch1 && cSt == stream {
				return cfg, nil
			}
		}
	}
	// Fallback match by channel token alone when only main stream exists.
	for _, cfg := range env.Body.Resp.Configs {
		if stream == 0 && onvifParseChannelToken(cfg.Token, cfg.Name) == ch1 {
			return cfg, nil
		}
	}
	return onvifRawVideoEncoderConfig{}, fmt.Errorf("tvt onvif video encoder configuration not found for ch=%d stream=%d", ch1, stream)
}

// GetVideoEncoderOptionsONVIF calls Media2.GetVideoEncoderConfigurationOptions for (ch0, stream),
// returning exact supported resolutions, codecs (H.264/H.265), real MaxFPS, GovLengthRange, and bitrate range.
func (c *Client) GetVideoEncoderOptionsONVIF(ctx context.Context, ch0, stream int) (ONVIFVideoEncoderOptions, error) {
	ch1 := ch0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	if stream < 0 {
		stream = 0
	}

	cfgToken := fmt.Sprintf("entities_%d_%d_2", ch1, stream)
	if cfg, err := c.findVideoEncoderConfigONVIF(ctx, ch0, stream); err == nil && strings.TrimSpace(cfg.Token) != "" {
		cfgToken = strings.TrimSpace(cfg.Token)
	}
	profToken := fmt.Sprintf("Profile_%d_%d", ch1, stream)

	body := fmt.Sprintf(`<tr2:GetVideoEncoderConfigurationOptions><tr2:ConfigurationToken>%s</tr2:ConfigurationToken></tr2:GetVideoEncoderConfigurationOptions>`,
		xmlEscapeText(cfgToken))
	data, err := c.soapCallPaths(ctx, onvifMedia2Paths, body)
	if err != nil && !errors.Is(err, ErrAuthFailed) {
		// Retry with ProfileToken when ConfigurationToken alone is rejected.
		body2 := fmt.Sprintf(`<tr2:GetVideoEncoderConfigurationOptions><tr2:ProfileToken>%s</tr2:ProfileToken></tr2:GetVideoEncoderConfigurationOptions>`,
			xmlEscapeText(profToken))
		if data2, err2 := c.soapCallPaths(ctx, onvifMedia2Paths, body2); err2 == nil {
			data, err = data2, nil
		}
	}
	if err != nil {
		return ONVIFVideoEncoderOptions{}, err
	}

	var env struct {
		Body struct {
			Resp struct {
				Options []struct {
					GovLengthAttr        string `xml:"GovLengthRange,attr"`
					FrameRatesAttr       string `xml:"FrameRatesSupported,attr"`
					ProfilesAttr         string `xml:"ProfilesSupported,attr"`
					ConstantBitRateAttr  string `xml:"ConstantBitRateSupported,attr"`
					Encoding             string `xml:"Encoding"`
					ProfilesElem         string `xml:"ProfilesSupported"`
					FrameRatesElem       string `xml:"FrameRatesSupported"`
					GovLengthElem        struct {
						Min int `xml:"Min"`
						Max int `xml:"Max"`
					} `xml:"GovLengthRange"`
					FrameRateRange struct {
						Min float64 `xml:"Min"`
						Max float64 `xml:"Max"`
					} `xml:"FrameRateRange"`
					Resolutions []struct {
						Width  int `xml:"Width"`
						Height int `xml:"Height"`
					} `xml:"ResolutionsAvailable"`
					QualityRange struct {
						Min float64 `xml:"Min"`
						Max float64 `xml:"Max"`
					} `xml:"QualityRange"`
					BitrateRange struct {
						Min int `xml:"Min"`
						Max int `xml:"Max"`
					} `xml:"BitrateRange"`
				} `xml:"Options"`
			} `xml:"GetVideoEncoderConfigurationOptionsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return ONVIFVideoEncoderOptions{}, fmt.Errorf("tvt onvif GetVideoEncoderConfigurationOptions decode: %w", err)
	}
	if len(env.Body.Resp.Options) == 0 {
		return ONVIFVideoEncoderOptions{}, fmt.Errorf("tvt onvif GetVideoEncoderConfigurationOptions empty for ch=%d stream=%d", ch1, stream)
	}

	out := ONVIFVideoEncoderOptions{ConfigToken: cfgToken}
	codecSeen := make(map[string]bool)
	resSeen := make(map[ONVIFResolution]bool)

	for _, o := range env.Body.Resp.Options {
		rawEnc := strings.TrimSpace(o.Encoding)
		normEnc := normalizeONVIFCodec(rawEnc)

		var profiles []string
		profStr := strings.TrimSpace(o.ProfilesAttr)
		if profStr == "" {
			profStr = strings.TrimSpace(o.ProfilesElem)
		}
		if profStr != "" {
			profiles = strings.Fields(profStr)
		}

		govRange := ONVIFIntRange{Min: o.GovLengthElem.Min, Max: o.GovLengthElem.Max}
		if govNums := onvifParseIntSpaceList(o.GovLengthAttr); len(govNums) >= 2 {
			govRange.Min = govNums[0]
			govRange.Max = govNums[len(govNums)-1]
		} else if len(govNums) == 1 && govRange.Max == 0 {
			govRange.Min, govRange.Max = govNums[0], govNums[0]
		}

		fpsStr := strings.TrimSpace(o.FrameRatesAttr)
		if fpsStr == "" {
			fpsStr = strings.TrimSpace(o.FrameRatesElem)
		}
		fpsList := onvifParseFloatSpaceList(fpsStr)
		minFPS, maxFPS := 0, 0
		for _, f := range fpsList {
			fi := int(math.Round(f))
			if fi <= 0 {
				continue
			}
			if minFPS == 0 || fi < minFPS {
				minFPS = fi
			}
			if fi > maxFPS {
				maxFPS = fi
			}
		}
		if maxFPS == 0 && o.FrameRateRange.Max > 0 {
			minFPS = int(math.Round(o.FrameRateRange.Min))
			maxFPS = int(math.Round(o.FrameRateRange.Max))
		}

		var resList []ONVIFResolution
		for _, r := range o.Resolutions {
			if r.Width <= 0 || r.Height <= 0 {
				continue
			}
			res := ONVIFResolution{Width: r.Width, Height: r.Height}
			resList = append(resList, res)
			if !resSeen[res] {
				resSeen[res] = true
				out.Resolutions = append(out.Resolutions, res)
			}
		}

		opt := ONVIFCodecOption{
			Encoding:       normEnc,
			RawEncoding:    rawEnc,
			Profiles:       profiles,
			Resolutions:    resList,
			FrameRates:     fpsList,
			MinFPS:         minFPS,
			MaxFPS:         maxFPS,
			GovLengthRange: govRange,
			BitrateRange:   ONVIFIntRange{Min: o.BitrateRange.Min, Max: o.BitrateRange.Max},
			QualityRange:   ONVIFIntRange{Min: int(math.Round(o.QualityRange.Min)), Max: int(math.Round(o.QualityRange.Max))},
			CBRSupported:   strings.EqualFold(strings.TrimSpace(o.ConstantBitRateAttr), "true"),
		}
		out.ByCodec = append(out.ByCodec, opt)

		if normEnc != "" && !codecSeen[normEnc] {
			codecSeen[normEnc] = true
			out.Codecs = append(out.Codecs, normEnc)
		}
		if maxFPS > out.MaxFPS {
			out.MaxFPS = maxFPS
		}
		if minFPS > 0 && (out.MinFPS == 0 || minFPS < out.MinFPS) {
			out.MinFPS = minFPS
		}
		if govRange.Min > 0 && (out.GovLength.Min == 0 || govRange.Min < out.GovLength.Min) {
			out.GovLength.Min = govRange.Min
		}
		if govRange.Max > out.GovLength.Max {
			out.GovLength.Max = govRange.Max
		}
		if o.BitrateRange.Min > 0 && (out.Bitrate.Min == 0 || o.BitrateRange.Min < out.Bitrate.Min) {
			out.Bitrate.Min = o.BitrateRange.Min
		}
		if o.BitrateRange.Max > out.Bitrate.Max {
			out.Bitrate.Max = o.BitrateRange.Max
		}
	}
	return out, nil
}

// SetVideoEncoderONVIF reads the current Media2 VideoEncoder2Configuration for (ch0, stream),
// merges non-nil fields from upd, and pushes it via Media2.SetVideoEncoderConfiguration.
func (c *Client) SetVideoEncoderONVIF(ctx context.Context, ch0, stream int, upd ONVIFVideoEncoderUpdate) error {
	cur, err := c.findVideoEncoderConfigONVIF(ctx, ch0, stream)
	if err != nil {
		return err
	}
	if upd.Encoding != nil && strings.TrimSpace(*upd.Encoding) != "" {
		cur.Encoding = onvifDenormCodec(*upd.Encoding)
	}
	if upd.Profile != nil && strings.TrimSpace(*upd.Profile) != "" {
		cur.Profile = strings.TrimSpace(*upd.Profile)
	}
	if upd.Width != nil && *upd.Width > 0 {
		cur.Resolution.Width = *upd.Width
	}
	if upd.Height != nil && *upd.Height > 0 {
		cur.Resolution.Height = *upd.Height
	}
	if upd.FPS != nil && *upd.FPS > 0 {
		cur.RateControl.FrameRate = *upd.FPS
	}
	if upd.BitrateKbps != nil && *upd.BitrateKbps > 0 {
		cur.RateControl.BitrateLimit = *upd.BitrateKbps
	}
	if upd.ConstantBR != nil {
		if *upd.ConstantBR {
			cur.RateControl.CBR = "true"
		} else {
			cur.RateControl.CBR = "false"
		}
	}
	if upd.GovLength != nil && *upd.GovLength > 0 {
		cur.GovLength = *upd.GovLength
	}
	if upd.Quality != nil && *upd.Quality > 0 {
		cur.Quality = *upd.Quality
	}

	name := strings.TrimSpace(cur.Name)
	if name == "" {
		name = cur.Token
	}
	useCount := cur.UseCount
	if useCount <= 0 {
		useCount = 1
	}
	cbr := "false"
	if strings.EqualFold(strings.TrimSpace(cur.RateControl.CBR), "true") {
		cbr = "true"
	}
	var attrs strings.Builder
	fmt.Fprintf(&attrs, ` token="%s"`, xmlEscapeText(cur.Token))
	if cur.GovLength > 0 {
		fmt.Fprintf(&attrs, ` GovLength="%d"`, cur.GovLength)
	}
	if strings.TrimSpace(cur.Profile) != "" {
		fmt.Fprintf(&attrs, ` Profile="%s"`, xmlEscapeText(strings.TrimSpace(cur.Profile)))
	}
	if strings.TrimSpace(cur.GuaranteedFrameRate) != "" {
		fmt.Fprintf(&attrs, ` GuaranteedFrameRate="%s"`, xmlEscapeText(strings.TrimSpace(cur.GuaranteedFrameRate)))
	}
	qualXML := ""
	if cur.Quality > 0 {
		qualXML = fmt.Sprintf(`<tt:Quality>%s</tt:Quality>`, onvifFormatFloat(cur.Quality))
	}

	body := fmt.Sprintf(`<tr2:SetVideoEncoderConfiguration><tr2:Configuration%s><tt:Name>%s</tt:Name><tt:UseCount>%d</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution><tt:RateControl ConstantBitRate="%s"><tt:FrameRateLimit>%s</tt:FrameRateLimit><tt:BitrateLimit>%d</tt:BitrateLimit></tt:RateControl>%s</tr2:Configuration></tr2:SetVideoEncoderConfiguration>`,
		attrs.String(),
		xmlEscapeText(name),
		useCount,
		xmlEscapeText(strings.TrimSpace(cur.Encoding)),
		cur.Resolution.Width,
		cur.Resolution.Height,
		cbr,
		onvifFormatFloat(cur.RateControl.FrameRate),
		cur.RateControl.BitrateLimit,
		qualXML,
	)
	_, err = c.soapCallPaths(ctx, onvifMedia2Paths, body)
	return err
}

// --- 2. Video Sources & Imaging / Picture (/onvif/Imaging) ---

// ONVIFVideoSource describes one ONVIF video source discovered via DeviceIO or Media1.
type ONVIFVideoSource struct {
	Token     string
	Channel   int
	Framerate float64
	Width     int
	Height    int
}

// GetVideoSourcesONVIF queries DeviceIO.GetVideoSources, falling back to Media1.GetProfiles.
func (c *Client) GetVideoSourcesONVIF(ctx context.Context) ([]ONVIFVideoSource, error) {
	if data, err := c.soapCallPaths(ctx, onvifDeviceIOPaths, `<tmd:GetVideoSources/>`); err == nil {
		var env struct {
			Body struct {
				Resp struct {
					Tokens  []string `xml:"Token"`
					Sources []struct {
						Token      string  `xml:"token,attr"`
						Framerate  float64 `xml:"Framerate"`
						Resolution struct {
							Width  int `xml:"Width"`
							Height int `xml:"Height"`
						} `xml:"Resolution"`
					} `xml:"VideoSources"`
				} `xml:"GetVideoSourcesResponse"`
			} `xml:"Body"`
		}
		if xml.Unmarshal(data, &env) == nil {
			var out []ONVIFVideoSource
			for _, src := range env.Body.Resp.Sources {
				tok := strings.TrimSpace(src.Token)
				if tok == "" {
					continue
				}
				out = append(out, ONVIFVideoSource{
					Token:     tok,
					Channel:   onvifParseChannelToken(tok),
					Framerate: src.Framerate,
					Width:     src.Resolution.Width,
					Height:    src.Resolution.Height,
				})
			}
			for _, tok := range env.Body.Resp.Tokens {
				tok = strings.TrimSpace(tok)
				if tok == "" {
					continue
				}
				out = append(out, ONVIFVideoSource{
					Token:   tok,
					Channel: onvifParseChannelToken(tok),
				})
			}
			if len(out) > 0 {
				return out, nil
			}
		}
	}

	// Fallback: inspect VideoSourceConfiguration.SourceToken from Media1.GetProfiles.
	data, err := c.soapCallPaths(ctx, onvifMedia1Paths, `<trt:GetProfiles/>`)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Profiles []struct {
					Token       string `xml:"token,attr"`
					VideoSource struct {
						Token       string `xml:"token,attr"`
						SourceToken string `xml:"SourceToken"`
					} `xml:"VideoSourceConfiguration"`
				} `xml:"Profiles"`
			} `xml:"GetProfilesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt onvif GetProfiles (video sources) decode: %w", err)
	}
	seen := make(map[string]bool)
	var out []ONVIFVideoSource
	for _, p := range env.Body.Resp.Profiles {
		srcTok := strings.TrimSpace(p.VideoSource.SourceToken)
		if srcTok == "" {
			srcTok = strings.TrimSpace(p.VideoSource.Token)
		}
		if srcTok == "" || seen[srcTok] {
			continue
		}
		seen[srcTok] = true
		ch := onvifParseChannelToken(srcTok, p.Token)
		out = append(out, ONVIFVideoSource{
			Token:   srcTok,
			Channel: ch,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("tvt onvif GetVideoSources returned 0 sources")
	}
	return out, nil
}

func (c *Client) discoverVideoSourceTokenONVIF(ctx context.Context, ch0 int) string {
	ch1 := ch0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	sources, err := c.GetVideoSourcesONVIF(ctx)
	if err != nil || len(sources) == 0 {
		return ""
	}
	for _, s := range sources {
		if s.Channel == ch1 {
			return s.Token
		}
	}
	if ch0 >= 0 && ch0 < len(sources) {
		return sources[ch0].Token
	}
	return ""
}

func (c *Client) withVideoSourceTokenONVIF(ctx context.Context, ch0 int, fn func(token string) error) error {
	ch1 := ch0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	defTok := fmt.Sprintf("entities_%d_0_1", ch1)
	err := fn(defTok)
	if err == nil || errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrUnsupported) || ctx.Err() != nil {
		return err
	}
	if disc := c.discoverVideoSourceTokenONVIF(ctx, ch0); disc != "" && disc != defTok {
		if err2 := fn(disc); err2 == nil {
			return nil
		} else {
			return err2
		}
	}
	return err
}

// ONVIFWhiteBalance describes ONVIF Imaging WhiteBalance20 settings.
type ONVIFWhiteBalance struct {
	Mode   string  // "AUTO" | "MANUAL"
	CrGain float64 // 0..100
	CbGain float64 // 0..100
}

// ONVIFBacklightComp describes ONVIF BacklightCompensation20 settings.
type ONVIFBacklightComp struct {
	Mode  string // "OFF" | "ON"
	Level float64
}

// ONVIFWideDynamicRange describes ONVIF WideDynamicRange20 settings.
type ONVIFWideDynamicRange struct {
	Mode  string // "OFF" | "ON"
	Level float64
}

// ONVIFImagingSettings holds picture / ISP settings returned by /onvif/Imaging GetImagingSettings.
type ONVIFImagingSettings struct {
	VideoSourceToken      string
	Brightness            float64
	HasBrightness         bool
	ColorSaturation       float64
	HasColorSaturation    bool
	Contrast              float64
	HasContrast           bool
	Sharpness             float64
	HasSharpness          bool
	IrCutFilter           string // "ON" | "OFF" | "AUTO"
	WhiteBalance          *ONVIFWhiteBalance
	BacklightCompensation *ONVIFBacklightComp
	WideDynamicRange      *ONVIFWideDynamicRange
}

// ONVIFImagingUpdate carries partial updates for /onvif/Imaging SetImagingSettings.
type ONVIFImagingUpdate struct {
	Brightness         *float64
	ColorSaturation    *float64
	Contrast           *float64
	Sharpness          *float64
	IrCutFilter        *string
	WhiteBalanceMode   *string
	WhiteBalanceCrGain *float64
	WhiteBalanceCbGain *float64
	BacklightMode      *string
	BacklightLevel     *float64
	WDRMode            *string
	WDRLevel           *float64
}

// ONVIFImagingOptions describes supported ranges/modes from /onvif/Imaging GetOptions.
type ONVIFImagingOptions struct {
	VideoSourceToken   string
	Brightness         *ONVIFFloatRange
	ColorSaturation    *ONVIFFloatRange
	Contrast           *ONVIFFloatRange
	Sharpness          *ONVIFFloatRange
	IrCutFilterModes   []string
	WhiteBalanceModes  []string
	WhiteBalanceCrGain *ONVIFFloatRange
	WhiteBalanceCbGain *ONVIFFloatRange
	BacklightModes     []string
	BacklightLevel     *ONVIFFloatRange
	WDRModes           []string
	WDRLevel           *ONVIFFloatRange
}

// GetImagingSettingsONVIF calls /onvif/Imaging GetImagingSettings for 0-based channel ch0.
func (c *Client) GetImagingSettingsONVIF(ctx context.Context, ch0 int) (ONVIFImagingSettings, error) {
	var result ONVIFImagingSettings
	err := c.withVideoSourceTokenONVIF(ctx, ch0, func(token string) error {
		body := fmt.Sprintf(`<timg:GetImagingSettings><timg:VideoSourceToken>%s</timg:VideoSourceToken></timg:GetImagingSettings>`,
			xmlEscapeText(token))
		data, err := c.soapCallPaths(ctx, onvifImagingPaths, body)
		if err != nil {
			return err
		}
		var env struct {
			Body struct {
				Resp struct {
					Settings struct {
						Brightness      *float64 `xml:"Brightness"`
						ColorSaturation *float64 `xml:"ColorSaturation"`
						Contrast        *float64 `xml:"Contrast"`
						Sharpness       *float64 `xml:"Sharpness"`
						IrCutFilter     string   `xml:"IrCutFilter"`
						Backlight       *struct {
							Mode  string  `xml:"Mode"`
							Level float64 `xml:"Level"`
						} `xml:"BacklightCompensation"`
						WDR *struct {
							Mode  string  `xml:"Mode"`
							Level float64 `xml:"Level"`
						} `xml:"WideDynamicRange"`
						WhiteBalance *struct {
							Mode   string  `xml:"Mode"`
							CrGain float64 `xml:"CrGain"`
							CbGain float64 `xml:"CbGain"`
						} `xml:"WhiteBalance"`
					} `xml:"ImagingSettings"`
				} `xml:"GetImagingSettingsResponse"`
			} `xml:"Body"`
		}
		if err := xml.Unmarshal(data, &env); err != nil {
			return fmt.Errorf("tvt onvif GetImagingSettings decode: %w", err)
		}
		s := env.Body.Resp.Settings
		res := ONVIFImagingSettings{
			VideoSourceToken: token,
			IrCutFilter:      strings.TrimSpace(s.IrCutFilter),
		}
		if s.Brightness != nil {
			res.Brightness = *s.Brightness
			res.HasBrightness = true
		}
		if s.ColorSaturation != nil {
			res.ColorSaturation = *s.ColorSaturation
			res.HasColorSaturation = true
		}
		if s.Contrast != nil {
			res.Contrast = *s.Contrast
			res.HasContrast = true
		}
		if s.Sharpness != nil {
			res.Sharpness = *s.Sharpness
			res.HasSharpness = true
		}
		if s.Backlight != nil && (strings.TrimSpace(s.Backlight.Mode) != "" || s.Backlight.Level != 0) {
			res.BacklightCompensation = &ONVIFBacklightComp{
				Mode:  strings.TrimSpace(s.Backlight.Mode),
				Level: s.Backlight.Level,
			}
		}
		if s.WDR != nil && (strings.TrimSpace(s.WDR.Mode) != "" || s.WDR.Level != 0) {
			res.WideDynamicRange = &ONVIFWideDynamicRange{
				Mode:  strings.TrimSpace(s.WDR.Mode),
				Level: s.WDR.Level,
			}
		}
		if s.WhiteBalance != nil && (strings.TrimSpace(s.WhiteBalance.Mode) != "" || s.WhiteBalance.CrGain != 0 || s.WhiteBalance.CbGain != 0) {
			res.WhiteBalance = &ONVIFWhiteBalance{
				Mode:   strings.TrimSpace(s.WhiteBalance.Mode),
				CrGain: s.WhiteBalance.CrGain,
				CbGain: s.WhiteBalance.CbGain,
			}
		}
		result = res
		return nil
	})
	return result, err
}

// SetImagingSettingsONVIF reads current ImagingSettings for ch0, merges upd, and writes
// via /onvif/Imaging SetImagingSettings (preserving ONVIF 2.0 XSD element ordering).
func (c *Client) SetImagingSettingsONVIF(ctx context.Context, ch0 int, upd ONVIFImagingUpdate) error {
	cur, err := c.GetImagingSettingsONVIF(ctx, ch0)
	if err != nil {
		return err
	}
	if upd.Brightness != nil {
		cur.Brightness = *upd.Brightness
		cur.HasBrightness = true
	}
	if upd.ColorSaturation != nil {
		cur.ColorSaturation = *upd.ColorSaturation
		cur.HasColorSaturation = true
	}
	if upd.Contrast != nil {
		cur.Contrast = *upd.Contrast
		cur.HasContrast = true
	}
	if upd.Sharpness != nil {
		cur.Sharpness = *upd.Sharpness
		cur.HasSharpness = true
	}
	if upd.IrCutFilter != nil && strings.TrimSpace(*upd.IrCutFilter) != "" {
		cur.IrCutFilter = strings.ToUpper(strings.TrimSpace(*upd.IrCutFilter))
	}
	if upd.BacklightMode != nil || upd.BacklightLevel != nil {
		if cur.BacklightCompensation == nil {
			cur.BacklightCompensation = &ONVIFBacklightComp{Mode: "OFF"}
		}
		if upd.BacklightMode != nil {
			cur.BacklightCompensation.Mode = strings.ToUpper(strings.TrimSpace(*upd.BacklightMode))
		}
		if upd.BacklightLevel != nil {
			cur.BacklightCompensation.Level = *upd.BacklightLevel
		}
	}
	if upd.WDRMode != nil || upd.WDRLevel != nil {
		if cur.WideDynamicRange == nil {
			cur.WideDynamicRange = &ONVIFWideDynamicRange{Mode: "OFF"}
		}
		if upd.WDRMode != nil {
			cur.WideDynamicRange.Mode = strings.ToUpper(strings.TrimSpace(*upd.WDRMode))
		}
		if upd.WDRLevel != nil {
			cur.WideDynamicRange.Level = *upd.WDRLevel
		}
	}
	if upd.WhiteBalanceMode != nil || upd.WhiteBalanceCrGain != nil || upd.WhiteBalanceCbGain != nil {
		if cur.WhiteBalance == nil {
			cur.WhiteBalance = &ONVIFWhiteBalance{Mode: "AUTO"}
		}
		if upd.WhiteBalanceMode != nil {
			cur.WhiteBalance.Mode = strings.ToUpper(strings.TrimSpace(*upd.WhiteBalanceMode))
		}
		if upd.WhiteBalanceCrGain != nil {
			cur.WhiteBalance.CrGain = *upd.WhiteBalanceCrGain
		}
		if upd.WhiteBalanceCbGain != nil {
			cur.WhiteBalance.CbGain = *upd.WhiteBalanceCbGain
		}
	}

	// Build <timg:ImagingSettings> in strict ONVIF ImagingSettings20 XSD element order.
	var inner strings.Builder
	if cur.BacklightCompensation != nil && cur.BacklightCompensation.Mode != "" {
		inner.WriteString(`<tt:BacklightCompensation>`)
		fmt.Fprintf(&inner, `<tt:Mode>%s</tt:Mode>`, xmlEscapeText(cur.BacklightCompensation.Mode))
		if strings.EqualFold(cur.BacklightCompensation.Mode, "ON") || upd.BacklightLevel != nil {
			fmt.Fprintf(&inner, `<tt:Level>%s</tt:Level>`, onvifFormatFloat(cur.BacklightCompensation.Level))
		}
		inner.WriteString(`</tt:BacklightCompensation>`)
	}
	if cur.HasBrightness {
		fmt.Fprintf(&inner, `<tt:Brightness>%s</tt:Brightness>`, onvifFormatFloat(cur.Brightness))
	}
	if cur.HasColorSaturation {
		fmt.Fprintf(&inner, `<tt:ColorSaturation>%s</tt:ColorSaturation>`, onvifFormatFloat(cur.ColorSaturation))
	}
	if cur.HasContrast {
		fmt.Fprintf(&inner, `<tt:Contrast>%s</tt:Contrast>`, onvifFormatFloat(cur.Contrast))
	}
	if cur.IrCutFilter != "" {
		fmt.Fprintf(&inner, `<tt:IrCutFilter>%s</tt:IrCutFilter>`, xmlEscapeText(cur.IrCutFilter))
	}
	if cur.HasSharpness {
		fmt.Fprintf(&inner, `<tt:Sharpness>%s</tt:Sharpness>`, onvifFormatFloat(cur.Sharpness))
	}
	if cur.WideDynamicRange != nil && cur.WideDynamicRange.Mode != "" {
		inner.WriteString(`<tt:WideDynamicRange>`)
		fmt.Fprintf(&inner, `<tt:Mode>%s</tt:Mode>`, xmlEscapeText(cur.WideDynamicRange.Mode))
		if strings.EqualFold(cur.WideDynamicRange.Mode, "ON") || upd.WDRLevel != nil {
			fmt.Fprintf(&inner, `<tt:Level>%s</tt:Level>`, onvifFormatFloat(cur.WideDynamicRange.Level))
		}
		inner.WriteString(`</tt:WideDynamicRange>`)
	}
	if cur.WhiteBalance != nil && cur.WhiteBalance.Mode != "" {
		inner.WriteString(`<tt:WhiteBalance>`)
		fmt.Fprintf(&inner, `<tt:Mode>%s</tt:Mode>`, xmlEscapeText(cur.WhiteBalance.Mode))
		if strings.EqualFold(cur.WhiteBalance.Mode, "MANUAL") {
			fmt.Fprintf(&inner, `<tt:CrGain>%s</tt:CrGain><tt:CbGain>%s</tt:CbGain>`,
				onvifFormatFloat(cur.WhiteBalance.CrGain),
				onvifFormatFloat(cur.WhiteBalance.CbGain))
		}
		inner.WriteString(`</tt:WhiteBalance>`)
	}

	body := fmt.Sprintf(`<timg:SetImagingSettings><timg:VideoSourceToken>%s</timg:VideoSourceToken><timg:ImagingSettings>%s</timg:ImagingSettings><timg:ForcePersistence>true</timg:ForcePersistence></timg:SetImagingSettings>`,
		xmlEscapeText(cur.VideoSourceToken), inner.String())
	_, err = c.soapCallPaths(ctx, onvifImagingPaths, body)
	return err
}

// GetImagingOptionsONVIF calls /onvif/Imaging GetOptions for 0-based channel ch0.
func (c *Client) GetImagingOptionsONVIF(ctx context.Context, ch0 int) (ONVIFImagingOptions, error) {
	var result ONVIFImagingOptions
	err := c.withVideoSourceTokenONVIF(ctx, ch0, func(token string) error {
		body := fmt.Sprintf(`<timg:GetOptions><timg:VideoSourceToken>%s</timg:VideoSourceToken></timg:GetOptions>`,
			xmlEscapeText(token))
		data, err := c.soapCallPaths(ctx, onvifImagingPaths, body)
		if err != nil {
			return err
		}
		type xmlFloatRange struct {
			Min float64 `xml:"Min"`
			Max float64 `xml:"Max"`
		}
		var env struct {
			Body struct {
				Resp struct {
					Opts struct {
						Brightness      *xmlFloatRange `xml:"Brightness"`
						ColorSaturation *xmlFloatRange `xml:"ColorSaturation"`
						Contrast        *xmlFloatRange `xml:"Contrast"`
						Sharpness       *xmlFloatRange `xml:"Sharpness"`
						IrCutFilter     []string       `xml:"IrCutFilterModes"`
						Backlight       *struct {
							Mode  []string       `xml:"Mode"`
							Level *xmlFloatRange `xml:"Level"`
						} `xml:"BacklightCompensation"`
						WDR *struct {
							Mode  []string       `xml:"Mode"`
							Level *xmlFloatRange `xml:"Level"`
						} `xml:"WideDynamicRange"`
						WhiteBalance *struct {
							Mode   []string       `xml:"Mode"`
							YrGain *xmlFloatRange `xml:"YrGain"`
							YbGain *xmlFloatRange `xml:"YbGain"`
							CrGain *xmlFloatRange `xml:"CrGain"`
							CbGain *xmlFloatRange `xml:"CbGain"`
						} `xml:"WhiteBalance"`
					} `xml:"ImagingOptions"`
				} `xml:"GetOptionsResponse"`
			} `xml:"Body"`
		}
		if err := xml.Unmarshal(data, &env); err != nil {
			return fmt.Errorf("tvt onvif Imaging.GetOptions decode: %w", err)
		}
		o := env.Body.Resp.Opts
		res := ONVIFImagingOptions{
			VideoSourceToken: token,
			IrCutFilterModes: trimStringSlice(o.IrCutFilter),
		}
		if o.Brightness != nil {
			res.Brightness = &ONVIFFloatRange{Min: o.Brightness.Min, Max: o.Brightness.Max}
		}
		if o.ColorSaturation != nil {
			res.ColorSaturation = &ONVIFFloatRange{Min: o.ColorSaturation.Min, Max: o.ColorSaturation.Max}
		}
		if o.Contrast != nil {
			res.Contrast = &ONVIFFloatRange{Min: o.Contrast.Min, Max: o.Contrast.Max}
		}
		if o.Sharpness != nil {
			res.Sharpness = &ONVIFFloatRange{Min: o.Sharpness.Min, Max: o.Sharpness.Max}
		}
		if o.Backlight != nil {
			res.BacklightModes = trimStringSlice(o.Backlight.Mode)
			if o.Backlight.Level != nil {
				res.BacklightLevel = &ONVIFFloatRange{Min: o.Backlight.Level.Min, Max: o.Backlight.Level.Max}
			}
		}
		if o.WDR != nil {
			res.WDRModes = trimStringSlice(o.WDR.Mode)
			if o.WDR.Level != nil {
				res.WDRLevel = &ONVIFFloatRange{Min: o.WDR.Level.Min, Max: o.WDR.Level.Max}
			}
		}
		if o.WhiteBalance != nil {
			res.WhiteBalanceModes = trimStringSlice(o.WhiteBalance.Mode)
			if o.WhiteBalance.YrGain != nil {
				res.WhiteBalanceCrGain = &ONVIFFloatRange{Min: o.WhiteBalance.YrGain.Min, Max: o.WhiteBalance.YrGain.Max}
			} else if o.WhiteBalance.CrGain != nil {
				res.WhiteBalanceCrGain = &ONVIFFloatRange{Min: o.WhiteBalance.CrGain.Min, Max: o.WhiteBalance.CrGain.Max}
			}
			if o.WhiteBalance.YbGain != nil {
				res.WhiteBalanceCbGain = &ONVIFFloatRange{Min: o.WhiteBalance.YbGain.Min, Max: o.WhiteBalance.YbGain.Max}
			} else if o.WhiteBalance.CbGain != nil {
				res.WhiteBalanceCbGain = &ONVIFFloatRange{Min: o.WhiteBalance.CbGain.Min, Max: o.WhiteBalance.CbGain.Max}
			}
		}
		result = res
		return nil
	})
	return result, err
}

func trimStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if v := strings.TrimSpace(s); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// --- 3. Media2 OSD (/onvif/Media2 or /onvif/media2) ---

// ONVIFOSD represents one OSD entry returned by Media2.GetOSDs.
type ONVIFOSD struct {
	Token            string
	VideoSourceToken string
	Channel          int // 1-based channel parsed from VideoSourceConfigurationToken or Token
	Type             string
	TextType         string // "Plain" | "Date" | "Time" | "DateAndTime"
	PlainText        string
	DateFormat       string
	TimeFormat       string
	FontSize         int
	PositionType     string // "UpperLeft" | "UpperRight" | "LowerLeft" | "LowerRight" | "Custom"
	PosX             float64
	PosY             float64
}

// ONVIFChannelOSD groups a single channel's PlainText (channel name) and DateAndTime OSDs.
type ONVIFChannelOSD struct {
	Channel  int // 1-based
	Plain    *ONVIFOSD
	DateTime *ONVIFOSD
	All      []ONVIFOSD
}

// ONVIFOSDUpdate carries partial updates for Media2.SetOSD on a channel's PlainText and/or DateAndTime OSDs.
type ONVIFOSDUpdate struct {
	Token         string // optional explicit OSD token override
	PlainText     *string
	PlainPosType  *string
	PlainPosX     *float64
	PlainPosY     *float64
	PlainFontSize *int

	DateFormat   *string
	TimeFormat   *string
	DatePosType  *string
	DatePosX     *float64
	DatePosY     *float64
	DateFontSize *int
}

// ONVIFOSDOptions summarizes Media2.GetOSDOptions capabilities.
type ONVIFOSDOptions struct {
	MaxTotal        int
	MaxPlainText    int
	MaxDateAndTime  int
	PositionOptions []string
	TextTypes       []string
	DateFormats     []string
	TimeFormats     []string
	FontSizeRange   ONVIFIntRange
}

func isPlainTextOSD(osd ONVIFOSD) bool {
	if strings.EqualFold(osd.TextType, "Plain") {
		return true
	}
	return osd.TextType == "" && strings.TrimSpace(osd.PlainText) != ""
}

func isDateTimeOSD(osd ONVIFOSD) bool {
	switch strings.ToLower(strings.TrimSpace(osd.TextType)) {
	case "dateandtime", "date", "time":
		return true
	default:
		return osd.DateFormat != "" || osd.TimeFormat != ""
	}
}

// GetOSDsONVIF calls Media2.GetOSDs and returns ALL OSDs across ALL channels 1..N
// (including TVT's last channel Ch16 / Ch04 which Media1/Media2 profiles omit).
func (c *Client) GetOSDsONVIF(ctx context.Context) ([]ONVIFOSD, error) {
	data, err := c.soapCallPaths(ctx, onvifMedia2Paths, `<tr2:GetOSDs/>`)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				OSDs []struct {
					Token            string `xml:"token,attr"`
					VideoSourceToken string `xml:"VideoSourceConfigurationToken"`
					Type             string `xml:"Type"`
					Position         struct {
						Type string `xml:"Type"`
						Pos  struct {
							X float64 `xml:"x,attr"`
							Y float64 `xml:"y,attr"`
						} `xml:"Pos"`
					} `xml:"Position"`
					TextString struct {
						Type       string `xml:"Type"`
						DateFormat string `xml:"DateFormat"`
						TimeFormat string `xml:"TimeFormat"`
						FontSize   int    `xml:"FontSize"`
						PlainText  string `xml:"PlainText"`
					} `xml:"TextString"`
				} `xml:"OSDs"`
			} `xml:"GetOSDsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt onvif GetOSDs decode: %w", err)
	}
	out := make([]ONVIFOSD, 0, len(env.Body.Resp.OSDs))
	for _, raw := range env.Body.Resp.OSDs {
		vsc := strings.TrimSpace(raw.VideoSourceToken)
		tok := strings.TrimSpace(raw.Token)
		ch := onvifParseChannelToken(vsc, tok)
		out = append(out, ONVIFOSD{
			Token:            tok,
			VideoSourceToken: vsc,
			Channel:          ch,
			Type:             strings.TrimSpace(raw.Type),
			TextType:         strings.TrimSpace(raw.TextString.Type),
			PlainText:        strings.TrimSpace(raw.TextString.PlainText),
			DateFormat:       strings.TrimSpace(raw.TextString.DateFormat),
			TimeFormat:       strings.TrimSpace(raw.TextString.TimeFormat),
			FontSize:         raw.TextString.FontSize,
			PositionType:     strings.TrimSpace(raw.Position.Type),
			PosX:             raw.Position.Pos.X,
			PosY:             raw.Position.Pos.Y,
		})
	}
	return out, nil
}

func (c *Client) queryOSDNameMapONVIF(ctx context.Context) map[int]string {
	out := make(map[int]string)
	osds, err := c.GetOSDsONVIF(ctx)
	if err != nil {
		return out
	}
	for _, osd := range osds {
		if osd.Channel > 0 && isPlainTextOSD(osd) && strings.TrimSpace(osd.PlainText) != "" {
			if _, exists := out[osd.Channel]; !exists {
				out[osd.Channel] = strings.TrimSpace(osd.PlainText)
			}
		}
	}
	return out
}

// GetChannelOSDONVIF returns PlainText and DateAndTime OSD configurations for 0-based channel ch0
// (works for ALL channels 1..N, including TVT Ch16 and Ch04).
func (c *Client) GetChannelOSDONVIF(ctx context.Context, ch0 int) (ONVIFChannelOSD, error) {
	ch1 := ch0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	all, err := c.GetOSDsONVIF(ctx)
	if err != nil {
		return ONVIFChannelOSD{Channel: ch1}, err
	}
	res := ONVIFChannelOSD{Channel: ch1}
	for i := range all {
		if all[i].Channel != ch1 {
			continue
		}
		item := all[i]
		res.All = append(res.All, item)
		if res.Plain == nil && isPlainTextOSD(item) {
			cp := item
			res.Plain = &cp
		} else if res.DateTime == nil && isDateTimeOSD(item) {
			cp := item
			res.DateTime = &cp
		}
	}
	if len(res.All) == 0 {
		return res, fmt.Errorf("tvt onvif GetChannelOSD: no OSD entries for channel %d", ch1)
	}
	return res, nil
}

func (c *Client) setSingleOSDONVIF(ctx context.Context, osd ONVIFOSD) error {
	osdType := osd.Type
	if osdType == "" {
		osdType = "Text"
	}
	posType := osd.PositionType
	if posType == "" {
		posType = "Custom"
	}
	posXML := fmt.Sprintf(`<tt:Type>%s</tt:Type>`, xmlEscapeText(posType))
	if strings.EqualFold(posType, "Custom") {
		posXML += fmt.Sprintf(`<tt:Pos x="%s" y="%s"/>`, onvifFormatFloat(osd.PosX), onvifFormatFloat(osd.PosY))
	}

	var ts strings.Builder
	textType := osd.TextType
	if textType == "" {
		if osd.DateFormat != "" || osd.TimeFormat != "" {
			textType = "DateAndTime"
		} else {
			textType = "Plain"
		}
	}
	fmt.Fprintf(&ts, `<tt:Type>%s</tt:Type>`, xmlEscapeText(textType))
	if isDateTimeOSD(osd) {
		if osd.DateFormat != "" {
			fmt.Fprintf(&ts, `<tt:DateFormat>%s</tt:DateFormat>`, xmlEscapeText(osd.DateFormat))
		}
		if osd.TimeFormat != "" {
			fmt.Fprintf(&ts, `<tt:TimeFormat>%s</tt:TimeFormat>`, xmlEscapeText(osd.TimeFormat))
		}
	}
	if osd.FontSize > 0 {
		fmt.Fprintf(&ts, `<tt:FontSize>%d</tt:FontSize>`, osd.FontSize)
	}
	if strings.EqualFold(textType, "Plain") {
		fmt.Fprintf(&ts, `<tt:PlainText>%s</tt:PlainText>`, xmlEscapeText(osd.PlainText))
	}

	body := fmt.Sprintf(`<tr2:SetOSD><tr2:OSD token="%s"><tt:VideoSourceConfigurationToken>%s</tt:VideoSourceConfigurationToken><tt:Type>%s</tt:Type><tt:Position>%s</tt:Position><tt:TextString>%s</tt:TextString></tr2:OSD></tr2:SetOSD>`,
		xmlEscapeText(osd.Token),
		xmlEscapeText(osd.VideoSourceToken),
		xmlEscapeText(osdType),
		posXML,
		ts.String(),
	)
	_, err := c.soapCallPaths(ctx, onvifMedia2Paths, body)
	return err
}

// SetOSDONVIF updates PlainText and/or DateAndTime OSD configurations on 0-based channel ch0
// via Media2.SetOSD (works for ALL channels 1..N including Ch16 & Ch04).
func (c *Client) SetOSDONVIF(ctx context.Context, ch0 int, upd ONVIFOSDUpdate) error {
	wantPlain := upd.PlainText != nil || upd.PlainPosType != nil || upd.PlainPosX != nil || upd.PlainPosY != nil || upd.PlainFontSize != nil
	wantDate := upd.DateFormat != nil || upd.TimeFormat != nil || upd.DatePosType != nil || upd.DatePosX != nil || upd.DatePosY != nil || upd.DateFontSize != nil
	if !wantPlain && !wantDate {
		return fmt.Errorf("tvt onvif SetOSD: no fields to update")
	}

	chOSD, err := c.GetChannelOSDONVIF(ctx, ch0)
	if err != nil {
		return err
	}

	findByToken := func(tok string) *ONVIFOSD {
		if tok == "" {
			return nil
		}
		for i := range chOSD.All {
			if chOSD.All[i].Token == tok {
				cp := chOSD.All[i]
				return &cp
			}
		}
		return nil
	}

	if wantPlain {
		target := chOSD.Plain
		if target == nil && upd.Token != "" {
			target = findByToken(upd.Token)
		}
		if target == nil {
			return fmt.Errorf("tvt onvif SetOSD: plain-text OSD not found on channel %d", ch0+1)
		}
		next := *target
		if upd.PlainText != nil {
			next.PlainText = *upd.PlainText
		}
		if upd.PlainPosType != nil && strings.TrimSpace(*upd.PlainPosType) != "" {
			next.PositionType = strings.TrimSpace(*upd.PlainPosType)
		}
		if upd.PlainPosX != nil {
			next.PosX = *upd.PlainPosX
		}
		if upd.PlainPosY != nil {
			next.PosY = *upd.PlainPosY
		}
		if upd.PlainFontSize != nil && *upd.PlainFontSize > 0 {
			next.FontSize = *upd.PlainFontSize
		}
		if err := c.setSingleOSDONVIF(ctx, next); err != nil {
			return err
		}
	}

	if wantDate {
		target := chOSD.DateTime
		if target == nil && upd.Token != "" {
			target = findByToken(upd.Token)
		}
		if target == nil {
			return fmt.Errorf("tvt onvif SetOSD: date/time OSD not found on channel %d", ch0+1)
		}
		next := *target
		if upd.DateFormat != nil {
			next.DateFormat = strings.TrimSpace(*upd.DateFormat)
		}
		if upd.TimeFormat != nil {
			next.TimeFormat = strings.TrimSpace(*upd.TimeFormat)
		}
		if upd.DatePosType != nil && strings.TrimSpace(*upd.DatePosType) != "" {
			next.PositionType = strings.TrimSpace(*upd.DatePosType)
		}
		if upd.DatePosX != nil {
			next.PosX = *upd.DatePosX
		}
		if upd.DatePosY != nil {
			next.PosY = *upd.DatePosY
		}
		if upd.DateFontSize != nil && *upd.DateFontSize > 0 {
			next.FontSize = *upd.DateFontSize
		}
		if err := c.setSingleOSDONVIF(ctx, next); err != nil {
			return err
		}
	}
	return nil
}

// GetOSDOptionsONVIF calls Media2.GetOSDOptions for 0-based channel ch0.
func (c *Client) GetOSDOptionsONVIF(ctx context.Context, ch0 int) (ONVIFOSDOptions, error) {
	ch1 := ch0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	cfgTok := fmt.Sprintf("entities_%d_0_1", ch1)
	body := fmt.Sprintf(`<tr2:GetOSDOptions><tr2:ConfigurationToken>%s</tr2:ConfigurationToken></tr2:GetOSDOptions>`,
		xmlEscapeText(cfgTok))
	data, err := c.soapCallPaths(ctx, onvifMedia2Paths, body)
	if err != nil && !errors.Is(err, ErrAuthFailed) {
		if chOSD, cerr := c.GetChannelOSDONVIF(ctx, ch0); cerr == nil && len(chOSD.All) > 0 && chOSD.All[0].VideoSourceToken != "" && chOSD.All[0].VideoSourceToken != cfgTok {
			altBody := fmt.Sprintf(`<tr2:GetOSDOptions><tr2:ConfigurationToken>%s</tr2:ConfigurationToken></tr2:GetOSDOptions>`,
				xmlEscapeText(chOSD.All[0].VideoSourceToken))
			if data2, err2 := c.soapCallPaths(ctx, onvifMedia2Paths, altBody); err2 == nil {
				data, err = data2, nil
			}
		}
	}
	if err != nil {
		return ONVIFOSDOptions{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Opts struct {
					Max struct {
						Total       int `xml:"Total,attr"`
						PlainText   int `xml:"PlainText,attr"`
						DateAndTime int `xml:"DateAndTime,attr"`
					} `xml:"MaximumNumberOfOSDs"`
					PositionOption []string `xml:"PositionOption"`
					TextOption     struct {
						Type          []string `xml:"Type"`
						DateFormat    []string `xml:"DateFormat"`
						TimeFormat    []string `xml:"TimeFormat"`
						FontSizeRange struct {
							Min int `xml:"Min"`
							Max int `xml:"Max"`
						} `xml:"FontSizeRange"`
					} `xml:"TextOption"`
				} `xml:"OSDOptions"`
			} `xml:"GetOSDOptionsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return ONVIFOSDOptions{}, fmt.Errorf("tvt onvif GetOSDOptions decode: %w", err)
	}
	o := env.Body.Resp.Opts
	return ONVIFOSDOptions{
		MaxTotal:        o.Max.Total,
		MaxPlainText:    o.Max.PlainText,
		MaxDateAndTime:  o.Max.DateAndTime,
		PositionOptions: trimStringSlice(o.PositionOption),
		TextTypes:       trimStringSlice(o.TextOption.Type),
		DateFormats:     trimStringSlice(o.TextOption.DateFormat),
		TimeFormats:     trimStringSlice(o.TextOption.TimeFormat),
		FontSizeRange:   ONVIFIntRange{Min: o.TextOption.FontSizeRange.Min, Max: o.TextOption.FontSizeRange.Max},
	}, nil
}

// --- 4. Media2 Audio (/onvif/Media2 or /onvif/media2) ---

// ONVIFAudioEncoderConfig represents one Media2 AudioEncoder2Configuration.
type ONVIFAudioEncoderConfig struct {
	Token       string
	Name        string
	UseCount    int
	Channel     int
	Encoding    string // normalized e.g. "G.711U", "G.711A", "AAC"
	RawEncoding string // raw ONVIF e.g. "PCMU", "G711", "PCMA", "AAC"
	Bitrate     int    // kbps
	SampleRate  int    // kHz
}

// ONVIFAudioEncoderOption represents one supported audio codec option from Media2.
type ONVIFAudioEncoderOption struct {
	Encoding    string
	RawEncoding string
	Bitrates    []int
	SampleRates []int
}

// ONVIFAudioEncoderUpdate carries partial updates for Media2.SetAudioEncoderConfiguration.
type ONVIFAudioEncoderUpdate struct {
	Encoding   *string // "G.711U" | "PCMU" | "G.711A" | "PCMA" | "G711" | "AAC"
	Bitrate    *int    // kbps
	SampleRate *int    // kHz
}

// GetAudioEncoderONVIF queries Media2.GetAudioEncoderConfigurations for 0-based channel ch0.
func (c *Client) GetAudioEncoderONVIF(ctx context.Context, ch0 int) (ONVIFAudioEncoderConfig, error) {
	ch1 := ch0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	data, err := c.soapCallPaths(ctx, onvifMedia2Paths, `<tr2:GetAudioEncoderConfigurations/>`)
	if err != nil {
		return ONVIFAudioEncoderConfig{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Configs []struct {
					Token      string `xml:"token,attr"`
					Name       string `xml:"Name"`
					UseCount   int    `xml:"UseCount"`
					Encoding   string `xml:"Encoding"`
					Bitrate    int    `xml:"Bitrate"`
					SampleRate int    `xml:"SampleRate"`
				} `xml:"Configurations"`
			} `xml:"GetAudioEncoderConfigurationsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return ONVIFAudioEncoderConfig{}, fmt.Errorf("tvt onvif GetAudioEncoderConfigurations decode: %w", err)
	}
	for _, cfg := range env.Body.Resp.Configs {
		ch := onvifParseChannelToken(cfg.Token, cfg.Name)
		if ch == ch1 || (len(env.Body.Resp.Configs) == 1 && ch0 == 0) {
			rawEnc := strings.TrimSpace(cfg.Encoding)
			return ONVIFAudioEncoderConfig{
				Token:       strings.TrimSpace(cfg.Token),
				Name:        strings.TrimSpace(cfg.Name),
				UseCount:    cfg.UseCount,
				Channel:     ch1,
				Encoding:    normalizeONVIFAudio(rawEnc),
				RawEncoding: rawEnc,
				Bitrate:     cfg.Bitrate,
				SampleRate:  cfg.SampleRate,
			}, nil
		}
	}
	return ONVIFAudioEncoderConfig{}, fmt.Errorf("tvt onvif audio encoder configuration not found for ch=%d", ch1)
}

// GetAudioEncoderOptionsONVIF calls Media2.GetAudioEncoderConfigurationOptions for 0-based channel ch0.
func (c *Client) GetAudioEncoderOptionsONVIF(ctx context.Context, ch0 int) ([]ONVIFAudioEncoderOption, error) {
	ch1 := ch0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	var body string
	if cur, err := c.GetAudioEncoderONVIF(ctx, ch0); err == nil && cur.Token != "" {
		body = fmt.Sprintf(`<tr2:GetAudioEncoderConfigurationOptions><tr2:ConfigurationToken>%s</tr2:ConfigurationToken></tr2:GetAudioEncoderConfigurationOptions>`,
			xmlEscapeText(cur.Token))
	} else {
		body = fmt.Sprintf(`<tr2:GetAudioEncoderConfigurationOptions><tr2:ProfileToken>Profile_%d_0</tr2:ProfileToken></tr2:GetAudioEncoderConfigurationOptions>`, ch1)
	}
	data, err := c.soapCallPaths(ctx, onvifMedia2Paths, body)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Options []struct {
					Encoding    string `xml:"Encoding"`
					BitrateList struct {
						Items []int `xml:"Items"`
					} `xml:"BitrateList"`
					SampleRateList struct {
						Items []int `xml:"Items"`
					} `xml:"SampleRateList"`
				} `xml:"Options"`
			} `xml:"GetAudioEncoderConfigurationOptionsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt onvif GetAudioEncoderConfigurationOptions decode: %w", err)
	}
	out := make([]ONVIFAudioEncoderOption, 0, len(env.Body.Resp.Options))
	for _, o := range env.Body.Resp.Options {
		rawEnc := strings.TrimSpace(o.Encoding)
		out = append(out, ONVIFAudioEncoderOption{
			Encoding:    normalizeONVIFAudio(rawEnc),
			RawEncoding: rawEnc,
			Bitrates:    o.BitrateList.Items,
			SampleRates: o.SampleRateList.Items,
		})
	}
	return out, nil
}

// SetAudioEncoderONVIF reads the current Media2 AudioEncoder2Configuration for ch0, merges upd,
// and applies it via Media2.SetAudioEncoderConfiguration.
func (c *Client) SetAudioEncoderONVIF(ctx context.Context, ch0 int, upd ONVIFAudioEncoderUpdate) error {
	cur, err := c.GetAudioEncoderONVIF(ctx, ch0)
	if err != nil {
		return err
	}
	rawEnc := cur.RawEncoding
	if upd.Encoding != nil && strings.TrimSpace(*upd.Encoding) != "" {
		rawEnc = onvifDenormAudio(*upd.Encoding, cur.RawEncoding)
	}
	bitrate := cur.Bitrate
	if upd.Bitrate != nil && *upd.Bitrate > 0 {
		bitrate = *upd.Bitrate
	}
	sampleRate := cur.SampleRate
	if upd.SampleRate != nil && *upd.SampleRate > 0 {
		sampleRate = *upd.SampleRate
	}
	name := cur.Name
	if name == "" {
		name = cur.Token
	}
	useCount := cur.UseCount
	if useCount <= 0 {
		useCount = 1
	}
	body := fmt.Sprintf(`<tr2:SetAudioEncoderConfiguration><tr2:Configuration token="%s"><tt:Name>%s</tt:Name><tt:UseCount>%d</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Bitrate>%d</tt:Bitrate><tt:SampleRate>%d</tt:SampleRate></tr2:Configuration></tr2:SetAudioEncoderConfiguration>`,
		xmlEscapeText(cur.Token),
		xmlEscapeText(name),
		useCount,
		xmlEscapeText(rawEnc),
		bitrate,
		sampleRate,
	)
	_, err = c.soapCallPaths(ctx, onvifMedia2Paths, body)
	return err
}

// --- 5. Device Network & Protocols (/onvif/device_service) ---

// ONVIFNetworkInterface summarizes one NIC from Device.GetNetworkInterfaces.
type ONVIFNetworkInterface struct {
	Token        string
	Name         string
	HwAddress    string
	MTU          int
	Enabled      bool
	IPv4Enabled  bool
	DHCP         bool
	Address      string
	PrefixLength int
	SubnetMask   string
}

// ONVIFNetworkInterfaceUpdate carries updates for Device.SetNetworkInterfaces.
type ONVIFNetworkInterfaceUpdate struct {
	Token        string
	Enabled      *bool
	MTU          *int
	DHCP         *bool
	Address      string
	PrefixLength int
	SubnetMask   string
}

// ONVIFDNSInfo summarizes DNS configuration from Device.GetDNS.
type ONVIFDNSInfo struct {
	FromDHCP      bool
	SearchDomains []string
	DNSFromDHCP   []string
	DNSManual     []string
	Servers       []string
}

// ONVIFNetworkProtocol describes one network protocol entry (HTTP/HTTPS/RTSP).
type ONVIFNetworkProtocol struct {
	Name    string // "HTTP" | "HTTPS" | "RTSP"
	Enabled bool
	Ports   []int
	Port    int // primary port (Ports[0])
}

// GetNetworkInterfacesONVIF calls Device.GetNetworkInterfaces.
func (c *Client) GetNetworkInterfacesONVIF(ctx context.Context) ([]ONVIFNetworkInterface, error) {
	data, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:GetNetworkInterfaces/>`)
	if err != nil {
		return nil, err
	}
	type ipAddr struct {
		Address      string `xml:"Address"`
		PrefixLength int    `xml:"PrefixLength"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Ifaces []struct {
					Token   string `xml:"token,attr"`
					Enabled bool   `xml:"Enabled"`
					Info    struct {
						Name      string `xml:"Name"`
						HwAddress string `xml:"HwAddress"`
						MTU       int    `xml:"MTU"`
					} `xml:"Info"`
					IPv4 struct {
						Enabled bool `xml:"Enabled"`
						Config  struct {
							Manual   []ipAddr `xml:"Manual"`
							FromDHCP *ipAddr  `xml:"FromDHCP"`
							DHCP     bool     `xml:"DHCP"`
						} `xml:"Config"`
					} `xml:"IPv4"`
				} `xml:"NetworkInterfaces"`
			} `xml:"GetNetworkInterfacesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt onvif GetNetworkInterfaces decode: %w", err)
	}
	out := make([]ONVIFNetworkInterface, 0, len(env.Body.Resp.Ifaces))
	for _, nif := range env.Body.Resp.Ifaces {
		var addr string
		var prefix int
		if nif.IPv4.Config.DHCP && nif.IPv4.Config.FromDHCP != nil && strings.TrimSpace(nif.IPv4.Config.FromDHCP.Address) != "" {
			addr = strings.TrimSpace(nif.IPv4.Config.FromDHCP.Address)
			prefix = nif.IPv4.Config.FromDHCP.PrefixLength
		} else if len(nif.IPv4.Config.Manual) > 0 {
			addr = strings.TrimSpace(nif.IPv4.Config.Manual[0].Address)
			prefix = nif.IPv4.Config.Manual[0].PrefixLength
		} else if nif.IPv4.Config.FromDHCP != nil {
			addr = strings.TrimSpace(nif.IPv4.Config.FromDHCP.Address)
			prefix = nif.IPv4.Config.FromDHCP.PrefixLength
		}
		name := strings.TrimSpace(nif.Info.Name)
		tok := strings.TrimSpace(nif.Token)
		if name == "" {
			name = tok
		}
		out = append(out, ONVIFNetworkInterface{
			Token:        tok,
			Name:         name,
			HwAddress:    strings.TrimSpace(nif.Info.HwAddress),
			MTU:          nif.Info.MTU,
			Enabled:      nif.Enabled,
			IPv4Enabled:  nif.IPv4.Enabled,
			DHCP:         nif.IPv4.Config.DHCP,
			Address:      addr,
			PrefixLength: prefix,
			SubnetMask:   onvifPrefixToMask(prefix),
		})
	}
	return out, nil
}

// SetNetworkInterfacesONVIF updates NIC settings (IPv4 static/DHCP, MTU, Enabled) via
// Device.SetNetworkInterfaces and reports whether the device requires a reboot.
func (c *Client) SetNetworkInterfacesONVIF(ctx context.Context, upd ONVIFNetworkInterfaceUpdate) (bool, error) {
	ifaces, err := c.GetNetworkInterfacesONVIF(ctx)
	if err != nil {
		return false, err
	}
	var cur *ONVIFNetworkInterface
	tok := strings.TrimSpace(upd.Token)
	for i := range ifaces {
		if tok == "" || ifaces[i].Token == tok || ifaces[i].Name == tok {
			cur = &ifaces[i]
			break
		}
	}
	if cur == nil {
		if tok == "" {
			return false, fmt.Errorf("tvt onvif SetNetworkInterfaces: no network interfaces found")
		}
		cur = &ONVIFNetworkInterface{Token: tok, Enabled: true, IPv4Enabled: true}
	}

	enabled := cur.Enabled
	if upd.Enabled != nil {
		enabled = *upd.Enabled
	}
	mtu := cur.MTU
	if upd.MTU != nil {
		if *upd.MTU < 576 || *upd.MTU > 9000 {
			return false, fmt.Errorf("tvt onvif SetNetworkInterfaces: invalid MTU %d", *upd.MTU)
		}
		mtu = *upd.MTU
	}
	dhcp := cur.DHCP
	if upd.DHCP != nil {
		dhcp = *upd.DHCP
	}
	addr := strings.TrimSpace(upd.Address)
	if addr == "" && !dhcp {
		addr = cur.Address
	}
	prefix := upd.PrefixLength
	if prefix <= 0 && strings.TrimSpace(upd.SubnetMask) != "" {
		prefix = onvifMaskToPrefix(upd.SubnetMask)
	}
	if prefix <= 0 && !dhcp {
		prefix = cur.PrefixLength
	}
	if !dhcp {
		if addr != "" && !onvifValidIPv4(addr) {
			return false, fmt.Errorf("tvt onvif SetNetworkInterfaces: invalid IPv4 address %q", addr)
		}
		if addr != "" && (prefix <= 0 || prefix > 32) {
			return false, fmt.Errorf("tvt onvif SetNetworkInterfaces: invalid prefix length %d", prefix)
		}
	}

	var cfg strings.Builder
	fmt.Fprintf(&cfg, `<tt:Enabled>%t</tt:Enabled>`, enabled)
	if mtu > 0 {
		fmt.Fprintf(&cfg, `<tt:MTU>%d</tt:MTU>`, mtu)
	}
	cfg.WriteString(`<tt:IPv4><tt:Enabled>true</tt:Enabled>`)
	if !dhcp && addr != "" {
		fmt.Fprintf(&cfg, `<tt:Manual><tt:Address>%s</tt:Address><tt:PrefixLength>%d</tt:PrefixLength></tt:Manual>`,
			xmlEscapeText(addr), prefix)
	}
	fmt.Fprintf(&cfg, `<tt:DHCP>%t</tt:DHCP></tt:IPv4>`, dhcp)

	body := fmt.Sprintf(`<tds:SetNetworkInterfaces><tds:InterfaceToken>%s</tds:InterfaceToken><tds:NetworkInterface>%s</tds:NetworkInterface></tds:SetNetworkInterfaces>`,
		xmlEscapeText(cur.Token), cfg.String())
	data, err := c.soapCallPaths(ctx, onvifDevicePaths, body)
	if err != nil {
		return false, err
	}
	var env struct {
		Body struct {
			Resp struct {
				RebootNeeded bool `xml:"RebootNeeded"`
			} `xml:"SetNetworkInterfacesResponse"`
		} `xml:"Body"`
	}
	_ = xml.Unmarshal(data, &env)
	return env.Body.Resp.RebootNeeded, nil
}

// GetDNSONVIF calls Device.GetDNS.
func (c *Client) GetDNSONVIF(ctx context.Context) (ONVIFDNSInfo, error) {
	data, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:GetDNS/>`)
	if err != nil {
		return ONVIFDNSInfo{}, err
	}
	type dnsAddr struct {
		IPv4 string `xml:"IPv4Address"`
		IPv6 string `xml:"IPv6Address"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Info struct {
					FromDHCP     bool      `xml:"FromDHCP"`
					SearchDomain []string  `xml:"SearchDomain"`
					DNSFromDHCP  []dnsAddr `xml:"DNSFromDHCP"`
					DNSManual    []dnsAddr `xml:"DNSManual"`
				} `xml:"DNSInformation"`
			} `xml:"GetDNSResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return ONVIFDNSInfo{}, fmt.Errorf("tvt onvif GetDNS decode: %w", err)
	}
	extract := func(in []dnsAddr) []string {
		var out []string
		for _, a := range in {
			if s := strings.TrimSpace(a.IPv4); s != "" {
				out = append(out, s)
			} else if s := strings.TrimSpace(a.IPv6); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	info := ONVIFDNSInfo{
		FromDHCP:      env.Body.Resp.Info.FromDHCP,
		SearchDomains: trimStringSlice(env.Body.Resp.Info.SearchDomain),
		DNSFromDHCP:   extract(env.Body.Resp.Info.DNSFromDHCP),
		DNSManual:     extract(env.Body.Resp.Info.DNSManual),
	}
	if info.FromDHCP && len(info.DNSFromDHCP) > 0 {
		info.Servers = append([]string(nil), info.DNSFromDHCP...)
	} else {
		info.Servers = append([]string(nil), info.DNSManual...)
	}
	return info, nil
}

// SetDNSONVIF configures manual IPv4 DNS servers (or DHCP DNS if both dns1 and dns2 are empty)
// via Device.SetDNS.
func (c *Client) SetDNSONVIF(ctx context.Context, dns1, dns2 string) error {
	var servers []string
	for _, raw := range []string{dns1, dns2} {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if !onvifValidIPv4(s) {
			return fmt.Errorf("tvt onvif SetDNS: invalid IPv4 DNS %q", s)
		}
		servers = append(servers, s)
	}
	if len(servers) == 0 {
		_, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:SetDNS><tds:FromDHCP>true</tds:FromDHCP></tds:SetDNS>`)
		return err
	}
	var b strings.Builder
	b.WriteString(`<tds:SetDNS><tds:FromDHCP>false</tds:FromDHCP>`)
	for _, s := range servers {
		fmt.Fprintf(&b, `<tds:DNSManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>%s</tt:IPv4Address></tds:DNSManual>`, xmlEscapeText(s))
	}
	b.WriteString(`</tds:SetDNS>`)
	_, err := c.soapCallPaths(ctx, onvifDevicePaths, b.String())
	return err
}

// GetDefaultGatewayONVIF calls Device.GetNetworkDefaultGateway and returns IPv4 gateway addresses.
func (c *Client) GetDefaultGatewayONVIF(ctx context.Context) ([]string, error) {
	data, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:GetNetworkDefaultGateway/>`)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				GW struct {
					IPv4 []string `xml:"IPv4Address"`
					IPv6 []string `xml:"IPv6Address"`
				} `xml:"NetworkGateway"`
			} `xml:"GetNetworkDefaultGatewayResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt onvif GetNetworkDefaultGateway decode: %w", err)
	}
	out := trimStringSlice(env.Body.Resp.GW.IPv4)
	if len(out) == 0 {
		out = trimStringSlice(env.Body.Resp.GW.IPv6)
	}
	return out, nil
}

// SetDefaultGatewayONVIF updates the IPv4 default gateway via Device.SetNetworkDefaultGateway.
func (c *Client) SetDefaultGatewayONVIF(ctx context.Context, gw string) error {
	gw = strings.TrimSpace(gw)
	if gw == "" || !onvifValidIPv4(gw) {
		return fmt.Errorf("tvt onvif SetNetworkDefaultGateway: invalid IPv4 gateway %q", gw)
	}
	body := fmt.Sprintf(`<tds:SetNetworkDefaultGateway><tds:IPv4Address>%s</tds:IPv4Address></tds:SetNetworkDefaultGateway>`,
		xmlEscapeText(gw))
	_, err := c.soapCallPaths(ctx, onvifDevicePaths, body)
	return err
}

// GetNetworkProtocolsONVIF calls Device.GetNetworkProtocols (HTTP/HTTPS/RTSP ports and enabled state).
func (c *Client) GetNetworkProtocolsONVIF(ctx context.Context) ([]ONVIFNetworkProtocol, error) {
	data, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:GetNetworkProtocols/>`)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Protocols []struct {
					Name    string `xml:"Name"`
					Enabled bool   `xml:"Enabled"`
					Ports   []int  `xml:"Port"`
				} `xml:"NetworkProtocols"`
			} `xml:"GetNetworkProtocolsResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt onvif GetNetworkProtocols decode: %w", err)
	}
	out := make([]ONVIFNetworkProtocol, 0, len(env.Body.Resp.Protocols))
	for _, p := range env.Body.Resp.Protocols {
		nm := strings.TrimSpace(p.Name)
		if nm == "" {
			continue
		}
		primary := 0
		if len(p.Ports) > 0 {
			primary = p.Ports[0]
		}
		out = append(out, ONVIFNetworkProtocol{
			Name:    nm,
			Enabled: p.Enabled,
			Ports:   p.Ports,
			Port:    primary,
		})
	}
	return out, nil
}

// SetNetworkProtocolsONVIF updates HTTP/HTTPS/RTSP protocol ports & enabled states via Device.SetNetworkProtocols.
func (c *Client) SetNetworkProtocolsONVIF(ctx context.Context, upd []ONVIFNetworkProtocol) error {
	if len(upd) == 0 {
		return fmt.Errorf("tvt onvif SetNetworkProtocols: empty protocol list")
	}
	var b strings.Builder
	b.WriteString(`<tds:SetNetworkProtocols>`)
	for _, p := range upd {
		nm := strings.ToUpper(strings.TrimSpace(p.Name))
		if nm == "" {
			return fmt.Errorf("tvt onvif SetNetworkProtocols: empty protocol name")
		}
		ports := p.Ports
		if len(ports) == 0 && p.Port > 0 {
			ports = []int{p.Port}
		}
		for _, port := range ports {
			if port < 1 || port > 65535 {
				return fmt.Errorf("tvt onvif SetNetworkProtocols: invalid port %d for %s", port, nm)
			}
		}
		fmt.Fprintf(&b, `<tds:NetworkProtocols><tt:Name>%s</tt:Name><tt:Enabled>%t</tt:Enabled>`, xmlEscapeText(nm), p.Enabled)
		for _, port := range ports {
			fmt.Fprintf(&b, `<tt:Port>%d</tt:Port>`, port)
		}
		b.WriteString(`</tds:NetworkProtocols>`)
	}
	b.WriteString(`</tds:SetNetworkProtocols>`)
	_, err := c.soapCallPaths(ctx, onvifDevicePaths, b.String())
	return err
}

// --- 6. Device Time & NTP (/onvif/device_service) ---

// ONVIFSystemDateTime holds Device.GetSystemDateAndTime results (including POSIX TZ and DST).
type ONVIFSystemDateTime struct {
	DateTimeType    string    // "Manual" | "NTP"
	DaylightSavings bool
	POSIXTZ         string    // e.g. "EST-10EST,M10.1.0,M4.1.0/3"
	UTCTime         time.Time
	LocalTime       time.Time
	OffsetMinutes   int
}

// ONVIFSystemDateTimeUpdate carries partial updates for Device.SetSystemDateAndTime.
type ONVIFSystemDateTimeUpdate struct {
	DateTimeType    string     // "Manual" | "NTP" (if empty, preserves current)
	DaylightSavings *bool      // if nil, preserves current
	POSIXTZ         *string    // if nil, preserves current
	UTCDateTime     *time.Time // sent when DateTimeType == "Manual" (defaults to time.Now().UTC() if nil)
}

// ONVIFNTPInfo holds Device.GetNTP results.
type ONVIFNTPInfo struct {
	FromDHCP    bool
	NTPFromDHCP []string
	NTPManual   []string
	Servers     []string
}

// GetSystemDateAndTimeONVIF calls Device.GetSystemDateAndTime and returns DateTimeType,
// DaylightSavings, POSIX TZ, UTC time, local time, and computed UTC offset minutes.
func (c *Client) GetSystemDateAndTimeONVIF(ctx context.Context) (ONVIFSystemDateTime, error) {
	data, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:GetSystemDateAndTime/>`)
	if err != nil {
		return ONVIFSystemDateTime{}, err
	}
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
		return ONVIFSystemDateTime{}, fmt.Errorf("tvt onvif GetSystemDateAndTime decode: %w", err)
	}
	s := env.Body.Resp.Sys
	res := ONVIFSystemDateTime{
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
				loc := time.FixedZone(fmt.Sprintf("TVT%+03d:%02d", diffMin/60, absInt(diffMin%60)), diffMin*60)
				res.LocalTime = time.Date(s.Local.Date.Year, time.Month(s.Local.Date.Month), s.Local.Date.Day,
					s.Local.Time.Hour, s.Local.Time.Minute, s.Local.Time.Second, 0, loc)
				c.mu.Lock()
				c.nvrLoc = loc
				c.mu.Unlock()
			} else {
				res.LocalTime = locAsUTC
			}
		} else {
			res.LocalTime = locAsUTC
		}
	}
	return res, nil
}

// SetSystemDateAndTimeONVIF updates DateTimeType (Manual/NTP), DaylightSavings, POSIX TZ,
// and/or manual UTC timestamp via Device.SetSystemDateAndTime.
func (c *Client) SetSystemDateAndTimeONVIF(ctx context.Context, upd ONVIFSystemDateTimeUpdate) error {
	dtType := strings.TrimSpace(upd.DateTimeType)
	var dst bool
	var tz string
	needCurrent := dtType == "" || upd.DaylightSavings == nil || upd.POSIXTZ == nil
	if needCurrent {
		if cur, err := c.GetSystemDateAndTimeONVIF(ctx); err == nil {
			if dtType == "" {
				dtType = cur.DateTimeType
			}
			dst = cur.DaylightSavings
			tz = cur.POSIXTZ
		}
	}
	if dtType == "" {
		dtType = "NTP"
	}
	if strings.EqualFold(dtType, "manual") {
		dtType = "Manual"
	} else if strings.EqualFold(dtType, "ntp") {
		dtType = "NTP"
	}
	if upd.DaylightSavings != nil {
		dst = *upd.DaylightSavings
	}
	if upd.POSIXTZ != nil {
		tz = strings.TrimSpace(*upd.POSIXTZ)
	}

	var b strings.Builder
	b.WriteString(`<tds:SetSystemDateAndTime>`)
	fmt.Fprintf(&b, `<tds:DateTimeType>%s</tds:DateTimeType>`, xmlEscapeText(dtType))
	fmt.Fprintf(&b, `<tds:DaylightSavings>%t</tds:DaylightSavings>`, dst)
	if tz != "" {
		fmt.Fprintf(&b, `<tds:TimeZone><tt:TZ>%s</tt:TZ></tds:TimeZone>`, xmlEscapeText(tz))
	}
	if dtType == "Manual" || upd.UTCDateTime != nil {
		t := time.Now().UTC()
		if upd.UTCDateTime != nil {
			t = upd.UTCDateTime.UTC()
		}
		fmt.Fprintf(&b, `<tds:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tds:UTCDateTime>`,
			t.Hour(), t.Minute(), t.Second(), t.Year(), int(t.Month()), t.Day())
	}
	b.WriteString(`</tds:SetSystemDateAndTime>`)

	if _, err := c.soapCallPaths(ctx, onvifDevicePaths, b.String()); err != nil {
		return err
	}
	// Invalidate cached NVR timezone location so subsequent RTSP replay URLs re-read it.
	c.mu.Lock()
	c.nvrLoc = nil
	c.mu.Unlock()
	return nil
}

// GetNTPONVIF calls Device.GetNTP.
func (c *Client) GetNTPONVIF(ctx context.Context) (ONVIFNTPInfo, error) {
	data, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:GetNTP/>`)
	if err != nil {
		return ONVIFNTPInfo{}, err
	}
	type ntpHost struct {
		IPv4 string `xml:"IPv4Address"`
		IPv6 string `xml:"IPv6Address"`
		DNS  string `xml:"DNSname"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Info struct {
					FromDHCP    bool      `xml:"FromDHCP"`
					NTPFromDHCP []ntpHost `xml:"NTPFromDHCP"`
					NTPManual   []ntpHost `xml:"NTPManual"`
				} `xml:"NTPInformation"`
			} `xml:"GetNTPResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return ONVIFNTPInfo{}, fmt.Errorf("tvt onvif GetNTP decode: %w", err)
	}
	extract := func(in []ntpHost) []string {
		var out []string
		for _, h := range in {
			switch {
			case strings.TrimSpace(h.DNS) != "":
				out = append(out, strings.TrimSpace(h.DNS))
			case strings.TrimSpace(h.IPv4) != "":
				out = append(out, strings.TrimSpace(h.IPv4))
			case strings.TrimSpace(h.IPv6) != "":
				out = append(out, strings.TrimSpace(h.IPv6))
			}
		}
		return out
	}
	info := ONVIFNTPInfo{
		FromDHCP:    env.Body.Resp.Info.FromDHCP,
		NTPFromDHCP: extract(env.Body.Resp.Info.NTPFromDHCP),
		NTPManual:   extract(env.Body.Resp.Info.NTPManual),
	}
	if info.FromDHCP && len(info.NTPFromDHCP) > 0 {
		info.Servers = append([]string(nil), info.NTPFromDHCP...)
	} else {
		info.Servers = append([]string(nil), info.NTPManual...)
	}
	return info, nil
}

// SetNTPONVIF configures manual NTP servers (or DHCP NTP when servers is empty) via Device.SetNTP.
func (c *Client) SetNTPONVIF(ctx context.Context, servers []string) error {
	clean := trimStringSlice(servers)
	if len(clean) == 0 {
		_, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:SetNTP><tds:FromDHCP>true</tds:FromDHCP></tds:SetNTP>`)
		return err
	}
	var b strings.Builder
	b.WriteString(`<tds:SetNTP><tds:FromDHCP>false</tds:FromDHCP>`)
	for _, s := range clean {
		if ip := net.ParseIP(s); ip != nil {
			if ip.To4() != nil {
				fmt.Fprintf(&b, `<tds:NTPManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>%s</tt:IPv4Address></tds:NTPManual>`, xmlEscapeText(s))
			} else {
				fmt.Fprintf(&b, `<tds:NTPManual><tt:Type>IPv6</tt:Type><tt:IPv6Address>%s</tt:IPv6Address></tds:NTPManual>`, xmlEscapeText(s))
			}
		} else {
			fmt.Fprintf(&b, `<tds:NTPManual><tt:Type>DNS</tt:Type><tt:DNSname>%s</tt:DNSname></tds:NTPManual>`, xmlEscapeText(s))
		}
	}
	b.WriteString(`</tds:SetNTP>`)
	_, err := c.soapCallPaths(ctx, onvifDevicePaths, b.String())
	return err
}

// --- 7. PTZ & Presets (/onvif/PTZ or /onvif/ptz) ---

// ONVIFPTZPreset represents one saved PTZ preset from PTZ.GetPresets.
type ONVIFPTZPreset struct {
	Token string
	Index int
	Name  string
	Pan   float64
	Tilt  float64
	Zoom  float64
}

// ONVIFPTZStatus holds live position and movement state from PTZ.GetStatus.
type ONVIFPTZStatus struct {
	Pan        float64
	Tilt       float64
	Zoom       float64
	PanTiltSt  string // "IDLE" | "MOVING" | "UNKNOWN"
	ZoomSt     string // "IDLE" | "MOVING" | "UNKNOWN"
	UTCTime    string
}

func (c *Client) discoverProfileTokenONVIF(ctx context.Context, ch0, stream int) string {
	ch1 := ch0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	if stream < 0 {
		stream = 0
	}
	data, err := c.soapCallPaths(ctx, onvifMedia1Paths, `<trt:GetProfiles/>`)
	if err != nil {
		return ""
	}
	var env struct {
		Body struct {
			Resp struct {
				Profiles []struct {
					Token string `xml:"token,attr"`
					Name  string `xml:"Name"`
				} `xml:"Profiles"`
			} `xml:"GetProfilesResponse"`
		} `xml:"Body"`
	}
	if xml.Unmarshal(data, &env) != nil || len(env.Body.Resp.Profiles) == 0 {
		return ""
	}
	for _, p := range env.Body.Resp.Profiles {
		tok := strings.TrimSpace(p.Token)
		if m := onvifProfileRe.FindStringSubmatch(tok); len(m) == 3 {
			cCh, _ := strconv.Atoi(m[1])
			cSt, _ := strconv.Atoi(m[2])
			if cCh == ch1 && cSt == stream {
				return tok
			}
		}
	}
	for _, p := range env.Body.Resp.Profiles {
		tok := strings.TrimSpace(p.Token)
		if onvifParseChannelToken(tok, p.Name) == ch1 {
			return tok
		}
	}
	if ch0 == 0 && len(env.Body.Resp.Profiles) > 0 {
		return strings.TrimSpace(env.Body.Resp.Profiles[0].Token)
	}
	return ""
}

func (c *Client) withProfileTokenONVIF(ctx context.Context, ch0 int, fn func(profToken string) error) error {
	ch1 := ch0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	defTok := fmt.Sprintf("Profile_%d_0", ch1)
	err := fn(defTok)
	if err == nil || errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrUnsupported) || ctx.Err() != nil {
		return err
	}
	if disc := c.discoverProfileTokenONVIF(ctx, ch0, 0); disc != "" && disc != defTok {
		if err2 := fn(disc); err2 == nil {
			return nil
		} else {
			return err2
		}
	}
	return err
}

// PTZContinuousMoveONVIF issues /onvif/PTZ ContinuousMove with pan/tilt/zoom velocities in [-1, 1].
func (c *Client) PTZContinuousMoveONVIF(ctx context.Context, ch0 int, pan, tilt, zoom float64) error {
	pan = onvifClampFloat(pan, -1, 1)
	tilt = onvifClampFloat(tilt, -1, 1)
	zoom = onvifClampFloat(zoom, -1, 1)
	if pan == 0 && tilt == 0 && zoom == 0 {
		return c.PTZStopONVIF(ctx, ch0)
	}
	return c.withProfileTokenONVIF(ctx, ch0, func(profToken string) error {
		var vel strings.Builder
		if pan != 0 || tilt != 0 {
			fmt.Fprintf(&vel, `<tt:PanTilt x="%s" y="%s"/>`, onvifFormatFloat(pan), onvifFormatFloat(tilt))
		}
		if zoom != 0 {
			fmt.Fprintf(&vel, `<tt:Zoom x="%s"/>`, onvifFormatFloat(zoom))
		}
		body := fmt.Sprintf(`<tptz:ContinuousMove><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:Velocity>%s</tptz:Velocity></tptz:ContinuousMove>`,
			xmlEscapeText(profToken), vel.String())
		_, err := c.soapCallPaths(ctx, onvifPTZPaths, body)
		return err
	})
}

// PTZStopONVIF stops pan/tilt and zoom motion via /onvif/PTZ Stop.
func (c *Client) PTZStopONVIF(ctx context.Context, ch0 int) error {
	return c.withProfileTokenONVIF(ctx, ch0, func(profToken string) error {
		body := fmt.Sprintf(`<tptz:Stop><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:PanTilt>true</tptz:PanTilt><tptz:Zoom>true</tptz:Zoom></tptz:Stop>`,
			xmlEscapeText(profToken))
		_, err := c.soapCallPaths(ctx, onvifPTZPaths, body)
		return err
	})
}

// GetPTZPresetsONVIF lists saved PTZ presets via /onvif/PTZ GetPresets.
func (c *Client) GetPTZPresetsONVIF(ctx context.Context, ch0 int) ([]ONVIFPTZPreset, error) {
	var out []ONVIFPTZPreset
	err := c.withProfileTokenONVIF(ctx, ch0, func(profToken string) error {
		body := fmt.Sprintf(`<tptz:GetPresets><tptz:ProfileToken>%s</tptz:ProfileToken></tptz:GetPresets>`,
			xmlEscapeText(profToken))
		data, err := c.soapCallPaths(ctx, onvifPTZPaths, body)
		if err != nil {
			return err
		}
		var env struct {
			Body struct {
				Resp struct {
					Presets []struct {
						Token string `xml:"token,attr"`
						Name  string `xml:"Name"`
						Pos   struct {
							PanTilt struct {
								X float64 `xml:"x,attr"`
								Y float64 `xml:"y,attr"`
							} `xml:"PanTilt"`
							Zoom struct {
								X float64 `xml:"x,attr"`
							} `xml:"Zoom"`
						} `xml:"PTZPosition"`
					} `xml:"Preset"`
				} `xml:"GetPresetsResponse"`
			} `xml:"Body"`
		}
		if err := xml.Unmarshal(data, &env); err != nil {
			return fmt.Errorf("tvt onvif GetPresets decode: %w", err)
		}
		list := make([]ONVIFPTZPreset, 0, len(env.Body.Resp.Presets))
		for _, p := range env.Body.Resp.Presets {
			tok := strings.TrimSpace(p.Token)
			idx := 0
			if n, perr := strconv.Atoi(tok); perr == nil && n > 0 {
				idx = n
			} else if m := onvifAnyNumRe.FindStringSubmatch(tok); len(m) == 2 {
				idx, _ = strconv.Atoi(m[1])
			}
			list = append(list, ONVIFPTZPreset{
				Token: tok,
				Index: idx,
				Name:  strings.TrimSpace(p.Name),
				Pan:   p.Pos.PanTilt.X,
				Tilt:  p.Pos.PanTilt.Y,
				Zoom:  p.Pos.Zoom.X,
			})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].Index != list[j].Index {
				return list[i].Index < list[j].Index
			}
			return list[i].Token < list[j].Token
		})
		out = list
		return nil
	})
	return out, err
}

// GotoPTZPresetONVIF moves the camera to the specified preset token via /onvif/PTZ GotoPreset.
func (c *Client) GotoPTZPresetONVIF(ctx context.Context, ch0 int, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("tvt onvif GotoPreset: empty preset token")
	}
	return c.withProfileTokenONVIF(ctx, ch0, func(profToken string) error {
		body := fmt.Sprintf(`<tptz:GotoPreset><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:PresetToken>%s</tptz:PresetToken></tptz:GotoPreset>`,
			xmlEscapeText(profToken), xmlEscapeText(token))
		_, err := c.soapCallPaths(ctx, onvifPTZPaths, body)
		return err
	})
}

// SetPTZPresetONVIF creates or updates a PTZ preset via /onvif/PTZ SetPreset and returns the preset token.
func (c *Client) SetPTZPresetONVIF(ctx context.Context, ch0 int, token, name string) (string, error) {
	token = strings.TrimSpace(token)
	name = strings.TrimSpace(name)
	var assigned string
	err := c.withProfileTokenONVIF(ctx, ch0, func(profToken string) error {
		var b strings.Builder
		fmt.Fprintf(&b, `<tptz:SetPreset><tptz:ProfileToken>%s</tptz:ProfileToken>`, xmlEscapeText(profToken))
		if name != "" {
			fmt.Fprintf(&b, `<tptz:PresetName>%s</tptz:PresetName>`, xmlEscapeText(name))
		}
		if token != "" {
			fmt.Fprintf(&b, `<tptz:PresetToken>%s</tptz:PresetToken>`, xmlEscapeText(token))
		}
		b.WriteString(`</tptz:SetPreset>`)
		data, err := c.soapCallPaths(ctx, onvifPTZPaths, b.String())
		if err != nil {
			return err
		}
		var env struct {
			Body struct {
				Resp struct {
					PresetToken string `xml:"PresetToken"`
				} `xml:"SetPresetResponse"`
			} `xml:"Body"`
		}
		if xml.Unmarshal(data, &env) == nil && strings.TrimSpace(env.Body.Resp.PresetToken) != "" {
			assigned = strings.TrimSpace(env.Body.Resp.PresetToken)
		} else {
			assigned = token
		}
		return nil
	})
	return assigned, err
}

// RemovePTZPresetONVIF deletes a PTZ preset via /onvif/PTZ RemovePreset.
func (c *Client) RemovePTZPresetONVIF(ctx context.Context, ch0 int, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("tvt onvif RemovePreset: empty preset token")
	}
	return c.withProfileTokenONVIF(ctx, ch0, func(profToken string) error {
		body := fmt.Sprintf(`<tptz:RemovePreset><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:PresetToken>%s</tptz:PresetToken></tptz:RemovePreset>`,
			xmlEscapeText(profToken), xmlEscapeText(token))
		_, err := c.soapCallPaths(ctx, onvifPTZPaths, body)
		return err
	})
}

// GetPTZStatusONVIF queries live PTZ position and movement status via /onvif/PTZ GetStatus.
func (c *Client) GetPTZStatusONVIF(ctx context.Context, ch0 int) (ONVIFPTZStatus, error) {
	var st ONVIFPTZStatus
	err := c.withProfileTokenONVIF(ctx, ch0, func(profToken string) error {
		body := fmt.Sprintf(`<tptz:GetStatus><tptz:ProfileToken>%s</tptz:ProfileToken></tptz:GetStatus>`,
			xmlEscapeText(profToken))
		data, err := c.soapCallPaths(ctx, onvifPTZPaths, body)
		if err != nil {
			return err
		}
		var env struct {
			Body struct {
				Resp struct {
					Status struct {
						Position struct {
							PanTilt struct {
								X float64 `xml:"x,attr"`
								Y float64 `xml:"y,attr"`
							} `xml:"PanTilt"`
							Zoom struct {
								X float64 `xml:"x,attr"`
							} `xml:"Zoom"`
						} `xml:"Position"`
						MoveStatus struct {
							PanTilt string `xml:"PanTilt"`
							Zoom    string `xml:"Zoom"`
						} `xml:"MoveStatus"`
						UtcTime string `xml:"UtcTime"`
					} `xml:"PTZStatus"`
				} `xml:"GetStatusResponse"`
			} `xml:"Body"`
		}
		if err := xml.Unmarshal(data, &env); err != nil {
			return fmt.Errorf("tvt onvif PTZ.GetStatus decode: %w", err)
		}
		p := env.Body.Resp.Status
		st = ONVIFPTZStatus{
			Pan:       p.Position.PanTilt.X,
			Tilt:      p.Position.PanTilt.Y,
			Zoom:      p.Position.Zoom.X,
			PanTiltSt: strings.TrimSpace(p.MoveStatus.PanTilt),
			ZoomSt:    strings.TrimSpace(p.MoveStatus.Zoom),
			UTCTime:   strings.TrimSpace(p.UtcTime),
		}
		return nil
	})
	return st, err
}

// --- 8. Device Users (/onvif/device_service) ---

// ONVIFUser holds sanitized user metadata from Device.GetUsers (ZERO password fields!).
type ONVIFUser struct {
	Username  string
	UserLevel string // "Administrator" | "Operator" | "User" | "Anonymous" | "Extended"
}

// GetUsersONVIF lists ONVIF users via Device.GetUsers (strictly never reading/returning passwords).
func (c *Client) GetUsersONVIF(ctx context.Context) ([]ONVIFUser, error) {
	data, err := c.soapCallPaths(ctx, onvifDevicePaths, `<tds:GetUsers/>`)
	if err != nil {
		return nil, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Users []struct {
					Username  string `xml:"Username"`
					UserLevel string `xml:"UserLevel"`
				} `xml:"User"`
			} `xml:"GetUsersResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt onvif GetUsers decode: %w", err)
	}
	out := make([]ONVIFUser, 0, len(env.Body.Resp.Users))
	for _, u := range env.Body.Resp.Users {
		nm := strings.TrimSpace(u.Username)
		if nm == "" {
			continue
		}
		out = append(out, ONVIFUser{
			Username:  nm,
			UserLevel: strings.TrimSpace(u.UserLevel),
		})
	}
	return out, nil
}

// CreateUsersONVIF creates a new ONVIF user via Device.CreateUsers.
func (c *Client) CreateUsersONVIF(ctx context.Context, name, pass, level string) error {
	name = strings.TrimSpace(name)
	if name == "" || pass == "" {
		return fmt.Errorf("tvt onvif CreateUsers: username and password are required")
	}
	lvl := normalizeONVIFUserLevel(level)
	if lvl == "" {
		return fmt.Errorf("tvt onvif CreateUsers: invalid user level %q", level)
	}
	body := fmt.Sprintf(`<tds:CreateUsers><tds:User><tt:Username>%s</tt:Username><tt:Password>%s</tt:Password><tt:UserLevel>%s</tt:UserLevel></tds:User></tds:CreateUsers>`,
		xmlEscapeText(name), xmlEscapeText(pass), xmlEscapeText(lvl))
	_, err := c.soapCallPaths(ctx, onvifDevicePaths, body)
	return err
}

func normalizeONVIFUserLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "user":
		return "User"
	case "admin", "administrator":
		return "Administrator"
	case "operator":
		return "Operator"
	case "anonymous":
		return "Anonymous"
	case "extended":
		return "Extended"
	default:
		return ""
	}
}

// DeleteUsersONVIF deletes an ONVIF user by username via Device.DeleteUsers.
func (c *Client) DeleteUsersONVIF(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("tvt onvif DeleteUsers: username is required")
	}
	body := fmt.Sprintf(`<tds:DeleteUsers><tds:Username>%s</tds:Username></tds:DeleteUsers>`,
		xmlEscapeText(name))
	_, err := c.soapCallPaths(ctx, onvifDevicePaths, body)
	return err
}

// --- 9. Recording Summary (/onvif/SearchRecording or /onvif/search) ---

// ONVIFRecordingSummary summarizes the archive time span and track count from SearchRecording.GetRecordingSummary.
type ONVIFRecordingSummary struct {
	DataFrom         time.Time
	DataUntil        time.Time
	NumberRecordings int
}

// GetRecordingSummaryONVIF calls SearchRecording.GetRecordingSummary.
func (c *Client) GetRecordingSummaryONVIF(ctx context.Context) (ONVIFRecordingSummary, error) {
	data, err := c.soapCallPaths(ctx, onvifSearchPaths, `<tse:GetRecordingSummary/>`)
	if err != nil {
		return ONVIFRecordingSummary{}, err
	}
	var env struct {
		Body struct {
			Resp struct {
				Summary struct {
					DataFrom         string `xml:"DataFrom"`
					DataUntil        string `xml:"DataUntil"`
					NumberRecordings int    `xml:"NumberRecordings"`
				} `xml:"Summary"`
			} `xml:"GetRecordingSummaryResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return ONVIFRecordingSummary{}, fmt.Errorf("tvt onvif GetRecordingSummary decode: %w", err)
	}
	s := env.Body.Resp.Summary
	out := ONVIFRecordingSummary{
		NumberRecordings: s.NumberRecordings,
	}
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(s.DataFrom)); err == nil {
		out.DataFrom = t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(s.DataUntil)); err == nil {
		out.DataUntil = t.UTC()
	}
	return out, nil
}

// --- 10. Media2 Privacy Masks (Plane 2 ONVIF Fallback when Mask="true") ---

// ONVIFMaskPoint represents one normalized vertex in ONVIF Media2 space:
// X runs -1.0 (left) -> +1.0 (right), Y runs +1.0 (TOP) -> -1.0 (BOTTOM).
type ONVIFMaskPoint struct {
	X float64
	Y float64
}

// ONVIFMask describes one ONVIF Media2 privacy mask polygon.
type ONVIFMask struct {
	Token              string
	ConfigurationToken string
	Polygon            []ONVIFMaskPoint
	Type               string // "Color" | "Pixelated" | "Mosaic" | "Blurred"
	Enabled            bool
}

// Media2MaskSupportedONVIF inspects Device.GetServices capabilities to determine
// whether this TVT device explicitly advertises ONVIF Media2 Privacy Masks
// (Mask="true"). TVT NVRs that omit Mask or report Mask="false" return false.
func (c *Client) Media2MaskSupportedONVIF(ctx context.Context) (supported bool, maxMasks int) {
	svcs, err := c.GetServicesONVIF(ctx)
	if err != nil {
		return false, 0
	}
	for _, s := range svcs {
		if !strings.Contains(strings.ToLower(s.Namespace), "/ver20/media/") {
			continue
		}
		if strings.TrimSpace(s.RawCaps) == "" {
			continue
		}
		dec := xml.NewDecoder(strings.NewReader("<root>" + s.RawCaps + "</root>"))
		for {
			tok, derr := dec.Token()
			if derr != nil {
				break
			}
			se, ok := tok.(xml.StartElement)
			if !ok {
				continue
			}
			if !strings.EqualFold(se.Name.Local, "Capabilities") && !strings.EqualFold(se.Name.Local, "Capabilities2") {
				continue
			}
			for _, a := range se.Attr {
				val := strings.TrimSpace(a.Value)
				switch strings.ToLower(a.Name.Local) {
				case "mask":
					supported = strings.EqualFold(val, "true") || val == "1"
				case "maxmasks", "maximumnumberofmasks":
					if n, nerr := strconv.Atoi(val); nerr == nil && n > 0 {
						maxMasks = n
					}
				}
			}
		}
	}
	return supported, maxMasks
}

// ResolveVideoSourceConfigTokenONVIF resolves the Media2 ConfigurationToken for
// 0-based channel ch0 (trying OSD VideoSourceToken discovery, then TVT's
// entities_<ch1>_0_1 convention).
func (c *Client) ResolveVideoSourceConfigTokenONVIF(ctx context.Context, ch0 int) string {
	ch1 := ch0 + 1
	if ch1 < 1 {
		ch1 = 1
	}
	if chOSD, err := c.GetChannelOSDONVIF(ctx, ch0); err == nil && len(chOSD.All) > 0 {
		if tok := strings.TrimSpace(chOSD.All[0].VideoSourceToken); tok != "" {
			return tok
		}
	}
	return fmt.Sprintf("entities_%d_0_1", ch1)
}

// GetMasksONVIF queries Media2 tr2:GetMasks for 0-based channel ch0.
func (c *Client) GetMasksONVIF(ctx context.Context, ch0 int) ([]ONVIFMask, error) {
	cfgTok := c.ResolveVideoSourceConfigTokenONVIF(ctx, ch0)
	body := `<tr2:GetMasks/>`
	if cfgTok != "" {
		body = fmt.Sprintf(`<tr2:GetMasks><tr2:ConfigurationToken>%s</tr2:ConfigurationToken></tr2:GetMasks>`, xmlEscapeText(cfgTok))
	}
	data, err := c.soapCallPaths(ctx, onvifMedia2Paths, body)
	if err != nil {
		return nil, err
	}
	type rawMask struct {
		Token              string `xml:"token,attr"`
		ConfigurationToken string `xml:"ConfigurationToken"`
		Polygon            struct {
			Points []struct {
				X float64 `xml:"x,attr"`
				Y float64 `xml:"y,attr"`
			} `xml:"Point"`
		} `xml:"Polygon"`
		Type    string `xml:"Type"`
		Enabled bool   `xml:"Enabled"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Masks []rawMask `xml:"Masks"`
				Mask  []rawMask `xml:"Mask"`
			} `xml:"GetMasksResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("tvt onvif GetMasks decode: %w", err)
	}
	rawList := env.Body.Resp.Masks
	if len(rawList) == 0 && len(env.Body.Resp.Mask) > 0 {
		rawList = env.Body.Resp.Mask
	}
	out := make([]ONVIFMask, 0, len(rawList))
	for _, m := range rawList {
		mCfg := strings.TrimSpace(m.ConfigurationToken)
		if cfgTok != "" && mCfg != "" && mCfg != cfgTok {
			continue
		}
		pts := make([]ONVIFMaskPoint, 0, len(m.Polygon.Points))
		for _, pt := range m.Polygon.Points {
			pts = append(pts, ONVIFMaskPoint{X: pt.X, Y: pt.Y})
		}
		out = append(out, ONVIFMask{
			Token:              strings.TrimSpace(m.Token),
			ConfigurationToken: mCfg,
			Polygon:            pts,
			Type:               strings.TrimSpace(m.Type),
			Enabled:            m.Enabled,
		})
	}
	return out, nil
}

func buildTVTONVIFMaskXML(m ONVIFMask) string {
	mType := strings.TrimSpace(m.Type)
	if mType == "" {
		mType = "Color"
	}
	var pts strings.Builder
	for _, p := range m.Polygon {
		px := math.Round(onvifClampFloat(p.X, -1, 1)*1000) / 1000
		py := math.Round(onvifClampFloat(p.Y, -1, 1)*1000) / 1000
		fmt.Fprintf(&pts, `<tt:Point x="%s" y="%s"/>`, onvifFormatFloat(px), onvifFormatFloat(py))
	}
	return fmt.Sprintf(`<tr2:ConfigurationToken>%s</tr2:ConfigurationToken><tr2:Polygon>%s</tr2:Polygon><tr2:Type>%s</tr2:Type><tr2:Enabled>%t</tr2:Enabled>`,
		xmlEscapeText(m.ConfigurationToken), pts.String(), xmlEscapeText(mType), m.Enabled)
}

// CreateMaskONVIF creates one Media2 privacy mask and returns its assigned token.
func (c *Client) CreateMaskONVIF(ctx context.Context, m ONVIFMask) (string, error) {
	if len(m.Polygon) < 3 {
		return "", fmt.Errorf("tvt onvif CreateMask: polygon requires at least 3 points: %w", ErrInvalidParam)
	}
	body := fmt.Sprintf(`<tr2:CreateMask><tr2:Mask>%s</tr2:Mask></tr2:CreateMask>`, buildTVTONVIFMaskXML(m))
	data, err := c.soapCallPaths(ctx, onvifMedia2Paths, body)
	if err != nil {
		return "", err
	}
	var env struct {
		Body struct {
			Resp struct {
				Token string `xml:"Token"`
			} `xml:"CreateMaskResponse"`
		} `xml:"Body"`
	}
	_ = xml.Unmarshal(data, &env)
	return strings.TrimSpace(env.Body.Resp.Token), nil
}

// ModifyMaskONVIF updates an existing Media2 privacy mask.
func (c *Client) ModifyMaskONVIF(ctx context.Context, m ONVIFMask) error {
	if strings.TrimSpace(m.Token) == "" {
		return fmt.Errorf("tvt onvif ModifyMask: token is required: %w", ErrInvalidParam)
	}
	if len(m.Polygon) < 3 {
		return fmt.Errorf("tvt onvif ModifyMask: polygon requires at least 3 points: %w", ErrInvalidParam)
	}
	body := fmt.Sprintf(`<tr2:ModifyMask><tr2:Mask token="%s">%s</tr2:Mask></tr2:ModifyMask>`,
		xmlEscapeText(m.Token), buildTVTONVIFMaskXML(m))
	_, err := c.soapCallPaths(ctx, onvifMedia2Paths, body)
	return err
}

// DeleteMaskONVIF deletes a Media2 privacy mask by token.
func (c *Client) DeleteMaskONVIF(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("tvt onvif DeleteMask: token is required: %w", ErrInvalidParam)
	}
	body := fmt.Sprintf(`<tr2:DeleteMask><tr2:Token>%s</tr2:Token></tr2:DeleteMask>`, xmlEscapeText(token))
	_, err := c.soapCallPaths(ctx, onvifMedia2Paths, body)
	return err
}
