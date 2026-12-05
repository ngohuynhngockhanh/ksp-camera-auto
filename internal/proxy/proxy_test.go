package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func boolPtr(b bool) *bool { return &b }

// startEchoTCP starts a local TCP server that prefixes every line with "ECHO:"
// and counts how many direct connections it received.
func startEchoTCP(t *testing.T, banner string) (addr string, hits *atomic.Int32, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	var count atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			count.Add(1)
			go func(conn net.Conn) {
				defer conn.Close()
				if banner != "" {
					_, _ = io.WriteString(conn, banner)
				}
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return ln.Addr().String(), &count, func() { _ = ln.Close() }
}

// startMockHTTPConnectProxy runs an HTTP (or HTTPS when tlsConf != nil) CONNECT
// proxy that replies with custom statusLine (e.g. "HTTP/1.1 200 OK").
func startMockHTTPConnectProxy(
	t *testing.T,
	tlsConf *tls.Config,
	wantUser, wantPass string,
	statusLine string,
	trailingAfterOK []byte,
) (addr string, connectCount *atomic.Int32, lastTarget *sync.Map, closeFn func()) {
	t.Helper()
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}
	var ln net.Listener = rawLn
	if tlsConf != nil {
		ln = tls.NewListener(rawLn, tlsConf)
	}
	if statusLine == "" {
		statusLine = "HTTP/1.1 200 OK"
	}
	var count atomic.Int32
	targets := &sync.Map{}
	expectedAuth := ""
	if wantUser != "" || wantPass != "" {
		expectedAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(wantUser+":"+wantPass))
	}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(cli net.Conn) {
				defer cli.Close()
				br := bufio.NewReader(cli)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				if req.Method != http.MethodConnect {
					_, _ = io.WriteString(cli, "HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n")
					return
				}
				if expectedAuth != "" && req.Header.Get("Proxy-Authorization") != expectedAuth {
					_, _ = io.WriteString(cli, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"test\"\r\nContent-Length: 0\r\n\r\n")
					return
				}
				target := req.Host
				targets.Store("last", target)
				up, err := net.DialTimeout("tcp", target, 3*time.Second)
				if err != nil {
					_, _ = io.WriteString(cli, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
					return
				}
				defer up.Close()
				count.Add(1)
				reply := statusLine + "\r\n\r\n"
				if len(trailingAfterOK) > 0 {
					reply += string(trailingAfterOK)
				}
				if _, err := io.WriteString(cli, reply); err != nil {
					return
				}
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					_, _ = io.Copy(up, br)
					if tc, ok := up.(*net.TCPConn); ok {
						_ = tc.CloseWrite()
					}
				}()
				go func() {
					defer wg.Done()
					_, _ = io.Copy(cli, up)
				}()
				wg.Wait()
			}(c)
		}
	}()
	return ln.Addr().String(), &count, targets, func() { _ = ln.Close() }
}

type socks5Observation struct {
	mu      sync.Mutex
	atyp    byte
	host    string
	port    uint16
	authed  bool
	dialCnt int
}

func startMockSOCKS5Proxy(t *testing.T, wantUser, wantPass string, dialOverride string) (addr string, obs *socks5Observation, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen socks5: %v", err)
	}
	obs = &socks5Observation{}
	requireAuth := wantUser != "" || wantPass != ""

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(cli net.Conn) {
				defer cli.Close()
				var hdr [2]byte
				if _, err := io.ReadFull(cli, hdr[:]); err != nil || hdr[0] != 0x05 {
					return
				}
				methods := make([]byte, hdr[1])
				if _, err := io.ReadFull(cli, methods); err != nil {
					return
				}
				if requireAuth {
					hasUserPass := false
					for _, m := range methods {
						if m == 0x02 {
							hasUserPass = true
						}
					}
					if !hasUserPass {
						_, _ = cli.Write([]byte{0x05, 0xFF})
						return
					}
					_, _ = cli.Write([]byte{0x05, 0x02})
					var ah [2]byte
					if _, err := io.ReadFull(cli, ah[:]); err != nil || ah[0] != 0x01 {
						return
					}
					ubuf := make([]byte, ah[1])
					if _, err := io.ReadFull(cli, ubuf); err != nil {
						return
					}
					var pl [1]byte
					if _, err := io.ReadFull(cli, pl[:]); err != nil {
						return
					}
					pbuf := make([]byte, pl[0])
					if _, err := io.ReadFull(cli, pbuf); err != nil {
						return
					}
					if string(ubuf) != wantUser || string(pbuf) != wantPass {
						_, _ = cli.Write([]byte{0x01, 0x01})
						return
					}
					_, _ = cli.Write([]byte{0x01, 0x00})
					obs.mu.Lock()
					obs.authed = true
					obs.mu.Unlock()
				} else {
					_, _ = cli.Write([]byte{0x05, 0x00})
				}

				var reqHdr [4]byte
				if _, err := io.ReadFull(cli, reqHdr[:]); err != nil || reqHdr[0] != 0x05 || reqHdr[1] != 0x01 {
					return
				}
				atyp := reqHdr[3]
				var targetHost string
				switch atyp {
				case 0x01:
					var ip [4]byte
					if _, err := io.ReadFull(cli, ip[:]); err != nil {
						return
					}
					targetHost = net.IP(ip[:]).String()
				case 0x03:
					var dlen [1]byte
					if _, err := io.ReadFull(cli, dlen[:]); err != nil {
						return
					}
					dbuf := make([]byte, dlen[0])
					if _, err := io.ReadFull(cli, dbuf); err != nil {
						return
					}
					targetHost = string(dbuf)
				case 0x04:
					var ip [16]byte
					if _, err := io.ReadFull(cli, ip[:]); err != nil {
						return
					}
					targetHost = net.IP(ip[:]).String()
				default:
					_, _ = cli.Write([]byte{0x05, 0x08, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				var pbuf [2]byte
				if _, err := io.ReadFull(cli, pbuf[:]); err != nil {
					return
				}
				targetPort := binary.BigEndian.Uint16(pbuf[:])

				obs.mu.Lock()
				obs.atyp = atyp
				obs.host = targetHost
				obs.port = targetPort
				obs.dialCnt++
				obs.mu.Unlock()

				dialTarget := net.JoinHostPort(targetHost, fmt.Sprintf("%d", targetPort))
				if dialOverride != "" {
					dialTarget = dialOverride
				}
				up, err := net.DialTimeout("tcp", dialTarget, 3*time.Second)
				if err != nil {
					_, _ = cli.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				defer up.Close()
				_, _ = cli.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})

				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					_, _ = io.Copy(up, cli)
				}()
				go func() {
					defer wg.Done()
					_, _ = io.Copy(cli, up)
				}()
				wg.Wait()
			}(c)
		}
	}()
	return ln.Addr().String(), obs, func() { _ = ln.Close() }
}

func makeSelfSignedTLSConfig(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
	pool := x509.NewCertPool()
	parsed, _ := x509.ParseCertificate(der)
	pool.AddCert(parsed)
	return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		&tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
}

func TestHTTPConnectProxy200OKAndAuth(t *testing.T) {
	echoAddr, echoHits, closeEcho := startEchoTCP(t, "")
	defer closeEcho()

	// HTTP CONNECT proxy returning "HTTP/1.1 200 OK" (NOT "200 Connection Established").
	proxyAddr, proxyHits, _, closeProxy := startMockHTTPConnectProxy(t, nil, "inut", "SuperSecret!99", "HTTP/1.1 200 OK", nil)
	defer closeProxy()

	rawURL := fmt.Sprintf("http://inut:SuperSecret!99@%s", proxyAddr)
	d, err := NewDialer(rawURL)
	if err != nil {
		t.Fatalf("NewDialer: %v", err)
	}

	conn, err := d.DialContext(context.Background(), "tcp", echoAddr)
	if err != nil {
		t.Fatalf("DialContext via HTTP CONNECT 200 OK failed: %v", err)
	}
	defer conn.Close()

	payload := []byte("hello-dvrip-37779")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(buf, payload) {
		t.Fatalf("echo mismatch: got %q, want %q", buf, payload)
	}
	if proxyHits.Load() != 1 || echoHits.Load() != 1 {
		t.Fatalf("expected 1 proxy hit and 1 echo hit, got proxy=%d echo=%d", proxyHits.Load(), echoHits.Load())
	}

	// Wrong credentials -> 407 -> ErrProxyAuthFailed, MUST NOT leak password!
	badURL := fmt.Sprintf("http://inut:WrongSecretPass@%s", proxyAddr)
	badDialer, err := NewDialer(badURL)
	if err != nil {
		t.Fatalf("NewDialer bad: %v", err)
	}
	_, err = badDialer.DialContext(context.Background(), "tcp", echoAddr)
	if err == nil {
		t.Fatalf("expected 407 auth error")
	}
	if !errors.Is(err, ErrProxyAuthFailed) {
		t.Fatalf("expected ErrProxyAuthFailed, got: %v", err)
	}
	if strings.Contains(err.Error(), "WrongSecretPass") {
		t.Fatalf("password leaked in error: %v", err)
	}
	if !strings.Contains(err.Error(), "inut:***@") {
		t.Fatalf("expected redacted proxy URL in error, got: %v", err)
	}
}

func TestHTTPConnectPreservesPipelinedBytes(t *testing.T) {
	echoAddr, _, closeEcho := startEchoTCP(t, "")
	defer closeEcho()

	// Proxy sends 200 OK headers + immediate pipelined banner bytes in the same write.
	proxyAddr, _, _, closeProxy := startMockHTTPConnectProxy(t, nil, "", "", "HTTP/1.1 200 OK", []byte("BANNER!"))
	defer closeProxy()

	d, err := NewDialer("http://" + proxyAddr)
	if err != nil {
		t.Fatalf("NewDialer: %v", err)
	}
	conn, err := d.DialContext(context.Background(), "tcp", echoAddr)
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	defer conn.Close()

	got := make([]byte, 7)
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read banner: %v", err)
	}
	if string(got) != "BANNER!" {
		t.Fatalf("lost pipelined bytes: got %q", got)
	}
}

func TestHTTPSConnectProxyAndHTTPTransport(t *testing.T) {
	srvTLS, cliTLS := makeSelfSignedTLSConfig(t)
	proxyAddr, proxyHits, _, closeProxy := startMockHTTPConnectProxy(t, srvTLS, "user1", "PassTLS#42", "HTTP/1.1 200 Connection Established", nil)
	defer closeProxy()

	// Spin up a target HTTP server verifying Digest/custom Authorization header passes untouched.
	var sawAuth atomic.Value
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth.Store(r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, "isapi-ok")
	}))
	defer targetSrv.Close()

	rawURL := fmt.Sprintf("https://user1:PassTLS%%2342@%s", proxyAddr)
	d, err := NewDialer(rawURL, DialerOptions{TLSConfig: cliTLS})
	if err != nil {
		t.Fatalf("NewDialer https: %v", err)
	}
	hc := &http.Client{Transport: d.HTTPTransport(nil), Timeout: 5 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, targetSrv.URL+"/ISAPI/System/deviceInfo", nil)
	req.Header.Set("Authorization", `Digest username="admin", realm="cam"`)
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("HTTP over HTTPS CONNECT proxy failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "isapi-ok" {
		t.Fatalf("unexpected body: %q", body)
	}
	if got, _ := sawAuth.Load().(string); got != `Digest username="admin", realm="cam"` {
		t.Fatalf("Digest Authorization header was altered: %q", got)
	}
	if proxyHits.Load() != 1 {
		t.Fatalf("expected 1 HTTPS proxy hit, got %d", proxyHits.Load())
	}
}

func TestSOCKS5NoAuthAuthAndDomainATYP03(t *testing.T) {
	echoAddr, _, closeEcho := startEchoTCP(t, "")
	defer closeEcho()

	// 1. No-auth SOCKS5 + verify ATYP=0x03 for hostname on socks5://
	sAddr1, obs1, closeS1 := startMockSOCKS5Proxy(t, "", "", echoAddr)
	defer closeS1()

	d1, err := NewDialer("socks5://" + sAddr1)
	if err != nil {
		t.Fatalf("NewDialer socks5: %v", err)
	}
	c1, err := d1.DialContext(context.Background(), "tcp", "remote-nvr.ddns.example:37779")
	if err != nil {
		t.Fatalf("socks5 dial domain: %v", err)
	}
	_, _ = c1.Write([]byte("ping"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c1, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("socks5 echo failed: %q err=%v", buf, err)
	}
	_ = c1.Close()

	obs1.mu.Lock()
	if obs1.atyp != 0x03 || obs1.host != "remote-nvr.ddns.example" || obs1.port != 37779 {
		t.Fatalf("expected ATYP=0x03 domain remote-nvr.ddns.example:37779, got atyp=0x%02x host=%q port=%d", obs1.atyp, obs1.host, obs1.port)
	}
	obs1.mu.Unlock()

	// 2. RFC 1929 user/pass SOCKS5H + verify ATYP=0x03 and auth rejection without secret leak
	sAddr2, obs2, closeS2 := startMockSOCKS5Proxy(t, "s5user", "s5Secret!77", echoAddr)
	defer closeS2()

	d2, err := NewDialer(fmt.Sprintf("socks5h://s5user:s5Secret!77@%s", sAddr2))
	if err != nil {
		t.Fatalf("NewDialer socks5h: %v", err)
	}
	c2, err := d2.DialContext(context.Background(), "tcp", "remote-nvr.ddns.example:37779")
	if err != nil {
		t.Fatalf("socks5h dial: %v", err)
	}
	_ = c2.Close()

	obs2.mu.Lock()
	if !obs2.authed || obs2.atyp != 0x03 || obs2.host != "remote-nvr.ddns.example" || obs2.port != 37779 {
		t.Fatalf("unexpected socks5h obs: authed=%v atyp=0x%02x host=%q port=%d", obs2.authed, obs2.atyp, obs2.host, obs2.port)
	}
	obs2.mu.Unlock()

	// Bad SOCKS5 password
	dBad, _ := NewDialer(fmt.Sprintf("socks5://s5user:BadPass999@%s", sAddr2))
	_, err = dBad.DialContext(context.Background(), "tcp", "remote-nvr.ddns.example:37779")
	if !errors.Is(err, ErrProxyAuthFailed) {
		t.Fatalf("expected ErrProxyAuthFailed for bad socks5 password, got: %v", err)
	}
	if strings.Contains(err.Error(), "BadPass999") {
		t.Fatalf("SOCKS5 password leaked in error: %v", err)
	}
}

func TestStrictFailClosedNeverFallsBackToDirect(t *testing.T) {
	echoAddr, echoHits, closeEcho := startEchoTCP(t, "")
	defer closeEcho()

	// Pick a guaranteed closed proxy port.
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadProxyAddr := deadLn.Addr().String()
	_ = deadLn.Close()

	// Default Strict (nil -> true): MUST fail closed and NEVER dial echoAddr directly!
	strictRD := NewRouterDialer(Config{
		Enabled: true,
		URL:     "http://user:MyTopSecret@" + deadProxyAddr,
		NoProxy: "", // empty so 127.0.0.1 goes through proxy
		Strict:  nil,
	}, "", 2*time.Second)

	_, err = strictRD.DialContext(context.Background(), "tcp", echoAddr)
	if err == nil {
		t.Fatalf("expected strict proxy dial to fail")
	}
	if strings.Contains(err.Error(), "MyTopSecret") {
		t.Fatalf("secret leaked in strict error: %v", err)
	}
	if echoHits.Load() != 0 {
		t.Fatalf("strict fail-closed violated! direct target received %d connections", echoHits.Load())
	}

	// Explicit Strict=false: allowed to fall back to direct.
	nonStrictRD := NewRouterDialer(Config{
		Enabled: true,
		URL:     "http://" + deadProxyAddr,
		NoProxy: "",
		Strict:  boolPtr(false),
	}, "", 2*time.Second)
	conn, err := nonStrictRD.DialContext(context.Background(), "tcp", echoAddr)
	if err != nil {
		t.Fatalf("expected non-strict fallback to succeed, got: %v", err)
	}
	if _, err := conn.Write([]byte("ok")); err != nil {
		_ = conn.Close()
		t.Fatalf("non-strict fallback write: %v", err)
	}
	var rb [2]byte
	if _, err := io.ReadFull(conn, rb[:]); err != nil || string(rb[:]) != "ok" {
		_ = conn.Close()
		t.Fatalf("non-strict fallback read: got %q err=%v", rb, err)
	}
	_ = conn.Close()
	if echoHits.Load() != 1 {
		t.Fatalf("expected 1 direct fallback hit, got %d", echoHits.Load())
	}
}

func TestMatchesNoProxyAndResolveEffectiveProxy(t *testing.T) {
	cases := []struct {
		target  string
		noProxy string
		want    bool
	}{
		{"127.0.0.1:37777", DefaultNoProxy, true},
		{"192.168.1.108:37777", DefaultNoProxy, true},
		{"10.20.30.40", DefaultNoProxy, true},
		{"172.16.10.20:80", DefaultNoProxy, true},
		{"172.32.0.1:80", DefaultNoProxy, false},
		{"[::1]:2028", DefaultNoProxy, true},
		{"localhost:8080", DefaultNoProxy, true},
		{"cam.ddns.net:37779", DefaultNoProxy, false},
		{"sub.example.com", ".example.com", true},
		{"example.com", ".example.com", true},
		{"notexample.com", ".example.com", false},
		{"cam.local", "local", true},
		{"anything.example:554", "*", true},
		{"8.8.8.8", "example.com,.local", false},
	}
	for _, tc := range cases {
		if got := MatchesNoProxy(tc.target, tc.noProxy); got != tc.want {
			t.Errorf("MatchesNoProxy(%q, %q) = %v, want %v", tc.target, tc.noProxy, got, tc.want)
		}
	}

	global := Config{
		Enabled: true,
		URL:     "http://inut:secret@proxy.example:50011",
		NoProxy: DefaultNoProxy,
	}

	// LAN target bypassed by global NoProxy.
	if u, use, err := ResolveEffectiveProxy(global, "", "192.168.1.50"); err != nil || use || u != "" {
		t.Fatalf("LAN should bypass global proxy: got u=%q use=%v err=%v", u, use, err)
	}
	// WAN target uses global proxy.
	if u, use, err := ResolveEffectiveProxy(global, "", "cam.ddns.net"); err != nil || !use || u != global.URL {
		t.Fatalf("WAN should use global proxy: got u=%q use=%v err=%v", u, use, err)
	}
	// Device "direct" / "none" bypasses global proxy even for WAN target.
	for _, tok := range []string{"direct", "DIRECT", "none", " NONE "} {
		if u, use, err := ResolveEffectiveProxy(global, tok, "cam.ddns.net"); err != nil || use || u != "" {
			t.Fatalf("device %q should bypass global proxy: got u=%q use=%v err=%v", tok, u, use, err)
		}
	}
	// Explicit per-device proxy IGNORES global NoProxy even for 192.168.1.50!
	devProxy := "socks5://devu:devp@10.0.0.2:1080"
	if u, use, err := ResolveEffectiveProxy(global, devProxy, "192.168.1.50"); err != nil || !use || u != devProxy {
		t.Fatalf("explicit device proxy should override NoProxy: got u=%q use=%v err=%v", u, use, err)
	}
}

func TestRedactURLAndMergePreservedPassword(t *testing.T) {
	if got := RedactURL("http://inut:MySecretPass@proxy.example:50011"); got != "http://inut:***@proxy.example:50011" {
		t.Fatalf("RedactURL normal: got %q", got)
	}
	if got := RedactURL("socks5h://user@proxy.example:1080"); got != "socks5h://user@proxy.example:1080" {
		t.Fatalf("RedactURL user-only: got %q", got)
	}
	if got := RedactURL("http://proxy.example:8080"); got != "http://proxy.example:8080" {
		t.Fatalf("RedactURL no-auth: got %q", got)
	}
	if got := RedactURL("direct"); got != "direct" {
		t.Fatalf("RedactURL direct: got %q", got)
	}
	// Malformed URL with raw secret must NEVER leak password.
	malformed := "http://inut:RawSecret%ZZ@[badhost:50011"
	if got := RedactURL(malformed); strings.Contains(got, "RawSecret") || !strings.Contains(got, "***") {
		t.Fatalf("RedactURL malformed leaked secret: %q", got)
	}

	existing := "http://inut:RealPass123@proxy.example:50011"
	// Unchanged redacted form preserves stored password.
	merged, err := MergePreservedPassword("http://inut:***@proxy.example:50011", existing)
	if err != nil || merged != existing {
		t.Fatalf("MergePreservedPassword unchanged: got %q err=%v", merged, err)
	}
	// Same host, updated port with *** preserves password.
	merged, err = MergePreservedPassword("http://inut:***@proxy.example:50012", existing)
	if err != nil || merged != "http://inut:RealPass123@proxy.example:50012" {
		t.Fatalf("MergePreservedPassword port change: got %q err=%v", merged, err)
	}
	// Different host with *** MUST fail (never leak stored secret to attacker host!).
	if _, err := MergePreservedPassword("http://inut:***@evil.example:50011", existing); err == nil {
		t.Fatalf("expected cross-host masked password merge to fail")
	}
}

func TestTestProxyTargetAndEgress(t *testing.T) {
	echoAddr, _, closeEcho := startEchoTCP(t, "")
	defer closeEcho()

	proxyAddr, _, _, closeProxy := startMockHTTPConnectProxy(t, nil, "inut", "TopSecret99", "HTTP/1.1 200 OK", nil)
	defer closeProxy()

	pURL := fmt.Sprintf("http://inut:TopSecret99@%s", proxyAddr)

	// 1. Target TCP test mode
	res := TestProxy(context.Background(), pURL, echoAddr)
	if !res.OK || res.Target != echoAddr || strings.Contains(res.Proxy, "TopSecret99") {
		t.Fatalf("TestProxy target failed: %+v", res)
	}

	// 2. Egress IP mode using local mock ipify endpoint
	egressSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "113.161.42.99\n")
	}))
	defer egressSrv.Close()

	prev := testEgressEndpoints
	testEgressEndpoints = []string{egressSrv.URL}
	defer func() { testEgressEndpoints = prev }()

	res2 := TestProxy(context.Background(), pURL, "")
	if !res2.OK || res2.EgressIP != "113.161.42.99" || strings.Contains(res2.Proxy, "TopSecret99") {
		t.Fatalf("TestProxy egress failed: %+v", res2)
	}

	// 3. Failed auth never leaks secret
	badURL := fmt.Sprintf("http://inut:LeakedSecretXYZ@%s", proxyAddr)
	res3 := TestProxy(context.Background(), badURL, echoAddr)
	if res3.OK || strings.Contains(res3.Error, "LeakedSecretXYZ") || strings.Contains(res3.Proxy, "LeakedSecretXYZ") {
		t.Fatalf("TestProxy auth failure leaked secret or unexpectedly succeeded: %+v", res3)
	}
}
