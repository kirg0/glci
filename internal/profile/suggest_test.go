package profile_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/profile"
	"github.com/kiril/glci/internal/yamlutil"
)

const searchCasesFile = "../../testdata/suggest/search.yaml"

var pipelineSources = []string{
	"push", "web", "trigger", "schedule", "api", "external", "pipeline", "chat", "webide",
	"merge_request_event", "external_pull_request_event", "parent_pipeline", "ondemand_dast_scan",
	"ondemand_dast_validation", "security_orchestration_policy", "container_registry_push",
	"duo_workflow", "pipeline_execution_policy_schedule", "dependency_management_security_update",
}

type searchCase struct {
	Name          string          `yaml:"name"`
	Why           string          `yaml:"why"`
	DefaultBranch string          `yaml:"default_branch"`
	Defined       []string        `yaml:"defined"`
	Lists         []listRow       `yaml:"lists"`
	Base          candidateRow    `yaml:"base"`
	BaseOutcome   outcomeRow      `yaml:"base_outcome"`
	Calls         []callRow       `yaml:"calls"`
	Suggested     []suggestionRow `yaml:"suggested"`
	Uncovered     []string        `yaml:"uncovered"`
	Covered       *int64          `yaml:"covered"`
	Total         *int64          `yaml:"total"`
}

type listRow struct {
	Job        string   `yaml:"job"`
	Workflow   bool     `yaml:"workflow"`
	Conditions []string `yaml:"conditions"`
}

type variableRow struct {
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

type candidateRow struct {
	Source    string        `yaml:"source"`
	Ref       string        `yaml:"ref"`
	Tag       bool          `yaml:"tag"`
	Variables []variableRow `yaml:"variables"`
	Unset     []string      `yaml:"unset"`
}

type jobRow struct {
	Job  string `yaml:"job"`
	Rule int64  `yaml:"rule"`
}

type outcomeRow struct {
	Workflow *int64   `yaml:"workflow"`
	Created  bool     `yaml:"created"`
	Jobs     []jobRow `yaml:"jobs"`
}

type callRow struct {
	Candidate candidateRow `yaml:"candidate"`
	Outcome   *outcomeRow  `yaml:"outcome"`
	Fails     bool         `yaml:"fails"`
}

type suggestionRow struct {
	Source      string        `yaml:"source"`
	Ref         string        `yaml:"ref"`
	Tag         bool          `yaml:"tag"`
	Variables   []variableRow `yaml:"variables"`
	Unset       []string      `yaml:"unset"`
	Description string        `yaml:"description"`
	Covers      []string      `yaml:"covers"`
}

func loadSearchCases(t *testing.T) []searchCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(searchCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []searchCase
	dec, err := yamlutil.Decode(searchCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", searchCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", searchCasesFile, u.Msg)
	}
	for _, d := range dec.Dupes {
		t.Errorf("%s: %s", searchCasesFile, d.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", searchCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "":
			t.Fatalf("row %d lacks a name or a why", i+1)
		case row.Lists == nil || row.Defined == nil || row.Calls == nil || row.Suggested == nil || row.Uncovered == nil || row.Covered == nil || row.Total == nil:
			t.Fatalf("row %s leaves out one of lists, defined, calls, suggested, uncovered, covered, total; each is stated on every row", row.Name)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q", i+1, row.Name)
		}
		for j, c := range row.Calls {
			if c.Outcome == nil {
				t.Fatalf("row %s, call %d states no outcome; a failing call states the one it would have had", row.Name, j+1)
			}
		}
		seen[row.Name] = true
	}

	return rows
}

func candidateOf(r candidateRow) profile.Candidate {
	c := profile.Candidate{Source: r.Source, Ref: r.Ref, Tag: r.Tag, Unset: r.Unset}
	for _, v := range r.Variables {
		c.Variables = append(c.Variables, profile.Variable{Name: v.Name, Value: v.Value})
	}

	return c
}

func decisionOf(rule int64) profile.Decision {
	if rule == 0 {
		return profile.Decision{Index: -1}
	}

	return profile.Decision{Matched: true, Index: int(rule) - 1}
}

func outcomeOf(r outcomeRow) profile.Outcome {
	o := profile.Outcome{Created: r.Created}
	if r.Workflow != nil {
		d := decisionOf(*r.Workflow)
		o.Workflow = &d
	}
	for _, j := range r.Jobs {
		o.Jobs = append(o.Jobs, profile.JobDecision{Job: j.Job, Decision: decisionOf(j.Rule)})
	}

	return o
}

func goalOf(t *testing.T, text string) profile.Goal {
	t.Helper()

	subject, rule := "", 0
	if s, ok := strings.CutSuffix(text, " no rule"); ok {
		subject = s
	} else {
		i := strings.LastIndex(text, " rule ")
		n, err := strconv.Atoi(text[i+len(" rule "):])
		if i <= 0 || err != nil || n <= 0 {
			t.Fatalf("goal %q is neither \"<job> rule N\" nor \"<job> no rule\"", text)
		}
		subject, rule = text[:i], n
	}
	if subject == "workflow" {
		return profile.Goal{Workflow: true, Rule: rule}
	}

	return profile.Goal{Job: subject, Rule: rule}
}

func goalsOf(t *testing.T, texts []string) []profile.Goal {
	t.Helper()

	out := make([]profile.Goal, 0, len(texts))
	for _, text := range texts {
		out = append(out, goalOf(t, text))
	}

	return out
}

func inputOf(t *testing.T, row searchCase) profile.SuggestInput {
	t.Helper()

	target, srcErrs := gitlabver.Resolve(gitlabver.Sources{})
	if len(srcErrs) > 0 {
		t.Fatalf("resolving the default target: %v", srcErrs)
	}
	in := profile.SuggestInput{
		Base:          candidateOf(row.Base),
		BaseOutcome:   outcomeOf(row.BaseOutcome),
		Sources:       append([]string{}, pipelineSources...),
		DefaultBranch: row.DefaultBranch,
		Target:        target,
	}
	for _, l := range row.Lists {
		in.Lists = append(in.Lists, profile.RuleList{Job: l.Job, Workflow: l.Workflow, Conditions: l.Conditions})
	}
	defined := append([]string{}, row.Defined...)
	in.Defined = func(name string) bool {
		for _, d := range defined {
			if d == name {
				return true
			}
		}

		return false
	}

	return in
}

type fakeRun struct {
	t     *testing.T
	row   searchCase
	asked []profile.Candidate
}

func (f *fakeRun) run(c profile.Candidate) (profile.Outcome, bool) {
	f.t.Helper()

	n := len(f.asked)
	f.asked = append(f.asked, c)
	if n >= len(f.row.Calls) {
		f.t.Fatalf("candidate %d was resolved, but the row states %d: %+v\nwhy: %s", n+1, len(f.row.Calls), c, f.row.Why)
	}
	want := candidateOf(f.row.Calls[n].Candidate)
	if diff := cmp.Diff(want, c, cmpopts.EquateEmpty()); diff != "" {
		f.t.Fatalf("candidate %d (-row +asked):\n%s\nwhy: %s", n+1, diff, f.row.Why)
	}
	call := f.row.Calls[n]

	return outcomeOf(*call.Outcome), !call.Fails
}

func TestSuggestMatchesTheTable(t *testing.T) {
	t.Parallel()

	for _, row := range loadSearchCases(t) {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			first := &fakeRun{t: t, row: row}
			got := profile.Suggest(inputOf(t, row), first.run)
			second := &fakeRun{t: t, row: row}
			again := profile.Suggest(inputOf(t, row), second.run)

			if diff := cmp.Diff(got, again); diff != "" {
				t.Errorf("two runs differ (-first +second):\n%s", diff)
			}
			if len(first.asked) != len(row.Calls) {
				t.Errorf("%d candidates resolved, the row states %d\nwhy: %s", len(first.asked), len(row.Calls), row.Why)
			}
			if got.Resolves != len(first.asked) {
				t.Errorf("Resolves = %d, but run was called %d times", got.Resolves, len(first.asked))
			}
			if got.Covered != int(*row.Covered) || got.Total != int(*row.Total) {
				t.Errorf("branches %d/%d, want %d/%d\nwhy: %s", got.Covered, got.Total, *row.Covered, *row.Total, row.Why)
			}
			if diff := cmp.Diff(goalsOf(t, row.Uncovered), got.Uncovered, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("uncovered (-row +got):\n%s\nwhy: %s", diff, row.Why)
			}
			if got.Covered+len(got.Uncovered) != got.Total {
				t.Errorf("covered %d and uncovered %d do not add up to total %d", got.Covered, len(got.Uncovered), got.Total)
			}

			want := make([]profile.Suggestion, 0, len(row.Suggested))
			descriptions := make([]string, 0, len(row.Suggested))
			for _, s := range row.Suggested {
				want = append(want, profile.Suggestion{
					Candidate: candidateOf(candidateRow{Source: s.Source, Ref: s.Ref, Tag: s.Tag, Variables: s.Variables, Unset: s.Unset}),
					Covers:    goalsOf(t, s.Covers),
				})
				descriptions = append(descriptions, s.Description)
			}
			if diff := cmp.Diff(want, got.Suggested, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("suggested (-row +got):\n%s\nwhy: %s", diff, row.Why)
			}
			gotDescriptions := make([]string, 0, len(got.Suggested))
			for _, s := range got.Suggested {
				gotDescriptions = append(gotDescriptions, s.Description())
			}
			if diff := cmp.Diff(descriptions, gotDescriptions); diff != "" {
				t.Errorf("descriptions (-row +got):\n%s\nwhy: %s", diff, row.Why)
			}
		})
	}
}

func TestSuggestBudget(t *testing.T) {
	t.Parallel()

	if profile.SuggestBudget != 1024 {
		t.Errorf("SuggestBudget = %d, want 1024 (ADR-0259 D4)", profile.SuggestBudget)
	}

	const dims = 60
	var lists []profile.RuleList
	var goals []profile.Goal
	for i := range dims {
		job := fmt.Sprintf("job%02d", i)
		lists = append(lists, profile.RuleList{Job: job, Conditions: []string{fmt.Sprintf(`$V%02d == "x"`, i)}})
		goals = append(goals, profile.Goal{Job: job, Rule: 1}, profile.Goal{Job: job})
	}
	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	in := profile.SuggestInput{
		Lists:   lists,
		Base:    profile.Candidate{Source: "push", Ref: "main"},
		Sources: pipelineSources,
		Target:  target,
	}

	tests := []struct {
		name     string
		resolves bool
		why      string
	}{
		{name: "candidates that cover nothing", resolves: true, why: "ADR-0259 D4: at most 1024 resolves of candidates, though 60 + 1770 are there"},
		{name: "candidates that fail", resolves: false, why: "ADR-0259 corrections: a candidate that does not resolve counts against the budget"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			got := profile.Suggest(in, func(profile.Candidate) (profile.Outcome, bool) {
				calls++

				return profile.Outcome{}, tt.resolves
			})
			if calls != 1024 || got.Resolves != 1024 {
				t.Errorf("run called %d times, Resolves = %d; want 1024 and 1024\nwhy: %s", calls, got.Resolves, tt.why)
			}
			if len(got.Suggested) != 1 {
				t.Errorf("suggested %d profiles, want the base alone: no candidate covered a goal", len(got.Suggested))
			}
			if diff := cmp.Diff(goals, got.Uncovered); diff != "" {
				t.Errorf("uncovered (-want +got):\n%s", diff)
			}
			if got.Covered != 0 || got.Total != 2*dims {
				t.Errorf("branches %d/%d, want 0/%d", got.Covered, got.Total, 2*dims)
			}
		})
	}
}

func TestSuggestNeverAsksWhenTheBaseCoversAll(t *testing.T) {
	t.Parallel()

	noRule := profile.JobDecision{Job: "build", Decision: profile.Decision{Index: -1}}
	ruleOne := profile.JobDecision{Job: "build", Decision: profile.Decision{Matched: true}}
	tests := []struct {
		name  string
		base  []profile.JobDecision
		calls int
		why   string
	}{
		{name: "control: a goal left", base: []profile.JobDecision{noRule}, calls: 1, why: "build rule 1 is left, so the one candidate is resolved"},
		{name: "every goal covered", base: []profile.JobDecision{noRule, ruleOne}, calls: 0, why: "ADR-0259 D4: the search stops once every goal is covered, before the first candidate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			target, _ := gitlabver.Resolve(gitlabver.Sources{})
			in := profile.SuggestInput{
				Lists:       []profile.RuleList{{Job: "build", Conditions: []string{`$X == "1"`}}},
				Base:        profile.Candidate{Source: "push", Ref: "main"},
				BaseOutcome: profile.Outcome{Created: true, Jobs: tt.base},
				Sources:     pipelineSources,
				Target:      target,
			}
			calls := 0
			got := profile.Suggest(in, func(profile.Candidate) (profile.Outcome, bool) {
				calls++

				return profile.Outcome{}, true
			})
			if calls != tt.calls || got.Resolves != tt.calls {
				t.Errorf("run called %d times, Resolves = %d; want %d\nwhy: %s", calls, got.Resolves, tt.calls, tt.why)
			}
			if len(got.Suggested) != 1 {
				t.Errorf("suggested %d profiles, want the base alone", len(got.Suggested))
			}
		})
	}
}
