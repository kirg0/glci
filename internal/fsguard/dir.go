package fsguard

import "os"

// abs comes from ResolveInRepo: this is no door for a path from YAML
func IsDirectory(abs string) bool {
	info, err := os.Stat(abs)

	return err == nil && info.IsDir()
}
