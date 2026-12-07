//go:build !unix

package xiongmai

import "syscall"

func setXMDiscoverySocketOpts(network, address string, c syscall.RawConn) error {
	return nil
}
