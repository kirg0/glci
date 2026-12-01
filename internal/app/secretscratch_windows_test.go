package app_test

import (
	"errors"
	"syscall"
)

func ssDirNotEmpty(err error) bool {
	return errors.Is(err, syscall.Errno(145))
}
