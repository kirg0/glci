package config

import (
	"os"
	"path/filepath"
)

func ReadCacheFile(path string, limit int64) ([]byte, bool) {
	data, found, err := readRegularFile(path, limit)
	if err != nil || !found {
		return nil, false
	}

	return data, true
}

func WriteCacheFile(target string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}

	return WriteOwnerOnly(target, data)
}
