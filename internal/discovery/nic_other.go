//go:build !linux

package discovery

import "net"

// ListScanInterfaces enumerates active, non-loopback, non-virtual network
// interfaces on Windows, macOS, and other non-Linux platforms.
func ListScanInterfaces() ([]ScanInterface, error) {
	return collectScanInterfaces(net.Interfaces, isVirtualNICOther)
}

func isVirtualNICOther(ifi net.Interface) bool {
	if ifi.Flags&net.FlagLoopback != 0 || ifi.Flags&net.FlagPointToPoint != 0 {
		return true
	}
	return isVirtualNICName(ifi.Name)
}
