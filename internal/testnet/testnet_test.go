package testnet_test

import (
	"errors"
	"net"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/testnet"
)

func TestRefusedAddrRefuses(t *testing.T) {
	t.Parallel()

	addr := testnet.RefusedAddr(t)

	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("dial %s succeeded, want a refusal", addr)
	}
	if !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, syscall.Errno(10061)) {
		t.Errorf("dial %s = %v, want ECONNREFUSED or WSAECONNREFUSED", addr, err)
	}
}

func TestRefusedAddrKeepsItsPortFromListeners(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("a BSD stack lets an SO_REUSEADDR listener share a port held by a connected socket, and drops a SYN to a bound socket that does not listen")
	}

	addr := testnet.RefusedAddr(t)

	lis, err := net.Listen("tcp", addr)
	if err == nil {
		_ = lis.Close()
		t.Fatalf("listening on %s succeeded, want the port held", addr)
	}
}
