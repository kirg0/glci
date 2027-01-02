package agent

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

const (
	dirName    = "glci"
	socketName = "agent.sock"
	lockName   = "agent.lock"

	// sun_path is 104 bytes on macOS with the closing zero, 108 on Linux and Windows
	maxSocketPath = 103
)

// Dir takes the place from the variables alone and never looks at the disk: the agent and its clients must come to the same one
func Dir(goos string, lookup func(string) (string, bool)) (string, error) {
	absolute := func(name string) (string, bool) {
		v, _ := lookup(name)

		return v, strings.HasPrefix(v, "/")
	}
	switch goos {
	case "windows":
		base, _ := lookup("LocalAppData")
		onDrive := len(base) > 2 && base[1] == ':' && strings.ContainsAny(base[2:3], `\/`)
		if !onDrive && !strings.HasPrefix(base, `\\`) {
			return "", fmt.Errorf("no place for the socket of the agent: LocalAppData is %q, want an absolute path", base)
		}

		return strings.TrimRight(base, `\/`) + `\` + dirName, nil
	case "darwin":
		if home, ok := absolute("HOME"); ok {
			return path.Join(home, "Library", "Caches", dirName), nil
		}
	default:
		if runtime, ok := absolute("XDG_RUNTIME_DIR"); ok {
			return path.Join(runtime, dirName), nil
		}
		if cache, ok := absolute("XDG_CACHE_HOME"); ok {
			return path.Join(cache, dirName), nil
		}
		if home, ok := absolute("HOME"); ok {
			return path.Join(home, ".cache", dirName), nil
		}
	}
	home, _ := lookup("HOME")

	return "", fmt.Errorf("no place for the socket of the agent: HOME is %q, want an absolute path", home)
}

func socketPath(dir string) string { return filepath.Join(dir, socketName) }

func lockPath(dir string) string { return filepath.Join(dir, lockName) }
