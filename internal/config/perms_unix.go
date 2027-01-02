//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package config

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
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

func makeOwnerOnlyDir(path string) error {
	return os.Mkdir(path, 0o700)
}

func dirAccess(_ string, fi fs.FileInfo) (wide string, err error) {
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Geteuid() {
		return "", errForeignOwner
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Sprintf("mode %04o, want 0700", perm), nil
	}

	return "", nil
}
