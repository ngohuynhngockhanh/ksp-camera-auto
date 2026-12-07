package xiongmai

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseAlarmInfo(t *testing.T) {
	ev, ok := ParseAlarmInfo(map[string]any{
		"Name":      "AlarmInfo",
		"SessionID": "0x0000001A",
		"AlarmInfo": map[string]any{
			"Channel":   float64(3),
			"Event":     "HumanDectionNVRNew",
			"Status":    "Start",
			"StartTime": "2026-12-08 02:45:10",
			"Descrip":   "Zone1",
		},
	})
	if !ok {
		t.Fatal("expected ok=true")
	}
	if ev.Event != "HumanDectionNVRNew" || ev.Status != "Start" || ev.Channel != 3 || ev.StartTime != "2026-12-08 02:45:10" {
		t.Fatalf("unexpected AlarmEvent: %+v", ev)
	}
	if ev.Time.Year() != 2026 || ev.Time.Minute() != 45 {
		t.Fatalf("unexpected parsed Time: %v", ev.Time)
	}
	if ev.Ext["Descrip"] != "Zone1" {
		t.Fatalf("expected Ext[Descrip]=Zone1, got %+v", ev.Ext)
	}
}

func writeFakeSofiaJSON(w io.Writer, sessID, seq uint32, msgID uint16, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	body := append(raw, '\n', 0x00)
	_, err = w.Write(encodeSofiaPacket(sessID, seq, msgID, body))
	return err
}

func writeFakeSofiaMultiPacket(w io.Writer, sessID, seq uint32, msgID uint16, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	body := append(raw, '\n', 0x00)
	mid := len(body) / 2
	chunks := [][]byte{body[:mid], body[mid:]}
	for i, ch := range chunks {
		pkt := make([]byte, sofiaHeaderLen+len(ch))
		pkt[0] = 0xFF
		pkt[1] = 0x01
		binary.LittleEndian.PutUint32(pkt[4:8], sessID)
		binary.LittleEndian.PutUint32(pkt[8:12], seq)
		pkt[12] = byte(len(chunks)) // TotalPacket
		pkt[13] = byte(i)           // CurPacket
		binary.LittleEndian.PutUint16(pkt[14:16], msgID)
		binary.LittleEndian.PutUint32(pkt[16:20], uint32(len(ch)))
		copy(pkt[sofiaHeaderLen:], ch)
		if _, err := w.Write(pkt); err != nil {
			return err
		}
	}
	return nil
}

func TestSubscribeAlarms_GuardAlarmKeepAliveAndUnguard(t *testing.T) {
	origKA := sofiaAlarmKeepAliveOverride
	sofiaAlarmKeepAliveOverride = 35 * time.Millisecond
	t.Cleanup(func() { sofiaAlarmKeepAliveOverride = origKA })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var (
		gotGuard     atomic.Bool
		gotKeepAlive atomic.Int32
		gotUnguard   atomic.Bool
		gotLogout    atomic.Bool
		doneCh       = make(chan struct{})
	)

	go func() {
		defer close(doneCh)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		const sessID uint32 = 0x1A
		const sessHex = "0x0000001A"

		for {
			hdr, err := readSofiaHeader(conn)
			if err != nil {
				return
			}
			body := make([]byte, hdr.DataLength)
			if hdr.DataLength > 0 {
				if _, err := io.ReadFull(conn, body); err != nil {
					return
				}
			}

			switch hdr.MessageID {
			case MsgLoginReq:
				_ = writeFakeSofiaJSON(conn, sessID, hdr.SequenceNumber, MsgLoginRsp, map[string]any{
					"Ret":           RetOK,
					"SessionID":     sessHex,
					"ChannelNum":    16,
					"AliveInterval": 20,
					"DeviceType":    "NVR",
				})

			case MsgGuardReq:
				gotGuard.Store(true)
				_ = writeFakeSofiaJSON(conn, sessID, hdr.SequenceNumber, MsgGuardRsp, map[string]any{
					"Ret":       RetOK,
					"SessionID": sessHex,
				})
				// Push Event 1: standard single-packet AlarmInfo.
				_ = writeFakeSofiaJSON(conn, sessID, 0, MsgAlarmReq, map[string]any{
					"Name":      "AlarmInfo",
					"SessionID": sessHex,
					"AlarmInfo": map[string]any{
						"Channel":   0,
						"Event":     "VideoMotion",
						"Status":    "Start",
						"StartTime": "2026-12-08 02:45:00",
					},
				})
				// Push Event 2: multi-packet fragmented AlarmInfo.
				_ = writeFakeSofiaMultiPacket(conn, sessID, 0, MsgAlarmReq, map[string]any{
					"Name":      "AlarmInfo",
					"SessionID": sessHex,
					"AlarmInfo": map[string]any{
						"Channel":   5,
						"Event":     "HumanDectionNVRNew",
						"Status":    "Stop",
						"StartTime": "2026-12-08 02:45:03",
						"Descrip":   "Driveway",
					},
				})

			case MsgKeepAliveReq:
				gotKeepAlive.Add(1)
				_ = writeFakeSofiaJSON(conn, sessID, hdr.SequenceNumber, MsgKeepAliveRsp, map[string]any{
					"Name":      "KeepAlive",
					"Ret":       RetOK,
					"SessionID": sessHex,
				})

			case MsgUnguardReq:
				gotUnguard.Store(true)
				_ = writeFakeSofiaJSON(conn, sessID, hdr.SequenceNumber, MsgUnguardRsp, map[string]any{
					"Ret":       RetOK,
					"SessionID": sessHex,
				})

			case MsgLogoutReq:
				gotLogout.Store(true)
				return
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	cli := New(host, port, "admin", "secret", 3*time.Second)
	defer cli.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu     sync.Mutex
		events []AlarmEvent
	)
	gotTwo := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		errCh <- cli.SubscribeAlarms(ctx, func(ev AlarmEvent) {
			mu.Lock()
			events = append(events, ev)
			n := len(events)
			mu.Unlock()
			if n == 2 {
				close(gotTwo)
			}
		})
	}()

	select {
	case <-gotTwo:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for 2 Xiongmai alarms")
	}

	dl := time.Now().Add(1 * time.Second)
	for gotKeepAlive.Load() == 0 && time.Now().Before(dl) {
		time.Sleep(15 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SubscribeAlarms did not stop on cancel")
	}

	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive UNGUARD + LOGOUT")
	}

	if !gotGuard.Load() || !gotUnguard.Load() || !gotLogout.Load() {
		t.Fatalf("expected guard+unguard+logout, got guard=%v unguard=%v logout=%v", gotGuard.Load(), gotUnguard.Load(), gotLogout.Load())
	}
	if gotKeepAlive.Load() < 1 {
		t.Fatalf("expected >=1 KeepAlive (1006), got %d", gotKeepAlive.Load())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}
	if events[0].Event != "VideoMotion" || events[0].Status != "Start" || events[0].Channel != 0 {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if events[1].Event != "HumanDectionNVRNew" || events[1].Status != "Stop" || events[1].Channel != 5 || events[1].Ext["Descrip"] != "Driveway" {
		t.Fatalf("unexpected event[1]: %+v", events[1])
	}
}

func TestSubscribeAlarms_GuardRejected(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			hdr, err := readSofiaHeader(conn)
			if err != nil {
				return
			}
			body := make([]byte, hdr.DataLength)
			if hdr.DataLength > 0 {
				_, _ = io.ReadFull(conn, body)
			}
			switch hdr.MessageID {
			case MsgLoginReq:
				_ = writeFakeSofiaJSON(conn, 1, hdr.SequenceNumber, MsgLoginRsp, map[string]any{"Ret": RetOK, "SessionID": "0x00000001"})
			case MsgGuardReq:
				_ = writeFakeSofiaJSON(conn, 1, hdr.SequenceNumber, MsgGuardRsp, map[string]any{"Ret": RetNoPower, "SessionID": "0x00000001"})
				return
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	cli := New(host, port, "viewer", "pass", 3*time.Second)
	defer cli.Close()

	err = cli.SubscribeAlarms(context.Background(), nil)
	if !errors.Is(err, ErrAuthorityDenied) {
		t.Fatalf("expected ErrAuthorityDenied for Ret=107, got %v", err)
	}
}
