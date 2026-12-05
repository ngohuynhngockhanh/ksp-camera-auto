package dahua

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

func TestOpenPassiveSubChannelProxiedPrivateIPFallback(t *testing.T) {
	cases := []struct {
		name      string
		addObjIP  string
		addObjPrt int
	}{
		{"rfc1918_192_168", "192.168.1.108", 37777},
		{"rfc1918_10", "10.0.0.55", 37777},
		{"loopback", "127.0.0.1", 37777},
		{"unspecified", "0.0.0.0", 37777},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			defer ln.Close()
			realHost, realPortStr, _ := net.SplitHostPort(ln.Addr().String())
			realPort, _ := strconv.Atoi(realPortStr)

			var mu sync.Mutex
			var dialedAddrs []string
			wantAddr := net.JoinHostPort("public-nvr.example", strconv.Itoa(realPort))
			dialFn := func(ctx context.Context, network, addr string) (net.Conn, error) {
				mu.Lock()
				dialedAddrs = append(dialedAddrs, addr)
				mu.Unlock()
				if addr == wantAddr {
					return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, net.JoinHostPort(realHost, realPortStr))
				}
				return nil, &net.OpError{Op: "dial", Net: network, Err: context.DeadlineExceeded}
			}

			done := make(chan struct{})
			go func() {
				defer close(done)
				c1, err := ln.Accept()
				if err != nil {
					return
				}
				defer c1.Close()
				_, _, _ = readDVRIPFrame(c1, time.Now().Add(2*time.Second))
				rb := []byte("Realm:Login to PROXIEDNVR\r\nRandom:2222\r\n\r\n")
				r := make([]byte, headerLen+len(rb))
				r[0] = 0xb0
				binary.LittleEndian.PutUint32(r[4:8], uint32(len(rb)))
				copy(r[headerLen:], rb)
				_, _ = c1.Write(r)
				_, _, _ = readDVRIPFrame(c1, time.Now().Add(2*time.Second))
				lr := make([]byte, headerLen)
				lr[0] = 0xb0
				lr[8], lr[9] = 0x00, 0x08
				binary.LittleEndian.PutUint32(lr[16:20], 77)
				_, _ = c1.Write(lr)

				// AddObject returns private/loopback/unspecified LAN IP + internal port.
				_, _, _ = readDVRIPFrame(c1, time.Now().Add(2*time.Second))
				_ = writeF4(c1, []byte(fmt.Sprintf("TransactionID:1\r\nIP:%s\r\nPort:%d\r\nConnectionID:99\r\n\r\n", tc.addObjIP, tc.addObjPrt)), 2*time.Second)

				// Accept 2nd TCP sub-channel on the SAME listener (control host:port!).
				c2, err := ln.Accept()
				if err != nil {
					return
				}
				defer c2.Close()
				_, _, _ = readDVRIPFrame(c2, time.Now().Add(2*time.Second))
				_ = writeF4(c2, []byte("TransactionID:0\r\nResult:true\r\n\r\n"), 2*time.Second)

				// Monitor.General
				_, _, _ = readDVRIPFrame(c1, time.Now().Add(2*time.Second))
				_ = writeF4(c1, []byte("TransactionID:2\r\nResult:true\r\n\r\n"), 2*time.Second)

				for i := 0; i < 4; i++ {
					hdr, _, err := readDVRIPFrame(c1, time.Now().Add(1*time.Second))
					if err != nil {
						return
					}
					if hdr[0] == 0xf4 {
						_ = writeF4(c1, []byte("Result:true\r\n\r\n"), 2*time.Second)
					}
				}
			}()

			sess, err := OpenRealPlay(context.Background(), "public-nvr.example", realPort, "admin", "pass", 0, 0, DialOptions{
				Dial:    dialFn,
				Proxied: true,
				Timeout: 3 * time.Second,
			})
			if err != nil {
				t.Fatalf("OpenRealPlay proxied failed: %v", err)
			}
			if sess.Path() != RealPlayPathA {
				t.Fatalf("expected Path A, got %s", sess.Path())
			}
			_ = sess.Close()
			<-done

			mu.Lock()
			defer mu.Unlock()
			if len(dialedAddrs) != 2 {
				t.Fatalf("expected 2 dials (control + sub-channel), got %v", dialedAddrs)
			}
			for i, a := range dialedAddrs {
				if a != wantAddr {
					t.Fatalf("dial[%d] = %q, want %q (must fall back from private AddObject %s:%d)", i, a, wantAddr, tc.addObjIP, tc.addObjPrt)
				}
			}
		})
	}
}

func TestRealPlayPoolSeparatesSlotsByProxyKey(t *testing.T) {
	srv := newMultiChMockNVR(t)
	host, port := srv.hostPort()

	pool := NewRealPlayPool()
	defer pool.Close()

	keyA := proxy.KeyHash("http://inut:pass@proxy.example:50011")
	keyB := proxy.KeyHash("http://inut:pass@proxy.example:50012")

	s1, _, err := pool.Open(context.Background(), host, port, "admin", "pass", 0, 0, DialOptions{
		Proxied:  true,
		ProxyKey: keyA,
		Timeout:  3 * time.Second,
	})
	if err != nil {
		t.Fatalf("open with proxy A: %v", err)
	}
	defer s1.Close()

	// Same proxy key reuses the pooled control connection.
	s2, _, err := pool.Open(context.Background(), host, port, "admin", "pass", 1, 0, DialOptions{
		Proxied:  true,
		ProxyKey: keyA,
		Timeout:  3 * time.Second,
	})
	if err != nil {
		t.Fatalf("open ch1 with proxy A: %v", err)
	}
	defer s2.Close()
	if got := pool.ActiveControlConns(); got != 1 {
		t.Fatalf("expected 1 pooled control conn for same proxy key, got %d", got)
	}

	// Changing proxy key MUST NOT reuse the stale control connection!
	s3, _, err := pool.Open(context.Background(), host, port, "admin", "pass", 0, 0, DialOptions{
		Proxied:  true,
		ProxyKey: keyB,
		Timeout:  3 * time.Second,
	})
	if err != nil {
		t.Fatalf("open with proxy B: %v", err)
	}
	defer s3.Close()
	if got := pool.ActiveControlConns(); got != 2 {
		t.Fatalf("expected 2 distinct pooled control conns across proxy A & B, got %d", got)
	}
}
