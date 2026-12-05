//go:build unix && !linux

package testnet

import (
	"errors"
	"fmt"
	"net"
)

// A BSD stack drops a SYN to a bound socket that does not listen instead of
// resetting it, so the port is held by the accepted end of a loopback
// connection: the SYN finds no listener and gets a reset.
func bindLoopback() (port int, release func(), err error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, nil, fmt.Errorf("listen: %w", err)
	}
	defer func() { _ = ln.Close() }()

	client, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		return 0, nil, fmt.Errorf("dial: %w", err)
	}
	server, err := ln.Accept()
	if err != nil {
		_ = client.Close()

		return 0, nil, fmt.Errorf("accept: %w", err)
	}
	addr, ok := server.LocalAddr().(*net.TCPAddr)
	if !ok {
		_ = client.Close()
		_ = server.Close()

		return 0, nil, errors.New("accepted connection has no TCP address")
	}

	return addr.Port, func() { _ = client.Close(); _ = server.Close() }, nil
}
