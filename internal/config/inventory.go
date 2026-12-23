package config

import (
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// Device is a persisted camera inventory entry, managed from the web UI.
type Device struct {
	ID           string `yaml:"id"`             // stable identifier (host:port)
	Name         string `yaml:"name,omitempty"` // human label
	Host         string `yaml:"host"`
	Port         int    `yaml:"port"`
	RTSPPort     int    `yaml:"rtspPort,omitempty"` // custom RTSP port (0 = default 554 / auto-discover)
	Vendor       Vendor `yaml:"vendor"`
	Username     string `yaml:"username,omitempty"`
	Password     string `yaml:"password,omitempty"`
	Proxy        string `yaml:"proxy,omitempty"`
	SerialNumber string `yaml:"serialNumber,omitempty"`
	Model        string `yaml:"model,omitempty"`

	// NVR fallback: a camera with no local storage serves its recordings (and,
	// when offline, its live/snapshot) from a linked NVR's channel instead.
	NVRID               string `yaml:"nvrId,omitempty"`               // fallback NVR device ID (empty = none)
	NVRChannel          int    `yaml:"nvrChannel,omitempty"`          // 1-based NVR channel this camera maps to
	NVRName             string `yaml:"nvrName,omitempty"`             // the NVR channel's name (e.g. "Bàn 8"), for display
	ChannelName         string `yaml:"channelName,omitempty"`         // the camera's own channel/OSD title (probed), for display
	NoStorage           bool   `yaml:"noStorage,omitempty"`           // no usable local SD → recordings come from the NVR
	IsNVR               bool   `yaml:"isNvr,omitempty"`               // this device is the NVR itself
	NVRWatchdog         bool     `yaml:"nvrWatchdog,omitempty"`         // automatically verify/repair recording
	NVRSyncTimeFromHost bool     `yaml:"nvrSyncTimeFromHost,omitempty"` // sync from trusted INUT clock
	RescueFrom          string   `yaml:"rescueFrom,omitempty"`          // broken peer box ID when added by Box Rescue Mode
	Tags                []string `yaml:"tags,omitempty" json:"tags,omitempty"`
}

func cloneDevice(d Device) Device {
	if len(d.Tags) > 0 {
		d.Tags = append([]string(nil), d.Tags...)
	}
	return d
}

// Addr returns host:port for dialling.
func (d Device) Addr() string { return fmt.Sprintf("%s:%d", d.Host, d.Port) }

// ResolveChannel maps an incoming 0-based channel index to the effective 0-based
// channel on the device. For virtual per-channel NVR entries in inventory
// (e.g. "192.168.1.73:37777_c23" with NVRChannel=23, NVRID="", IsNVR=false),
// callers that omit channel (or pass legacy 0) target NVRChannel-1 instead of
// accidentally controlling channel 0 on the NVR. Explicit non-zero channels and
// parent NVR devices (IsNVR=true) are preserved unchanged.
func (d Device) ResolveChannel(reqChannel int) int {
	if reqChannel == 0 && !d.IsNVR && d.NVRID == "" && d.NVRChannel > 1 {
		return d.NVRChannel - 1
	}
	return reqChannel
}

// Inventory is a concurrency-safe, file-backed set of devices.
type Inventory struct {
	mu      sync.RWMutex
	path    string
	devices map[string]Device
}

// LoadInventory opens (or lazily creates) the inventory file at path.
func LoadInventory(path string) (*Inventory, error) {
	inv := &Inventory{path: path, devices: map[string]Device{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return inv, nil
		}
		return nil, fmt.Errorf("read inventory %s: %w", path, err)
	}
	var list []Device
	if err := yaml.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("parse inventory %s: %w", path, err)
	}
	for _, d := range list {
		if strings.HasPrefix(d.Password, encPrefix) {
			if pt, err := Decrypt(d.Password); err == nil {
				d.Password = pt
			} else {
				log.Printf("inventory: failed to decrypt password for device %s: %v (clearing password to prevent camera lockout)", d.ID, err)
				d.Password = ""
			}
		}
		if strings.HasPrefix(d.Proxy, encPrefix) {
			if pt, err := Decrypt(d.Proxy); err == nil {
				d.Proxy = pt
			} else {
				log.Printf("inventory: failed to decrypt proxy for device %s: %v (clearing proxy)", d.ID, err)
				d.Proxy = ""
			}
		}
		if d.ID == "" {
			d.ID = d.Addr()
		}
		inv.devices[d.ID] = d
	}
	return inv, nil
}

// Path returns the backing inventory file path.
func (i *Inventory) Path() string {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.path
}

// List returns all devices sorted by ID.
func (i *Inventory) List() []Device {
	i.mu.RLock()
	defer i.mu.RUnlock()
	out := make([]Device, 0, len(i.devices))
	for _, d := range i.devices {
		out = append(out, cloneDevice(d))
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// Get returns a device by ID.
func (i *Inventory) Get(id string) (Device, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	d, ok := i.devices[id]
	if !ok {
		return Device{}, false
	}
	return cloneDevice(d), true
}

// FindByHost returns one inventory entry for host. An exact port match wins;
// otherwise the lexicographically smallest ID is selected so legacy duplicate
// entries are handled deterministically without changing the inventory shape.
func (i *Inventory) FindByHost(host string, preferredPort int) (Device, bool) {
	host = strings.TrimSpace(host)
	if host == "" {
		return Device{}, false
	}
	i.mu.RLock()
	defer i.mu.RUnlock()

	var exact, fallback Device
	var exactID, fallbackID string
	for id, d := range i.devices {
		if !strings.EqualFold(strings.TrimSpace(d.Host), host) {
			continue
		}
		if fallbackID == "" || id < fallbackID {
			fallback, fallbackID = d, id
		}
		if preferredPort > 0 && d.Port == preferredPort && (exactID == "" || id < exactID) {
			exact, exactID = d, id
		}
	}
	if exactID != "" {
		return cloneDevice(exact), true
	}
	if fallbackID != "" {
		return cloneDevice(fallback), true
	}
	return Device{}, false
}

// Upsert adds or replaces a device and persists the inventory.
func (i *Inventory) Upsert(d Device) error {
	if d.Host == "" || d.Port == 0 {
		return fmt.Errorf("device needs host and port")
	}
	if d.ID == "" {
		d.ID = d.Addr()
	}
	i.mu.Lock()
	i.devices[d.ID] = cloneDevice(d)
	i.mu.Unlock()
	return i.save()
}

// Delete removes a device by ID and persists the inventory.
func (i *Inventory) Delete(id string) error {
	i.mu.Lock()
	delete(i.devices, id)
	i.mu.Unlock()
	return i.save()
}

// DeleteMany removes each unique, non-empty device ID and persists the
// inventory once. IDs that are not present are reported as skipped so callers
// can safely retry a stale selection.
func (i *Inventory) DeleteMany(ids []string) (deleted, skipped int, err error) {
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return 0, 0, fmt.Errorf("ids is required")
	}

	i.mu.Lock()
	for _, id := range unique {
		if _, ok := i.devices[id]; !ok {
			skipped++
			continue
		}
		delete(i.devices, id)
		deleted++
	}
	i.mu.Unlock()

	if deleted == 0 {
		return deleted, skipped, nil
	}
	if err := i.save(); err != nil {
		return deleted, skipped, err
	}
	return deleted, skipped, nil
}

func (i *Inventory) save() error {
	if i.path == "" {
		return nil
	}
	list := i.List()
	// Encrypt passwords and proxy URLs at rest (in-memory copies keep plaintext).
	for idx := range list {
		if enc, err := Encrypt(list[idx].Password); err == nil {
			list[idx].Password = enc
		}
		if p := strings.TrimSpace(list[idx].Proxy); p != "" && !proxy.IsDirect(p) {
			if enc, err := Encrypt(p); err == nil {
				list[idx].Proxy = enc
			}
		}
	}
	data, err := yaml.Marshal(list)
	if err != nil {
		return fmt.Errorf("marshal inventory: %w", err)
	}
	tmp := i.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write inventory: %w", err)
	}
	return os.Rename(tmp, i.path)
}
