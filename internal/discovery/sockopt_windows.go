//go:build windows

package discovery

import (
	"net"
	"syscall"
)

// setBroadcast enables SO_BROADCAST on conn so a datagram addressed to
// 255.255.255.255 is actually sent instead of rejected by Windows Winsock.
func setBroadcast(conn *net.UDPConn) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var sockErr error
	err = raw.Control(func(fd uintptr) {
		sockErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
	})
	if err != nil {
		return err
	}
	return sockErr
}
