//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package config

import (
	"fmt"
	"os"
)

func createOwnerOnlyTemp(dir, pattern string) (*os.File, error) {
	return os.CreateTemp(dir, pattern)
}

func OwnerOnly(path string) (ok bool, detail string, err error) {
	fi, err := lstatRegular(path)
	if err != nil {
		return false, "", err
	}
	perm := fi.Mode().Perm()
	if perm&0o077 == 0 {
		return true, "", nil
	}

	return false, fmt.Sprintf("mode %04o, want 0600", perm), nil
}

func RestrictToOwner(path string) error {
	if _, err := lstatRegular(path); err != nil {
		return err
	}

	return os.Chmod(path, 0o600)
}
