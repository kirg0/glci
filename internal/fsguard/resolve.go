package fsguard

import (
	"errors"
	"path"
	"path/filepath"
	"strings"
)

func ResolveInRepo(root, p string) (string, error) {
	rel, err := repoRelative(p)
	if err != nil {
		return "", err
	}
	absRoot, evalRoot, err := repoRoots(root, p)
	if err != nil {
		return "", err
	}
	if err := checkTarget(evalRoot, rel, p); err != nil {
		return "", err
	}
	return filepath.Join(absRoot, filepath.FromSlash(rel)), nil
}

// A command-line path has a host meaning: a leading slash is the root of the filesystem or of the current drive,
// never the repository's as in YAML, so it is refused like a drive letter, ADR-0240 D1
func ResolveFlagPath(root, p string) (string, error) {
	if err := hostRooted(p); err != nil {
		return "", err
	}

	return ResolveInRepo(root, p)
}

func GlobFlagPath(root, pattern string) ([]string, error) {
	if err := hostRooted(pattern); err != nil {
		return nil, err
	}

	return globInRepo(root, pattern, true)
}

func hostRooted(p string) error {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return reject(ReasonAbsolute, p)
	}

	return nil
}

func repoRelative(p string) (string, error) {
	if p == "" {
		return "", reject(ReasonEmpty, p)
	}

	s := strings.ReplaceAll(p, `\`, "/")

	if len(s) >= 2 && s[1] == ':' && isDriveLetter(s[0]) {
		return "", reject(ReasonDriveLetter, p)
	}

	if strings.HasPrefix(s, "//") {
		return "", reject(ReasonAbsolute, p)
	}

	s = strings.TrimPrefix(s, "/")
	if s == "" {
		return ".", nil
	}

	clean := path.Clean(s)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", reject(ReasonEscapesRoot, p)
	}
	return clean, nil
}

func repoRoots(root, p string) (abs, eval string, err error) {
	if root == "" {
		return "", "", &PathError{
			Reason: ReasonUnusableRoot,
			Path:   p,
			Err:    errors.New("repository root is empty"),
		}
	}
	abs, err = filepath.Abs(root)
	if err != nil {
		return "", "", &PathError{Reason: ReasonUnusableRoot, Path: p, Err: err}
	}
	return abs, evalExisting(abs), nil
}

func checkTarget(evalRoot, rel, p string) error {
	target := filepath.Join(evalRoot, filepath.FromSlash(rel))
	if !within(evalRoot, evalExisting(target)) {
		return reject(ReasonSymlinkEscapesRoot, p)
	}
	return nil
}

// The race to the caller's open is not closed here: ADR-0069
func evalExisting(p string) string {
	cur := filepath.Clean(p)
	rest := ""
	for {
		// Any error steps up, not only ENOENT: ENOTDIR and ELOOP leave the target unknown as well
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Join(cur, rest)
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// Rel, not HasPrefix: "/repo-evil" is not under "/repo", and Windows compares without case
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isDriveLetter(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}
