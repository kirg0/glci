package testnet

import (
	"fmt"
	"syscall"
)

func bindLoopback() (port int, release func(), err error) {
	h, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, syscall.IPPROTO_TCP)
	if err != nil {
		return 0, nil, fmt.Errorf("socket: %w", err)
	}
	if err := syscall.Bind(h, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		_ = syscall.Closesocket(h)

		return 0, nil, fmt.Errorf("bind: %w", err)
	}
	sa, err := syscall.Getsockname(h)
	if err != nil {
		_ = syscall.Closesocket(h)

		return 0, nil, fmt.Errorf("getsockname: %w", err)
	}

	return portOf(sa), func() { _ = syscall.Closesocket(h) }, nil
}
