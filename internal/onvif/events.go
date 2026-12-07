package onvif

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Sentinel errors specific to ONVIF Events (PullPoint & WS-BaseNotification).
var (
	// ErrPullPointUnsupported is returned when the device advertises
	// WSPullPointSupport=false or MaxPullPoints=0, omits the Events service,
	// rejects CreatePullPointSubscription as unsupported, or returns a dead
	// 1970-01-01 subscription stub (e.g. Seetong firmware).
	ErrPullPointUnsupported = errors.New("onvif: pullpoint events unsupported")

	// ErrPullMessagesFault is returned when CreatePullPointSubscription succeeds
	// but PullMessages faults (e.g. HTTP 400 SOAP-ENV:Sender on HeroSpeed gSOAP),
	// signaling callers that WS-BaseNotification push (wsnt:Subscribe) may be
	// used as a fallback when SubscriptionPolicySupport is true.
	ErrPullMessagesFault = errors.New("onvif: pullmessages fault")
)

const (
	// Standard ONVIF Events / WS-BaseNotification WS-Addressing Action URIs.
	wsaActionGetEventServiceCaps = "http://www.onvif.org/ver10/events/wsdl/EventPortType/GetServiceCapabilitiesRequest"
	wsaActionCreatePullPoint     = "http://www.onvif.org/ver10/events/wsdl/EventPortType/CreatePullPointSubscriptionRequest"
	wsaActionPullMessages        = "http://www.onvif.org/ver10/events/wsdl/PullPointSubscription/PullMessagesRequest"
	wsaActionRenew               = "http://docs.oasis-open.org/wsn/bw-2/SubscriptionManager/RenewRequest"
	wsaActionUnsubscribe         = "http://docs.oasis-open.org/wsn/bw-2/SubscriptionManager/UnsubscribeRequest"
	wsaActionSubscribe           = "http://docs.oasis-open.org/wsn/bw-2/NotificationProducer/SubscribeRequest"

	defaultEventTermTime      = "PT120S"
	defaultEventTermDuration  = 120 * time.Second
	defaultPullTimeoutISO     = "PT15S"
	defaultPullTimeout        = 15 * time.Second
	defaultPullMessageLimit   = 32
	unsubscribeCleanupTimeout = 3 * time.Second
)

const soapEventEnvelopePrefix = `<?xml version="1.0" encoding="UTF-8"?><s:Envelope` +
	` xmlns:s="http://www.w3.org/2003/05/soap-envelope"` +
	` xmlns:tev="http://www.onvif.org/ver10/events/wsdl"` +
	` xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"` +
	` xmlns:wsa="http://www.w3.org/2005/08/addressing"` +
	` xmlns:tt="http://www.onvif.org/ver10/schema"` +
	` xmlns:tns1="http://www.onvif.org/ver10/topics">`

// EventCapabilities describes a device's ONVIF Events endpoint and PullPoint /
// WS-BaseNotification support flags.
type EventCapabilities struct {
	EventsXAddr               string
	PullPointSupport          bool
	SubscriptionPolicySupport bool
	MaxPullPoints             int
	MaxNotificationProducers  int
}

// NotificationEvent represents one normalized ONVIF event extracted from
// either tev:PullMessagesResponse or an inbound wsnt:Notify SOAP payload.
type NotificationEvent struct {
	Topic         string
	CanonicalType string
	State         string
	ChannelHint   int
	SourceName    string
	SourceValue   string
	DataName      string
	DataValue     string
	Time          time.Time
	RawTopic      string
}

type eventCapsMeta struct {
	rawXAddr           string
	pullPointKnown     bool
	subPolicyKnown     bool
	maxPullPointsKnown bool
	maxProducersKnown  bool
}

var eventFallbackPaths = []string{
	"/onvif/event_service",
	"/onvif/events",
	"/onvif/Events",
	"/onvif/service",
	"/onvif",
}

// GetEventCapabilities synchronizes the camera clock via SyncClock, discovers
// the Events service XAddr via GetServices / GetCapabilities, and parses
// WSPullPointSupport, WSSubscriptionPolicySupport, MaxPullPoints, and
// MaxNotificationProducers. It never calls GetEventProperties (which faults
// with ter:InvalidArgVal on some NVRs such as TVT even when PullPoint works).
func (c *Client) GetEventCapabilities(ctx context.Context) (*EventCapabilities, error) {
	caps, _, err := c.discoverEventCapabilities(ctx)
	if err != nil {
		return nil, err
	}
	return caps, nil
}

func (c *Client) discoverEventCapabilities(ctx context.Context) (*EventCapabilities, eventCapsMeta, error) {
	if c == nil {
		return nil, eventCapsMeta{}, fmt.Errorf("%w: nil onvif client", ErrInvalidParam)
	}

	// Always sync camera clock first so WS-UsernameToken PasswordDigest does
	// not trigger ter:NotAuthorized / account lockouts on drifted clocks.
	c.ensureClockSynced(ctx)

	svcErr := c.EnsureServices(ctx)

	c.mu.Lock()
	loaded := c.servicesLoaded
	svcCount := len(c.services)
	evSvc, hasEv := c.services[NSEvents]
	c.mu.Unlock()

	caps := &EventCapabilities{}
	var meta eventCapsMeta

	if hasEv && evSvc.XAddr != "" {
		caps.EventsXAddr = evSvc.XAddr
		meta.rawXAddr = strings.TrimSpace(evSvc.RawXAddr)
		if meta.rawXAddr == "" {
			meta.rawXAddr = evSvc.XAddr
		}
		if strings.TrimSpace(evSvc.RawCaps) != "" {
			mergeEventCapabilitiesXML(caps, &meta, evSvc.RawCaps)
		}
	} else if loaded && svcCount > 0 {
		// Device returned a valid service catalog explicitly omitting Events.
		return caps, meta, nil
	} else if svcErr != nil && ctx.Err() != nil {
		return nil, meta, svcErr
	}

	// If Events XAddr is known but PullPoint capability flags were omitted
	// (e.g. GetServices omitted inline <Capabilities> or GetCapabilities
	// fallback stripped child elements), probe tev:GetServiceCapabilities.
	if caps.EventsXAddr != "" && !meta.pullPointKnown {
		data, err := c.soapEventCall(ctx, caps.EventsXAddr, meta.rawXAddr, wsaActionGetEventServiceCaps, `<tev:GetServiceCapabilities/>`, false, false, 0)
		if err != nil && (c.username != "" || c.secret != "") {
			data, err = c.soapEventCall(ctx, caps.EventsXAddr, meta.rawXAddr, wsaActionGetEventServiceCaps, `<tev:GetServiceCapabilities/>`, true, false, 0)
		}
		if err == nil && len(data) > 0 {
			mergeEventCapabilitiesXML(caps, &meta, string(data))
		}
	}

	// If Events XAddr is still missing (GetServices/GetCapabilities failed) or
	// PullPoint flags are still unknown, query tds:GetCapabilities(Events) to
	// read ONVIF 1.0 <tt:Events> child elements directly.
	if caps.EventsXAddr == "" || !meta.pullPointKnown {
		if rawX, evCapsXML, err := c.queryDeviceEventsCapabilities(ctx); err == nil {
			if caps.EventsXAddr == "" && rawX != "" {
				caps.EventsXAddr = c.rewriteXAddr(rawX)
				meta.rawXAddr = rawX
			}
			if evCapsXML != "" {
				mergeEventCapabilitiesXML(caps, &meta, evCapsXML)
			}
		}
	}

	// Final fallback when device omitted both GetServices and GetCapabilities:
	// probe common Events endpoints with tev:GetServiceCapabilities.
	if caps.EventsXAddr == "" && (!loaded || svcCount == 0) {
		base := c.BaseURL()
		var lastErr error
		for _, p := range eventFallbackPaths {
			target := base + p
			data, err := c.soapEventCall(ctx, target, target, wsaActionGetEventServiceCaps, `<tev:GetServiceCapabilities/>`, true, false, 0)
			if err == nil {
				caps.EventsXAddr = target
				meta.rawXAddr = target
				mergeEventCapabilitiesXML(caps, &meta, string(data))
				lastErr = nil
				break
			}
			lastErr = err
			if !isHTTPNotFound(err) {
				break
			}
		}
		if caps.EventsXAddr == "" && lastErr != nil {
			return nil, meta, lastErr
		}
	}

	return caps, meta, nil
}

func (c *Client) queryDeviceEventsCapabilities(ctx context.Context) (rawXAddr string, eventsInnerXML string, err error) {
	body := `<tds:GetCapabilities><tds:Category>Events</tds:Category></tds:GetCapabilities>`
	var data []byte
	if devX, ok := c.cachedServiceXAddr(NSDevice); ok && devX != "" {
		data, err = c.soapCall(ctx, devX, body, false, false)
		if err != nil && (c.username != "" || c.secret != "") {
			data, err = c.soapCall(ctx, devX, body, true, false)
		}
	} else {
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
	}
	if err != nil || len(data) == 0 {
		return "", "", err
	}

	// Parse <tt:Events> directly via token decoder to capture both attributes
	// and child elements without mixing xml:",innerxml" and sibling tags.
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, derr := dec.Token()
		if derr != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok || !strings.EqualFold(se.Name.Local, "Events") {
			continue
		}
		var ev struct {
			Inner string `xml:",innerxml"`
		}
		if uerr := dec.DecodeElement(&ev, &se); uerr != nil {
			return "", "", uerr
		}
		var attrBuf strings.Builder
		attrBuf.WriteString("<Events")
		for _, a := range se.Attr {
			attrBuf.WriteString(" ")
			attrBuf.WriteString(a.Name.Local)
			attrBuf.WriteString(`="`)
			attrBuf.WriteString(xmlEscapeText(a.Value))
			attrBuf.WriteString(`"`)
		}
		attrBuf.WriteString(">")
		attrBuf.WriteString(ev.Inner)
		attrBuf.WriteString("</Events>")
		wrapped := attrBuf.String()

		// Extract <XAddr> child element if present.
		var xStruct struct {
			XAddr string `xml:"XAddr"`
		}
		_ = xml.Unmarshal([]byte(wrapped), &xStruct)
		return strings.TrimSpace(xStruct.XAddr), wrapped, nil
	}
	return "", "", nil
}

// mergeEventCapabilitiesXML parses ONVIF Events capability flags from either
// XML attributes (GetServices / tev:GetServiceCapabilities) or child elements
// (tds:GetCapabilities <tt:Events>).
func mergeEventCapabilitiesXML(caps *EventCapabilities, meta *eventCapsMeta, rawXML string) {
	cleaned := stripXMLDeclaration(rawXML)
	if cleaned == "" {
		return
	}
	dec := xml.NewDecoder(strings.NewReader("<root>" + cleaned + "</root>"))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		local := strings.ToLower(se.Name.Local)
		// Parse capability attributes on <Capabilities>, <Capabilities2>, or <Events>.
		if local == "capabilities" || local == "capabilities2" || local == "events" {
			for _, a := range se.Attr {
				applyEventCapField(caps, meta, a.Name.Local, a.Value)
			}
			continue
		}
		// Parse ONVIF 1.0 child elements inside <tt:Events>.
		switch local {
		case "wspullpointsupport", "wssubscriptionpolicysupport", "maxpullpoints", "maxnotificationproducers":
			var txt string
			if derr := dec.DecodeElement(&txt, &se); derr == nil {
				applyEventCapField(caps, meta, se.Name.Local, txt)
			}
		}
	}
}

func applyEventCapField(caps *EventCapabilities, meta *eventCapsMeta, name, rawVal string) {
	val := strings.TrimSpace(rawVal)
	if val == "" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "wspullpointsupport":
		if b, ok := parseXMLBool(val); ok {
			caps.PullPointSupport = b
			meta.pullPointKnown = true
		}
	case "wssubscriptionpolicysupport":
		if b, ok := parseXMLBool(val); ok {
			caps.SubscriptionPolicySupport = b
			meta.subPolicyKnown = true
		}
	case "maxpullpoints":
		if n, err := strconv.Atoi(val); err == nil {
			caps.MaxPullPoints = n
			meta.maxPullPointsKnown = true
		}
	case "maxnotificationproducers":
		if n, err := strconv.Atoi(val); err == nil {
			caps.MaxNotificationProducers = n
			meta.maxProducersKnown = true
		}
	}
}

func stripXMLDeclaration(s string) string {
	s = strings.TrimPrefix(s, "\xef\xbb\xbf")
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "<?xml") {
		if end := strings.Index(s, "?>"); end >= 0 {
			s = strings.TrimSpace(s[end+2:])
		}
	}
	return s
}

func parseXMLBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes", "on", "active":
		return true, true
	case "false", "0", "no", "off", "inactive":
		return false, true
	default:
		return false, false
	}
}

// SubscribePullPoint creates an ONVIF PullPoint subscription, streams normalized
// events to emit via tev:PullMessages (with mandatory WS-Addressing <wsa:To>
// and <wsa:Action> headers and NAT-safe RewriteXAddr transport), automatically
// renews before half the termination window expires, detects dead 1970-01-01
// stubs (returning ErrPullPointUnsupported), classifies PullMessages HTTP 400
// faults as ErrPullMessagesFault, and ALWAYS calls wsnt:Unsubscribe with a
// detached 3s timeout on exit so limited camera MaxPullPoints slots never leak.
type pullPointReadyKey struct{}

// WithPullPointReady attaches an optional callback invoked by SubscribePullPoint
// only after CreatePullPointSubscription succeeds and passes dead-stub checks.
func WithPullPointReady(ctx context.Context, fn func()) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, pullPointReadyKey{}, fn)
}

func firePullPointReady(ctx context.Context) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(pullPointReadyKey{}).(func()); ok && fn != nil {
		fn()
	}
}

func (c *Client) SubscribePullPoint(ctx context.Context, emit func(NotificationEvent)) error {
	if c == nil {
		return fmt.Errorf("%w: nil onvif client", ErrInvalidParam)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	caps, meta, err := c.discoverEventCapabilities(ctx)
	if err != nil {
		return err
	}
	if caps.EventsXAddr == "" {
		return fmt.Errorf("%w: events service not advertised", ErrPullPointUnsupported)
	}
	if (meta.pullPointKnown && !caps.PullPointSupport) || (meta.maxPullPointsKnown && caps.MaxPullPoints <= 0) {
		return fmt.Errorf("%w: device reports WSPullPointSupport=%v MaxPullPoints=%d",
			ErrPullPointUnsupported, caps.PullPointSupport, caps.MaxPullPoints)
	}

	rawEventsXAddr := meta.rawXAddr
	if rawEventsXAddr == "" {
		rawEventsXAddr = caps.EventsXAddr
	}

	createBody := `<tev:CreatePullPointSubscription><tev:InitialTerminationTime>` +
		defaultEventTermTime + `</tev:InitialTerminationTime></tev:CreatePullPointSubscription>`
	createData, err := c.soapEventCall(ctx, caps.EventsXAddr, rawEventsXAddr, wsaActionCreatePullPoint, createBody, true, false, 0)
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return fmt.Errorf("%w: %w", ErrPullPointUnsupported, err)
		}
		return err
	}

	subRef, curTime, termTime, err := parseSubscriptionResponse(createData)
	if err != nil {
		return err
	}
	if subRef == "" {
		return fmt.Errorf("%w: empty SubscriptionReference", ErrPullPointUnsupported)
	}

	// Always release the PullPoint slot on exit using a detached 3s context so
	// cameras with small MaxPullPoints (4..10) are never exhausted.
	defer func() {
		uCtx, uCancel := context.WithTimeout(context.Background(), unsubscribeCleanupTimeout)
		defer uCancel()
		_ = c.Unsubscribe(uCtx, subRef)
	}()

	// Dead-stub detection (live-verified on Seetong returning 1970-01-01T00:00:00Z).
	if isDeadSubscriptionTime(curTime, termTime) {
		return fmt.Errorf("%w: dead subscription stub (TerminationTime=%s)",
			ErrPullPointUnsupported, termTime.UTC().Format(time.RFC3339))
	}
	firePullPointReady(ctx)

	pullTargetURL := c.rewriteXAddr(subRef)
	window := computeSubscriptionWindow(curTime, termTime, c.ClockOffset(), defaultEventTermDuration)
	nextRenewAt := computeNextRenewAt(time.Now(), window, defaultPullTimeout)

	pullBody := fmt.Sprintf(`<tev:PullMessages><tev:Timeout>%s</tev:Timeout><tev:MessageLimit>%d</tev:MessageLimit></tev:PullMessages>`,
		defaultPullTimeoutISO, defaultPullMessageLimit)
	pullHTTPTimeout := defaultPullTimeout + 15*time.Second

	pullCount := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		// Proactively renew before half the termination window expires.
		if !nextRenewAt.IsZero() && !time.Now().Before(nextRenewAt) {
			newCur, newTerm, rerr := c.renewSubscriptionTimes(ctx, subRef, defaultEventTermTime)
			if rerr != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return rerr
			}
			if isDeadSubscriptionTime(newCur, newTerm) {
				return fmt.Errorf("%w: dead renew stub (TerminationTime=%s)",
					ErrPullPointUnsupported, newTerm.UTC().Format(time.RFC3339))
			}
			window = computeSubscriptionWindow(newCur, newTerm, c.ClockOffset(), window)
			nextRenewAt = computeNextRenewAt(time.Now(), window, defaultPullTimeout)
		}

		callStart := time.Now()
		pullData, perr := c.soapEventCall(ctx, pullTargetURL, subRef, wsaActionPullMessages, pullBody, true, false, pullHTTPTimeout)
		elapsed := time.Since(callStart)
		if perr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(perr, ErrAuthFailed) || errors.Is(perr, ErrAccountLocked) || errors.Is(perr, ErrAuthorityDenied) {
				return perr
			}
			var se *SOAPError
			if errors.As(perr, &se) {
				if se.StatusCode == http.StatusBadRequest || (pullCount == 0 && (se.Subcode != "" || se.StatusCode >= 400)) {
					return fmt.Errorf("%w: %w", ErrPullMessagesFault, perr)
				}
			}
			return perr
		}
		pullCount++

		events, pmCur, pmTerm, parseErr := parsePullMessagesEnvelope(pullData)
		if parseErr != nil {
			return parseErr
		}

		// Catch firmware that returns a valid CreatePullPointSubscription but
		// yields a dead 1970-01-01 dummy response on PullMessages.
		if len(events) == 0 && isDeadSubscriptionTime(pmCur, pmTerm) {
			return fmt.Errorf("%w: dead PullMessages stub (TerminationTime=%s)",
				ErrPullPointUnsupported, pmTerm.UTC().Format(time.RFC3339))
		}

		for _, ev := range events {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if emit != nil {
				emit(ev)
			}
		}

		// Guard against broken firmware ignoring PullMessages Timeout and
		// spinning empty 200 OK replies in < 50ms.
		if len(events) == 0 && elapsed < 50*time.Millisecond {
			wait := 200 * time.Millisecond
			if rem := time.Until(nextRenewAt); rem > 0 && rem < wait {
				wait = rem
			}
			if wait < 10*time.Millisecond {
				wait = 10 * time.Millisecond
			}
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
		}
	}
}

// SubscribeBaseNotification creates a WS-BaseNotification push subscription
// (wsnt:Subscribe) directing the camera to POST <wsnt:Notify> SOAP payloads to
// consumerURL. Used as an automatic LAN push fallback when PullMessages faults
// (e.g. HeroSpeed gSOAP) and WSSubscriptionPolicySupport is true.
func (c *Client) SubscribeBaseNotification(ctx context.Context, consumerURL string, termTime string) (subRef string, termination time.Time, err error) {
	if c == nil {
		return "", time.Time{}, fmt.Errorf("%w: nil onvif client", ErrInvalidParam)
	}
	consumerURL = strings.TrimSpace(consumerURL)
	if consumerURL == "" {
		return "", time.Time{}, fmt.Errorf("%w: empty consumerURL", ErrInvalidParam)
	}
	termTime = strings.TrimSpace(termTime)
	if termTime == "" {
		termTime = defaultEventTermTime
	}

	caps, meta, err := c.discoverEventCapabilities(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	if caps.EventsXAddr == "" {
		return "", time.Time{}, fmt.Errorf("%w: events service not advertised", ErrUnsupported)
	}
	rawEventsXAddr := meta.rawXAddr
	if rawEventsXAddr == "" {
		rawEventsXAddr = caps.EventsXAddr
	}

	body := fmt.Sprintf(
		`<wsnt:Subscribe>`+
			`<wsnt:ConsumerReference><wsa:Address>%s</wsa:Address></wsnt:ConsumerReference>`+
			`<wsnt:InitialTerminationTime>%s</wsnt:InitialTerminationTime>`+
			`</wsnt:Subscribe>`,
		xmlEscapeText(consumerURL), xmlEscapeText(termTime),
	)
	data, err := c.soapEventCall(ctx, caps.EventsXAddr, rawEventsXAddr, wsaActionSubscribe, body, true, false, 0)
	if err != nil {
		return "", time.Time{}, err
	}

	ref, _, term, err := parseSubscriptionResponse(data)
	if err != nil {
		return "", time.Time{}, err
	}
	if ref == "" {
		return "", time.Time{}, fmt.Errorf("onvif wsnt:Subscribe: empty SubscriptionReference")
	}
	return ref, term, nil
}

// RenewSubscription extends an existing PullPoint or WS-BaseNotification
// subscription via wsnt:Renew while rewriting subRef for transport and
// preserving the unmodified raw subRef in <wsa:To>.
func (c *Client) RenewSubscription(ctx context.Context, subRef string, termTime string) (time.Time, error) {
	_, term, err := c.renewSubscriptionTimes(ctx, subRef, termTime)
	return term, err
}

func (c *Client) renewSubscriptionTimes(ctx context.Context, subRef string, termTime string) (curTime, term time.Time, err error) {
	if c == nil {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: nil onvif client", ErrInvalidParam)
	}
	subRef = strings.TrimSpace(subRef)
	if subRef == "" {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: empty subscription reference", ErrInvalidParam)
	}
	termTime = strings.TrimSpace(termTime)
	if termTime == "" {
		termTime = defaultEventTermTime
	}

	targetURL := c.rewriteXAddr(subRef)
	body := fmt.Sprintf(`<wsnt:Renew><wsnt:TerminationTime>%s</wsnt:TerminationTime></wsnt:Renew>`, xmlEscapeText(termTime))
	data, err := c.soapEventCall(ctx, targetURL, subRef, wsaActionRenew, body, true, false, 0)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}

	var env struct {
		Body struct {
			Resp struct {
				TerminationTime string `xml:"TerminationTime"`
				CurrentTime     string `xml:"CurrentTime"`
			} `xml:"RenewResponse"`
		} `xml:"Body"`
	}
	if uerr := xml.Unmarshal(data, &env); uerr != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("onvif wsnt:Renew decode: %w", uerr)
	}
	if t, terr := parseEventTimestamp(env.Body.Resp.CurrentTime); terr == nil {
		curTime = t.UTC()
	}
	if t, terr := parseEventTimestamp(env.Body.Resp.TerminationTime); terr == nil {
		term = t.UTC()
	}
	return curTime, term, nil
}

// Unsubscribe terminates an ONVIF PullPoint or WS-BaseNotification
// subscription via wsnt:Unsubscribe. Always rewrites subRef for transport
// while keeping the original raw subRef in <wsa:To>.
func (c *Client) Unsubscribe(ctx context.Context, subRef string) error {
	if c == nil {
		return fmt.Errorf("%w: nil onvif client", ErrInvalidParam)
	}
	subRef = strings.TrimSpace(subRef)
	if subRef == "" {
		return fmt.Errorf("%w: empty subscription reference", ErrInvalidParam)
	}
	targetURL := c.rewriteXAddr(subRef)
	_, err := c.soapEventCall(ctx, targetURL, subRef, wsaActionUnsubscribe, `<wsnt:Unsubscribe/>`, true, false, 0)
	return err
}

// soapEventCall executes an ONVIF Events SOAP 1.2 POST with WS-Addressing
// (<wsa:Action> and <wsa:To>), WS-UsernameToken PasswordDigest, and RFC
// 2617/7616 HTTP Digest / Basic retry semantics matching Client.soapCall.
// When minHTTPTimeout > 0 (e.g. long-polling PullMessages), a shallow copy of
// the Client's http.Client is used with at least that timeout while sharing
// the configured Transport (proxy dialer, TLS config, keep-alive pool).
func (c *Client) soapEventCall(
	ctx context.Context,
	targetURL string,
	wsaTo string,
	wsaAction string,
	bodyXML string,
	requireAuth bool,
	privilegedOp bool,
	minHTTPTimeout time.Duration,
) ([]byte, error) {
	if requireAuth && (c.username != "" || c.secret != "") {
		c.ensureClockSynced(ctx)
	}

	u, err := url.Parse(targetURL)
	if err != nil {
		return nil, fmt.Errorf("onvif invalid event target URL %q: %w", targetURL, err)
	}
	reqPath := u.RequestURI()
	httpClient := c.httpClientForTimeout(minHTTPTimeout)

	sendOnce := func(httpAuthHeader string, useBasic bool, withWSSE bool) ([]byte, int, []string, error) {
		var hdrBuf strings.Builder
		hasHeader := false
		if wsaAction != "" {
			hdrBuf.WriteString(`<wsa:Action>`)
			hdrBuf.WriteString(xmlEscapeText(wsaAction))
			hdrBuf.WriteString(`</wsa:Action>`)
			hasHeader = true
		}
		if wsaTo != "" {
			hdrBuf.WriteString(`<wsa:To>`)
			hdrBuf.WriteString(xmlEscapeText(wsaTo))
			hdrBuf.WriteString(`</wsa:To>`)
			hasHeader = true
		}
		if withWSSE && (c.username != "" || c.secret != "") {
			wsse, herr := buildWSSEHeader(c.username, c.secret, time.Now().UTC().Add(c.ClockOffset()))
			if herr != nil {
				return nil, 0, nil, herr
			}
			// buildWSSEHeader wraps <Security> in <s:Header>...</s:Header>; unwrap
			// so WS-Addressing and WS-Security share a single SOAP <s:Header>.
			inner := strings.TrimPrefix(wsse, "<s:Header>")
			inner = strings.TrimSuffix(inner, "</s:Header>")
			hdrBuf.WriteString(inner)
			hasHeader = true
		}

		headerXML := ""
		if hasHeader {
			headerXML = "<s:Header>" + hdrBuf.String() + "</s:Header>"
		}
		envelope := soapEventEnvelopePrefix + headerXML + "<s:Body>" + bodyXML + "</s:Body></s:Envelope>"

		req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, strings.NewReader(envelope))
		if rerr != nil {
			return nil, 0, nil, rerr
		}
		if wsaAction != "" {
			req.Header.Set("Content-Type", fmt.Sprintf(`application/soap+xml; charset=utf-8; action="%s"`, wsaAction))
		} else {
			req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")
		}
		if httpAuthHeader != "" {
			req.Header.Set("Authorization", httpAuthHeader)
		} else if useBasic {
			req.SetBasicAuth(c.username, c.secret)
		}

		resp, derr := httpClient.Do(req)
		if derr != nil {
			return nil, 0, nil, fmt.Errorf("onvif POST %s: %w", reqPath, derr)
		}
		defer resp.Body.Close()
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if rerr != nil {
			return nil, resp.StatusCode, nil, rerr
		}
		return data, resp.StatusCode, resp.Header.Values("WWW-Authenticate"), nil
	}

	var cachedAuth string
	if requireAuth && (c.username != "" || c.secret != "") {
		cachedAuth = c.nextCachedDigestAuth(http.MethodPost, reqPath)
	}

	data, status, waHeaders, err := sendOnce(cachedAuth, false, requireAuth)
	if err != nil {
		return nil, err
	}

	// Retry on HTTP 401 with RFC 2617/7616 Digest or Basic fallback while
	// keeping a fresh WS-UsernameToken header for dual-auth devices.
	if status == http.StatusUnauthorized && requireAuth && (c.username != "" || c.secret != "") {
		retried := false
		for _, wa := range waHeaders {
			chal, perr := parseDigestChallenge(wa)
			if perr != nil {
				continue
			}
			cnonce, rerr := randomHex(8)
			if rerr != nil {
				return nil, rerr
			}
			c.cacheDigestChallenge(chal)
			authVal := buildDigestAuth(chal, http.MethodPost, reqPath, c.username, c.secret, cnonce, "00000001")
			data, status, _, err = sendOnce(authVal, false, true)
			if err != nil {
				return nil, err
			}
			retried = true
			break
		}
		if status == http.StatusUnauthorized && !retried {
			c.clearDigestChallenge()
			data, status, _, err = sendOnce("", true, true)
			if err != nil {
				return nil, err
			}
		} else if status == http.StatusUnauthorized && retried {
			c.clearDigestChallenge()
			for _, wa := range waHeaders {
				if strings.Contains(strings.ToLower(wa), "basic") {
					data, status, _, err = sendOnce("", true, true)
					if err != nil {
						return nil, err
					}
					break
				}
			}
		}
	}

	// Parse SOAP Fault before inspecting HTTP status so subcodes are preserved.
	if sub, reason, isFault := parseSOAPFault(data); isFault {
		if requireAuth && isAuthFault(sub, reason) && !isLockoutText(sub+" "+reason) && !c.hasClockOffsetSynced() {
			if _, serr := c.SyncClock(ctx); serr == nil {
				data2, status2, _, err2 := sendOnce(c.nextCachedDigestAuth(http.MethodPost, reqPath), false, true)
				if err2 == nil {
					if sub2, reason2, isFault2 := parseSOAPFault(data2); !isFault2 && status2 == http.StatusOK {
						c.markAuthSucceeded()
						return data2, nil
					} else if isFault2 {
						return nil, c.classifySOAPFault(reqPath, status2, sub2, reason2, string(data2), privilegedOp)
					}
					data, status = data2, status2
				}
			}
		}
		return nil, c.classifySOAPFault(reqPath, status, sub, reason, string(data), privilegedOp)
	}

	if status == http.StatusUnauthorized {
		if isLockoutText(string(data)) {
			return nil, fmt.Errorf("%w: HTTP 401 on %s", ErrAccountLocked, reqPath)
		}
		return nil, fmt.Errorf("%w: HTTP 401 on %s", ErrAuthFailed, reqPath)
	}
	if status == http.StatusForbidden {
		c.mu.Lock()
		alreadyAuthed := c.authSucceeded
		c.mu.Unlock()
		if alreadyAuthed || privilegedOp {
			return nil, fmt.Errorf("%w: HTTP 403 on %s", ErrAuthorityDenied, reqPath)
		}
		return nil, fmt.Errorf("%w: HTTP 403 on %s", ErrAuthFailed, reqPath)
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented {
		return nil, fmt.Errorf("%w: %w", ErrUnsupported, &SOAPError{
			Path:       reqPath,
			StatusCode: status,
			Body:       strings.TrimSpace(string(data)),
		})
	}
	if status != http.StatusOK {
		return nil, &SOAPError{
			Path:       reqPath,
			StatusCode: status,
			Body:       strings.TrimSpace(string(data)),
		}
	}

	if requireAuth {
		c.markAuthSucceeded()
	}
	return data, nil
}

func (c *Client) httpClientForTimeout(minTimeout time.Duration) *http.Client {
	hc := c.getHTTPClient()
	if minTimeout <= 0 {
		return hc
	}
	if hc == nil {
		return &http.Client{Timeout: minTimeout}
	}
	if hc.Timeout == 0 || hc.Timeout >= minTimeout {
		return hc
	}
	cp := *hc
	cp.Timeout = minTimeout
	return &cp
}

func parseSubscriptionResponse(data []byte) (subRef string, curTime, termTime time.Time, err error) {
	type subResp struct {
		SubscriptionReference struct {
			Address string `xml:"Address"`
		} `xml:"SubscriptionReference"`
		CurrentTime     string `xml:"CurrentTime"`
		TerminationTime string `xml:"TerminationTime"`
	}
	var env struct {
		Body struct {
			PullPoint *subResp `xml:"CreatePullPointSubscriptionResponse"`
			Subscribe *subResp `xml:"SubscribeResponse"`
		} `xml:"Body"`
	}
	if uerr := xml.Unmarshal(data, &env); uerr != nil {
		return "", time.Time{}, time.Time{}, fmt.Errorf("onvif subscription response decode: %w", uerr)
	}
	r := env.Body.PullPoint
	if r == nil {
		r = env.Body.Subscribe
	}
	if r == nil {
		return "", time.Time{}, time.Time{}, fmt.Errorf("onvif subscription response missing payload")
	}
	subRef = strings.TrimSpace(r.SubscriptionReference.Address)
	if t, terr := parseEventTimestamp(r.CurrentTime); terr == nil {
		curTime = t.UTC()
	}
	if t, terr := parseEventTimestamp(r.TerminationTime); terr == nil {
		termTime = t.UTC()
	}
	return subRef, curTime, termTime, nil
}

func isDeadSubscriptionTime(curTime, termTime time.Time) bool {
	if !termTime.IsZero() && termTime.Year() <= 1971 {
		return true
	}
	if termTime.IsZero() && !curTime.IsZero() && curTime.Year() <= 1971 {
		return true
	}
	return false
}

func computeSubscriptionWindow(curTime, termTime time.Time, clockOffset, fallback time.Duration) time.Duration {
	if !curTime.IsZero() && !termTime.IsZero() && termTime.After(curTime) {
		return termTime.Sub(curTime)
	}
	if !termTime.IsZero() {
		estNow := time.Now().UTC().Add(clockOffset)
		if d := termTime.Sub(estNow); d > 0 {
			return d
		}
	}
	if fallback > 0 {
		return fallback
	}
	return defaultEventTermDuration
}

// computeNextRenewAt schedules wsnt:Renew strictly before half the termination
// window expires (accounting for one PullMessages long-poll interval).
func computeNextRenewAt(now time.Time, window, pullTimeout time.Duration) time.Time {
	if window <= 0 {
		window = defaultEventTermDuration
	}
	half := window / 2
	lead := pullTimeout
	if lead > half/2 {
		lead = half / 2
	}
	delay := half - lead
	if delay < 20*time.Millisecond {
		delay = half / 2
	}
	if delay <= 0 {
		delay = 20 * time.Millisecond
	}
	return now.Add(delay)
}

func parseEventTimestamp(raw string) (time.Time, error) {
	if t, err := parseONVIFTimestamp(raw); err == nil {
		return t, nil
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, fmt.Errorf("empty timestamp")
	}
	for _, layout := range []string{
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05Z0700",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q", raw)
}

// ParseNotificationMessages parses ONVIF event notification messages from
// EITHER a tev:PullMessagesResponse SOAP payload OR an inbound wsnt:Notify
// SOAP push payload. False baselines marked PropertyOperation="Initialized"
// are automatically filtered so initial subscription handshakes do not emit
// spurious "end" events.
func ParseNotificationMessages(soapBody []byte) ([]NotificationEvent, error) {
	events, _, _, err := parsePullMessagesEnvelope(soapBody)
	return events, err
}

type eventSimpleItemXML struct {
	Name  string `xml:"Name,attr"`
	Value string `xml:"Value,attr"`
}

func parsePullMessagesEnvelope(soapBody []byte) ([]NotificationEvent, time.Time, time.Time, error) {
	if len(bytes.TrimSpace(soapBody)) == 0 {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("onvif notification decode: empty payload")
	}
	if sub, reason, isFault := parseSOAPFault(soapBody); isFault {
		return nil, time.Time{}, time.Time{}, &SOAPError{
			Subcode: sub,
			Reason:  reason,
			Body:    strings.TrimSpace(string(soapBody)),
		}
	}

	type itemBagXML struct {
		SimpleItems []eventSimpleItemXML `xml:"SimpleItem"`
	}
	type innerMessageXML struct {
		UtcTime           string     `xml:"UtcTime,attr"`
		PropertyOperation string     `xml:"PropertyOperation,attr"`
		Source            itemBagXML `xml:"Source"`
		Key               itemBagXML `xml:"Key"`
		Data              itemBagXML `xml:"Data"`
	}
	type notificationMessageXML struct {
		Topic   string `xml:"Topic"`
		Message struct {
			Inner             innerMessageXML `xml:"Message"`
			UtcTime           string          `xml:"UtcTime,attr"`
			PropertyOperation string          `xml:"PropertyOperation,attr"`
			Source            itemBagXML      `xml:"Source"`
			Key               itemBagXML      `xml:"Key"`
			Data              itemBagXML      `xml:"Data"`
		} `xml:"Message"`
	}

	dec := xml.NewDecoder(bytes.NewReader(soapBody))
	var (
		sawRoot bool
		curTime time.Time
		term    time.Time
		rawMsgs []notificationMessageXML
	)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, time.Time{}, time.Time{}, fmt.Errorf("onvif notification decode: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		sawRoot = true
		switch se.Name.Local {
		case "CurrentTime":
			var s string
			if derr := dec.DecodeElement(&s, &se); derr != nil {
				return nil, time.Time{}, time.Time{}, fmt.Errorf("onvif CurrentTime decode: %w", derr)
			}
			if t, terr := parseEventTimestamp(s); terr == nil {
				curTime = t.UTC()
			}
		case "TerminationTime":
			var s string
			if derr := dec.DecodeElement(&s, &se); derr != nil {
				return nil, time.Time{}, time.Time{}, fmt.Errorf("onvif TerminationTime decode: %w", derr)
			}
			if t, terr := parseEventTimestamp(s); terr == nil {
				term = t.UTC()
			}
		case "NotificationMessage":
			var nm notificationMessageXML
			if derr := dec.DecodeElement(&nm, &se); derr != nil {
				return nil, time.Time{}, time.Time{}, fmt.Errorf("onvif NotificationMessage decode: %w", derr)
			}
			rawMsgs = append(rawMsgs, nm)
		}
	}
	if !sawRoot {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("onvif notification decode: no XML root element")
	}

	if len(rawMsgs) == 0 {
		return nil, curTime, term, nil
	}

	out := make([]NotificationEvent, 0, len(rawMsgs))
	for _, nm := range rawMsgs {
		msg := nm.Message.Inner
		if msg.UtcTime == "" && msg.PropertyOperation == "" &&
			len(msg.Source.SimpleItems) == 0 && len(msg.Data.SimpleItems) == 0 && len(msg.Key.SimpleItems) == 0 {
			msg = innerMessageXML{
				UtcTime:           nm.Message.UtcTime,
				PropertyOperation: nm.Message.PropertyOperation,
				Source:            nm.Message.Source,
				Key:               nm.Message.Key,
				Data:              nm.Message.Data,
			}
		}

		// Extract best Source SimpleItem & channel hint.
		srcItems := msg.Source.SimpleItems
		if len(srcItems) == 0 {
			srcItems = msg.Key.SimpleItems
		}
		srcName, srcVal, chHint := extractEventSource(srcItems)

		// Extract primary Data SimpleItem and determine boolean state.
		dataName, dataVal, boolVal, hasBool := extractEventData(msg.Data.SimpleItems)

		propOp := strings.TrimSpace(msg.PropertyOperation)
		state := ""
		if hasBool {
			if boolVal {
				state = "start"
			} else {
				// Suppress PropertyOperation="Initialized" false baselines so
				// connecting to a camera never spams fake "end" events.
				if strings.EqualFold(propOp, "Initialized") {
					continue
				}
				state = "end"
			}
		} else {
			if strings.EqualFold(propOp, "Initialized") {
				// Empty or non-boolean Initialized baseline without an active
				// truthy flag is also ignored.
				continue
			}
			if strings.EqualFold(propOp, "Deleted") {
				state = "end"
			} else {
				state = "pulse"
			}
		}

		rawTopic := strings.TrimSpace(nm.Topic)
		topic, canonical := NormalizeEventTopic(rawTopic)
		if canonical == "" || canonical == "unknown" {
			if fallback := canonicalFromDataName(dataName); fallback != "" {
				canonical = fallback
			}
		}

		var evTime time.Time
		if t, terr := parseEventTimestamp(msg.UtcTime); terr == nil {
			evTime = t.UTC()
		} else if !curTime.IsZero() && curTime.Year() > 1971 {
			evTime = curTime
		}

		out = append(out, NotificationEvent{
			Topic:         topic,
			CanonicalType: canonical,
			State:         state,
			ChannelHint:   chHint,
			SourceName:    srcName,
			SourceValue:   srcVal,
			DataName:      dataName,
			DataValue:     dataVal,
			Time:          evTime,
			RawTopic:      rawTopic,
		})
	}
	return out, curTime, term, nil
}

func extractEventSource(items []eventSimpleItemXML) (name, value string, channelHint int) {
	type kv struct {
		n string
		v string
	}
	if len(items) == 0 {
		return "", "", 0
	}
	list := make([]kv, 0, len(items))
	for _, it := range items {
		n := strings.TrimSpace(it.Name)
		v := strings.TrimSpace(it.Value)
		if n == "" && v == "" {
			continue
		}
		list = append(list, kv{n: n, v: v})
	}
	if len(list) == 0 {
		return "", "", 0
	}

	// Priority list for selecting the primary source item.
	sourcePriority := []string{
		"videosourceconfigurationtoken",
		"videosourcetoken",
		"videosource",
		"source",
		"sourcetoken",
		"channel",
		"channelid",
		"inputtoken",
		"audiosourceconfigurationtoken",
		"audiosourcetoken",
		"storagetoken",
		"token",
	}
	bestIdx := 0
	bestRank := len(sourcePriority) + 1
	for i, it := range list {
		low := strings.ToLower(it.n)
		for rank, want := range sourcePriority {
			if low == want && rank < bestRank {
				bestRank = rank
				bestIdx = i
				break
			}
		}
	}
	name = list[bestIdx].n
	value = list[bestIdx].v

	// Extract 1-based ChannelHint only from source/channel/input tokens (never
	// from Rule or ObjectId tokens).
	for _, it := range list {
		if !isChannelSourceName(it.n) {
			continue
		}
		if ch := parseChannelHintFromToken(it.v); ch > 0 {
			channelHint = ch
			break
		}
	}
	return name, value, channelHint
}

func isChannelSourceName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	switch low {
	case "videosourceconfigurationtoken", "videosourcetoken", "videosource",
		"source", "sourcetoken", "channel", "channelid", "channeltoken",
		"inputtoken", "audiosourceconfigurationtoken", "audiosourcetoken", "token":
		return true
	default:
		return strings.Contains(low, "videosource") || strings.Contains(low, "channel")
	}
}

func parseChannelHintFromToken(token string) int {
	s := strings.TrimSpace(token)
	if s == "" {
		return 0
	}
	// Find the trailing contiguous run of ASCII digits (e.g. "VideoSource_2" -> 2,
	// "CH16" -> 16, "0003" -> 3). Pure zero tokens ("000", "VideoSource_0")
	// yield 0 (unspecified/default).
	end := len(s)
	start := end
	for start > 0 && s[start-1] >= '0' && s[start-1] <= '9' {
		start--
	}
	if start == end {
		return 0
	}
	n, err := strconv.Atoi(s[start:end])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func extractEventData(items []eventSimpleItemXML) (name, value string, boolVal, hasBool bool) {
	type kv struct {
		n string
		v string
	}
	if len(items) == 0 {
		return "", "", false, false
	}
	list := make([]kv, 0, len(items))
	for _, it := range items {
		n := strings.TrimSpace(it.Name)
		v := strings.TrimSpace(it.Value)
		if n == "" && v == "" {
			continue
		}
		list = append(list, kv{n: n, v: v})
	}
	if len(list) == 0 {
		return "", "", false, false
	}

	// Priority list for canonical ONVIF boolean state items.
	stateNames := []string{
		"ismotion",
		"state",
		"active",
		"value",
		"logicalstate",
		"istamper",
		"isinside",
		"issounddetected",
		"ispeople",
		"ishuman",
		"isperson",
		"isvehicle",
		"alarm",
	}
	for _, want := range stateNames {
		for _, it := range list {
			if strings.ToLower(it.n) == want {
				if b, ok := parseXMLBool(it.v); ok {
					return it.n, it.v, b, true
				}
			}
		}
	}
	// Fallback: any SimpleItem with a boolean value (e.g. OEM IsCrossed="true").
	for _, it := range list {
		if b, ok := parseXMLBool(it.v); ok {
			return it.n, it.v, b, true
		}
	}
	// Non-boolean momentary data (e.g. LineDetector/Crossed ObjectId="42").
	return list[0].n, list[0].v, false, false
}

// NormalizeEventTopic strips XML namespace prefixes (e.g. tns1:, tnshik:,
// tnsaxis:) from rawTopic and maps the ONVIF topic expression to a canonical
// kspcam event type (motion, line_cross, intrusion, tamper, human, vehicle,
// audio, io_alarm, disk_error, videoloss, face, net_error, illegal_access).
func NormalizeEventTopic(rawTopic string) (topic string, canonicalType string) {
	cleaned := strings.TrimSpace(rawTopic)
	cleaned = strings.TrimSuffix(cleaned, "//.")
	cleaned = strings.Trim(cleaned, "/")
	if cleaned == "" {
		return "", "unknown"
	}

	rawParts := strings.Split(cleaned, "/")
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		p = strings.TrimSpace(p)
		if p == "" || p == "." {
			continue
		}
		if colon := strings.IndexByte(p, ':'); colon >= 0 && colon < len(p)-1 {
			p = p[colon+1:]
		}
		parts = append(parts, p)
	}
	topic = strings.Join(parts, "/")
	if topic == "" {
		return "", "unknown"
	}

	low := strings.ToLower(topic)
	tokens := splitTopicTokens(parts)

	switch {
	// Line crossing / tripwire
	case strings.Contains(low, "linedetector"),
		strings.Contains(low, "linecross"),
		strings.Contains(low, "line_cross"),
		strings.Contains(low, "crossline"),
		strings.Contains(low, "crossboundary"),
		strings.Contains(low, "tripwire"):
		return topic, "line_cross"

	// Intrusion / field / perimeter
	case strings.Contains(low, "fielddetector"),
		strings.Contains(low, "objectsinside"),
		strings.Contains(low, "intrusion"),
		strings.Contains(low, "perimeter"),
		strings.Contains(low, "areadetector"),
		strings.Contains(low, "regiondetection"):
		return topic, "intrusion"

	// Region entrance / exit (OEM tnshik / smart rules)
	case strings.Contains(low, "regionentrance"),
		strings.Contains(low, "regionenter"),
		strings.Contains(low, "enterarea"):
		return topic, "region_enter"
	case strings.Contains(low, "regionexiting"),
		strings.Contains(low, "regionexit"),
		strings.Contains(low, "leavearea"):
		return topic, "region_exit"

	// Human / people / person detection
	case strings.Contains(low, "peopledetector"),
		strings.Contains(low, "persondetector"),
		strings.Contains(low, "humandetect"),
		hasTopicToken(tokens, "people", "human", "person", "pedestrian"):
		return topic, "human"

	// Vehicle / car detection (token-safe so SDCard/Discard never match "car")
	case strings.Contains(low, "vehicledetector"),
		strings.Contains(low, "cardetector"),
		strings.Contains(low, "vehicle"),
		hasTopicToken(tokens, "car", "cars", "vehicle", "vehicles"):
		return topic, "vehicle"

	// Tamper / shelter / blind / scene change
	case strings.Contains(low, "tamper"),
		strings.Contains(low, "shelter"),
		strings.Contains(low, "videoblind"),
		strings.Contains(low, "globalscenechange"),
		strings.Contains(low, "scenechange"),
		strings.Contains(low, "defocus"),
		strings.Contains(low, "imagetooblurry"),
		strings.Contains(low, "imagetoodark"),
		strings.Contains(low, "imagetoobright"):
		return topic, "tamper"

	// Video signal loss
	case strings.Contains(low, "signalloss"),
		strings.Contains(low, "videoloss"),
		strings.Contains(low, "video_loss"),
		strings.Contains(low, "signal_loss"):
		return topic, "videoloss"

	// Audio analytics / sound detection
	case strings.Contains(low, "audioanalytics"),
		strings.Contains(low, "audioexception"),
		strings.Contains(low, "audiosource"),
		strings.Contains(low, "sound"),
		strings.Contains(low, "babycry"),
		strings.Contains(low, "scream"),
		hasTopicToken(tokens, "audio"):
		return topic, "audio"

	// Digital input / IO alarm
	case strings.Contains(low, "digitalinput"),
		strings.Contains(low, "alarmin"),
		strings.Contains(low, "alarm_in"),
		strings.Contains(low, "io_alarm"),
		strings.Contains(low, "device/trigger"):
		return topic, "io_alarm"

	// Storage / disk errors
	case strings.Contains(low, "storagefailure"),
		strings.Contains(low, "storage"),
		strings.Contains(low, "disk"),
		strings.Contains(low, "hdd"),
		strings.Contains(low, "sdcard"),
		strings.Contains(low, "sd_card"):
		return topic, "disk_error"

	// Face detection (token-safe so NetworkInterface never matches "face")
	case strings.Contains(low, "facedetect"),
		strings.Contains(low, "facecapture"),
		hasTopicToken(tokens, "face", "faces"):
		return topic, "face"

	// Illegal access / login failures
	case strings.Contains(low, "illegalaccess"),
		strings.Contains(low, "illaccess"),
		strings.Contains(low, "loginfail"),
		strings.Contains(low, "authfail"):
		return topic, "illegal_access"

	// Network errors
	case strings.Contains(low, "networkloss"),
		strings.Contains(low, "networkbroken"),
		strings.Contains(low, "netabort"),
		strings.Contains(low, "nicbroken"),
		strings.Contains(low, "ipconflict"),
		strings.Contains(low, "neterror"),
		strings.Contains(low, "linkdown"):
		return topic, "net_error"

	// Motion detection (CellMotionDetector/Motion, VideoSource/MotionAlarm, VMD)
	case strings.Contains(low, "cellmotiondetector"),
		strings.Contains(low, "motionalarm"),
		strings.Contains(low, "motion"),
		hasTopicToken(tokens, "vmd"):
		return topic, "motion"
	}

	// Fallback: sanitized lowercase last path segment.
	last := strings.ToLower(parts[len(parts)-1])
	var slug strings.Builder
	for _, r := range last {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			slug.WriteRune(r)
		} else if slug.Len() > 0 {
			slug.WriteByte('_')
		}
	}
	res := strings.Trim(slug.String(), "_")
	if res == "" {
		return topic, "unknown"
	}
	return topic, res
}

func canonicalFromDataName(dataName string) string {
	switch strings.ToLower(strings.TrimSpace(dataName)) {
	case "ismotion":
		return "motion"
	case "istamper":
		return "tamper"
	case "isinside":
		return "intrusion"
	case "issounddetected":
		return "audio"
	case "ispeople", "ishuman", "isperson":
		return "human"
	case "isvehicle":
		return "vehicle"
	default:
		return ""
	}
}

// splitTopicTokens splits ONVIF topic path segments on camelCase boundaries,
// underscores, hyphens, and spaces into lowercase words for false-positive-free
// keyword matching (e.g. "SDCardFailure" -> ["sd", "card", "failure"],
// "CarDetector" -> ["car", "detector"], "NetworkInterface" -> ["network", "interface"]).
func splitTopicTokens(parts []string) []string {
	var out []string
	for _, seg := range parts {
		var cur strings.Builder
		runes := []rune(seg)
		flush := func() {
			if cur.Len() > 0 {
				out = append(out, strings.ToLower(cur.String()))
				cur.Reset()
			}
		}
		for i, r := range runes {
			if r == '_' || r == '-' || r == ' ' || r == '.' {
				flush()
				continue
			}
			if i > 0 && isUpperASCII(r) {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && isLowerASCII(runes[i+1])
				if isLowerASCII(prev) || isDigitASCII(prev) || (isUpperASCII(prev) && nextLower) {
					flush()
				}
			}
			cur.WriteRune(r)
		}
		flush()
	}
	return out
}

func hasTopicToken(tokens []string, targets ...string) bool {
	for _, tok := range tokens {
		for _, want := range targets {
			if tok == want {
				return true
			}
		}
	}
	return false
}

func isUpperASCII(r rune) bool { return r >= 'A' && r <= 'Z' }
func isLowerASCII(r rune) bool { return r >= 'a' && r <= 'z' }
func isDigitASCII(r rune) bool { return r >= '0' && r <= '9' }
