package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

var errPermsNotRegular = errors.New("not a regular file")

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
