package rules_test

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/yamlutil"
)

const decideCasesFile = "../../testdata/rules/decide.yaml"

const decideJob = "build"

var clauseKinds = map[string]model.ClauseKind{
	"if":      model.ClauseIf,
	"changes": model.ClauseChanges,
	"exists":  model.ClauseExists,
}

const (
	errorRule      = "rule"
	errorCondition = "condition"
)

var decideFacts = []string{"F1", "F2", "F3", "F4", "F5", "F6", "F7"}

type decideTable struct {
	Cases []decideRow `yaml:"cases"`
}

type decideRow struct {
	Name   string            `yaml:"name"`
	Rules  []decideRuleRow   `yaml:"rules"`
	Vars   map[string]string `yaml:"vars"`
	Inputs map[string]string `yaml:"inputs"`
	Masked []string          `yaml:"masked"`
	Base   changesBaseRow    `yaml:"base"`
	Repo   changesRepoRow    `yaml:"repo"`
	Tree   decideTreeRow     `yaml:"tree"`
	Want   decideWantRow     `yaml:"want"`
	Source string            `yaml:"source"`
	Server string            `yaml:"server"`
	Probe  string            `yaml:"probe"`
}

type decideRuleRow struct {
	If      string            `yaml:"if"`
	Changes *changesClauseRow `yaml:"changes"`
	Exists  *existsClauseRow  `yaml:"exists"`
	Clauses []string          `yaml:"clauses"`
	When    string            `yaml:"when"`
}

type decideTreeRow struct {
	Top *[]string `yaml:"top"`
	All *[]string `yaml:"all"`
}

type decideWantRow struct {
	Matched     *bool            `yaml:"matched"`
	Index       *int             `yaml:"index"`
	ErrorType   string           `yaml:"error_type"`
	Error       string           `yaml:"error"`
	ErrorHas    []string         `yaml:"error_has"`
	ErrorIndex  *int             `yaml:"error_index"`
	Seed        string           `yaml:"seed"`
	Evaluations *[]decideEvalRow `yaml:"evaluations"`
	Asked       *[]string        `yaml:"asked"`
	TreeAsked   *[]string        `yaml:"tree_asked"`
}

type decideEvalRow struct {
	Index         int               `yaml:"index"`
	Condition     string            `yaml:"condition"`
	Satisfied     bool              `yaml:"satisfied"`
	Variables     *[]decideVarRow   `yaml:"variables"`
	VariablesOpen string            `yaml:"variables_open"`
	Clauses       []decideClauseRow `yaml:"clauses"`
}

type decideVarRow struct {
	Name    string `yaml:"name"`
	Input   bool   `yaml:"input"`
	Defined bool   `yaml:"defined"`
	Value   string `yaml:"value"`
	Masked  bool   `yaml:"masked"`
}

type decideClauseRow struct {
	Kind      string   `yaml:"kind"`
	Satisfied bool     `yaml:"satisfied"`
	Reason    string   `yaml:"reason"`
	ReasonHas []string `yaml:"reason_has"`
	Pattern   string   `yaml:"pattern"`
	Path      string   `yaml:"path"`
}

func loadDecideTable(tb testing.TB) decideTable {
	tb.Helper()

	src, err := os.ReadFile(decideCasesFile)
	if err != nil {
		tb.Fatalf("read %s: %v", decideCasesFile, err)
	}
	var table decideTable
	dec, err := yamlutil.Decode(decideCasesFile, src, &table)
	if err != nil {
		tb.Fatalf("decode %s: %v", decideCasesFile, err)
	}
	for _, u := range dec.Unknown {
		tb.Errorf("%s: %s", decideCasesFile, u.Msg)
	}
	if len(table.Cases) == 0 {
		tb.Fatalf("%s holds no cases", decideCasesFile)
	}

	seen := make(map[string]bool, len(table.Cases))
	for _, row := range table.Cases {
		if row.Name == "" {
			tb.Fatalf("%s: a row has no name", decideCasesFile)
		}
		if seen[row.Name] {
			tb.Fatalf("%s: row %q is named twice; subtests would shadow each other", decideCasesFile, row.Name)
		}
		seen[row.Name] = true

		if row.Source == "" {
			tb.Fatalf("%s: row %q names no source; an expectation nobody can trace back is a guess", decideCasesFile, row.Name)
		}
		w := row.Want
		if (w.Matched != nil) == (w.ErrorType != "") {
			tb.Fatalf("%s: row %q: want exactly one of matched and error_type", decideCasesFile, row.Name)
		}
		switch w.ErrorType {
		case "":
			if w.Error != "" || len(w.ErrorHas) != 0 || w.ErrorIndex != nil || w.Seed != "" {
				tb.Fatalf("%s: row %q states an error without error_type", decideCasesFile, row.Name)
			}
		case errorRule, errorCondition:
			if (w.Error != "") == (len(w.ErrorHas) != 0) {
				tb.Fatalf("%s: row %q: want exactly one of error and error_has", decideCasesFile, row.Name)
			}
			if w.ErrorIndex == nil {
				tb.Fatalf("%s: row %q expects an error and states no error_index", decideCasesFile, row.Name)
			}
			if (w.ErrorType == errorRule) != (w.Seed != "") {
				tb.Fatalf("%s: row %q: seed is required with a rule error and meaningless with a condition error", decideCasesFile, row.Name)
			}
		default:
			tb.Fatalf("%s: row %q has error_type %q; want rule or condition", decideCasesFile, row.Name, w.ErrorType)
		}
		if w.Matched != nil && *w.Matched && w.Index == nil {
			tb.Fatalf("%s: row %q matches and states no index", decideCasesFile, row.Name)
		}
		if w.Matched != nil && !*w.Matched && w.Index != nil {
			tb.Fatalf("%s: row %q matches nothing and states an index; the index of no match is -1 and is checked anyway", decideCasesFile, row.Name)
		}
		if w.Evaluations == nil {
			tb.Fatalf("%s: row %q states no evaluations; [] is the record of no rule", decideCasesFile, row.Name)
		}
		for i, ev := range *w.Evaluations {
			if (ev.Variables == nil) == (ev.VariablesOpen == "") {
				tb.Fatalf("%s: row %q evaluation %d: want exactly one of variables and variables_open", decideCasesFile, row.Name, i)
			}
			for _, c := range ev.Clauses {
				if _, ok := clauseKinds[c.Kind]; !ok {
					tb.Fatalf("%s: row %q evaluation %d: clause kind %q", decideCasesFile, row.Name, i, c.Kind)
				}
				if c.Reason != "" && len(c.ReasonHas) != 0 {
					tb.Fatalf("%s: row %q evaluation %d: want at most one of reason and reason_has", decideCasesFile, row.Name, i)
				}
			}
		}
		for _, r := range row.Rules {
			for _, k := range r.Clauses {
				if _, ok := clauseKinds[k]; !ok {
					tb.Fatalf("%s: row %q: rule clause %q", decideCasesFile, row.Name, k)
				}
			}
		}
	}

	return table
}

func rulesOf(row decideRow) []model.Rule {
	out := make([]model.Rule, 0, len(row.Rules))
	for _, r := range row.Rules {
		rule := model.Rule{If: r.If}
		if r.Changes != nil {
			rule.Changes = &model.Changes{Paths: r.Changes.Paths, CompareTo: r.Changes.CompareTo}
		}
		if r.Exists != nil {
			rule.Exists = &model.Exists{Paths: r.Exists.Paths, Project: r.Exists.Project, Ref: r.Exists.Ref}
		}
		if r.Clauses != nil {
			rule.Clauses = make([]model.ClauseKind, len(r.Clauses))
			for i, k := range r.Clauses {
				rule.Clauses[i] = clauseKinds[k]
			}
		}
		if r.When != "" {
			w := model.When(r.When)
			rule.When = &w
		}
		out = append(out, rule)
	}
	return out
}

func baseOf(b changesBaseRow, repo rules.Repo) rules.Base {
	base := rules.Base{
		Source:  b.PipelineSource,
		Tag:     b.Tag,
		Changed: b.Changed,
		BaseRef: b.BaseRef,
		Git:     contextOf(b),
	}
	if b.Profile != nil {
		base.Profile = *b.Profile
		if base.Profile == nil {
			base.Profile = []string{}
		}
	}
	if !b.NoRepo {
		base.Repo = repo
	}
	return base
}

func maskedOf(names []string) func(string) bool {
	if names == nil {
		return nil
	}
	return func(name string) bool { return slices.Contains(names, name) }
}

func decideContext(t *testing.T, row decideRow) (rules.Context, *fakeRepo, *fakeTree) {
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
	tree := &fakeTree{t: t, rev: existsRev, top: row.Tree.Top, all: row.Tree.All}
	ctx := rules.Context{
		Env:     env,
		Target:  lexTarget(t, ""),
		Changes: rules.NewChanges(baseOf(row.Base, repo)),
		Exists:  rules.NewExists(tree, existsRev),
		Expand:  patternExpander(t, row.Vars),
		Masked:  maskedOf(row.Masked),
	}
	return ctx, repo, tree
}

func wantDecision(t *testing.T, row decideRow, got model.RuleDecision) model.RuleDecision {
	t.Helper()

	want := model.RuleDecision{Index: -1}
	if row.Want.Matched != nil && *row.Want.Matched {
		want.Matched, want.Index = true, *row.Want.Index
	}
	for i, er := range *row.Want.Evaluations {
		ev := model.RuleEvaluation{Index: er.Index, Condition: er.Condition, Satisfied: er.Satisfied}
		var gotEv *model.RuleEvaluation
		if i < len(got.Evaluations) {
			gotEv = &got.Evaluations[i]
		}
		if er.Variables != nil {
			for _, v := range *er.Variables {
				ev.Variables = append(ev.Variables, model.ConditionVariable(v))
			}
		} else if gotEv != nil {
			t.Logf("evaluation %d: variables not checked (%s): %+v", i, er.VariablesOpen, gotEv.Variables)
			ev.Variables = gotEv.Variables
		}
		for j, cr := range er.Clauses {
			cv := model.ClauseVerdict{Kind: clauseKinds[cr.Kind], Satisfied: cr.Satisfied, Reason: cr.Reason, Pattern: cr.Pattern, Path: cr.Path}
			if len(cr.ReasonHas) != 0 && gotEv != nil && j < len(gotEv.Clauses) {
				got := gotEv.Clauses[j].Reason
				for _, sub := range cr.ReasonHas {
					if !strings.Contains(got, sub) {
						t.Errorf("evaluation %d clause %d: Reason %q does not name %q", i, j, got, sub)
					}
				}
				cv.Reason = got
			}
			ev.Clauses = append(ev.Clauses, cv)
		}
		want.Evaluations = append(want.Evaluations, ev)
	}
	return want
}

func TestDecide(t *testing.T) {
	t.Parallel()

	table := loadDecideTable(t)
	for _, row := range table.Cases {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			rs := rulesOf(row)
			ctx, repo, tree := decideContext(t, row)
			got, err := rules.Decide(rs, ctx)

			checkDecideError(t, row, err)
			checkMatchedRule(t, rs, got)
			want := wantDecision(t, row, got)
			if diff := cmp.Diff(want, got, cmpopts.EquateEmpty(), cmpopts.IgnoreFields(model.RuleDecision{}, "Rule")); diff != "" {
				t.Errorf("Decide (-want +got):\n%s", diff)
			}
			if row.Want.Asked != nil {
				if diff := cmp.Diff(*row.Want.Asked, repo.questions(), cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("git questions (-want +got):\n%s", diff)
				}
			}
			if row.Want.TreeAsked != nil {
				if diff := cmp.Diff(*row.Want.TreeAsked, tree.questions(), cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("tree lists asked (-want +got):\n%s", diff)
				}
			}

			ctx2, _, _ := decideContext(t, row)
			again, err2 := rules.Decide(rs, ctx2)
			if !reflect.DeepEqual(got, again) {
				t.Errorf("a second Decide over the same rules differs:\nfirst  %+v\nsecond %+v", got, again)
			}
			if fmt.Sprint(err) != fmt.Sprint(err2) {
				t.Errorf("a second Decide returns error %v, the first %v", err2, err)
			}
		})
	}
}

func checkDecideError(t *testing.T, row decideRow, err error) {
	t.Helper()

	w := row.Want
	if w.ErrorType == "" {
		if err != nil {
			t.Fatalf("Decide: unexpected error %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("Decide: no error, want a %s error", w.ErrorType)
	}
	if w.Error != "" && err.Error() != w.Error {
		t.Errorf("Decide: error text %q, want %q verbatim", err.Error(), w.Error)
	}
	for _, sub := range w.ErrorHas {
		if !strings.Contains(err.Error(), sub) {
			t.Errorf("Decide: error text %q does not name %q", err.Error(), sub)
		}
	}

	var re *rules.RuleError
	isRule := errors.As(err, &re)
	var ce *rules.ConditionError
	isCondition := errors.As(err, &ce)
	switch w.ErrorType {
	case errorRule:
		if !isRule {
			t.Fatalf("Decide: error %T %v, want a *rules.RuleError", err, err)
		}
		if isCondition {
			t.Errorf("Decide: rule error %v is also a *rules.ConditionError", err)
		}
		if re.Index != *w.ErrorIndex {
			t.Errorf("RuleError.Index = %d, want %d", re.Index, *w.ErrorIndex)
		}
		if got := re.SeedText(decideJob); got != w.Seed {
			t.Errorf("SeedText(%q) = %q, want %q", decideJob, got, w.Seed)
		}
		if w.Error == compareToInvalid {
			var cte *rules.CompareToError
			if !errors.As(err, &cte) {
				t.Errorf("Decide: error %v does not unwrap to the *rules.CompareToError it carries", err)
			}
		}
	case errorCondition:
		if !isCondition {
			t.Fatalf("Decide: error %T %v, want a *rules.ConditionError", err, err)
		}
		if isRule {
			t.Errorf("Decide: condition error %v is a *rules.RuleError; SeedText would report %q, which GitLab never raises for it", err, re.SeedText(decideJob))
		}
		if ce.Index != *w.ErrorIndex {
			t.Errorf("ConditionError.Index = %d, want %d", ce.Index, *w.ErrorIndex)
		}
		var ee *rules.EvalError
		if !errors.As(err, &ee) {
			t.Errorf("Decide: condition error %v does not unwrap to a *rules.EvalError", err)
		}
	}
}

func checkMatchedRule(t *testing.T, rs []model.Rule, got model.RuleDecision) {
	t.Helper()

	if !got.Matched {
		if got.Index != -1 || got.Rule != nil {
			t.Errorf("no match, but Index = %d and Rule = %v; want -1 and nil", got.Index, got.Rule)
		}
		return
	}
	if got.Index < 0 || got.Index >= len(rs) {
		t.Fatalf("matched Index %d is outside the %d rules", got.Index, len(rs))
	}
	if got.Rule != &rs[got.Index] {
		t.Errorf("Rule does not point at rules[%d]; the Rules tab would show a copy that drifts", got.Index)
	}
}

func TestDecideWithoutRules(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		rules []model.Rule
	}{
		{"nil", nil},
		{"empty", []model.Rule{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := rules.Decide(tt.rules, rules.Context{})
			if err != nil {
				t.Fatalf("Decide: unexpected error %v", err)
			}
			if diff := cmp.Diff(model.RuleDecision{Index: -1}, got); diff != "" {
				t.Errorf("Decide (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDecideProgrammerErrorsAreNotGitLabErrors(t *testing.T) {
	t.Parallel()

	changes := &model.Changes{Paths: []string{"src/*.go"}}
	exists := &model.Exists{Paths: []string{"README.md"}}
	tests := []struct {
		name string
		rule model.Rule
		ctx  func(*rules.Context)
	}{
		{"changes_without_Changes", model.Rule{Changes: changes}, func(c *rules.Context) { c.Changes = nil }},
		{"exists_without_Exists", model.Rule{Exists: exists}, func(c *rules.Context) { c.Exists = nil }},
		{"clause_kind_zero", model.Rule{If: "$A", Clauses: []model.ClauseKind{0}}, nil},
		{"clause_kind_outside_the_enum", model.Rule{If: "$A", Clauses: []model.ClauseKind{model.ClauseExists + 1}}, nil},
		{"clause_listed_twice", model.Rule{If: "$A", Clauses: []model.ClauseKind{model.ClauseIf, model.ClauseIf}}, nil},
		{"clauses_name_changes_the_rule_lacks", model.Rule{If: "$A", Clauses: []model.ClauseKind{model.ClauseIf, model.ClauseChanges}}, nil},
		{"clauses_leave_out_the_rules_changes", model.Rule{If: "$A", Changes: changes, Clauses: []model.ClauseKind{model.ClauseIf}}, nil},
		{"clauses_leave_out_the_rules_exists", model.Rule{Exists: exists, Clauses: []model.ClauseKind{}}, nil},
		{"clauses_leave_out_the_rules_if", model.Rule{If: "$A", Changes: changes, Clauses: []model.ClauseKind{model.ClauseChanges}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			row := decideRow{Name: tt.name, Vars: map[string]string{"A": "x"}, Base: changesBaseRow{Profile: &[]string{"src/a.go"}}, Tree: decideTreeRow{Top: &[]string{"README.md"}}}
			ctx, _, _ := decideContext(t, row)
			if tt.ctx != nil {
				tt.ctx(&ctx)
			}
			rs := []model.Rule{tt.rule}

			got, err := rules.Decide(rs, ctx)
			if err == nil {
				t.Fatalf("Decide: no error; decision %+v", got)
			}
			var re *rules.RuleError
			if errors.As(err, &re) {
				t.Errorf("Decide: %v is a *rules.RuleError; SeedText would report %q, which GitLab never raises", err, re.SeedText(decideJob))
			}
			var ce *rules.ConditionError
			if errors.As(err, &ce) {
				t.Errorf("Decide: %v is a *rules.ConditionError; no if: raised anything", err)
			}
			if got.Matched || got.Index != -1 || got.Rule != nil {
				t.Errorf("Decide failed and still reports a match: %+v", got)
			}
		})
	}
}

func TestDecideCarriesTheChangesDecision(t *testing.T) {
	t.Parallel()

	table := loadChangesTable(t)
	for _, row := range table.Cases {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			clause := model.Changes{Paths: row.Clause.Paths, CompareTo: row.Clause.CompareTo}
			expand := patternExpander(t, row.Vars)
			direct, derr := rules.NewChanges(baseOf(row.Base, newFakeRepo(t, row.Repo))).Eval(clause, expand)

			ctx := rules.Context{
				Env:     rules.MapEnv{Variables: row.Vars},
				Target:  lexTarget(t, ""),
				Changes: rules.NewChanges(baseOf(row.Base, newFakeRepo(t, row.Repo))),
				Exists:  rules.NewExists(&fakeTree{t: t, rev: existsRev}, existsRev),
				Expand:  expand,
			}
			got, err := rules.Decide([]model.Rule{{Changes: &clause}}, ctx)

			if derr != nil {
				var re *rules.RuleError
				if !errors.As(err, &re) {
					t.Fatalf("Decide: error %v, want a *rules.RuleError for Eval's %v", err, derr)
				}
				var cte *rules.CompareToError
				if re.Index != 0 || !errors.As(err, &cte) || err.Error() != derr.Error() {
					t.Errorf("Decide: RuleError{Index: %d} %q, want Index 0 wrapping Eval's %q", re.Index, err, derr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Decide: unexpected error %v", err)
			}
			want := model.ClauseVerdict{Kind: model.ClauseChanges, Satisfied: direct.Satisfied, Reason: direct.Reason, Pattern: direct.Pattern, Path: direct.Path}
			checkOneVerdict(t, want, got)
		})
	}
}

func TestDecideCarriesTheExistsDecision(t *testing.T) {
	t.Parallel()

	table := loadExistsTable(t)
	for _, row := range table.Cases {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			newExists := func() *rules.Exists {
				if row.NoTree {
					return rules.NewExists(nil, existsRev)
				}
				tree := &fakeTree{t: t, rev: existsRev, top: row.Top, all: row.All}
				if row.TreeError != "" {
					tree.err = errors.New(row.TreeError)
				}
				return rules.NewExists(tree, existsRev)
			}
			clause := model.Exists{Paths: row.Clause.Paths, Project: row.Clause.Project, Ref: row.Clause.Ref}
			expand := patternExpander(t, row.Vars)
			direct := newExists().Eval(clause, expand)

			ctx := rules.Context{
				Env:     rules.MapEnv{Variables: row.Vars},
				Target:  lexTarget(t, ""),
				Changes: rules.NewChanges(rules.Base{}),
				Exists:  newExists(),
				Expand:  expand,
			}
			got, err := rules.Decide([]model.Rule{{Exists: &clause}}, ctx)
			if err != nil {
				t.Fatalf("Decide: unexpected error %v", err)
			}
			want := model.ClauseVerdict{Kind: model.ClauseExists, Satisfied: direct.Satisfied, Reason: direct.Reason, Pattern: direct.Pattern, Path: direct.Path}
			checkOneVerdict(t, want, got)
		})
	}
}

func checkOneVerdict(t *testing.T, want model.ClauseVerdict, got model.RuleDecision) {
	t.Helper()

	if len(got.Evaluations) != 1 || len(got.Evaluations[0].Clauses) != 1 {
		t.Fatalf("Decide over one rule of one clause recorded %+v", got.Evaluations)
	}
	if diff := cmp.Diff(want, got.Evaluations[0].Clauses[0]); diff != "" {
		t.Errorf("verdict (-direct Eval +Decide):\n%s", diff)
	}
	if got.Matched != want.Satisfied || got.Evaluations[0].Satisfied != want.Satisfied {
		t.Errorf("Matched = %v, rule Satisfied = %v, want both %v", got.Matched, got.Evaluations[0].Satisfied, want.Satisfied)
	}
}

func TestDecideTableCoverage(t *testing.T) {
	t.Parallel()

	table := loadDecideTable(t)
	cited := make(map[string]int, len(decideFacts))
	matched, unmatched, errs, condErrs, probed := 0, 0, 0, 0, 0
	for _, row := range table.Cases {
		for _, f := range decideFacts {
			if strings.Contains(row.Source, f) {
				cited[f]++
			}
		}
		switch {
		case row.Want.ErrorType == errorRule:
			errs++
		case row.Want.ErrorType == errorCondition:
			condErrs++
		case *row.Want.Matched:
			matched++
		default:
			unmatched++
		}
		if row.Server != "" || row.Probe != "" {
			probed++
		}
	}
	parts := make([]string, 0, len(decideFacts))
	for _, f := range decideFacts {
		if cited[f] == 0 {
			t.Errorf("no row of %s cites %s", decideCasesFile, f)
		}
		parts = append(parts, fmt.Sprintf("%s %d", f, cited[f]))
	}
	if errs == 0 || condErrs == 0 {
		t.Errorf("%s: %d rule errors, %d condition errors; each kind needs a row", decideCasesFile, errs, condErrs)
	}
	t.Logf("decide table: %d rows - %d matched, %d unmatched, %d rule errors, %d condition errors, %d with a server answer or an explicit probe; by fact: %s",
		len(table.Cases), matched, unmatched, errs, condErrs, probed, strings.Join(parts, ", "))
}

func TestDecideMasksClauseTexts(t *testing.T) {
	t.Parallel()

	const secret, masked = "s3cr3t", "[MASKED]"
	vars := map[string]string{"SECRET": secret}
	absentRef := changesRepoRow{Commits: map[string]string{secret: scriptAbsent, "refs/remotes/origin/" + secret: scriptAbsent}}

	tests := []struct {
		name                        string
		rule                        model.Rule
		base                        changesBaseRow
		repo                        changesRepoRow
		tree                        decideTreeRow
		inPattern, inPath, inReason bool
	}{
		{
			name:      "changes_pattern_and_path",
			rule:      model.Rule{Changes: &model.Changes{Paths: []string{"$SECRET/*"}}},
			base:      changesBaseRow{Profile: &[]string{secret + "/a.go"}},
			inPattern: true, inPath: true,
		},
		{
			name:     "changes_reason_naming_the_compare_to",
			rule:     model.Rule{Changes: &model.Changes{Paths: []string{"src/*.go"}, CompareTo: "$SECRET"}},
			base:     changesBaseRow{Head: "H", Default: "main", Clone: "incomplete"},
			repo:     absentRef,
			inReason: true,
		},
		{
			name:      "exists_pattern_and_path",
			rule:      model.Rule{Exists: &model.Exists{Paths: []string{"$SECRET/*"}}},
			tree:      decideTreeRow{All: &[]string{"README.md", secret + "/a.go"}},
			inPattern: true, inPath: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			decide := func(mask func(string) string) model.ClauseVerdict {
				row := decideRow{Name: tt.name, Vars: vars, Base: tt.base, Repo: tt.repo, Tree: tt.tree}
				ctx, _, _ := decideContext(t, row)
				ctx.MaskText = mask
				got, err := rules.Decide([]model.Rule{tt.rule}, ctx)
				if err != nil {
					t.Fatalf("Decide: unexpected error %v", err)
				}
				if len(got.Evaluations) != 1 || len(got.Evaluations[0].Clauses) != 1 {
					t.Fatalf("Decide over one rule of one clause recorded %+v", got.Evaluations)
				}
				return got.Evaluations[0].Clauses[0]
			}

			plain := decide(nil)
			for _, f := range []struct {
				name, text string
				want       bool
			}{
				{"Pattern", plain.Pattern, tt.inPattern},
				{"Path", plain.Path, tt.inPath},
				{"Reason", plain.Reason, tt.inReason},
			} {
				if f.want && !strings.Contains(f.text, secret) {
					t.Errorf("without a mask %s = %q does not show the secret; the case proves nothing", f.name, f.text)
				}
			}

			got := decide(func(s string) string { return strings.ReplaceAll(s, secret, masked) })
			want := plain
			want.Reason = strings.ReplaceAll(plain.Reason, secret, masked)
			want.Pattern = strings.ReplaceAll(plain.Pattern, secret, masked)
			want.Path = strings.ReplaceAll(plain.Path, secret, masked)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("masked verdict (-want +got):\n%s", diff)
			}
			if s := fmt.Sprintf("%+v", got); strings.Contains(s, secret) {
				t.Errorf("masked verdict still shows the secret: %s", s)
			}
		})
	}
}

func TestDecideMasksTheFailingClauseNotTheError(t *testing.T) {
	t.Parallel()

	const secret, masked = "s3cr3t", "[MASKED]"
	row := decideRow{
		Name: "compare_to_error",
		Vars: map[string]string{"SECRET": secret},
		Base: changesBaseRow{Head: "H", Default: "main", Clone: "complete"},
		Repo: changesRepoRow{Commits: map[string]string{secret: scriptAbsent, "refs/remotes/origin/" + secret: scriptAbsent}},
	}
	ctx, _, _ := decideContext(t, row)
	var seen []string
	ctx.MaskText = func(s string) string {
		seen = append(seen, s)
		return strings.ReplaceAll(s, secret, masked)
	}
	rs := []model.Rule{{Changes: &model.Changes{Paths: []string{"src/*.go"}, CompareTo: "$SECRET"}}}

	got, err := rules.Decide(rs, ctx)
	var re *rules.RuleError
	if !errors.As(err, &re) {
		t.Fatalf("Decide: error %T %v, want a *rules.RuleError", err, err)
	}
	var cte *rules.CompareToError
	if !errors.As(err, &cte) {
		t.Fatalf("Decide: error %v does not unwrap to a *rules.CompareToError", err)
	}
	if cte.Ref != secret {
		t.Errorf("CompareToError.Ref = %q, want the expanded ref %q unmasked: the mask is the display's", cte.Ref, secret)
	}
	if err.Error() != compareToInvalid {
		t.Errorf("RuleError.Error() = %q, want GitLab's %q verbatim", err.Error(), compareToInvalid)
	}
	if want := "Failed to parse rule for " + decideJob + ": " + compareToInvalid; re.SeedText(decideJob) != want {
		t.Errorf("SeedText = %q, want %q", re.SeedText(decideJob), want)
	}

	if len(got.Evaluations) != 1 || len(got.Evaluations[0].Clauses) != 1 {
		t.Fatalf("Decide recorded %+v, want the failing rule with its one clause", got.Evaluations)
	}
	if !slices.Contains(seen, compareToInvalid) {
		t.Errorf("MaskText saw %q; the failing clause's reason %q did not go through it", seen, compareToInvalid)
	}
	if r := got.Evaluations[0].Clauses[0].Reason; r != compareToInvalid {
		t.Errorf("failing clause Reason = %q, want the masked error text %q", r, compareToInvalid)
	}
}
