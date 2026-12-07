package onvif

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// ServiceInfo describes one ONVIF service endpoint discovered via GetServices
// or GetCapabilities.
type ServiceInfo struct {
	Namespace string
	XAddr     string // sanitized & rewritten to the client's dial target
	RawXAddr  string // original XAddr returned by device
	Major     int
	Minor     int
	Version   string
	RawCaps   string // inner XML from <Capabilities> or <Capabilities2>
}

// Media2Capabilities holds capability flags advertised under the Media2 service.
type Media2Capabilities struct {
	Supported      bool
	SnapshotUri    bool
	Rotation       bool
	OSD            bool
	Mask           bool
	MaskKnown      bool
	MaxMasks       int
	MaxProfiles    int
	AudioOutputs   int
	AudioSources   int
	VideoSourceMod bool
}

// ProbeResult summarizes a lightweight unauthenticated ONVIF HTTP probe.
type ProbeResult struct {
	IsONVIF      bool
	Endpoint     string
	RequiresAuth bool
	UTCTime      time.Time
	LocalTime    time.Time
	POSIXTZ      string
}

var emptyPortRe = regexp.MustCompile(`^(https?://(?:\[[^\]]+\]|[^/:?#]+)):(/|\?|$)`)

func normalizeNamespace(ns string) string {
	return strings.TrimRight(strings.TrimSpace(ns), "/")
}

// RewriteXAddr sanitizes malformed ONVIF XAddrs (such as empty trailing port
// "http://192.168.77.146:/onvif/DeviceIO" or placeholder hosts like
// "http://Camera-IP/onvif/recording_service") and rewrites scheme://host:port
// to the client's configured dial target while preserving discovered Path and
// RawQuery. Essential for NAT, port-forwarding, proxies, and OEM quirks.
func RewriteXAddr(rawURL, scheme, host string, port int) string {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return ""
	}
	if scheme == "" {
		scheme = "http"
	}
	if port <= 0 {
		if scheme == "https" {
			port = 443
		} else {
			port = DefaultPort
		}
	}
	dialHost := net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port))

	// Fix malformed empty port "http://192.168.77.146:/onvif/DeviceIO" -> "http://192.168.77.146/onvif/DeviceIO".
	s = emptyPortRe.ReplaceAllString(s, "${1}${2}")

	// Relative path (e.g. "/onvif/Media2").
	if strings.HasPrefix(s, "/") {
		return fmt.Sprintf("%s://%s%s", scheme, dialHost, s)
	}

	u, err := url.Parse(s)
	if err != nil {
		// Last-resort path extraction after host.
		if idx := strings.Index(s, "://"); idx >= 0 {
			rest := s[idx+3:]
			if slash := strings.IndexByte(rest, '/'); slash >= 0 {
				return fmt.Sprintf("%s://%s%s", scheme, dialHost, rest[slash:])
			}
		}
		return fmt.Sprintf("%s://%s/onvif/device_service", scheme, dialHost)
	}

	path := u.EscapedPath()
	if path == "" {
		path = "/onvif/device_service"
	}
	out := &url.URL{
		Scheme:   scheme,
		Host:     dialHost,
		Path:     u.Path,
		RawPath:  u.RawPath,
		RawQuery: u.RawQuery,
	}
	if out.Path == "" {
		out.Path = path
	}
	return out.String()
}

// rewriteXAddr rewrites rawURL onto this Client's scheme://host:port.
func (c *Client) rewriteXAddr(rawURL string) string {
	c.mu.Lock()
	scheme := c.scheme
	host := c.host
	port := c.port
	c.mu.Unlock()
	return RewriteXAddr(rawURL, scheme, host, port)
}

// rewriteRTSPURI rewrites the host of an ONVIF GetStreamUri / GetReplayUri
// response to c.host (fixing placeholder hosts like Camera-IP or NAT IPs) while
// preserving the camera's discovered RTSP port (e.g. :80 dual-protocol mux on
// HeroSpeed or :554 standard) unless SetRTSPPort explicitly overrode it.
func (c *Client) rewriteRTSPURI(rawURI string, includeCreds bool) string {
	s := strings.TrimSpace(rawURI)
	if s == "" {
		return ""
	}
	s = emptyPortRe.ReplaceAllString(s, "${1}${2}")
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	if u.Scheme == "" {
		u.Scheme = "rtsp"
	}

	c.mu.Lock()
	host := c.host
	rtspPort := c.rtspPort
	customRTSP := c.customRTSPPort
	user := c.username
	secret := c.secret
	c.mu.Unlock()

	portStr := u.Port()
	if customRTSP || portStr == "" {
		portStr = strconv.Itoa(rtspPort)
	}
	u.Host = net.JoinHostPort(host, portStr)
	if includeCreds && user != "" {
		u.User = url.UserPassword(user, secret)
	}
	return u.String()
}

func (c *Client) cachedServiceXAddr(namespace string) (string, bool) {
	ns := normalizeNamespace(namespace)
	c.mu.Lock()
	defer c.mu.Unlock()
	if svc, ok := c.services[ns]; ok && svc.XAddr != "" {
		return svc.XAddr, true
	}
	return "", false
}

// HasService reports whether the device advertised the given ONVIF namespace
// via GetServices or GetCapabilities.
func (c *Client) HasService(ctx context.Context, namespace string) bool {
	_ = c.EnsureServices(ctx)
	_, ok := c.cachedServiceXAddr(namespace)
	return ok
}

// ServiceXAddr returns the sanitized XAddr for namespace if advertised.
func (c *Client) ServiceXAddr(ctx context.Context, namespace string) (string, bool) {
	_ = c.EnsureServices(ctx)
	return c.cachedServiceXAddr(namespace)
}

// Media2Caps returns parsed Media2 capability flags discovered from GetServices.
// When GetServices advertises Media2 without inline Capabilities (MaskKnown=false),
// it performs a single cached best-effort tr2:GetServiceCapabilities query.
func (c *Client) Media2Caps(ctx context.Context) Media2Capabilities {
	_ = c.EnsureServices(ctx)
	c.mu.Lock()
	caps := c.media2Caps
	needProbe := caps.Supported && !caps.MaskKnown && !c.media2CapsProbed
	c.mu.Unlock()

	if needProbe {
		data, err := c.callService(ctx, NSMedia2, `<tr2:GetServiceCapabilities/>`, false, false)
		if err != nil && (c.username != "" || c.secret != "") {
			data, err = c.callService(ctx, NSMedia2, `<tr2:GetServiceCapabilities/>`, true, false)
		}
		c.mu.Lock()
		c.media2CapsProbed = true
		if err == nil && len(data) > 0 {
			probed := parseMedia2Capabilities(string(data))
			if probed.MaskKnown {
				c.media2Caps.Mask = probed.Mask
				c.media2Caps.MaskKnown = true
			}
			if probed.MaxMasks > 0 && c.media2Caps.MaxMasks == 0 {
				c.media2Caps.MaxMasks = probed.MaxMasks
			}
			if probed.OSD {
				c.media2Caps.OSD = true
			}
			if probed.SnapshotUri {
				c.media2Caps.SnapshotUri = true
			}
			if probed.Rotation {
				c.media2Caps.Rotation = true
			}
			if probed.MaxProfiles > 0 && c.media2Caps.MaxProfiles == 0 {
				c.media2Caps.MaxProfiles = probed.MaxProfiles
			}
			if probed.VideoSourceMod {
				c.media2Caps.VideoSourceMod = true
			}
		}
		caps = c.media2Caps
		c.mu.Unlock()
	}
	return caps
}

// EnsureServices lazily runs GetServices (with GetCapabilities fallback) once
// per Client and caches the resulting namespace -> sanitized XAddr map.
func (c *Client) EnsureServices(ctx context.Context) error {
	c.mu.Lock()
	if c.servicesLoaded {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	_, err := c.GetServices(ctx)
	return err
}

// GetServices queries Device.GetServices(IncludeCapability=true) (accepting
// both <Capabilities> and <Capabilities2> tags per HeroSpeed FW 9.1.51.5 vs
// 20.1.33.1), falling back automatically to Device.GetCapabilities(All).
func (c *Client) GetServices(ctx context.Context) ([]ServiceInfo, error) {
	body := `<tds:GetServices><tds:IncludeCapability>true</tds:IncludeCapability></tds:GetServices>`
	var data []byte
	var err error

	// Try unauthenticated first on /onvif/device_service (fast path supported by
	// HeroSpeed, Hikvision, Dahua, TVT), then authenticated if 401/Fault.
	devPaths := []string{"/onvif/device_service", "/onvif"}
	base := c.BaseURL()
	for _, p := range devPaths {
		target := base + p
		data, err = c.soapCall(ctx, target, body, false, false)
		if err == nil {
			break
		}
		if isHTTPNotFound(err) {
			continue
		}
		// Auth required or SOAP fault -> retry authenticated on this endpoint.
		if c.username != "" || c.secret != "" {
			data, err = c.soapCall(ctx, target, body, true, false)
			if err == nil {
				break
			}
		}
		break
	}

	var list []ServiceInfo
	if err == nil && len(data) > 0 {
		list, err = c.parseGetServicesResponse(data)
	}
	if err != nil || len(list) == 0 {
		// Fallback to Device.GetCapabilities(All).
		capList, capErr := c.getCapabilitiesServices(ctx)
		if capErr == nil && len(capList) > 0 {
			list = capList
			err = nil
		} else if err == nil {
			err = capErr
		}
	}

	if err != nil && len(list) == 0 {
		return nil, err
	}

	svcMap := make(map[string]ServiceInfo, len(list))
	var m2 Media2Capabilities
	for _, s := range list {
		key := normalizeNamespace(s.Namespace)
		if key == "" {
			continue
		}
		svcMap[key] = s
		if key == NSMedia2 {
			m2 = parseMedia2Capabilities(s.RawCaps)
			m2.Supported = true
		}
	}

	c.mu.Lock()
	c.services = svcMap
	c.serviceList = append([]ServiceInfo(nil), list...)
	c.media2Caps = m2
	c.servicesLoaded = true
	c.mu.Unlock()

	return list, nil
}

func (c *Client) parseGetServicesResponse(data []byte) ([]ServiceInfo, error) {
	type rawCaps struct {
		Inner string `xml:",innerxml"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Services []struct {
					Namespace     string   `xml:"Namespace"`
					XAddr         string   `xml:"XAddr"`
					Capabilities  *rawCaps `xml:"Capabilities"`
					Capabilities2 *rawCaps `xml:"Capabilities2"`
					Version       struct {
						Major int `xml:"Major"`
						Minor int `xml:"Minor"`
					} `xml:"Version"`
				} `xml:"Service"`
			} `xml:"GetServicesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetServices decode: %w", err)
	}
	out := make([]ServiceInfo, 0, len(env.Body.Resp.Services))
	for _, s := range env.Body.Resp.Services {
		ns := normalizeNamespace(s.Namespace)
		if ns == "" {
			continue
		}
		rawX := strings.TrimSpace(s.XAddr)
		capsXML := ""
		if s.Capabilities != nil && strings.TrimSpace(s.Capabilities.Inner) != "" {
			capsXML = strings.TrimSpace(s.Capabilities.Inner)
		}
		if s.Capabilities2 != nil && strings.TrimSpace(s.Capabilities2.Inner) != "" {
			if capsXML != "" {
				capsXML += "\n" + strings.TrimSpace(s.Capabilities2.Inner)
			} else {
				capsXML = strings.TrimSpace(s.Capabilities2.Inner)
			}
		}
		out = append(out, ServiceInfo{
			Namespace: ns,
			XAddr:     c.rewriteXAddr(rawX),
			RawXAddr:  rawX,
			Major:     s.Version.Major,
			Minor:     s.Version.Minor,
			Version:   fmt.Sprintf("%d.%d", s.Version.Major, s.Version.Minor),
			RawCaps:   capsXML,
		})
	}
	return out, nil
}

func parseMedia2Capabilities(rawCaps string) Media2Capabilities {
	caps := Media2Capabilities{Supported: true}
	if strings.TrimSpace(rawCaps) == "" {
		return caps
	}
	dec := xml.NewDecoder(strings.NewReader("<root>" + rawCaps + "</root>"))
	for {
		tok, err := dec.Token()
		if err != nil {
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
			case "snapshoturi":
				caps.SnapshotUri = strings.EqualFold(val, "true") || val == "1"
			case "rotation":
				caps.Rotation = strings.EqualFold(val, "true") || val == "1"
			case "osd":
				caps.OSD = strings.EqualFold(val, "true") || val == "1"
			case "mask":
				caps.Mask = strings.EqualFold(val, "true") || val == "1"
				caps.MaskKnown = true
			case "sourcemask":
				if !caps.MaskKnown {
					caps.Mask = strings.EqualFold(val, "true") || val == "1"
					caps.MaskKnown = true
				}
			case "maxmasks", "maximumnumberofmasks":
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					caps.MaxMasks = n
				}
			case "maximumnumberofprofiles":
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					caps.MaxProfiles = n
				}
			case "videosourcemode":
				caps.VideoSourceMod = strings.EqualFold(val, "true") || val == "1"
			}
		}
	}
	return caps
}

func (c *Client) getCapabilitiesServices(ctx context.Context) ([]ServiceInfo, error) {
	body := `<tds:GetCapabilities><tds:Category>All</tds:Category></tds:GetCapabilities>`
	var data []byte
	var err error
	base := c.BaseURL()
	for _, p := range []string{"/onvif/device_service", "/onvif"} {
		target := base + p
		data, err = c.soapCall(ctx, target, body, false, false)
		if err == nil {
			break
		}
		if isHTTPNotFound(err) {
			continue
		}
		if c.username != "" || c.secret != "" {
			data, err = c.soapCall(ctx, target, body, true, false)
			if err == nil {
				break
			}
		}
		break
	}
	if err != nil {
		return nil, err
	}

	type xaddrOnly struct {
		XAddr string `xml:"XAddr"`
	}
	var env struct {
		Body struct {
			Resp struct {
				Caps struct {
					Analytics *xaddrOnly `xml:"Analytics"`
					Device    *xaddrOnly `xml:"Device"`
					Events    *xaddrOnly `xml:"Events"`
					Imaging   *xaddrOnly `xml:"Imaging"`
					Media     *xaddrOnly `xml:"Media"`
					PTZ       *xaddrOnly `xml:"PTZ"`
					Extension *struct {
						DeviceIO  *xaddrOnly `xml:"DeviceIO"`
						Recording *xaddrOnly `xml:"Recording"`
						Search    *xaddrOnly `xml:"Search"`
						Replay    *xaddrOnly `xml:"Replay"`
					} `xml:"Extension"`
				} `xml:"Capabilities"`
			} `xml:"GetCapabilitiesResponse"`
		} `xml:"Body"`
	}
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("onvif GetCapabilities decode: %w", err)
	}
	caps := env.Body.Resp.Caps
	var out []ServiceInfo
	add := func(ns string, x *xaddrOnly) {
		if x == nil || strings.TrimSpace(x.XAddr) == "" {
			return
		}
		rawX := strings.TrimSpace(x.XAddr)
		out = append(out, ServiceInfo{
			Namespace: ns,
			XAddr:     c.rewriteXAddr(rawX),
			RawXAddr:  rawX,
		})
	}
	add(NSDevice, caps.Device)
	add(NSMedia1, caps.Media)
	add(NSImaging, caps.Imaging)
	add(NSPTZ, caps.PTZ)
	add(NSEvents, caps.Events)
	add(NSAnalytics, caps.Analytics)
	if caps.Extension != nil {
		add(NSDeviceIO, caps.Extension.DeviceIO)
		add(NSRecording, caps.Extension.Recording)
		add(NSSearch, caps.Extension.Search)
		add(NSReplay, caps.Extension.Replay)
	}
	return out, nil
}

// ProbeONVIFHTTP performs a fast, unauthenticated ONVIF HTTP probe against
// host:port (/onvif/device_service -> /onvif) using GetSystemDateAndTime.
// Designed for LAN/nmap discovery enrichment; returns IsONVIF=true whenever
// the endpoint responds with a valid ONVIF SOAP body or ONVIF SOAP Fault.
func ProbeONVIFHTTP(ctx context.Context, host string, port int, timeout time.Duration, dialFn ...func(ctx context.Context, network, addr string) (net.Conn, error)) (ProbeResult, error) {
	if port <= 0 {
		port = DefaultPort
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	scheme := "http"
	var tlsCfg *tls.Config
	if port == 443 {
		scheme = "https"
		tlsCfg = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // self-signed embedded camera certs
	}
	tr := proxy.HTTPTransportWithTimeout(nil, timeout)
	if tlsCfg != nil {
		tr.TLSClientConfig = tlsCfg
	}
	if len(dialFn) > 0 && dialFn[0] != nil {
		tr.DialContext = dialFn[0]
	}
	hc := &http.Client{Timeout: timeout, Transport: tr}
	defer hc.CloseIdleConnections()

	base := fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port)))
	envelope := soapEnvelopePrefix + `<s:Body><tds:GetSystemDateAndTime/></s:Body></s:Envelope>`

	var lastErr error
	for _, p := range []string{"/onvif/device_service", "/onvif"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+p, strings.NewReader(envelope))
		if err != nil {
			return ProbeResult{}, err
		}
		req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")
		resp, err := hc.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		resp.Body.Close()
		if rerr != nil {
			lastErr = rerr
			continue
		}
		if resp.StatusCode == http.StatusNotFound {
			continue
		}
		if resp.StatusCode == http.StatusOK && bytes.Contains(data, []byte("GetSystemDateAndTimeResponse")) {
			dt, _ := parseSystemDateAndTimeXML(data)
			return ProbeResult{
				IsONVIF:   true,
				Endpoint:  p,
				UTCTime:   dt.UTCTime,
				LocalTime: dt.LocalTime,
				POSIXTZ:   dt.POSIXTZ,
			}, nil
		}
		// Some devices require auth even for GetSystemDateAndTime and reply with
		// a SOAP Fault or HTTP 401 containing ONVIF XML or soap+xml content type.
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		if resp.StatusCode == http.StatusUnauthorized ||
			strings.Contains(ct, "soap+xml") ||
			bytes.Contains(data, []byte("www.onvif.org")) ||
			bytes.Contains(data, []byte("soap-envelope")) {
			return ProbeResult{
				IsONVIF:      true,
				Endpoint:     p,
				RequiresAuth: true,
			}, nil
		}
	}
	if lastErr != nil {
		return ProbeResult{}, lastErr
	}
	return ProbeResult{}, nil
}
