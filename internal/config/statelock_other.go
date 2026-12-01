//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows)

package config

import (
	"errors"
	"fmt"
)

func tryLock(path string) (unlock func(), busy, err error) {
	return nil, nil, fmt.Errorf("lock %s: %w", path, errors.ErrUnsupported)
}

func readOnlyFS(error) bool {
	return false
}
