package rules

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/model"
)

const ExistsMaxPatternComparisons = 50_000

type Tree interface {
	Files(rev string, topLevel bool) ([]string, error)
}

type ExistsMatch uint8

const (
	ExistsMatchNone ExistsMatch = iota
	ExistsMatchExact
	ExistsMatchExtension
	ExistsMatchPattern
	ExistsMatchLimit
	ExistsMatchUnseen
)

func (m ExistsMatch) String() string {
	switch m {
	case ExistsMatchNone:
		return "none"
	case ExistsMatchExact:
		return "exact"
	case ExistsMatchExtension:
		return "extension"
	case ExistsMatchPattern:
		return "pattern"
	case ExistsMatchLimit:
		return "limit"
	case ExistsMatchUnseen:
		return "unseen"
	default:
		return "unknown"
	}
}

type ExistsDecision struct {
	Satisfied   bool
	Match       ExistsMatch
	TopLevel    bool
	Pattern     string
	Path        string
	Comparisons int
	Reason      string
}

type Exists struct {
	tree  Tree
	rev   string
	lists [2]*fileList
}

type fileList struct {
	paths []string
	err   error
}

func NewExists(tree Tree, rev string) *Exists {
	return &Exists{tree: tree, rev: rev}
}

func (e *Exists) Eval(clause model.Exists, expand Expander) ExistsDecision {
	if len(clause.Paths) == 0 {
		return ExistsDecision{}
	}
	if clause.Project != "" {
		return ExistsDecision{
			Satisfied: true,
			Match:     ExistsMatchUnseen,
			Reason:    "exists is true: the files of project " + strconv.Quote(clause.Project) + " are not visible locally",
		}
	}
	if expand == nil {
		expand = func(s string) string { return s }
	}
	globs := make([]string, len(clause.Paths))
	topLevel := true
	for i, p := range clause.Paths {
		globs[i] = expand(p)
		if strings.Contains(globs[i], "/") || strings.Contains(globs[i], "**") {
			topLevel = false
		}
	}

	d := ExistsDecision{TopLevel: topLevel}
	list := e.files(topLevel)
	if list.err != nil {
		d.Satisfied, d.Match = true, ExistsMatchUnseen
		d.Reason = "exists is true: the files of " + e.what() + " were not listed: " + list.err.Error()
		return d
	}
	paths := list.paths

	var exact, extension, exts, pattern []string
	for _, g := range globs {
		switch {
		case exactGlob(g):
			exact = append(exact, g)
		default:
			if ext, ok := extensionGlob(g); ok {
				extension = append(extension, g)
				exts = append(exts, ext)
			} else {
				pattern = append(pattern, g)
			}
		}
	}

	for _, g := range exact {
		if path, ok := exactMatch(paths, g); ok {
			d.Satisfied, d.Match, d.Pattern, d.Path = true, ExistsMatchExact, g, path
			return d
		}
	}
	for _, path := range paths {
		for i, ext := range exts {
			if strings.HasSuffix(path, ext) {
				d.Satisfied, d.Match, d.Pattern, d.Path = true, ExistsMatchExtension, extension[i], path
				return d
			}
		}
	}

	d.Comparisons = len(paths) * len(pattern)
	if d.Comparisons > ExistsMaxPatternComparisons {
		d.Satisfied, d.Match = true, ExistsMatchLimit
		d.Reason = fmt.Sprintf("exists is true without matching: %d files times %d patterns is over GitLab's limit of %d comparisons",
			len(paths), len(pattern), ExistsMaxPatternComparisons)
		return d
	}
	for _, g := range pattern {
		for _, path := range paths {
			if Fnmatch(g, path) {
				d.Satisfied, d.Match, d.Pattern, d.Path = true, ExistsMatchPattern, g, path
				return d
			}
		}
	}
	return d
}

func (e *Exists) files(topLevel bool) *fileList {
	key := 0
	if topLevel {
		key = 1
	}
	if e.lists[key] == nil {
		list := &fileList{}
		if e.tree == nil {
			list.err = errNoTree{}
		} else {
			list.paths, list.err = e.tree.Files(e.rev, topLevel)
		}
		e.lists[key] = list
	}
	return e.lists[key]
}

func (e *Exists) what() string {
	if e.rev == "" {
		return "the commit"
	}
	return "commit " + strconv.Quote(e.rev)
}

type errNoTree struct{}

func (errNoTree) Error() string { return "git is not asked" }

func exactGlob(g string) bool {
	return !strings.ContainsAny(g, "*?[{")
}

func extensionGlob(g string) (string, bool) {
	rest, ok := strings.CutPrefix(g, "**/*")
	if !ok || !strings.HasPrefix(rest, ".") || strings.Contains(rest, "/") || !exactGlob(rest) {
		return "", false
	}
	return rest, true
}

func exactMatch(paths []string, glob string) (string, bool) {
	if strings.HasSuffix(glob, "/") {
		return bsearch(paths, func(p string) (int, bool) { return 0, strings.HasPrefix(p, glob) }, false)
	}
	return bsearch(paths, func(p string) (int, bool) { return strings.Compare(glob, p), false }, true)
}

func bsearch(a []string, block func(string) (int, bool), number bool) (string, bool) {
	low, high := 0, len(a)
	satisfied := false
	for low < high {
		mid := low + (high-low)/2
		v, b := block(a[mid])
		var smaller bool
		switch {
		case number && v == 0:
			return a[mid], true
		case number:
			smaller = v < 0
		case b:
			satisfied, smaller = true, true
		default:
			smaller = false
		}
		if smaller {
			high = mid
		} else {
			low = mid + 1
		}
	}
	if !satisfied {
		return "", false
	}
	return a[low], true
}
