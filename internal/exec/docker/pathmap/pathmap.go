package pathmap

import (
	"fmt"
	"path"
	"runtime"
	"strings"
)

func BindSource(hostPath string) (string, error) {
	return ForOS(runtime.GOOS, hostPath)
}

func ForOS(goos, hostPath string) (string, error) {
	if goos == "windows" {
		return forWindows(hostPath)
	}
	if !path.IsAbs(hostPath) {
		return "", notAbsolute(hostPath)
	}

	return path.Clean(hostPath), nil
}

func forWindows(hostPath string) (string, error) {
	p := hostPath
	if rest, ok := strings.CutPrefix(p, `\\?\`); ok {
		if len(rest) >= 4 && strings.EqualFold(rest[:4], `UNC\`) {
			return "", unc(hostPath)
		}
		p = rest
	}
	if len(p) >= 2 && isSep(p[0]) && isSep(p[1]) {
		return "", unc(hostPath)
	}
	if !hasDriveRoot(p) {
		return "", notAbsolute(hostPath)
	}

	var parts []string
	for seg := range strings.FieldsFuncSeq(p[3:], func(r rune) bool { return r == '\\' || r == '/' }) {
		switch seg {
		case ".":
		case "..":
			if len(parts) > 0 {
				parts = parts[:len(parts)-1]
			}
		default:
			parts = append(parts, seg)
		}
	}

	return p[:2] + `\` + strings.Join(parts, `\`), nil
}

func hasDriveRoot(p string) bool {
	if len(p) < 3 || p[1] != ':' || !isSep(p[2]) {
		return false
	}
	c := p[0] | 0x20

	return c >= 'a' && c <= 'z'
}

func isSep(c byte) bool {
	return c == '\\' || c == '/'
}

func notAbsolute(hostPath string) error {
	return fmt.Errorf("bind source %q is not an absolute host path", hostPath)
}

func unc(hostPath string) error {
	return fmt.Errorf("bind source %q: UNC paths are not supported", hostPath)
}
