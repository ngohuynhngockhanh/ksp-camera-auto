package discovery

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

// ScanInterface describes one eligible active host network interface for
// per-NIC LAN discovery and subnet targeting.
type ScanInterface struct {
	Name  string   `json:"name"`
	IPv4  string   `json:"ipv4"`
	CIDR  string   `json:"cidr"`
	CIDRs []string `json:"cidrs,omitempty"`
	MAC   string   `json:"mac,omitempty"`
	Up    bool     `json:"up"`
}

// isVirtualNICName matches common loopback, container, VPN, and hypervisor
// virtual interface names across Linux, Windows, and macOS.
func isVirtualNICName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" {
		return true
	}
	prefixes := []string{
		"lo", "docker", "br-", "veth", "virbr", "vmnet", "vboxnet",
		"tun", "tap", "utun", "wg", "tailscale", "zt", "cni", "flannel",
		"kube", "cali", "podman", "dummy", "sit", "gre", "ip6tnl",
		"awdl", "llw", "anpi", "bridge", "ifb", "erspan", "vxlan", "geneve",
		"vethernet", "hyper-v", "wsl", "teredo", "isatap",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	contains := []string{
		"loopback", "virtual", "vmware", "virtualbox", "hyper-v",
		"vethernet", "wireguard", "tailscale", "zerotier", "npcap",
		"bluetooth", "hamachi", "wintun", "tap-windows",
	}
	for _, sub := range contains {
		if strings.Contains(low, sub) {
			return true
		}
	}
	return false
}

func collectScanInterfaces(listFn func() ([]net.Interface, error), isVirtual func(net.Interface) bool) ([]ScanInterface, error) {
	ifaces, err := listFn()
	if err != nil {
		return nil, err
	}
	out := make([]ScanInterface, 0, len(ifaces))
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 {
			continue
		}
		if isVirtual != nil && isVirtual(ifi) {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil || len(addrs) == 0 {
			continue
		}
		var (
			firstIP string
			cidrs   []string
			seen    = make(map[string]struct{})
		)
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsUnspecified() {
				continue
			}
			ones, bits := ipNet.Mask.Size()
			if bits != 32 || ones <= 0 || ones > 32 {
				continue
			}
			netIP := ip4.Mask(ipNet.Mask)
			cidr := netIP.String() + "/" + strconv.Itoa(ones)
			if firstIP == "" {
				firstIP = ip4.String()
			}
			if _, dup := seen[cidr]; !dup {
				seen[cidr] = struct{}{}
				cidrs = append(cidrs, cidr)
			}
		}
		if firstIP == "" || len(cidrs) == 0 {
			continue
		}
		sort.Strings(cidrs)
		out = append(out, ScanInterface{
			Name:  ifi.Name,
			IPv4:  firstIP,
			CIDR:  cidrs[0],
			CIDRs: cidrs,
			MAC:   NormalizeMAC(ifi.HardwareAddr.String()),
			Up:    true,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// FindScanInterface locates an active non-virtual scan interface by exact
// (case-insensitive) interface name.
func FindScanInterface(name string) (ScanInterface, bool, error) {
	target := strings.TrimSpace(name)
	if target == "" {
		return ScanInterface{}, false, nil
	}
	list, err := ListScanInterfaces()
	if err != nil {
		return ScanInterface{}, false, err
	}
	for _, nic := range list {
		if strings.EqualFold(nic.Name, target) {
			return nic, true, nil
		}
	}
	return ScanInterface{}, false, nil
}

// CIDRContainsIP reports whether ipStr is a valid IP contained within cidr.
func CIDRContainsIP(cidr, ipStr string) bool {
	_, ipNet, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil {
		return false
	}
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	return ipNet.Contains(ip)
}

// FilterResultsByCIDRs retains only discovery results whose IP falls inside at
// least one of cidrs.
func FilterResultsByCIDRs(results []Result, cidrs []string) []Result {
	if len(cidrs) == 0 {
		return results
	}
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		if _, n, err := net.ParseCIDR(strings.TrimSpace(c)); err == nil && n != nil {
			nets = append(nets, n)
		}
	}
	if len(nets) == 0 {
		return results
	}
	out := make([]Result, 0, len(results))
	for _, r := range results {
		ip := net.ParseIP(strings.TrimSpace(r.IP))
		if ip == nil {
			continue
		}
		for _, n := range nets {
			if n.Contains(ip) {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

// NormalizeMAC canonicalizes a MAC address string into uppercase colon-separated
// format ("AA:BB:CC:DD:EE:FF"). Invalid, empty, all-zero, or broadcast MACs
// return "".
func NormalizeMAC(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var hexChars strings.Builder
	hexChars.Grow(12)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			hexChars.WriteByte(c)
		case c >= 'a' && c <= 'f':
			hexChars.WriteByte(c - 'a' + 'A')
		case c >= 'A' && c <= 'F':
			hexChars.WriteByte(c)
		case c == ':' || c == '-' || c == '.' || c == ' ':
			continue
		default:
			return ""
		}
	}
	h := hexChars.String()
	if len(h) != 12 {
		return ""
	}
	if h == "000000000000" || h == "FFFFFFFFFFFF" {
		return ""
	}
	return h[0:2] + ":" + h[2:4] + ":" + h[4:6] + ":" + h[6:8] + ":" + h[8:10] + ":" + h[10:12]
}

// NormalizeSerial canonicalizes a hardware serial string into uppercase
// alphanumeric form (ignoring separators/whitespace). Strings shorter than 4
// characters are considered non-unique and return "".
func NormalizeSerial(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			b.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c)
		case c >= 'a' && c <= 'z':
			b.WriteByte(c - 'a' + 'A')
		}
	}
	out := b.String()
	if len(out) < 4 {
		return ""
	}
	return out
}

// RecoveryCandidate represents one freshly discovered LAN endpoint that can be
// matched against an offline inventory camera by MAC or Serial.
type RecoveryCandidate struct {
	IP     string `json:"ip"`
	Port   int    `json:"port,omitempty"`
	Vendor string `json:"vendor,omitempty"`
	Model  string `json:"model,omitempty"`
	MAC    string `json:"mac,omitempty"`
	Serial string `json:"serial,omitempty"`
	Name   string `json:"name,omitempty"`
	Via    string `json:"via,omitempty"`
}

// CandidatesFromResults converts standard discovery.Result entries into
// RecoveryCandidates with normalized MACs.
func CandidatesFromResults(results []Result) []RecoveryCandidate {
	out := make([]RecoveryCandidate, 0, len(results))
	for _, r := range results {
		ip := strings.TrimSpace(r.IP)
		if ip == "" {
			continue
		}
		out = append(out, RecoveryCandidate{
			IP:     ip,
			Port:   r.Port,
			Vendor: strings.TrimSpace(r.Vendor),
			Model:  strings.TrimSpace(r.Model),
			MAC:    NormalizeMAC(r.MAC),
			Serial: extractSerialFromResult(r),
			Name:   strings.TrimSpace(r.Name),
			Via:    strings.TrimSpace(r.Via),
		})
	}
	return out
}

func extractSerialFromResult(r Result) string {
	for _, field := range []string{r.Name, r.Model} {
		s := strings.TrimSpace(field)
		if s == "" {
			continue
		}
		low := strings.ToLower(s)
		for _, marker := range []string{"sn:", "sn=", "serial:", "serial="} {
			if idx := strings.Index(low, marker); idx >= 0 {
				rest := strings.TrimSpace(s[idx+len(marker):])
				if sp := strings.IndexAny(rest, " ,;|)"); sp > 0 {
					rest = rest[:sp]
				}
				if norm := NormalizeSerial(rest); norm != "" {
					return norm
				}
			}
		}
	}
	return ""
}

// RecoveryRecord captures one matched DHCP IP change (either applied or dry-run).
type RecoveryRecord struct {
	Timestamp  time.Time `json:"timestamp"`
	DeviceID   string    `json:"deviceId"`
	DeviceName string    `json:"deviceName,omitempty"`
	OldHost    string    `json:"oldHost"`
	NewHost    string    `json:"newHost"`
	MatchBy    string    `json:"matchBy"` // "mac" | "serial"
	MAC        string    `json:"mac,omitempty"`
	Serial     string    `json:"serial,omitempty"`
	Applied    bool      `json:"applied"`
	Error      string    `json:"error,omitempty"`
}

// RecoveryStatus summarizes the state and audit history of IPRecoverer.
type RecoveryStatus struct {
	Enabled         bool             `json:"enabled"`
	AutoApply       bool             `json:"autoApply"`
	IntervalMinutes int              `json:"intervalMinutes"`
	Running         bool             `json:"running"`
	LastRunAt       *time.Time       `json:"lastRunAt,omitempty"`
	LastError       string           `json:"lastError,omitempty"`
	TotalRecovered  int              `json:"totalRecovered"`
	KnownMACsCount  int              `json:"knownMacsCount"`
	Recent          []RecoveryRecord `json:"recent"`
}

// RecoveryOptions configures an IPRecoverer instance.
type RecoveryOptions struct {
	Enabled        bool
	AutoApply      bool
	Interval       time.Duration
	ScanTimeout    time.Duration
	MaxAuditRecent int
	// ScanFunc overrides LAN discovery (defaults to Scan -> CandidatesFromResults).
	ScanFunc func(ctx context.Context) ([]RecoveryCandidate, error)
	// ReachableFunc checks whether an inventory camera is currently online at its stored IP.
	// Defaults to a fast TCP connect probe on dev.Addr().
	ReachableFunc func(ctx context.Context, dev config.Device) bool
	// SerialProbeFunc optionally queries a candidate IP for its hardware serial
	// when the broadcast reply did not include a serial.
	SerialProbeFunc func(ctx context.Context, cand RecoveryCandidate, dev config.Device) (string, error)
	// OnRecovered is invoked after an inventory update is successfully persisted.
	OnRecovered func(rec RecoveryRecord)
}

const (
	defaultRecoveryInterval    = 10 * time.Minute
	defaultRecoveryScanTimeout = 5 * time.Second
	defaultMaxAuditRecent      = 100
)

// IPRecoverer watches for offline cameras whose DHCP IP changed, matches them
// by normalized MAC address or hardware serial against fresh LAN scans, and
// updates their inventory IP cleanly with an audit trail.
type IPRecoverer struct {
	inv *config.Inventory

	mu             sync.Mutex
	enabled        bool
	autoApply      bool
	interval       time.Duration
	scanTimeout    time.Duration
	maxAuditRecent int

	scanFn        func(ctx context.Context) ([]RecoveryCandidate, error)
	reachableFn   func(ctx context.Context, dev config.Device) bool
	serialProbeFn func(ctx context.Context, cand RecoveryCandidate, dev config.Device) (string, error)
	onRecovered   func(rec RecoveryRecord)

	knownMACs      map[string]string // deviceID -> normalized MAC
	recent         []RecoveryRecord
	totalRecovered int
	lastRunAt      *time.Time
	lastError      string

	runMu   sync.Mutex // single-flight guard for RunOnce
	running bool
	stopCh  chan struct{}
	doneCh  chan struct{}
}

// NewIPRecoverer constructs a new DHCP MAC/Serial auto-IP recovery worker.
func NewIPRecoverer(inv *config.Inventory, opts RecoveryOptions) *IPRecoverer {
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultRecoveryInterval
	}
	scanTimeout := opts.ScanTimeout
	if scanTimeout <= 0 {
		scanTimeout = defaultRecoveryScanTimeout
	}
	maxRecent := opts.MaxAuditRecent
	if maxRecent <= 0 {
		maxRecent = defaultMaxAuditRecent
	}
	r := &IPRecoverer{
		inv:            inv,
		enabled:        opts.Enabled,
		autoApply:      opts.AutoApply,
		interval:       interval,
		scanTimeout:    scanTimeout,
		maxAuditRecent: maxRecent,
		scanFn:         opts.ScanFunc,
		reachableFn:    opts.ReachableFunc,
		serialProbeFn:  opts.SerialProbeFunc,
		onRecovered:    opts.OnRecovered,
		knownMACs:      make(map[string]string),
		recent:         make([]RecoveryRecord, 0),
	}
	if r.scanFn == nil {
		r.scanFn = func(ctx context.Context) ([]RecoveryCandidate, error) {
			res, err := Scan(ctx, scanTimeout)
			if err != nil {
				return nil, err
			}
			return CandidatesFromResults(res), nil
		}
	}
	if r.reachableFn == nil {
		r.reachableFn = defaultDeviceReachable
	}
	r.seedKnownMACsFromInventory()
	return r
}

func defaultDeviceReachable(ctx context.Context, dev config.Device) bool {
	if strings.TrimSpace(dev.Host) == "" || dev.Port <= 0 {
		return false
	}
	dialer := &net.Dialer{Timeout: 1500 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", dev.Addr())
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (r *IPRecoverer) seedKnownMACsFromInventory() {
	if r.inv == nil {
		return
	}
	for _, dev := range r.inv.List() {
		if mac := deviceMAC(dev, ""); mac != "" {
			r.knownMACs[dev.ID] = mac
		}
	}
}

func deviceMAC(dev config.Device, cached string) string {
	if m := NormalizeMAC(cached); m != "" {
		return m
	}
	for _, tag := range dev.Tags {
		t := strings.TrimSpace(tag)
		low := strings.ToLower(t)
		if strings.HasPrefix(low, "mac:") {
			if m := NormalizeMAC(t[4:]); m != "" {
				return m
			}
		} else if strings.HasPrefix(low, "mac=") {
			if m := NormalizeMAC(t[4:]); m != "" {
				return m
			}
		} else if m := NormalizeMAC(t); m != "" {
			return m
		}
	}
	if m := NormalizeMAC(dev.SerialNumber); m != "" {
		return m
	}
	return ""
}

func upsertMACTag(tags []string, normMAC string) []string {
	if normMAC == "" {
		return tags
	}
	target := "mac:" + normMAC
	out := make([]string, 0, len(tags)+1)
	replaced := false
	for _, t := range tags {
		low := strings.ToLower(strings.TrimSpace(t))
		if strings.HasPrefix(low, "mac:") || strings.HasPrefix(low, "mac=") {
			if !replaced {
				out = append(out, target)
				replaced = true
			}
			continue
		}
		out = append(out, t)
	}
	if !replaced {
		out = append(out, target)
	}
	return out
}

// SeedKnownMAC records a verified MAC address for deviceID so future DHCP IP
// changes can be recovered automatically.
func (r *IPRecoverer) SeedKnownMAC(deviceID, mac string) {
	norm := NormalizeMAC(mac)
	if deviceID == "" || norm == "" {
		return
	}
	r.mu.Lock()
	r.knownMACs[deviceID] = norm
	r.mu.Unlock()
}

// UpdateConfig adjusts worker runtime settings safely.
func (r *IPRecoverer) UpdateConfig(enabled, autoApply bool, interval time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled = enabled
	r.autoApply = autoApply
	if interval > 0 {
		r.interval = interval
	}
}

// Start launches the background periodic recovery loop. Calling Start on an
// already running worker is a no-op.
func (r *IPRecoverer) Start(ctx context.Context) {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.running = true
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	r.stopCh = stopCh
	r.doneCh = doneCh
	interval := r.interval
	r.mu.Unlock()

	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopCh:
				return
			case <-ticker.C:
				r.mu.Lock()
				enabled := r.enabled
				autoApply := r.autoApply
				r.mu.Unlock()
				if !enabled {
					continue
				}
				_, _ = r.RunOnce(ctx, autoApply)
			}
		}
	}()
}

// Stop stops the background recovery loop and waits for it to exit cleanly.
func (r *IPRecoverer) Stop() {
	r.mu.Lock()
	if !r.running {
		r.mu.Unlock()
		return
	}
	r.running = false
	close(r.stopCh)
	done := r.doneCh
	r.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Status returns a snapshot of the recovery worker's configuration and recent
// audit records.
func (r *IPRecoverer) Status() RecoveryStatus {
	r.mu.Lock()
	defer r.mu.Unlock()

	recent := make([]RecoveryRecord, len(r.recent))
	copy(recent, r.recent)
	var lastRun *time.Time
	if r.lastRunAt != nil {
		t := *r.lastRunAt
		lastRun = &t
	}
	mins := int(r.interval / time.Minute)
	if mins <= 0 {
		mins = 1
	}
	return RecoveryStatus{
		Enabled:         r.enabled,
		AutoApply:       r.autoApply,
		IntervalMinutes: mins,
		Running:         r.running,
		LastRunAt:       lastRun,
		LastError:       r.lastError,
		TotalRecovered:  r.totalRecovered,
		KnownMACsCount:  len(r.knownMACs),
		Recent:          recent,
	}
}

// RunOnce performs one synchronous scan-and-match pass against all devices in
// inventory. When apply is false, matching candidates are reported without
// mutating inventory (dry-run preview).
func (r *IPRecoverer) RunOnce(ctx context.Context, apply bool) ([]RecoveryRecord, error) {
	if r.inv == nil {
		return nil, errors.New("ip recovery: inventory is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	r.runMu.Lock()
	defer r.runMu.Unlock()

	r.mu.Lock()
	scanFn := r.scanFn
	reachFn := r.reachableFn
	probeFn := r.serialProbeFn
	onRec := r.onRecovered
	r.mu.Unlock()

	candidates, err := scanFn(ctx)
	now := time.Now().UTC()
	if err != nil {
		r.mu.Lock()
		r.lastRunAt = &now
		r.lastError = err.Error()
		r.mu.Unlock()
		return nil, fmt.Errorf("ip recovery scan: %w", err)
	}

	// Normalize candidates and index by IP, MAC, and Serial.
	candByIP := make(map[string]RecoveryCandidate, len(candidates))
	candByMAC := make(map[string]RecoveryCandidate)
	candBySerial := make(map[string]RecoveryCandidate)
	normCands := make([]RecoveryCandidate, 0, len(candidates))
	for _, c := range candidates {
		c.IP = strings.TrimSpace(c.IP)
		if c.IP == "" {
			continue
		}
		c.MAC = NormalizeMAC(c.MAC)
		c.Serial = NormalizeSerial(c.Serial)
		normCands = append(normCands, c)
		candByIP[c.IP] = c
		if c.MAC != "" {
			if _, exists := candByMAC[c.MAC]; !exists {
				candByMAC[c.MAC] = c
			}
		}
		if c.Serial != "" {
			if _, exists := candBySerial[c.Serial]; !exists {
				candBySerial[c.Serial] = c
			}
		}
	}

	devices := r.inv.List()
	onlineIPs := make(map[string]bool, len(devices))
	offlineDevs := make([]config.Device, 0)

	// Pass 1: identify online vs offline cameras, and learn MACs of online cameras.
	for _, dev := range devices {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if reachFn(ctx, dev) {
			onlineIPs[strings.TrimSpace(dev.Host)] = true
			if c, ok := candByIP[strings.TrimSpace(dev.Host)]; ok && c.MAC != "" {
				r.SeedKnownMAC(dev.ID, c.MAC)
			}
			continue
		}
		offlineDevs = append(offlineDevs, dev)
	}

	// Track newly claimed IPs within this pass so two offline cameras cannot claim the same IP.
	claimedIPs := make(map[string]bool)
	records := make([]RecoveryRecord, 0)

	// Pass 2: match offline devices by normalized MAC first, then normalized Serial.
	for _, dev := range offlineDevs {
		if ctx.Err() != nil {
			return records, ctx.Err()
		}
		r.mu.Lock()
		cachedMAC := r.knownMACs[dev.ID]
		r.mu.Unlock()

		wantMAC := deviceMAC(dev, cachedMAC)
		wantSerial := NormalizeSerial(dev.SerialNumber)

		var (
			matched RecoveryCandidate
			matchBy string
			found   bool
		)

		// Priority 1: Normalized MAC match
		if wantMAC != "" {
			if c, ok := candByMAC[wantMAC]; ok && c.IP != dev.Host && !onlineIPs[c.IP] && !claimedIPs[c.IP] {
				matched = c
				matchBy = "mac"
				found = true
			}
		}

		// Priority 2: Normalized Serial match (direct candidate serial or Name token)
		if !found && wantSerial != "" {
			if c, ok := candBySerial[wantSerial]; ok && c.IP != dev.Host && !onlineIPs[c.IP] && !claimedIPs[c.IP] {
				matched = c
				matchBy = "serial"
				found = true
			}
			if !found && len(wantSerial) >= 6 {
				for _, c := range normCands {
					if c.IP == dev.Host || onlineIPs[c.IP] || claimedIPs[c.IP] {
						continue
					}
					if strings.Contains(NormalizeSerial(c.Name), wantSerial) {
						matched = c
						matchBy = "serial"
						found = true
						break
					}
				}
			}
			// Priority 3: Optional active serial probe for matching vendor candidates
			if !found && probeFn != nil {
				for _, c := range normCands {
					if c.IP == dev.Host || onlineIPs[c.IP] || claimedIPs[c.IP] {
						continue
					}
					if c.Vendor != "" && dev.Vendor != "" && !strings.EqualFold(c.Vendor, string(dev.Vendor)) {
						continue
					}
					if probed, perr := probeFn(ctx, c, dev); perr == nil && NormalizeSerial(probed) == wantSerial {
						c.Serial = wantSerial
						matched = c
						matchBy = "serial"
						found = true
						break
					}
				}
			}
		}

		if !found {
			continue
		}

		claimedIPs[matched.IP] = true
		rec := RecoveryRecord{
			Timestamp:  now,
			DeviceID:   dev.ID,
			DeviceName: dev.Name,
			OldHost:    dev.Host,
			NewHost:    matched.IP,
			MatchBy:    matchBy,
			MAC:        matched.MAC,
			Serial:     matched.Serial,
			Applied:    false,
		}
		if rec.MAC == "" {
			rec.MAC = wantMAC
		}
		if rec.Serial == "" {
			rec.Serial = wantSerial
		}

		if apply {
			updated := dev
			updated.Host = matched.IP
			if rec.MAC != "" {
				updated.Tags = upsertMACTag(updated.Tags, rec.MAC)
			}
			if uerr := r.inv.Upsert(updated); uerr != nil {
				rec.Error = uerr.Error()
			} else {
				rec.Applied = true
				if rec.MAC != "" {
					r.SeedKnownMAC(dev.ID, rec.MAC)
				}
				if onRec != nil {
					onRec(rec)
				}
			}
		}

		records = append(records, rec)
	}

	r.mu.Lock()
	r.lastRunAt = &now
	r.lastError = ""
	for _, rec := range records {
		if rec.Applied {
			r.totalRecovered++
		}
		r.recent = append([]RecoveryRecord{rec}, r.recent...)
		if len(r.recent) > r.maxAuditRecent {
			r.recent = r.recent[:r.maxAuditRecent]
		}
	}
	r.mu.Unlock()

	return records, nil
}
