package config

import (
	"fmt"
	"os"
	"path/filepath"
)

func ConfigPath(root string) string {
	return filepath.Join(root, DefaultDir, ConfigFileName)
}

// O_EXCL: a config.yml that appeared since it was looked for is the owner's and keeps its comments
func CreateConfig(root string, data []byte) (err error) {
	target := ConfigPath(root)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(target)
		}
	}()
	if _, err = f.Write(data); err != nil {
		_ = f.Close()

		return fmt.Errorf("write %s: %w", target, err)
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()

		return fmt.Errorf("write %s: %w", target, err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}

	return nil
}
