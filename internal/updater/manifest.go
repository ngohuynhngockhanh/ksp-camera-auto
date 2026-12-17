// Package updater implements Ed25519 + SHA-256 signed self-OTA updates
// reusing the inut-opc OTA manifest, verification, staging (.dl/), health
// (.health 3-strike rollback), and blocklist (.blocklist) design.
package updater

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxManifestBytes caps the JSON manifest payload size to prevent DoS.
	MaxManifestBytes = 1 << 20 // 1 MiB
)

var (
	versionRe = regexp.MustCompile(`^(?:v)?[0-9]+(?:\.[0-9]+){1,3}(?:[-+][A-Za-z0-9.-]+)?$`)
	sha256Re  = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
)

// Manifest matches the inut-opc OTA manifest contract.
type Manifest struct {
	Version      string `json:"version"`
	URL          string `json:"url"`
	SHA256       string `json:"sha256"`
	Signature    string `json:"signature"`
	MinBinary    string `json:"min_binary,omitempty"`
	Channel      string `json:"channel,omitempty"`
	Platform     string `json:"platform,omitempty"`
	Arch         string `json:"arch,omitempty"`
	Size         int64  `json:"size,omitempty"`
	ReleaseNotes string `json:"release_notes,omitempty"`
	PublishedAt  string `json:"published_at,omitempty"`
}

// ValidateOptions tunes manifest validation checks.
type ValidateOptions struct {
	BinaryVersion     string
	AllowInsecureHTTP bool // test-only opt-in; production strictly requires HTTPS
	AllowSameOrOlder  bool // check-only mode may inspect current version without failing
}

// QueryParams supplies optional query metadata when fetching a manifest.
type QueryParams struct {
	DeviceID       string
	Platform       string
	Arch           string
	Channel        string
	CurrentVersion string
	Binary         string
	BinaryVersion  string
}

// ValidateVersion ensures v is a safe semver-like string free of path separators.
func ValidateVersion(v string) error {
	s := strings.TrimSpace(v)
	if s == "" || !versionRe.MatchString(s) {
		return fmt.Errorf("invalid OTA version %q", v)
	}
	if strings.Contains(s, "..") || strings.ContainsAny(s, `/\`) {
		return fmt.Errorf("invalid OTA version %q: unsafe path characters", v)
	}
	return nil
}

// CompareVersions compares two dotted version strings (e.g. "v2.1.0" vs "2.0.9").
// Returns -1 if a < b, 0 if equal, +1 if a > b.
func CompareVersions(a, b string) int {
	aCore, aPre := splitVersion(a)
	bCore, bPre := splitVersion(b)

	maxLen := len(aCore)
	if len(bCore) > maxLen {
		maxLen = len(bCore)
	}
	for i := 0; i < maxLen; i++ {
		var av, bv int
		if i < len(aCore) {
			av = aCore[i]
		}
		if i < len(bCore) {
			bv = bCore[i]
		}
		if av < bv {
			return -1
		}
		if av > bv {
			return 1
		}
	}
	// Release > pre-release (e.g. 2.0.0 > 2.0.0-rc1).
	if aPre == "" && bPre != "" {
		return 1
	}
	if aPre != "" && bPre == "" {
		return -1
	}
	if aPre < bPre {
		return -1
	}
	if aPre > bPre {
		return 1
	}
	return 0
}

func splitVersion(raw string) ([]int, string) {
	s := strings.TrimSpace(raw)
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		s = s[1:]
	}
	// Strip build metadata (+...)
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		n, _ := strconv.Atoi(p)
		nums = append(nums, n)
	}
	return nums, pre
}

// ValidateManifest checks manifest version, semver progression, min_binary,
// HTTPS transport requirement, SHA-256 hex syntax, and base64 signature length.
func ValidateManifest(m Manifest, currentVersion string, opts ValidateOptions) error {
	if err := ValidateVersion(m.Version); err != nil {
		return err
	}
	if !opts.AllowSameOrOlder && strings.TrimSpace(currentVersion) != "" && ValidateVersion(currentVersion) == nil {
		if CompareVersions(m.Version, currentVersion) <= 0 {
			return fmt.Errorf("OTA version %s is not newer than current %s", m.Version, currentVersion)
		}
	}
	if strings.TrimSpace(m.MinBinary) != "" {
		if err := ValidateVersion(m.MinBinary); err != nil {
			return fmt.Errorf("invalid min_binary: %w", err)
		}
		localBin := strings.TrimSpace(opts.BinaryVersion)
		if localBin == "" {
			localBin = strings.TrimSpace(currentVersion)
		}
		if localBin != "" && ValidateVersion(localBin) == nil && CompareVersions(localBin, m.MinBinary) < 0 {
			return fmt.Errorf("binary update required: local v%s < min_binary v%s", localBin, m.MinBinary)
		}
	}

	rawURL := strings.TrimSpace(m.URL)
	if rawURL == "" {
		return errors.New("OTA manifest url is required")
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil || parsedURL.Host == "" {
		return fmt.Errorf("invalid OTA manifest url %q", m.URL)
	}
	scheme := strings.ToLower(parsedURL.Scheme)
	if scheme != "https" && !(opts.AllowInsecureHTTP && scheme == "http") {
		return fmt.Errorf("OTA download URL must use HTTPS (got %q)", parsedURL.Scheme)
	}

	if !sha256Re.MatchString(strings.TrimSpace(m.SHA256)) {
		return errors.New("OTA manifest sha256 must be 64 hex characters")
	}
	sigB64 := strings.TrimSpace(m.Signature)
	if sigB64 == "" {
		return errors.New("OTA manifest signature is required")
	}
	sigBytes, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sigBytes) != 64 {
		return errors.New("OTA manifest signature must be a 64-byte base64 Ed25519 signature")
	}
	return nil
}

// FetchManifest requests and decodes the OTA manifest JSON from manifestURL.
func FetchManifest(ctx context.Context, client *http.Client, manifestURL string, params QueryParams, allowInsecureHTTP bool) (Manifest, error) {
	rawURL := strings.TrimSpace(manifestURL)
	if rawURL == "" {
		return Manifest{}, errors.New("manifest URL is required")
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return Manifest{}, fmt.Errorf("invalid manifest URL %q", manifestURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(allowInsecureHTTP && scheme == "http") {
		return Manifest{}, fmt.Errorf("manifest URL must use HTTPS (got %q)", u.Scheme)
	}

	q := u.Query()
	setIfMissing := func(k, v string) {
		if v != "" && q.Get(k) == "" {
			q.Set(k, v)
		}
	}
	platform := params.Platform
	if platform == "" {
		if runtime.GOOS == "windows" {
			platform = "win"
		} else {
			platform = runtime.GOOS
		}
	}
	arch := params.Arch
	if arch == "" {
		arch = runtime.GOARCH
	}
	bin := params.Binary
	if bin == "" {
		bin = "kspcam"
	}
	setIfMissing("device_id", params.DeviceID)
	setIfMissing("platform", platform)
	setIfMissing("arch", arch)
	setIfMissing("channel", params.Channel)
	setIfMissing("current", params.CurrentVersion)
	setIfMissing("binary", bin)
	setIfMissing("binary_version", params.BinaryVersion)
	u.RawQuery = q.Encode()

	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Manifest{}, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return Manifest{}, fmt.Errorf("fetch manifest: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return Manifest{}, fmt.Errorf("fetch manifest: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxManifestBytes+1))
	if err != nil {
		return Manifest{}, fmt.Errorf("read manifest: %w", err)
	}
	if len(body) > MaxManifestBytes {
		return Manifest{}, errors.New("manifest response exceeds 1 MiB limit")
	}

	var m Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return Manifest{}, fmt.Errorf("decode manifest JSON: %w", err)
	}
	m.SHA256 = strings.ToLower(strings.TrimSpace(m.SHA256))
	m.Signature = strings.TrimSpace(m.Signature)
	m.Version = strings.TrimSpace(m.Version)
	m.URL = strings.TrimSpace(m.URL)
	return m, nil
}
