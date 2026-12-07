package hik

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func buildTestCommAlarm(alarmType uint32, ch1Based int) []byte {
	buf := make([]byte, 216)
	binary.BigEndian.PutUint32(buf[0:4], alarmType)
	if ch1Based >= 1 && ch1Based <= 16 {
		off := 88 + (ch1Based-1)*4
		binary.BigEndian.PutUint32(buf[off:off+4], 1)
	}
	return buf
}

func buildTestCommAlarmV30(alarmType uint32, channels []int) []byte {
	buf := make([]byte, 265)
	binary.BigEndian.PutUint32(buf[0:4], alarmType)
	for _, ch := range channels {
		if ch >= 1 && ch <= 64 {
			buf[168+ch-1] = 1
		}
	}
	return buf
}

func buildTestCommAlarmV40(alarmType uint32, channels []int, year uint16, mo, day, hr, mn, sec byte) []byte {
	buf := make([]byte, 140+len(channels)*4)
	binary.BigEndian.PutUint32(buf[0:4], alarmType)
	binary.BigEndian.PutUint16(buf[4:6], year)
	buf[6], buf[7], buf[8], buf[9], buf[10] = mo, day, hr, mn, sec
	binary.BigEndian.PutUint32(buf[12:16], uint32(len(channels)))
	for i, ch := range channels {
		binary.BigEndian.PutUint32(buf[140+i*4:140+(i+1)*4], uint32(ch))
	}
	return buf
}

func buildTestCommAlarmRule(evEx uint16, ruleName string, ch byte) []byte {
	buf := make([]byte, 320)
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(buf)))
	binary.BigEndian.PutUint16(buf[14:16], evEx)
	copy(buf[16:48], []byte(ruleName))
	buf[314] = ch // NET_VCA_DEV_INFO.byChannel
	return buf
}

func TestParsePort8000AlarmPacket_AllFormats(t *testing.T) {
	// 1. COMM_ALARM (0x1100) motion on ch 3.
	evs, err := ParsePort8000AlarmPacket(CommAlarm, buildTestCommAlarm(3, 3))
	if err != nil {
		t.Fatalf("0x1100: %v", err)
	}
	if len(evs) != 1 || evs[0].EventType != "VMD" || evs[0].ChannelID != 3 {
		t.Fatalf("unexpected 0x1100 result: %+v", evs)
	}

	// 2. COMM_ALARM_V30 (0x4000) motion on channels 1 and 5.
	evs, err = ParsePort8000AlarmPacket(CommAlarmV30, buildTestCommAlarmV30(3, []int{1, 5}))
	if err != nil {
		t.Fatalf("0x4000: %v", err)
	}
	if len(evs) != 2 || evs[0].ChannelID != 1 || evs[1].ChannelID != 5 || evs[0].EventType != "VMD" {
		t.Fatalf("unexpected 0x4000 result: %+v", evs)
	}

	// 3. COMM_ALARM_V40 (0x4007) tamper detection on channel 2 with timestamp.
	evs, err = ParsePort8000AlarmPacket(CommAlarmV40, buildTestCommAlarmV40(6, []int{2}, 2026, 12, 8, 9, 10, 11))
	if err != nil {
		t.Fatalf("0x4007: %v", err)
	}
	if len(evs) != 1 || evs[0].EventType != "tamperdetection" || evs[0].ChannelID != 2 || evs[0].Time.Year() != 2026 || evs[0].Time.Hour() != 9 {
		t.Fatalf("unexpected 0x4007 result: %+v", evs)
	}

	// 4. COMM_ALARM_RULE (0x1102) line crossing with ruleName and channel 4.
	evs, err = ParsePort8000AlarmPacket(CommAlarmRule, buildTestCommAlarmRule(1, "GateLine1", 4))
	if err != nil {
		t.Fatalf("0x1102: %v", err)
	}
	if len(evs) != 1 || evs[0].EventType != "linedetection" || evs[0].RuleName != "GateLine1" || evs[0].ChannelID != 4 {
		t.Fatalf("unexpected 0x1102 result: %+v", evs)
	}
}

func writeFakeP8KResp(w io.Writer, status, checkSum, flags uint32, payload []byte) error {
	hdr := make([]byte, 16+len(payload))
	binary.BigEndian.PutUint32(hdr[0:4], uint32(16+len(payload)))
	binary.BigEndian.PutUint32(hdr[4:8], checkSum)
	binary.BigEndian.PutUint32(hdr[8:12], status)
	binary.BigEndian.PutUint32(hdr[12:16], flags)
	copy(hdr[16:], payload)
	_, err := w.Write(hdr)
	return err
}

func TestSubscribePort8000Alarms_FallbackPushKeepaliveLogout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var (
		gotV41       atomic.Bool
		gotV30       atomic.Bool
		gotKeepAlive atomic.Int32
		gotLogout    atomic.Bool
		logoutCh     = make(chan struct{})
	)
	var logoutOnce sync.Once

	// Fake Port 8000 server accepting login, V41 (rejected 13 -> fallback), V30 (accepted + pushes),
	// short-link keepalives, and logout.
	go func() {
		const challengeStr = "TESTCHALLENGE123"
		const saltStr = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		const userID uint32 = 0x00000101

		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var lenBuf [4]byte
				if _, err := io.ReadFull(c, lenBuf[:]); err != nil {
					return
				}
				totalLen := binary.BigEndian.Uint32(lenBuf[:])
				if totalLen < 32 || totalLen > 65536 {
					return
				}
				rest := make([]byte, totalLen-4)
				if _, err := io.ReadFull(c, rest); err != nil {
					return
				}
				cmd := binary.BigEndian.Uint32(rest[8:12]) // offset 0x0C in full header

				switch cmd {
				case p8kCmdLogin:
					// Step 1: decrypt client's RSA public key at payload[0x30:] (offset 36-4+0x30 = 80 in rest).
					pubDER := rest[32+0x30:]
					pub, err := x509.ParsePKCS1PublicKey(pubDER)
					if err != nil {
						return
					}
					encChallenge, err := rsa.EncryptPKCS1v15(rand.Reader, pub, []byte(challengeStr))
					if err != nil {
						return
					}
					step1Body := append(encChallenge, []byte(saltStr)...)
					// topByte = 0x03 (salted + SHA256), effectiveStatus = 99
					_ = writeFakeP8KResp(c, 0x03000063, 1000, 0, step1Body)

					// Step 2: read HMAC auth frame.
					if _, err := io.ReadFull(c, lenBuf[:]); err != nil {
						return
					}
					t2 := binary.BigEndian.Uint32(lenBuf[:])
					r2 := make([]byte, t2-4)
					if _, err := io.ReadFull(c, r2); err != nil {
						return
					}
					devInfo := make([]byte, 0x80)
					binary.BigEndian.PutUint32(devInfo[0:4], userID)
					copy(devInfo[4:20], []byte("EZVIZ-TEST-0001"))
					_ = writeFakeP8KResp(c, 1, 0, p8kDevVerV30, devInfo)

				case CmdSetupAlarmChanV41:
					gotV41.Store(true)
					// Reject V41 with status 13 (ErrUnsupported) to verify automatic fallback to 0x111000!
					_ = writeFakeP8KResp(c, 13, 0, 0, nil)

				case CmdSetupAlarmChan:
					gotV30.Store(true)
					_ = writeFakeP8KResp(c, 1, 0, 0, nil)
					// Push 3 distinct binary alarms on the persistent alarm socket.
					_ = writeFakeP8KResp(c, CommAlarmV30, 0, 0, buildTestCommAlarmV30(3, []int{2}))
					_ = writeFakeP8KResp(c, CommAlarmV40, 0, 0, buildTestCommAlarmV40(2, []int{3}, 2026, 12, 8, 12, 0, 0))
					_ = writeFakeP8KResp(c, CommAlarmRule, 0, 0, buildTestCommAlarmRule(4, "YardZone", 1))
					// Hold socket open until client closes.
					var buf [64]byte
					_, _ = c.Read(buf[:])

				case p8kCmdKeepAlive:
					gotKeepAlive.Add(1)
					_ = writeFakeP8KResp(c, 1, 0, 0, nil)

				case p8kCmdLogout:
					gotLogout.Store(true)
					_ = writeFakeP8KResp(c, 1, 0, 0, nil)
					logoutOnce.Do(func() { close(logoutCh) })
				}
			}(conn)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu     sync.Mutex
		events []Port8000AlarmEvent
	)
	gotThree := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		errCh <- SubscribePort8000Alarms(ctx, Port8000AlarmOptions{
			Host:              host,
			Port:              port,
			Username:          "admin",
			Password:          "verifcode",
			Timeout:           3 * time.Second,
			KeepAliveInterval: 35 * time.Millisecond,
		}, func(ev Port8000AlarmEvent) {
			mu.Lock()
			events = append(events, ev)
			n := len(events)
			mu.Unlock()
			if n == 3 {
				close(gotThree)
			}
		})
	}()

	select {
	case <-gotThree:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for 3 Port 8000 alarms")
	}

	// Wait for at least one keepalive tick.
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
		t.Fatal("SubscribePort8000Alarms did not stop on cancel")
	}

	select {
	case <-logoutCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected CmdLogout on exit")
	}

	if !gotV41.Load() || !gotV30.Load() {
		t.Fatalf("expected V41 probe + V30 fallback, got v41=%v v30=%v", gotV41.Load(), gotV30.Load())
	}
	if gotKeepAlive.Load() < 1 {
		t.Fatalf("expected >=1 keepalive, got %d", gotKeepAlive.Load())
	}
	if !gotLogout.Load() {
		t.Fatal("expected logout")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(events))
	}
	if events[0].Command != CommAlarmV30 || events[0].EventType != "VMD" || events[0].ChannelID != 2 {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if events[1].Command != CommAlarmV40 || events[1].EventType != "videoloss" || events[1].ChannelID != 3 {
		t.Fatalf("unexpected event[1]: %+v", events[1])
	}
	if events[2].Command != CommAlarmRule || events[2].EventType != "fielddetection" || events[2].RuleName != "YardZone" {
		t.Fatalf("unexpected event[2]: %+v", events[2])
	}
}
