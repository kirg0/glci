package rules_test

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/yamlutil"
)

const existsCasesFile = "../../testdata/rules/exists.yaml"

const existsRev = "0123456789abcdef0123456789abcdef01234567"

var existsMatches = map[string]rules.ExistsMatch{
	"none":      rules.ExistsMatchNone,
	"exact":     rules.ExistsMatchExact,
	"extension": rules.ExistsMatchExtension,
	"pattern":   rules.ExistsMatchPattern,
	"limit":     rules.ExistsMatchLimit,
	"unseen":    rules.ExistsMatchUnseen,
}

type existsTable struct {
	Cases []existsRow `yaml:"cases"`
}

type existsRow struct {
	Name       string            `yaml:"name"`
	Top        *[]string         `yaml:"top"`
	All        *[]string         `yaml:"all"`
	TreeError  string            `yaml:"tree_error"`
	NoTree     bool              `yaml:"no_tree"`
	Vars       map[string]string `yaml:"vars"`
	Clause     existsClauseRow   `yaml:"clause"`
	Want       existsWantRow     `yaml:"want"`
	Source     string            `yaml:"source"`
	OracleOpen string            `yaml:"oracle_open"`
}

type existsClauseRow struct {
	Paths   []string `yaml:"paths"`
	Project string   `yaml:"project"`
	Ref     string   `yaml:"ref"`
}

type existsWantRow struct {
	Satisfied *bool     `yaml:"satisfied"`
	Match     string    `yaml:"match"`
	TopLevel  *bool     `yaml:"top_level"`
	Pattern   string    `yaml:"pattern"`
	Path      string    `yaml:"path"`
	ReasonHas []string  `yaml:"reason_has"`
	Asked     *[]string `yaml:"asked"`
}

func loadExistsTable(tb testing.TB) existsTable {
	tb.Helper()

	src, err := os.ReadFile(existsCasesFile)
	if err != nil {
		tb.Fatalf("read %s: %v", existsCasesFile, err)
	}
	var table existsTable
	dec, err := yamlutil.Decode(existsCasesFile, src, &table)
	if err != nil {
		tb.Fatalf("decode %s: %v", existsCasesFile, err)
	}
	for _, u := range dec.Unknown {
		tb.Errorf("%s: %s", existsCasesFile, u.Msg)
	}
	if len(table.Cases) == 0 {
		tb.Fatalf("%s holds no cases", existsCasesFile)
	}

	seen := make(map[string]bool, len(table.Cases))
	for _, row := range table.Cases {
		if row.Name == "" {
			tb.Fatalf("%s: a row has no name", existsCasesFile)
		}
		if seen[row.Name] {
			tb.Fatalf("%s: row %q is named twice; subtests would shadow each other", existsCasesFile, row.Name)
		}
		seen[row.Name] = true

		if row.Source == "" {
			tb.Fatalf("%s: row %q names no source; an expectation nobody can trace back is a guess", existsCasesFile, row.Name)
		}
		if row.Want.Satisfied == nil {
			tb.Fatalf("%s: row %q states no satisfied", existsCasesFile, row.Name)
		}
		m, ok := existsMatches[row.Want.Match]
		if !ok {
			tb.Fatalf("%s: row %q has match %q", existsCasesFile, row.Name, row.Want.Match)
		}
		if m == rules.ExistsMatchLimit {
			tb.Fatalf("%s: row %q expects the limit; it is TestExistsComparisonLimit's, lists that long do not belong in a table", existsCasesFile, row.Name)
		}
		if (m == rules.ExistsMatchNone) == *row.Want.Satisfied {
			tb.Fatalf("%s: row %q: satisfied %v with match %s cannot both hold", existsCasesFile, row.Name, *row.Want.Satisfied, row.Want.Match)
		}
		for _, list := range []*[]string{row.Top, row.All} {
			if list != nil && !slices.IsSorted(*list) {
				tb.Fatalf("%s: row %q states a list out of git's order: %q", existsCasesFile, row.Name, *list)
			}
		}
		if row.Want.Asked != nil {
			for _, a := range *row.Want.Asked {
				if a != "top" && a != "all" {
					tb.Fatalf("%s: row %q: asked holds %q; want top or all", existsCasesFile, row.Name, a)
				}
			}
		}
	}

	return table
}

type fakeTree struct {
	t   *testing.T
	rev string
	top *[]string
	all *[]string
	err error

	mu    sync.Mutex
	asked []string
}

func (f *fakeTree) Files(rev string, topLevel bool) ([]string, error) {
	name := "all"
	list := f.all
	if topLevel {
		name, list = "top", f.top
	}
	f.mu.Lock()
	f.asked = append(f.asked, name)
	f.mu.Unlock()

	if rev != f.rev {
		f.t.Errorf("Files asked about %q, want the rev the Exists was built with, %q", rev, f.rev)
	}
	if f.err != nil {
		return nil, f.err
	}
	if list == nil {
		f.t.Fatalf("the clause asked Files(%q, %v), which the script does not state", rev, topLevel)
	}
	return slices.Clone(*list), nil
}

func (f *fakeTree) questions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.asked)
}

func (f *fakeTree) tally() map[string]int {
	out := make(map[string]int)
	for _, q := range f.questions() {
		out[q]++
	}
	return out
}

func TestExists(t *testing.T) {
	t.Parallel()

	table := loadExistsTable(t)
	for _, row := range table.Cases {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			tree := &fakeTree{t: t, rev: existsRev, top: row.Top, all: row.All}
			if row.TreeError != "" {
				tree.err = errors.New(row.TreeError)
			}
			var e *rules.Exists
			if row.NoTree {
				e = rules.NewExists(nil, existsRev)
			} else {
				e = rules.NewExists(tree, existsRev)
			}
			clause := model.Exists{Paths: row.Clause.Paths, Project: row.Clause.Project, Ref: row.Clause.Ref}

			got := e.Eval(clause, patternExpander(t, row.Vars))
			checkExistsDecision(t, row.Want, got)
			if row.Want.Asked != nil {
				if diff := cmp.Diff(*row.Want.Asked, tree.questions(), cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("lists asked (-want +got):\n%s", diff)
				}
			}
		})
	}
}

func checkExistsDecision(t *testing.T, want existsWantRow, got rules.ExistsDecision) {
	t.Helper()

	if got.Satisfied != *want.Satisfied {
		t.Errorf("Satisfied = %v, want %v (match %s, pattern %q, path %q, reason %q)",
			got.Satisfied, *want.Satisfied, got.Match, got.Pattern, got.Path, got.Reason)
	}
	if m := existsMatches[want.Match]; got.Match != m {
		t.Errorf("Match = %s, want %s (reason %q)", got.Match, m, got.Reason)
	}
	if want.TopLevel != nil && got.TopLevel != *want.TopLevel {
		t.Errorf("TopLevel = %v, want %v", got.TopLevel, *want.TopLevel)
	}
	if want.Pattern != "" && got.Pattern != want.Pattern {
		t.Errorf("Pattern = %q, want %q", got.Pattern, want.Pattern)
	}
	if want.Path != "" && got.Path != want.Path {
		t.Errorf("Path = %q, want %q", got.Path, want.Path)
	}
	if !got.Satisfied && (got.Pattern != "" || got.Path != "") {
		t.Errorf("the clause is false, yet Pattern = %q, Path = %q", got.Pattern, got.Path)
	}
	if (got.Match == rules.ExistsMatchUnseen || got.Match == rules.ExistsMatchLimit) && got.Reason == "" {
		t.Errorf("exists is true by %s and the reason is empty; the Rules tab would show a match that never happened", got.Match)
	}
	for _, sub := range want.ReasonHas {
		if !strings.Contains(got.Reason, sub) {
			t.Errorf("Reason %q does not name %q", got.Reason, sub)
		}
	}
}

func TestExistsMatchNames(t *testing.T) {
	t.Parallel()

	for name, m := range existsMatches {
		if got := m.String(); got != name {
			t.Errorf("ExistsMatch(%d).String() = %q, want %q", uint8(m), got, name)
		}
	}
}

func TestExistsAsksEachListOnce(t *testing.T) {
	t.Parallel()

	clauses := []model.Exists{
		{Paths: []string{"README.md"}},
		{Paths: []string{"*.go"}},
		{Paths: []string{"src/a.go"}},
		{Paths: []string{"**/*.go"}},
		{Paths: []string{"src/*.go", "README.md"}},
		{Paths: []string{"none.md"}},
		{Paths: []string{"$F"}},
		{Paths: []string{"x"}, Project: "group/other"},
		{Paths: []string{}},
	}

	t.Run("answers", func(t *testing.T) {
		t.Parallel()

		top := []string{"README.md", "main.go"}
		all := []string{"README.md", "main.go", "src/a.go"}
		tree := &fakeTree{t: t, rev: existsRev, top: &top, all: &all}
		for pipeline := 1; pipeline <= 2; pipeline++ {
			e := rules.NewExists(tree, existsRev)
			for range 3 {
				for _, c := range clauses {
					e.Eval(c, patternExpander(t, map[string]string{"F": "main.go"}))
				}
			}
			want := map[string]int{"top": pipeline, "all": pipeline}
			if diff := cmp.Diff(want, tree.tally()); diff != "" {
				t.Errorf("after pipeline %d: lists asked (-want +got):\n%s", pipeline, diff)
			}
		}
		t.Logf("%d clauses x 3 per pipeline, 2 pipelines: %d lists asked", len(clauses), len(tree.questions()))
	})

	t.Run("failures", func(t *testing.T) {
		t.Parallel()

		tree := &fakeTree{t: t, rev: existsRev, err: errors.New("scripted: git could not be asked")}
		e := rules.NewExists(tree, existsRev)
		for range 3 {
			for i, c := range clauses {
				d := e.Eval(c, patternExpander(t, map[string]string{"F": "main.go"}))
				if len(c.Paths) != 0 && !d.Satisfied {
					t.Errorf("clause %d over a failing tree: Satisfied = false, want true (E10)", i)
				}
			}
		}
		if diff := cmp.Diff(map[string]int{"top": 1, "all": 1}, tree.tally()); diff != "" {
			t.Errorf("a failing tree: lists asked (-want +got):\n%s", diff)
		}
	})
}

func TestExistsPipelinesDoNotShareState(t *testing.T) {
	t.Parallel()

	for i := range 8 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()

			all := []string{fmt.Sprintf("p%d/a.go", i)}
			top := []string{fmt.Sprintf("p%d.go", i)}
			e := rules.NewExists(&fakeTree{t: t, rev: existsRev, top: &top, all: &all}, existsRev)
			for j := range 8 {
				for _, glob := range []string{fmt.Sprintf("p%d/a.go", j), fmt.Sprintf("p%d.go", j), fmt.Sprintf("p%d/*.go", j)} {
					d := e.Eval(model.Exists{Paths: []string{glob}}, patternExpander(t, nil))
					if d.Satisfied != (i == j) {
						t.Errorf("pipeline %d, glob %s: Satisfied = %v (match %s)", i, glob, d.Satisfied, d.Match)
					}
				}
			}
		})
	}
}

func TestExistsComparisonLimit(t *testing.T) {
	t.Parallel()

	if rules.ExistsMaxPatternComparisons != 50_000 {
		t.Fatalf("ExistsMaxPatternComparisons = %d, want MAX_PATTERN_COMPARISONS = 50_000 of exists.rb", rules.ExistsMaxPatternComparisons)
	}

	cases := []struct {
		name        string
		files       int
		globs       []string
		match       rules.ExistsMatch
		comparisons int
	}{
		{name: "at_the_limit_one_pattern", files: 50_000, globs: []string{"none/*.go"}, match: rules.ExistsMatchNone, comparisons: 50_000},
		{name: "over_the_limit_one_pattern", files: 50_001, globs: []string{"none/*.go"}, match: rules.ExistsMatchLimit, comparisons: 50_001},
		{name: "at_the_limit_two_patterns", files: 25_000, globs: []string{"none/*.go", "none/*.rb"}, match: rules.ExistsMatchNone, comparisons: 50_000},
		{name: "over_the_limit_two_patterns", files: 25_001, globs: []string{"none/*.go", "none/*.rb"}, match: rules.ExistsMatchLimit, comparisons: 50_002},
		{name: "over_the_limit_a_match_is_true_anyway", files: 50_001, globs: []string{"src/*.go"}, match: rules.ExistsMatchLimit, comparisons: 50_001},
		{name: "under_the_limit_a_match_is_found", files: 50_000, globs: []string{"src/f4999?.go"}, match: rules.ExistsMatchPattern, comparisons: 50_000},
		{
			name: "exact_globs_do_not_count", files: 50_000,
			globs: []string{"none/*.go", "none/a", "none/b", "none/c"}, match: rules.ExistsMatchNone, comparisons: 50_000,
		},
		{
			name: "extension_globs_do_not_count", files: 50_000,
			globs: []string{"none/*.go", "**/*.rb", "**/*.py"}, match: rules.ExistsMatchNone, comparisons: 50_000,
		},
		{
			name: "an_exact_match_decides_before_the_limit", files: 50_001,
			globs: []string{"none/*.go", "src/f12345.go"}, match: rules.ExistsMatchExact, comparisons: -1,
		},
		{
			name: "an_extension_match_decides_before_the_limit", files: 50_001,
			globs: []string{"none/*.go", "**/*.go"}, match: rules.ExistsMatchExtension, comparisons: -1,
		},
		{name: "no_pattern_globs_no_comparisons", files: 50_001, globs: []string{"none/a", "**/*.rb"}, match: rules.ExistsMatchNone, comparisons: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := make([]string, tc.files)
			for i := range files {
				files[i] = fmt.Sprintf("src/f%05d.go", i)
			}
			tree := &fakeTree{t: t, rev: existsRev, all: &files}
			d := rules.NewExists(tree, existsRev).Eval(model.Exists{Paths: tc.globs}, patternExpander(t, nil))

			if d.Match != tc.match || d.Satisfied != (tc.match != rules.ExistsMatchNone) {
				t.Errorf("%d files x %v: Satisfied = %v, Match = %s; want match %s (reason %q)",
					tc.files, tc.globs, d.Satisfied, d.Match, tc.match, d.Reason)
			}
			if tc.comparisons >= 0 && d.Comparisons != tc.comparisons {
				t.Errorf("%d files x %v: Comparisons = %d, want %d", tc.files, tc.globs, d.Comparisons, tc.comparisons)
			}
			if tc.match == rules.ExistsMatchLimit {
				if d.Reason == "" {
					t.Errorf("over the limit the reason is empty; the Rules tab would show a match that never happened")
				}
				if d.Pattern != "" || d.Path != "" {
					t.Errorf("over the limit nothing is matched, yet Pattern = %q, Path = %q", d.Pattern, d.Path)
				}
			}
			if diff := cmp.Diff([]string{"all"}, tree.questions()); diff != "" {
				t.Errorf("lists asked (-want +got):\n%s", diff)
			}
		})
	}
}

func TestExistsTableCoverage(t *testing.T) {
	t.Parallel()

	table := loadExistsTable(t)
	matches := make(map[string]int)
	trueN, open, dirHit, dirMiss := 0, 0, 0, 0
	for _, row := range table.Cases {
		matches[row.Want.Match]++
		if *row.Want.Satisfied {
			trueN++
		}
		if row.OracleOpen != "" {
			open++
		}
		if len(row.Clause.Paths) == 1 && strings.HasSuffix(row.Clause.Paths[0], "/") {
			if *row.Want.Satisfied {
				dirHit++
			} else {
				dirMiss++
			}
		}
	}
	names := make([]string, 0, len(existsMatches))
	for name, m := range existsMatches {
		names = append(names, name)
		if m != rules.ExistsMatchLimit && matches[name] == 0 {
			t.Errorf("no row of %s is decided by match %s", existsCasesFile, name)
		}
	}
	if dirHit == 0 || dirMiss == 0 {
		t.Errorf("%s: trailing-slash rows: %d found, %d missed; want both (E6)", existsCasesFile, dirHit, dirMiss)
	}
	slices.Sort(names)
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = fmt.Sprintf("%s %d", n, matches[n])
	}
	t.Logf("exists table: %d rows - %d true, %d false, %d oracle_open; by match: %s; trailing slash: %d found, %d missed",
		len(table.Cases), trueN, len(table.Cases)-trueN, open, strings.Join(parts, ", "), dirHit, dirMiss)
}
