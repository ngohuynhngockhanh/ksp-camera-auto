//go:build !unix && !windows

package discovery

import "net"

func setBroadcast(_ *net.UDPConn) error {
	return nil
}
