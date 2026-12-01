//go:build !(darwin || dragonfly || freebsd || linux || windows)

package config

import (
	"fmt"
	"runtime"
)

func FreeSpace(dir string) (uint64, error) {
	return 0, fmt.Errorf("free space of %s: not measured on %s", dir, runtime.GOOS)
}
