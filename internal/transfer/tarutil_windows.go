package transfer

import (
	"path/filepath"
	"strings"
)

const longPathThreshold = 248

func longPath(p string) string {
	if len(p) < longPathThreshold || !filepath.IsAbs(p) ||
		strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\.\`) {
		return p
	}
	p = filepath.Clean(p)
	if strings.HasPrefix(p, `\\`) {
		return `\\?\UNC\` + p[2:]
	}
	return `\\?\` + p
}
