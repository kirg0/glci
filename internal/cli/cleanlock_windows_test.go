//go:build windows

package cli_test

import (
	"syscall"
	"testing"
)

func holdStateLock(t *testing.T, path string) func() {
	t.Helper()

	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatalf("encoding the lock path: %v", err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
		syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("taking the lock: %v", err)
	}

	return func() { _ = syscall.CloseHandle(h) }
}
