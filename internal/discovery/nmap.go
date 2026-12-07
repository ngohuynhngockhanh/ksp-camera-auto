package discovery

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// nmapPorts are the well-known ports checked when probing a routed subnet
// that UDP discovery can't reach: HTTP/ONVIF/LAPI/Raysharp/TVT/Tiandy (80),
// HTTPS/TP-Link/Uniview (443), TP-Link Tapo/VIGI ONVIF (2020), Tiandy NVSS
// SDK (3001), Hikvision (8000), Seetong/Topsee (8091), Xiongmai Sofia (34567),
// and Dahua's private protocol (37777 TCP, 37778 sub-stream, plus 8888 OEM).
const nmapPorts = "80,443,2020,3001,8000,8091,34567,37777,37778,8888"

var (
	nmapHostRe = regexp.MustCompile(`^Nmap scan report for (?:\S+ \()?([0-9.]+)\)?$`)
	nmapPortRe = regexp.MustCompile(`^(\d+)/tcp\s+open`)
)

// safeScanTargetRe allows only IPv4 dotted-quads, an optional /prefix, and an
// optional trailing dashed range (e.g. 192.168.1.0/24, 10.0.0.5, 192.168.1.1-254).
var safeScanTargetRe = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,3}){3}(-[0-9]{1,3})?(/[0-9]{1,2})?$`)

// isSafeScanTarget rejects anything that isn't a plain IPv4 target/range/CIDR,
// so a value can never be treated as an nmap flag or shell metacharacter.
func isSafeScanTarget(s string) bool {
	if strings.HasPrefix(s, "-") || strings.ContainsAny(s, " \t;|&$`") {
		return false
	}
	return safeScanTargetRe.MatchString(s)
}

// vendorForPort maps a well-known port to the vendor family it most likely
// belongs to. Port 80 is ambiguous (both vendors expose a web UI there) so it
// intentionally yields an empty vendor.
func vendorForPort(port int) string {
	switch port {
	case 3001:
		return "tiandy"
	case 8000:
		return "hikvision"
	case 8091:
		return "seetong"
	case 37777, 37778, 8888:
		return "dahua"
	case 34567:
		return "xiongmai"
	default:
		return ""
	}
}

// ScanSubnet shells out to nmap to find hosts with a camera-typical port
// open across cidr (e.g. "192.168.1.0/24"). Unlike Scan, this works across
// routed subnets since it's a plain TCP connect probe rather than
// UDP multicast/broadcast discovery — see the package doc comment.
func ScanSubnet(ctx context.Context, cidr string) ([]Result, error) {
	cidr = strings.TrimSpace(cidr)
	if cidr == "" {
		return nil, fmt.Errorf("subnet is required")
	}
	// Strictly validate the target so it can never be interpreted as an nmap
	// option (argument injection): accept only a CIDR, a single IP, or a simple
	// dashed range like 192.168.1.1-254. No leading '-', no spaces, no flags.
	if !isSafeScanTarget(cidr) {
		return nil, fmt.Errorf("invalid subnet %q (use CIDR like 192.168.1.0/24, an IP, or a.b.c.d-e range)", cidr)
	}
	path, err := exec.LookPath("nmap")
	if err != nil {
		return nil, fmt.Errorf("nmap not found in PATH: %w", err)
	}

	// "--" terminates option parsing so cidr can never be treated as an nmap
	// flag even if validation above is ever weakened (defense in depth).
	cmd := exec.CommandContext(ctx, path, "-Pn", "-sT", "-p", nmapPorts, "--open", "--", cidr)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("nmap scan failed: %w (stderr: %s)", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("nmap scan failed: %w", err)
	}
	results := parseNmapOutput(string(out))
	enrichPort80Raysharp(ctx, results)
	enrichPort80Xiongmai(ctx, results)
	enrichPort80TVT(ctx, results)
	enrichPort80Tiandy(ctx, results)
	enrichPort80Seetong(ctx, results)
	enrichPort80Uniview(ctx, results)
	enrichPort443TPLink(ctx, results)
	enrichPort80ONVIF(ctx, results)
	return dedupeNmapResults(results), nil
}

// nmapVendorTier ranks vendor specificity when deduplicating multiple open ports
// discovered on the same IP by nmap:
//
//	3 = actively HTTP/HTTPS-verified specific vendor (raysharp, tvt, uniview, tplink, tiandy HTTP)
//	2 = specific vendor matched by dedicated SDK/control port (hikvision:8000, dahua:37777, seetong:8091, xiongmai:34567, tiandy:3001)
//	1 = generic ONVIF fallback
//	0 = untyped open port
func nmapVendorTier(r Result) int {
	switch strings.ToLower(strings.TrimSpace(r.Vendor)) {
	case "":
		return 0
	case "onvif":
		return 1
	case "raysharp", "tvt", "uniview", "tplink":
		return 3
	case "tiandy":
		if r.Port == 80 || r.Port == 8081 || r.Port == 443 {
			return 3
		}
		return 2
	default:
		return 2
	}
}

// nmapPortPriority ranks preferred control ports within the same vendor tier.
func nmapPortPriority(r Result) int {
	switch strings.ToLower(strings.TrimSpace(r.Vendor)) {
	case "tiandy":
		switch r.Port {
		case 80:
			return 100
		case 8081:
			return 90
		case 443:
			return 80
		case 3001:
			return 50
		}
	case "dahua":
		switch r.Port {
		case 37777:
			return 100
		case 8888:
			return 80
		case 37778:
			return 60
		case 80:
			return 40
		}
	case "hikvision":
		switch r.Port {
		case 8000:
			return 100
		case 80:
			return 80
		case 443:
			return 70
		}
	case "tplink":
		switch r.Port {
		case 443:
			return 100
		case 2020:
			return 80
		case 80:
			return 60
		}
	case "seetong":
		switch r.Port {
		case 8091:
			return 100
		case 80:
			return 60
		}
	case "xiongmai":
		switch r.Port {
		case 34567:
			return 100
		case 80:
			return 60
		}
	case "raysharp", "tvt", "uniview":
		switch r.Port {
		case 80:
			return 100
		case 443:
			return 80
		}
	default:
		switch r.Port {
		case 80:
			return 100
		case 2020:
			return 80
		case 443:
			return 70
		}
	}
	return 10
}

func nmapResultBetter(cand, cur Result) bool {
	ct, bt := nmapVendorTier(cand), nmapVendorTier(cur)
	if ct != bt {
		return ct > bt
	}
	cp, bp := nmapPortPriority(cand), nmapPortPriority(cur)
	if cp != bp {
		return cp > bp
	}
	return cand.score() > cur.score()
}

// dedupeNmapResults collapses redundant per-IP open-port rows produced by nmap +
// enrichment (e.g. Tiandy 80+3001, duplicate Seetong 8091, ONVIF 80 + untyped 443,
// Hikvision 8000 + generic ONVIF 80), keeping the single highest-priority typed
// entry per IP while preserving first-seen IP order and merging same-vendor metadata.
func dedupeNmapResults(in []Result) []Result {
	if len(in) <= 1 {
		return in
	}
	bestByIP := make(map[string]Result, len(in))
	order := make([]string, 0, len(in))
	for _, r := range in {
		if r.IP == "" {
			continue
		}
		cur, exists := bestByIP[r.IP]
		if !exists {
			order = append(order, r.IP)
			bestByIP[r.IP] = r
			continue
		}
		if nmapResultBetter(r, cur) {
			if strings.EqualFold(r.Vendor, cur.Vendor) {
				if r.Model == "" {
					r.Model = cur.Model
				}
				if r.Name == "" {
					r.Name = cur.Name
				}
				if r.MAC == "" {
					r.MAC = cur.MAC
				}
			}
			bestByIP[r.IP] = r
		} else if strings.EqualFold(r.Vendor, cur.Vendor) {
			if cur.Model == "" {
				cur.Model = r.Model
			}
			if cur.Name == "" {
				cur.Name = r.Name
			}
			if cur.MAC == "" {
				cur.MAC = r.MAC
			}
			bestByIP[r.IP] = cur
		}
	}
	out := make([]Result, 0, len(order))
	for _, ip := range order {
		out = append(out, bestByIP[ip])
	}
	return out
}

// parseNmapOutput extracts one Result per (host, open camera-port) pair from
// nmap's default (-oN-style) stdout format:
//
//	Nmap scan report for 192.168.1.10
//	Host is up (0.00050s latency).
//
//	PORT      STATE SERVICE
//	80/tcp    open  http
//	8000/tcp  open  http-alt
func parseNmapOutput(output string) []Result {
	var results []Result
	currentIP := ""
	sc := bufio.NewScanner(strings.NewReader(output))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if m := nmapHostRe.FindStringSubmatch(line); m != nil {
			currentIP = m[1]
			continue
		}
		if currentIP == "" {
			continue
		}
		if m := nmapPortRe.FindStringSubmatch(line); m != nil {
			port, err := strconv.Atoi(m[1])
			if err != nil {
				continue
			}
			results = append(results, Result{
				IP:     currentIP,
				Port:   port,
				Vendor: vendorForPort(port),
				Via:    "nmap",
			})
		}
	}
	return results
}
