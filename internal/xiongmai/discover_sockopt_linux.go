//go:build linux

package xiongmai

import "syscall"

// Linux asm-generic SO_REUSEPORT value (amd64, arm64, arm, 386).
const xmLinuxSOReusePort = 15

func setXMDiscoverySocketOpts(network, address string, c syscall.RawConn) error {
	var sockErr error
	err := c.Control(func(fd uintptr) {
		if e := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); e != nil {
			sockErr = e
			return
		}
		// Best-effort SO_REUSEPORT so concurrent UDP :34569 listeners coexist cleanly.
		_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, xmLinuxSOReusePort, 1)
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
