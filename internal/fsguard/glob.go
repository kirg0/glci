package fsguard

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// GitLab matches an include:local pattern as written: a/**/../*.yml finds no file, where the cleaned a/*.yml would
func GlobInRepo(root, pattern string) ([]string, error) {
	return globInRepo(root, pattern, false)
}

func globInRepo(root, pattern string, clean bool) ([]string, error) {
	rel, err := repoRelative(pattern)
	if err != nil {
		return nil, err
	}
	if !clean {
		rel = strings.TrimPrefix(strings.ReplaceAll(pattern, `\`, "/"), "/")
	}
	re, err := gitlabGlobRegexp(rel)
	if err != nil {
		return nil, &PathError{Reason: ReasonBadPattern, Path: pattern, Err: err}
	}

	absRoot, evalRoot, err := repoRoots(root, pattern)
	if err != nil {
		return nil, err
	}

	var out []string
	_ = fs.WalkDir(os.DirFS(evalRoot), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			// An unreadable directory drops its matches, not the expansion, as in filepath.Glob
			return nil
		}
		if entry.IsDir() || !re.MatchString(name) {
			return nil
		}
		abs, resErr := ResolveInRepo(root, name)
		if resErr != nil {
			return nil
		}
		// A backslash in a file name does not survive ResolveInRepo: unreachable by design, SPEC §24.6
		if abs != filepath.Join(absRoot, filepath.FromSlash(name)) {
			return nil
		}
		out = append(out, abs)

		return nil
	})

	slices.Sort(out)

	return out, nil
}

func gitlabGlobRegexp(rel string) (*regexp.Regexp, error) {
	escaped := regexp.QuoteMeta(rel)
	escaped = strings.ReplaceAll(escaped, `\*\*/`, `(.*?/)?`)
	escaped = strings.ReplaceAll(escaped, `\*\*`, `.*?`)
	escaped = strings.ReplaceAll(escaped, `\*`, `([^/])*?`)

	return regexp.Compile("^" + escaped + "$")
}

// The -f pattern outside --as-template: a path from the command line is trusted, so matches may leave the repository,
// SPEC §4.2. A symlink to a file matches, a symlinked directory is not descended into. The syntax is GlobInRepo's
func GlobAnywhere(pattern string) ([]string, error) {
	slash := filepath.ToSlash(filepath.Clean(pattern))
	prefix := slash
	if star := strings.Index(slash, "*"); star >= 0 {
		prefix = slash[:star]
	}
	cut := strings.LastIndex(prefix, "/")
	base, rest := path.Clean(slash[:cut+1]), slash[cut+1:]
	if strings.HasSuffix(base, ":") {
		base += "/"
	}
	re, err := gitlabGlobRegexp(rest)
	if err != nil {
		return nil, &PathError{Reason: ReasonBadPattern, Path: pattern, Err: err}
	}
	depth := -1
	if !strings.Contains(rest, "**") {
		depth = strings.Count(rest, "/")
	}

	var out []string
	_ = fs.WalkDir(os.DirFS(base), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if name != "." && depth >= 0 && strings.Count(name, "/") >= depth {
				return fs.SkipDir
			}

			return nil
		}
		if !re.MatchString(name) {
			return nil
		}
		abs := filepath.Join(filepath.FromSlash(base), filepath.FromSlash(name))
		if info, err := os.Stat(abs); err != nil || info.IsDir() {
			return nil
		}
		out = append(out, abs)

		return nil
	})

	slices.Sort(out)

	return out, nil
}
