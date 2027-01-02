package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

var errNotSocket = errors.New("not a socket")

func SocketPresent(path string) bool {
	fi, err := os.Lstat(path)

	return err == nil && fi.Mode()&fs.ModeSocket != 0
}

func RemoveSocket(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&fs.ModeSocket == 0 {
		return fmt.Errorf("%s: %w", path, errNotSocket)
	}

	return os.Remove(path)
}

// SocketMark tells later whether the socket at path is still the one that is there now: a directory removed and made
// again holds the socket of another process. The time is compared too, a file system gives a freed inode number out again
func SocketMark(path string) (same func() bool, err error) {
	was, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}

	return func() bool {
		now, err := os.Lstat(path)

		return err == nil && os.SameFile(was, now) && was.ModTime().Equal(now.ModTime())
	}, nil
}
