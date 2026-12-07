package dahua

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func buildTestF6Frame(id, session uint32, body []byte) []byte {
	frame := make([]byte, headerLen+len(body))
	binary.BigEndian.PutUint32(frame[0:4], 0xf6000000)
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(body)))
	binary.LittleEndian.PutUint32(frame[8:12], id)
	binary.LittleEndian.PutUint32(frame[16:20], uint32(len(body)))
	binary.LittleEndian.PutUint32(frame[24:28], session)
	copy(frame[headerLen:], body)
	return frame
}

func buildTestF6Fragmented(id, session uint32, body []byte, splitAt int) []byte {
	p1 := body[:splitAt]
	p2 := body[splitAt:]

	f1 := make([]byte, headerLen+len(p1))
	binary.BigEndian.PutUint32(f1[0:4], 0xf6000000)
	binary.LittleEndian.PutUint32(f1[4:8], uint32(len(p1)))
	binary.LittleEndian.PutUint32(f1[8:12], id)
	binary.LittleEndian.PutUint32(f1[16:20], uint32(len(body))) // total JSON length
	binary.LittleEndian.PutUint32(f1[24:28], session)
	copy(f1[headerLen:], p1)

	f2 := make([]byte, headerLen+len(p2))
	binary.BigEndian.PutUint32(f2[0:4], 0xf6000000)
	binary.LittleEndian.PutUint32(f2[4:8], uint32(len(p2)))
	binary.LittleEndian.PutUint32(f2[8:12], id)
	binary.LittleEndian.PutUint32(f2[24:28], session)
	copy(f2[headerLen:], p2)

	return append(f1, f2...)
}

func performFakeDVRIPLogin(conn net.Conn, sessID uint32) error {
	// Step 1: read \xa0\x01 realm request.
	var hdr [headerLen]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return err
	}
	realmBody := []byte("Realm:Login to TESTDEV01\r\nRandom:12345678\r\n\r\n")
	realmRsp := make([]byte, headerLen+len(realmBody))
	binary.BigEndian.PutUint32(realmRsp[0:4], 0xb0010000)
	binary.LittleEndian.PutUint32(realmRsp[4:8], uint32(len(realmBody)))
	copy(realmRsp[headerLen:], realmBody)
	if _, err := conn.Write(realmRsp); err != nil {
		return err
	}

	// Step 2: read \xa0\x05 login hash.
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return err
	}
	n := binary.LittleEndian.Uint32(hdr[4:8])
	if n > 0 {
		buf := make([]byte, n)
		if _, err := io.ReadFull(conn, buf); err != nil {
			return err
		}
	}
	loginRsp := make([]byte, headerLen)
	binary.BigEndian.PutUint32(loginRsp[0:4], 0xb0050000)
	loginRsp[9] = 0x08 // errCode[1] == 0x08 -> login success
	binary.LittleEndian.PutUint32(loginRsp[16:20], sessID)
	_, err := conn.Write(loginRsp)
	return err
}

func TestSubscribeEvents_LifecycleKeepaliveAndDetach(t *testing.T) {
	origKA := eventKeepAliveInterval
	eventKeepAliveInterval = 40 * time.Millisecond
	t.Cleanup(func() { eventKeepAliveInterval = origKA })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var (
		gotInstance   atomic.Bool
		gotAttachAll  atomic.Bool
		gotKeepAlives atomic.Int32
		gotDetachSID  atomic.Int64
		gotDestroyObj atomic.Int64
		detachDone    = make(chan struct{})
	)

	go func() {
		defer close(detachDone)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		const sessID uint32 = 1007
		const objHandle int64 = 4242
		const attachSID int64 = 513

		if err := performFakeDVRIPLogin(conn, sessID); err != nil {
			return
		}

		for {
			var hdr [headerLen]byte
			if _, err := io.ReadFull(conn, hdr[:]); err != nil {
				return
			}
			bodyLen := binary.LittleEndian.Uint32(hdr[4:8])
			var body []byte
			if bodyLen > 0 {
				body = make([]byte, bodyLen)
				if _, err := io.ReadFull(conn, body); err != nil {
					return
				}
			}

			if hdr[0] == 0xa1 {
				gotKeepAlives.Add(1)
				// Echo back a 0xb1 keepalive reply.
				var echo [headerLen]byte
				echo[0] = 0xb1
				_, _ = conn.Write(echo[:])
				continue
			}

			if hdr[0] != 0xf6 {
				continue
			}

			var req struct {
				ID     uint32         `json:"id"`
				Method string         `json:"method"`
				Object int64          `json:"object"`
				Params map[string]any `json:"params"`
			}
			if json.Unmarshal(bytesTrimNull(body), &req) != nil {
				continue
			}

			var rawMap map[string]json.RawMessage
			_ = json.Unmarshal(bytesTrimNull(body), &rawMap)

			switch req.Method {
			case "eventManager.factory.instance":
				// Real Dahua NVRs (e.g. DH-NVR4232-HDS2) silently drop factory.instance
				// if the "params" key is omitted instead of explicit JSON null.
				if _, hasParams := rawMap["params"]; !hasParams {
					continue
				}
				gotInstance.Store(true)
				rsp, _ := json.Marshal(map[string]any{
					"id":      req.ID,
					"session": sessID,
					"result":  objHandle,
				})
				_, _ = conn.Write(buildTestF6Frame(req.ID, sessID, rsp))

			case "eventManager.attach":
				if codes, ok := req.Params["codes"].([]any); ok && len(codes) == 1 && codes[0] == "All" {
					gotAttachAll.Store(true)
				}
				rsp, _ := json.Marshal(map[string]any{
					"id":      req.ID,
					"session": sessID,
					"result":  true,
					"params":  map[string]any{"SID": attachSID},
				})
				_, _ = conn.Write(buildTestF6Frame(req.ID, sessID, rsp))

				// Push Event 1: batch client.notifyEventStream with SMD data.
				push1, _ := json.Marshal(map[string]any{
					"id":      0,
					"method":  "client.notifyEventStream",
					"session": sessID,
					"params": map[string]any{
						"SID": attachSID,
						"eventList": []map[string]any{
							{
								"Code":   "VideoMotion",
								"Action": "Start",
								"Index":  2,
								"Data": map[string]any{
									"SmartMotionEnable": true,
									"UTC":               1733625000,
								},
							},
						},
					},
				})
				_, _ = conn.Write(buildTestF6Frame(0, sessID, push1))

				// Push Event 2: fragmented eventManager.notify single-event frame.
				push2, _ := json.Marshal(map[string]any{
					"id":      0,
					"method":  "eventManager.notify",
					"session": sessID,
					"params": map[string]any{
						"Code":   "CrossLineDetection",
						"Action": "Stop",
						"Index":  0,
						"Data":   map[string]any{"Name": "Line1"},
					},
				})
				_, _ = conn.Write(buildTestF6Fragmented(0, sessID, push2, len(push2)/2))

			case "eventManager.detach":
				if v, ok := req.Params["SID"].(float64); ok {
					gotDetachSID.Store(int64(v))
				}
				rsp, _ := json.Marshal(map[string]any{
					"id":      req.ID,
					"session": sessID,
					"result":  true,
				})
				_, _ = conn.Write(buildTestF6Frame(req.ID, sessID, rsp))

			case "eventManager.destroy":
				if _, hasParams := rawMap["params"]; !hasParams {
					continue
				}
				gotDestroyObj.Store(req.Object)
				rsp, _ := json.Marshal(map[string]any{
					"id":      req.ID,
					"session": sessID,
					"result":  true,
				})
				_, _ = conn.Write(buildTestF6Frame(req.ID, sessID, rsp))
				return
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := net.LookupPort("tcp", portStr)
	cli, err := DialWithOptions(context.Background(), host, port, "admin", "pass123", DialOptions{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("DialWithOptions: %v", err)
	}
	defer cli.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		evMu   sync.Mutex
		events []AlarmEvent
	)
	gotTwo := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		errCh <- cli.SubscribeEvents(ctx, nil, func(ev AlarmEvent) {
			evMu.Lock()
			events = append(events, ev)
			n := len(events)
			evMu.Unlock()
			if n == 2 {
				close(gotTwo)
			}
		})
	}()

	select {
	case <-gotTwo:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for 2 Dahua alarm events")
	}

	// Wait briefly to confirm periodic 0xa1 keepalive ticks ran.
	deadline := time.Now().Add(1 * time.Second)
	for gotKeepAlives.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}

	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SubscribeEvents did not exit on cancel")
	}

	select {
	case <-detachDone:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not observe detach + destroy")
	}

	if !gotInstance.Load() || !gotAttachAll.Load() {
		t.Fatalf("expected factory.instance + attach([All]), got instance=%v attachAll=%v", gotInstance.Load(), gotAttachAll.Load())
	}
	if gotKeepAlives.Load() < 1 {
		t.Fatalf("expected at least 1 0xa1 keepalive frame, got %d", gotKeepAlives.Load())
	}
	if gotDetachSID.Load() != 513 {
		t.Fatalf("expected detach SID=513, got %d", gotDetachSID.Load())
	}
	if gotDestroyObj.Load() != 4242 {
		t.Fatalf("expected destroy object=4242, got %d", gotDestroyObj.Load())
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}
	if events[0].Code != "VideoMotion" || events[0].Action != "Start" || events[0].Index != 2 {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if events[0].Time.Unix() != 1733625000 {
		t.Fatalf("expected event[0] UTC 1733625000, got %v", events[0].Time)
	}
	if events[1].Code != "CrossLineDetection" || events[1].Action != "Stop" || events[1].Index != 0 {
		t.Fatalf("unexpected event[1]: %+v", events[1])
	}
	if events[1].Data["Name"] != "Line1" {
		t.Fatalf("unexpected event[1].Data: %+v", events[1].Data)
	}
}

func TestSubscribeEvents_AttachDeniedCleansUpInstance(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	destroyed := make(chan int64, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		const sessID uint32 = 2001
		if err := performFakeDVRIPLogin(conn, sessID); err != nil {
			return
		}
		for {
			var hdr [headerLen]byte
			if _, err := io.ReadFull(conn, hdr[:]); err != nil {
				return
			}
			n := binary.LittleEndian.Uint32(hdr[4:8])
			body := make([]byte, n)
			if n > 0 {
				if _, err := io.ReadFull(conn, body); err != nil {
					return
				}
			}
			var req struct {
				ID     uint32 `json:"id"`
				Method string `json:"method"`
				Object int64  `json:"object"`
			}
			_ = json.Unmarshal(bytesTrimNull(body), &req)
			switch req.Method {
			case "eventManager.factory.instance":
				rsp, _ := json.Marshal(map[string]any{"id": req.ID, "session": sessID, "result": 77})
				_, _ = conn.Write(buildTestF6Frame(req.ID, sessID, rsp))
			case "eventManager.attach":
				rsp, _ := json.Marshal(map[string]any{
					"id": req.ID, "session": sessID, "result": false,
					"error": map[string]any{"code": 268959743, "message": "not supported"},
				})
				_, _ = conn.Write(buildTestF6Frame(req.ID, sessID, rsp))
			case "eventManager.destroy":
				destroyed <- req.Object
				rsp, _ := json.Marshal(map[string]any{"id": req.ID, "session": sessID, "result": true})
				_, _ = conn.Write(buildTestF6Frame(req.ID, sessID, rsp))
				return
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := net.LookupPort("tcp", portStr)
	cli, err := DialWithOptions(context.Background(), host, port, "admin", "pass", DialOptions{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("DialWithOptions: %v", err)
	}
	defer cli.Close()

	err = cli.SubscribeEvents(context.Background(), []string{"VideoMotion"}, nil)
	if err == nil {
		t.Fatal("expected error on attach failure")
	}
	select {
	case obj := <-destroyed:
		if obj != 77 {
			t.Fatalf("expected destroy object 77, got %d", obj)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected eventManager.destroy cleanup after failed attach")
	}
}
