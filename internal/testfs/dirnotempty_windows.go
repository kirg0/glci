package testfs

import (
	"errors"
	"syscall"
)

const errorDirNotEmpty syscall.Errno = 145

func isDirNotEmpty(err error) bool {
	return errors.Is(err, errorDirNotEmpty)
}
