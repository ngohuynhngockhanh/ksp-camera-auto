package server

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/pbkdf2"
	"gopkg.in/yaml.v3"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

const (
	kspcfgMagic          = "KSPCFG01"
	kspcfgFormatVersion  = byte(1)
	kspcfgPBKDF2Iters    = 100000
	kspcfgSaltLen        = 16
	kspcfgHeaderLen      = 8 + 1 + 4 + kspcfgSaltLen // magic(8) + ver(1) + iters(4) + salt(16) = 29 bytes
	kspcfgMinPassphrase  = 8
	redactedPlaceholder  = "***REDACTED***"
	maxSupportLogTailLen = 64 * 1024
)

type kspcfgPayload struct {
	FormatVersion int             `json:"formatVersion"`
	ExportedAt    string          `json:"exportedAt"`
	KspcamVersion string          `json:"kspcamVersion"`
	ConfigYAML    string          `json:"configYaml,omitempty"`
	Cameras       []config.Device `json:"cameras"`
	SchedulesJSON string          `json:"schedulesJson,omitempty"`
}

// encryptKspcfgArchive seals payload into a PBKDF2-HMAC-SHA256 (100,000 iters,
// 16B random salt) + AES-256-GCM authenticated .kspcfg archive with header AAD.
func encryptKspcfgArchive(payload kspcfgPayload, passphrase string) ([]byte, error) {
	if len(passphrase) < kspcfgMinPassphrase {
		return nil, fmt.Errorf("passphrase must be at least %d characters", kspcfgMinPassphrase)
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal kspcfg payload: %w", err)
	}
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	if _, err := gzw.Write(rawJSON); err != nil {
		_ = gzw.Close()
		return nil, err
	}
	if err := gzw.Close(); err != nil {
		return nil, err
	}

	salt := make([]byte, kspcfgSaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, fmt.Errorf("generate salt: %w", err)
	}
	key := pbkdf2.Key([]byte(passphrase), salt, kspcfgPBKDF2Iters, 32, sha256.New)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}

	header := make([]byte, kspcfgHeaderLen)
	copy(header[0:8], kspcfgMagic)
	header[8] = kspcfgFormatVersion
	binary.BigEndian.PutUint32(header[9:13], uint32(kspcfgPBKDF2Iters))
	copy(header[13:29], salt)

	ciphertext := gcm.Seal(nil, nonce, gzBuf.Bytes(), header)

	out := make([]byte, 0, len(header)+len(nonce)+len(ciphertext))
	out = append(out, header...)
	out = append(out, nonce...)
	out = append(out, ciphertext...)
	return out, nil
}

// decryptKspcfgArchive authenticates and decrypts a .kspcfg archive.
func decryptKspcfgArchive(blob []byte, passphrase string) (kspcfgPayload, error) {
	if len(passphrase) == 0 {
		return kspcfgPayload{}, errors.New("passphrase is required")
	}
	if len(blob) < kspcfgHeaderLen+12+16 {
		return kspcfgPayload{}, errors.New("invalid or truncated .kspcfg archive")
	}
	header := blob[:kspcfgHeaderLen]
	if string(header[0:8]) != kspcfgMagic {
		return kspcfgPayload{}, errors.New("invalid .kspcfg magic header")
	}
	if header[8] != kspcfgFormatVersion {
		return kspcfgPayload{}, fmt.Errorf("unsupported .kspcfg version %d", header[8])
	}
	iters := int(binary.BigEndian.Uint32(header[9:13]))
	if iters < 10000 || iters > 2000000 {
		return kspcfgPayload{}, fmt.Errorf("invalid PBKDF2 iteration count %d", iters)
	}
	salt := header[13:29]

	key := pbkdf2.Key([]byte(passphrase), salt, iters, 32, sha256.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return kspcfgPayload{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return kspcfgPayload{}, err
	}
	ns := gcm.NonceSize()
	if len(blob) < kspcfgHeaderLen+ns+gcm.Overhead() {
		return kspcfgPayload{}, errors.New("truncated .kspcfg ciphertext")
	}
	nonce := blob[kspcfgHeaderLen : kspcfgHeaderLen+ns]
	ciphertext := blob[kspcfgHeaderLen+ns:]

	plainGZ, err := gcm.Open(nil, nonce, ciphertext, header)
	if err != nil {
		return kspcfgPayload{}, errors.New("invalid passphrase or corrupted .kspcfg archive")
	}
	gzr, err := gzip.NewReader(bytes.NewReader(plainGZ))
	if err != nil {
		return kspcfgPayload{}, fmt.Errorf("decompress kspcfg: %w", err)
	}
	defer gzr.Close()
	plainJSON, err := io.ReadAll(io.LimitReader(gzr, 32<<20))
	if err != nil {
		return kspcfgPayload{}, fmt.Errorf("read decompressed kspcfg: %w", err)
	}

	var payload kspcfgPayload
	if err := json.Unmarshal(plainJSON, &payload); err != nil {
		return kspcfgPayload{}, fmt.Errorf("decode kspcfg JSON: %w", err)
	}
	if payload.FormatVersion != int(kspcfgFormatVersion) {
		return kspcfgPayload{}, fmt.Errorf("unsupported payload formatVersion %d", payload.FormatVersion)
	}
	return payload, nil
}

// handleBackupKspcfgExport handles POST /api/backup/kspcfg/export (Admin only).
func (s *Server) handleBackupKspcfgExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireAdminRole(w, r) {
		return
	}

	var req struct {
		Passphrase string `json:"passphrase"`
		AsBase64   bool   `json:"as_base64"`
		AsBase64CC bool   `json:"asBase64"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if len(req.Passphrase) < kspcfgMinPassphrase {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("passphrase must be at least %d characters", kspcfgMinPassphrase))
		return
	}

	cfgBytes, err := yaml.Marshal(&s.cfg)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "marshal config: "+err.Error())
		return
	}
	var schedJSON string
	if s.cfg.Scheduler.SchedulesFile != "" {
		if b, rerr := os.ReadFile(s.cfg.Scheduler.SchedulesFile); rerr == nil {
			schedJSON = string(b)
		}
	}

	now := time.Now().UTC()
	payload := kspcfgPayload{
		FormatVersion: int(kspcfgFormatVersion),
		ExportedAt:    now.Format(time.RFC3339),
		KspcamVersion: s.version,
		ConfigYAML:    string(cfgBytes),
		Cameras:       s.inv.List(),
		SchedulesJSON: schedJSON,
	}

	blob, err := encryptKspcfgArchive(payload, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	sum := sha256.Sum256(blob)
	sumHex := hex.EncodeToString(sum[:])
	filename := fmt.Sprintf("kspcam-backup-%s.kspcfg", now.Format("20060102-150405"))

	s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "backup.kspcfg_export", filename, true,
		fmt.Sprintf("cameras=%d bytes=%d", len(payload.Cameras), len(blob)))

	if req.AsBase64 || req.AsBase64CC || strings.EqualFold(r.URL.Query().Get("format"), "json") {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"filename": filename,
			"size":     len(blob),
			"sha256":   sumHex,
			"data_b64": base64.StdEncoding.EncodeToString(blob),
		})
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("X-Kspcfg-SHA256", sumHex)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(blob)
}

// handleBackupKspcfgImport handles POST /api/backup/kspcfg/import (Admin only).
func (s *Server) handleBackupKspcfgImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireAdminRole(w, r) {
		return
	}

	var (
		blob           []byte
		passphrase     string
		dryRun         bool
		replaceCameras bool
		restoreConfig  bool
	)

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	switch {
	case strings.HasPrefix(ct, "multipart/form-data"):
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, "parse multipart form: "+err.Error())
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			writeErr(w, http.StatusBadRequest, "missing multipart file field")
			return
		}
		defer file.Close()
		b, err := io.ReadAll(io.LimitReader(file, 16<<20))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "read multipart file: "+err.Error())
			return
		}
		blob = b
		passphrase = r.FormValue("passphrase")
		dryRun = r.FormValue("dry_run") == "1" || strings.EqualFold(r.FormValue("dry_run"), "true")
		replaceCameras = r.FormValue("replace_cameras") == "1" || strings.EqualFold(r.FormValue("replace_cameras"), "true")
		restoreConfig = r.FormValue("restore_config") == "1" || strings.EqualFold(r.FormValue("restore_config"), "true")

	case strings.HasPrefix(ct, "application/octet-stream"):
		b, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
			return
		}
		blob = b
		passphrase = r.Header.Get("X-Kspcfg-Passphrase")
		dryRun = r.URL.Query().Get("dry_run") == "1" || strings.EqualFold(r.URL.Query().Get("dry_run"), "true")
		replaceCameras = r.URL.Query().Get("replace_cameras") == "1" || strings.EqualFold(r.URL.Query().Get("replace_cameras"), "true")
		restoreConfig = r.URL.Query().Get("restore_config") == "1" || strings.EqualFold(r.URL.Query().Get("restore_config"), "true")

	default:
		var req struct {
			Passphrase     string `json:"passphrase"`
			DataB64        string `json:"data_b64"`
			BlobB64        string `json:"blobB64"`
			DryRun         bool   `json:"dry_run"`
			DryRunAlt      bool   `json:"dryRun"`
			ReplaceCameras bool   `json:"replace_cameras"`
			RestoreConfig  bool   `json:"restore_config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		b64 := strings.TrimSpace(req.DataB64)
		if b64 == "" {
			b64 = strings.TrimSpace(req.BlobB64)
		}
		if b64 == "" {
			writeErr(w, http.StatusBadRequest, "data_b64 is required")
			return
		}
		b, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid base64 data: "+err.Error())
			return
		}
		blob = b
		passphrase = req.Passphrase
		dryRun = req.DryRun || req.DryRunAlt
		replaceCameras = req.ReplaceCameras
		restoreConfig = req.RestoreConfig
	}

	payload, err := decryptKspcfgArchive(blob, passphrase)
	if err != nil {
		s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "backup.kspcfg_import", "archive", false, err.Error())
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	if dryRun {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"dry_run":       true,
			"exported_at":   payload.ExportedAt,
			"kspcam_ver":    payload.KspcamVersion,
			"cameras_count": len(payload.Cameras),
			"has_config":    strings.TrimSpace(payload.ConfigYAML) != "",
			"has_schedules": strings.TrimSpace(payload.SchedulesJSON) != "",
		})
		return
	}

	if replaceCameras {
		keep := make(map[string]struct{}, len(payload.Cameras))
		for _, d := range payload.Cameras {
			keep[d.ID] = struct{}{}
		}
		var stale []string
		for _, cur := range s.inv.List() {
			if _, ok := keep[cur.ID]; !ok {
				stale = append(stale, cur.ID)
			}
		}
		if len(stale) > 0 {
			_, _, _ = s.inv.DeleteMany(stale)
		}
	}

	restoredCount := 0
	for _, d := range payload.Cameras {
		if d.Host == "" || d.Port == 0 {
			continue
		}
		if err := s.inv.Upsert(d); err != nil {
			writeErr(w, http.StatusInternalServerError, fmt.Sprintf("restore camera %s: %v", d.ID, err))
			return
		}
		restoredCount++
	}

	configRestored := false
	if restoreConfig && strings.TrimSpace(payload.ConfigYAML) != "" {
		var restoredCfg config.Config
		if err := yaml.Unmarshal([]byte(payload.ConfigYAML), &restoredCfg); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid configYaml inside backup: "+err.Error())
			return
		}
		// Keep local path bindings safe.
		restoredCfg.ConfigPath = s.cfg.ConfigPath
		if s.cfg.CamerasFile != "" {
			restoredCfg.CamerasFile = s.cfg.CamerasFile
		}
		if s.cfg.ConfigPath != "" {
			if err := restoredCfg.Save(s.cfg.ConfigPath); err != nil {
				writeErr(w, http.StatusInternalServerError, "save restored config: "+err.Error())
				return
			}
		}
		s.cfg = restoredCfg
		configRestored = true
	}

	if s.events != nil {
		s.events.SyncInventory()
	}

	s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "backup.kspcfg_import", "inventory", true,
		fmt.Sprintf("restored_cameras=%d replace=%v config_restored=%v", restoredCount, replaceCameras, configRestored))

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"dry_run":          false,
		"restored_cameras": restoredCount,
		"config_restored":  configRestored,
		"exported_at":      payload.ExportedAt,
		"kspcam_version":   payload.KspcamVersion,
	})
}

// --- 100%-Redacted SupportBundle.zip (GET /api/support/bundle) ---

var (
	reEncBlob         = regexp.MustCompile(`enc:[A-Za-z0-9+/=_-]{8,}`)
	rePairingToken    = regexp.MustCompile(`kspvms_[A-Za-z0-9_-]{8,}`)
	reTelegramToken   = regexp.MustCompile(`(?i)\b(?:bot)?[0-9]{6,12}:[A-Za-z0-9_-]{20,}\b`)
	reBearerToken     = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	reURLCreds        = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^:/@\s]+:)([^@\s]+)(@)`)
	reSensitiveKVLine = regexp.MustCompile(`(?i)\b(password|password_hash|viewer_password|new_password|passwd|api_key|apikey|api_secret|webhook_secret|hub_secret|hmac_secret|mqtt_password|telegram_bot_token|pairing_token|pin_hash|client_id_prefix|x-mcp-key|x-kspcam-key|jwt_secret|secret_key)(\s*[:=]\s*["']?)([^\s"',;}\]]+)`)
)

func redactURLCredentials(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err == nil && u.User != nil {
		if _, hasPass := u.User.Password(); hasPass {
			u.User = url.UserPassword(u.User.Username(), redactedPlaceholder)
			return u.String()
		}
	}
	return reURLCreds.ReplaceAllString(s, "${1}"+redactedPlaceholder+"${3}")
}

func redactIfSet(val string) string {
	if strings.TrimSpace(val) == "" {
		return ""
	}
	return redactedPlaceholder
}

func sanitizeConfigForBundle(cfg config.Config) config.Config {
	out := cfg
	out.Server.Password = redactIfSet(out.Server.Password)
	out.Server.PasswordHash = redactIfSet(out.Server.PasswordHash)
	out.Server.ViewerPassword = redactIfSet(out.Server.ViewerPassword)

	out.Defaults.Password = redactIfSet(out.Defaults.Password)
	out.Defaults.NewPassword = redactIfSet(out.Defaults.NewPassword)

	out.Shinobi.APIKey = redactIfSet(out.Shinobi.APIKey)
	out.MCP.APIKey = redactIfSet(out.MCP.APIKey)
	out.Bridge.APIKey = redactIfSet(out.Bridge.APIKey)
	out.Proxy.URL = redactURLCredentials(out.Proxy.URL)

	out.Events.MQTTPassword = redactIfSet(out.Events.MQTTPassword)
	out.Events.HubSecret = redactIfSet(out.Events.HubSecret)
	out.Events.TelegramBotToken = redactIfSet(out.Events.TelegramBotToken)
	out.Events.WebhookSecret = redactIfSet(out.Events.WebhookSecret)

	out.VMSUplink.PairingToken = redactIfSet(out.VMSUplink.PairingToken)
	out.Kiosk.PinHash = redactIfSet(out.Kiosk.PinHash)

	out.MQTT = config.CloneMQTTConfig(cfg.MQTT)
	for i := range out.MQTT.Profiles {
		p := &out.MQTT.Profiles[i]
		p.BrokerURL = redactURLCredentials(p.BrokerURL)
		p.Password = redactIfSet(p.Password)
		p.ClientIDPrefix = redactIfSet(p.ClientIDPrefix)
		p.APISecret = redactIfSet(p.APISecret)
		p.Commands.HMACSecret = redactIfSet(p.Commands.HMACSecret)
	}
	return out
}

func (s *Server) collectKnownSecrets() []string {
	seen := make(map[string]struct{})
	add := func(v string) {
		v = strings.TrimSpace(v)
		if len(v) < 3 {
			return
		}
		if _, dup := seen[v]; dup {
			return
		}
		seen[v] = struct{}{}
	}
	addURLPass := func(raw string) {
		if raw == "" {
			return
		}
		if u, err := url.Parse(raw); err == nil && u.User != nil {
			if pw, ok := u.User.Password(); ok {
				add(pw)
			}
		}
	}

	c := s.cfg
	add(c.Server.Password)
	add(c.Server.PasswordHash)
	add(c.Server.ViewerPassword)
	add(c.Defaults.Password)
	add(c.Defaults.NewPassword)
	add(c.Shinobi.APIKey)
	add(c.MCP.APIKey)
	add(c.Bridge.APIKey)
	addURLPass(c.Proxy.URL)
	add(c.Events.MQTTPassword)
	add(c.Events.HubSecret)
	add(c.Events.TelegramBotToken)
	add(c.Events.WebhookSecret)
	add(c.VMSUplink.PairingToken)
	add(c.Kiosk.PinHash)
	for _, p := range c.MQTT.Profiles {
		addURLPass(p.BrokerURL)
		add(p.Password)
		add(p.ClientIDPrefix)
		add(p.APISecret)
		add(p.Commands.HMACSecret)
	}
	if len(s.dlKey) > 0 {
		add(hex.EncodeToString(s.dlKey))
		add(base64.StdEncoding.EncodeToString(s.dlKey))
	}
	if s.inv != nil {
		for _, d := range s.inv.List() {
			add(d.Password)
			addURLPass(d.Proxy)
		}
	}

	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	// Replace longest secrets first to prevent partial-substring leakage.
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func scrubSecretsText(input string, knownSecrets []string) string {
	out := input
	for _, sec := range knownSecrets {
		if sec != "" && strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, redactedPlaceholder)
		}
	}
	out = reEncBlob.ReplaceAllString(out, redactedPlaceholder)
	out = rePairingToken.ReplaceAllString(out, redactedPlaceholder)
	out = reTelegramToken.ReplaceAllString(out, redactedPlaceholder)
	out = reBearerToken.ReplaceAllString(out, "${1}"+redactedPlaceholder)
	out = reURLCreds.ReplaceAllString(out, "${1}"+redactedPlaceholder+"${3}")
	out = reSensitiveKVLine.ReplaceAllString(out, "${1}${2}"+redactedPlaceholder)
	return out
}

func (s *Server) collectSystemMetricsSnapshot() SystemMetricsResponse {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	cores := runtime.NumCPU()
	if cores <= 0 {
		cores = 4
	}
	cpuPct, loadAvg1m := readProcLoadAndCPU(cores)
	ramTotalMB, ramUsedMB, ramAvailMB, ramPct, swapTotalMB, swapUsedMB, swapFreeMB, zramPct := readProcMeminfo()
	heapAllocMB := round1(float64(ms.HeapAlloc) / (1024.0 * 1024.0))
	heapSysMB := round1(float64(ms.HeapSys) / (1024.0 * 1024.0))
	kspcamRSSMB := readProcessRSSMB("/proc/self/status")
	if kspcamRSSMB <= 0 {
		kspcamRSSMB = round1(float64(ms.Sys) / (1024.0 * 1024.0))
	}
	ffmpegCount, cameraRSSMB := scanProcessesFFmpegAndCameraRSS()
	sdTotalGB, sdUsedGB, sdUsedPct := readStorageUsageGB()
	uptimeSec := readUptimeSec()

	return SystemMetricsResponse{
		Online:         true,
		CPUPct:         cpuPct,
		LoadAvg1m:      loadAvg1m,
		CPUCores:       cores,
		TempC:          readThermalTempC(),
		RAMTotalMB:     ramTotalMB,
		RAMUsedMB:      ramUsedMB,
		RAMAvailableMB: ramAvailMB,
		RAMUsedPct:     ramPct,
		RAMPct:         ramPct,
		HeapAllocMB:    heapAllocMB,
		HeapSysMB:      heapSysMB,
		KspcamRSSMB:    kspcamRSSMB,
		CameraRSSMB:    cameraRSSMB,
		Goroutines:     runtime.NumGoroutine(),
		SwapTotalMB:    swapTotalMB,
		SwapUsedMB:     swapUsedMB,
		SwapFreeMB:     swapFreeMB,
		ZRAMTotalMB:    swapTotalMB,
		ZRAMUsedMB:     swapUsedMB,
		ZRAMPct:        zramPct,
		SDTotalGB:      sdTotalGB,
		SDUsedGB:       sdUsedGB,
		SDUsedPct:      sdUsedPct,
		FFmpegCount:    ffmpegCount,
		UptimeSec:      uptimeSec,
		UptimeHuman:    formatMetricsUptime(uptimeSec),
	}
}

type redactedCameraEntry struct {
	ID           string        `json:"id"`
	Name         string        `json:"name,omitempty"`
	Host         string        `json:"host"`
	Port         int           `json:"port"`
	RTSPPort     int           `json:"rtspPort,omitempty"`
	Vendor       config.Vendor `json:"vendor"`
	Username     string        `json:"username,omitempty"`
	Password     string        `json:"password,omitempty"`
	Proxy        string        `json:"proxy,omitempty"`
	SerialNumber string        `json:"serialNumber,omitempty"`
	Model        string        `json:"model,omitempty"`
	NVRID        string        `json:"nvrId,omitempty"`
	NVRChannel   int           `json:"nvrChannel,omitempty"`
	IsNVR        bool          `json:"isNvr,omitempty"`
	Tags         []string      `json:"tags,omitempty"`
}

func (s *Server) buildRecentLogsText(knownSecrets []string) string {
	var b strings.Builder
	b.WriteString("=== KSPCAM SUPPORT DIAGNOSTIC LOGS (REDACTED) ===\n")
	b.WriteString(fmt.Sprintf("GeneratedAt: %s\nVersion: %s\nOS/Arch: %s/%s\nGoVersion: %s\n\n",
		time.Now().UTC().Format(time.RFC3339), s.version, runtime.GOOS, runtime.GOARCH, runtime.Version()))

	if s.EventStore() != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, audits, err := s.EventStore().QueryAuditLogs(ctx, eventstore.AuditQuery{Limit: 100})
		cancel()
		b.WriteString("--- Recent Audit Logs ---\n")
		if err != nil {
			b.WriteString(fmt.Sprintf("audit query error: %v\n", err))
		} else if len(audits) == 0 {
			b.WriteString("(none)\n")
		} else {
			for _, a := range audits {
				b.WriteString(fmt.Sprintf("[%s] actor=%s role=%s action=%s target=%s ok=%v detail=%s\n",
					a.TSISO, a.Actor, a.Role, a.Action, a.Target, a.OK, a.Detail))
			}
		}
		b.WriteString("\n")
	}

	if s.scheduler != nil {
		hist := s.scheduler.History()
		b.WriteString("--- Recent Scheduler Executions ---\n")
		if len(hist) == 0 {
			b.WriteString("(none)\n")
		} else {
			for _, h := range hist {
				b.WriteString(fmt.Sprintf("[%s] job=%s type=%s status=%s duration=%dms msg=%s err=%s\n",
					h.TriggeredAt.UTC().Format(time.RFC3339), h.JobID, h.ActionType, h.Status, h.DurationMs, h.Message, h.Error))
			}
		}
		b.WriteString("\n")
	}

	if logFile := strings.TrimSpace(os.Getenv("KSPCAM_LOG_FILE")); logFile != "" {
		if tail := readFileTailBounded(logFile, maxSupportLogTailLen); tail != "" {
			b.WriteString("--- Process Log Tail (" + filepath.Base(logFile) + ") ---\n")
			b.WriteString(tail)
			if !strings.HasSuffix(tail, "\n") {
				b.WriteString("\n")
			}
		}
	}

	return scrubSecretsText(b.String(), knownSecrets)
}

func readFileTailBounded(path string, maxBytes int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() || fi.Size() == 0 {
		return ""
	}
	start := int64(0)
	if fi.Size() > maxBytes {
		start = fi.Size() - maxBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return ""
	}
	return string(data)
}

// buildSupportBundleZip generates the 100%-redacted SupportBundle.zip bytes.
func (s *Server) buildSupportBundleZip() ([]byte, error) {
	knownSecrets := s.collectKnownSecrets()
	now := time.Now().UTC()

	// 1. system_metrics.json
	ifaces, _ := listScanInterfaces()
	metricsObj := map[string]any{
		"generated_at":   now.Format(time.RFC3339),
		"kspcam_version": s.version,
		"go_version":     runtime.Version(),
		"goos":           runtime.GOOS,
		"goarch":         runtime.GOARCH,
		"metrics":        s.collectSystemMetricsSnapshot(),
		"interfaces":     ifaces,
	}
	metricsRaw, err := json.MarshalIndent(metricsObj, "", "  ")
	if err != nil {
		return nil, err
	}
	metricsClean := []byte(scrubSecretsText(string(metricsRaw)+"\n", knownSecrets))

	// 2. config_sanitized.yaml
	sanitizedCfg := sanitizeConfigForBundle(s.cfg)
	cfgYAML, err := yaml.Marshal(&sanitizedCfg)
	if err != nil {
		return nil, err
	}
	cfgClean := []byte(scrubSecretsText(string(cfgYAML), knownSecrets))

	// 3. cameras_redacted.json
	devices := s.inv.List()
	redactedCams := make([]redactedCameraEntry, 0, len(devices))
	for _, d := range devices {
		redactedCams = append(redactedCams, redactedCameraEntry{
			ID:           d.ID,
			Name:         d.Name,
			Host:         d.Host,
			Port:         d.Port,
			RTSPPort:     d.RTSPPort,
			Vendor:       d.Vendor,
			Username:     d.Username,
			Password:     redactIfSet(d.Password),
			Proxy:        redactURLCredentials(d.Proxy),
			SerialNumber: d.SerialNumber,
			Model:        d.Model,
			NVRID:        d.NVRID,
			NVRChannel:   d.NVRChannel,
			IsNVR:        d.IsNVR,
			Tags:         append([]string(nil), d.Tags...),
		})
	}
	camsRaw, err := json.MarshalIndent(redactedCams, "", "  ")
	if err != nil {
		return nil, err
	}
	camsClean := []byte(scrubSecretsText(string(camsRaw)+"\n", knownSecrets))

	// 4. recent_logs.txt
	logsClean := []byte(s.buildRecentLogsText(knownSecrets))

	// 5. manifest.json
	manifestObj := map[string]any{
		"bundle":           "SupportBundle",
		"generated_at":     now.Format(time.RFC3339),
		"kspcam_version":   s.version,
		"cameras_count":    len(redactedCams),
		"redaction_marker": redactedPlaceholder,
	}
	manifestRaw, err := json.MarshalIndent(manifestObj, "", "  ")
	if err != nil {
		return nil, err
	}
	manifestClean := []byte(scrubSecretsText(string(manifestRaw)+"\n", knownSecrets))

	files := []struct {
		name string
		data []byte
	}{
		{name: "cameras_redacted.json", data: camsClean},
		{name: "config_sanitized.yaml", data: cfgClean},
		{name: "manifest.json", data: manifestClean},
		{name: "recent_logs.txt", data: logsClean},
		{name: "system_metrics.json", data: metricsClean},
	}

	var sumsBuf strings.Builder
	for _, f := range files {
		sum := sha256.Sum256(f.data)
		sumsBuf.WriteString(fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), f.name))
	}
	files = append(files, struct {
		name string
		data []byte
	}{name: "SHA256SUMS.txt", data: []byte(sumsBuf.String())})

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	for _, f := range files {
		hdr := &zip.FileHeader{
			Name:     f.name,
			Method:   zip.Deflate,
			Modified: now,
		}
		fw, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			return nil, err
		}
		if _, err := fw.Write(f.data); err != nil {
			_ = zw.Close()
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return zipBuf.Bytes(), nil
}

// handleSupportBundle handles GET /api/support/bundle (Admin only).
func (s *Server) handleSupportBundle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireAdminRole(w, r) {
		return
	}
	zipBytes, err := s.buildSupportBundleZip()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "build support bundle: "+err.Error())
		return
	}
	filename := fmt.Sprintf("SupportBundle-%s.zip", time.Now().UTC().Format("20060102-150405"))
	s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "support.bundle_export", filename, true,
		fmt.Sprintf("bytes=%d", len(zipBytes)))

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipBytes)
}
