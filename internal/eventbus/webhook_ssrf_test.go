package eventbus

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestValidateWebhookURL_SchemesAndBlockedRanges(t *testing.T) {
	ctx := context.Background()

	// Helper DNS resolver mapping hostnames deterministically.
	staticDNS := func(m map[string][]string) func(context.Context, string) ([]net.IP, error) {
		return func(_ context.Context, host string) ([]net.IP, error) {
			raws, ok := m[strings.ToLower(host)]
			if !ok {
				return nil, errors.New("nxdomain")
			}
			ips := make([]net.IP, 0, len(raws))
			for _, s := range raws {
				ips = append(ips, net.ParseIP(s))
			}
			return ips, nil
		}
	}

	resolver := staticDNS(map[string][]string{
		"hooks.example.com":  {"93.184.216.34"},
		"dual.example.com":   {"93.184.216.34", "169.254.169.254"},
		"lan.corp.internal":  {"192.168.10.25"},
		"loop.example.com":   {"127.0.0.1"},
		"rebind.example.com": {"::ffff:169.254.169.254"},
	})

	cases := []struct {
		name            string
		rawURL          string
		allowPrivateLAN bool
		wantErr         bool
	}{
		{"valid public https", "https://hooks.example.com/events", false, false},
		{"valid public http", "http://hooks.example.com:8080/hook", false, false},
		{"reject file scheme", "file:///etc/passwd", true, true},
		{"reject gopher scheme", "gopher://127.0.0.1:6379/_INFO", true, true},
		{"reject ftp scheme", "ftp://hooks.example.com/pub", false, true},
		{"reject empty url", "", false, true},
		{"reject aws/gcp metadata IPv4 default", "http://169.254.169.254/latest/meta-data/", false, true},
		{"reject metadata IPv4 EVEN with AllowPrivateLAN", "http://169.254.169.254/latest/meta-data/", true, true},
		{"reject metadata hostname EVEN with AllowPrivateLAN", "http://metadata.google.internal/computeMetadata/v1/", true, true},
		{"reject IPv6 link-local fe80::1 EVEN with AllowPrivateLAN", "http://[fe80::1]/hook", true, true},
		{"reject 0.0.0.0/8 EVEN with AllowPrivateLAN", "http://0.0.0.0:2028/api", true, true},
		{"reject 0.1.2.3 EVEN with AllowPrivateLAN", "http://0.1.2.3/api", true, true},
		{"reject IPv4-mapped metadata via DNS", "https://rebind.example.com/hook", true, true},
		{"reject dual-record DNS containing metadata IP", "https://dual.example.com/hook", true, true},
		{"reject loopback 127.0.0.1 by default", "http://127.0.0.1:8080/hook", false, true},
		{"reject loopback ::1 by default", "http://[::1]:8080/hook", false, true},
		{"reject RFC1918 10.x by default", "http://10.0.0.5/hook", false, true},
		{"reject RFC1918 172.16.x by default", "http://172.16.5.10/hook", false, true},
		{"reject RFC1918 192.168.x by default", "http://192.168.1.20/hook", false, true},
		{"reject private DNS by default", "http://lan.corp.internal/hook", false, true},
		{"allow RFC1918 when AllowPrivateLAN=true", "http://192.168.1.20/hook", true, false},
		{"allow private DNS when AllowPrivateLAN=true", "http://lan.corp.internal/hook", true, false},
		{"allow loopback when AllowPrivateLAN=true", "http://loop.example.com/hook", true, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateWebhookURL(ctx, tc.rawURL, WebhookSSRFOptions{
				AllowPrivateLAN: tc.allowPrivateLAN,
				Resolver:        resolver,
			})
			if tc.wantErr && err == nil {
				t.Fatalf("expected SSRF error for %q (allowPrivateLAN=%v), got nil", tc.rawURL, tc.allowPrivateLAN)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected %q (allowPrivateLAN=%v) to pass, got error: %v", tc.rawURL, tc.allowPrivateLAN, err)
			}
			if tc.wantErr && !errors.Is(err, ErrWebhookSSRFBlocked) {
				t.Fatalf("expected error wrapping ErrWebhookSSRFBlocked, got: %v", err)
			}
		})
	}
}

func TestSSRFSafeHTTPClient_BlocksLoopbackAndAllowsOptIn(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer ts.Close()

	// Default client (AllowPrivateLAN=false) MUST block loopback httptest server.
	strictClient := NewSSRFSafeHTTPClient(3*time.Second, WebhookSSRFOptions{AllowPrivateLAN: false})
	if resp, err := strictClient.Get(ts.URL); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("expected strict SSRF client to block loopback %s", ts.URL)
	}

	// Opt-in client (AllowPrivateLAN=true) allows LAN/loopback server.
	lanClient := NewSSRFSafeHTTPClient(3*time.Second, WebhookSSRFOptions{AllowPrivateLAN: true})
	resp, err := lanClient.Get(ts.URL)
	if err != nil {
		t.Fatalf("expected AllowPrivateLAN client to reach %s, got: %v", ts.URL, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
}
