package tplink

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// ONVIFService describes an advertised ONVIF service endpoint.
type ONVIFService struct {
	Namespace string
	XAddr     string
	Version   string
}

// ONVIFResolution describes a supported video resolution.
type ONVIFResolution struct {
	Width  int
	Height int
}

// ONVIFCodecOptions lists supported resolutions and FPS ceiling for one codec.
type ONVIFCodecOptions struct {
	Encoding    string
	MaxFPS      int
	Resolutions []ONVIFResolution
}

// ONVIFVideoEncoderOptions aggregates encoder limits across codecs.
type ONVIFVideoEncoderOptions struct {
	MaxFPS      int
	Resolutions []ONVIFResolution
	Codecs      []string
	ByCodec     []ONVIFCodecOptions
}

// ONVIFVideoEncoderUpdate carries partial ONVIF video encoder updates.
type ONVIFVideoEncoderUpdate struct {
	Encoding    *string
	Profile     *string
	Width       *int
	Height      *int
	FPS         *float64
	BitrateKbps *int
	ConstantBR  *bool
	GovLength   *int
}

// ONVIFFloatRange carries min/max capability bounds.
type ONVIFFloatRange struct {
	Min float64
	Max float64
}

// ONVIFModeLevel holds a mode ("ON"/"OFF"/"AUTO") and numeric level.
type ONVIFModeLevel struct {
	Mode  string
	Level float64
}

// ONVIFWhiteBalance holds ONVIF white balance mode and Cr/Cb gains.
type ONVIFWhiteBalance struct {
	Mode   string
	CrGain float64
	CbGain float64
}

// ONVIFImagingSettings represents normalized ONVIF Imaging settings.
type ONVIFImagingSettings struct {
	HasBrightness         bool
	Brightness            float64
	HasContrast           bool
	Contrast              float64
	HasColorSaturation    bool
	ColorSaturation       float64
	HasSharpness          bool
	Sharpness             float64
	IrCutFilter           string
	WideDynamicRange      *ONVIFModeLevel
	BacklightCompensation *ONVIFModeLevel
	WhiteBalance          *ONVIFWhiteBalance
}

// ONVIFImagingUpdate carries partial ONVIF Imaging updates.
type ONVIFImagingUpdate struct {
	Brightness         *float64
	Contrast           *float64
	ColorSaturation    *float64
	Sharpness          *float64
	IrCutFilter        *string
	WDRMode            *string
	WDRLevel           *float64
	BacklightMode      *string
	BacklightLevel     *float64
	WhiteBalanceMode   *string
	WhiteBalanceCrGain *float64
	WhiteBalanceCbGain *float64
}

// ONVIFImagingOptions lists supported imaging controls.
type ONVIFImagingOptions struct {
	Brightness        *ONVIFFloatRange
	Contrast          *ONVIFFloatRange
	ColorSaturation   *ONVIFFloatRange
	Sharpness         *ONVIFFloatRange
	IrCutFilterModes  []string
	WDRModes          []string
	BacklightModes    []string
	WhiteBalanceModes []string
}

// ONVIFAudioEncoder represents an ONVIF audio encoder configuration.
type ONVIFAudioEncoder struct {
	Token      string
	Encoding   string
	Bitrate    int
	SampleRate int
}

// ONVIFAudioEncoderUpdate carries partial ONVIF audio encoder updates.
type ONVIFAudioEncoderUpdate struct {
	Encoding   *string
	Bitrate    *int
	SampleRate *int
}

// ONVIFAudioEncoderOption describes one supported ONVIF audio encoding.
type ONVIFAudioEncoderOption struct {
	Encoding    string
	SampleRates []int
	Bitrates    []int
}

// ONVIFOSDItem represents one ONVIF Media2 OSD entry.
type ONVIFOSDItem struct {
	Token      string
	Type       string // "Text" | "DateAndTime" | "Plain"
	PlainText  string
	DateFormat string
	TimeFormat string
	PosType    string
	PosX       float64
	PosY       float64
	FontSize   int
}

// ONVIFChannelOSD groups a channel's plain-text and date/time ONVIF OSDs.
type ONVIFChannelOSD struct {
	Plain    *ONVIFOSDItem
	DateTime *ONVIFOSDItem
}

// ONVIFOSDUpdate carries partial ONVIF OSD updates.
type ONVIFOSDUpdate struct {
	PlainText     *string
	PlainPosType  *string
	PlainPosX     *float64
	PlainPosY     *float64
	PlainFontSize *int
	DateFormat    *string
	TimeFormat    *string
	DatePosType   *string
	DatePosX      *float64
	DatePosY      *float64
	DateFontSize  *int
}

// ONVIFNetworkInterface describes one ONVIF IPv4 network interface.
type ONVIFNetworkInterface struct {
	Token      string
	Name       string
	HwAddress  string
	Enabled    bool
	DHCP       bool
	Address    string
	SubnetMask string
	MTU        int
}

// ONVIFNetworkInterfaceUpdate carries partial ONVIF network interface updates.
type ONVIFNetworkInterfaceUpdate struct {
	Token      string
	DHCP       *bool
	Address    string
	SubnetMask string
	MTU        *int
}

// ONVIFNetworkProtocol represents HTTP/HTTPS/RTSP service ports over ONVIF.
type ONVIFNetworkProtocol struct {
	Name    string
	Enabled bool
	Port    int
	Ports   []int
}

// ONVIFDateTime represents ONVIF GetSystemDateAndTime data.
type ONVIFDateTime struct {
	DateTimeType    string // "Manual" | "NTP"
	DaylightSavings bool
	POSIXTZ         string
	OffsetMinutes   int
	UTCTime         time.Time
	LocalTime       time.Time
}

// ONVIFDateTimeUpdate carries partial ONVIF date/time/timezone updates.
type ONVIFDateTimeUpdate struct {
	DateTimeType    string
	DaylightSavings *bool
	POSIXTZ         *string
	UTCDateTime     *time.Time
}

// ONVIFUser describes an ONVIF account (Password is write-only; NEVER populated on GET).
type ONVIFUser struct {
	Username  string
	Password  string
	UserLevel string // "Administrator" | "Operator" | "User"
}

// PTZPreset represents a saved PTZ preset point (1-based index).
type PTZPreset struct {
	Index    int
	Token    string
	Name     string
	Pan      float64
	Tilt     float64
	Zoom     float64
	Speed    int
	StayTime int
}

// ONVIFBackend defines the Plane 2 ONVIF fallback surface for TP-Link Tapo (:2020)
// and VIGI (:2020 / :80) devices.
//
// Wave 1 ships a pure-Go built-in SOAP implementation; Wave 2 can plug in a shared
// `internal/onvif.Client` adapter via RegisterONVIFBackendFactory with zero coupling.
type ONVIFBackend interface {
	GetDeviceInfo(ctx context.Context) (DeviceInfo, error)
	GetServices(ctx context.Context) ([]ONVIFService, error)
	ProbeStreams(ctx context.Context) ([]StreamInfo, error)
	GetStreamInfo(ctx context.Context, channel, stream int) (StreamInfo, error)
	SetVideoEncoder(ctx context.Context, channel, stream int, upd ONVIFVideoEncoderUpdate) error
	GetVideoEncoderOptions(ctx context.Context, channel, stream int) (ONVIFVideoEncoderOptions, error)
	GetSnapshot(ctx context.Context, channel, stream int) ([]byte, error)
	GetImaging(ctx context.Context, channel int) (ONVIFImagingSettings, error)
	SetImaging(ctx context.Context, channel int, upd ONVIFImagingUpdate) error
	GetImagingOptions(ctx context.Context, channel int) (ONVIFImagingOptions, error)
	GetAudioEncoder(ctx context.Context, channel int) (ONVIFAudioEncoder, error)
	SetAudioEncoder(ctx context.Context, channel int, upd ONVIFAudioEncoderUpdate) error
	GetAudioEncoderOptions(ctx context.Context, channel int) ([]ONVIFAudioEncoderOption, error)
	GetChannelOSD(ctx context.Context, channel int) (ONVIFChannelOSD, error)
	SetChannelOSD(ctx context.Context, channel int, upd ONVIFOSDUpdate) error
	GetNetworkInterfaces(ctx context.Context) ([]ONVIFNetworkInterface, error)
	SetNetworkInterface(ctx context.Context, upd ONVIFNetworkInterfaceUpdate) (rebootNeeded bool, err error)
	GetDNS(ctx context.Context) ([]string, error)
	SetDNS(ctx context.Context, servers []string) error
	GetDefaultGateway(ctx context.Context) ([]string, error)
	SetDefaultGateway(ctx context.Context, gateways []string) error
	GetNetworkProtocols(ctx context.Context) ([]ONVIFNetworkProtocol, error)
	SetNetworkProtocols(ctx context.Context, protos []ONVIFNetworkProtocol) error
	GetSystemDateAndTime(ctx context.Context) (ONVIFDateTime, error)
	SetSystemDateAndTime(ctx context.Context, upd ONVIFDateTimeUpdate) error
	GetNTP(ctx context.Context) ([]string, error)
	SetNTP(ctx context.Context, servers []string) error
	Reboot(ctx context.Context) error
	PTZContinuousMove(ctx context.Context, channel int, pan, tilt, zoom float64) error
	PTZStop(ctx context.Context, channel int) error
	GetPTZPresets(ctx context.Context, channel int) ([]PTZPreset, error)
	GotoPTZPreset(ctx context.Context, channel int, token string) error
	SetPTZPreset(ctx context.Context, channel int, token, name string) (string, error)
	RemovePTZPreset(ctx context.Context, channel int, token string) error
	GetUsers(ctx context.Context) ([]ONVIFUser, error)
	CreateUsers(ctx context.Context, users []ONVIFUser) error
	SetUsers(ctx context.Context, users []ONVIFUser) error
	DeleteUsers(ctx context.Context, usernames []string) error
	GetHostname(ctx context.Context) (string, error)
	FindRecordings(ctx context.Context, channel int, start, end time.Time) ([]dahua.Recording, error)
	GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error)
	Close() error
}

// ONVIFMaskPoint represents one normalized vertex in ONVIF Media2 coordinates:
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

// ONVIFMaskCapabilities summarizes Media2 privacy mask support for a channel.
type ONVIFMaskCapabilities struct {
	Supported bool
	MaxMasks  int
	Types     []string
}

// ONVIFMaskBackend is an optional extension interface implemented by Plane 2
// ONVIF backends (such as the shared *onvif.Client bridge) that support Media2
// GetMasks / CreateMask / ModifyMask / DeleteMask (e.g. Tapo :2020 / VIGI).
type ONVIFMaskBackend interface {
	GetMaskCapabilities(ctx context.Context, channel int) ONVIFMaskCapabilities
	ResolveVideoSourceConfigToken(ctx context.Context, channel int) (string, error)
	GetMasks(ctx context.Context, channel int) ([]ONVIFMask, error)
	CreateMask(ctx context.Context, mask ONVIFMask) (string, error)
	ModifyMask(ctx context.Context, mask ONVIFMask) error
	DeleteMask(ctx context.Context, token string) error
}

// ONVIFBackendConfig carries connection details for constructing an ONVIFBackend.
type ONVIFBackendConfig struct {
	Host        string
	Port        int
	Username    string
	Password    string
	Timeout     time.Duration
	DialContext func(ctx context.Context, network, addr string) (net.Conn, error)
}

// ONVIFBackendFactory creates a Plane 2 ONVIFBackend for a TP-Link device.
type ONVIFBackendFactory func(cfg ONVIFBackendConfig) (ONVIFBackend, error)

var (
	onvifFactoryMu sync.RWMutex
	onvifFactory   ONVIFBackendFactory
)

// RegisterONVIFBackendFactory installs a custom ONVIFBackend factory (e.g. Wave 2
// wiring `internal/onvif.Client`). Pass nil to restore the built-in pure-Go SOAP
// fallback backend. Safe for concurrent use.
func RegisterONVIFBackendFactory(fn ONVIFBackendFactory) {
	onvifFactoryMu.Lock()
	onvifFactory = fn
	onvifFactoryMu.Unlock()
}

func currentONVIFBackendFactory() ONVIFBackendFactory {
	onvifFactoryMu.RLock()
	fn := onvifFactory
	onvifFactoryMu.RUnlock()
	if fn != nil {
		return fn
	}
	return newBuiltinONVIFBackend
}

// ============================================================================
// Built-in Pure-Go Lightweight ONVIF SOAP Fallback (:2020 / :80)
// ============================================================================

type builtinONVIFBackend struct {
	host       string
	port       int
	username   string
	password   string
	timeout    time.Duration
	httpClient *http.Client

	mu          sync.Mutex
	clockSkew   time.Duration
	clockSynced bool
	mediaXAddr  string
	ptzXAddr    string
	imgXAddr    string
	profiles    []builtinONVIFProfile
}

type builtinONVIFProfile struct {
	Token       string
	Name        string
	VideoSource string
	VideoEncTok string
	Width       int
	Height      int
	FPS         int
	BitrateKbps int
	GOP         int
	Encoding    string
	AudioEncTok string
	AudioEnc    string
	AudioRate   int
}

func newBuiltinONVIFBackend(cfg ONVIFBackendConfig) (ONVIFBackend, error) {
	port := cfg.Port
	if port <= 0 {
		port = DefaultONVIFPort
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	tr := proxy.HTTPTransportWithTimeout(nil, timeout)
	if cfg.DialContext != nil {
		tr.DialContext = cfg.DialContext
	}
	return &builtinONVIFBackend{
		host:     strings.TrimSpace(cfg.Host),
		port:     port,
		username: strings.TrimSpace(cfg.Username),
		password: cfg.Password,
		timeout:  timeout,
		httpClient: &http.Client{
			Timeout:   timeout,
			Transport: tr,
		},
	}, nil
}

func (b *builtinONVIFBackend) deviceURL() string {
	return "http://" + net.JoinHostPort(b.host, strconv.Itoa(b.port)) + "/onvif/device_service"
}

func (b *builtinONVIFBackend) Close() error {
	if b.httpClient != nil {
		b.httpClient.CloseIdleConnections()
	}
	return nil
}

func (b *builtinONVIFBackend) wsseHeaderLocked() string {
	if b.username == "" {
		return ""
	}
	var nonceBytes [16]byte
	_, _ = rand.Read(nonceBytes[:])
	created := time.Now().UTC().Add(b.clockSkew).Format("2006-01-02T15:04:05.000Z")
	h := sha1.New()
	_, _ = h.Write(nonceBytes[:])
	_, _ = h.Write([]byte(created))
	_, _ = h.Write([]byte(b.password))
	digest := base64.StdEncoding.EncodeToString(h.Sum(nil))
	nonceB64 := base64.StdEncoding.EncodeToString(nonceBytes[:])

	return fmt.Sprintf(`<s:Header><Security s:mustUnderstand="1" xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"><UsernameToken><Username>%s</Username><Password Type="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest">%s</Password><Nonce EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary">%s</Nonce><Created xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">%s</Created></UsernameToken></Security></s:Header>`,
		xmlEscape(b.username), digest, nonceB64, created)
}

func (b *builtinONVIFBackend) syncClock(ctx context.Context) {
	b.mu.Lock()
	synced := b.clockSynced
	b.mu.Unlock()
	if synced {
		return
	}
	respBody, err := b.postSOAPRaw(ctx, b.deviceURL(), `<tds:GetSystemDateAndTime/>`, false)
	if err != nil {
		return
	}
	dt := parseONVIFDateTimeXML(respBody)
	b.mu.Lock()
	if !dt.UTCTime.IsZero() {
		b.clockSkew = dt.UTCTime.Sub(time.Now().UTC())
	}
	b.clockSynced = true
	b.mu.Unlock()
}

func (b *builtinONVIFBackend) postSOAP(ctx context.Context, endpoint, bodyXML string) ([]byte, error) {
	b.syncClock(ctx)
	return b.postSOAPRaw(ctx, endpoint, bodyXML, true)
}

func (b *builtinONVIFBackend) postSOAPRaw(ctx context.Context, endpoint, bodyXML string, withAuth bool) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	hdr := ""
	if withAuth {
		b.mu.Lock()
		hdr = b.wsseHeaderLocked()
		b.mu.Unlock()
	}
	envelope := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" ` +
		`xmlns:tds="http://www.onvif.org/ver10/device/wsdl" ` +
		`xmlns:trt="http://www.onvif.org/ver10/media/wsdl" ` +
		`xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl" ` +
		`xmlns:timg="http://www.onvif.org/ver20/imaging/wsdl" ` +
		`xmlns:tt="http://www.onvif.org/ver10/schema">` +
		hdr + `<s:Body>` + bodyXML + `</s:Body></s:Envelope>`

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(envelope))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tplink onvif POST %s: %w", sanitizeEndpoint(endpoint), err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("tplink onvif read: %w", err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("tplink onvif HTTP 401: %w", ErrAuthFailed)
	}
	if resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("tplink onvif HTTP 403: %w", ErrAuthorityDenied)
	}
	low := strings.ToLower(string(data))
	if resp.StatusCode >= 400 || strings.Contains(low, ":fault>") || strings.Contains(low, "<fault>") {
		switch {
		case strings.Contains(low, "notauthorized") || strings.Contains(low, "authentication") || strings.Contains(low, "failedauthentication"):
			return nil, fmt.Errorf("tplink onvif fault: %w", ErrAuthFailed)
		case strings.Contains(low, "actionnotsupported") || strings.Contains(low, "notimplemented") || strings.Contains(low, "unsupported"):
			return nil, fmt.Errorf("tplink onvif fault: %w", ErrUnsupported)
		case strings.Contains(low, "invalidargval") || strings.Contains(low, "invalid"):
			return nil, fmt.Errorf("tplink onvif fault: %w", ErrInvalidParam)
		default:
			return nil, fmt.Errorf("tplink onvif SOAP error (HTTP %d)", resp.StatusCode)
		}
	}
	return data, nil
}

func sanitizeEndpoint(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "onvif"
	}
	u.User = nil
	return u.String()
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func extractXMLTag(data []byte, localName string) string {
	re := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?` + regexp.QuoteMeta(localName) + `(?:\s[^>]*)?>([^<]*)</(?:[a-z0-9_-]+:)?` + regexp.QuoteMeta(localName) + `>`)
	m := re.FindSubmatch(data)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(string(m[1]))
}

func (b *builtinONVIFBackend) rewriteXAddr(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return b.deviceURL()
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return b.deviceURL()
	}
	u.Host = net.JoinHostPort(b.host, strconv.Itoa(b.port))
	return u.String()
}

func (b *builtinONVIFBackend) resolveServices(ctx context.Context) ([]ONVIFService, error) {
	data, err := b.postSOAP(ctx, b.deviceURL(), `<tds:GetServices><tds:IncludeCapability>false</tds:IncludeCapability></tds:GetServices>`)
	if err != nil {
		return nil, err
	}
	svcRe := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?Service(?:\s[^>]*)?>(.*?)</(?:[a-z0-9_-]+:)?Service>`)
	matches := svcRe.FindAllSubmatch(data, -1)
	out := make([]ONVIFService, 0, len(matches))
	b.mu.Lock()
	for _, m := range matches {
		ns := extractXMLTag(m[1], "Namespace")
		xa := extractXMLTag(m[1], "XAddr")
		if ns == "" && xa == "" {
			continue
		}
		out = append(out, ONVIFService{Namespace: ns, XAddr: xa})
		lowNS := strings.ToLower(ns)
		switch {
		case strings.Contains(lowNS, "/media/"):
			b.mediaXAddr = b.rewriteXAddr(xa)
		case strings.Contains(lowNS, "/ptz/"):
			b.ptzXAddr = b.rewriteXAddr(xa)
		case strings.Contains(lowNS, "/imaging/"):
			b.imgXAddr = b.rewriteXAddr(xa)
		}
	}
	b.mu.Unlock()
	return out, nil
}

func (b *builtinONVIFBackend) serviceURL(ctx context.Context, kind string) string {
	b.mu.Lock()
	var u string
	switch kind {
	case "media":
		u = b.mediaXAddr
	case "ptz":
		u = b.ptzXAddr
	case "imaging":
		u = b.imgXAddr
	}
	b.mu.Unlock()
	if u != "" {
		return u
	}
	_, _ = b.resolveServices(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	switch kind {
	case "media":
		if b.mediaXAddr != "" {
			return b.mediaXAddr
		}
		return "http://" + net.JoinHostPort(b.host, strconv.Itoa(b.port)) + "/onvif/service"
	case "ptz":
		if b.ptzXAddr != "" {
			return b.ptzXAddr
		}
		return "http://" + net.JoinHostPort(b.host, strconv.Itoa(b.port)) + "/onvif/service"
	case "imaging":
		if b.imgXAddr != "" {
			return b.imgXAddr
		}
		return "http://" + net.JoinHostPort(b.host, strconv.Itoa(b.port)) + "/onvif/service"
	default:
		return b.deviceURL()
	}
}

func (b *builtinONVIFBackend) GetDeviceInfo(ctx context.Context) (DeviceInfo, error) {
	data, err := b.postSOAP(ctx, b.deviceURL(), `<tds:GetDeviceInformation/>`)
	if err != nil {
		return DeviceInfo{}, err
	}
	model := extractXMLTag(data, "Model")
	mfr := extractXMLTag(data, "Manufacturer")
	if mfr == "" {
		mfr = "TP-Link"
	}
	return DeviceInfo{
		Name:            model,
		Manufacturer:    mfr,
		Model:           model,
		FirmwareVersion: extractXMLTag(data, "FirmwareVersion"),
		SerialNumber:    extractXMLTag(data, "SerialNumber"),
		HardwareVersion: extractXMLTag(data, "HardwareId"),
		IsNVR:           isNVRModel(model, ""),
	}, nil
}

func (b *builtinONVIFBackend) GetServices(ctx context.Context) ([]ONVIFService, error) {
	return b.resolveServices(ctx)
}

func (b *builtinONVIFBackend) loadProfiles(ctx context.Context) ([]builtinONVIFProfile, error) {
	data, err := b.postSOAP(ctx, b.serviceURL(ctx, "media"), `<trt:GetProfiles/>`)
	if err != nil {
		return nil, err
	}
	profRe := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?Profiles\b([^>]*)>(.*?)</(?:[a-z0-9_-]+:)?Profiles>`)
	tokRe := regexp.MustCompile(`(?i)token="([^"]+)"`)
	matches := profRe.FindAllSubmatch(data, -1)
	profs := make([]builtinONVIFProfile, 0, len(matches))
	for _, m := range matches {
		attrs := m[1]
		inner := m[2]
		var p builtinONVIFProfile
		if tm := tokRe.FindSubmatch(attrs); len(tm) == 2 {
			p.Token = string(tm[1])
		}
		p.Name = extractXMLTag(inner, "Name")
		if vscRe := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?VideoSourceConfiguration\b[^>]*>(.*?)</(?:[a-z0-9_-]+:)?VideoSourceConfiguration>`).FindSubmatch(inner); len(vscRe) == 2 {
			p.VideoSource = extractXMLTag(vscRe[1], "SourceToken")
		}
		if vecRe := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?VideoEncoderConfiguration\b([^>]*)>(.*?)</(?:[a-z0-9_-]+:)?VideoEncoderConfiguration>`).FindSubmatch(inner); len(vecRe) == 3 {
			if tm := tokRe.FindSubmatch(vecRe[1]); len(tm) == 2 {
				p.VideoEncTok = string(tm[1])
			}
			p.Encoding = normalizeCodec(extractXMLTag(vecRe[2], "Encoding"))
			p.Width, _ = strconv.Atoi(extractXMLTag(vecRe[2], "Width"))
			p.Height, _ = strconv.Atoi(extractXMLTag(vecRe[2], "Height"))
			p.FPS, _ = strconv.Atoi(extractXMLTag(vecRe[2], "FrameRateLimit"))
			p.BitrateKbps, _ = strconv.Atoi(extractXMLTag(vecRe[2], "BitrateLimit"))
			p.GOP, _ = strconv.Atoi(extractXMLTag(vecRe[2], "GovLength"))
		}
		if aecRe := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?AudioEncoderConfiguration\b([^>]*)>(.*?)</(?:[a-z0-9_-]+:)?AudioEncoderConfiguration>`).FindSubmatch(inner); len(aecRe) == 3 {
			if tm := tokRe.FindSubmatch(aecRe[1]); len(tm) == 2 {
				p.AudioEncTok = string(tm[1])
			}
			p.AudioEnc = extractXMLTag(aecRe[2], "Encoding")
			p.AudioRate, _ = strconv.Atoi(extractXMLTag(aecRe[2], "SampleRate"))
		}
		profs = append(profs, p)
	}
	b.mu.Lock()
	b.profiles = profs
	b.mu.Unlock()
	return profs, nil
}

func (b *builtinONVIFBackend) pickProfile(ctx context.Context, channel, stream int) (builtinONVIFProfile, error) {
	b.mu.Lock()
	profs := b.profiles
	b.mu.Unlock()
	if len(profs) == 0 {
		var err error
		profs, err = b.loadProfiles(ctx)
		if err != nil {
			return builtinONVIFProfile{}, err
		}
	}
	if len(profs) == 0 {
		return builtinONVIFProfile{}, fmt.Errorf("tplink onvif: no media profiles found: %w", ErrUnsupported)
	}
	idx := channel*2 + stream
	if idx >= 0 && idx < len(profs) {
		return profs[idx], nil
	}
	if stream >= 0 && stream < len(profs) {
		return profs[stream], nil
	}
	return profs[0], nil
}

func (b *builtinONVIFBackend) ProbeStreams(ctx context.Context) ([]StreamInfo, error) {
	profs, err := b.loadProfiles(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]StreamInfo, 0, len(profs))
	for i, p := range profs {
		ch := (i / 2) + 1
		st := i % 2
		out = append(out, StreamInfo{
			Channel:     ch,
			Stream:      st,
			Width:       p.Width,
			Height:      p.Height,
			FPS:         p.FPS,
			Compression: p.Encoding,
			AudioCodec:  normalizeAudioCodec(p.AudioEnc),
			AudioEnable: p.AudioEnc != "",
			GOP:         p.GOP,
			BitRate:     p.BitrateKbps,
			Name:        p.Name,
		})
	}
	return out, nil
}

func (b *builtinONVIFBackend) GetStreamInfo(ctx context.Context, channel, stream int) (StreamInfo, error) {
	p, err := b.pickProfile(ctx, channel, stream)
	if err != nil {
		return StreamInfo{}, err
	}
	return StreamInfo{
		Channel:     channel + 1,
		Stream:      stream,
		Width:       p.Width,
		Height:      p.Height,
		FPS:         p.FPS,
		Compression: p.Encoding,
		AudioCodec:  normalizeAudioCodec(p.AudioEnc),
		AudioEnable: p.AudioEnc != "",
		GOP:         p.GOP,
		BitRate:     p.BitrateKbps,
		Name:        p.Name,
	}, nil
}

func (b *builtinONVIFBackend) SetVideoEncoder(ctx context.Context, channel, stream int, upd ONVIFVideoEncoderUpdate) error {
	p, err := b.pickProfile(ctx, channel, stream)
	if err != nil {
		return err
	}
	w, h := p.Width, p.Height
	if upd.Width != nil && *upd.Width > 0 {
		w = *upd.Width
	}
	if upd.Height != nil && *upd.Height > 0 {
		h = *upd.Height
	}
	fps := p.FPS
	if upd.FPS != nil && *upd.FPS > 0 {
		fps = int(*upd.FPS)
	}
	br := p.BitrateKbps
	if upd.BitrateKbps != nil && *upd.BitrateKbps > 0 {
		br = *upd.BitrateKbps
	}
	enc := p.Encoding
	if upd.Encoding != nil && *upd.Encoding != "" {
		enc = *upd.Encoding
	}
	if enc == "H.264" || enc == "" {
		enc = "H264"
	} else if enc == "H.265" {
		enc = "H265"
	}
	tok := p.VideoEncTok
	if tok == "" {
		tok = p.Token
	}
	body := fmt.Sprintf(`<trt:SetVideoEncoderConfiguration><trt:Configuration token="%s"><tt:Name>%s</tt:Name><tt:UseCount>1</tt:UseCount><tt:Encoding>%s</tt:Encoding><tt:Resolution><tt:Width>%d</tt:Width><tt:Height>%d</tt:Height></tt:Resolution><tt:Quality>4</tt:Quality><tt:RateControl><tt:FrameRateLimit>%d</tt:FrameRateLimit><tt:EncodingInterval>1</tt:EncodingInterval><tt:BitrateLimit>%d</tt:BitrateLimit></tt:RateControl></trt:Configuration><trt:ForcePersistence>true</trt:ForcePersistence></trt:SetVideoEncoderConfiguration>`,
		xmlEscape(tok), xmlEscape(p.Name), xmlEscape(enc), w, h, fps, br)
	_, err = b.postSOAP(ctx, b.serviceURL(ctx, "media"), body)
	if err == nil {
		b.mu.Lock()
		b.profiles = nil
		b.mu.Unlock()
	}
	return err
}

func (b *builtinONVIFBackend) GetVideoEncoderOptions(ctx context.Context, channel, stream int) (ONVIFVideoEncoderOptions, error) {
	p, err := b.pickProfile(ctx, channel, stream)
	if err != nil {
		return ONVIFVideoEncoderOptions{}, err
	}
	body := fmt.Sprintf(`<trt:GetVideoEncoderConfigurationOptions><trt:ConfigurationToken>%s</trt:ConfigurationToken><trt:ProfileToken>%s</trt:ProfileToken></trt:GetVideoEncoderConfigurationOptions>`,
		xmlEscape(p.VideoEncTok), xmlEscape(p.Token))
	data, err := b.postSOAP(ctx, b.serviceURL(ctx, "media"), body)
	if err != nil {
		return ONVIFVideoEncoderOptions{}, err
	}
	opts := ONVIFVideoEncoderOptions{}
	resRe := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?ResolutionsAvailable>(.*?)</(?:[a-z0-9_-]+:)?ResolutionsAvailable>`)
	for _, m := range resRe.FindAllSubmatch(data, -1) {
		w, _ := strconv.Atoi(extractXMLTag(m[1], "Width"))
		h, _ := strconv.Atoi(extractXMLTag(m[1], "Height"))
		if w > 0 && h > 0 {
			opts.Resolutions = append(opts.Resolutions, ONVIFResolution{Width: w, Height: h})
		}
	}
	if maxF, merr := strconv.Atoi(extractXMLTag(data, "Max")); merr == nil && maxF > 0 && maxF <= 120 {
		opts.MaxFPS = maxF
	}
	if opts.MaxFPS == 0 {
		if p.FPS > 0 {
			opts.MaxFPS = p.FPS
		} else {
			opts.MaxFPS = 25
		}
	}
	if p.Encoding != "" {
		opts.Codecs = []string{p.Encoding}
	}
	return opts, nil
}

func (b *builtinONVIFBackend) GetSnapshot(ctx context.Context, channel, stream int) ([]byte, error) {
	p, err := b.pickProfile(ctx, channel, stream)
	if err != nil {
		return nil, err
	}
	body := fmt.Sprintf(`<trt:GetSnapshotUri><trt:ProfileToken>%s</trt:ProfileToken></trt:GetSnapshotUri>`, xmlEscape(p.Token))
	data, err := b.postSOAP(ctx, b.serviceURL(ctx, "media"), body)
	if err != nil {
		return nil, err
	}
	uri := extractXMLTag(data, "Uri")
	if uri == "" {
		return nil, fmt.Errorf("tplink onvif: empty snapshot URI: %w", ErrUnsupported)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.rewriteXAddr(uri), nil)
	if err != nil {
		return nil, err
	}
	if b.username != "" {
		req.SetBasicAuth(b.username, b.password)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tplink onvif snapshot HTTP %d", resp.StatusCode)
	}
	jpg, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if len(jpg) < 4 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		return nil, errors.New("tplink onvif snapshot: invalid JPEG header")
	}
	return jpg, nil
}

func (b *builtinONVIFBackend) GetImaging(ctx context.Context, channel int) (ONVIFImagingSettings, error) {
	p, err := b.pickProfile(ctx, channel, 0)
	if err != nil {
		return ONVIFImagingSettings{}, err
	}
	body := fmt.Sprintf(`<timg:GetImagingSettings><timg:VideoSourceToken>%s</timg:VideoSourceToken></timg:GetImagingSettings>`, xmlEscape(p.VideoSource))
	data, err := b.postSOAP(ctx, b.serviceURL(ctx, "imaging"), body)
	if err != nil {
		return ONVIFImagingSettings{}, err
	}
	var out ONVIFImagingSettings
	if v, err := strconv.ParseFloat(extractXMLTag(data, "Brightness"), 64); err == nil {
		out.HasBrightness, out.Brightness = true, v
	}
	if v, err := strconv.ParseFloat(extractXMLTag(data, "Contrast"), 64); err == nil {
		out.HasContrast, out.Contrast = true, v
	}
	if v, err := strconv.ParseFloat(extractXMLTag(data, "ColorSaturation"), 64); err == nil {
		out.HasColorSaturation, out.ColorSaturation = true, v
	}
	if v, err := strconv.ParseFloat(extractXMLTag(data, "Sharpness"), 64); err == nil {
		out.HasSharpness, out.Sharpness = true, v
	}
	out.IrCutFilter = extractXMLTag(data, "IrCutFilter")
	return out, nil
}

func (b *builtinONVIFBackend) SetImaging(ctx context.Context, channel int, upd ONVIFImagingUpdate) error {
	p, err := b.pickProfile(ctx, channel, 0)
	if err != nil {
		return err
	}
	var fields strings.Builder
	if upd.Brightness != nil {
		fmt.Fprintf(&fields, "<tt:Brightness>%.0f</tt:Brightness>", *upd.Brightness)
	}
	if upd.Contrast != nil {
		fmt.Fprintf(&fields, "<tt:Contrast>%.0f</tt:Contrast>", *upd.Contrast)
	}
	if upd.ColorSaturation != nil {
		fmt.Fprintf(&fields, "<tt:ColorSaturation>%.0f</tt:ColorSaturation>", *upd.ColorSaturation)
	}
	if upd.Sharpness != nil {
		fmt.Fprintf(&fields, "<tt:Sharpness>%.0f</tt:Sharpness>", *upd.Sharpness)
	}
	if upd.IrCutFilter != nil {
		fmt.Fprintf(&fields, "<tt:IrCutFilter>%s</tt:IrCutFilter>", xmlEscape(*upd.IrCutFilter))
	}
	body := fmt.Sprintf(`<timg:SetImagingSettings><timg:VideoSourceToken>%s</timg:VideoSourceToken><timg:ImagingSettings>%s</timg:ImagingSettings><timg:ForcePersistence>true</timg:ForcePersistence></timg:SetImagingSettings>`,
		xmlEscape(p.VideoSource), fields.String())
	_, err = b.postSOAP(ctx, b.serviceURL(ctx, "imaging"), body)
	return err
}

func (b *builtinONVIFBackend) GetImagingOptions(ctx context.Context, channel int) (ONVIFImagingOptions, error) {
	p, err := b.pickProfile(ctx, channel, 0)
	if err != nil {
		return ONVIFImagingOptions{}, err
	}
	body := fmt.Sprintf(`<timg:GetOptions><timg:VideoSourceToken>%s</timg:VideoSourceToken></timg:GetOptions>`, xmlEscape(p.VideoSource))
	if _, err := b.postSOAP(ctx, b.serviceURL(ctx, "imaging"), body); err != nil {
		return ONVIFImagingOptions{}, err
	}
	rng := &ONVIFFloatRange{Min: 0, Max: 100}
	return ONVIFImagingOptions{
		Brightness:        rng,
		Contrast:          rng,
		ColorSaturation:   rng,
		Sharpness:         rng,
		IrCutFilterModes:  []string{"ON", "OFF", "AUTO"},
		WDRModes:          []string{"OFF", "ON"},
		WhiteBalanceModes: []string{"AUTO", "MANUAL"},
	}, nil
}

func (b *builtinONVIFBackend) GetAudioEncoder(ctx context.Context, channel int) (ONVIFAudioEncoder, error) {
	p, err := b.pickProfile(ctx, channel, 0)
	if err != nil {
		return ONVIFAudioEncoder{}, err
	}
	return ONVIFAudioEncoder{
		Token:      p.AudioEncTok,
		Encoding:   p.AudioEnc,
		SampleRate: p.AudioRate,
	}, nil
}

func (b *builtinONVIFBackend) SetAudioEncoder(_ context.Context, _ int, _ ONVIFAudioEncoderUpdate) error {
	return fmt.Errorf("tplink onvif SetAudioEncoder: %w", ErrUnsupported)
}

func (b *builtinONVIFBackend) GetAudioEncoderOptions(_ context.Context, _ int) ([]ONVIFAudioEncoderOption, error) {
	return []ONVIFAudioEncoderOption{
		{Encoding: "G711", SampleRates: []int{8000}},
	}, nil
}

func (b *builtinONVIFBackend) GetChannelOSD(_ context.Context, _ int) (ONVIFChannelOSD, error) {
	return ONVIFChannelOSD{}, fmt.Errorf("tplink onvif GetChannelOSD: %w", ErrUnsupported)
}

func (b *builtinONVIFBackend) SetChannelOSD(_ context.Context, _ int, _ ONVIFOSDUpdate) error {
	return fmt.Errorf("tplink onvif SetChannelOSD: %w", ErrUnsupported)
}

func (b *builtinONVIFBackend) GetNetworkInterfaces(ctx context.Context) ([]ONVIFNetworkInterface, error) {
	data, err := b.postSOAP(ctx, b.deviceURL(), `<tds:GetNetworkInterfaces/>`)
	if err != nil {
		return nil, err
	}
	nifRe := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?NetworkInterfaces\b([^>]*)>(.*?)</(?:[a-z0-9_-]+:)?NetworkInterfaces>`)
	tokRe := regexp.MustCompile(`(?i)token="([^"]+)"`)
	matches := nifRe.FindAllSubmatch(data, -1)
	out := make([]ONVIFNetworkInterface, 0, len(matches))
	for _, m := range matches {
		var nif ONVIFNetworkInterface
		if tm := tokRe.FindSubmatch(m[1]); len(tm) == 2 {
			nif.Token = string(tm[1])
		}
		nif.Name = extractXMLTag(m[2], "Name")
		nif.HwAddress = extractXMLTag(m[2], "HwAddress")
		nif.Enabled = strings.EqualFold(extractXMLTag(m[2], "Enabled"), "true")
		nif.DHCP = strings.EqualFold(extractXMLTag(m[2], "DHCP"), "true")
		nif.Address = extractXMLTag(m[2], "Address")
		if mtu, err := strconv.Atoi(extractXMLTag(m[2], "MTU")); err == nil {
			nif.MTU = mtu
		}
		if pl, err := strconv.Atoi(extractXMLTag(m[2], "PrefixLength")); err == nil && pl > 0 && pl <= 32 {
			nif.SubnetMask = prefixLenToIPv4Mask(pl)
		}
		out = append(out, nif)
	}
	return out, nil
}

func prefixLenToIPv4Mask(bits int) string {
	m := net.CIDRMask(bits, 32)
	return fmt.Sprintf("%d.%d.%d.%d", m[0], m[1], m[2], m[3])
}

func (b *builtinONVIFBackend) SetNetworkInterface(_ context.Context, _ ONVIFNetworkInterfaceUpdate) (bool, error) {
	return false, fmt.Errorf("tplink onvif SetNetworkInterface: %w", ErrUnsupported)
}

func (b *builtinONVIFBackend) GetDNS(ctx context.Context) ([]string, error) {
	data, err := b.postSOAP(ctx, b.deviceURL(), `<tds:GetDNS/>`)
	if err != nil {
		return nil, err
	}
	if addr := extractXMLTag(data, "IPv4Address"); addr != "" {
		return []string{addr}, nil
	}
	return nil, nil
}

func (b *builtinONVIFBackend) SetDNS(_ context.Context, _ []string) error {
	return fmt.Errorf("tplink onvif SetDNS: %w", ErrUnsupported)
}

func (b *builtinONVIFBackend) GetDefaultGateway(ctx context.Context) ([]string, error) {
	data, err := b.postSOAP(ctx, b.deviceURL(), `<tds:GetNetworkDefaultGateway/>`)
	if err != nil {
		return nil, err
	}
	if gw := extractXMLTag(data, "IPv4Address"); gw != "" {
		return []string{gw}, nil
	}
	return nil, nil
}

func (b *builtinONVIFBackend) SetDefaultGateway(_ context.Context, _ []string) error {
	return fmt.Errorf("tplink onvif SetDefaultGateway: %w", ErrUnsupported)
}

func (b *builtinONVIFBackend) GetNetworkProtocols(ctx context.Context) ([]ONVIFNetworkProtocol, error) {
	data, err := b.postSOAP(ctx, b.deviceURL(), `<tds:GetNetworkProtocols/>`)
	if err != nil {
		return nil, err
	}
	npRe := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?NetworkProtocols>(.*?)</(?:[a-z0-9_-]+:)?NetworkProtocols>`)
	matches := npRe.FindAllSubmatch(data, -1)
	out := make([]ONVIFNetworkProtocol, 0, len(matches))
	for _, m := range matches {
		name := extractXMLTag(m[1], "Name")
		en := strings.EqualFold(extractXMLTag(m[1], "Enabled"), "true")
		port, _ := strconv.Atoi(extractXMLTag(m[1], "Port"))
		out = append(out, ONVIFNetworkProtocol{Name: name, Enabled: en, Port: port, Ports: []int{port}})
	}
	return out, nil
}

func (b *builtinONVIFBackend) SetNetworkProtocols(_ context.Context, _ []ONVIFNetworkProtocol) error {
	return fmt.Errorf("tplink onvif SetNetworkProtocols: %w", ErrUnsupported)
}

func parseONVIFDateTimeXML(data []byte) ONVIFDateTime {
	out := ONVIFDateTime{
		DateTimeType:    extractXMLTag(data, "DateTimeType"),
		DaylightSavings: strings.EqualFold(extractXMLTag(data, "DaylightSavings"), "true"),
		POSIXTZ:         extractXMLTag(data, "TZ"),
	}
	parseBlock := func(tag string) time.Time {
		re := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?` + tag + `>(.*?)</(?:[a-z0-9_-]+:)?` + tag + `>`)
		m := re.FindSubmatch(data)
		if len(m) < 2 {
			return time.Time{}
		}
		y, _ := strconv.Atoi(extractXMLTag(m[1], "Year"))
		mo, _ := strconv.Atoi(extractXMLTag(m[1], "Month"))
		d, _ := strconv.Atoi(extractXMLTag(m[1], "Day"))
		hr, _ := strconv.Atoi(extractXMLTag(m[1], "Hour"))
		mn, _ := strconv.Atoi(extractXMLTag(m[1], "Minute"))
		sc, _ := strconv.Atoi(extractXMLTag(m[1], "Second"))
		if y <= 0 || mo <= 0 || d <= 0 {
			return time.Time{}
		}
		return time.Date(y, time.Month(mo), d, hr, mn, sc, 0, time.UTC)
	}
	out.UTCTime = parseBlock("UTCDateTime")
	out.LocalTime = parseBlock("LocalDateTime")
	if !out.UTCTime.IsZero() && !out.LocalTime.IsZero() {
		out.OffsetMinutes = int(out.LocalTime.Sub(out.UTCTime).Minutes())
	}
	return out
}

func (b *builtinONVIFBackend) GetSystemDateAndTime(ctx context.Context) (ONVIFDateTime, error) {
	data, err := b.postSOAPRaw(ctx, b.deviceURL(), `<tds:GetSystemDateAndTime/>`, false)
	if err != nil {
		return ONVIFDateTime{}, err
	}
	return parseONVIFDateTimeXML(data), nil
}

func (b *builtinONVIFBackend) SetSystemDateAndTime(ctx context.Context, upd ONVIFDateTimeUpdate) error {
	dtType := upd.DateTimeType
	if dtType == "" {
		dtType = "NTP"
	}
	dst := "false"
	if upd.DaylightSavings != nil && *upd.DaylightSavings {
		dst = "true"
	}
	tzXML := ""
	if upd.POSIXTZ != nil && *upd.POSIXTZ != "" {
		tzXML = fmt.Sprintf(`<tds:TimeZone><tt:TZ>%s</tt:TZ></tds:TimeZone>`, xmlEscape(*upd.POSIXTZ))
	}
	utcXML := ""
	if upd.UTCDateTime != nil && !upd.UTCDateTime.IsZero() {
		u := upd.UTCDateTime.UTC()
		utcXML = fmt.Sprintf(`<tds:UTCDateTime><tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time><tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date></tds:UTCDateTime>`,
			u.Hour(), u.Minute(), u.Second(), u.Year(), int(u.Month()), u.Day())
	}
	body := fmt.Sprintf(`<tds:SetSystemDateAndTime><tds:DateTimeType>%s</tds:DateTimeType><tds:DaylightSavings>%s</tds:DaylightSavings>%s%s</tds:SetSystemDateAndTime>`,
		xmlEscape(dtType), dst, tzXML, utcXML)
	_, err := b.postSOAP(ctx, b.deviceURL(), body)
	return err
}

func (b *builtinONVIFBackend) GetNTP(ctx context.Context) ([]string, error) {
	data, err := b.postSOAP(ctx, b.deviceURL(), `<tds:GetNTP/>`)
	if err != nil {
		return nil, err
	}
	var out []string
	if dns := extractXMLTag(data, "DNSname"); dns != "" {
		out = append(out, dns)
	}
	if ip := extractXMLTag(data, "IPv4Address"); ip != "" {
		out = append(out, ip)
	}
	return out, nil
}

func (b *builtinONVIFBackend) SetNTP(ctx context.Context, servers []string) error {
	var entries strings.Builder
	for _, s := range servers {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if net.ParseIP(s) != nil {
			fmt.Fprintf(&entries, `<tds:NTPManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>%s</tt:IPv4Address></tds:NTPManual>`, xmlEscape(s))
		} else {
			fmt.Fprintf(&entries, `<tds:NTPManual><tt:Type>DNS</tt:Type><tt:DNSname>%s</tt:DNSname></tds:NTPManual>`, xmlEscape(s))
		}
	}
	body := fmt.Sprintf(`<tds:SetNTP><tds:FromDHCP>false</tds:FromDHCP>%s</tds:SetNTP>`, entries.String())
	_, err := b.postSOAP(ctx, b.deviceURL(), body)
	return err
}

func (b *builtinONVIFBackend) Reboot(ctx context.Context) error {
	_, err := b.postSOAP(ctx, b.deviceURL(), `<tds:SystemReboot/>`)
	return err
}

func (b *builtinONVIFBackend) PTZContinuousMove(ctx context.Context, channel int, pan, tilt, zoom float64) error {
	p, err := b.pickProfile(ctx, channel, 0)
	if err != nil {
		return err
	}
	var vel strings.Builder
	if pan != 0 || tilt != 0 {
		fmt.Fprintf(&vel, `<tt:PanTilt x="%.3f" y="%.3f"/>`, pan, tilt)
	}
	if zoom != 0 {
		fmt.Fprintf(&vel, `<tt:Zoom x="%.3f"/>`, zoom)
	}
	body := fmt.Sprintf(`<tptz:ContinuousMove><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:Velocity>%s</tptz:Velocity></tptz:ContinuousMove>`,
		xmlEscape(p.Token), vel.String())
	_, err = b.postSOAP(ctx, b.serviceURL(ctx, "ptz"), body)
	return err
}

func (b *builtinONVIFBackend) PTZStop(ctx context.Context, channel int) error {
	p, err := b.pickProfile(ctx, channel, 0)
	if err != nil {
		return err
	}
	body := fmt.Sprintf(`<tptz:Stop><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:PanTilt>true</tptz:PanTilt><tptz:Zoom>true</tptz:Zoom></tptz:Stop>`,
		xmlEscape(p.Token))
	_, err = b.postSOAP(ctx, b.serviceURL(ctx, "ptz"), body)
	return err
}

func (b *builtinONVIFBackend) GetPTZPresets(ctx context.Context, channel int) ([]PTZPreset, error) {
	p, err := b.pickProfile(ctx, channel, 0)
	if err != nil {
		return nil, err
	}
	body := fmt.Sprintf(`<tptz:GetPresets><tptz:ProfileToken>%s</tptz:ProfileToken></tptz:GetPresets>`, xmlEscape(p.Token))
	data, err := b.postSOAP(ctx, b.serviceURL(ctx, "ptz"), body)
	if err != nil {
		return nil, err
	}
	preRe := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?Preset\b([^>]*)>(.*?)</(?:[a-z0-9_-]+:)?Preset>`)
	tokRe := regexp.MustCompile(`(?i)token="([^"]+)"`)
	matches := preRe.FindAllSubmatch(data, -1)
	out := make([]PTZPreset, 0, len(matches))
	for i, m := range matches {
		tok := ""
		if tm := tokRe.FindSubmatch(m[1]); len(tm) == 2 {
			tok = string(tm[1])
		}
		idx, _ := strconv.Atoi(tok)
		if idx <= 0 {
			idx = i + 1
		}
		out = append(out, PTZPreset{
			Index: idx,
			Token: tok,
			Name:  extractXMLTag(m[2], "Name"),
		})
	}
	return out, nil
}

func (b *builtinONVIFBackend) GotoPTZPreset(ctx context.Context, channel int, token string) error {
	p, err := b.pickProfile(ctx, channel, 0)
	if err != nil {
		return err
	}
	body := fmt.Sprintf(`<tptz:GotoPreset><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:PresetToken>%s</tptz:PresetToken></tptz:GotoPreset>`,
		xmlEscape(p.Token), xmlEscape(token))
	_, err = b.postSOAP(ctx, b.serviceURL(ctx, "ptz"), body)
	return err
}

func (b *builtinONVIFBackend) SetPTZPreset(ctx context.Context, channel int, token, name string) (string, error) {
	p, err := b.pickProfile(ctx, channel, 0)
	if err != nil {
		return "", err
	}
	tokPart := ""
	if token != "" {
		tokPart = fmt.Sprintf(`<tptz:PresetToken>%s</tptz:PresetToken>`, xmlEscape(token))
	}
	body := fmt.Sprintf(`<tptz:SetPreset><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:PresetName>%s</tptz:PresetName>%s</tptz:SetPreset>`,
		xmlEscape(p.Token), xmlEscape(name), tokPart)
	data, err := b.postSOAP(ctx, b.serviceURL(ctx, "ptz"), body)
	if err != nil {
		return "", err
	}
	ret := extractXMLTag(data, "PresetToken")
	if ret == "" {
		ret = token
	}
	return ret, nil
}

func (b *builtinONVIFBackend) RemovePTZPreset(ctx context.Context, channel int, token string) error {
	p, err := b.pickProfile(ctx, channel, 0)
	if err != nil {
		return err
	}
	body := fmt.Sprintf(`<tptz:RemovePreset><tptz:ProfileToken>%s</tptz:ProfileToken><tptz:PresetToken>%s</tptz:PresetToken></tptz:RemovePreset>`,
		xmlEscape(p.Token), xmlEscape(token))
	_, err = b.postSOAP(ctx, b.serviceURL(ctx, "ptz"), body)
	return err
}

func (b *builtinONVIFBackend) GetUsers(ctx context.Context) ([]ONVIFUser, error) {
	data, err := b.postSOAP(ctx, b.deviceURL(), `<tds:GetUsers/>`)
	if err != nil {
		return nil, err
	}
	uRe := regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?User>(.*?)</(?:[a-z0-9_-]+:)?User>`)
	matches := uRe.FindAllSubmatch(data, -1)
	out := make([]ONVIFUser, 0, len(matches))
	for _, m := range matches {
		out = append(out, ONVIFUser{
			Username:  extractXMLTag(m[1], "Username"),
			UserLevel: extractXMLTag(m[1], "UserLevel"),
		})
	}
	return out, nil
}

func (b *builtinONVIFBackend) CreateUsers(ctx context.Context, users []ONVIFUser) error {
	var sb strings.Builder
	sb.WriteString(`<tds:CreateUsers>`)
	for _, u := range users {
		lvl := u.UserLevel
		if lvl == "" {
			lvl = "User"
		}
		fmt.Fprintf(&sb, `<tds:User><tt:Username>%s</tt:Username><tt:Password>%s</tt:Password><tt:UserLevel>%s</tt:UserLevel></tds:User>`,
			xmlEscape(u.Username), xmlEscape(u.Password), xmlEscape(lvl))
	}
	sb.WriteString(`</tds:CreateUsers>`)
	_, err := b.postSOAP(ctx, b.deviceURL(), sb.String())
	return err
}

func (b *builtinONVIFBackend) SetUsers(ctx context.Context, users []ONVIFUser) error {
	var sb strings.Builder
	sb.WriteString(`<tds:SetUser>`)
	for _, u := range users {
		lvl := u.UserLevel
		if lvl == "" {
			lvl = "Administrator"
		}
		fmt.Fprintf(&sb, `<tds:User><tt:Username>%s</tt:Username><tt:Password>%s</tt:Password><tt:UserLevel>%s</tt:UserLevel></tds:User>`,
			xmlEscape(u.Username), xmlEscape(u.Password), xmlEscape(lvl))
	}
	sb.WriteString(`</tds:SetUser>`)
	_, err := b.postSOAP(ctx, b.deviceURL(), sb.String())
	return err
}

func (b *builtinONVIFBackend) DeleteUsers(ctx context.Context, usernames []string) error {
	var sb strings.Builder
	sb.WriteString(`<tds:DeleteUsers>`)
	for _, u := range usernames {
		fmt.Fprintf(&sb, `<tds:Username>%s</tds:Username>`, xmlEscape(u))
	}
	sb.WriteString(`</tds:DeleteUsers>`)
	_, err := b.postSOAP(ctx, b.deviceURL(), sb.String())
	return err
}

func (b *builtinONVIFBackend) GetHostname(ctx context.Context) (string, error) {
	data, err := b.postSOAP(ctx, b.deviceURL(), `<tds:GetHostname/>`)
	if err != nil {
		return "", err
	}
	return extractXMLTag(data, "Name"), nil
}

func (b *builtinONVIFBackend) FindRecordings(_ context.Context, _ int, _, _ time.Time) ([]dahua.Recording, error) {
	return nil, fmt.Errorf("tplink onvif FindRecordings: %w", ErrUnsupported)
}

func (b *builtinONVIFBackend) GetRemoteDevices(ctx context.Context) ([]dahua.RemoteChannel, error) {
	profs, err := b.loadProfiles(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[int]bool)
	out := make([]dahua.RemoteChannel, 0)
	for i, p := range profs {
		ch := i / 2
		if seen[ch] {
			continue
		}
		seen[ch] = true
		out = append(out, dahua.RemoteChannel{
			Channel: ch,
			Address: b.host,
			Port:    b.port,
			Name:    p.Name,
			Enable:  true,
		})
	}
	return out, nil
}
