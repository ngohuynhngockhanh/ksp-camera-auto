// Package vmsuplink implements the Hardware-Locked KSP VMS Uplink / Feeder
// contract (/api/vms/*) consumed by KSP VMS Desktop (ksp-vms-server).
// It provides deterministic hardware Machine-ID derivation, persistent Box
// Ed25519 attestation, constant-time pairing token + 12h HMAC-SHA256 Bearer
// session management, and zero-transcode ISO-BMFF fMP4 / WebSocket livehub fan-out.
package vmsuplink

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

const defaultEd25519KeyFilename = ".kspcam-vms-ed25519.key"

// Identity holds the persistent cryptographic identity and hardware fingerprint
// of this kspcam appliance box.
type Identity struct {
	BoxID             string
	BoxName           string
	MachineID         string
	HWClass           string
	PubKey            ed25519.PublicKey
	PrivKey           ed25519.PrivateKey
	PubKeyEd25519B64  string
	PubKeyFingerprint string // SHA-256 hex prefix (16 chars) of raw 32-byte Ed25519 pubkey
	BoxCertB64        string // Optional iNut factory-signed Ed25519 box certificate (base64 JSON)
	KeyPath           string
}

// IdentityOptions configures how LoadOrCreateIdentity resolves BoxID, key path,
// and optional factory certificate.
type IdentityOptions struct {
	ConfigPath     string
	BoxID          string
	BoxName        string
	EventsBoxID    string
	Ed25519KeyPath string
	BoxCertPath    string
	MachineID      string // optional override for deterministic unit tests
}

// DefaultKeyPath returns the default on-disk path for the box's Ed25519 keypair.
func DefaultKeyPath(configPath string) string {
	dir := config.DefaultDataDir(configPath)
	return filepath.Join(dir, defaultEd25519KeyFilename)
}

// LoadOrCreateIdentity loads (or generates and persists with mode 0600) the box's
// Ed25519 keypair and computes its deterministic hardware MachineID.
func LoadOrCreateIdentity(opts IdentityOptions) (Identity, error) {
	keyPath := strings.TrimSpace(opts.Ed25519KeyPath)
	if keyPath == "" {
		if strings.TrimSpace(opts.ConfigPath) != "" {
			keyPath = DefaultKeyPath(opts.ConfigPath)
		}
	}

	var (
		pub  ed25519.PublicKey
		priv ed25519.PrivateKey
		err  error
	)
	if keyPath != "" {
		pub, priv, err = loadOrPersistEd25519Key(keyPath)
	} else {
		pub, priv, err = ed25519.GenerateKey(rand.Reader)
	}
	if err != nil {
		return Identity{}, fmt.Errorf("vmsuplink: init ed25519 identity: %w", err)
	}

	machineID := strings.TrimSpace(opts.MachineID)
	if machineID == "" {
		machineID = ReadMachineID()
	}

	boxID := firstNonEmpty(opts.BoxID, opts.EventsBoxID, sanitizeBoxID(hostnameSafe()))
	if boxID == "" {
		short := machineID
		if len(short) > 8 {
			short = short[:8]
		}
		boxID = "kspcam-" + short
	}
	boxName := firstNonEmpty(opts.BoxName, boxID)

	var boxCertB64 string
	if cp := strings.TrimSpace(opts.BoxCertPath); cp != "" {
		if raw, rerr := os.ReadFile(cp); rerr == nil && len(strings.TrimSpace(string(raw))) > 0 {
			trimmed := strings.TrimSpace(string(raw))
			// Accept either pre-encoded base64 or raw JSON cert on disk.
			if strings.HasPrefix(trimmed, "{") {
				boxCertB64 = base64.StdEncoding.EncodeToString([]byte(trimmed))
			} else {
				boxCertB64 = trimmed
			}
		}
	}

	pubB64 := base64.StdEncoding.EncodeToString(pub)
	fpSum := sha256.Sum256(pub)
	fpHex := hex.EncodeToString(fpSum[:])[:16]

	return Identity{
		BoxID:             boxID,
		BoxName:           boxName,
		MachineID:         machineID,
		HWClass:           runtime.GOOS + "-" + runtime.GOARCH,
		PubKey:            pub,
		PrivKey:           priv,
		PubKeyEd25519B64:  pubB64,
		PubKeyFingerprint: fpHex,
		BoxCertB64:        boxCertB64,
		KeyPath:           keyPath,
	}, nil
}

func loadOrPersistEd25519Key(path string) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	if raw, err := os.ReadFile(path); err == nil {
		trimmed := strings.TrimSpace(string(raw))
		if decoded, derr := base64.StdEncoding.DecodeString(trimmed); derr == nil {
			switch len(decoded) {
			case ed25519.SeedSize:
				priv := ed25519.NewKeyFromSeed(decoded)
				return priv.Public().(ed25519.PublicKey), priv, nil
			case ed25519.PrivateKeySize:
				priv := ed25519.PrivateKey(decoded)
				return priv.Public().(ed25519.PublicKey), priv, nil
			}
		}
		// Raw binary seed fallback
		if len(raw) == ed25519.SeedSize {
			priv := ed25519.NewKeyFromSeed(raw)
			return priv.Public().(ed25519.PublicKey), priv, nil
		}
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if mkErr := os.MkdirAll(dir, 0o750); mkErr != nil {
			return nil, nil, mkErr
		}
	}
	encoded := base64.StdEncoding.EncodeToString(priv.Seed()) + "\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(encoded), 0o600); err != nil {
		return nil, nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		// Fallback direct write on filesystems where atomic rename fails across mounts.
		if werr := os.WriteFile(path, []byte(encoded), 0o600); werr != nil {
			return nil, nil, werr
		}
	}
	return pub, priv, nil
}

// ReadMachineID computes a deterministic 64-char SHA-256 hex hardware identity
// without exposing raw system serial numbers or MAC addresses.
//
// Sources (combined cleanly per platform):
//   - Linux: /etc/machine-id, /sys/class/dmi/id/product_uuid, /proc/device-tree/serial-number, primary Ethernet MAC
//   - Windows: Registry HKLM\SOFTWARE\Microsoft\Cryptography MachineGuid, COMPUTERNAME, primary Ethernet MAC
//   - Fallback: hostname + primary MAC
func ReadMachineID() string {
	var parts []string

	if runtime.GOOS == "windows" {
		if guid := readWindowsMachineGuid(); guid != "" {
			parts = append(parts, "win-guid:"+guid)
		}
		if comp := strings.TrimSpace(os.Getenv("COMPUTERNAME")); comp != "" {
			parts = append(parts, "win-comp:"+strings.ToLower(comp))
		}
	} else {
		if mid := readTrimmedFile("/etc/machine-id"); mid != "" {
			parts = append(parts, "etc-mid:"+mid)
		} else if mid := readTrimmedFile("/var/lib/dbus/machine-id"); mid != "" {
			parts = append(parts, "dbus-mid:"+mid)
		}
		if uuid := readTrimmedFile("/sys/class/dmi/id/product_uuid"); uuid != "" {
			parts = append(parts, "dmi-uuid:"+uuid)
		}
		if dtSerial := readTrimmedFile("/proc/device-tree/serial-number"); dtSerial != "" {
			parts = append(parts, "dt-serial:"+dtSerial)
		}
	}

	if mac := readPrimaryEthernetMAC(); mac != "" {
		parts = append(parts, "mac:"+mac)
	}
	if len(parts) == 0 {
		if host := hostnameSafe(); host != "" {
			parts = append(parts, "host:"+strings.ToLower(host))
		} else {
			parts = append(parts, "fallback:kspcam-local")
		}
	}

	sum := sha256.Sum256([]byte("kspcam-hw-v1|" + strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:])
}

func readTrimmedFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00\r\n "))
}

func readWindowsMachineGuid() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "reg", "query", `HKLM\SOFTWARE\Microsoft\Cryptography`, "/v", "MachineGuid").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && strings.EqualFold(fields[0], "MachineGuid") {
			return strings.TrimSpace(fields[len(fields)-1])
		}
	}
	return ""
}

func readPrimaryEthernetMAC() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	type cand struct {
		prio int
		name string
		mac  string
	}
	var cands []cand
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 || len(iface.HardwareAddr) == 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		if strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "veth") ||
			strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "tun") ||
			strings.HasPrefix(name, "wg") {
			continue
		}
		prio := 10
		switch {
		case name == "end0" || name == "eth0":
			prio = 0
		case strings.HasPrefix(name, "en") || strings.HasPrefix(name, "eth"):
			prio = 1
		case strings.HasPrefix(name, "lan"):
			prio = 2
		}
		cands = append(cands, cand{
			prio: prio,
			name: name,
			mac:  strings.ToLower(iface.HardwareAddr.String()),
		})
	}
	if len(cands) == 0 {
		return ""
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].prio != cands[j].prio {
			return cands[i].prio < cands[j].prio
		}
		return cands[i].name < cands[j].name
	})
	return cands[0].mac
}

func hostnameSafe() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(h)
}

func sanitizeBoxID(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		case r == '.' || r == ' ':
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
