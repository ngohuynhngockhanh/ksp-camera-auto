package tiandy

import (
	"bufio"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseNVSSAlarmLine(t *testing.T) {
	cases := []struct {
		name       string
		line       string
		wantOK     bool
		wantType   string
		wantCh     int
		wantActive bool
	}{
		{
			name:       "proxy videoloss inactive",
			line:       "PROXY\tINNER\tALARM\tVIDEOLOST\t0\t0",
			wantOK:     true,
			wantType:   "VIDEOLOST",
			wantCh:     0,
			wantActive: false,
		},
		{
			name:       "ip prefixed motion active",
			line:       "10.1.1.219\tIP\tINNER\tALARM\tMD\t2\t1",
			wantOK:     true,
			wantType:   "MD",
			wantCh:     2,
			wantActive: true,
		},
		{
			name:       "bare smd alarm area with extra metadata",
			line:       "INNER\tALARM\tSMD_ALARM_AREA\t1\t1\tperson",
			wantOK:     true,
			wantType:   "SMD_ALARM_AREA",
			wantCh:     1,
			wantActive: true,
		},
		{
			name:   "non-alarm command ignored",
			line:   "10.1.1.219\tIP\tINNER\tCMDID\t58",
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev, ok := ParseNVSSAlarmLine(strings.Split(tc.line, "\t"))
			if ok != tc.wantOK {
				t.Fatalf("ok=%v want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if ev.Type != tc.wantType || ev.Channel != tc.wantCh || ev.Active != tc.wantActive {
				t.Fatalf("got %+v, want type=%s ch=%d active=%v", ev, tc.wantType, tc.wantCh, tc.wantActive)
			}
			if ev.RawLine != tc.line {
				t.Fatalf("RawLine=%q want %q", ev.RawLine, tc.line)
			}
		})
	}
}

func encodeNVSSCmdFallbackLen(seq uint16, lines ...[]string) []byte {
	var sb strings.Builder
	for _, fields := range lines {
		sb.WriteString(strings.Join(fields, "\t"))
		sb.WriteString("\n\n\n")
	}
	payload := []byte(sb.String())
	pkt := make([]byte, nvssHeaderLen+len(payload))
	binary.LittleEndian.PutUint32(pkt[0:4], nvssMagicCmd)
	binary.LittleEndian.PutUint16(pkt[4:6], seq)
	binary.LittleEndian.PutUint16(pkt[6:8], 0) // Force hdr[16:20] fallback length path!
	binary.LittleEndian.PutUint32(pkt[16:20], uint32(len(payload)))
	copy(pkt[nvssHeaderLen:], payload)
	return pkt
}

func TestSubscribeNVSSAlarms_TwoStepLoginHeartbeatsAndAlarms(t *testing.T) {
	origHB := nvssEventHeartbeatInterval
	nvssEventHeartbeatInterval = 35 * time.Millisecond
	t.Cleanup(func() { nvssEventHeartbeatInterval = origHB })

	const wantUser = "Admin"
	const wantPass = "tiandyPass!"
	cryptKey := []byte("SALT1234")
	b64Key := base64.StdEncoding.EncodeToString(cryptKey)

	uSum := md5.Sum(append([]byte(strings.ToLower(wantUser)), cryptKey...))
	pSum := md5.Sum(append([]byte(wantPass), cryptKey...))
	wantHU := base64.StdEncoding.EncodeToString(uSum[:])
	wantHP := base64.StdEncoding.EncodeToString(pSum[:])

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var (
		step1Seen     atomic.Bool
		step2Authed   atomic.Bool
		gotHeartbeats atomic.Int32
	)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				magic, body, err := readNVSSPacket(br)
				if err != nil || magic != nvssMagicCmd {
					return
				}
				cmds := parseNVSSCommands(body)
				if len(cmds) == 0 {
					return
				}
				fields := cmds[0]
				if len(fields) < 10 || fields[3] != "LOGON" {
					return
				}
				// Step 1 uses flag "805306367"; Step 2 uses flag "1".
				if fields[9] == "805306367" {
					step1Seen.Store(true)
					resp := encodeNVSSCmd(1, []string{"127.0.0.1", "IP", "INNER", "LOGONFAILED", "3", "0", "0", b64Key})
					_, _ = c.Write(resp)
					return
				}
				if fields[4] != wantHU || fields[5] != wantHP {
					resp := encodeNVSSCmd(1, []string{"127.0.0.1", "IP", "INNER", "LOGONFAILED", "1"})
					_, _ = c.Write(resp)
					return
				}
				step2Authed.Store(true)
				_, _ = c.Write(encodeNVSSCmd(1, []string{"127.0.0.1", "IP", "INNER", "CMDID", "58"}))
				_, _ = c.Write(encodeNVSSCmd(2, []string{"127.0.0.1", "IP", "INNER", "LOGON", "FINISHED"}))

				// Push alarm 1 using normal hdr[6:8]-20 length.
				_, _ = c.Write(encodeNVSSCmd(3, []string{"127.0.0.1", "IP", "INNER", "ALARM", "MD", "0", "1"}))
				// Push alarms 2 & 3 batched in one packet using hdr[6:8]==0 -> hdr[16:20] fallback length!
				_, _ = c.Write(encodeNVSSCmdFallbackLen(4,
					[]string{"PROXY", "INNER", "ALARM", "SMD_ALARM_AREA", "1", "1"},
					[]string{"PROXY", "INNER", "ALARM", "VIDEOLOST", "0", "0"},
				))

				// Read 20B empty heartbeats until client closes.
				for {
					m, b, rerr := readNVSSPacket(br)
					if rerr != nil {
						return
					}
					if m == nvssMagicCmd && len(b) == 0 {
						gotHeartbeats.Add(1)
					}
				}
			}(conn)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	// Verify wrong password fails with ErrAuthFailed.
	if err := SubscribeNVSSAlarms(context.Background(), host, port, wantUser, "wrongpass", nil, nil); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed for bad password, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu     sync.Mutex
		events []AlarmEvent
	)
	gotThree := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		errCh <- SubscribeNVSSAlarms(ctx, host, port, wantUser, wantPass, nil, func(ev AlarmEvent) {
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
		t.Fatal("timed out waiting for 3 Tiandy NVSS alarms")
	}

	dl := time.Now().Add(1 * time.Second)
	for gotHeartbeats.Load() == 0 && time.Now().Before(dl) {
		time.Sleep(15 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SubscribeNVSSAlarms did not stop on cancel")
	}

	if !step1Seen.Load() || !step2Authed.Load() {
		t.Fatalf("expected 2-step salted login, step1=%v step2=%v", step1Seen.Load(), step2Authed.Load())
	}
	if gotHeartbeats.Load() < 1 {
		t.Fatalf("expected >=1 20B heartbeat packet, got %d", gotHeartbeats.Load())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(events))
	}
	if events[0].Type != "MD" || events[0].Channel != 0 || !events[0].Active {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if events[1].Type != "SMD_ALARM_AREA" || events[1].Channel != 1 || !events[1].Active {
		t.Fatalf("unexpected event[1]: %+v", events[1])
	}
	if events[2].Type != "VIDEOLOST" || events[2].Channel != 0 || events[2].Active {
		t.Fatalf("unexpected event[2]: %+v", events[2])
	}
}
