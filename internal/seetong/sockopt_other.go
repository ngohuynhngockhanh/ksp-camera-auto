//go:build !unix

package seetong

import "syscall"

func setDiscoverySocketOpts(network, address string, c syscall.RawConn) error {
	return nil
}
