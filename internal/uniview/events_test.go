package uniview

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSubscribeEventPush_LifecycleDigest(t *testing.T) {
	var (
		mu          sync.Mutex
		postPayload map[string]any
		putPayload  map[string]any
		putPath     string
		deletePath  string
		challenged  bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Digest ") {
			mu.Lock()
			challenged = true
			mu.Unlock()
			w.Header().Set("WWW-Authenticate", `Digest realm="UNV-LAPI", nonce="abc123456", algorithm=SHA-256, qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		body, _ := io.ReadAll(r.Body)

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/LAPI/V1.0/System/Event/Subscription":
			var m map[string]any
			_ = json.Unmarshal(body, &m)
			mu.Lock()
			postPayload = m
			mu.Unlock()
			_, _ = w.Write([]byte(`{"Response":{"ResponseURL":"/LAPI/V1.0/System/Event/Subscription","CreatedID":7,"ResponseCode":0,"ResponseString":"Succeed","Data":{"ID":7,"Reference":"http://192.168.1.50:8090/LAPI/V1.0/System/Event/Subscription/7"}}}`))

		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/LAPI/V1.0/System/Event/Subscription/"):
			var m map[string]any
			_ = json.Unmarshal(body, &m)
			mu.Lock()
			putPath = r.URL.Path
			putPayload = m
			mu.Unlock()
			_, _ = w.Write([]byte(`{"Response":{"ResponseCode":0,"ResponseString":"Succeed"}}`))

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/LAPI/V1.0/System/Event/Subscription/"):
			mu.Lock()
			deletePath = r.URL.Path
			mu.Unlock()
			_, _ = w.Write([]byte(`{"Response":{"ResponseCode":0,"ResponseString":"Succeed"}}`))

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)
	cli := New(host, port, "admin", "unvPass123", 3*time.Second)
	defer cli.Close()

	ctx := context.Background()
	subID, err := cli.SubscribeEventPush(ctx, "192.168.1.50", 8090, "/api/events/webhook/uniview?device_id=unv1", 1800)
	if err != nil {
		t.Fatalf("SubscribeEventPush: %v", err)
	}
	if subID != "7" {
		t.Fatalf("subID=%q want %q", subID, "7")
	}

	if err := cli.RenewSubscription(ctx, subID, 3600); err != nil {
		t.Fatalf("RenewSubscription: %v", err)
	}
	if err := cli.DeleteSubscription(ctx, subID); err != nil {
		t.Fatalf("DeleteSubscription: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !challenged {
		t.Fatal("expected SHA-256 Digest challenge")
	}
	if postPayload["AddressType"] != float64(0) || postPayload["IPAddress"] != "192.168.1.50" || postPayload["Port"] != float64(8090) || postPayload["Duration"] != float64(1800) {
		t.Fatalf("unexpected POST payload: %+v", postPayload)
	}
	if postPayload["URL"] != "/api/events/webhook/uniview?device_id=unv1" {
		t.Fatalf("unexpected callback URL in POST payload: %+v", postPayload["URL"])
	}
	if putPath != "/LAPI/V1.0/System/Event/Subscription/7" || putPayload["Duration"] != float64(3600) {
		t.Fatalf("unexpected PUT path=%q payload=%+v", putPath, putPayload)
	}
	if deletePath != "/LAPI/V1.0/System/Event/Subscription/7" {
		t.Fatalf("unexpected DELETE path=%q", deletePath)
	}

	// Input validation errors.
	if _, err := cli.SubscribeEventPush(ctx, "", 8090, "/cb", 60); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on empty callbackIP, got %v", err)
	}
	if err := cli.RenewSubscription(ctx, "", 60); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on empty subID, got %v", err)
	}
	if err := cli.DeleteSubscription(ctx, ""); !errors.Is(err, ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam on empty subID, got %v", err)
	}
}

func TestParseLAPIEventNotification(t *testing.T) {
	// 1. Standard AlarmInfo object.
	body1 := `{"Reference":"7","AlarmInfo":{"AlarmType":"MotionDetection","TimeStamp":1733625000,"AlarmSrcID":0,"Status":1}}`
	evs, err := ParseLAPIEventNotification([]byte(body1))
	if err != nil {
		t.Fatalf("body1: %v", err)
	}
	if len(evs) != 1 || evs[0].Type != "MotionDetection" || evs[0].Channel != 0 || !evs[0].Active || evs[0].Time.Unix() != 1733625000 {
		t.Fatalf("unexpected body1 result: %+v", evs)
	}

	// 2. Batch AlarmInfo array with numeric LAPI codes + clear edge.
	body2 := `{"Reference":"7","AlarmInfo":[{"AlarmType":1001,"ChannelID":2,"Status":1},{"AlarmType":1003,"ChannelID":2,"Status":0}]}`
	evs, err = ParseLAPIEventNotification([]byte(body2))
	if err != nil {
		t.Fatalf("body2: %v", err)
	}
	if len(evs) != 2 {
		t.Fatalf("expected 2 events, got %d", len(evs))
	}
	if evs[0].Type != "MotionDetection" || evs[0].Channel != 2 || !evs[0].Active {
		t.Fatalf("unexpected body2[0]: %+v", evs[0])
	}
	if evs[1].Type != "VideoLoss" || evs[1].Channel != 2 || evs[1].Active {
		t.Fatalf("unexpected body2[1]: %+v", evs[1])
	}

	// 3. StructureInfo AI detection with Base64 snapshot.
	body3 := `{"Reference":"7","StructureInfo":{"ObjInfo":{"ChannelID":1,"PersonInfoList":[{"ID":1}]},"ImageInfo":[{"Data":"/9j/4AAQSkZJRg=="}]}}`
	evs, err = ParseLAPIEventNotification([]byte(body3))
	if err != nil {
		t.Fatalf("body3: %v", err)
	}
	if len(evs) != 1 || evs[0].Type != "UltraMotionDetection" || evs[0].SubType != "Human" || evs[0].Channel != 1 || evs[0].SnapshotB64 != "/9j/4AAQSkZJRg==" {
		t.Fatalf("unexpected body3: %+v", evs)
	}

	// 4. Error cases.
	if _, err := ParseLAPIEventNotification([]byte("")); err == nil {
		t.Fatal("expected error on empty body")
	}
	if _, err := ParseLAPIEventNotification([]byte(`{"Reference":"1"}`)); err == nil {
		t.Fatal("expected error when no alarm fields present")
	}
}
