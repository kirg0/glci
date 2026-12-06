//go:build !windows

package exec

import (
	"io/fs"
	"os"
	"syscall"
)

func ownedByEuid(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

func restrictBuildsRoot(builds *os.Root) error {
	return builds.Chmod(".", 0o700)
}
