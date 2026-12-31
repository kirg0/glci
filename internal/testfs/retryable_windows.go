package testfs

import (
	"errors"
	"syscall"
)

const (
	errorSharingViolation syscall.Errno = 32
	errorDirNotEmpty      syscall.Errno = 145
)

func isRetryable(err error) bool {
	return errors.Is(err, errorDirNotEmpty) || errors.Is(err, errorSharingViolation) || errors.Is(err, syscall.ERROR_ACCESS_DENIED)
}
