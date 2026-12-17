//go:build linux

package discovery

import (
	"net"
	"os"
	"path/filepath"
	"strings"
)

// ListScanInterfaces enumerates active, non-loopback, non-virtual network
// interfaces on Linux with their IPv4 addresses, network CIDRs, and MACs.
func ListScanInterfaces() ([]ScanInterface, error) {
	return collectScanInterfaces(net.Interfaces, isVirtualNICLinux)
}

func isVirtualNICLinux(ifi net.Interface) bool {
	if ifi.Flags&net.FlagLoopback != 0 || ifi.Flags&net.FlagPointToPoint != 0 {
		return true
	}
	if isVirtualNICName(ifi.Name) {
		return true
	}
	base := filepath.Join("/sys/class/net", ifi.Name)
	// Exclude Linux software bridges and TUN/TAP virtual devices.
	if _, err := os.Stat(filepath.Join(base, "bridge")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(base, "tun_flags")); err == nil {
		return true
	}
	// Require ARPHRD_ETHER (type == "1") when sysfs is available.
	if raw, err := os.ReadFile(filepath.Join(base, "type")); err == nil {
		if strings.TrimSpace(string(raw)) != "1" {
			return true
		}
	}
	return false
}
