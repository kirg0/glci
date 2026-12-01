package rules_test

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/yamlutil"
)

const policyCasesFile = "../../testdata/rules/policy.yaml"

var policyKinds = map[string]model.PolicyKind{
	"refs":       model.PolicyRefs,
	"variables":  model.PolicyVariables,
	"changes":    model.PolicyChanges,
	"kubernetes": model.PolicyKubernetes,
}

var policyFacts = []string{"P1", "P2", "P3", "P4", "P5", "P6", "P7", "P8", "P9", "P10"}

const maskedText = "[MASKED]"

type policyTable struct {
	Cases   []policyRow       `yaml:"cases"`
	Sources []policySourceRow `yaml:"sources"`
}

type policyRow struct {
	Name             string            `yaml:"name"`
	Only             any               `yaml:"only"`
	Except           any               `yaml:"except"`
	Ref              string            `yaml:"ref"`
	Tag              bool              `yaml:"tag"`
	PipelineSource   string            `yaml:"pipeline_source"`
	ProjectPath      string            `yaml:"project_path"`
	KubernetesActive bool              `yaml:"kubernetes_active"`
	DefaultOnly      bool              `yaml:"default_only"`
	Vars             map[string]string `yaml:"vars"`
	Inputs           map[string]string `yaml:"inputs"`
	Masked           []string          `yaml:"masked"`
	MaskText         bool              `yaml:"mask_text"`
	Base             changesBaseRow    `yaml:"base"`
	Repo             changesRepoRow    `yaml:"repo"`
	Want             policyWantRow     `yaml:"want"`
	Source           string            `yaml:"source"`
	OracleOpen       string            `yaml:"oracle_open"`
}

type policyWantRow struct {
	Included    *bool              `yaml:"included"`
	DefaultOnly bool               `yaml:"default_only"`
	Only        []policyVerdictRow `yaml:"only"`
	Except      []policyVerdictRow `yaml:"except"`
	Error       *policyErrorRow    `yaml:"error"`
	Asked       *[]string          `yaml:"asked"`
}

type policyVerdictRow struct {
	Kind      string         `yaml:"kind"`
	Satisfied bool           `yaml:"satisfied"`
	Match     string         `yaml:"match"`
	Path      string         `yaml:"path"`
	Reason    string         `yaml:"reason"`
	ReasonHas []string       `yaml:"reason_has"`
	Variables []decideVarRow `yaml:"variables"`
}

type policyErrorRow struct {
	Except bool     `yaml:"except"`
	Index  int      `yaml:"index"`
	Has    []string `yaml:"has"`
}

type policySourceRow struct {
	Source     string `yaml:"source"`
	Name       string `yaml:"name"`
	Plural     string `yaml:"plural"`
	Branch     bool   `yaml:"branch"`
	OracleOpen string `yaml:"oracle_open"`
}

func loadPolicyTable(tb testing.TB) policyTable {
	tb.Helper()

	src, err := os.ReadFile(policyCasesFile)
	if err != nil {
		tb.Fatalf("read %s: %v", policyCasesFile, err)
	}
	var table policyTable
	dec, err := yamlutil.Decode(policyCasesFile, src, &table)
	if err != nil {
		tb.Fatalf("decode %s: %v", policyCasesFile, err)
	}
	for _, u := range dec.Unknown {
		tb.Errorf("%s: %s", policyCasesFile, u.Msg)
	}
	if len(table.Cases) == 0 || len(table.Sources) == 0 {
		tb.Fatalf("%s holds %d cases and %d sources; want both", policyCasesFile, len(table.Cases), len(table.Sources))
	}

	seen := make(map[string]bool, len(table.Cases))
	for _, row := range table.Cases {
		if row.Name == "" {
			tb.Fatalf("%s: a row has no name", policyCasesFile)
		}
		if seen[row.Name] {
			tb.Fatalf("%s: row %q is named twice; subtests would shadow each other", policyCasesFile, row.Name)
		}
		seen[row.Name] = true

		if row.Source == "" {
			tb.Fatalf("%s: row %q names no source; an expectation nobody can trace back is a guess", policyCasesFile, row.Name)
		}
		if row.Base.PipelineSource != "" || row.Base.Tag {
			tb.Fatalf("%s: row %q states pipeline_source or tag under base; the row's own hold for the chain too", policyCasesFile, row.Name)
		}
		w := row.Want
		if (w.Included != nil) == (w.Error != nil) {
			tb.Fatalf("%s: row %q: want exactly one of included and error", policyCasesFile, row.Name)
		}
		if w.Error != nil && len(w.Error.Has) == 0 {
			tb.Fatalf("%s: row %q: an error states the substrings it has", policyCasesFile, row.Name)
		}
		for _, list := range [][]policyVerdictRow{w.Only, w.Except} {
			for i, v := range list {
				if _, ok := policyKinds[v.Kind]; !ok {
					tb.Fatalf("%s: row %q verdict %d: kind %q", policyCasesFile, row.Name, i, v.Kind)
				}
				if v.Reason != "" && len(v.ReasonHas) != 0 {
					tb.Fatalf("%s: row %q verdict %d: want at most one of reason and reason_has", policyCasesFile, row.Name, i)
				}
			}
		}
		filterOf(tb, row.Name, "only", row.Only)
		filterOf(tb, row.Name, "except", row.Except)
	}

	names := make(map[string]bool, len(table.Sources))
	for _, s := range table.Sources {
		if names[s.Source] {
			tb.Fatalf("%s: source %q is listed twice", policyCasesFile, s.Source)
		}
		names[s.Source] = true
		if s.Name == "" || s.Plural == "" {
			tb.Fatalf("%s: source %q states no name or plural", policyCasesFile, s.Source)
		}
	}

	return table
}

func filterOf(tb testing.TB, row, key string, v any) *model.Filter {
	tb.Helper()

	switch f := v.(type) {
	case nil:
		return nil
	case []any:
		return &model.Filter{Refs: stringsOf(tb, row, key, f)}
	case map[string]any:
		out := &model.Filter{}
		for sub, val := range f {
			switch sub {
			case "refs":
				out.Refs = stringsOf(tb, row, key+":refs", val)
			case "variables":
				out.Variables = stringsOf(tb, row, key+":variables", val)
			case "changes":
				out.Changes = stringsOf(tb, row, key+":changes", val)
			case "kubernetes":
				s, ok := val.(string)
				if !ok {
					tb.Fatalf("%s: row %q: %s:kubernetes is %T, want a string", policyCasesFile, row, key, val)
				}
				out.Kubernetes = s
			default:
				tb.Fatalf("%s: row %q: %s has sub-key %q", policyCasesFile, row, key, sub)
			}
		}
		return out
	default:
		tb.Fatalf("%s: row %q: %s is %T, want a sequence or a mapping", policyCasesFile, row, key, v)
		return nil
	}
}

func stringsOf(tb testing.TB, row, key string, v any) []string {
	tb.Helper()

	items, ok := v.([]any)
	if !ok {
		tb.Fatalf("%s: row %q: %s is %T, want a sequence", policyCasesFile, row, key, v)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			tb.Fatalf("%s: row %q: %s holds %T, want strings", policyCasesFile, row, key, item)
		}
		out = append(out, s)
	}
	return out
}

func maskTextOf(row policyRow) func(string) string {
	if !row.MaskText {
		return nil
	}
	return func(s string) string {
		for _, name := range row.Masked {
			if v := row.Vars[name]; v != "" {
				s = strings.ReplaceAll(s, v, maskedText)
			}
		}
		return s
	}
}

func policyContext(t *testing.T, row policyRow) (rules.PolicyContext, *fakeRepo) {
	t.Helper()

	env := rules.MapEnv{Variables: row.Vars}
	if row.Inputs != nil {
		env.Inputs = make(map[string]any, len(row.Inputs))
		for name, text := range row.Inputs {
			v, err := parseTyped(text)
			if err != nil {
				t.Fatalf("row %q: input %s = %q is not JSON: %v", row.Name, name, text, err)
			}
			env.Inputs[name] = v
		}
	}
	repo := newFakeRepo(t, row.Repo)
	b := row.Base
	b.PipelineSource, b.Tag = row.PipelineSource, row.Tag
	ctx := rules.PolicyContext{
		Ref:              row.Ref,
		Tag:              row.Tag,
		Source:           row.PipelineSource,
		ProjectPath:      row.ProjectPath,
		Env:              env,
		Target:           lexTarget(t, ""),
		Changes:          rules.NewChanges(baseOf(b, repo)),
		KubernetesActive: row.KubernetesActive,
		DefaultOnly:      row.DefaultOnly,
		Masked:           maskedOf(row.Masked),
		MaskText:         maskTextOf(row),
	}
	return ctx, repo
}

func wantVerdicts(t *testing.T, which string, rows []policyVerdictRow, got []model.PolicyVerdict) []model.PolicyVerdict {
	t.Helper()

	var out []model.PolicyVerdict
	for i, r := range rows {
		v := model.PolicyVerdict{Kind: policyKinds[r.Kind], Satisfied: r.Satisfied, Match: r.Match, Path: r.Path, Reason: r.Reason}
		for _, cv := range r.Variables {
			v.Variables = append(v.Variables, model.ConditionVariable(cv))
		}
		if len(r.ReasonHas) != 0 && i < len(got) {
			for _, sub := range r.ReasonHas {
				if !strings.Contains(got[i].Reason, sub) {
					t.Errorf("%s[%d]: Reason %q does not name %q", which, i, got[i].Reason, sub)
				}
			}
			v.Reason = got[i].Reason
		}
		out = append(out, v)
	}
	return out
}

func TestDecidePolicy(t *testing.T) {
	t.Parallel()

	table := loadPolicyTable(t)
	for _, row := range table.Cases {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if row.OracleOpen != "" {
				t.Logf("oracle open: %s", row.OracleOpen)
			}
			only := filterOf(t, row.Name, "only", row.Only)
			except := filterOf(t, row.Name, "except", row.Except)
			ctx, repo := policyContext(t, row)
			got, err := rules.DecidePolicy(only, except, ctx)

			checkPolicyError(t, row.Want.Error, err)
			want := model.PolicyDecision{
				DefaultOnly: row.Want.DefaultOnly,
				Only:        wantVerdicts(t, "Only", row.Want.Only, got.Only),
				Except:      wantVerdicts(t, "Except", row.Want.Except, got.Except),
			}
			if row.Want.Included != nil {
				want.Included = *row.Want.Included
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("DecidePolicy (-want +got):\n%s", diff)
			}
			if row.Want.Asked != nil {
				if diff := cmp.Diff(*row.Want.Asked, repo.questions(), cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("git questions (-want +got):\n%s", diff)
				}
			}

			if diff := cmp.Diff(filterOf(t, row.Name, "only", row.Only), only); diff != "" {
				t.Errorf("DecidePolicy changed the only: it was given (-before +after):\n%s", diff)
			}

			ctx2, _ := policyContext(t, row)
			again, err2 := rules.DecidePolicy(only, except, ctx2)
			if !reflect.DeepEqual(got, again) {
				t.Errorf("a second DecidePolicy differs:\nfirst  %+v\nsecond %+v", got, again)
			}
			if fmt.Sprint(err) != fmt.Sprint(err2) {
				t.Errorf("a second DecidePolicy returns error %v, the first %v", err2, err)
			}
		})
	}
}

func checkPolicyError(t *testing.T, want *policyErrorRow, err error) {
	t.Helper()

	if want == nil {
		if err != nil {
			t.Fatalf("DecidePolicy: unexpected error %v", err)
		}
		return
	}
	if err == nil {
		t.Fatal("DecidePolicy: no error, want a *rules.PolicyError")
	}
	var pe *rules.PolicyError
	if !errors.As(err, &pe) {
		t.Fatalf("DecidePolicy: error %T %v, want a *rules.PolicyError", err, err)
	}
	if pe.Except != want.Except || pe.Index != want.Index {
		t.Errorf("PolicyError = {Except: %v, Index: %d}, want {Except: %v, Index: %d}", pe.Except, pe.Index, want.Except, want.Index)
	}
	for _, sub := range want.Has {
		if !strings.Contains(err.Error(), sub) {
			t.Errorf("DecidePolicy: error text %q does not name %q", err.Error(), sub)
		}
	}
	var ee *rules.EvalError
	if !errors.As(err, &ee) {
		t.Errorf("DecidePolicy: error %v does not unwrap to a *rules.EvalError", err)
	}
	var ce *rules.ConditionError
	if errors.As(err, &ce) {
		t.Errorf("DecidePolicy: error %v carries a *rules.ConditionError; its rule index %d names no rule of a policy", err, ce.Index)
	}
	if pe.Error() != pe.Err.Error() {
		t.Errorf("PolicyError.Error() = %q, want the failure's text %q unchanged", pe.Error(), pe.Err.Error())
	}
}

func TestDecidePolicySources(t *testing.T) {
	t.Parallel()

	table := loadPolicyTable(t)
	const ref = "main"
	open := 0
	for _, s := range table.Sources {
		if s.OracleOpen != "" {
			open++
		}
		name := s.Source
		if name == "" {
			name = "empty"
		}
		checks := []struct {
			pattern string
			want    bool
		}{
			{s.Name, true},
			{s.Plural, true},
			{"branches", s.Branch},
			{"tags", false},
			{ref, s.Branch},
			{"/^ma/", s.Branch},
			{"other", false},
			{s.Name + "_event", false},
		}
		for _, c := range checks {
			t.Run(name+"/"+c.pattern, func(t *testing.T) {
				t.Parallel()

				if s.OracleOpen != "" {
					t.Logf("oracle open: %s", s.OracleOpen)
				}
				ctx := rules.PolicyContext{Ref: ref, Source: s.Source, Target: lexTarget(t, "")}
				got, err := rules.DecidePolicy(&model.Filter{Refs: []string{c.pattern}}, nil, ctx)
				if err != nil {
					t.Fatalf("DecidePolicy: unexpected error %v", err)
				}
				if got.Included != c.want {
					t.Errorf("only: [%s] on a %q pipeline for %q: Included = %v, want %v", c.pattern, s.Source, ref, got.Included, c.want)
				}
			})
		}
	}
	t.Logf("pipeline sources: %d, %d of them oracle open", len(table.Sources), open)
}

func TestDecidePolicyWithoutFilters(t *testing.T) {
	t.Parallel()

	got, err := rules.DecidePolicy(nil, nil, rules.PolicyContext{Ref: "main"})
	if err != nil {
		t.Fatalf("DecidePolicy: unexpected error %v", err)
	}
	if diff := cmp.Diff(model.PolicyDecision{Included: true}, got); diff != "" {
		t.Errorf("DecidePolicy (-want +got):\n%s", diff)
	}

	got, err = rules.DecidePolicy(&model.Filter{Variables: []string{"$A"}}, nil, rules.PolicyContext{Ref: "main"})
	if err != nil {
		t.Fatalf("DecidePolicy with a nil Env: unexpected error %v", err)
	}
	want := model.PolicyDecision{Only: []model.PolicyVerdict{{
		Kind: model.PolicyVariables, Variables: []model.ConditionVariable{{Name: "A"}},
	}}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("DecidePolicy with a nil Env (-want +got):\n%s", diff)
	}
}

func TestDecidePolicyWithoutChangesIsACallersBug(t *testing.T) {
	t.Parallel()

	changes := &model.Filter{Changes: []string{"src/*.go"}}
	for _, tc := range []struct {
		name         string
		only, except *model.Filter
		fails        bool
	}{
		{name: "only", only: changes, fails: true},
		{name: "except", except: changes, fails: true},
		{name: "only_not_reached", only: &model.Filter{Refs: []string{"other"}, Changes: []string{"src/*.go"}}},
		{name: "except_not_reached", only: &model.Filter{Refs: []string{"other"}}, except: changes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := rules.DecidePolicy(tc.only, tc.except, rules.PolicyContext{Ref: "main"})
			if !tc.fails {
				if err != nil {
					t.Fatalf("DecidePolicy: unexpected error %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("DecidePolicy without Changes = %+v and no error", got)
			}
			var pe *rules.PolicyError
			if errors.As(err, &pe) {
				t.Errorf("error %v is a *rules.PolicyError; that type stands for an expression GitLab could not evaluate", err)
			}
			if got.Included {
				t.Error("a decision that failed includes the job")
			}
		})
	}
}

func TestEvalPolicy(t *testing.T) {
	t.Parallel()

	profile := func(paths ...string) *rules.Changes {
		return rules.NewChanges(rules.Base{Profile: paths, Git: contextOf(changesBaseRow{Head: "H", Clone: "complete"})})
	}

	t.Run("globs_are_not_expanded", func(t *testing.T) {
		t.Parallel()

		vs := map[string]string{"DIR": "src"}
		c := profile("src/a.go")
		eval, err := c.Eval(model.Changes{Paths: []string{"$DIR/*.go"}}, patternExpander(t, vs))
		if err != nil {
			t.Fatalf("Eval: %v", err)
		}
		if !eval.Satisfied {
			t.Fatalf("Eval of $DIR/*.go with DIR=src over src/a.go is false; the comparison below means nothing")
		}
		if got := c.EvalPolicy([]string{"$DIR/*.go"}); got.Satisfied {
			t.Errorf("EvalPolicy of $DIR/*.go over src/a.go = true (pattern %q): the policy expanded the glob", got.Pattern)
		}
		got := profile("$DIR/a.go").EvalPolicy([]string{"$DIR/*.go"})
		if !got.Satisfied || got.Pattern != "$DIR/*.go" || got.Path != "$DIR/a.go" {
			t.Errorf("EvalPolicy of $DIR/*.go over $DIR/a.go = %+v; want the glob matched as written", got)
		}
	})

	t.Run("no_limit_on_comparisons", func(t *testing.T) {
		t.Parallel()

		n := rules.MaxPatternComparisons + 1
		paths := make([]string, n)
		for i := range paths {
			paths[i] = fmt.Sprintf("src/f%05d.go", i)
		}
		c := profile(paths...)
		limit := strconv.Itoa(rules.MaxPatternComparisons)

		eval, err := c.Eval(model.Changes{Paths: []string{"none/*.go"}}, nil)
		if err != nil {
			t.Fatalf("Eval: %v", err)
		}
		if !eval.Satisfied || !strings.Contains(eval.Reason, limit) {
			t.Fatalf("Eval over %d paths = %+v; want true over the limit, or the comparison below means nothing", n, eval)
		}
		got := c.EvalPolicy([]string{"none/*.go"})
		if got.Satisfied || strings.Contains(got.Reason, limit) {
			t.Errorf("EvalPolicy over %d paths = satisfied %v, reason %q; the policy has no limit and matches nothing", n, got.Satisfied, got.Reason)
		}
		last := paths[n-1]
		got = c.EvalPolicy([]string{"none/*.go", last})
		if !got.Satisfied || got.Pattern != last || got.Path != last {
			t.Errorf("EvalPolicy over %d paths = %+v; want the last path found by the last glob", n, got)
		}
	})

	t.Run("a_repeated_glob_is_matched_as_written", func(t *testing.T) {
		t.Parallel()

		got := profile("docs/a.md", "src/a.go").EvalPolicy([]string{"src/*.go", "src/*.go"})
		if !got.Satisfied || got.Pattern != "src/*.go" || got.Path != "src/a.go" {
			t.Errorf("EvalPolicy = %+v; want the repeated glob to match once", got)
		}
	})

	t.Run("empty_globs", func(t *testing.T) {
		t.Parallel()

		if got := profile("src/a.go").EvalPolicy(nil); got.Satisfied {
			t.Errorf("EvalPolicy of no globs over src/a.go = %+v; globs.any? of nothing is false", got)
		}
		tag := rules.NewChanges(rules.Base{Tag: true})
		if got := tag.EvalPolicy(nil); !got.Satisfied || got.Source != rules.ChangeSourceNone {
			t.Errorf("EvalPolicy of no globs on a tag = %+v; the nil check comes before the globs", got)
		}
	})

	t.Run("tag", func(t *testing.T) {
		t.Parallel()

		repo := newFakeRepo(t, changesRepoRow{})
		got := rules.NewChanges(rules.Base{Tag: true, Changed: []string{"docs/a.md"}, Repo: repo}).EvalPolicy([]string{"src/*.go"})
		want := "changes is true: a tag pipeline has no changed paths"
		if !got.Satisfied || got.Source != rules.ChangeSourceNone || got.Reason != want {
			t.Errorf("EvalPolicy on a tag = %+v; want true from %s with %q", got, rules.ChangeSourceNone, want)
		}
		if q := repo.questions(); len(q) != 0 {
			t.Errorf("git asked %v on a tag", q)
		}
	})

	chain := changesRepoRow{
		Commits:    map[string]string{"refs/remotes/origin/main": "M"},
		MergeBases: map[string]string{"M H": "B"},
		Diffs:      map[string][]string{"B H": {"docs/a.md"}},
	}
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
		t.Run("source/"+name, func(t *testing.T) {
			t.Parallel()

			repo := newFakeRepo(t, chain)
			base := rules.Base{
				Source: ps.source,
				Git:    contextOf(changesBaseRow{Head: "H", Default: "main", Clone: "complete"}),
				Repo:   repo,
			}
			got := rules.NewChanges(base).EvalPolicy([]string{"src/*.go"})
			eval, err := rules.NewChanges(base).Eval(model.Changes{Paths: []string{"src/*.go"}}, nil)
			if err != nil {
				t.Fatalf("Eval: %v", err)
			}
			if got.Satisfied != eval.Satisfied || got.Source != eval.Source || got.Reason != eval.Reason {
				t.Errorf("EvalPolicy = satisfied %v from %s (%q), Eval = satisfied %v from %s (%q); the gate and the chain are the same",
					got.Satisfied, got.Source, got.Reason, eval.Satisfied, eval.Source, eval.Reason)
			}
			if ps.diff {
				if got.Satisfied || got.Source != rules.ChangeSourceMergeBase {
					t.Errorf("EvalPolicy = %+v; want false from the merge base", got)
				}
				return
			}
			want := "changes is true: pipeline source " + strconv.Quote(ps.source) + " has no changed paths"
			if !got.Satisfied || got.Source != rules.ChangeSourceNone || got.Reason != want {
				t.Errorf("EvalPolicy = %+v; want true from %s with %q", got, rules.ChangeSourceNone, want)
			}
		})
	}
	t.Logf("pipeline sources: %d, %d without changed paths", len(sources), gated)
}

func TestValidRefPattern(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		pattern string
		want    bool
	}{
		{"main", true},
		{"tags", true},
		{"main@group/project", true},
		{"feature/x", true},
		{"/^release-.*$/", true},
		{"/^MAIN$/i", true},
		{"/(/", false},
		{"/a(?=b)/", false},
		{"/[/i", false},
	} {
		if got := rules.ValidRefPattern(tc.pattern); got != tc.want {
			t.Errorf("ValidRefPattern(%q) = %v, want %v", tc.pattern, got, tc.want)
		}
	}
}

func TestValidExpression(t *testing.T) {
	t.Parallel()

	target := lexTarget(t, "")
	for _, tc := range []struct {
		expr string
		want bool
	}{
		{`$A`, true},
		{`$A == "x"`, true},
		{`$A =~ /^x/ && $B`, true},
		{`$A ==`, false},
		{`"unterminated`, false},
		{`$A = "x"`, false},
	} {
		if got := rules.ValidExpression(tc.expr, target); got != tc.want {
			t.Errorf("ValidExpression(%q) = %v, want %v", tc.expr, got, tc.want)
		}
	}
}

func TestPolicyTableCoverage(t *testing.T) {
	t.Parallel()

	table := loadPolicyTable(t)
	cited := make(map[string]int)
	kinds := make(map[string]int)
	included, excluded, failed, open := 0, 0, 0, 0
	exceptErr := false
	for _, row := range table.Cases {
		for _, f := range policyFacts {
			if citesFact(row.Source, f) {
				cited[f]++
			}
		}
		for _, v := range slices.Concat(row.Want.Only, row.Want.Except) {
			kinds[v.Kind]++
		}
		switch {
		case row.Want.Error != nil:
			failed++
			exceptErr = exceptErr || row.Want.Error.Except
		case *row.Want.Included:
			included++
		default:
			excluded++
		}
		if row.OracleOpen != "" {
			open++
		}
	}
	for _, f := range policyFacts {
		if cited[f] == 0 {
			t.Errorf("no row of %s cites %s", policyCasesFile, f)
		}
	}
	for k := range policyKinds {
		if kinds[k] == 0 {
			t.Errorf("no row of %s records a %s verdict", policyCasesFile, k)
		}
	}
	if failed == 0 || !exceptErr {
		t.Errorf("%s holds %d error rows, an except: one among them: %v; want both filters' errors", policyCasesFile, failed, exceptErr)
	}
	t.Logf("policy table: %d rows - %d included, %d excluded, %d errors; %d oracle open; %d sources",
		len(table.Cases), included, excluded, failed, open, len(table.Sources))
}

func citesFact(source, fact string) bool {
	for i := 0; ; {
		j := strings.Index(source[i:], fact)
		if j < 0 {
			return false
		}
		end := i + j + len(fact)
		if end == len(source) || source[end] < '0' || source[end] > '9' {
			return true
		}
		i = end
	}
}
