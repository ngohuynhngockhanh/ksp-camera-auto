package isapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrAlertStreamUnsupported is returned when SubscribeAlertStream is called on
// a Client whose Transport is not HTTP(S) (for example, a Port 8000 SDK
// short-link transport).
var ErrAlertStreamUnsupported = errors.New("isapi: alertStream requires HTTP transport")

// AlertEvent represents one Hikvision/EZVIZ ISAPI EventNotificationAlert
// received from /ISAPI/Event/notification/alertStream or an inbound
// HttpHostNotification webhook.
type AlertEvent struct {
	EventType        string    `json:"eventType"`
	EventState       string    `json:"eventState"`
	EventDescription string    `json:"eventDescription,omitempty"`
	ChannelID        int       `json:"channelID"`
	ActivePostCount  int       `json:"activePostCount"`
	DateTime         time.Time `json:"dateTime"`
	SnapshotJPEG     []byte    `json:"-"`
	RawXML           string    `json:"rawXml,omitempty"`
}

const (
	maxAlertPartBytes   = 4 << 20 // 4 MiB cap per multipart section (XML or JPEG)
	maxAlertErrorBytes  = 64 << 10
	defaultAlertPath    = "/ISAPI/Event/notification/alertStream"
	defaultHTTPHostPath = "/ISAPI/Event/notification/httpHosts"
)

// alertJPEGCoalesceWindow bounds how long SubscribeAlertStream waits after an
// <EventNotificationAlert> XML part to attach an immediately following
// image/jpeg part before emitting the event. Overridable in tests.
var alertJPEGCoalesceWindow = 100 * time.Millisecond

// ParseAlertXML parses a Hikvision/EZVIZ <EventNotificationAlert> XML payload.
// Exported for reuse by both SubscribeAlertStream and inbound webhook handlers.
func ParseAlertXML(data []byte) (AlertEvent, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return AlertEvent{}, errors.New("isapi: empty EventNotificationAlert XML")
	}

	var doc struct {
		XMLName          xml.Name `xml:"EventNotificationAlert"`
		ChannelID        string   `xml:"channelID"`
		DynChannelID     string   `xml:"dynChannelID"`
		DateTime         string   `xml:"dateTime"`
		ActivePostCount  string   `xml:"activePostCount"`
		EventType        string   `xml:"eventType"`
		EventState       string   `xml:"eventState"`
		EventDescription string   `xml:"eventDescription"`
	}
	if err := xml.Unmarshal(trimmed, &doc); err != nil {
		return AlertEvent{}, fmt.Errorf("isapi: decode EventNotificationAlert: %w", err)
	}
	if !strings.EqualFold(doc.XMLName.Local, "EventNotificationAlert") {
		return AlertEvent{}, fmt.Errorf("isapi: unexpected root XML element %q", doc.XMLName.Local)
	}

	evType := strings.TrimSpace(doc.EventType)
	if evType == "" {
		return AlertEvent{}, errors.New("isapi: EventNotificationAlert missing eventType")
	}

	chID := 0
	if n, err := strconv.Atoi(strings.TrimSpace(doc.ChannelID)); err == nil && n > 0 {
		chID = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(doc.DynChannelID)); err == nil && n > 0 && chID == 0 {
		chID = n
	}

	postCount := 0
	if n, err := strconv.Atoi(strings.TrimSpace(doc.ActivePostCount)); err == nil && n >= 0 {
		postCount = n
	}

	dt := parseISAPIAlertTime(doc.DateTime)
	return AlertEvent{
		EventType:        evType,
		EventState:       strings.TrimSpace(doc.EventState),
		EventDescription: strings.TrimSpace(doc.EventDescription),
		ChannelID:        chID,
		ActivePostCount:  postCount,
		DateTime:         dt,
		RawXML:           string(trimmed),
	}, nil
}

func parseISAPIAlertTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05-07:00",
		"2006-01-02T15:04:05+07:00",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// isAlertKeepalive reports whether ev is a Hikvision videoloss keepalive
// heartbeat (EventType=="videoloss", EventState=="inactive", ActivePostCount==0).
// Non-videoloss inactive events (e.g. VMD clear edges) are NOT dropped.
func isAlertKeepalive(ev AlertEvent) bool {
	return strings.EqualFold(ev.EventType, "videoloss") &&
		strings.EqualFold(ev.EventState, "inactive") &&
		ev.ActivePostCount == 0
}

type alertStreamPart struct {
	contentType string
	body        []byte
	err         error
}

type alertReadyKey struct{}

// WithAlertReady attaches an optional callback invoked by SubscribeAlertStream
// only after the HTTP 2xx /ISAPI/Event/notification/alertStream response starts.
func WithAlertReady(ctx context.Context, fn func()) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, alertReadyKey{}, fn)
}

func fireAlertReady(ctx context.Context) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(alertReadyKey{}).(func()); ok && fn != nil {
		fn()
	}
}

// SubscribeAlertStream opens a long-lived HTTP Digest-authenticated stream to
// GET /ISAPI/Event/notification/alertStream, parses multipart/mixed and
// multipart/x-mixed-replace <EventNotificationAlert> XML parts along with any
// immediately attached image/jpeg snapshot parts, drops videoloss/inactive
// heartbeats (ActivePostCount==0), and invokes emit for each real alert.
func (c *Client) SubscribeAlertStream(ctx context.Context, emit func(AlertEvent)) error {
	if c == nil || c.rt == nil {
		return ErrAlertStreamUnsupported
	}
	ht, ok := c.rt.(*httpTransport)
	if !ok {
		return ErrAlertStreamUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	resp, err := ht.rawRequest(ctx, http.MethodGet, defaultAlertPath, nil)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxAlertErrorBytes))
		return &HTTPStatusError{
			Method:     http.MethodGet,
			Path:       defaultAlertPath,
			StatusCode: resp.StatusCode,
			Detail:     truncate(data, 300),
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxAlertErrorBytes))
		if statusErr := checkResponseStatus(data); statusErr != nil {
			return &HTTPStatusError{
				Method:     http.MethodGet,
				Path:       defaultAlertPath,
				StatusCode: resp.StatusCode,
				Err:        statusErr,
			}
		}
		return &HTTPStatusError{
			Method:     http.MethodGet,
			Path:       defaultAlertPath,
			StatusCode: resp.StatusCode,
			Detail:     truncate(data, 300),
		}
	}

	br := bufio.NewReaderSize(resp.Body, 32*1024)
	boundary := resolveMultipartBoundary(resp.Header.Get("Content-Type"), br)
	fireAlertReady(ctx)

	partCh := make(chan alertStreamPart, 4)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer close(partCh)
		mr := multipart.NewReader(br, boundary)
		for {
			part, perr := mr.NextPart()
			if perr != nil {
				partCh <- alertStreamPart{err: perr}
				return
			}
			ct := part.Header.Get("Content-Type")
			data, rerr := readAlertPartBody(part)
			if rerr != nil {
				partCh <- alertStreamPart{err: rerr}
				return
			}
			if len(data) > maxAlertPartBytes {
				// Skip oversized corrupt part rather than exhausting RAM on 1GB edge boxes.
				continue
			}
			select {
			case partCh <- alertStreamPart{contentType: ct, body: data}:
			case <-ctx.Done():
				return
			}
		}
	}()

	stopCancel := context.AfterFunc(ctx, func() {
		_ = resp.Body.Close()
	})
	defer func() {
		stopCancel()
		_ = resp.Body.Close()
		<-readerDone
	}()

	var (
		pending *AlertEvent
		timer   *time.Timer
		timerCh <-chan time.Time
	)
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerCh = nil
		}
	}
	flushPending := func() {
		stopTimer()
		if pending != nil {
			ev := *pending
			pending = nil
			if emit != nil {
				emit(ev)
			}
		}
	}

	coalesceWindow := alertJPEGCoalesceWindow
	if coalesceWindow <= 0 {
		coalesceWindow = 100 * time.Millisecond
	}

	for {
		select {
		case <-ctx.Done():
			stopTimer()
			return ctx.Err()

		case <-timerCh:
			flushPending()

		case item, ok := <-partCh:
			if !ok {
				flushPending()
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return io.EOF
			}
			if item.err != nil {
				flushPending()
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("isapi alertStream read: %w", item.err)
			}

			mediaType := strings.ToLower(strings.TrimSpace(item.contentType))
			if semi := strings.IndexByte(mediaType, ';'); semi >= 0 {
				mediaType = strings.TrimSpace(mediaType[:semi])
			}

			switch {
			case strings.HasPrefix(mediaType, "image/"),
				mediaType == "" && isJPEGBytes(item.body):
				if pending != nil {
					pending.SnapshotJPEG = item.body
					flushPending()
				}

			case mediaType == "" || strings.Contains(mediaType, "xml") || bytes.Contains(item.body, []byte("EventNotificationAlert")):
				ev, perr := ParseAlertXML(item.body)
				if perr != nil {
					continue
				}
				flushPending()
				if isAlertKeepalive(ev) {
					continue
				}
				evCopy := ev
				pending = &evCopy
				timer = time.NewTimer(coalesceWindow)
				timerCh = timer.C
			}
		}
	}
}

func isJPEGBytes(b []byte) bool {
	return len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF
}

// readAlertPartBody reads one multipart section body. When Content-Length is
// present (standard on Hikvision alertStream), it reads exactly Content-Length
// bytes so delivery does not stall waiting for the next "--boundary" marker.
func readAlertPartBody(part *multipart.Part) ([]byte, error) {
	if clStr := strings.TrimSpace(part.Header.Get("Content-Length")); clStr != "" {
		if cl, err := strconv.Atoi(clStr); err == nil && cl >= 0 {
			if cl > maxAlertPartBytes {
				return make([]byte, maxAlertPartBytes+1), nil
			}
			buf := make([]byte, cl)
			if cl > 0 {
				if _, err := io.ReadFull(part, buf); err != nil {
					return nil, err
				}
			}
			return buf, nil
		}
	}
	return io.ReadAll(io.LimitReader(part, maxAlertPartBytes+1))
}

// resolveMultipartBoundary extracts the boundary parameter from Content-Type
// and compensates for Hikvision firmwares that include a leading "--" inside
// the header parameter (e.g. `boundary=--boundary` while framing with `--boundary`).
func resolveMultipartBoundary(contentType string, br *bufio.Reader) string {
	boundary := "boundary"
	if contentType != "" {
		if _, params, err := mime.ParseMediaType(contentType); err == nil {
			if b := strings.TrimSpace(params["boundary"]); b != "" {
				boundary = b
			}
		} else {
			// Tolerate non-RFC header formatting such as unquoted special chars.
			for _, seg := range strings.Split(contentType, ";") {
				kv := strings.SplitN(strings.TrimSpace(seg), "=", 2)
				if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "boundary") {
					if b := strings.Trim(strings.TrimSpace(kv[1]), `"`); b != "" {
						boundary = b
					}
				}
			}
		}
	}

	// Peek up to 256 bytes without blocking if already buffered, or peek first line
	// when boundary starts with "--" so we match exact wire framing.
	if strings.HasPrefix(boundary, "--") {
		if peeked, err := br.Peek(min(len(boundary)+6, 128)); err == nil || len(peeked) > 0 {
			line := strings.TrimLeft(string(peeked), "\r\n")
			if strings.HasPrefix(line, boundary) && !strings.HasPrefix(line, "--"+boundary) {
				boundary = strings.TrimPrefix(boundary, "--")
			}
		}
	}
	return boundary
}

// ConfigureHttpHost updates /ISAPI/Event/notification/httpHosts via a lossless
// Read-Modify-Write so Hikvision/EZVIZ cameras push alerts to
// <protocol>://<host>:<port><path> while preserving all unrelated XML tags,
// attributes, authentication fields, and firmware extensions.
func (c *Client) ConfigureHttpHost(ctx context.Context, host string, port int, path string, protocol string) error {
	if c == nil || c.rt == nil {
		return errors.New("isapi: ConfigureHttpHost requires initialized client")
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return errors.New("isapi: ConfigureHttpHost host is required")
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("isapi: ConfigureHttpHost invalid port %d (want 1..65535)", port)
	}
	proto := strings.ToUpper(strings.TrimSpace(protocol))
	if proto == "" {
		proto = "HTTP"
	}
	if proto != "HTTP" && proto != "HTTPS" {
		return fmt.Errorf("isapi: ConfigureHttpHost invalid protocol %q (want HTTP or HTTPS)", protocol)
	}
	path = strings.TrimSpace(path)
	if path == "" {
		path = "/api/events/webhook/hikvision"
	} else if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	targetPath := defaultHTTPHostPath
	raw, err := c.do(ctx, http.MethodGet, targetPath, nil)
	if err != nil {
		// Some firmwares expose only the indexed slot /httpHosts/1.
		altPath := defaultHTTPHostPath + "/1"
		rawAlt, altErr := c.do(ctx, http.MethodGet, altPath, nil)
		if altErr != nil {
			return fmt.Errorf("isapi: GET %s: %w", targetPath, err)
		}
		targetPath = altPath
		raw = rawAlt
	}

	updated := mutateHTTPHostXML(raw, host, port, path, proto)
	respBody, err := c.do(ctx, http.MethodPut, targetPath, updated)
	if err != nil {
		// If list PUT failed on a device that returned a list containing id=1,
		// try writing the first <HttpHostNotification> element directly to /httpHosts/<id>.
		if targetPath == defaultHTTPHostPath {
			if singleElem, id := extractFirstHTTPHostElement(updated); len(singleElem) > 0 && id != "" {
				singlePath := defaultHTTPHostPath + "/" + id
				singleDoc := append([]byte(xml.Header), singleElem...)
				if resp2, err2 := c.do(ctx, http.MethodPut, singlePath, singleDoc); err2 == nil {
					if rsErr := checkResponseStatus(resp2); rsErr != nil {
						return fmt.Errorf("isapi: PUT %s: %w", singlePath, rsErr)
					}
					return nil
				}
			}
		}
		return fmt.Errorf("isapi: PUT %s: %w", targetPath, err)
	}
	if len(bytes.TrimSpace(respBody)) > 0 {
		if rsErr := checkResponseStatus(respBody); rsErr != nil {
			return fmt.Errorf("isapi: PUT %s: %w", targetPath, rsErr)
		}
	}
	return nil
}

var httpHostBlockRe = regexp.MustCompile(`(?s)(<HttpHostNotification(?:\s[^>]*)?>)(.*?)(</HttpHostNotification>)`)

func mutateHTTPHostXML(raw []byte, host string, port int, path string, proto string) []byte {
	isIP := net.ParseIP(host) != nil
	addrType := "hostname"
	if isIP {
		addrType = "ipaddress"
	}
	portStr := strconv.Itoa(port)

	loc := httpHostBlockRe.FindSubmatchIndex(raw)
	if loc == nil {
		// No existing <HttpHostNotification> entry in the response; build one cleanly.
		addrTag := fmt.Sprintf("<hostName>%s</hostName>", xmlEscapeSimple(host))
		if isIP {
			addrTag = fmt.Sprintf("<ipAddress>%s</ipAddress>", xmlEscapeSimple(host))
		}
		return []byte(fmt.Sprintf(
			`<?xml version="1.0" encoding="UTF-8"?>`+
				`<HttpHostNotificationList version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">`+
				`<HttpHostNotification version="2.0" xmlns="http://www.hikvision.com/ver20/XMLSchema">`+
				`<id>1</id><url>%s</url><protocolType>%s</protocolType><parameterFormatType>XML</parameterFormatType>`+
				`<addressingFormatType>%s</addressingFormatType>%s<portNo>%s</portNo><httpAuthenticationMethod>none</httpAuthenticationMethod>`+
				`</HttpHostNotification></HttpHostNotificationList>`,
			xmlEscapeSimple(path), proto, addrType, addrTag, portStr,
		))
	}

	openTag := raw[loc[2]:loc[3]]
	inner := append([]byte(nil), raw[loc[4]:loc[5]]...)
	closeTag := raw[loc[6]:loc[7]]

	inner = upsertXMLTag(inner, "url", xmlEscapeSimple(path))
	inner = upsertXMLTag(inner, "protocolType", proto)
	inner = upsertXMLTag(inner, "addressingFormatType", addrType)
	if isIP {
		inner = upsertXMLTag(inner, "ipAddress", xmlEscapeSimple(host))
		inner = removeXMLTag(inner, "hostName")
	} else {
		inner = upsertXMLTag(inner, "hostName", xmlEscapeSimple(host))
		inner = removeXMLTag(inner, "ipAddress")
	}
	inner = upsertXMLTag(inner, "portNo", portStr)
	if hasXMLTag(inner, "enabled") {
		inner = replaceXMLTag(inner, "enabled", "true")
	}

	out := make([]byte, 0, len(raw)+64)
	out = append(out, raw[:loc[0]]...)
	out = append(out, openTag...)
	out = append(out, inner...)
	out = append(out, closeTag...)
	out = append(out, raw[loc[1]:]...)
	return out
}

func extractFirstHTTPHostElement(doc []byte) ([]byte, string) {
	m := httpHostBlockRe.FindSubmatch(doc)
	if len(m) == 0 {
		return nil, ""
	}
	id := strings.TrimSpace(extractXMLString(m[0], "id"))
	return m[0], id
}

func upsertXMLTag(doc []byte, tag, value string) []byte {
	if hasXMLTag(doc, tag) {
		return replaceXMLTag(doc, tag, value)
	}
	// Handle self-closing empty tag like <ipAddress/> or <ipAddress />.
	emptyRe := regexp.MustCompile(`<` + regexp.QuoteMeta(tag) + `\s*/>`)
	if emptyRe.Match(doc) {
		return emptyRe.ReplaceAll(doc, []byte("<"+tag+">"+value+"</"+tag+">"))
	}
	return append(doc, []byte("<"+tag+">"+value+"</"+tag+">")...)
}

func removeXMLTag(doc []byte, tag string) []byte {
	re := regexp.MustCompile(`(?s)<` + regexp.QuoteMeta(tag) + `(?:\s[^>]*)?>.*?</` + regexp.QuoteMeta(tag) + `>|<` + regexp.QuoteMeta(tag) + `\s*/>`)
	return re.ReplaceAll(doc, nil)
}

func xmlEscapeSimple(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
