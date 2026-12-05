package testnet

import (
	"net"
	"strconv"
	"testing"
)

// RefusedAddr gives a loopback address whose connections are refused: the port stays bound until the test ends
// but never listens, so no listener of a parallel test can take it the way it takes a closed port (ADR-0369).
func RefusedAddr(tb testing.TB) string {
	tb.Helper()

	port, release, err := bindLoopback()
	if err != nil {
		tb.Fatalf("binding a loopback port: %v", err)
	}
	tb.Cleanup(release)

	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}
