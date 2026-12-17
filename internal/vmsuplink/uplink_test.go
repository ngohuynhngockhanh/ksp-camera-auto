package vmsuplink

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
)

func TestIdentityPersistenceAndMachineID(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	id1, err := LoadOrCreateIdentity(IdentityOptions{
		ConfigPath: cfgPath,
		BoxID:      "inut-box-01",
		BoxName:    "KSP Edge Box 01",
	})
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity #1: %v", err)
	}
	if len(id1.PubKey) != ed25519.PublicKeySize || len(id1.MachineID) != 64 {
		t.Fatalf("unexpected identity: pubLen=%d machineIDLen=%d", len(id1.PubKey), len(id1.MachineID))
	}
	st, err := os.Stat(id1.KeyPath)
	if err != nil {
		t.Fatalf("stat key file: %v", err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("key file permissions %o too open (want 0600)", st.Mode().Perm())
	}

	id2, err := LoadOrCreateIdentity(IdentityOptions{
		ConfigPath: cfgPath,
		BoxID:      "inut-box-01",
		BoxName:    "KSP Edge Box 01",
	})
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity #2: %v", err)
	}
	if id1.PubKeyEd25519B64 != id2.PubKeyEd25519B64 || id1.PubKeyFingerprint != id2.PubKeyFingerprint || id1.MachineID != id2.MachineID {
		t.Fatalf("identity did not persist deterministically across reloads")
	}
}

func TestHandshakeCanonicalEd25519AndStrictBearerAuth(t *testing.T) {
	dir := t.TempDir()
	id, err := LoadOrCreateIdentity(IdentityOptions{
		ConfigPath: filepath.Join(dir, "config.yaml"),
		BoxID:      "inut-204-36",
		BoxName:    "Edge Box 36",
		MachineID:  strings.Repeat("a", 64),
	})
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	fixedNow := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	now := fixedNow
	svc, err := NewService(ServiceOptions{
		Identity:        id,
		Enabled:         true,
		KspcamVersion:   "v2.1.0",
		SessionTTLHours: 12,
		NowFunc:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Mint pairing token (TTL 30m).
	minted, err := svc.MintPairingToken(30, "ControlRoom")
	if err != nil {
		t.Fatalf("MintPairingToken: %v", err)
	}
	if !strings.HasPrefix(minted.PairingToken, PairingTokenPrefix) || len(minted.PairingToken) != len(PairingTokenPrefix)+32 {
		t.Fatalf("unexpected pairing token format %q", minted.PairingToken)
	}
	// PairingInfo and Status must NEVER echo the secret pairing token.
	info := svc.PairingInfo()
	if !info.HasToken || info.PairingToken != "" {
		t.Fatalf("PairingInfo leaked token or lost HasToken: %+v", info)
	}
	statusJSON, _ := json.Marshal(svc.Status())
	if strings.Contains(string(statusJSON), minted.PairingToken) {
		t.Fatalf("Status() leaked pairing token!")
	}

	// Wrong pairing token rejected.
	if _, err := svc.Handshake(HandshakeRequest{
		ClientID:     "vms-1",
		Nonce:        "0123456789abcdef0123456789abcdef",
		PairingToken: "kspvms_wrongtoken00000000000000000000",
	}); !errors.Is(err, ErrPairingTokenInvalid) {
		t.Fatalf("expected ErrPairingTokenInvalid, got %v", err)
	}

	// Valid handshake -> verify exact canonical Ed25519 signature string.
	nonce := "deadbeef0123456789abcdef01234567"
	hs, err := svc.Handshake(HandshakeRequest{
		ClientID:     "vms-desktop-01",
		ClientName:   "KSP VMS Control Room",
		Nonce:        nonce,
		PairingToken: minted.PairingToken,
	})
	if err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	if hs.Protocol != UplinkProtocolVersion || hs.BoxID != id.BoxID || hs.MachineID != id.MachineID || hs.Nonce != nonce {
		t.Fatalf("unexpected handshake fields: %+v", hs)
	}
	if hs.SigEd25519 == "" || hs.SigEd25519 != hs.SignatureEd25519 {
		t.Fatalf("sig_ed25519 and signature_ed25519 mismatch")
	}

	pubBytes, err := base64.StdEncoding.DecodeString(hs.BoxPubKeyEd25519)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		t.Fatalf("decode pubkey: %v", err)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(hs.SigEd25519)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		t.Fatalf("decode sig: %v", err)
	}
	expectedCanonical := "kspvms-v1|" + hs.BoxID + "|" + hs.MachineID + "|" + hs.Nonce + "|" + "1797508800"
	if string(CanonicalHandshakePayload(hs.BoxID, hs.MachineID, hs.Nonce, hs.TS)) != expectedCanonical {
		t.Fatalf("canonical payload mismatch: got %q want %q", CanonicalHandshakePayload(hs.BoxID, hs.MachineID, hs.Nonce, hs.TS), expectedCanonical)
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(expectedCanonical), sigBytes) {
		t.Fatalf("Ed25519 signature verification FAILED on canonical string %q", expectedCanonical)
	}

	// Verify RequireSession middleware strictly accepts Bearer header and REJECTS ?token=.
	protected := svc.RequireSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, ok := ClaimsFromContext(r.Context())
		if !ok || claims.ClientID != "vms-desktop-01" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Valid Bearer header -> 200 OK
	reqOK := httptest.NewRequest(http.MethodGet, "/api/vms/catalog", nil)
	reqOK.Header.Set("Authorization", "Bearer "+hs.SessionToken)
	recOK := httptest.NewRecorder()
	protected.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("Bearer header auth = %d, want 200", recOK.Code)
	}

	// 2. ?token= query param ONLY -> 401 Unauthorized
	reqQuery := httptest.NewRequest(http.MethodGet, "/api/vms/catalog?token="+hs.SessionToken, nil)
	recQuery := httptest.NewRecorder()
	protected.ServeHTTP(recQuery, reqQuery)
	if recQuery.Code != http.StatusUnauthorized {
		t.Fatalf("?token= query auth = %d, want 401", recQuery.Code)
	}

	// 3. ?token= query param EVEN WITH valid Bearer header -> STILL 401 Unauthorized!
	reqBoth := httptest.NewRequest(http.MethodGet, "/api/vms/catalog?token="+hs.SessionToken, nil)
	reqBoth.Header.Set("Authorization", "Bearer "+hs.SessionToken)
	recBoth := httptest.NewRecorder()
	protected.ServeHTTP(recBoth, reqBoth)
	if recBoth.Code != http.StatusUnauthorized {
		t.Fatalf("?token= + Bearer = %d, want 401", recBoth.Code)
	}

	// 4. Active session count == 1; after 12h+1s expiry -> invalid session & count == 0.
	if got := svc.Status().ActiveSessions; got != 1 {
		t.Fatalf("ActiveSessions = %d, want 1", got)
	}
	now = fixedNow.Add(12*time.Hour + time.Second)
	if _, err := svc.VerifySessionToken(hs.SessionToken); !errors.Is(err, ErrInvalidSessionToken) {
		t.Fatalf("expected expired token rejection, got %v", err)
	}
	if got := svc.Status().ActiveSessions; got != 0 {
		t.Fatalf("ActiveSessions after expiry = %d, want 0", got)
	}
}

// Synthetic minimal valid H.264 Annex-B SPS (640x360 Baseline), PPS, IDR, and P-frame
// matching internal/fmp4/muxer_test.go so livehub emits real ftyp+moov and moof+mdat boxes.
var (
	testH264SPS = []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xC0, 0x1E, 0xDA, 0x02, 0x80, 0xB4, 0x88}
	testH264PPS = []byte{0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x3C, 0x80}
	testH264IDR = []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x00, 0x11, 0x22, 0x33, 0x44}
	testH264P   = []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x9A, 0x22, 0x33, 0x44, 0x55}
)

type syntheticLiveSource struct {
	frames []dahua.MediaFrame
	idx    int
}

func (s *syntheticLiveSource) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if s.idx >= len(s.frames) {
		<-ctx.Done()
		return dahua.MediaFrame{}, ctx.Err()
	}
	f := s.frames[s.idx]
	s.idx++
	return f, nil
}
func (s *syntheticLiveSource) MakeKeyFrame() error { return nil }
func (s *syntheticLiveSource) Close() error        { return nil }
func (s *syntheticLiveSource) Transport() string   { return "rtsp" }

func parseTopLevelMP4Boxes(data []byte) ([]string, error) {
	var boxes []string
	off := 0
	for off < len(data) {
		if len(data)-off < 8 {
			return nil, errors.New("truncated ISO-BMFF box header")
		}
		size := int(binary.BigEndian.Uint32(data[off : off+4]))
		boxType := string(data[off+4 : off+8])
		if size < 8 || off+size > len(data) {
			return nil, errors.New("invalid ISO-BMFF box size for " + boxType)
		}
		boxes = append(boxes, boxType)
		off += size
	}
	return boxes, nil
}

func TestServeFMP4FeedStripsTagsDropsTextAndG711ProducesValidISOBMFF(t *testing.T) {
	// Unit-check FilterFMP4Packet directly first.
	if _, ok := FilterFMP4Packet(livehub.Packet{IsText: true, Payload: []byte(`{"type":"meta"}`)}); ok {
		t.Fatal("FilterFMP4Packet must drop IsText JSON metadata")
	}
	if _, ok := FilterFMP4Packet(livehub.Packet{Payload: []byte{livehub.TagG711A, 1, 2, 3}}); ok {
		t.Fatal("FilterFMP4Packet must drop TagG711A (0x03)")
	}
	if _, ok := FilterFMP4Packet(livehub.Packet{Payload: []byte{livehub.TagG711U, 1, 2, 3}}); ok {
		t.Fatal("FilterFMP4Packet must drop TagG711U (0x04)")
	}
	if raw, ok := FilterFMP4Packet(livehub.Packet{Payload: []byte{livehub.TagFMP4Init, 'f', 't', 'y', 'p'}}); !ok || string(raw) != "ftyp" {
		t.Fatalf("FilterFMP4Packet TagFMP4Init = (%q, %v), want (\"ftyp\", true)", string(raw), ok)
	}

	// End-to-end livehub -> ServeFMP4Feed test with H.264 IDR + P-frame + G.711A sidecar audio.
	idrPayload := append(append(append([]byte(nil), testH264SPS...), testH264PPS...), testH264IDR...)
	hub := livehub.New(func(_ context.Context, _ livehub.StreamKey) (livehub.StreamSource, error) {
		return &syntheticLiveSource{
			frames: []dahua.MediaFrame{
				{Kind: dahua.FrameVideo, Codec: dahua.CodecH264, IsKeyframe: true, FPS: 25, TimestampMs: 1000, Payload: idrPayload},
				{Kind: dahua.FrameAudio, Codec: dahua.CodecG711A, SampleRate: 8000, Channels: 1, TimestampMs: 1020, Payload: []byte{0xD5, 0xD5, 0xD5, 0xD5}},
				{Kind: dahua.FrameVideo, Codec: dahua.CodecH264, IsKeyframe: false, FPS: 25, TimestampMs: 1040, Payload: testH264P},
			},
		}, nil
	}, livehub.Config{MaxStreams: 4, IdleGrace: 50 * time.Millisecond})
	defer hub.Close()

	sub, err := hub.Subscribe(context.Background(), livehub.StreamKey{DeviceID: "cam1", Channel: 0, Stream: 0}, livehub.ModeFMP4)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	rec := httptest.NewRecorder()
	_ = ServeFMP4Feed(ctx, rec, sub)

	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Fatalf("Content-Type = %q, want video/mp4", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	if codecHdr := rec.Header().Get("X-Ksp-Codec"); codecHdr == "" {
		t.Fatalf("expected X-Ksp-Codec header from StreamMeta")
	}

	raw := rec.Body.Bytes()
	if len(raw) < 64 {
		t.Fatalf("expected valid fMP4 stream bytes, got only %d bytes", len(raw))
	}
	boxes, err := parseTopLevelMP4Boxes(raw)
	if err != nil {
		t.Fatalf("parseTopLevelMP4Boxes failed (possible unstripped tag or leaked JSON/G.711): %v", err)
	}
	joined := strings.Join(boxes, ",")
	if !strings.HasPrefix(joined, "ftyp,moov,moof,mdat") {
		t.Fatalf("expected ISO-BMFF ftyp,moov,moof,mdat prefix, got boxes: %s", joined)
	}
}
