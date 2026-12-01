package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Not through fsguard: a certificate authority is a setting of the machine, not content of the pipeline (SPEC §24.6, ADR-0071)
func ReadCAFile(root, written string) ([]byte, error) {
	p := written
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	data, err := os.ReadFile(p)
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		return nil, fmt.Errorf("%s: %w", written, pathErr.Err)
	}

	return data, err
}
