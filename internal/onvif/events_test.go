package onvif

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type parsedSOAPHeader struct {
	Action string
	To     string
}

func extractWSAddressing(body []byte) parsedSOAPHeader {
	var env struct {
		Header struct {
			Action string `xml:"Action"`
			To     string `xml:"To"`
		} `xml:"Header"`
	}
	_ = xml.Unmarshal(body, &env)
	return parsedSOAPHeader{
		Action: strings.TrimSpace(env.Header.Action),
		To:     strings.TrimSpace(env.Header.To),
	}
}

func formatONVIFSystemDateAndTimeResp(utc time.Time) string {
	utc = utc.UTC()
	return soapOK(fmt.Sprintf(
		`<tds:GetSystemDateAndTimeResponse><tds:SystemDateAndTime>`+
			`<tt:DateTimeType>NTP</tt:DateTimeType><tt:DaylightSavings>false</tt:DaylightSavings>`+
			`<tt:TimeZone><tt:TZ>UTC0</tt:TZ></tt:TimeZone>`+
			`<tt:UTCDateTime>`+
			`<tt:Time><tt:Hour>%d</tt:Hour><tt:Minute>%d</tt:Minute><tt:Second>%d</tt:Second></tt:Time>`+
			`<tt:Date><tt:Year>%d</tt:Year><tt:Month>%d</tt:Month><tt:Day>%d</tt:Day></tt:Date>`+
			`</tt:UTCDateTime>`+
			`</tds:SystemDateAndTime></tds:GetSystemDateAndTimeResponse>`,
		utc.Hour(), utc.Minute(), utc.Second(), utc.Year(), int(utc.Month()), utc.Day(),
	))
}

func TestPullPointWSAddressingAndRewriteXAddr(t *testing.T) {
	// Simulate a NAT-isolated camera whose clock is +90m ahead of host UTC,
	// advertises an internal malformed empty-port XAddr, and returns a raw LAN
	// subscription URI with query params. Also enforces Tiandy's requirement
	// that <wsa:To> + <wsa:Action> be present on PullMessages, and TVT's quirk
	// that GetEventProperties returns ter:InvalidArgVal (and must not be called).
	camOffset := 90 * time.Minute
	rawEventsXAddr := "http://192.168.77.219:/onvif/events"
	rawSubRef := "http://192.168.77.219:80/onvif/events/PullSubManager_99?Idx=0&tok=abc"

	var (
		mu                  sync.Mutex
		syncClockCalls      int
		getEventPropsCalled bool
		createWSA           parsedSOAPHeader
		pullWSA             parsedSOAPHeader
		pullPath            string
		pullQuery           string
		pullTimeout         string
		pullLimit           int
		pullCalls           int
		unsubWSA            parsedSOAPHeader
		unsubCalls          int
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodyStr := string(body)
		camNow := time.Now().UTC().Add(camOffset)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		if strings.Contains(bodyStr, "GetSystemDateAndTime") {
			mu.Lock()
			syncClockCalls++
			mu.Unlock()
			_, _ = io.WriteString(w, formatONVIFSystemDateAndTimeResp(camNow))
			return
		}

		if strings.Contains(bodyStr, "GetEventProperties") {
			mu.Lock()
			getEventPropsCalled = true
			mu.Unlock()
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, soapFault("ter:InvalidArgVal", "GetEventProperties unsupported"))
			return
		}

		if strings.Contains(bodyStr, "GetServices") {
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tds:GetServicesResponse>`+
					`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>http://192.168.77.219/onvif/device_service</tds:XAddr></tds:Service>`+
					`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>%s</tds:XAddr>`+
					`<tds:Capabilities><tev:Capabilities xmlns:tev="%s" WSSubscriptionPolicySupport="true" WSPullPointSupport="true" MaxPullPoints="8" MaxNotificationProducers="32"/></tds:Capabilities>`+
					`</tds:Service>`+
					`</tds:GetServicesResponse>`,
				NSDevice, NSEvents, rawEventsXAddr, NSEvents,
			)))
			return
		}

		// All event subscription operations require valid clock-synced WSSE.
		ok, _, reason := verifyWSSE(body, testFixtureUser, testFixtureCred, camNow, 15*time.Second)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, soapFault("ter:NotAuthorized", "WSSE rejected: "+reason))
			return
		}

		wsa := extractWSAddressing(body)

		switch {
		case strings.Contains(bodyStr, "CreatePullPointSubscription"):
			mu.Lock()
			createWSA = wsa
			mu.Unlock()
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tev:CreatePullPointSubscriptionResponse xmlns:tev="%s" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:wsa="http://www.w3.org/2005/08/addressing">`+
					`<tev:SubscriptionReference><wsa:Address>%s</wsa:Address></tev:SubscriptionReference>`+
					`<wsnt:CurrentTime>%s</wsnt:CurrentTime>`+
					`<wsnt:TerminationTime>%s</wsnt:TerminationTime>`+
					`</tev:CreatePullPointSubscriptionResponse>`,
				NSEvents, xmlEscapeText(rawSubRef),
				camNow.Format(time.RFC3339),
				camNow.Add(120*time.Second).Format(time.RFC3339),
			)))
		case strings.Contains(bodyStr, "PullMessages"):
			// Strictly require Tiandy WS-Addressing headers.
			if wsa.To != rawSubRef || wsa.Action != wsaActionPullMessages {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, soapFault("s:Sender", "missing or mismatched wsa:To / wsa:Action"))
				return
			}
			var pmReq struct {
				Body struct {
					Pull struct {
						Timeout      string `xml:"Timeout"`
						MessageLimit int    `xml:"MessageLimit"`
					} `xml:"PullMessages"`
				} `xml:"Body"`
			}
			_ = xml.Unmarshal(body, &pmReq)

			mu.Lock()
			pullCalls++
			callNum := pullCalls
			pullWSA = wsa
			pullPath = r.URL.Path
			pullQuery = r.URL.RawQuery
			pullTimeout = strings.TrimSpace(pmReq.Body.Pull.Timeout)
			pullLimit = pmReq.Body.Pull.MessageLimit
			mu.Unlock()

			if callNum == 1 {
				// Return one Initialized=false baseline (must be filtered) + one Changed=true motion start.
				_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
					`<tev:PullMessagesResponse xmlns:tev="%s" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:tt="http://www.onvif.org/ver10/schema">`+
						`<tev:CurrentTime>%s</tev:CurrentTime>`+
						`<tev:TerminationTime>%s</tev:TerminationTime>`+
						`<wsnt:NotificationMessage>`+
						`<wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>`+
						`<wsnt:Message><tt:Message UtcTime="2026-12-08T02:00:00Z" PropertyOperation="Initialized">`+
						`<tt:Source><tt:SimpleItem Name="VideoSourceConfigurationToken" Value="VideoSource_1"/></tt:Source>`+
						`<tt:Data><tt:SimpleItem Name="IsMotion" Value="false"/></tt:Data>`+
						`</tt:Message></wsnt:Message>`+
						`</wsnt:NotificationMessage>`+
						`<wsnt:NotificationMessage>`+
						`<wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:VideoSource/MotionAlarm</wsnt:Topic>`+
						`<wsnt:Message><tt:Message UtcTime="2026-12-08T02:00:05Z" PropertyOperation="Changed">`+
						`<tt:Source><tt:SimpleItem Name="Source" Value="VideoSource_3"/></tt:Source>`+
						`<tt:Data><tt:SimpleItem Name="State" Value="true"/></tt:Data>`+
						`</tt:Message></wsnt:Message>`+
						`</wsnt:NotificationMessage>`+
						`</tev:PullMessagesResponse>`,
					NSEvents,
					camNow.Format(time.RFC3339),
					camNow.Add(120*time.Second).Format(time.RFC3339),
				)))
				return
			}
			// Subsequent pull waits for cancellation.
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
				_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
					`<tev:PullMessagesResponse xmlns:tev="%s"><tev:CurrentTime>%s</tev:CurrentTime><tev:TerminationTime>%s</tev:TerminationTime></tev:PullMessagesResponse>`,
					NSEvents, camNow.Format(time.RFC3339), camNow.Add(120*time.Second).Format(time.RFC3339),
				)))
			}
		case strings.Contains(bodyStr, "Unsubscribe"):
			mu.Lock()
			unsubCalls++
			unsubWSA = wsa
			mu.Unlock()
			_, _ = io.WriteString(w, soapOK(`<wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer client.Close()

	caps, err := client.GetEventCapabilities(context.Background())
	if err != nil {
		t.Fatalf("GetEventCapabilities: %v", err)
	}
	wantRewritten := srv.URL + "/onvif/events"
	if caps.EventsXAddr != wantRewritten {
		t.Fatalf("EventsXAddr = %q, want %q", caps.EventsXAddr, wantRewritten)
	}
	if !caps.PullPointSupport || !caps.SubscriptionPolicySupport || caps.MaxPullPoints != 8 || caps.MaxNotificationProducers != 32 {
		t.Fatalf("unexpected caps: %+v", caps)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		evMu   sync.Mutex
		events []NotificationEvent
	)
	err = client.SubscribePullPoint(ctx, func(ev NotificationEvent) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
		cancel()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SubscribePullPoint err = %v, want context.Canceled", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if syncClockCalls == 0 {
		t.Fatalf("expected SyncClock to be called first")
	}
	if getEventPropsCalled {
		t.Fatalf("GetEventProperties must never be called")
	}
	if createWSA.To != rawEventsXAddr || createWSA.Action != wsaActionCreatePullPoint {
		t.Fatalf("CreatePullPointSubscription WSA = %+v, want To=%q Action=%q", createWSA, rawEventsXAddr, wsaActionCreatePullPoint)
	}
	if pullPath != "/onvif/events/PullSubManager_99" || pullQuery != "Idx=0&tok=abc" {
		t.Fatalf("PullMessages transport path/query = %q?%q, want /onvif/events/PullSubManager_99?Idx=0&tok=abc", pullPath, pullQuery)
	}
	if pullWSA.To != rawSubRef || pullWSA.Action != wsaActionPullMessages {
		t.Fatalf("PullMessages WSA = %+v, want To=%q Action=%q", pullWSA, rawSubRef, wsaActionPullMessages)
	}
	if pullTimeout != defaultPullTimeoutISO || pullLimit != defaultPullMessageLimit {
		t.Fatalf("PullMessages args = Timeout:%q Limit:%d, want %q/%d", pullTimeout, pullLimit, defaultPullTimeoutISO, defaultPullMessageLimit)
	}
	if unsubCalls != 1 || unsubWSA.To != rawSubRef || unsubWSA.Action != wsaActionUnsubscribe {
		t.Fatalf("Unsubscribe calls=%d WSA=%+v, want calls=1 To=%q Action=%q", unsubCalls, unsubWSA, rawSubRef, wsaActionUnsubscribe)
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(events) != 1 {
		t.Fatalf("expected 1 event (Initialized=false filtered), got %d: %+v", len(events), events)
	}
	got := events[0]
	if got.CanonicalType != "motion" || got.State != "start" || got.ChannelHint != 3 ||
		got.Topic != "VideoSource/MotionAlarm" || got.RawTopic != "tns1:VideoSource/MotionAlarm" ||
		got.SourceName != "Source" || got.SourceValue != "VideoSource_3" ||
		got.DataName != "State" || got.DataValue != "true" {
		t.Fatalf("unexpected NotificationEvent: %+v", got)
	}
}

func TestPullPointRenewAndGuaranteedUnsubscribeOnCancel(t *testing.T) {
	// Return a short 300ms termination window so wsnt:Renew triggers quickly
	// (<150ms, strictly before half the window expires), then cancel ctx and
	// verify wsnt:Unsubscribe is guaranteed sent on a detached context.
	rawSubRef := "http://10.0.0.99/onvif/Events/Sub_42"
	var (
		mu          sync.Mutex
		renewCalls  int
		renewTerm   string
		renewWSA    parsedSOAPHeader
		unsubCalls  atomic.Int32
		unsubSawTo  string
		unsubSawAct string
		renewedCh   = make(chan struct{}, 4)
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodyStr := string(body)
		now := time.Now().UTC()
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		switch {
		case strings.Contains(bodyStr, "GetSystemDateAndTime"):
			_, _ = io.WriteString(w, formatONVIFSystemDateAndTimeResp(now))
		case strings.Contains(bodyStr, "GetServices"):
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tds:GetServicesResponse>`+
					`<tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>http://10.0.0.99/onvif/Events</tds:XAddr>`+
					`<tds:Capabilities><tev:Capabilities xmlns:tev="%s" WSPullPointSupport="true" MaxPullPoints="4"/></tds:Capabilities>`+
					`</tds:Service>`+
					`</tds:GetServicesResponse>`,
				NSEvents, NSEvents,
			)))
		case strings.Contains(bodyStr, "CreatePullPointSubscription"):
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tev:CreatePullPointSubscriptionResponse xmlns:tev="%s" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:wsa="http://www.w3.org/2005/08/addressing">`+
					`<tev:SubscriptionReference><wsa:Address>%s</wsa:Address></tev:SubscriptionReference>`+
					`<wsnt:CurrentTime>%s</wsnt:CurrentTime>`+
					`<wsnt:TerminationTime>%s</wsnt:TerminationTime>`+
					`</tev:CreatePullPointSubscriptionResponse>`,
				NSEvents, rawSubRef,
				now.Format(time.RFC3339Nano),
				now.Add(300*time.Millisecond).Format(time.RFC3339Nano),
			)))
		case strings.Contains(bodyStr, "PullMessages"):
			select {
			case <-r.Context().Done():
				return
			case <-time.After(40 * time.Millisecond):
			}
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tev:PullMessagesResponse xmlns:tev="%s">`+
					`<tev:CurrentTime>%s</tev:CurrentTime>`+
					`<tev:TerminationTime>%s</tev:TerminationTime>`+
					`</tev:PullMessagesResponse>`,
				NSEvents,
				now.Format(time.RFC3339Nano),
				now.Add(300*time.Millisecond).Format(time.RFC3339Nano),
			)))
		case strings.Contains(bodyStr, "Renew"):
			var req struct {
				Body struct {
					Renew struct {
						TerminationTime string `xml:"TerminationTime"`
					} `xml:"Renew"`
				} `xml:"Body"`
			}
			_ = xml.Unmarshal(body, &req)
			mu.Lock()
			renewCalls++
			renewTerm = strings.TrimSpace(req.Body.Renew.TerminationTime)
			renewWSA = extractWSAddressing(body)
			mu.Unlock()
			select {
			case renewedCh <- struct{}{}:
			default:
			}
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<wsnt:RenewResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2">`+
					`<wsnt:TerminationTime>%s</wsnt:TerminationTime>`+
					`<wsnt:CurrentTime>%s</wsnt:CurrentTime>`+
					`</wsnt:RenewResponse>`,
				now.Add(300*time.Millisecond).Format(time.RFC3339Nano),
				now.Format(time.RFC3339Nano),
			)))
		case strings.Contains(bodyStr, "Unsubscribe"):
			wsa := extractWSAddressing(body)
			mu.Lock()
			unsubSawTo = wsa.To
			unsubSawAct = wsa.Action
			mu.Unlock()
			unsubCalls.Add(1)
			_, _ = io.WriteString(w, soapOK(`<wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- client.SubscribePullPoint(ctx, nil)
	}()

	select {
	case <-renewedCh:
	case err := <-done:
		t.Fatalf("SubscribePullPoint exited before Renew: %v", err)
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for automatic wsnt:Renew")
	}

	// Cancel subscription and verify guaranteed Unsubscribe cleanup.
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("SubscribePullPoint err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("SubscribePullPoint did not exit on cancel")
	}

	mu.Lock()
	defer mu.Unlock()
	if renewCalls < 1 {
		t.Fatalf("expected >= 1 Renew calls, got %d", renewCalls)
	}
	if renewTerm != defaultEventTermTime {
		t.Fatalf("Renew TerminationTime = %q, want %q", renewTerm, defaultEventTermTime)
	}
	if renewWSA.To != rawSubRef || renewWSA.Action != wsaActionRenew {
		t.Fatalf("Renew WSA = %+v, want To=%q Action=%q", renewWSA, rawSubRef, wsaActionRenew)
	}
	if unsubCalls.Load() != 1 || unsubSawTo != rawSubRef || unsubSawAct != wsaActionUnsubscribe {
		t.Fatalf("Unsubscribe calls=%d To=%q Action=%q, want 1 / %q / %q",
			unsubCalls.Load(), unsubSawTo, unsubSawAct, rawSubRef, wsaActionUnsubscribe)
	}
}

func TestPullPointSeetong1970StubUnsupported(t *testing.T) {
	t.Run("caps_explicit_false_and_zero_max", func(t *testing.T) {
		var createCalled atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			s := string(body)
			w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
			switch {
			case strings.Contains(s, "GetSystemDateAndTime"):
				_, _ = io.WriteString(w, formatONVIFSystemDateAndTimeResp(time.Now().UTC()))
			case strings.Contains(s, "GetServices"):
				_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
					`<tds:GetServicesResponse><tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>http://192.168.1.151/onvif/events</tds:XAddr>`+
						`<tds:Capabilities><tev:Capabilities xmlns:tev="%s" WSPullPointSupport="false" MaxPullPoints="0"/></tds:Capabilities>`+
						`</tds:Service></tds:GetServicesResponse>`,
					NSEvents, NSEvents,
				)))
			case strings.Contains(s, "CreatePullPointSubscription"):
				createCalled.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		c, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
		if err != nil {
			t.Fatalf("NewWithBaseURL: %v", err)
		}
		defer c.Close()

		caps, err := c.GetEventCapabilities(context.Background())
		if err != nil {
			t.Fatalf("GetEventCapabilities: %v", err)
		}
		if caps.PullPointSupport || caps.MaxPullPoints != 0 {
			t.Fatalf("expected PullPointSupport=false MaxPullPoints=0, got %+v", caps)
		}

		err = c.SubscribePullPoint(context.Background(), nil)
		if !errors.Is(err, ErrPullPointUnsupported) {
			t.Fatalf("SubscribePullPoint err = %v, want ErrPullPointUnsupported", err)
		}
		if createCalled.Load() != 0 {
			t.Fatalf("CreatePullPointSubscription should not be called when caps advertise unsupported")
		}
	})

	t.Run("create_returns_1970_stub", func(t *testing.T) {
		var pullCalled, unsubCalled atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			s := string(body)
			w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
			switch {
			case strings.Contains(s, "GetSystemDateAndTime"):
				_, _ = io.WriteString(w, formatONVIFSystemDateAndTimeResp(time.Now().UTC()))
			case strings.Contains(s, "GetServices"):
				// Firmware omits Capabilities so client attempts CreatePullPointSubscription.
				_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
					`<tds:GetServicesResponse><tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>http://192.168.1.151/onvif/events</tds:XAddr></tds:Service></tds:GetServicesResponse>`,
					NSEvents,
				)))
			case strings.Contains(s, "GetServiceCapabilities"), strings.Contains(s, "GetCapabilities"):
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, soapFault("ter:ActionNotSupported", "not implemented"))
			case strings.Contains(s, "CreatePullPointSubscription"):
				_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
					`<tev:CreatePullPointSubscriptionResponse xmlns:tev="%s" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:wsa="http://www.w3.org/2005/08/addressing">`+
						`<tev:SubscriptionReference><wsa:Address>http://192.168.1.151/onvif/events/sub0</wsa:Address></tev:SubscriptionReference>`+
						`<wsnt:CurrentTime>1970-01-01T00:00:00Z</wsnt:CurrentTime>`+
						`<wsnt:TerminationTime>1970-01-01T00:00:00Z</wsnt:TerminationTime>`+
						`</tev:CreatePullPointSubscriptionResponse>`,
					NSEvents,
				)))
			case strings.Contains(s, "PullMessages"):
				pullCalled.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			case strings.Contains(s, "Unsubscribe"):
				unsubCalled.Add(1)
				_, _ = io.WriteString(w, soapOK(`<wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/>`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		c, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
		if err != nil {
			t.Fatalf("NewWithBaseURL: %v", err)
		}
		defer c.Close()

		err = c.SubscribePullPoint(context.Background(), nil)
		if !errors.Is(err, ErrPullPointUnsupported) {
			t.Fatalf("SubscribePullPoint err = %v, want ErrPullPointUnsupported", err)
		}
		if pullCalled.Load() != 0 {
			t.Fatalf("PullMessages must not be called for 1970-01-01 stub")
		}
		if unsubCalled.Load() != 1 {
			t.Fatalf("expected best-effort Unsubscribe on 1970 stub, got %d", unsubCalled.Load())
		}
	})

	t.Run("pullmessages_returns_1970_stub", func(t *testing.T) {
		var unsubCalled atomic.Int32
		now := time.Now().UTC()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			s := string(body)
			w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
			switch {
			case strings.Contains(s, "GetSystemDateAndTime"):
				_, _ = io.WriteString(w, formatONVIFSystemDateAndTimeResp(now))
			case strings.Contains(s, "GetServices"):
				_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
					`<tds:GetServicesResponse><tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>http://192.168.1.181/onvif/events</tds:XAddr>`+
						`<tds:Capabilities><tev:Capabilities xmlns:tev="%s" WSPullPointSupport="true" MaxPullPoints="4"/></tds:Capabilities>`+
						`</tds:Service></tds:GetServicesResponse>`,
					NSEvents, NSEvents,
				)))
			case strings.Contains(s, "CreatePullPointSubscription"):
				_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
					`<tev:CreatePullPointSubscriptionResponse xmlns:tev="%s" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:wsa="http://www.w3.org/2005/08/addressing">`+
						`<tev:SubscriptionReference><wsa:Address>http://192.168.1.181/onvif/events/sub0</wsa:Address></tev:SubscriptionReference>`+
						`<wsnt:CurrentTime>%s</wsnt:CurrentTime>`+
						`<wsnt:TerminationTime>%s</wsnt:TerminationTime>`+
						`</tev:CreatePullPointSubscriptionResponse>`,
					NSEvents, now.Format(time.RFC3339), now.Add(120*time.Second).Format(time.RFC3339),
				)))
			case strings.Contains(s, "PullMessages"):
				_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
					`<tev:PullMessagesResponse xmlns:tev="%s"><tev:CurrentTime>1970-01-01T00:00:00Z</tev:CurrentTime><tev:TerminationTime>1970-01-01T00:00:00Z</tev:TerminationTime></tev:PullMessagesResponse>`,
					NSEvents,
				)))
			case strings.Contains(s, "Unsubscribe"):
				unsubCalled.Add(1)
				_, _ = io.WriteString(w, soapOK(`<wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/>`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		c, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
		if err != nil {
			t.Fatalf("NewWithBaseURL: %v", err)
		}
		defer c.Close()

		err = c.SubscribePullPoint(context.Background(), nil)
		if !errors.Is(err, ErrPullPointUnsupported) {
			t.Fatalf("SubscribePullPoint err = %v, want ErrPullPointUnsupported", err)
		}
		if unsubCalled.Load() != 1 {
			t.Fatalf("expected Unsubscribe cleanup on PullMessages 1970 stub, got %d", unsubCalled.Load())
		}
	})
}

func TestPullPointHeroSpeed400FaultAndBaseNotificationFallback(t *testing.T) {
	// Live-verified HeroSpeed gSOAP behavior:
	// - WSSubscriptionPolicySupport="true" WSPullPointSupport="true" MaxPullPoints="8"
	// - CreatePullPointSubscription -> 200 OK
	// - PullMessages -> HTTP 400 SOAP-ENV:Sender
	// - Unsubscribe -> 200 OK
	// - Auto-fallback to wsnt:Subscribe -> 200 OK, wsnt:Renew -> 200 OK, wsnt:Unsubscribe -> 200 OK
	rawPushSubRef := "http://192.168.77.146/onvif/PushSub_7"
	wantConsumer := "http://192.168.77.10:8080/api/events/webhook/onvif?device_id=hero1&token=abc"

	var (
		mu             sync.Mutex
		unsubRefs      []string
		gotConsumerURL string
		gotSubTerm     string
		gotRenewRef    string
	)
	now := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s := string(body)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		switch {
		case strings.Contains(s, "GetSystemDateAndTime"):
			_, _ = io.WriteString(w, formatONVIFSystemDateAndTimeResp(now))
		case strings.Contains(s, "GetServices"):
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tds:GetServicesResponse><tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>http://192.168.77.146/onvif</tds:XAddr>`+
					`<tds:Capabilities><tev:Capabilities xmlns:tev="%s" WSSubscriptionPolicySupport="true" WSPullPointSupport="true" MaxPullPoints="8"/></tds:Capabilities>`+
					`</tds:Service></tds:GetServicesResponse>`,
				NSEvents, NSEvents,
			)))
		case strings.Contains(s, "CreatePullPointSubscription"):
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tev:CreatePullPointSubscriptionResponse xmlns:tev="%s" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:wsa="http://www.w3.org/2005/08/addressing">`+
					`<tev:SubscriptionReference><wsa:Address>http://192.168.77.146/onvif/PullSub_1</wsa:Address></tev:SubscriptionReference>`+
					`<wsnt:CurrentTime>%s</wsnt:CurrentTime>`+
					`<wsnt:TerminationTime>%s</wsnt:TerminationTime>`+
					`</tev:CreatePullPointSubscriptionResponse>`,
				NSEvents, now.Format(time.RFC3339), now.Add(120*time.Second).Format(time.RFC3339),
			)))
		case strings.Contains(s, "PullMessages"):
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
				`<SOAP-ENV:Envelope xmlns:SOAP-ENV="http://www.w3.org/2003/05/soap-envelope">`+
				`<SOAP-ENV:Body><SOAP-ENV:Fault>`+
				`<SOAP-ENV:Code><SOAP-ENV:Value>SOAP-ENV:Sender</SOAP-ENV:Value></SOAP-ENV:Code>`+
				`<SOAP-ENV:Reason><SOAP-ENV:Text xml:lang="en">Method 'tev:PullMessages' not implemented</SOAP-ENV:Text></SOAP-ENV:Reason>`+
				`</SOAP-ENV:Fault></SOAP-ENV:Body></SOAP-ENV:Envelope>`)
		case strings.Contains(s, "<wsnt:Subscribe"):
			var req struct {
				Body struct {
					Sub struct {
						Consumer struct {
							Address string `xml:"Address"`
						} `xml:"ConsumerReference"`
						InitTerm string `xml:"InitialTerminationTime"`
					} `xml:"Subscribe"`
				} `xml:"Body"`
			}
			_ = xml.Unmarshal(body, &req)
			mu.Lock()
			gotConsumerURL = strings.TrimSpace(req.Body.Sub.Consumer.Address)
			gotSubTerm = strings.TrimSpace(req.Body.Sub.InitTerm)
			mu.Unlock()
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<wsnt:SubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:wsa="http://www.w3.org/2005/08/addressing">`+
					`<wsnt:SubscriptionReference><wsa:Address>%s</wsa:Address></wsnt:SubscriptionReference>`+
					`<wsnt:CurrentTime>%s</wsnt:CurrentTime>`+
					`<wsnt:TerminationTime>%s</wsnt:TerminationTime>`+
					`</wsnt:SubscribeResponse>`,
				rawPushSubRef, now.Format(time.RFC3339), now.Add(300*time.Second).Format(time.RFC3339),
			)))
		case strings.Contains(s, "<wsnt:Renew"):
			wsa := extractWSAddressing(body)
			mu.Lock()
			gotRenewRef = wsa.To
			mu.Unlock()
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<wsnt:RenewResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2">`+
					`<wsnt:TerminationTime>%s</wsnt:TerminationTime>`+
					`<wsnt:CurrentTime>%s</wsnt:CurrentTime>`+
					`</wsnt:RenewResponse>`,
				now.Add(600*time.Second).Format(time.RFC3339),
				now.Add(300*time.Second).Format(time.RFC3339),
			)))
		case strings.Contains(s, "<wsnt:Unsubscribe"):
			wsa := extractWSAddressing(body)
			mu.Lock()
			unsubRefs = append(unsubRefs, wsa.To)
			mu.Unlock()
			_, _ = io.WriteString(w, soapOK(`<wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer c.Close()

	caps, err := c.GetEventCapabilities(context.Background())
	if err != nil {
		t.Fatalf("GetEventCapabilities: %v", err)
	}
	if !caps.SubscriptionPolicySupport || !caps.PullPointSupport || caps.MaxPullPoints != 8 {
		t.Fatalf("unexpected HeroSpeed caps: %+v", caps)
	}

	err = c.SubscribePullPoint(context.Background(), nil)
	if !errors.Is(err, ErrPullMessagesFault) {
		t.Fatalf("SubscribePullPoint err = %v, want ErrPullMessagesFault", err)
	}

	// Auto-fallback to WS-BaseNotification push subscription.
	subRef, term, err := c.SubscribeBaseNotification(context.Background(), wantConsumer, "PT300S")
	if err != nil {
		t.Fatalf("SubscribeBaseNotification: %v", err)
	}
	if subRef != rawPushSubRef {
		t.Fatalf("subRef = %q, want %q", subRef, rawPushSubRef)
	}
	if !term.Equal(now.Add(300 * time.Second)) {
		t.Fatalf("termination = %v, want %v", term, now.Add(300*time.Second))
	}

	renewedTerm, err := c.RenewSubscription(context.Background(), subRef, "PT300S")
	if err != nil {
		t.Fatalf("RenewSubscription: %v", err)
	}
	if !renewedTerm.Equal(now.Add(600 * time.Second)) {
		t.Fatalf("renewedTerm = %v, want %v", renewedTerm, now.Add(600*time.Second))
	}

	if err := c.Unsubscribe(context.Background(), subRef); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotConsumerURL != wantConsumer || gotSubTerm != "PT300S" {
		t.Fatalf("Subscribe payload consumer=%q term=%q, want %q / PT300S", gotConsumerURL, gotSubTerm, wantConsumer)
	}
	if gotRenewRef != rawPushSubRef {
		t.Fatalf("Renew wsa:To = %q, want %q", gotRenewRef, rawPushSubRef)
	}
	if len(unsubRefs) != 2 || unsubRefs[0] != "http://192.168.77.146/onvif/PullSub_1" || unsubRefs[1] != rawPushSubRef {
		t.Fatalf("expected 2 Unsubscribes (PullSub_1 + PushSub_7), got %v", unsubRefs)
	}
}

func TestGetEventCapabilitiesLegacyGetCapabilitiesFallback(t *testing.T) {
	// Older ONVIF 1.0 camera where GetServices and tev:GetServiceCapabilities
	// are unsupported, and capabilities live in tds:GetCapabilities <tt:Events>.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s := string(body)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(s, "GetSystemDateAndTime"):
			_, _ = io.WriteString(w, formatONVIFSystemDateAndTimeResp(time.Now().UTC()))
		case strings.Contains(s, "GetServices"):
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, soapFault("ter:ActionNotSupported", "GetServices unsupported"))
		case strings.Contains(s, "GetServiceCapabilities"):
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, soapFault("ter:ActionNotSupported", "GetServiceCapabilities unsupported"))
		case strings.Contains(s, "GetCapabilities"):
			_, _ = io.WriteString(w, soapOK(
				`<tds:GetCapabilitiesResponse><tds:Capabilities xmlns:tt="http://www.onvif.org/ver10/schema">`+
					`<tt:Device><tt:XAddr>http://10.1.2.3/onvif/device_service</tt:XAddr></tt:Device>`+
					`<tt:Events>`+
					`<tt:XAddr>http://10.1.2.3:2020/onvif/service</tt:XAddr>`+
					`<tt:WSSubscriptionPolicySupport>false</tt:WSSubscriptionPolicySupport>`+
					`<tt:WSPullPointSupport>true</tt:WSPullPointSupport>`+
					`<tt:WSPausableSubscriptionManagerInterfaceSupport>false</tt:WSPausableSubscriptionManagerInterfaceSupport>`+
					`</tt:Events>`+
					`</tds:Capabilities></tds:GetCapabilitiesResponse>`,
			))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer c.Close()

	caps, err := c.GetEventCapabilities(context.Background())
	if err != nil {
		t.Fatalf("GetEventCapabilities: %v", err)
	}
	if caps.EventsXAddr != srv.URL+"/onvif/service" {
		t.Fatalf("EventsXAddr = %q, want %q", caps.EventsXAddr, srv.URL+"/onvif/service")
	}
	if !caps.PullPointSupport || caps.SubscriptionPolicySupport || caps.MaxPullPoints != 0 {
		t.Fatalf("unexpected legacy caps: %+v", caps)
	}
}

func TestPullPointLongPollExceedsClientTimeout(t *testing.T) {
	// Ensure PullMessages does not spuriously fail when the camera holds the
	// long-poll longer than Client.timeout (e.g. Client timeout 150ms, poll 250ms).
	now := time.Now().UTC()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s := string(body)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(s, "GetSystemDateAndTime"):
			_, _ = io.WriteString(w, formatONVIFSystemDateAndTimeResp(now))
		case strings.Contains(s, "GetServices"):
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tds:GetServicesResponse><tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>http://10.1.1.1/onvif/events</tds:XAddr>`+
					`<tds:Capabilities><tev:Capabilities xmlns:tev="%s" WSPullPointSupport="true" MaxPullPoints="4"/></tds:Capabilities>`+
					`</tds:Service></tds:GetServicesResponse>`,
				NSEvents, NSEvents,
			)))
		case strings.Contains(s, "CreatePullPointSubscription"):
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tev:CreatePullPointSubscriptionResponse xmlns:tev="%s" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:wsa="http://www.w3.org/2005/08/addressing">`+
					`<tev:SubscriptionReference><wsa:Address>http://10.1.1.1/onvif/events/sub1</wsa:Address></tev:SubscriptionReference>`+
					`<wsnt:CurrentTime>%s</wsnt:CurrentTime>`+
					`<wsnt:TerminationTime>%s</wsnt:TerminationTime>`+
					`</tev:CreatePullPointSubscriptionResponse>`,
				NSEvents, now.Format(time.RFC3339), now.Add(120*time.Second).Format(time.RFC3339),
			)))
		case strings.Contains(s, "PullMessages"):
			time.Sleep(250 * time.Millisecond)
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tev:PullMessagesResponse xmlns:tev="%s" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:tt="http://www.onvif.org/ver10/schema">`+
					`<tev:CurrentTime>%s</tev:CurrentTime><tev:TerminationTime>%s</tev:TerminationTime>`+
					`<wsnt:NotificationMessage>`+
					`<wsnt:Topic>tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>`+
					`<wsnt:Message><tt:Message UtcTime="2026-12-08T02:00:05Z" PropertyOperation="Changed">`+
					`<tt:Source><tt:SimpleItem Name="VideoSourceConfigurationToken" Value="VideoSource_1"/></tt:Source>`+
					`<tt:Data><tt:SimpleItem Name="IsMotion" Value="true"/></tt:Data>`+
					`</tt:Message></wsnt:Message>`+
					`</wsnt:NotificationMessage>`+
					`</tev:PullMessagesResponse>`,
				NSEvents, now.Format(time.RFC3339), now.Add(120*time.Second).Format(time.RFC3339),
			)))
		case strings.Contains(s, "Unsubscribe"):
			_, _ = io.WriteString(w, soapOK(`<wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 150*time.Millisecond)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer c.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gotEvent := false
	err = c.SubscribePullPoint(ctx, func(ev NotificationEvent) {
		gotEvent = true
		cancel()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SubscribePullPoint err = %v, want context.Canceled", err)
	}
	if !gotEvent {
		t.Fatalf("expected event after 250ms long-poll")
	}
}

func TestPullPointAuthErrorNotMasked(t *testing.T) {
	now := time.Now().UTC()
	var unsubCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s := string(body)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
		switch {
		case strings.Contains(s, "GetSystemDateAndTime"):
			_, _ = io.WriteString(w, formatONVIFSystemDateAndTimeResp(now))
		case strings.Contains(s, "GetServices"):
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tds:GetServicesResponse><tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>http://10.1.1.1/onvif/events</tds:XAddr>`+
					`<tds:Capabilities><tev:Capabilities xmlns:tev="%s" WSPullPointSupport="true" MaxPullPoints="4"/></tds:Capabilities>`+
					`</tds:Service></tds:GetServicesResponse>`,
				NSEvents, NSEvents,
			)))
		case strings.Contains(s, "CreatePullPointSubscription"):
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tev:CreatePullPointSubscriptionResponse xmlns:tev="%s" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:wsa="http://www.w3.org/2005/08/addressing">`+
					`<tev:SubscriptionReference><wsa:Address>http://10.1.1.1/onvif/events/sub1</wsa:Address></tev:SubscriptionReference>`+
					`<wsnt:CurrentTime>%s</wsnt:CurrentTime>`+
					`<wsnt:TerminationTime>%s</wsnt:TerminationTime>`+
					`</tev:CreatePullPointSubscriptionResponse>`,
				NSEvents, now.Format(time.RFC3339), now.Add(120*time.Second).Format(time.RFC3339),
			)))
		case strings.Contains(s, "PullMessages"):
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, soapFault("ter:NotAuthorized", "sender not authorized"))
		case strings.Contains(s, "Unsubscribe"):
			unsubCalls.Add(1)
			_, _ = io.WriteString(w, soapOK(`<wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer c.Close()

	err = c.SubscribePullPoint(context.Background(), nil)
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("SubscribePullPoint err = %v, want ErrAuthFailed", err)
	}
	if errors.Is(err, ErrPullMessagesFault) {
		t.Fatalf("auth failure must not be wrapped as ErrPullMessagesFault: %v", err)
	}
	if unsubCalls.Load() != 1 {
		t.Fatalf("expected Unsubscribe cleanup, got %d", unsubCalls.Load())
	}
}

func TestParseNotificationMessagesPullAndNotifyAllCategories(t *testing.T) {
	// 1. PullMessagesResponse with Initialized=false filtering, Initialized=true
	// retention, Changed start/end, Deleted end, momentary pulse, and channel hints.
	pullXML := `<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"
            xmlns:tev="http://www.onvif.org/ver10/events/wsdl"
            xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"
            xmlns:tt="http://www.onvif.org/ver10/schema">
  <s:Body>
    <tev:PullMessagesResponse>
      <tev:CurrentTime>2026-12-08T02:10:00Z</tev:CurrentTime>
      <tev:TerminationTime>2026-12-08T02:12:00Z</tev:TerminationTime>
      <wsnt:NotificationMessage>
        <wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>
        <wsnt:Message>
          <tt:Message UtcTime="2026-12-08T02:09:50Z" PropertyOperation="Initialized">
            <tt:Source><tt:SimpleItem Name="VideoSourceConfigurationToken" Value="VideoSource_1"/></tt:Source>
            <tt:Data><tt:SimpleItem Name="IsMotion" Value="false"/></tt:Data>
          </tt:Message>
        </wsnt:Message>
      </wsnt:NotificationMessage>
      <wsnt:NotificationMessage>
        <wsnt:Topic>tns1:VideoSource/MotionAlarm</wsnt:Topic>
        <wsnt:Message>
          <tt:Message UtcTime="2026-12-08T02:09:51Z" PropertyOperation="Initialized">
            <tt:Source><tt:SimpleItem Name="Source" Value="VideoSource_2"/></tt:Source>
            <tt:Data><tt:SimpleItem Name="State" Value="true"/></tt:Data>
          </tt:Message>
        </wsnt:Message>
      </wsnt:NotificationMessage>
      <wsnt:NotificationMessage>
        <wsnt:Topic>tns1:RuleEngine/CellMotionDetector/Motion</wsnt:Topic>
        <wsnt:Message>
          <tt:Message UtcTime="2026-12-08T02:09:55Z" PropertyOperation="Changed">
            <tt:Source>
              <tt:SimpleItem Name="Rule" Value="Rule_9"/>
              <tt:SimpleItem Name="VideoSourceConfigurationToken" Value="VideoSourceToken"/>
            </tt:Source>
            <tt:Data><tt:SimpleItem Name="IsMotion" Value="false"/></tt:Data>
          </tt:Message>
        </wsnt:Message>
      </wsnt:NotificationMessage>
      <wsnt:NotificationMessage>
        <wsnt:Topic>tns1:RuleEngine/LineDetector/Crossed</wsnt:Topic>
        <wsnt:Message>
          <tt:Message UtcTime="2026-12-08T02:09:56Z" PropertyOperation="Changed">
            <tt:Source>
              <tt:SimpleItem Name="VideoSourceConfigurationToken" Value="CH16"/>
              <tt:SimpleItem Name="Rule" Value="Line1"/>
            </tt:Source>
            <tt:Data><tt:SimpleItem Name="ObjectId" Value="42"/></tt:Data>
          </tt:Message>
        </wsnt:Message>
      </wsnt:NotificationMessage>
      <wsnt:NotificationMessage>
        <wsnt:Topic>tns1:RuleEngine/FieldDetector/ObjectsInside</wsnt:Topic>
        <wsnt:Message>
          <tt:Message UtcTime="2026-12-08T02:09:57Z" PropertyOperation="Deleted">
            <tt:Source><tt:SimpleItem Name="VideoSourceConfigurationToken" Value="VideoSource_4"/></tt:Source>
            <tt:Data><tt:SimpleItem Name="ObjectId" Value="42"/></tt:Data>
          </tt:Message>
        </wsnt:Message>
      </wsnt:NotificationMessage>
    </tev:PullMessagesResponse>
  </s:Body>
</s:Envelope>`

	evs, err := ParseNotificationMessages([]byte(pullXML))
	if err != nil {
		t.Fatalf("ParseNotificationMessages(PullMessages): %v", err)
	}
	if len(evs) != 4 {
		t.Fatalf("expected 4 events (1 Initialized=false skipped), got %d: %+v", len(evs), evs)
	}
	if evs[0].CanonicalType != "motion" || evs[0].State != "start" || evs[0].ChannelHint != 2 {
		t.Fatalf("ev[0] mismatch: %+v", evs[0])
	}
	// Rule_9 must NOT leak into ChannelHint when VideoSourceToken has no digits!
	if evs[1].CanonicalType != "motion" || evs[1].State != "end" || evs[1].ChannelHint != 0 || evs[1].SourceName != "VideoSourceConfigurationToken" {
		t.Fatalf("ev[1] mismatch: %+v", evs[1])
	}
	if evs[2].CanonicalType != "line_cross" || evs[2].State != "pulse" || evs[2].ChannelHint != 16 || evs[2].DataName != "ObjectId" || evs[2].DataValue != "42" {
		t.Fatalf("ev[2] mismatch: %+v", evs[2])
	}
	if evs[3].CanonicalType != "intrusion" || evs[3].State != "end" || evs[3].ChannelHint != 4 {
		t.Fatalf("ev[3] mismatch: %+v", evs[3])
	}

	// 2. Inbound wsnt:Notify SOAP push payload covering all topic categories
	// plus tnshik:* OEM topics, Active/Value/LogicalState booleans, and
	// Initialized=false filtering.
	cases := []struct {
		rawTopic  string
		propOp    string
		dataName  string
		dataVal   string
		wantType  string
		wantState string
		skipped   bool
	}{
		{"tns1:RuleEngine/CellMotionDetector/Motion", "Changed", "IsMotion", "true", "motion", "start", false},
		{"tns1:VideoSource/MotionAlarm", "Changed", "State", "false", "motion", "end", false},
		{"tns1:RuleEngine/LineDetector/Crossed", "Changed", "State", "true", "line_cross", "start", false},
		{"tns1:RuleEngine/FieldDetector/ObjectsInside", "Changed", "IsInside", "true", "intrusion", "start", false},
		{"tns1:RuleEngine/TamperDetector/Tamper", "Changed", "IsTamper", "true", "tamper", "start", false},
		{"tns1:RuleEngine/PeopleDetector/People", "Changed", "Active", "true", "human", "start", false},
		{"tns1:RuleEngine/MyDetector/HumanDetected", "Changed", "Value", "true", "human", "start", false},
		{"tns1:RuleEngine/PersonDetector/Person", "Changed", "State", "false", "human", "end", false},
		{"tns1:RuleEngine/VehicleDetector/Vehicle", "Changed", "Active", "true", "vehicle", "start", false},
		{"tns1:RuleEngine/CarDetector/Car", "Changed", "Value", "true", "vehicle", "start", false},
		{"tns1:AudioAnalytics/Audio/DetectedSound", "Changed", "IsSoundDetected", "true", "audio", "start", false},
		{"tns1:RuleEngine/SoundDetector/Sound", "Changed", "Active", "false", "audio", "end", false},
		{"tns1:Device/Trigger/DigitalInput", "Changed", "LogicalState", "true", "io_alarm", "start", false},
		{"tns1:Device/Trigger/DigitalInput", "Initialized", "Value", "false", "", "", true},
		{"tns1:Device/HardwareFailure/StorageFailure", "Changed", "Failed", "true", "disk_error", "start", false},
		{"tns1:Device/Storage/DiskError", "Changed", "State", "true", "disk_error", "start", false},
		{"tns1:Device/Storage/SDCardFailure", "Changed", "State", "true", "disk_error", "start", false},
		{"tns1:VideoSource/SignalLoss", "Changed", "State", "true", "videoloss", "start", false},
		// OEM tnshik:* topics (HeroSpeed / Hikvision)
		{"tnshik:RuleEngine/LineDetector/Crossed", "Changed", "State", "true", "line_cross", "start", false},
		{"tnshik:RuleEngine/FieldDetector/ObjectsInside", "Changed", "IsInside", "true", "intrusion", "start", false},
		{"tnshik:VideoSource/ShelterAlarm", "Changed", "State", "true", "tamper", "start", false},
		{"tnshik:VideoSource/MotionAlarm", "Changed", "State", "true", "motion", "start", false},
		{"tnshik:VideoSource/VideoLoss", "Changed", "State", "true", "videoloss", "start", false},
		{"tnshik:AudioAnalytics/AudioException", "Changed", "Active", "true", "audio", "start", false},
		{"tnshik:Device/DiskFull", "Changed", "State", "true", "disk_error", "start", false},
		{"tnshik:Device/NetworkInterface/LinkDown", "Changed", "State", "true", "net_error", "start", false},
		{"tnshik:Device/IllegalAccess", "Changed", "State", "true", "illegal_access", "start", false},
		{"tnshik:RuleEngine/FaceDetector/Face", "Changed", "State", "true", "face", "start", false},
		{"tnshik:RuleEngine/RegionEntrance/RegionEntrance", "Changed", "State", "true", "region_enter", "start", false},
		{"tnshik:RuleEngine/RegionExiting/RegionExiting", "Changed", "State", "true", "region_exit", "start", false},
	}

	var msgs strings.Builder
	for i, tc := range cases {
		fmt.Fprintf(&msgs,
			`<wsnt:NotificationMessage>`+
				`<wsnt:Topic Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">%s</wsnt:Topic>`+
				`<wsnt:Message><tt:Message UtcTime="2026-12-08T03:00:%02dZ" PropertyOperation="%s">`+
				`<tt:Source><tt:SimpleItem Name="Source" Value="VideoSource_%d"/></tt:Source>`+
				`<tt:Data><tt:SimpleItem Name="%s" Value="%s"/></tt:Data>`+
				`</tt:Message></wsnt:Message>`+
				`</wsnt:NotificationMessage>`,
			tc.rawTopic, i%60, tc.propOp, i+1, tc.dataName, tc.dataVal,
		)
	}
	notifyXML := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<SOAP-ENV:Envelope xmlns:SOAP-ENV="http://www.w3.org/2003/05/soap-envelope" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:tt="http://www.onvif.org/ver10/schema">` +
		`<SOAP-ENV:Body><wsnt:Notify>` + msgs.String() + `</wsnt:Notify></SOAP-ENV:Body></SOAP-ENV:Envelope>`

	got, err := ParseNotificationMessages([]byte(notifyXML))
	if err != nil {
		t.Fatalf("ParseNotificationMessages(wsnt:Notify): %v", err)
	}

	wantCount := 0
	for _, tc := range cases {
		if !tc.skipped {
			wantCount++
		}
	}
	if len(got) != wantCount {
		t.Fatalf("Notify parsed %d events, want %d", len(got), wantCount)
	}

	idx := 0
	for i, tc := range cases {
		if tc.skipped {
			continue
		}
		ev := got[idx]
		idx++
		if ev.RawTopic != tc.rawTopic {
			t.Errorf("case %d: RawTopic = %q, want %q", i, ev.RawTopic, tc.rawTopic)
		}
		if ev.CanonicalType != tc.wantType {
			t.Errorf("case %d (%s): CanonicalType = %q, want %q", i, tc.rawTopic, ev.CanonicalType, tc.wantType)
		}
		if ev.State != tc.wantState {
			t.Errorf("case %d (%s): State = %q, want %q", i, tc.rawTopic, ev.State, tc.wantState)
		}
		if ev.ChannelHint != i+1 {
			t.Errorf("case %d (%s): ChannelHint = %d, want %d", i, tc.rawTopic, ev.ChannelHint, i+1)
		}
		if ev.DataName != tc.dataName || ev.DataValue != tc.dataVal {
			t.Errorf("case %d (%s): Data = %s=%s, want %s=%s", i, tc.rawTopic, ev.DataName, ev.DataValue, tc.dataName, tc.dataVal)
		}
		if ev.Time.IsZero() {
			t.Errorf("case %d (%s): expected non-zero Time", i, tc.rawTopic)
		}
	}

	// 3. Empty PullMessagesResponse returns empty slice with no error.
	emptyPull := soapOK(`<tev:PullMessagesResponse xmlns:tev="http://www.onvif.org/ver10/events/wsdl"><tev:CurrentTime>2026-12-08T03:00:00Z</tev:CurrentTime><tev:TerminationTime>2026-12-08T03:02:00Z</tev:TerminationTime></tev:PullMessagesResponse>`)
	emptyEvs, err := ParseNotificationMessages([]byte(emptyPull))
	if err != nil || len(emptyEvs) != 0 {
		t.Fatalf("empty PullMessages = (%v, %v), want (nil/empty, nil)", emptyEvs, err)
	}

	// 4. Error cases: empty body, malformed XML, SOAP Fault.
	if _, err := ParseNotificationMessages(nil); err == nil {
		t.Fatalf("expected error on nil body")
	}
	if _, err := ParseNotificationMessages([]byte("not xml at all")); err == nil {
		t.Fatalf("expected error on non-XML body")
	}
	if _, err := ParseNotificationMessages([]byte(soapFault("ter:InvalidArgVal", "bad"))); err == nil {
		t.Fatalf("expected error on SOAP Fault payload")
	}
}

func TestPullPointDigestDualAuthAndServiceCapsProbe(t *testing.T) {
	// Verify:
	// 1. When GetServices returns Events XAddr without inline <Capabilities>,
	//    GetEventCapabilities probes tev:GetServiceCapabilities cleanly.
	// 2. HTTP 401 SHA-256 Digest challenge + WSSE + WS-Addressing works on
	//    CreatePullPointSubscription / PullMessages / Unsubscribe.
	const realm = "ONVIF-Events"
	const nonce = "abcdef0123456789"
	now := time.Now().UTC()

	var (
		svcCapsProbed atomic.Int32
		digestAuthed  atomic.Int32
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s := string(body)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		if strings.Contains(s, "GetSystemDateAndTime") {
			_, _ = io.WriteString(w, formatONVIFSystemDateAndTimeResp(now))
			return
		}
		if strings.Contains(s, "GetServices") {
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tds:GetServicesResponse><tds:Service><tds:Namespace>%s</tds:Namespace><tds:XAddr>http://10.2.3.4/onvif/events</tds:XAddr></tds:Service></tds:GetServicesResponse>`,
				NSEvents,
			)))
			return
		}
		if strings.Contains(s, "GetServiceCapabilities") {
			svcCapsProbed.Add(1)
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tev:GetServiceCapabilitiesResponse xmlns:tev="%s"><tev:Capabilities WSPullPointSupport="true" WSSubscriptionPolicySupport="true" MaxPullPoints="6" MaxNotificationProducers="16"/></tev:GetServiceCapabilitiesResponse>`,
				NSEvents,
			)))
			return
		}

		// Require HTTP Digest SHA-256 + valid WSSE on subscription operations.
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Digest ") || !strings.Contains(auth, `username="`+testFixtureUser+`"`) {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", qop="auth", algorithm=SHA-256`, realm, nonce))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if ok, _, reason := verifyWSSE(body, testFixtureUser, testFixtureCred, now, 30*time.Second); !ok {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, soapFault("ter:NotAuthorized", reason))
			return
		}
		digestAuthed.Add(1)

		switch {
		case strings.Contains(s, "CreatePullPointSubscription"):
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tev:CreatePullPointSubscriptionResponse xmlns:tev="%s" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:wsa="http://www.w3.org/2005/08/addressing">`+
					`<tev:SubscriptionReference><wsa:Address>http://10.2.3.4/onvif/events/sub7</wsa:Address></tev:SubscriptionReference>`+
					`<wsnt:CurrentTime>%s</wsnt:CurrentTime><wsnt:TerminationTime>%s</wsnt:TerminationTime>`+
					`</tev:CreatePullPointSubscriptionResponse>`,
				NSEvents, now.Format(time.RFC3339), now.Add(120*time.Second).Format(time.RFC3339),
			)))
		case strings.Contains(s, "PullMessages"):
			_, _ = io.WriteString(w, soapOK(fmt.Sprintf(
				`<tev:PullMessagesResponse xmlns:tev="%s" xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" xmlns:tt="http://www.onvif.org/ver10/schema">`+
					`<tev:CurrentTime>%s</tev:CurrentTime><tev:TerminationTime>%s</tev:TerminationTime>`+
					`<wsnt:NotificationMessage>`+
					`<wsnt:Topic>tns1:RuleEngine/PeopleDetector/People</wsnt:Topic>`+
					`<wsnt:Message><tt:Message UtcTime="2026-12-08T03:00:01Z" PropertyOperation="Changed">`+
					`<tt:Source><tt:SimpleItem Name="VideoSourceToken" Value="VideoSource_1"/></tt:Source>`+
					`<tt:Data><tt:SimpleItem Name="Active" Value="true"/></tt:Data>`+
					`</tt:Message></wsnt:Message>`+
					`</wsnt:NotificationMessage>`+
					`</tev:PullMessagesResponse>`,
				NSEvents, now.Format(time.RFC3339), now.Add(120*time.Second).Format(time.RFC3339),
			)))
		case strings.Contains(s, "Unsubscribe"):
			_, _ = io.WriteString(w, soapOK(`<wsnt:UnsubscribeResponse xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2"/>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := NewWithBaseURL(srv.URL, testFixtureUser, testFixtureCred, 5*time.Second)
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	defer c.Close()

	caps, err := c.GetEventCapabilities(context.Background())
	if err != nil {
		t.Fatalf("GetEventCapabilities: %v", err)
	}
	if svcCapsProbed.Load() == 0 {
		t.Fatalf("expected tev:GetServiceCapabilities probe")
	}
	if !caps.PullPointSupport || !caps.SubscriptionPolicySupport || caps.MaxPullPoints != 6 || caps.MaxNotificationProducers != 16 {
		t.Fatalf("unexpected caps: %+v", caps)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var got NotificationEvent
	err = c.SubscribePullPoint(ctx, func(ev NotificationEvent) {
		got = ev
		cancel()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SubscribePullPoint err = %v, want context.Canceled", err)
	}
	if got.CanonicalType != "human" || got.State != "start" || got.ChannelHint != 1 {
		t.Fatalf("unexpected event: %+v", got)
	}
	if digestAuthed.Load() < 3 {
		t.Fatalf("expected Digest+WSSE auth on Create, PullMessages, and Unsubscribe; got %d", digestAuthed.Load())
	}
}

func TestComputeNextRenewAtBeforeHalfWindow(t *testing.T) {
	now := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	for _, window := range []time.Duration{
		120 * time.Second,
		60 * time.Second,
		30 * time.Second,
		10 * time.Second,
		300 * time.Millisecond,
	} {
		renewAt := computeNextRenewAt(now, window, defaultPullTimeout)
		delay := renewAt.Sub(now)
		if delay <= 0 || delay >= window/2 {
			t.Fatalf("window=%v: renew delay=%v must be in (0, %v)", window, delay, window/2)
		}
	}
}
