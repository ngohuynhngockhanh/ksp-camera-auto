package uniview

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testFixtureUser = "admin"
	testFixtureCred = "fixture-unv-key-01"
	badFixtureCred  = "fixture-wrong-key-99"
)

func verifyDigestHeader(hdr, method, uri, user, cred, expectedNonce, expectedRealm, expectedAlg string) bool {
	if !strings.HasPrefix(hdr, "Digest ") {
		return false
	}
	ch, ok := parseSingleDigestChallenge("Digest " + strings.TrimPrefix(hdr, "Digest "))
	if !ok {
		return false
	}
	// Parse response, username, uri, nc, cnonce from Authorization header manually.
	params := parseAuthKV(strings.TrimPrefix(hdr, "Digest "))
	if params["username"] != user || params["realm"] != expectedRealm || params["nonce"] != expectedNonce || params["uri"] != uri {
		return false
	}
	_ = ch
	alg := expectedAlg
	if a := params["algorithm"]; a != "" {
		alg = a
	}
	var nc uint32
	if ncStr := params["nc"]; ncStr != "" {
		v, err := strconv.ParseUint(ncStr, 16, 32)
		if err != nil {
			return false
		}
		nc = uint32(v)
	}
	expectedCh := DigestChallenge{
		Realm:     expectedRealm,
		Nonce:     expectedNonce,
		Algorithm: alg,
		Qop:       params["qop"],
		Opaque:    params["opaque"],
	}
	wantHdr, err := BuildDigestAuthorization(expectedCh, user, cred, method, uri, nc, params["cnonce"])
	if err != nil {
		return false
	}
	wantParams := parseAuthKV(strings.TrimPrefix(wantHdr, "Digest "))
	return params["response"] != "" && params["response"] == wantParams["response"]
}

func parseAuthKV(s string) map[string]string {
	out := map[string]string{}
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == ',') {
			i++
		}
		if i >= n {
			break
		}
		ks := i
		for i < n && s[i] != '=' && s[i] != ',' {
			i++
		}
		k := strings.ToLower(strings.TrimSpace(s[ks:i]))
		if i >= n || s[i] != '=' {
			for i < n && s[i] != ',' {
				i++
			}
			continue
		}
		i++
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		var v string
		if i < n && s[i] == '"' {
			i++
			var sb strings.Builder
			for i < n {
				if s[i] == '\\' && i+1 < n {
					sb.WriteByte(s[i+1])
					i += 2
					continue
				}
				if s[i] == '"' {
					i++
					break
				}
				sb.WriteByte(s[i])
				i++
			}
			v = sb.String()
		} else {
			vs := i
			for i < n && s[i] != ',' {
				i++
			}
			v = strings.TrimSpace(s[vs:i])
		}
		out[k] = v
	}
	return out
}

func TestBuildDigestAuthorization_AllAlgorithmsAndQopModes(t *testing.T) {
	md5Hex := func(s string) string {
		h := md5.Sum([]byte(s))
		return hex.EncodeToString(h[:])
	}
	shaHex := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}

	const (
		realm  = "LAPI-UNV"
		nonce  = "dcd98b7102dd2f0e8b11d0f600bfb0c093"
		cnonce = "0a4f113b"
		uri    = "/LAPI/V1.0/System/DeviceBasicInfo"
		opaque = "5ccc069c403ebaf9f0171e9517f40e41"
	)

	cases := []struct {
		name         string
		ch           DigestChallenge
		wantResponse string
		wantHasQop   bool
	}{
		{
			name: "MD5 qop=auth",
			ch: DigestChallenge{
				Realm: realm, Nonce: nonce, Opaque: opaque, Algorithm: "MD5", Qop: "auth,auth-int",
			},
			wantResponse: md5Hex(md5Hex(testFixtureUser+":"+realm+":"+testFixtureCred) + ":" + nonce + ":00000001:" + cnonce + ":auth:" + md5Hex("GET:"+uri)),
			wantHasQop:   true,
		},
		{
			name: "MD5 legacy no-qop",
			ch: DigestChallenge{
				Realm: realm, Nonce: nonce, Algorithm: "MD5",
			},
			wantResponse: md5Hex(md5Hex(testFixtureUser+":"+realm+":"+testFixtureCred) + ":" + nonce + ":" + md5Hex("GET:"+uri)),
			wantHasQop:   false,
		},
		{
			name: "MD5-sess qop=auth",
			ch: DigestChallenge{
				Realm: realm, Nonce: nonce, Algorithm: "MD5-sess", Qop: "auth",
			},
			wantResponse: md5Hex(md5Hex(md5Hex(testFixtureUser+":"+realm+":"+testFixtureCred)+":"+nonce+":"+cnonce) + ":" + nonce + ":00000001:" + cnonce + ":auth:" + md5Hex("GET:"+uri)),
			wantHasQop:   true,
		},
		{
			name: "SHA-256 qop=auth",
			ch: DigestChallenge{
				Realm: realm, Nonce: nonce, Opaque: opaque, Algorithm: "SHA-256", Qop: "auth",
			},
			wantResponse: shaHex(shaHex(testFixtureUser+":"+realm+":"+testFixtureCred) + ":" + nonce + ":00000001:" + cnonce + ":auth:" + shaHex("GET:"+uri)),
			wantHasQop:   true,
		},
		{
			name: "SHA-256-sess qop=auth",
			ch: DigestChallenge{
				Realm: realm, Nonce: nonce, Algorithm: "SHA-256-sess", Qop: "auth",
			},
			wantResponse: shaHex(shaHex(shaHex(testFixtureUser+":"+realm+":"+testFixtureCred)+":"+nonce+":"+cnonce) + ":" + nonce + ":00000001:" + cnonce + ":auth:" + shaHex("GET:"+uri)),
			wantHasQop:   true,
		},
		{
			name: "SHA-256 no-qop",
			ch: DigestChallenge{
				Realm: realm, Nonce: nonce, Algorithm: "SHA-256",
			},
			wantResponse: shaHex(shaHex(testFixtureUser+":"+realm+":"+testFixtureCred) + ":" + nonce + ":" + shaHex("GET:"+uri)),
			wantHasQop:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hdr, err := BuildDigestAuthorization(tc.ch, testFixtureUser, testFixtureCred, http.MethodGet, uri, 1, cnonce)
			if err != nil {
				t.Fatalf("BuildDigestAuthorization: %v", err)
			}
			kv := parseAuthKV(strings.TrimPrefix(hdr, "Digest "))
			if kv["response"] != tc.wantResponse {
				t.Fatalf("response=%q, want %q (hdr=%s)", kv["response"], tc.wantResponse, hdr)
			}
			if tc.wantHasQop && (kv["qop"] != "auth" || kv["nc"] != "00000001" || kv["cnonce"] != cnonce) {
				t.Fatalf("missing qop fields in %s", hdr)
			}
			if !tc.wantHasQop && kv["qop"] != "" {
				t.Fatalf("unexpected qop in legacy header %s", hdr)
			}
			if tc.ch.Opaque != "" && kv["opaque"] != tc.ch.Opaque {
				t.Fatalf("opaque=%q, want %q", kv["opaque"], tc.ch.Opaque)
			}
		})
	}
}

func TestSelectBestChallenge_PrefersSHA256OverMD5(t *testing.T) {
	headers := []string{
		`Digest realm="UNV", nonce="md5nonce", algorithm=MD5, qop="auth"`,
		`Digest realm="UNV", nonce="sha256nonce", algorithm=SHA-256, qop="auth"`,
	}
	best, ok := SelectBestChallenge(headers)
	if !ok {
		t.Fatal("expected challenge")
	}
	if best.Nonce != "sha256nonce" || normalizeDigestAlgorithm(best.Algorithm) != "SHA-256" {
		t.Fatalf("expected SHA-256 challenge, got %+v", best)
	}
}

func TestDigestTransport_PrefetchBeforeWriteAndStaleNonceRetry(t *testing.T) {
	const realm = "UNV-LAPI"
	var (
		mu             sync.Mutex
		nonce          = "nonce-v1"
		seenMethods    []string
		seenPaths      []string
		seenNCs        []string
		staleTriggered bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenMethods = append(seenMethods, r.Method)
		seenPaths = append(seenPaths, r.URL.Path)
		curNonce := nonce
		mu.Unlock()

		auth := r.Header.Get("Authorization")
		if auth == "" {
			w.Header().Add("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=SHA-256, qop="auth"`, realm, curNonce))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		kv := parseAuthKV(strings.TrimPrefix(auth, "Digest "))
		mu.Lock()
		seenNCs = append(seenNCs, kv["nc"])
		// Force one stale nonce rotation on the second PUT (/System/Reboot).
		if r.URL.Path == "/LAPI/V1.0/System/Reboot" && !staleTriggered {
			staleTriggered = true
			nonce = "nonce-v2"
			mu.Unlock()
			w.Header().Add("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="nonce-v2", algorithm=SHA-256, qop="auth", stale=true`, realm))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Unlock()

		if !verifyDigestHeader(auth, r.Method, r.URL.RequestURI(), testFixtureUser, testFixtureCred, curNonce, realm, "SHA-256") {
			w.Header().Add("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=SHA-256, qop="auth"`, realm, curNonce))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Response":{"ResponseCode":0,"ResponseString":"Succeed","Data":{"DeviceModel":"IPC2124","SerialNumber":"SN123"}}}`))
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	cl := New(u.Hostname(), port, testFixtureUser, testFixtureCred, 5*time.Second)
	defer cl.Close()

	// First call is a PUT (AutoMaintain) — must prefetch GET /System/DeviceBasicInfo BEFORE sending PUT!
	ctx := context.Background()
	if err := cl.SetAutoMaintain(ctx, AutoMaintainConfig{Enabled: true, DayOfWeek: 0, Time: "03:00"}); err != nil {
		t.Fatalf("SetAutoMaintain: %v", err)
	}
	// Second call is GET — reuses cached nonce with nc=00000002.
	if _, err := cl.GetDeviceBasicInfo(ctx); err != nil {
		t.Fatalf("GetDeviceBasicInfo: %v", err)
	}
	// Third call triggers stale=true -> retries once with nonce-v2 and nc=00000001.
	if err := cl.Reboot(ctx); err != nil {
		t.Fatalf("Reboot after stale nonce: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seenPaths) < 2 || seenMethods[0] != http.MethodGet || seenPaths[0] != digestPrefetchPath {
		t.Fatalf("expected prefetch GET %s before first PUT, got methods=%v paths=%v", digestPrefetchPath, seenMethods, seenPaths)
	}
	if seenMethods[1] != http.MethodPut || seenPaths[1] != "/LAPI/V1.0/System/AutoMaintain" {
		t.Fatalf("expected authenticated PUT AutoMaintain as 2nd request, got %s %s", seenMethods[1], seenPaths[1])
	}
	if len(seenNCs) < 4 || seenNCs[0] != "00000001" || seenNCs[1] != "00000002" || seenNCs[3] != "00000001" {
		t.Fatalf("unexpected nc progression: %v", seenNCs)
	}
}

func TestDigestTransport_WrongCredStopsWithoutLoopAndDetectsLockout(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("WWW-Authenticate", `Digest realm="UNV", nonce="abc123", algorithm=MD5, qop="auth"`)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"Response":{"ResponseCode":401,"ResponseString":"Unauthorized"}}`))
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	cl := New(u.Hostname(), port, testFixtureUser, badFixtureCred, 5*time.Second)
	defer cl.Close()

	_, err := cl.GetDeviceBasicInfo(context.Background())
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("got err=%v, want ErrAuthFailed", err)
	}
	// 1 unauthenticated challenge fetch + 1 authenticated attempt = 2 total (never loops!).
	if got := hits.Load(); got != 2 {
		t.Fatalf("expected 2 total HTTP hits on bad auth, got %d", got)
	}

	// Lockout server returns SubResponseCode 1011 / "User Locked".
	lockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"Response":{"ResponseCode":401,"SubResponseCode":1011,"ResponseString":"User Locked"}}`))
	}))
	defer lockSrv.Close()
	lu, _ := url.Parse(lockSrv.URL)
	lport, _ := strconv.Atoi(lu.Port())
	lcl := New(lu.Hostname(), lport, testFixtureUser, badFixtureCred, 5*time.Second)
	defer lcl.Close()

	if _, err := lcl.GetDeviceBasicInfo(context.Background()); !errors.Is(err, ErrAccountLocked) {
		t.Fatalf("got err=%v, want ErrAccountLocked", err)
	}
}

func TestDigestTransport_ConcurrentRaceSafety(t *testing.T) {
	const (
		realm = "UNV-RACE"
		nonce = "racenonce999"
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !verifyDigestHeader(auth, r.Method, r.URL.RequestURI(), testFixtureUser, testFixtureCred, nonce, realm, "MD5") {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=MD5, qop="auth"`, realm, nonce))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"Response":{"ResponseCode":0,"Data":{"DeviceModel":"IPC3614","SerialNumber":"RACE-SN"}}}`))
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	cl := New(u.Hostname(), port, testFixtureUser, testFixtureCred, 5*time.Second)
	defer cl.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sn, err := cl.GetSerialNumber(context.Background())
			if err != nil {
				errs <- err
				return
			}
			if sn != "RACE-SN" {
				errs <- fmt.Errorf("unexpected sn %q", sn)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent GetSerialNumber failed: %v", err)
	}
}
