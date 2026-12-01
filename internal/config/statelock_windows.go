//go:build windows

package config

import (
	"errors"
	"fmt"
	"syscall"

	"golang.org/x/sys/windows"
)

const errSharingViolation syscall.Errno = 32

// Busy, not a failure: an antivirus holding the file a moment answers with it, ADR-0187
const errAccessDenied syscall.Errno = 5

func tryLock(path string) (unlock func(), busy, err error) {
	if err := checkLockFile(path); err != nil {
		return nil, nil, err
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, nil, fmt.Errorf("lock %s: %w", path, err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
		syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		switch {
		case errors.Is(err, errSharingViolation):
			return nil, errLockHeld, nil
		case errors.Is(err, errAccessDenied):
			if readOnlyFile(name) {
				return nil, nil, fmt.Errorf("lock %s: %w", path, err)
			}

			return nil, err, nil
		}

		return nil, nil, fmt.Errorf("lock %s: %w", path, err)
	}

	return func() { _ = syscall.CloseHandle(h) }, nil, nil
}

func readOnlyFile(name *uint16) bool {
	attrs, err := windows.GetFileAttributes(name)

	return err == nil && attrs&windows.FILE_ATTRIBUTE_READONLY != 0
}

func readOnlyFS(error) bool {
	return false
}
