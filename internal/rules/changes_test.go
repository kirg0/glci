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

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const changesCasesFile = "../../testdata/rules/changes.yaml"

const (
	compareToInvalid  = "rules:changes:compare_to is not a valid ref"
	compareToNullText = "rules:changes:compare_to is null"
)

const (
	scriptAbsent  = "!absent"
	scriptUnknown = "!unknown"
)

var changeSources = map[string]rules.ChangeSource{
	"none":       rules.ChangeSourceNone,
	"profile":    rules.ChangeSourceProfile,
	"flag":       rules.ChangeSourceFlag,
	"base_ref":   rules.ChangeSourceBaseRef,
	"merge_base": rules.ChangeSourceMergeBase,
	"parent":     rules.ChangeSourceParent,
	"compare_to": rules.ChangeSourceCompareTo,
}

type changesTable struct {
	Cases []changesRow `yaml:"cases"`
}

type changesRow struct {
	Name   string            `yaml:"name"`
	Base   changesBaseRow    `yaml:"base"`
	Repo   changesRepoRow    `yaml:"repo"`
	Vars   map[string]string `yaml:"vars"`
	Clause changesClauseRow  `yaml:"clause"`
	Want   changesWantRow    `yaml:"want"`
	Source string            `yaml:"source"`
}

type changesBaseRow struct {
	PipelineSource string    `yaml:"pipeline_source"`
	Tag            bool      `yaml:"tag"`
	Profile        *[]string `yaml:"profile"`
	Changed        []string  `yaml:"changed"`
	BaseRef        string    `yaml:"base_ref"`
	Head           string    `yaml:"head"`
	Default        string    `yaml:"default"`
	Clone          string    `yaml:"clone"`
	NoRepo         bool      `yaml:"no_repo"`
}

type changesRepoRow struct {
	Commits    map[string]string   `yaml:"commits"`
	MergeBases map[string]string   `yaml:"merge_bases"`
	Diffs      map[string][]string `yaml:"diffs"`
}

type changesClauseRow struct {
	Paths         []string `yaml:"paths"`
	CompareTo     *string  `yaml:"compare_to"`
	CompareToNull bool     `yaml:"compare_to_null"`
}

func (c changesClauseRow) clause() model.Changes {
	return model.Changes{Paths: c.Paths, CompareTo: c.CompareTo, CompareToNull: c.CompareToNull}
}

type changesWantRow struct {
	Satisfied *bool     `yaml:"satisfied"`
	Source    string    `yaml:"source"`
	Base      string    `yaml:"base"`
	Changed   *[]string `yaml:"changed"`
	Pattern   string    `yaml:"pattern"`
	Path      string    `yaml:"path"`
	Reason    string    `yaml:"reason"`
	ReasonHas []string  `yaml:"reason_has"`
	Asked     *[]string `yaml:"asked"`
	Error     string    `yaml:"error"`
}

func loadChangesTable(tb testing.TB) changesTable {
	tb.Helper()

	src, err := os.ReadFile(changesCasesFile)
	if err != nil {
		tb.Fatalf("read %s: %v", changesCasesFile, err)
	}
	var table changesTable
	dec, err := yamlutil.Decode(changesCasesFile, src, &table)
	if err != nil {
		tb.Fatalf("decode %s: %v", changesCasesFile, err)
	}
	for _, u := range dec.Unknown {
		tb.Errorf("%s: %s", changesCasesFile, u.Msg)
	}
	if len(table.Cases) == 0 {
		tb.Fatalf("%s holds no cases", changesCasesFile)
	}

	seen := make(map[string]bool, len(table.Cases))
	for _, row := range table.Cases {
		if row.Name == "" {
			tb.Fatalf("%s: a row has no name", changesCasesFile)
		}
		if seen[row.Name] {
			tb.Fatalf("%s: row %q is named twice; subtests would shadow each other", changesCasesFile, row.Name)
		}
		seen[row.Name] = true

		if row.Source == "" {
			tb.Fatalf("%s: row %q names no source; an expectation nobody can trace back is a guess", changesCasesFile, row.Name)
		}
		if (row.Want.Satisfied != nil) == (row.Want.Error != "") {
			tb.Fatalf("%s: row %q: want exactly one of satisfied and error", changesCasesFile, row.Name)
		}
		if row.Want.Error == "" {
			if _, ok := changeSources[row.Want.Source]; !ok {
				tb.Fatalf("%s: row %q has source %q", changesCasesFile, row.Name, row.Want.Source)
			}
		}
		switch row.Base.Clone {
		case "complete", "incomplete", "unknown":
		default:
			tb.Fatalf("%s: row %q has clone %q; want complete, incomplete or unknown", changesCasesFile, row.Name, row.Base.Clone)
		}
	}

	return table
}

type fakeRepo struct {
	t          *testing.T
	commits    map[string]string
	mergeBases map[string]string
	diffs      map[string][]string

	mu    sync.Mutex
	asked []string
}

func newFakeRepo(t *testing.T, row changesRepoRow) *fakeRepo {
	return &fakeRepo{t: t, commits: row.Commits, mergeBases: row.MergeBases, diffs: row.Diffs}
}

func (r *fakeRepo) note(q string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.asked = append(r.asked, q)
}

func (r *fakeRepo) Commit(ref string) gitctx.Value {
	r.note("commit " + ref)
	s, ok := r.commits[ref]
	if !ok {
		r.t.Fatalf("the chain asked Commit(%q), which the script does not state", ref)
	}
	return scripted(s)
}

func (r *fakeRepo) MergeBase(a, b string) gitctx.Value {
	key := a + " " + b
	r.note("merge-base " + key)
	s, ok := r.mergeBases[key]
	if !ok {
		r.t.Fatalf("the chain asked MergeBase(%q, %q), which the script does not state", a, b)
	}
	return scripted(s)
}

func (r *fakeRepo) Changed(base, head string, renames bool) ([]string, error) {
	key := base + " " + head
	question := "diff " + key
	if renames {
		question += " renames"
	}
	r.note(question)
	paths, ok := r.diffs[key]
	if !ok {
		r.t.Fatalf("the chain asked Changed(%q, %q), which the script does not state", base, head)
	}
	return slices.Clone(paths), nil
}

func (r *fakeRepo) questions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.asked)
}

func (r *fakeRepo) tally() map[string]int {
	out := make(map[string]int)
	for _, q := range r.questions() {
		out[q]++
	}
	return out
}

func scripted(s string) gitctx.Value {
	switch s {
	case scriptAbsent:
		return gitctx.Absent("scripted: git says there is none")
	case scriptUnknown:
		return gitctx.Unknown("scripted: git could not be asked")
	default:
		return gitctx.Present(s)
	}
}

func contextOf(b changesBaseRow) gitctx.Context {
	ctx := gitctx.Context{
		HeadSHA:     gitctx.Unknown("scripted: HEAD could not be read"),
		DefaultName: gitctx.Unknown("scripted: no source names the default branch"),
	}
	if b.Head != "" {
		ctx.HeadSHA = gitctx.Present(b.Head)
	}
	if b.Default != "" {
		ctx.DefaultName = gitctx.Present(b.Default)
	}
	switch b.Clone {
	case "complete":
		ctx.Shallow.Incomplete = gitctx.FlagNo
	case "incomplete":
		ctx.Shallow.Incomplete = gitctx.FlagYes
		ctx.Shallow.Signs = []gitctx.ShallowSign{gitctx.ShallowDepth}
	default:
		ctx.Shallow.Incomplete = gitctx.FlagUnknown
	}
	return ctx
}

func patternExpander(t *testing.T, vs map[string]string) rules.Expander {
	lookup := func(name string) (string, bool) {
		v, ok := vs[name]
		return v, ok
	}
	return func(s string) string {
		out, _, list := vars.Expand(s, vars.SidePattern, lookup, vars.Options{})
		if list.Len() != 0 {
			t.Errorf("expanding %q: %v", s, list)
		}
		return out
	}
}

func TestChanges(t *testing.T) {
	t.Parallel()

	table := loadChangesTable(t)
	for _, row := range table.Cases {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			base := rules.Base{
				Source:  row.Base.PipelineSource,
				Tag:     row.Base.Tag,
				Changed: row.Base.Changed,
				BaseRef: row.Base.BaseRef,
				Git:     contextOf(row.Base),
			}
			if row.Base.Profile != nil {
				base.Profile = *row.Base.Profile
				if base.Profile == nil {
					base.Profile = []string{}
				}
			}
			repo := newFakeRepo(t, row.Repo)
			if !row.Base.NoRepo {
				base.Repo = repo
			}
			expand := patternExpander(t, row.Vars)

			got, err := rules.NewChanges(base).Eval(row.Clause.clause(), expand)
			if row.Want.Asked != nil {
				if diff := cmp.Diff(*row.Want.Asked, repo.questions(), cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("git questions (-want +got):\n%s", diff)
				}
			}
			if row.Want.Error != "" {
				checkCompareToError(t, row, expand, err)
				return
			}
			if err != nil {
				t.Fatalf("Eval: unexpected error %v (asked: %v)", err, repo.questions())
			}
			checkDecision(t, row.Want, got)
			if row.Base.NoRepo {
				if q := repo.questions(); len(q) != 0 {
					t.Errorf("git was asked %v with no Repo wired", q)
				}
			}
		})
	}
}

func checkCompareToError(t *testing.T, row changesRow, expand rules.Expander, err error) {
	t.Helper()

	if err == nil {
		t.Fatalf("Eval: no error, want %q", row.Want.Error)
	}
	var cte *rules.CompareToError
	if !errors.As(err, &cte) {
		t.Fatalf("Eval: error %T %v, want a *rules.CompareToError", err, err)
	}
	if err.Error() != row.Want.Error {
		t.Errorf("Eval: error text %q, want GitLab's %q verbatim", err.Error(), row.Want.Error)
	}
	var want string
	if row.Clause.CompareTo != nil && !row.Clause.CompareToNull {
		want = expand(*row.Clause.CompareTo)
	}
	if cte.Ref != want {
		t.Errorf("CompareToError.Ref = %q, want the expanded compare_to %q", cte.Ref, want)
	}
	if cte.Null != row.Clause.CompareToNull {
		t.Errorf("CompareToError.Null = %v, want %v", cte.Null, row.Clause.CompareToNull)
	}
}

func checkDecision(t *testing.T, want changesWantRow, got rules.ChangesDecision) {
	t.Helper()

	if got.Satisfied != *want.Satisfied {
		t.Errorf("Satisfied = %v, want %v (source %s, reason %q)", got.Satisfied, *want.Satisfied, got.Source, got.Reason)
	}
	if s := changeSources[want.Source]; got.Source != s {
		t.Errorf("Source = %s, want %s (reason %q)", got.Source, s, got.Reason)
	}
	if want.Base != "" && got.Base != want.Base {
		t.Errorf("Base = %q, want %q", got.Base, want.Base)
	}
	if want.Changed != nil {
		if diff := cmp.Diff(*want.Changed, got.Changed); diff != "" {
			t.Errorf("Changed (-want +got):\n%s", diff)
		}
	}
	if want.Pattern != "" && got.Pattern != want.Pattern {
		t.Errorf("Pattern = %q, want %q", got.Pattern, want.Pattern)
	}
	if want.Path != "" && got.Path != want.Path {
		t.Errorf("Path = %q, want %q", got.Path, want.Path)
	}
	if got.Source == rules.ChangeSourceNone && got.Reason == "" {
		t.Errorf("changes is true for want of a base, and the reason is empty; the Rules tab would show an empty diff")
	}
	if want.Reason != "" && got.Reason != want.Reason {
		t.Errorf("Reason = %q, want %q verbatim", got.Reason, want.Reason)
	}
	for _, sub := range want.ReasonHas {
		if !strings.Contains(got.Reason, sub) {
			t.Errorf("Reason %q does not name %q", got.Reason, sub)
		}
	}
}

func TestChangesAsksGitOncePerProfile(t *testing.T) {
	t.Parallel()

	script := changesRepoRow{
		Commits: map[string]string{"refs/remotes/origin/main": "M", "v1": "T1", "v2": "T2"},
		MergeBases: map[string]string{
			"M H": "B", "T1 H": "B1", "T2 H": "B2",
		},
		Diffs: map[string][]string{
			"B H": {"src/a.go"}, "B1 H": {"docs/a.md"}, "B2 H": {"src/b.go"},
		},
	}
	base := rules.Base{Git: contextOf(changesBaseRow{Head: "H", Default: "main", Clone: "complete"})}
	clauses := []model.Changes{
		{Paths: []string{"src/*.go"}},
		{Paths: []string{"docs/*"}},
		{Paths: []string{"**/*"}},
		{Paths: []string{"src/*.go"}, CompareTo: new("v1")},
		{Paths: []string{"docs/*"}, CompareTo: new("v1")},
		{Paths: []string{"docs/*"}, CompareTo: new("$T")},
		{Paths: []string{"src/*.go"}, CompareTo: new("v2")},
		{Paths: []string{"src/*.go"}},
	}
	wantOnce := map[string]int{
		"commit refs/remotes/origin/main": 1, "merge-base M H": 1, "diff B H": 1,
		"commit v1": 1, "merge-base T1 H": 1, "diff B1 H renames": 1,
		"commit v2": 1, "merge-base T2 H": 1, "diff B2 H renames": 1,
	}

	repo := newFakeRepo(t, script)
	expand := patternExpander(t, map[string]string{"T": "v1"})
	for profile := 1; profile <= 2; profile++ {
		b := base
		b.Repo = repo
		c := rules.NewChanges(b)
		for i, clause := range clauses {
			if _, err := c.Eval(clause, expand); err != nil {
				t.Fatalf("profile %d, clause %d: %v", profile, i, err)
			}
		}

		want := make(map[string]int, len(wantOnce))
		for q, n := range wantOnce {
			want[q] = n * profile
		}
		if diff := cmp.Diff(want, repo.tally()); diff != "" {
			t.Errorf("after profile %d: git questions (-want +got):\n%s", profile, diff)
		}
	}
	t.Logf("%d clauses per profile, 2 profiles: %d git questions, %d per profile", len(clauses), len(repo.questions()), len(repo.questions())/2)
}

func TestChangesProfilesDoNotShareState(t *testing.T) {
	t.Parallel()

	for i := range 8 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()

			changed := fmt.Sprintf("p%d/a.go", i)
			repo := newFakeRepo(t, changesRepoRow{
				Commits:    map[string]string{"refs/remotes/origin/main": "M"},
				MergeBases: map[string]string{"M H": "B"},
				Diffs:      map[string][]string{"B H": {changed}},
			})
			c := rules.NewChanges(rules.Base{
				Git:  contextOf(changesBaseRow{Head: "H", Default: "main", Clone: "complete"}),
				Repo: repo,
			})
			for j := range 8 {
				glob := fmt.Sprintf("p%d/*.go", j)
				d, err := c.Eval(model.Changes{Paths: []string{glob}}, nil)
				if err != nil {
					t.Fatal(err)
				}
				if d.Satisfied != (i == j) {
					t.Errorf("profile %d, pattern %s: Satisfied = %v", i, glob, d.Satisfied)
				}
			}
		})
	}
}

func TestChangesComparisonLimit(t *testing.T) {
	t.Parallel()

	if rules.MaxPatternComparisons != 50_000 {
		t.Fatalf("MaxPatternComparisons = %d, want CHANGES_MAX_PATTERN_COMPARISONS = 50_000 of changes.rb", rules.MaxPatternComparisons)
	}

	cases := []struct {
		name    string
		paths   int
		globs   []string
		vars    map[string]string
		want    bool
		limited bool
	}{
		{name: "at_the_limit_one_pattern", paths: 50_000, globs: []string{"none/*.go"}, want: false},
		{name: "over_the_limit_one_pattern", paths: 50_001, globs: []string{"none/*.go"}, want: true, limited: true},
		{name: "at_the_limit_two_patterns", paths: 25_000, globs: []string{"none/*.go", "none/*.rb"}, want: false},
		{name: "over_the_limit_two_patterns", paths: 25_001, globs: []string{"none/*.go", "none/*.rb"}, want: true, limited: true},
		{name: "literal_patterns_count_too", paths: 25_001, globs: []string{"none/a.go", "none/b.go"}, want: true, limited: true},
		{name: "a_repeated_pattern_counts_once", paths: 50_000, globs: []string{"none/*.go", "none/*.go"}, want: false},
		{
			name: "patterns_equal_after_expansion_count_once", paths: 50_000,
			globs: []string{"$DIR/*.go", "none/*.go"}, vars: map[string]string{"DIR": "none"}, want: false,
		},
		{name: "over_the_limit_a_match_is_true_anyway", paths: 50_001, globs: []string{"src/*.go"}, want: true, limited: true},
		{name: "under_the_limit_a_match_is_found", paths: 50_000, globs: []string{"src/f49999.go"}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			profile := make([]string, tc.paths)
			for i := range profile {
				profile[i] = fmt.Sprintf("src/f%05d.go", i)
			}
			c := rules.NewChanges(rules.Base{
				Profile: profile,
				Git:     contextOf(changesBaseRow{Head: "H", Clone: "complete"}),
			})
			d, err := c.Eval(model.Changes{Paths: tc.globs}, patternExpander(t, tc.vars))
			if err != nil {
				t.Fatalf("Eval: %v; the limit is not an error", err)
			}
			if d.Satisfied != tc.want {
				t.Errorf("%d paths x %v: Satisfied = %v, want %v (reason %q)", tc.paths, tc.globs, d.Satisfied, tc.want, d.Reason)
			}
			limit := strconv.Itoa(rules.MaxPatternComparisons)
			if mentioned := strings.Contains(d.Reason, limit); mentioned != tc.limited {
				t.Errorf("%d paths x %v: reason %q mentions the limit %s: %v, want %v", tc.paths, tc.globs, d.Reason, limit, mentioned, tc.limited)
			}
			if tc.limited && d.Pattern != "" {
				t.Errorf("over the limit nothing is matched, yet Pattern = %q, Path = %q", d.Pattern, d.Path)
			}
		})
	}
}

type pipelineSource struct {
	source string
	diff   bool
}

func pipelineSources() []pipelineSource {
	withDiff := map[string]bool{
		"push":                        true,
		"merge_request_event":         true,
		"external_pull_request_event": true,
		"parent_pipeline":             true,
	}
	out := []pipelineSource{{source: "", diff: true}}
	for _, s := range vars.PipelineSources() {
		out = append(out, pipelineSource{source: s, diff: withDiff[s]})
	}

	return out
}

func TestChangesPipelineSources(t *testing.T) {
	t.Parallel()

	chain := changesRepoRow{
		Commits:    map[string]string{"refs/remotes/origin/main": "M"},
		MergeBases: map[string]string{"M H": "B"},
		Diffs:      map[string][]string{"B H": {"docs/a.md"}},
	}
	bases := []struct {
		name   string
		repo   changesRepoRow
		base   rules.Base
		source rules.ChangeSource
		asked  []string
	}{
		{
			name: "git_chain", repo: chain, source: rules.ChangeSourceMergeBase,
			asked: []string{"commit refs/remotes/origin/main", "merge-base M H", "diff B H"},
		},
		{name: "empty_profile_list", base: rules.Base{Profile: []string{}}, source: rules.ChangeSourceProfile},
		{name: "changed_flag", base: rules.Base{Changed: []string{"docs/a.md"}}, source: rules.ChangeSourceFlag},
	}
	clause := model.Changes{Paths: []string{"src/*.go"}}

	sources := pipelineSources()
	gated := 0
	for _, ps := range sources {
		if !ps.diff {
			gated++
		}
		name := ps.source
		if name == "" {
			name = "empty"
		}
		for _, b := range bases {
			t.Run(name+"/"+b.name, func(t *testing.T) {
				t.Parallel()

				repo := newFakeRepo(t, b.repo)
				base := b.base
				base.Source = ps.source
				base.Git = contextOf(changesBaseRow{Head: "H", Default: "main", Clone: "complete"})
				base.Repo = repo

				got, err := rules.NewChanges(base).Eval(clause, nil)
				if err != nil {
					t.Fatalf("Eval: unexpected error %v (asked: %v)", err, repo.questions())
				}
				wantSource, wantSatisfied, wantAsked := b.source, false, b.asked
				wantReason := ""
				if !ps.diff {
					wantSource, wantSatisfied, wantAsked = rules.ChangeSourceNone, true, nil
					wantReason = "changes is true: pipeline source " + strconv.Quote(ps.source) + " has no changed paths"
				}
				if got.Satisfied != wantSatisfied || got.Source != wantSource {
					t.Errorf("Eval = satisfied %v from %s, want %v from %s (reason %q)",
						got.Satisfied, got.Source, wantSatisfied, wantSource, got.Reason)
				}
				if wantReason != "" && got.Reason != wantReason {
					t.Errorf("Reason = %q, want %q verbatim", got.Reason, wantReason)
				}
				if diff := cmp.Diff(wantAsked, repo.questions(), cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("git questions (-want +got):\n%s", diff)
				}
			})
		}
	}
	t.Logf("pipeline sources: %d, %d without changed paths, %d on the chain; %d bases each",
		len(sources), gated, len(sources)-gated, len(bases))
}

func TestChangesTableCoverage(t *testing.T) {
	t.Parallel()

	table := loadChangesTable(t)
	sources := make(map[string]int)
	errorsN, trueN, falseN := 0, 0, 0
	for _, row := range table.Cases {
		switch {
		case row.Want.Error != "":
			errorsN++
			if row.Want.Error != compareToInvalid && row.Want.Error != compareToNullText {
				t.Errorf("row %q expects error %q; the errors of changes are GitLab's %q and glci's %q", row.Name, row.Want.Error, compareToInvalid, compareToNullText)
			}
		case *row.Want.Satisfied:
			trueN++
			sources[row.Want.Source]++
		default:
			falseN++
			sources[row.Want.Source]++
		}
	}
	names := make([]string, 0, len(changeSources))
	for name := range changeSources {
		names = append(names, name)
		if sources[name] == 0 {
			t.Errorf("no row of %s is decided by source %s", changesCasesFile, name)
		}
	}
	if errorsN == 0 {
		t.Errorf("no row of %s ends in %q", changesCasesFile, compareToInvalid)
	}
	slices.Sort(names)
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = fmt.Sprintf("%s %d", n, sources[n])
	}
	t.Logf("changes table: %d rows - %d true, %d false, %d compare_to errors; by source: %s",
		len(table.Cases), trueN, falseN, errorsN, strings.Join(parts, ", "))
}
