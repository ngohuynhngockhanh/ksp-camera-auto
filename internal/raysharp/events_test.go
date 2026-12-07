package raysharp

import (
	"context"
	"encoding/json"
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

func TestEnsureSession_ReusesActiveSession(t *testing.T) {
	var loginSteps atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/API/Web/Login":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
				w.Header().Set("WWW-Authenticate", `Digest realm="Raysharp", nonce="n1", qop="auth"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			loginSteps.Add(1)
			w.Header().Set("Set-Cookie", "session_80=SESS-1; Path=/")
			w.Header().Set("X-csrftoken", "CSRF-1")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))
		case "/API/Login/Heartbeat":
			if r.Header.Get("X-csrftoken") != "CSRF-1" || r.Header.Get("Cookie") != "session_80=SESS-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cli := NewWithBaseURL(srv.URL, "admin", "pass", 3*time.Second)
	ctx := context.Background()

	if err := cli.EnsureSession(ctx); err != nil {
		t.Fatalf("EnsureSession #1: %v", err)
	}
	if err := cli.EnsureSession(ctx); err != nil {
		t.Fatalf("EnsureSession #2: %v", err)
	}
	if err := cli.Heartbeat(ctx); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	if got := loginSteps.Load(); got != 1 {
		t.Fatalf("expected exactly 1 authenticated login across EnsureSession+Heartbeat, got %d", got)
	}
}

func TestPollEventCheckLoop_SessionReuseReauthAndCursorReset(t *testing.T) {
	var (
		mu          sync.Mutex
		loginCount  int
		checkCount  int
		activeToken string
		activeCook  string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/API/Web/Login":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
				w.Header().Set("WWW-Authenticate", `Digest realm="Raysharp", nonce="n-loop", qop="auth"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			mu.Lock()
			loginCount++
			n := loginCount
			activeToken = fmt.Sprintf("CSRF-%d", n)
			activeCook = fmt.Sprintf("session_80=SESS-%d", n)
			tok := activeToken
			cook := activeCook
			mu.Unlock()

			w.Header().Set("Set-Cookie", cook+"; Path=/")
			w.Header().Set("X-csrftoken", tok)
			_, _ = w.Write([]byte(`{"result":"success","data":{}}`))

		case "/API/Event/Check":
			body, _ := io.ReadAll(r.Body)
			var req struct {
				Data struct {
					ReaderID *int `json:"reader_id"`
					Sequence *int `json:"sequence"`
				} `json:"data"`
			}
			_ = json.Unmarshal(body, &req)

			mu.Lock()
			checkCount++
			callNum := checkCount
			tok := activeToken
			cook := activeCook
			mu.Unlock()

			if r.Header.Get("X-csrftoken") != tok || r.Header.Get("Cookie") != cook {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"result":"failed","error_code":"expired","reason":"session expired"}`))
				return
			}

			switch callNum {
			case 1:
				// First poll on Session 1: returns reader_id=10, seq=1 + motion event.
				_, _ = w.Write([]byte(`{"result":"success","data":{"reader_id":10,"sequence":1,"lap_number":0,"alarm_list":[{"time":"2026-12-08 03:00:01","channel_alarm":[{"channel":"CH1","channel_name":"Gate","motion_alarm":true,"camera_connect_status":{"connect_status":"Online"}}]}]}}`))
			case 2:
				// Second poll on SAME Session 1: verify cursor was forwarded.
				if req.Data.ReaderID == nil || *req.Data.ReaderID != 10 || req.Data.Sequence == nil || *req.Data.Sequence != 1 {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_, _ = w.Write([]byte(`{"result":"success","data":{"reader_id":10,"sequence":2,"lap_number":0,"alarm_list":[{"time":"2026-12-08 03:00:02","channel_alarm":[{"channel":"CH2","channel_name":"Lobby","alarm_state":[{"int_subtype":"PD_VD"}],"camera_connect_status":{"connect_status":"Online"}}]}]}}`))
			case 3:
				// Simulate session expiry (401) on Tick 3 -> Client.Call re-authenticates once!
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"result":"failed","error_code":"expired","reason":"session expired"}`))
			case 4:
				// Post-reauth call still carries stale reader_id=10 -> simulate readerID_invalid!
				if req.Data.ReaderID != nil && *req.Data.ReaderID == 10 {
					_, _ = w.Write([]byte(`{"result":"failed","error_code":"readerID_invalid","reason":"stale reader"}`))
					return
				}
				_, _ = w.Write([]byte(`{"result":"success","data":{"reader_id":20,"sequence":1,"lap_number":0}}`))
			case 5:
				// Loop reset cursor automatically and re-polled without stale reader_id!
				if req.Data.ReaderID != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_, _ = w.Write([]byte(`{"result":"success","data":{"reader_id":20,"sequence":1,"lap_number":0,"alarm_list":[{"time":"2026-12-08 03:00:05","channel_alarm":[{"channel":"CH3","channel_name":"Fence","alarm_state":[{"int_subtype":"LCD"}],"camera_connect_status":{"connect_status":"Online"}}]}]}}`))
			default:
				_, _ = w.Write([]byte(`{"result":"success","data":{"reader_id":20,"sequence":1,"lap_number":0,"alarm_list":[]}}`))
			}

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cli := NewWithBaseURL(srv.URL, "admin", "secret", 3*time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		evMu   sync.Mutex
		events []CheckEventItem
	)
	gotThree := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		errCh <- cli.PollEventCheckLoop(ctx, 20*time.Millisecond, func(it CheckEventItem) {
			evMu.Lock()
			events = append(events, it)
			n := len(events)
			evMu.Unlock()
			if n == 3 {
				close(gotThree)
			}
		})
	}()

	select {
	case <-gotThree:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for 3 Raysharp events across session reuse + reauth")
	}

	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("PollEventCheckLoop did not exit on cancel")
	}

	mu.Lock()
	gotLogins := loginCount
	mu.Unlock()
	if gotLogins != 2 {
		t.Fatalf("expected exactly 2 logins (1 initial + 1 on 401 expiry), got %d", gotLogins)
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(events))
	}
	if events[0].EventType != "motion" || events[0].Channel != 0 {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if events[1].EventType != "human_vehicle" || events[1].Channel != 1 {
		t.Fatalf("unexpected event[1]: %+v", events[1])
	}
	if events[2].EventType != "line_crossing" || events[2].Channel != 2 {
		t.Fatalf("unexpected event[2]: %+v", events[2])
	}
}
