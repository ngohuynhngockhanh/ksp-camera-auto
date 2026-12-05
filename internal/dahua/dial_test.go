package dahua

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestDialUnreachableWrapsErrDialUnreachable confirms a TCP-level connect
// failure (nothing listening) is classified as ErrDialUnreachable — the
// signal camera.Open's KBVision port-fallback (37777 -> 8888) relies on to
// decide whether retrying on another port is worth it.
func TestDialUnreachableWrapsErrDialUnreachable(t *testing.T) {
	// Port 1 requires root to bind almost everywhere and nothing listens on
	// it in a test environment, so this fails fast (connection refused)
	// without needing any live device or fake server.
	_, err := Dial("127.0.0.1:1", "admin", "wrong", 2*time.Second)
	if err == nil {
		t.Fatal("expected a dial error")
	}
	if !errors.Is(err, ErrDialUnreachable) {
		t.Errorf("expected ErrDialUnreachable, got: %v", err)
	}
}

// startFakeLoginFailServer accepts exactly one DVRIP connection, replies to
// the realm request, then replies to the login request with an
// authentication-failed error code (header[8:12] = 0x01,0x00 per
// dvripErrString) — reproducing a real device rejecting bad credentials,
// with no network dependency beyond loopback.
func startFakeLoginFailServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		defer ln.Close()
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		// Realm request: read the 32-byte header, ignore contents.
		hdr := make([]byte, headerLen)
		if _, err := io.ReadFull(conn, hdr); err != nil {
			return
		}
		body := []byte("Realm:Login to TESTREALM\r\nRandom:1234\r\n\r\n")
		resp := make([]byte, headerLen)
		binary.LittleEndian.PutUint32(resp[4:8], uint32(len(body)))
		if _, err := conn.Write(append(resp, body...)); err != nil {
			return
		}

		// Login request: read header + its payload (chunk length).
		hdr2 := make([]byte, headerLen)
		if _, err := io.ReadFull(conn, hdr2); err != nil {
			return
		}
		chunk := binary.LittleEndian.Uint32(hdr2[4:8])
		if chunk > 0 {
			if _, err := io.CopyN(io.Discard, conn, int64(chunk)); err != nil {
				return
			}
		}
		// Failing login response: errCode at [8:12] = auth failed.
		loginResp := make([]byte, headerLen)
		loginResp[8], loginResp[9] = 0x01, 0x00
		_, _ = conn.Write(loginResp)
	}()
	return ln.Addr().String()
}

// TestDialLoginFailureNotWrappedAsUnreachable confirms a bad-credentials
// login failure (TCP connect succeeded) is NOT classified as
// ErrDialUnreachable — otherwise camera.Open's port-fallback would retry a
// second port on a real auth failure, masking the actual problem.
func TestDialLoginFailureNotWrappedAsUnreachable(t *testing.T) {
	addr := startFakeLoginFailServer(t)
	_, err := Dial(addr, "admin", "wrongpass", 3*time.Second)
	if err == nil {
		t.Fatal("expected a login error")
	}
	if errors.Is(err, ErrDialUnreachable) {
		t.Errorf("login failure must not be classified as unreachable: %v", err)
	}
}

// TestDialNVRLoginSuccess0x080800 verifies that a Dahua NVR returning
// 0x080800 in header[8:12] (errCode[1]==0x08, errCode[2]==0x08) is accepted
// as a successful DVRIP login.
func TestDialNVRLoginSuccess0x080800(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		defer ln.Close()
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		hdr := make([]byte, headerLen)
		if _, err := io.ReadFull(conn, hdr); err != nil {
			return
		}
		body := []byte("Realm:Login to NVRREALM\r\nRandom:987654\r\n\r\n")
		resp := make([]byte, headerLen)
		binary.LittleEndian.PutUint32(resp[4:8], uint32(len(body)))
		_, _ = conn.Write(append(resp, body...))

		hdr2 := make([]byte, headerLen)
		if _, err := io.ReadFull(conn, hdr2); err != nil {
			return
		}
		chunk := binary.LittleEndian.Uint32(hdr2[4:8])
		if chunk > 0 {
			_, _ = io.CopyN(io.Discard, conn, int64(chunk))
		}
		loginResp := make([]byte, headerLen)
		loginResp[8], loginResp[9], loginResp[10] = 0x00, 0x08, 0x08
		binary.LittleEndian.PutUint32(loginResp[16:20], 99887766)
		_, _ = conn.Write(loginResp)
	}()
	c, err := Dial(ln.Addr().String(), "live", "inut123@", 3*time.Second)
	if err != nil {
		t.Fatalf("expected 0x080800 NVR login to succeed, got: %v", err)
	}
	defer c.Close()
}

// TestDialDVRIPv6WireHashValidation verifies that Dial sends the exact NetSDK
// DVRIP v6 digest payload (user&&H1+H2 where H2 = MD5_UPPER(user:random:gen1))
// over the wire, including a mixed-case username with '_' and '.'.
func TestDialDVRIPv6WireHashValidation(t *testing.T) {
	const (
		user     = "User_2.2"
		pass     = "PassWord!9"
		realm    = "Login to 0123456789abcdef0123456789abcdef"
		random   = "1234567890"
		wantWire = "User_2.2&&14C53B614B5C32D4BCEECE927439BF8BC3E8BBFDE802FD8DF9FC83303E13B208"
	)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	gotPayloadCh := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		// Step 1: read 0xa001 realm request and send realistic DVRIP v6 0xb0 challenge.
		hdr1 := make([]byte, headerLen)
		if _, err := io.ReadFull(conn, hdr1); err != nil {
			return
		}
		body := []byte("Realm:" + realm + "\r\nRandom:" + random + "\r\n\r\n")
		chal := make([]byte, headerLen+len(body))
		binary.BigEndian.PutUint32(chal[0:4], 0xb0010078)
		binary.LittleEndian.PutUint32(chal[4:8], uint32(len(body)))
		chal[8], chal[9], chal[10] = 0x01, 0x0e, 0x20
		chal[24] = 0x06 // DVRIP v6
		chal[31] = 0x02
		copy(chal[headerLen:], body)
		if _, err := conn.Write(chal); err != nil {
			return
		}

		// Step 2: read 0xa005 login frame and validate BOTH H1 and H2 strictly.
		hdr2 := make([]byte, headerLen)
		if _, err := io.ReadFull(conn, hdr2); err != nil {
			return
		}
		n := binary.LittleEndian.Uint32(hdr2[4:8])
		payload := make([]byte, n)
		if _, err := io.ReadFull(conn, payload); err != nil {
			return
		}
		gotPayloadCh <- string(payload)

		resp := make([]byte, headerLen)
		resp[0] = 0xb0
		if string(payload) == wantWire {
			resp[8], resp[9] = 0x00, 0x08
			binary.LittleEndian.PutUint32(resp[16:20], 0x12345678)
		} else {
			resp[8], resp[9] = 0x01, 0x00
		}
		_, _ = conn.Write(resp)
	}()

	c, err := Dial(ln.Addr().String(), user, pass, 3*time.Second)
	if err != nil {
		t.Fatalf("Dial failed on DVRIP v6 server: %v", err)
	}
	defer c.Close()

	if got := <-gotPayloadCh; got != wantWire {
		t.Fatalf("wire login payload =\n  %q\nwant:\n  %q", got, wantWire)
	}
}

// TestDialAccountLockedParsesLockLeftTime verifies that a 0xb0 0x01 0x04
// account-locked response preserves the body's LockLeftTime:<N> in both the
// typed AccountLockedError and the formatted error message while keeping
// errors.Is(err, ErrAccountLocked) true and ErrDialUnreachable false.
func TestDialAccountLockedParsesLockLeftTime(t *testing.T) {
	cases := []struct {
		name     string
		body     []byte
		wantDur  time.Duration
		wantSub  string
		wantAsOK bool
	}{
		{
			name:     "lock_left_1474s",
			body:     []byte("LockLeftTime:1474\r\n"),
			wantDur:  1474 * time.Second,
			wantSub:  "LockLeftTime: 1474s",
			wantAsOK: true,
		},
		{
			name:     "nul_prefixed_body",
			body:     []byte("DVR\x00LockLeftTime:900\r\n"),
			wantDur:  900 * time.Second,
			wantSub:  "LockLeftTime: 900s",
			wantAsOK: true,
		},
		{
			name:     "empty_body",
			body:     nil,
			wantDur:  0,
			wantSub:  "account locked",
			wantAsOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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

				hdr1 := make([]byte, headerLen)
				if _, err := io.ReadFull(conn, hdr1); err != nil {
					return
				}
				realmBody := []byte("Realm:Login to LOCKTEST\r\nRandom:9999\r\n\r\n")
				chal := make([]byte, headerLen+len(realmBody))
				chal[0] = 0xb0
				binary.LittleEndian.PutUint32(chal[4:8], uint32(len(realmBody)))
				copy(chal[headerLen:], realmBody)
				if _, err := conn.Write(chal); err != nil {
					return
				}

				hdr2 := make([]byte, headerLen)
				if _, err := io.ReadFull(conn, hdr2); err != nil {
					return
				}
				if chunk := binary.LittleEndian.Uint32(hdr2[4:8]); chunk > 0 {
					_, _ = io.CopyN(io.Discard, conn, int64(chunk))
				}

				lockedResp := make([]byte, headerLen+len(tc.body))
				lockedResp[0] = 0xb0
				binary.LittleEndian.PutUint32(lockedResp[4:8], uint32(len(tc.body)))
				lockedResp[8], lockedResp[9] = 0x01, 0x04
				copy(lockedResp[headerLen:], tc.body)
				_, _ = conn.Write(lockedResp)
			}()

			_, err = Dial(ln.Addr().String(), "User_2.2", "wrong", 3*time.Second)
			if err == nil {
				t.Fatal("expected account locked error")
			}
			if !errors.Is(err, ErrAccountLocked) {
				t.Fatalf("expected ErrAccountLocked, got: %v", err)
			}
			if errors.Is(err, ErrDialUnreachable) {
				t.Fatalf("account locked must not wrap ErrDialUnreachable: %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantSub)
			}
			var lockedErr *AccountLockedError
			gotAs := errors.As(err, &lockedErr)
			if gotAs != tc.wantAsOK {
				t.Fatalf("errors.As(AccountLockedError) = %v, want %v (err=%v)", gotAs, tc.wantAsOK, err)
			}
			if gotAs && lockedErr.LockLeftTime != tc.wantDur {
				t.Fatalf("LockLeftTime = %v, want %v", lockedErr.LockLeftTime, tc.wantDur)
			}
		})
	}
}

// startCountingLoginErrServer serves repeated DVRIP handshakes, incrementing
// loginAttempts for every 0xa005 login frame received and replying with
// (errHi, errLo) + errBody.
func startCountingLoginErrServer(t *testing.T, errHi, errLo byte, errBody []byte) (addr string, loginAttempts *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var count atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				hdr1 := make([]byte, headerLen)
				if _, err := io.ReadFull(c, hdr1); err != nil {
					return
				}
				realmBody := []byte("Realm:Login to COUNTLOCK\r\nRandom:424242\r\n\r\n")
				chal := make([]byte, headerLen+len(realmBody))
				chal[0] = 0xb0
				binary.LittleEndian.PutUint32(chal[4:8], uint32(len(realmBody)))
				copy(chal[headerLen:], realmBody)
				if _, err := c.Write(chal); err != nil {
					return
				}

				hdr2 := make([]byte, headerLen)
				if _, err := io.ReadFull(c, hdr2); err != nil {
					return
				}
				if hdr2[0] == 0xa0 && hdr2[1] == 0x05 {
					count.Add(1)
				}
				if chunk := binary.LittleEndian.Uint32(hdr2[4:8]); chunk > 0 {
					_, _ = io.CopyN(io.Discard, c, int64(chunk))
				}

				resp := make([]byte, headerLen+len(errBody))
				resp[0] = 0xb0
				binary.LittleEndian.PutUint32(resp[4:8], uint32(len(errBody)))
				resp[8], resp[9] = errHi, errLo
				copy(resp[headerLen:], errBody)
				_, _ = c.Write(resp)
			}(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String(), &count
}

// TestZeroDuplicateLoginAttemptsOnAuthFailureAndLockout proves that a single
// Dial, OpenRealPlay, RealPlayPool.Open (fresh and pathBOnly), KBVision
// port-fallback helper (37777 -> 8888), or GetSnapshot call sends STRICTLY
// ONE login attempt on ErrAuthFailed (0x01 0x00) or ErrAccountLocked (0x01 0x04),
// never triggering fallback retries that burn NVR lockout slots.
func TestZeroDuplicateLoginAttemptsOnAuthFailureAndLockout(t *testing.T) {
	modes := []struct {
		name    string
		errHi   byte
		errLo   byte
		errBody []byte
		wantErr error
	}{
		{
			name:    "auth_failed_wrong_password",
			errHi:   0x01,
			errLo:   0x00,
			wantErr: ErrAuthFailed,
		},
		{
			name:    "account_locked_with_lock_left",
			errHi:   0x01,
			errLo:   0x04,
			errBody: []byte("LockLeftTime:1474\r\n"),
			wantErr: ErrAccountLocked,
		},
	}

	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			addr, attempts := startCountingLoginErrServer(t, m.errHi, m.errLo, m.errBody)
			host, portStr, _ := net.SplitHostPort(addr)
			realPort, _ := strconv.Atoi(portStr)

			// Custom dialer that redirects port 37777 to our fake server and fails loudly
			// if KBVision fallback port 8888 is ever touched!
			var dial8888 atomic.Int32
			interceptDial := func(ctx context.Context, network, target string) (net.Conn, error) {
				_, p, _ := net.SplitHostPort(target)
				if p == "8888" {
					dial8888.Add(1)
				}
				return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, addr)
			}
			dialOpts := DialOptions{Dial: interceptDial, Timeout: 2 * time.Second}

			// 1. DialWithOptions
			attempts.Store(0)
			dial8888.Store(0)
			if _, err := DialWithOptions(context.Background(), "127.0.0.1", 37777, "User_2.2", "bad", dialOpts); !errors.Is(err, m.wantErr) {
				t.Fatalf("DialWithOptions: err=%v, want %v", err, m.wantErr)
			}
			if got := attempts.Load(); got != 1 {
				t.Fatalf("DialWithOptions login attempts = %d, want 1", got)
			}

			// 2. OpenRealPlay
			attempts.Store(0)
			if _, err := OpenRealPlay(context.Background(), "127.0.0.1", 37777, "User_2.2", "bad", 0, 0, dialOpts); !errors.Is(err, m.wantErr) {
				t.Fatalf("OpenRealPlay: err=%v, want %v", err, m.wantErr)
			}
			if got := attempts.Load(); got != 1 {
				t.Fatalf("OpenRealPlay login attempts = %d, want 1", got)
			}

			// 3. RealPlayPool.Open (fresh slot on port 37777)
			pool := NewRealPlayPool()
			defer pool.Close()
			attempts.Store(0)
			dial8888.Store(0)
			if _, _, err := pool.Open(context.Background(), "127.0.0.1", 37777, "User_2.2", "bad", 0, 0, dialOpts); !errors.Is(err, m.wantErr) {
				t.Fatalf("RealPlayPool.Open (fresh): err=%v, want %v", err, m.wantErr)
			}
			if got := attempts.Load(); got != 1 || dial8888.Load() != 0 {
				t.Fatalf("RealPlayPool.Open (fresh): loginAttempts=%d dial8888=%d, want 1 and 0", got, dial8888.Load())
			}

			// 4. RealPlayPool.Open with slot.pathBOnly = true on port 37777
			slot, ok := pool.getSlot(makePoolKey("127.0.0.1", 37777, "User_2.2", "bad"))
			if !ok {
				t.Fatal("expected pool slot")
			}
			slot.dialMu.Lock()
			slot.pathBOnly = true
			slot.dialMu.Unlock()
			attempts.Store(0)
			dial8888.Store(0)
			if _, _, err := pool.Open(context.Background(), "127.0.0.1", 37777, "User_2.2", "bad", 0, 0, dialOpts); !errors.Is(err, m.wantErr) {
				t.Fatalf("RealPlayPool.Open (pathBOnly): err=%v, want %v", err, m.wantErr)
			}
			if got := attempts.Load(); got != 1 || dial8888.Load() != 0 {
				t.Fatalf("RealPlayPool.Open (pathBOnly): loginAttempts=%d dial8888=%d, want 1 and 0", got, dial8888.Load())
			}

			// 5. GetSnapshot(channel=0) must NOT fall through to CGI/RTSP on auth/lockout.
			attempts.Store(0)
			if _, err := GetSnapshot(context.Background(), host, realPort, "User_2.2", "bad", 0, 2*time.Second); !errors.Is(err, m.wantErr) {
				t.Fatalf("GetSnapshot: err=%v, want %v", err, m.wantErr)
			}
			if got := attempts.Load(); got != 1 {
				t.Fatalf("GetSnapshot login attempts = %d, want 1", got)
			}
		})
	}
}

// TestKBVisionFallbackPropagatesPort8888AuthAndLockout verifies that when port
// 37777 is unreachable (ErrDialUnreachable) and KBVision fallback port 8888
// responds with ErrAuthFailed or AccountLockedError (LockLeftTime), the fallback
// helpers surface the auth/lockout error instead of masking it as
// ErrDialUnreachable, and make strictly 1 login attempt.
func TestKBVisionFallbackPropagatesPort8888AuthAndLockout(t *testing.T) {
	modes := []struct {
		name        string
		errHi       byte
		errLo       byte
		errBody     []byte
		wantErr     error
		wantLockDur time.Duration
	}{
		{
			name:    "port_8888_wrong_password",
			errHi:   0x01,
			errLo:   0x00,
			wantErr: ErrAuthFailed,
		},
		{
			name:        "port_8888_account_locked",
			errHi:       0x01,
			errLo:       0x04,
			errBody:     []byte("LockLeftTime:1474\r\n"),
			wantErr:     ErrAccountLocked,
			wantLockDur: 1474 * time.Second,
		},
	}

	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			addr, attempts := startCountingLoginErrServer(t, m.errHi, m.errLo, m.errBody)

			splitDial := func(ctx context.Context, network, target string) (net.Conn, error) {
				_, p, _ := net.SplitHostPort(target)
				if p == "37777" {
					return nil, errors.New("connection refused on 37777")
				}
				if p == "8888" {
					return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, addr)
				}
				return nil, errors.New("unexpected port " + p)
			}
			dialOpts := DialOptions{Dial: splitDial, Timeout: 2 * time.Second}

			checkErr := func(label string, err error) {
				t.Helper()
				if !errors.Is(err, m.wantErr) {
					t.Fatalf("%s: err=%v, want %v", label, err, m.wantErr)
				}
				if errors.Is(err, ErrDialUnreachable) {
					t.Fatalf("%s: port 8888 auth/lockout must NOT be masked as ErrDialUnreachable: %v", label, err)
				}
				if m.wantLockDur > 0 {
					var locked *AccountLockedError
					if !errors.As(err, &locked) || locked.LockLeftTime != m.wantLockDur {
						t.Fatalf("%s: expected LockLeftTime=%v, got err=%v", label, m.wantLockDur, err)
					}
				}
				if got := attempts.Load(); got != 1 {
					t.Fatalf("%s: login attempts = %d, want 1", label, got)
				}
			}

			// 1. dialDahuaWithKBVisionFallback
			attempts.Store(0)
			_, usedPort, err := dialDahuaWithKBVisionFallback(context.Background(), "127.0.0.1", 37777, "User_2.2", "bad", dialOpts)
			if usedPort != kbvisionFallbackPort {
				t.Fatalf("dialDahuaWithKBVisionFallback usedPort=%d, want %d", usedPort, kbvisionFallbackPort)
			}
			checkErr("dialDahuaWithKBVisionFallback", err)

			// 2. openRealPlayWithKBVisionFallback
			attempts.Store(0)
			_, usedPort, err = openRealPlayWithKBVisionFallback(context.Background(), "127.0.0.1", 37777, "User_2.2", "bad", 0, 0, dialOpts)
			if usedPort != kbvisionFallbackPort {
				t.Fatalf("openRealPlayWithKBVisionFallback usedPort=%d, want %d", usedPort, kbvisionFallbackPort)
			}
			checkErr("openRealPlayWithKBVisionFallback", err)

			// 3. RealPlayPool.Open (fresh + pathBOnly)
			pool := NewRealPlayPool()
			defer pool.Close()
			attempts.Store(0)
			_, _, err = pool.Open(context.Background(), "127.0.0.1", 37777, "User_2.2", "bad", 0, 0, dialOpts)
			checkErr("RealPlayPool.Open(fresh)", err)

			slot, _ := pool.getSlot(makePoolKey("127.0.0.1", 37777, "User_2.2", "bad"))
			slot.dialMu.Lock()
			slot.pathBOnly = true
			slot.dialMu.Unlock()
			attempts.Store(0)
			_, _, err = pool.Open(context.Background(), "127.0.0.1", 37777, "User_2.2", "bad", 0, 0, dialOpts)
			checkErr("RealPlayPool.Open(pathBOnly)", err)
		})
	}
}
