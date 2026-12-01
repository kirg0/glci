//go:build darwin || dragonfly || freebsd || linux

package config

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func FreeSpace(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, fmt.Errorf("statfs %s: %w", dir, err)
	}

	return uint64(max(st.Bavail, 0)) * uint64(max(st.Bsize, 0)), nil
}
