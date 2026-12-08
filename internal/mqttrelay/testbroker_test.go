package mqttrelay

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // Matches DC OTP spec
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/eclipse/paho.mqtt.golang/packets"
)

type brokerMessage struct {
	ClientID   string
	Topic      string
	Payload    []byte
	QoS        byte
	Retain     bool
	IsLWT      bool
	ReceivedAt time.Time
}

type brokerSession struct {
	clientID string
	conn     net.Conn
	writeMu  sync.Mutex
	subs     []string
	willFlag bool
	willTop  string
	willMsg  []byte
	willQoS  byte
	willRet  bool
	cleanDC  atomic.Bool
	replaced atomic.Bool
}

func (s *brokerSession) writePacket(pkt packets.ControlPacket) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	return pkt.Write(s.conn)
}

type fakeBrokerConfig struct {
	RequireClientIDPrefix string
	DCAPISecret           string
	RequireUsername       string
	RequirePassword       string
	EnableTLS             bool
	EnableWS              bool
	EnableWSS             bool
}

type fakeMQTTBroker struct {
	cfg fakeBrokerConfig

	tcpLn    net.Listener
	tcpAddr  string
	tlsLn    net.Listener
	tlsAddr  string
	wsSrv    *httptest.Server
	wssSrv   *httptest.Server
	caFile   string
	tlsCert  tls.Certificate

	mu           sync.Mutex
	sessions     map[string]*brokerSession
	allConns     map[net.Conn]struct{}
	messages     []brokerMessage
	retained     map[string]brokerMessage
	connectCount int
	authRejects  int
	clientIDs    []string
	protoVers    []byte
	rejectDial   bool
	closed       bool

	nextMsgID atomic.Uint32
	wg        sync.WaitGroup
}

func newFakeMQTTBroker(t *testing.T, cfg fakeBrokerConfig) *fakeMQTTBroker {
	t.Helper()
	b := &fakeMQTTBroker{
		cfg:      cfg,
		sessions: make(map[string]*brokerSession),
		allConns: make(map[net.Conn]struct{}),
		retained: make(map[string]brokerMessage),
	}

	// Plain TCP listener (always enabled).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fakeBroker tcp listen: %v", err)
	}
	b.tcpLn = ln
	b.tcpAddr = ln.Addr().String()
	b.wg.Add(1)
	go b.acceptLoop(ln)

	if cfg.EnableTLS || cfg.EnableWSS {
		caPEM, cert := generateSelfSignedCert(t)
		b.tlsCert = cert
		caPath := filepath.Join(t.TempDir(), "test-ca.pem")
		if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
			t.Fatalf("write test CA: %v", err)
		}
		b.caFile = caPath

		if cfg.EnableTLS {
			tln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
				MinVersion:   tls.VersionTLS12,
				Certificates: []tls.Certificate{cert},
			})
			if err != nil {
				t.Fatalf("fakeBroker tls listen: %v", err)
			}
			b.tlsLn = tln
			b.tlsAddr = tln.Addr().String()
			b.wg.Add(1)
			go b.acceptLoop(tln)
		}
	}

	wsHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		reject := b.rejectDial || b.closed
		b.mu.Unlock()
		if reject {
			http.Error(w, "broker unavailable", http.StatusServiceUnavailable)
			return
		}
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols:       []string{"mqtt", "mqttv3.1", "mqttv3.1.1"},
			InsecureSkipVerify: true,
		})
		if err != nil {
			return
		}
		netConn := websocket.NetConn(context.Background(), c, websocket.MessageBinary)
		b.handleConn(netConn)
	})

	if cfg.EnableWS {
		mux := http.NewServeMux()
		mux.Handle("/mqtt", wsHandler)
		b.wsSrv = httptest.NewServer(mux)
	}
	if cfg.EnableWSS {
		mux := http.NewServeMux()
		mux.Handle("/mqtt", wsHandler)
		srv := httptest.NewUnstartedServer(mux)
		srv.TLS = &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{b.tlsCert},
		}
		srv.StartTLS()
		b.wssSrv = srv
	}

	t.Cleanup(func() { b.Close() })
	return b
}

func (b *fakeMQTTBroker) TCPURL() string {
	return "tcp://" + b.tcpAddr
}

func (b *fakeMQTTBroker) TLSURL() string {
	return "ssl://" + b.tlsAddr
}

func (b *fakeMQTTBroker) WSURL() string {
	return strings.Replace(b.wsSrv.URL, "http://", "ws://", 1) + "/mqtt"
}

func (b *fakeMQTTBroker) WSSURL() string {
	return strings.Replace(b.wssSrv.URL, "https://", "wss://", 1) + "/mqtt"
}

func (b *fakeMQTTBroker) SetRejectNewConnections(reject bool) {
	b.mu.Lock()
	b.rejectDial = reject
	b.mu.Unlock()
}

func (b *fakeMQTTBroker) DropAllClientsAbruptly() {
	b.mu.Lock()
	conns := make([]net.Conn, 0, len(b.allConns))
	for c := range b.allConns {
		conns = append(conns, c)
	}
	b.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (b *fakeMQTTBroker) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	conns := make([]net.Conn, 0, len(b.allConns))
	for c := range b.allConns {
		conns = append(conns, c)
	}
	b.mu.Unlock()

	if b.tcpLn != nil {
		_ = b.tcpLn.Close()
	}
	if b.tlsLn != nil {
		_ = b.tlsLn.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
	if b.wsSrv != nil {
		b.wsSrv.CloseClientConnections()
		b.wsSrv.Close()
	}
	if b.wssSrv != nil {
		b.wssSrv.CloseClientConnections()
		b.wssSrv.Close()
	}
	b.wg.Wait()
}

func (b *fakeMQTTBroker) acceptLoop(ln net.Listener) {
	defer b.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		b.mu.Lock()
		reject := b.rejectDial || b.closed
		b.mu.Unlock()
		if reject {
			_ = conn.Close()
			continue
		}
		b.wg.Add(1)
		go func(c net.Conn) {
			defer b.wg.Done()
			b.handleConn(c)
		}(conn)
	}
}

func (b *fakeMQTTBroker) handleConn(conn net.Conn) {
	b.mu.Lock()
	b.allConns[conn] = struct{}{}
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.allConns, conn)
		b.mu.Unlock()
		_ = conn.Close()
	}()

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	pkt, err := packets.ReadPacket(conn)
	if err != nil {
		return
	}
	cp, ok := pkt.(*packets.ConnectPacket)
	if !ok {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	b.mu.Lock()
	b.protoVers = append(b.protoVers, cp.ProtocolVersion)
	b.mu.Unlock()

	// Enforce MQTT v3.1.1 (4) like 6.20:1993.
	if cp.ProtocolVersion != 4 {
		ack := packets.NewControlPacket(packets.Connack).(*packets.ConnackPacket)
		ack.ReturnCode = 0x01
		_ = ack.Write(conn)
		return
	}

	if !b.checkAuth(cp) {
		b.mu.Lock()
		b.authRejects++
		b.mu.Unlock()
		ack := packets.NewControlPacket(packets.Connack).(*packets.ConnackPacket)
		ack.ReturnCode = 0x05 // Not authorized
		_ = ack.Write(conn)
		return
	}

	sess := &brokerSession{
		clientID: cp.ClientIdentifier,
		conn:     conn,
		willFlag: cp.WillFlag,
		willTop:  cp.WillTopic,
		willMsg:  append([]byte(nil), cp.WillMessage...),
		willQoS:  cp.WillQos,
		willRet:  cp.WillRetain,
	}

	b.mu.Lock()
	if prev, exists := b.sessions[sess.clientID]; exists {
		prev.replaced.Store(true)
		_ = prev.conn.Close()
	}
	b.sessions[sess.clientID] = sess
	b.connectCount++
	b.clientIDs = append(b.clientIDs, sess.clientID)
	b.mu.Unlock()

	ack := packets.NewControlPacket(packets.Connack).(*packets.ConnackPacket)
	ack.ReturnCode = 0x00
	if err := sess.writePacket(ack); err != nil {
		return
	}

	defer func() {
		b.mu.Lock()
		if cur := b.sessions[sess.clientID]; cur == sess {
			delete(b.sessions, sess.clientID)
		}
		b.mu.Unlock()

		// Fire LWT on abrupt disconnect (not on clean DISCONNECT or duplicate replacement).
		if sess.willFlag && sess.willTop != "" && !sess.cleanDC.Load() && !sess.replaced.Load() {
			b.recordAndFanOut(brokerMessage{
				ClientID:   sess.clientID,
				Topic:      sess.willTop,
				Payload:    append([]byte(nil), sess.willMsg...),
				QoS:        sess.willQoS,
				Retain:     sess.willRet,
				IsLWT:      true,
				ReceivedAt: time.Now().UTC(),
			})
		}
	}()

	for {
		p, err := packets.ReadPacket(conn)
		if err != nil {
			return
		}
		switch m := p.(type) {
		case *packets.PublishPacket:
			if m.Qos == 1 {
				pa := packets.NewControlPacket(packets.Puback).(*packets.PubackPacket)
				pa.MessageID = m.MessageID
				_ = sess.writePacket(pa)
			}
			b.recordAndFanOut(brokerMessage{
				ClientID:   sess.clientID,
				Topic:      m.TopicName,
				Payload:    append([]byte(nil), m.Payload...),
				QoS:        m.Qos,
				Retain:     m.Retain,
				ReceivedAt: time.Now().UTC(),
			})

		case *packets.SubscribePacket:
			sa := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
			sa.MessageID = m.MessageID
			grants := make([]byte, len(m.Topics))
			for i, q := range m.Qoss {
				if q > 1 {
					q = 1
				}
				grants[i] = q
			}
			sa.ReturnCodes = grants

			b.mu.Lock()
			sess.subs = append(sess.subs, m.Topics...)
			var retainedToSend []brokerMessage
			for _, f := range m.Topics {
				for _, rm := range b.retained {
					if mqttTopicMatch(f, rm.Topic) {
						retainedToSend = append(retainedToSend, rm)
					}
				}
			}
			b.mu.Unlock()

			_ = sess.writePacket(sa)
			for _, rm := range retainedToSend {
				b.deliverToSession(sess, rm.Topic, rm.Payload, rm.QoS, true)
			}

		case *packets.UnsubscribePacket:
			ua := packets.NewControlPacket(packets.Unsuback).(*packets.UnsubackPacket)
			ua.MessageID = m.MessageID
			_ = sess.writePacket(ua)

		case *packets.PingreqPacket:
			pr := packets.NewControlPacket(packets.Pingresp).(*packets.PingrespPacket)
			_ = sess.writePacket(pr)

		case *packets.DisconnectPacket:
			sess.cleanDC.Store(true)
			return
		}
	}
}

func (b *fakeMQTTBroker) checkAuth(cp *packets.ConnectPacket) bool {
	if b.cfg.RequireClientIDPrefix != "" {
		return strings.HasPrefix(cp.ClientIdentifier, b.cfg.RequireClientIDPrefix)
	}
	if b.cfg.DCAPISecret != "" {
		parts := strings.Split(cp.ClientIdentifier, ".")
		if len(parts) < 5 || parts[0] != "DC" {
			return false
		}
		salt, station, expStr, sig := parts[1], parts[2], parts[3], parts[4]
		if len(salt) != 8 || station == "" {
			return false
		}
		expUnix, err := strconv.ParseInt(expStr, 10, 64)
		if err != nil || expUnix <= time.Now().Unix() {
			return false
		}
		sum := sha1.Sum([]byte(salt + station + expStr + b.cfg.DCAPISecret)) //nolint:gosec
		expected := base64.StdEncoding.EncodeToString(sum[:])
		return sig == expected
	}
	if b.cfg.RequireUsername != "" || b.cfg.RequirePassword != "" {
		return cp.Username == b.cfg.RequireUsername && string(cp.Password) == b.cfg.RequirePassword
	}
	return true
}

func (b *fakeMQTTBroker) recordAndFanOut(msg brokerMessage) {
	b.mu.Lock()
	b.messages = append(b.messages, msg)
	if msg.Retain {
		if len(msg.Payload) == 0 {
			delete(b.retained, msg.Topic)
		} else {
			b.retained[msg.Topic] = msg
		}
	}
	var targets []*brokerSession
	for _, s := range b.sessions {
		for _, f := range s.subs {
			if mqttTopicMatch(f, msg.Topic) {
				targets = append(targets, s)
				break
			}
		}
	}
	b.mu.Unlock()

	for _, s := range targets {
		b.deliverToSession(s, msg.Topic, msg.Payload, msg.QoS, false)
	}
}

// PublishFromBroker injects a message from the broker side to all matching
// subscribed clients (preserving the exact retain flag on delivery).
func (b *fakeMQTTBroker) PublishFromBroker(topic string, payload []byte, qos byte, retain bool) {
	b.mu.Lock()
	if retain {
		b.retained[topic] = brokerMessage{
			ClientID:   "broker",
			Topic:      topic,
			Payload:    append([]byte(nil), payload...),
			QoS:        qos,
			Retain:     true,
			ReceivedAt: time.Now().UTC(),
		}
	}
	var targets []*brokerSession
	for _, s := range b.sessions {
		for _, f := range s.subs {
			if mqttTopicMatch(f, topic) {
				targets = append(targets, s)
				break
			}
		}
	}
	b.mu.Unlock()

	for _, s := range targets {
		b.deliverToSession(s, topic, payload, qos, retain)
	}
}

func (b *fakeMQTTBroker) deliverToSession(s *brokerSession, topic string, payload []byte, qos byte, retain bool) {
	pub := packets.NewControlPacket(packets.Publish).(*packets.PublishPacket)
	pub.TopicName = topic
	pub.Payload = append([]byte(nil), payload...)
	pub.Qos = qos
	pub.Retain = retain
	if qos > 0 {
		id := uint16(b.nextMsgID.Add(1))
		if id == 0 {
			id = uint16(b.nextMsgID.Add(1))
		}
		pub.MessageID = id
	}
	_ = s.writePacket(pub)
}

func (b *fakeMQTTBroker) Messages() []brokerMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]brokerMessage, len(b.messages))
	copy(out, b.messages)
	return out
}

func (b *fakeMQTTBroker) Stats() (connects, rejects int, clientIDs []string, protoVers []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.connectCount, b.authRejects, append([]string(nil), b.clientIDs...), append([]byte(nil), b.protoVers...)
}

func (b *fakeMQTTBroker) ActiveSessions() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.sessions)
}

func (b *fakeMQTTBroker) HasSubscriber(filter string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.sessions {
		for _, sub := range s.subs {
			if sub == filter {
				return true
			}
		}
	}
	return false
}

func mqttTopicMatch(filter, topic string) bool {
	fParts := strings.Split(filter, "/")
	tParts := strings.Split(topic, "/")
	for i := 0; i < len(fParts); i++ {
		if fParts[i] == "#" {
			return true
		}
		if i >= len(tParts) {
			return false
		}
		if fParts[i] != "+" && fParts[i] != tParts[i] {
			return false
		}
	}
	return len(fParts) == len(tParts)
}

func generateSelfSignedCert(t *testing.T) ([]byte, tls.Certificate) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ecdsa key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create self-signed cert: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal ecdsa key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("x509 keypair: %v", err)
	}
	return certPEM, tlsCert
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for: %s", timeout, desc)
}

func formatMsgsDebug(msgs []brokerMessage) string {
	var sb strings.Builder
	for i, m := range msgs {
		fmt.Fprintf(&sb, "[%d] topic=%q qos=%d retain=%v lwt=%v payload=%q\n", i, m.Topic, m.QoS, m.Retain, m.IsLWT, string(m.Payload))
	}
	return sb.String()
}
