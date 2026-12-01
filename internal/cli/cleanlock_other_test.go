//go:build !windows

package cli_test

import (
	"os"
	"syscall"
	"testing"
)

func holdStateLock(t *testing.T, path string) func() {
	t.Helper()

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatalf("opening the lock file: %v", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		t.Fatalf("taking the lock: %v", err)
	}

	return func() { _ = f.Close() }
}
