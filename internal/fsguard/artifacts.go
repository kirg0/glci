package fsguard

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// GitLab Runner's dialect; GlobInRepo is the include:local one
func ArtifactGlob(root, pattern string) ([]string, error) {
	rel, err := artifactRelative(pattern)
	if err != nil {
		return nil, err
	}
	absRoot, evalRoot, err := repoRoots(root, pattern)
	if err != nil {
		return nil, err
	}

	matches := []string{rel}
	if strings.ContainsAny(rel, "*?[{") {
		base, rest := doublestar.SplitPattern(rel)
		if !within(evalRoot, evalExisting(filepath.Join(absRoot, filepath.FromSlash(base)))) {
			return nil, reject(ReasonSymlinkEscapesRoot, pattern)
		}
		found, err := doublestar.Glob(os.DirFS(filepath.Join(absRoot, filepath.FromSlash(base))), rest, doublestar.WithNoFollow())
		if err != nil {
			return nil, &PathError{Reason: ReasonBadPattern, Path: pattern, Err: err}
		}
		matches = matches[:0]
		for _, m := range found {
			matches = append(matches, path.Join(base, m))
		}
	} else if !within(evalRoot, evalExisting(filepath.Dir(filepath.Join(absRoot, filepath.FromSlash(rel))))) {
		return nil, reject(ReasonSymlinkEscapesRoot, pattern)
	}

	seen := make(map[string]bool)
	for _, m := range matches {
		abs := filepath.Join(absRoot, filepath.FromSlash(m))
		if !within(evalRoot, evalExisting(filepath.Dir(abs))) {
			seen[m] = true

			continue
		}
		_ = filepath.Walk(abs, func(p string, _ fs.FileInfo, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			name, err := filepath.Rel(absRoot, p)
			if err != nil || name == "." {
				return nil
			}
			seen[filepath.ToSlash(name)] = true

			return nil
		})
	}

	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	slices.Sort(out)

	return out, nil
}

// A leading slash is the filesystem root here, not the repository's as in include:local
func artifactRelative(p string) (string, error) {
	if p == "" {
		return "", reject(ReasonEmpty, p)
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return "", reject(ReasonAbsolute, p)
	}
	if len(p) >= 2 && p[1] == ':' && isDriveLetter(p[0]) {
		return "", reject(ReasonDriveLetter, p)
	}
	if lexical := path.Clean(strings.ReplaceAll(p, `\`, "/")); lexical == ".." || strings.HasPrefix(lexical, "../") {
		return "", reject(ReasonEscapesRoot, p)
	}

	return path.Clean(p), nil
}

func ArtifactMatch(pattern, rel string) (bool, error) {
	if !doublestar.ValidatePattern(pattern) {
		return false, &PathError{Reason: ReasonBadPattern, Path: pattern, Err: doublestar.ErrBadPattern}
	}
	ok, err := doublestar.Match(pattern, rel)
	if err != nil {
		return false, &PathError{Reason: ReasonBadPattern, Path: pattern, Err: err}
	}

	return ok, nil
}
