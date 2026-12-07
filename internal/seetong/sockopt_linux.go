//go:build linux

package seetong

import "syscall"

// Linux asm-generic SO_REUSEPORT value (amd64, arm64, arm, 386).
const linuxSOReusePort = 15

func setDiscoverySocketOpts(network, address string, c syscall.RawConn) error {
	var sockErr error
	err := c.Control(func(fd uintptr) {
		if e := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); e != nil {
			sockErr = e
			return
		}
		// Best-effort SO_REUSEPORT so concurrent UDP :3001 listeners coexist cleanly.
		_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, linuxSOReusePort, 1)
		if e := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1); e != nil {
			sockErr = e
			return
		}
	})
	if err != nil {
		return err
	}
	return sockErr
}
