package mqttrelay

import (
	"context"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // Required by iNut Go Industrial DC OTP MQTT broker spec
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

// normalizeBrokerURL canonicalizes broker_url into a scheme supported by paho:
//   - plain host:port -> tcp://host:port
//   - mqtt://         -> tcp://
//   - tls://, mqtts://, tcps://, mqtt+ssl:// -> ssl://
//   - tcp://, ssl://, ws://, wss:// preserved
//
// Returns the normalized broker URL string and its parsed *url.URL.
func normalizeBrokerURL(raw string) (string, *url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil, fmt.Errorf("%w: empty URL", ErrInvalidBrokerURL)
	}
	if !strings.Contains(s, "://") {
		s = "tcp://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrInvalidBrokerURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "tcp", "mqtt":
		scheme = "tcp"
	case "ssl", "tls", "mqtts", "tcps", "mqtt+ssl":
		scheme = "ssl"
	case "ws":
		scheme = "ws"
	case "wss":
		scheme = "wss"
	default:
		return "", nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidBrokerURL, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return "", nil, fmt.Errorf("%w: missing host", ErrInvalidBrokerURL)
	}
	port := u.Port()
	if port != "" {
		pNum, pErr := strconv.Atoi(port)
		if pErr != nil || pNum < 1 || pNum > 65535 {
			return "", nil, fmt.Errorf("%w: invalid port %q", ErrInvalidBrokerURL, port)
		}
	} else {
		switch scheme {
		case "tcp":
			port = "1883"
		case "ssl":
			port = "8883"
		case "ws":
			port = "80"
		case "wss":
			port = "443"
		}
	}

	norm := &url.URL{
		Scheme:   scheme,
		Host:     net.JoinHostPort(host, port),
		Path:     u.Path,
		RawQuery: u.RawQuery,
	}
	if (scheme == "ws" || scheme == "wss") && norm.Path == "" {
		norm.Path = "/mqtt"
	}
	return norm.String(), norm, nil
}

// buildTLSConfig builds a *tls.Config for ssl:// and wss:// brokers.
// It MUST NOT be attached to plaintext tcp:// or ws:// brokers.
func buildTLSConfig(serverHost string, insecureSkipVerify bool, caFile string) (*tls.Config, error) {
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: insecureSkipVerify, //nolint:gosec // Explicit user opt-in for self-signed LAN brokers
		ServerName:         serverHost,
	}
	if strings.TrimSpace(caFile) != "" {
		pemBytes, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read tls_ca_file %q: %w", caFile, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("tls_ca_file %q contains no valid PEM certificates", caFile)
		}
		tlsCfg.RootCAs = pool
	}
	return tlsCfg, nil
}

// resolveClientID builds the MQTT client_id (and its safe masked representation)
// for the profile's configured AuthMode. For dc_otp it generates a fresh 1-hour
// signed OTP token on every call (so every reconnect gets a fresh salt/expiry).
// When testRun is true, a short random test suffix is appended (except dc_otp,
// which already uses a fresh random salt) so TestProfile never kicks an active
// worker session with the same client_id off the broker.
func resolveClientID(p config.MQTTProfile, boxID string, now time.Time, testRun bool) (clientID string, masked string, err error) {
	boxSlug := sanitizeClientSlug(boxID)
	if boxSlug == "" {
		boxSlug = "edge"
	}
	profSlug := sanitizeClientSlug(p.ID)
	if profSlug == "" {
		profSlug = "default"
	}
	testSuffix := ""
	if testRun {
		var rnd [2]byte
		_, _ = rand.Read(rnd[:])
		testSuffix = "_t" + hex.EncodeToString(rnd[:])
	}

	switch p.AuthMode {
	case "client_id_prefix":
		prefix := decryptSecret(p.ClientIDPrefix)
		if prefix == "" {
			return "", "", errors.New("client_id_prefix is empty")
		}
		const maxLen = 128
		if len(prefix) >= maxLen-4 {
			return "", "", fmt.Errorf("client_id_prefix length %d exceeds maximum allowed", len(prefix))
		}
		suffix := fmt.Sprintf("_kspcam_%s_%s%s", boxSlug, profSlug, testSuffix)
		avail := maxLen - len(prefix)
		if len(suffix) > avail {
			suffix = suffix[:avail]
		}
		clientID = prefix + suffix
		masked = maskPrefix(prefix) + suffix
		return clientID, masked, nil

	case "dc_otp":
		station := strings.TrimSpace(p.StationName)
		apiSecret := decryptSecret(p.APISecret)
		if station == "" || apiSecret == "" {
			return "", "", errors.New("dc_otp requires station_name and api_secret")
		}
		var saltBytes [4]byte
		if _, rErr := rand.Read(saltBytes[:]); rErr != nil {
			return "", "", fmt.Errorf("generate dc_otp salt: %w", rErr)
		}
		salt := hex.EncodeToString(saltBytes[:])
		expUnix := strconv.FormatInt(now.UTC().Add(time.Hour).Unix(), 10)
		sum := sha1.Sum([]byte(salt + station + expUnix + apiSecret)) //nolint:gosec // Matches broker DC OTP spec
		sig := base64.StdEncoding.EncodeToString(sum[:])
		clientID = fmt.Sprintf("DC.%s.%s.%s.%s", salt, station, expUnix, sig)
		masked = fmt.Sprintf("DC.%s.%s.%s.***", salt, station, expUnix)
		return clientID, masked, nil

	default: // "none", "standard"
		base := strings.TrimSpace(p.ClientID)
		if base == "" {
			base = fmt.Sprintf("kspcam-%s-%s", boxSlug, profSlug)
		}
		if testSuffix != "" {
			base += testSuffix
		}
		if len(base) > 128 {
			base = base[:128]
		}
		return base, base, nil
	}
}

// MaskClientID returns a safe masked representation of an MQTT client_id.
func MaskClientID(clientID, authMode, rawPrefix string) string {
	switch strings.ToLower(strings.TrimSpace(authMode)) {
	case "client_id_prefix":
		pref := decryptSecret(rawPrefix)
		if pref != "" && strings.HasPrefix(clientID, pref) {
			return maskPrefix(pref) + strings.TrimPrefix(clientID, pref)
		}
		if idx := strings.Index(clientID, "_kspcam_"); idx > 0 {
			return maskPrefix(clientID[:idx]) + clientID[idx:]
		}
		return "***"
	case "dc_otp":
		parts := strings.Split(clientID, ".")
		if len(parts) >= 5 && parts[0] == "DC" {
			return fmt.Sprintf("DC.%s.%s.%s.***", parts[1], parts[2], parts[3])
		}
		return "DC.***"
	default:
		return clientID
	}
}

func maskPrefix(prefix string) string {
	if len(prefix) < 4 {
		return "***"
	}
	show := len(prefix) / 3
	if show > 4 {
		show = 4
	}
	if show < 2 {
		show = 2
	}
	return prefix[:show] + "***"
}

// buildPahoOptions constructs a single-use paho.ClientOptions configured for
// MQTT v3.1.1 (ProtocolVersion 4), AutoReconnect=false, CleanSession=true,
// OrderMatters=false, timeouts, auth, optional TLS (ssl/wss only), optional
// proxy dialer, and optional LWT.
func buildPahoOptions(
	p config.MQTTProfile,
	boxID string,
	site string,
	now time.Time,
	testRun bool,
	proxyDialer ProxyDialerFunc,
	willTopic string,
	willPayload []byte,
	onConnLost mqtt.ConnectionLostHandler,
) (*mqtt.ClientOptions, string, error) {
	config.ApplyMQTTProfileDefaults(&p)

	brokerURL, parsedURL, err := normalizeBrokerURL(p.BrokerURL)
	if err != nil {
		return nil, "", err
	}

	clientID, maskedID, err := resolveClientID(p, boxID, now, testRun)
	if err != nil {
		return nil, "", err
	}

	opts := mqtt.NewClientOptions().
		AddBroker(brokerURL).
		SetClientID(clientID).
		SetProtocolVersion(4). // MQTT v3.1.1 strictly (6.20 rejects v5)
		SetAutoReconnect(false).
		SetCleanSession(true).
		SetOrderMatters(false).
		SetKeepAlive(time.Duration(p.KeepAliveSec) * time.Second).
		SetPingTimeout(time.Duration(p.PingTimeoutSec) * time.Second).
		SetWriteTimeout(time.Duration(p.WriteTimeoutSec) * time.Second).
		SetConnectTimeout(time.Duration(p.ConnectTimeoutSec) * time.Second)

	if onConnLost != nil {
		opts.SetConnectionLostHandler(onConnLost)
	}

	if p.AuthMode == "standard" {
		if p.Username != "" {
			opts.SetUsername(p.Username)
		}
		if pass := decryptSecret(p.Password); pass != "" {
			opts.SetPassword(pass)
		}
	}

	var tlsCfg *tls.Config
	if parsedURL.Scheme == "ssl" || parsedURL.Scheme == "wss" {
		tlsCfg, err = buildTLSConfig(parsedURL.Hostname(), p.TLSInsecureSkipVerify, p.TLSCAFile)
		if err != nil {
			return nil, maskedID, err
		}
		opts.SetTLSConfig(tlsCfg)
	}

	if !testRun && p.LWTEnabled && willTopic != "" && len(willPayload) > 0 {
		opts.SetWill(willTopic, string(willPayload), 1, true)
	}

	useProxy := strings.TrimSpace(p.UseProxy)
	if useProxy != "" && !strings.EqualFold(useProxy, "never") && proxyDialer != nil {
		dialFn := proxyDialer(useProxy)
		if dialFn != nil {
			connTimeout := time.Duration(p.ConnectTimeoutSec) * time.Second
			opts.SetCustomOpenConnectionFn(makeProxyOpenConnFn(dialFn, tlsCfg, connTimeout))
		}
	}

	return opts, maskedID, nil
}

// makeProxyOpenConnFn integrates a custom DialContext function (e.g. from
// internal/proxy) with paho for tcp://, ssl://, ws://, and wss:// brokers.
func makeProxyOpenConnFn(
	dialFn func(ctx context.Context, network, addr string) (net.Conn, error),
	tlsCfg *tls.Config,
	connectTimeout time.Duration,
) mqtt.OpenConnectionFunc {
	return func(uri *url.URL, options mqtt.ClientOptions) (net.Conn, error) {
		timeout := connectTimeout
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		switch uri.Scheme {
		case "tcp", "mqtt":
			return dialFn(ctx, "tcp", uri.Host)

		case "ssl", "tls", "mqtts", "tcps", "mqtt+ssl":
			rawConn, err := dialFn(ctx, "tcp", uri.Host)
			if err != nil {
				return nil, err
			}
			cfg := tlsCfg
			if cfg == nil {
				cfg = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: uri.Hostname()}
			} else {
				cfg = cfg.Clone()
				if cfg.ServerName == "" {
					cfg.ServerName = uri.Hostname()
				}
			}
			tlsConn := tls.Client(rawConn, cfg)
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				_ = rawConn.Close()
				return nil, err
			}
			return tlsConn, nil

		case "ws", "wss":
			dialURI := *uri
			dialURI.User = nil
			tr := &http.Transport{
				DialContext: dialFn,
			}
			if uri.Scheme == "wss" {
				if tlsCfg != nil {
					tr.TLSClientConfig = tlsCfg.Clone()
				} else {
					tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
				}
			}
			wsConn, _, err := websocket.Dial(ctx, dialURI.String(), &websocket.DialOptions{
				Subprotocols: []string{"mqtt"},
				HTTPClient: &http.Client{
					Transport: tr,
					Timeout:   timeout,
				},
			})
			if err != nil {
				return nil, err
			}
			return websocket.NetConn(context.Background(), wsConn, websocket.MessageBinary), nil

		default:
			return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidBrokerURL, uri.Scheme)
		}
	}
}
