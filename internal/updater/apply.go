package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// MaxBootFailures matches inut-opc's 3-strike crash-loop rollback threshold.
	MaxBootFailures = 3

	// DefaultMaxDownloadBytes caps binary download size to protect low-RAM edge devices.
	DefaultMaxDownloadBytes = 128 << 20 // 128 MiB
)

// HealthState is persisted in <StateDir>/.health to detect crash loops across restarts.
type HealthState struct {
	Version         string    `json:"version"`
	PreviousVersion string    `json:"previous_version,omitempty"`
	BootCount       int       `json:"boot_count"`
	RollbackPath    string    `json:"rollback_path,omitempty"`
	UpdatedAt       time.Time `json:"updated_at,omitempty"`
}

// CheckResult is returned by Updater.Check (pure read-only inspection).
type CheckResult struct {
	CurrentVersion  string    `json:"current_version"`
	LatestVersion   string    `json:"latest_version,omitempty"`
	Available       bool      `json:"available"`
	Blocklisted     bool      `json:"blocklisted,omitempty"`
	SHA256          string    `json:"sha256,omitempty"`
	VerifiedEd25519 bool      `json:"verified_ed25519"`
	Channel         string    `json:"channel,omitempty"`
	ReleaseNotes    string    `json:"release_notes,omitempty"`
	Manifest        *Manifest `json:"manifest,omitempty"`
	Blocklist       []string  `json:"blocklist,omitempty"`
	CheckedAt       time.Time `json:"checked_at"`
	Error           string    `json:"error,omitempty"`
}

// ApplyResult summarizes a verified OTA download & atomic binary swap.
type ApplyResult struct {
	Applied         bool      `json:"applied"`
	PreviousVersion string    `json:"previous_version"`
	NewVersion      string    `json:"new_version"`
	SHA256          string    `json:"sha256"`
	VerifiedEd25519 bool      `json:"verified_ed25519"`
	TargetBinary    string    `json:"target_binary"`
	RollbackPath    string    `json:"rollback_path,omitempty"`
	RestartRequired bool      `json:"restart_required"`
	AppliedAt       time.Time `json:"applied_at"`
}

// RollbackResult reports the outcome of a 3-strike startup health evaluation.
type RollbackResult struct {
	BootCount       int    `json:"boot_count"`
	ActiveVersion   string `json:"active_version"`
	RolledBack      bool   `json:"rolled_back"`
	FailedVersion   string `json:"failed_version,omitempty"`
	RestoredVersion string `json:"restored_version,omitempty"`
	Blocklisted     bool   `json:"blocklisted,omitempty"`
}

// Options configures an Updater instance.
type Options struct {
	StateDir          string
	TargetBinaryPath  string
	CurrentVersion    string
	ManifestURL       string
	Channel           string
	DeviceID          string
	PubKey            ed25519.PublicKey
	HTTPClient        *http.Client
	AllowInsecureHTTP bool
	MaxDownloadBytes  int64
}

// Updater manages Ed25519-verified OTA checks, staged downloads (.dl/),
// atomic binary swaps, .health 3-strike crash-loop rollback, and .blocklist.
type Updater struct {
	mu                sync.Mutex
	stateDir          string
	targetBinaryPath  string
	currentVersion    string
	manifestURL       string
	channel           string
	deviceID          string
	pubKey            ed25519.PublicKey
	httpClient        *http.Client
	allowInsecureHTTP bool
	maxDownloadBytes  int64
}

// New constructs an Updater with safe defaults.
func New(opts Options) *Updater {
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	maxBytes := opts.MaxDownloadBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxDownloadBytes
	}
	channel := strings.TrimSpace(opts.Channel)
	if channel == "" {
		channel = "stable"
	}
	return &Updater{
		stateDir:          strings.TrimSpace(opts.StateDir),
		targetBinaryPath:  strings.TrimSpace(opts.TargetBinaryPath),
		currentVersion:    strings.TrimSpace(opts.CurrentVersion),
		manifestURL:       strings.TrimSpace(opts.ManifestURL),
		channel:           channel,
		deviceID:          strings.TrimSpace(opts.DeviceID),
		pubKey:            opts.PubKey,
		httpClient:        client,
		allowInsecureHTTP: opts.AllowInsecureHTTP,
		maxDownloadBytes:  maxBytes,
	}
}

func (u *Updater) dlDir() string         { return filepath.Join(u.stateDir, ".dl") }
func (u *Updater) healthPath() string    { return filepath.Join(u.stateDir, ".health") }
func (u *Updater) blocklistPath() string { return filepath.Join(u.stateDir, ".blocklist") }
func (u *Updater) currentPath() string   { return filepath.Join(u.stateDir, "current") }

// Check fetches the remote manifest, checks the local .blocklist, validates
// semver & HTTPS rules, and verifies the Ed25519 signature without downloading
// or modifying any binary.
func (u *Updater) Check(ctx context.Context) (CheckResult, error) {
	now := time.Now().UTC()
	bl, _ := u.Blocklist()
	res := CheckResult{
		CurrentVersion: u.currentVersion,
		Channel:        u.channel,
		Blocklist:      bl,
		CheckedAt:      now,
	}
	if u.manifestURL == "" {
		return res, errors.New("updater manifest URL is not configured")
	}

	m, err := FetchManifest(ctx, u.httpClient, u.manifestURL, QueryParams{
		DeviceID:       u.deviceID,
		Channel:        u.channel,
		CurrentVersion: u.currentVersion,
		Binary:         "kspcam",
		BinaryVersion:  u.currentVersion,
	}, u.allowInsecureHTTP)
	if err != nil {
		res.Error = err.Error()
		return res, err
	}

	res.LatestVersion = m.Version
	res.SHA256 = m.SHA256
	res.ReleaseNotes = m.ReleaseNotes
	mCopy := m
	res.Manifest = &mCopy

	if len(u.pubKey) == ed25519.PublicKeySize {
		if sigErr := VerifyManifestSignature(m, u.pubKey); sigErr == nil {
			res.VerifiedEd25519 = true
		} else {
			res.Error = sigErr.Error()
		}
	}

	if blocked, _ := u.IsBlocklisted(m.Version); blocked {
		res.Blocklisted = true
		res.Available = false
		return res, nil
	}

	if err := ValidateManifest(m, u.currentVersion, ValidateOptions{
		BinaryVersion:     u.currentVersion,
		AllowInsecureHTTP: u.allowInsecureHTTP,
		AllowSameOrOlder:  true,
	}); err != nil {
		res.Error = err.Error()
		return res, nil
	}

	isNewer := true
	if u.currentVersion != "" && ValidateVersion(u.currentVersion) == nil {
		isNewer = CompareVersions(m.Version, u.currentVersion) > 0
	}
	if isNewer && (len(u.pubKey) == 0 || res.VerifiedEd25519) {
		res.Available = true
	}
	return res, nil
}

// Apply downloads the artifact into .dl/, verifies SHA-256 and Ed25519
// signature, backs up the previous binary, performs an atomic binary swap, and
// initializes .health for 3-strike rollback tracking.
func (u *Updater) Apply(ctx context.Context, m Manifest) (ApplyResult, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if u.stateDir == "" {
		return ApplyResult{}, errors.New("updater state directory is required")
	}
	if u.targetBinaryPath == "" {
		return ApplyResult{}, errors.New("updater target binary path is required")
	}
	if len(u.pubKey) != ed25519.PublicKeySize {
		return ApplyResult{}, errors.New("Ed25519 public key is required before applying OTA")
	}

	if err := ValidateManifest(m, u.currentVersion, ValidateOptions{
		BinaryVersion:     u.currentVersion,
		AllowInsecureHTTP: u.allowInsecureHTTP,
	}); err != nil {
		return ApplyResult{}, err
	}

	blocked, err := u.isBlocklistedLocked(m.Version)
	if err != nil {
		return ApplyResult{}, err
	}
	if blocked {
		return ApplyResult{}, fmt.Errorf("OTA version %s is blocklisted after repeated crash loops", m.Version)
	}

	// Verify Ed25519 signature BEFORE downloading artifact.
	if err := VerifyManifestSignature(m, u.pubKey); err != nil {
		return ApplyResult{}, err
	}

	if err := os.MkdirAll(u.dlDir(), 0o755); err != nil {
		return ApplyResult{}, fmt.Errorf("create staging dir: %w", err)
	}

	stagedPath := filepath.Join(u.dlDir(), m.Version+".bin")
	partPath := stagedPath + ".part-" + randHex(4)
	defer func() {
		_ = os.Remove(partPath)
	}()

	actualSHA, err := u.downloadToFile(ctx, m.URL, partPath)
	if err != nil {
		return ApplyResult{}, err
	}
	if err := os.Rename(partPath, stagedPath); err != nil {
		return ApplyResult{}, fmt.Errorf("finalize staged download: %w", err)
	}
	defer func() {
		_ = os.Remove(stagedPath)
	}()

	// Verify SHA-256 + Ed25519 signature on the staged file on disk.
	if err := VerifyArtifact(stagedPath, m, u.pubKey); err != nil {
		return ApplyResult{}, err
	}
	if actualSHA != strings.ToLower(strings.TrimSpace(m.SHA256)) {
		return ApplyResult{}, fmt.Errorf("streaming SHA-256 mismatch: %s != %s", actualSHA, m.SHA256)
	}

	rollbackPath, err := atomicSwapBinary(stagedPath, u.targetBinaryPath)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("atomic binary swap: %w", err)
	}

	now := time.Now().UTC()
	health := HealthState{
		Version:         m.Version,
		PreviousVersion: u.currentVersion,
		BootCount:       0,
		RollbackPath:    rollbackPath,
		UpdatedAt:       now,
	}
	if err := writeJSONAtomic(u.healthPath(), health); err != nil {
		return ApplyResult{}, fmt.Errorf("write .health: %w", err)
	}
	if err := writeBytesAtomic(u.currentPath(), []byte(m.Version+"\n"), 0o644); err != nil {
		return ApplyResult{}, fmt.Errorf("write current marker: %w", err)
	}

	prev := u.currentVersion
	u.currentVersion = m.Version

	return ApplyResult{
		Applied:         true,
		PreviousVersion: prev,
		NewVersion:      m.Version,
		SHA256:          actualSHA,
		VerifiedEd25519: true,
		TargetBinary:    u.targetBinaryPath,
		RollbackPath:    rollbackPath,
		RestartRequired: true,
		AppliedAt:       now,
	}, nil
}

func (u *Updater) downloadToFile(ctx context.Context, rawURL, destPath string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := u.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download OTA binary: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download OTA binary: HTTP %d", resp.StatusCode)
	}

	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return "", fmt.Errorf("create staged file: %w", err)
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, u.maxDownloadBytes+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil {
		return "", fmt.Errorf("stream OTA download: %w", copyErr)
	}
	if n == 0 {
		return "", errors.New("downloaded OTA binary is empty")
	}
	if n > u.maxDownloadBytes {
		return "", fmt.Errorf("downloaded OTA binary exceeds maximum size %d bytes", u.maxDownloadBytes)
	}
	if syncErr != nil {
		return "", syncErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// atomicSwapBinary stages stagedSrc next to targetPath on the same filesystem,
// preserves the previous binary at targetPath+".prev", and swaps atomically.
// On failure, it restores the previous binary automatically.
func atomicSwapBinary(stagedSrc, targetPath string) (string, error) {
	targetDir := filepath.Dir(targetPath)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", err
	}

	perm := os.FileMode(0o755)
	hasExisting := false
	if fi, err := os.Stat(targetPath); err == nil && !fi.IsDir() {
		hasExisting = true
		if fi.Mode().Perm() != 0 {
			perm = fi.Mode().Perm()
		}
	}

	nextPath := filepath.Join(targetDir, fmt.Sprintf(".%s.ota-next-%s", filepath.Base(targetPath), randHex(5)))
	if err := copyFileSynced(stagedSrc, nextPath, perm); err != nil {
		_ = os.Remove(nextPath)
		return "", err
	}

	rollbackPath := targetPath + ".prev"
	if hasExisting {
		if runtime.GOOS == "windows" {
			// Windows forbids renaming onto a running exe, but allows renaming the
			// running exe aside first, then moving the new binary into place.
			_ = os.Remove(rollbackPath)
			if err := os.Rename(targetPath, rollbackPath); err != nil {
				_ = os.Remove(nextPath)
				return "", fmt.Errorf("move current binary aside: %w", err)
			}
			if err := os.Rename(nextPath, targetPath); err != nil {
				_ = os.Rename(rollbackPath, targetPath)
				_ = os.Remove(nextPath)
				return "", fmt.Errorf("activate new binary: %w", err)
			}
			return rollbackPath, nil
		}

		// POSIX: copy existing binary to rollback backup first, then atomic rename.
		prevTmp := rollbackPath + ".tmp-" + randHex(4)
		if err := copyFileSynced(targetPath, prevTmp, perm); err != nil {
			_ = os.Remove(prevTmp)
			_ = os.Remove(nextPath)
			return "", fmt.Errorf("backup previous binary: %w", err)
		}
		if err := os.Rename(prevTmp, rollbackPath); err != nil {
			_ = os.Remove(prevTmp)
			_ = os.Remove(nextPath)
			return "", fmt.Errorf("commit rollback backup: %w", err)
		}
	}

	if err := os.Rename(nextPath, targetPath); err != nil {
		_ = os.Remove(nextPath)
		return "", fmt.Errorf("rename new binary into place: %w", err)
	}
	if !hasExisting {
		return "", nil
	}
	return rollbackPath, nil
}

// ReadHealth reads <StateDir>/.health (returns zero HealthState if absent).
func (u *Updater) ReadHealth() (HealthState, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.readHealthLocked()
}

func (u *Updater) readHealthLocked() (HealthState, error) {
	raw, err := os.ReadFile(u.healthPath())
	if err != nil {
		if os.IsNotExist(err) {
			return HealthState{Version: u.currentVersion}, nil
		}
		return HealthState{}, err
	}
	var h HealthState
	if err := json.Unmarshal(raw, &h); err != nil {
		return HealthState{Version: u.currentVersion}, nil
	}
	return h, nil
}

// MarkHealthy resets boot_count to 0 once the updated binary has stabilized.
func (u *Updater) MarkHealthy(version string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	h, err := u.readHealthLocked()
	if err != nil {
		return err
	}
	if strings.TrimSpace(version) != "" {
		h.Version = strings.TrimSpace(version)
	}
	h.BootCount = 0
	h.UpdatedAt = time.Now().UTC()
	return writeJSONAtomic(u.healthPath(), h)
}

// RecordBootAndCheckRollback increments .health boot_count on startup. If the
// active OTA version fails to reach healthy state 3 consecutive times
// (boot_count >= MaxBootFailures), it adds the version to .blocklist and
// atomically rolls back to the preserved previous binary.
func (u *Updater) RecordBootAndCheckRollback() (RollbackResult, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	h, err := u.readHealthLocked()
	if err != nil {
		return RollbackResult{}, err
	}
	activeVer := strings.TrimSpace(h.Version)
	if activeVer == "" {
		activeVer = u.currentVersion
	}
	h.Version = activeVer
	h.BootCount++
	h.UpdatedAt = time.Now().UTC()
	if err := writeJSONAtomic(u.healthPath(), h); err != nil {
		return RollbackResult{}, err
	}

	res := RollbackResult{
		BootCount:     h.BootCount,
		ActiveVersion: activeVer,
	}
	if h.BootCount < MaxBootFailures {
		return res, nil
	}

	// 3-strike threshold reached: blocklist bad version & restore previous binary.
	if err := u.addToBlocklistLocked(activeVer); err != nil {
		return res, fmt.Errorf("blocklist version %s: %w", activeVer, err)
	}
	res.FailedVersion = activeVer
	res.Blocklisted = true

	rollbackPath := strings.TrimSpace(h.RollbackPath)
	if rollbackPath == "" && u.targetBinaryPath != "" {
		rollbackPath = u.targetBinaryPath + ".prev"
	}
	if rollbackPath != "" && u.targetBinaryPath != "" {
		if _, statErr := os.Stat(rollbackPath); statErr == nil {
			if _, swapErr := restoreRollbackBinary(rollbackPath, u.targetBinaryPath); swapErr != nil {
				return res, fmt.Errorf("restore rollback binary: %w", swapErr)
			}
		}
	}

	restoredVer := strings.TrimSpace(h.PreviousVersion)
	res.RolledBack = true
	res.RestoredVersion = restoredVer
	res.ActiveVersion = restoredVer

	nextHealth := HealthState{
		Version:   restoredVer,
		BootCount: 0,
		UpdatedAt: time.Now().UTC(),
	}
	if err := writeJSONAtomic(u.healthPath(), nextHealth); err != nil {
		return res, err
	}
	if restoredVer != "" {
		_ = writeBytesAtomic(u.currentPath(), []byte(restoredVer+"\n"), 0o644)
		u.currentVersion = restoredVer
	}
	return res, nil
}

func restoreRollbackBinary(rollbackPath, targetPath string) (bool, error) {
	perm := os.FileMode(0o755)
	if fi, err := os.Stat(rollbackPath); err == nil && fi.Mode().Perm() != 0 {
		perm = fi.Mode().Perm()
	}
	tmp := filepath.Join(filepath.Dir(targetPath), fmt.Sprintf(".%s.rollback-%s", filepath.Base(targetPath), randHex(4)))
	if err := copyFileSynced(rollbackPath, tmp, perm); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	if runtime.GOOS == "windows" {
		bad := targetPath + ".failed-" + randHex(4)
		if _, err := os.Stat(targetPath); err == nil {
			_ = os.Rename(targetPath, bad)
		}
		if err := os.Rename(tmp, targetPath); err != nil {
			_ = os.Remove(tmp)
			return false, err
		}
		_ = os.Remove(bad)
		return true, nil
	}
	if err := os.Rename(tmp, targetPath); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	return true, nil
}

// Blocklist returns all versions recorded in <StateDir>/.blocklist.
func (u *Updater) Blocklist() ([]string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.readBlocklistLocked()
}

// IsBlocklisted reports whether version is in <StateDir>/.blocklist.
func (u *Updater) IsBlocklisted(version string) (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.isBlocklistedLocked(version)
}

// AddToBlocklist appends version to <StateDir>/.blocklist atomically.
func (u *Updater) AddToBlocklist(version string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.addToBlocklistLocked(version)
}

func (u *Updater) isBlocklistedLocked(version string) (bool, error) {
	target := strings.TrimSpace(version)
	if target == "" {
		return false, nil
	}
	list, err := u.readBlocklistLocked()
	if err != nil {
		return false, err
	}
	for _, v := range list {
		if strings.EqualFold(v, target) || CompareVersions(v, target) == 0 {
			return true, nil
		}
	}
	return false, nil
}

func (u *Updater) readBlocklistLocked() ([]string, error) {
	if u.stateDir == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(u.blocklistPath())
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return []string{}, nil
	}
	var list []string
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &list); err == nil {
			return normalizeBlocklist(list), nil
		}
	}
	// Fallback: newline-delimited plaintext blocklist compatibility.
	for _, line := range strings.Split(trimmed, "\n") {
		if v := strings.TrimSpace(line); v != "" {
			list = append(list, v)
		}
	}
	return normalizeBlocklist(list), nil
}

func (u *Updater) addToBlocklistLocked(version string) error {
	v := strings.TrimSpace(version)
	if v == "" {
		return nil
	}
	list, err := u.readBlocklistLocked()
	if err != nil {
		return err
	}
	for _, existing := range list {
		if strings.EqualFold(existing, v) {
			return nil
		}
	}
	list = append(list, v)
	list = normalizeBlocklist(list)
	return writeJSONAtomic(u.blocklistPath(), list)
}

func normalizeBlocklist(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func copyFileSynced(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeBytesAtomic(path, data, 0o644)
}

func writeBytesAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp-%s", path, randHex(5))
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func randHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
