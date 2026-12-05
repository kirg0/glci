//go:build linux || windows

package testnet

import "syscall"

func portOf(sa syscall.Sockaddr) int {
	if in4, ok := sa.(*syscall.SockaddrInet4); ok {
		return in4.Port
	}

	return 0
}
