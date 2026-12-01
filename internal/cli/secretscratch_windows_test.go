package cli_test

import (
	"errors"
	"syscall"
)

func secretsDirNotEmpty(err error) bool {
	return errors.Is(err, syscall.Errno(145))
}
