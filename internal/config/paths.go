package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DefaultDataDir returns the persistent writable data directory for kspcam.
// On Linux Edge Boxes with /opt/ksp-cam present it preserves "/opt/ksp-cam";
// otherwise it resolves relative to configPath or the OS user config directory.
func DefaultDataDir(configPath string) string {
	if runtime.GOOS == "linux" {
		if st, err := os.Stat("/opt/ksp-cam"); err == nil && st.IsDir() {
			return "/opt/ksp-cam"
		}
	}
	if p := strings.TrimSpace(configPath); p != "" {
		dir := filepath.Dir(p)
		if dir != "" && dir != "." {
			return dir
		}
	}
	if runtime.GOOS == "windows" {
		if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
			return filepath.Join(cfgDir, "kspcam")
		}
	}
	return "."
}

// DefaultSpoolDir returns the clip bridge spool directory.
// On Linux with /dev/shm available it returns "/dev/shm/kspcam-clips" (RAM tmpfs);
// on Windows and other platforms it uses os.TempDir()/kspcam-clips.
func DefaultSpoolDir() string {
	if runtime.GOOS == "linux" {
		if st, err := os.Stat("/dev/shm"); err == nil && st.IsDir() {
			return "/dev/shm/kspcam-clips"
		}
	}
	return filepath.Join(os.TempDir(), "kspcam-clips")
}

// DefaultMQTTSpoolDir returns the wear-safe MQTT store-and-forward spool path.
func DefaultMQTTSpoolDir() string {
	if runtime.GOOS == "linux" {
		return "/var/lib/kspcam/mqtt-spool"
	}
	return filepath.Join(DefaultDataDir(""), "mqtt-spool")
}

// DefaultUploadsDir returns the uploads directory for temporary customer files and E-Map floorplans.
func DefaultUploadsDir(configPath string) string {
	if runtime.GOOS == "linux" {
		if strings.TrimSpace(configPath) == "" {
			return "/opt/ksp-cam/uploads"
		}
		if st, err := os.Stat("/opt/ksp-cam"); err == nil && st.IsDir() {
			return "/opt/ksp-cam/uploads"
		}
	}
	return filepath.Join(DefaultDataDir(configPath), "uploads")
}

// DefaultBackupsDir returns the directory for pre-firmware and config backups.
func DefaultBackupsDir(configPath string) string {
	if runtime.GOOS == "linux" {
		if strings.TrimSpace(configPath) == "" {
			return "/opt/ksp-cam/backups"
		}
		if st, err := os.Stat("/opt/ksp-cam"); err == nil && st.IsDir() {
			return "/opt/ksp-cam/backups"
		}
	}
	return filepath.Join(DefaultDataDir(configPath), "backups")
}

// DefaultEventDBPath returns the default SQLite WAL database path for internal/eventstore.
func DefaultEventDBPath(configPath string) string {
	base := DefaultDataDir(configPath)
	if base == "." {
		return filepath.Join("data", "kspcam.sqlite")
	}
	return filepath.Join(base, "data", "kspcam.sqlite")
}

// DefaultLogoCandidates returns ordered candidate paths for custom /logo.png.
func DefaultLogoCandidates(configPath string) []string {
	var out []string
	if runtime.GOOS == "linux" {
		out = append(out, "/opt/ksp-cam/logo.png")
	}
	if d := DefaultDataDir(configPath); d != "" && d != "." && d != "/opt/ksp-cam" {
		out = append(out, filepath.Join(d, "logo.png"))
	}
	out = append(out, "logo.png")
	return out
}
