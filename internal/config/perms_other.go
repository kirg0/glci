//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows)

package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

func createOwnerOnlyTemp(dir, pattern string) (*os.File, error) {
	return os.CreateTemp(dir, pattern)
}

func OwnerOnly(path string) (ok bool, detail string, err error) {
	return false, "", fmt.Errorf("perms %s: %w", path, errors.ErrUnsupported)
}

func RestrictToOwner(path string) error {
	return fmt.Errorf("restrict %s: %w", path, errors.ErrUnsupported)
}

func makeOwnerOnlyDir(string) error {
	return errors.ErrUnsupported
}

func dirAccess(string, fs.FileInfo) (wide string, err error) {
	return "", errors.ErrUnsupported
}
