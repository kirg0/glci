package fixtures

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/fsguard"
)

type Entry struct {
	Fixture    config.Fixture
	Key        string
	Pos        errs.Position
	ProfilePos errs.Position
	ProfileErr *errs.Error
}

type Undefined func(name string, pos errs.Position) (errs.Error, bool)

type Run struct {
	Path    string
	Fixture config.Fixture
}

// Diags in the order of the entries; Usage is set once any of them is not about the repository boundary
type Problems struct {
	Diags errs.List
	Usage bool
}

func (p *Problems) usage(e errs.Error) {
	p.Diags.Add(e)
	p.Usage = true
}

func FromFlag(patterns []string) []Entry {
	out := make([]Entry, 0, len(patterns))
	for _, p := range patterns {
		out = append(out, Entry{Fixture: config.Fixture{Path: p}})
	}

	return out
}

func FromConfig(list []config.Fixture, keys config.Keys, undefined Undefined) []Entry {
	out := make([]Entry, 0, len(list))
	for i, f := range list {
		key := fmt.Sprintf("template.fixtures[%d]", i)
		e := Entry{Fixture: f, Key: key, Pos: keys.Pos(key + ".path"), ProfilePos: keys.Pos(key + ".profile")}
		if f.Profile != "" {
			if bad, ok := undefined(f.Profile, e.ProfilePos); ok {
				e.ProfileErr = &bad
			}
		}
		out = append(out, e)
	}

	return out
}

// A path matched by several entries runs once, under the last of them
func Expand(root string, entries []Entry) ([]Run, Problems) {
	var problems Problems
	winner := make(map[string]config.Fixture)
	for _, e := range entries {
		if e.ProfileErr != nil {
			problems.usage(*e.ProfileErr)

			continue
		}
		matches, err := matchesOf(root, e.Fixture.Path, e.Key == "")
		if err != nil {
			msg := e.name() + " " + err.Error()
			var pathErr *fsguard.PathError
			if !errors.As(err, &pathErr) {
				msg = fmt.Sprintf("%s %q: %v", e.name(), e.Fixture.Path, err)
			}
			if e.Key == "" && escapes(err) {
				problems.Diags.Add(errs.New("", e.Pos, msg))
			} else {
				problems.usage(errs.New("", e.Pos, msg))
			}

			continue
		}
		if len(matches) == 0 {
			problems.usage(errs.New("", e.Pos, fmt.Sprintf("%s %q matches no file", e.name(), e.Fixture.Path)))

			continue
		}
		for _, abs := range matches {
			rel, err := filepath.Rel(root, abs)
			if err != nil {
				problems.usage(errs.New("", e.Pos, fmt.Sprintf("%s %q: %v", e.name(), e.Fixture.Path, err)))

				continue
			}
			fx := e.Fixture
			fx.Path = filepath.ToSlash(rel)
			winner[fx.Path] = fx
		}
	}
	if !problems.Diags.IsEmpty() {
		return nil, problems
	}

	runs := make([]Run, 0, len(winner))
	for _, path := range slices.Sorted(maps.Keys(winner)) {
		runs = append(runs, Run{Path: path, Fixture: winner[path]})
	}

	return runs, problems
}

// A glob drops a match that leaves the repository; a literal path is the user's own choice, so leaving is an error
func matchesOf(root, pattern string, flag bool) ([]string, error) {
	resolveIn, globIn := fsguard.ResolveInRepo, fsguard.GlobInRepo
	if flag {
		resolveIn, globIn = fsguard.ResolveFlagPath, fsguard.GlobFlagPath
	}
	if !strings.Contains(pattern, "*") {
		if _, err := resolveIn(root, pattern); err != nil {
			return nil, err
		}
	}

	return globIn(root, pattern)
}

func (e Entry) name() string {
	if e.Key == "" {
		return "--fixtures"
	}

	return e.Key + ".path"
}

func escapes(err error) bool {
	var pathErr *fsguard.PathError
	if !errors.As(err, &pathErr) {
		return false
	}
	switch pathErr.Reason {
	case fsguard.ReasonEscapesRoot, fsguard.ReasonSymlinkEscapesRoot, fsguard.ReasonAbsolute, fsguard.ReasonDriveLetter:
		return true
	default:
		return false
	}
}

func (p *Problems) Append(q Problems) {
	p.Diags.Append(q.Diags)
	p.Usage = p.Usage || q.Usage
}

// The values of --file. Under --as-template the file is an include:local target and goes through the sandbox; otherwise
// it is trusted command-line input, SPEC §4.2. A literal is not required to exist: an unreadable file belongs to its section
func Files(root string, values []string, sandbox bool) ([]string, Problems) {
	var problems Problems
	var paths []string
	for _, v := range values {
		matches, err := fileMatches(root, v, sandbox)
		if err != nil {
			msg := fmt.Sprintf("--file %q: %v", v, err)
			var pathErr *fsguard.PathError
			if errors.As(err, &pathErr) {
				msg = fmt.Sprintf("--file %q: %s", v, pathErr.Reason)
			}
			if escapes(err) {
				problems.Diags.Add(errs.New("", errs.Position{}, msg))
			} else {
				problems.usage(errs.New("", errs.Position{}, msg))
			}

			continue
		}
		if len(matches) == 0 {
			problems.usage(errs.New("", errs.Position{}, fmt.Sprintf("--file %q matches no file", v)))

			continue
		}
		for _, abs := range matches {
			paths = append(paths, reportedPath(root, abs))
		}
	}
	if !problems.Diags.IsEmpty() {
		return nil, problems
	}
	slices.Sort(paths)

	return slices.Compact(paths), problems
}

func Disjoint(templates []string, runs []Run) Problems {
	var problems Problems
	for _, r := range runs {
		if slices.Contains(templates, r.Path) {
			problems.usage(errs.New("", errs.Position{}, fmt.Sprintf("%q is both a template (--file) and a fixture", r.Path)))
		}
	}

	return problems
}

func fileMatches(root, value string, sandbox bool) ([]string, error) {
	abs := value
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, value)
	}
	glob := strings.Contains(value, "*")
	if !sandbox {
		if !glob {
			return []string{abs}, nil
		}

		return fsguard.GlobAnywhere(abs)
	}

	rel := value
	if filepath.IsAbs(value) {
		rel = filepath.ToSlash(abs)
		if r, err := filepath.Rel(root, abs); err == nil {
			rel = filepath.ToSlash(r)
		}
	}
	if glob {
		return fsguard.GlobFlagPath(root, rel)
	}

	if _, err := fsguard.ResolveFlagPath(root, rel); err != nil {
		return nil, err
	}

	return []string{abs}, nil
}

// Relative to the root with "/"; a path outside the root stays absolute
func reportedPath(root, abs string) string {
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(abs)
	}

	return filepath.ToSlash(rel)
}
