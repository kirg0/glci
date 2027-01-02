package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

var (
	errPermsNotRegular = errors.New("not a regular file")
	errNotDirectory    = errors.New("it is a file or a link, not a directory")
	errForeignOwner    = errors.New("it belongs to another user")
)

func WriteOwnerOnly(target string, data []byte) error {
	return writeAtomic(filepath.Dir(target), filepath.Base(target)+"-*.tmp", target, data, createOwnerOnlyTemp)
}

func WriteSecretsStore(root string, data []byte) error {
	target := SecretsStorePath(root)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}

	return WriteOwnerOnly(target, data)
}

func lstatRegular(path string) (fs.FileInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w", path, errPermsNotRegular)
	}

	return fi, nil
}

// MakeOwnerOnlyDir leaves a directory that is already there as it is and refuses one that others can reach
func MakeOwnerOnlyDir(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := makeOwnerOnlyDir(path); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s: %w", path, errNotDirectory)
	}
	wide, err := dirAccess(path, fi)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if wide != "" {
		return fmt.Errorf("%s is open to other users: %s", path, wide)
	}

	return nil
}
