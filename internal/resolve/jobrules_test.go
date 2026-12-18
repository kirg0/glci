package resolve_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	jobRulesCasesFile        = "../../testdata/jobrules/cases.yaml"
	jobRulesAllowFailureFile = "../../testdata/jobrules/allow_failure.yaml"
	jobRulesOverridesFile    = "../../testdata/jobrules/overrides.yaml"
	jobRulesMatrixFile       = "../../testdata/jobrules/matrix.yaml"
)

type jobRulesCase struct {
	Name       string           `yaml:"name"`
	Src        string           `yaml:"src"`
	Vars       []workflowVar    `yaml:"vars"`
	Changes    *jobRulesChanges `yaml:"changes"`
	Phase9     bool             `yaml:"phase9"`
	Want       jobRulesWant     `yaml:"want"`
	Source     string           `yaml:"source"`
	Server     string           `yaml:"server"`
	Probe      string           `yaml:"probe"`
	OracleOpen string           `yaml:"oracle_open"`
	Pending    string           `yaml:"pending"`
	Upstream   []string         `yaml:"upstream"`
}

type jobRulesChanges struct {
	Source  string   `yaml:"source"`
	Changed []string `yaml:"changed"`
}

type jobRulesWant struct {
	Jobs  *[]jobWant     `yaml:"jobs"`
	Diags []jobRulesDiag `yaml:"diags"`
}

type jobRulesDiag struct {
	Code string `yaml:"code"`
	Msg  string `yaml:"msg"`
}

func jobRulesDiagsOf(l errs.List) []jobRulesDiag {
	out := make([]jobRulesDiag, 0, len(l.Errs))
	for _, e := range l.Errs {
		out = append(out, jobRulesDiag{Code: e.Code, Msg: e.Msg})
	}

	return out
}

type jobWant struct {
	Name         string            `yaml:"name"`
	Path         string            `yaml:"path"`
	Included     *bool             `yaml:"included"`
	When         string            `yaml:"when"`
	Index        *int              `yaml:"index"`
	Evaluations  *int              `yaml:"evaluations"`
	Policy       *policyWant       `yaml:"policy"`
	AllowFailure *allowFailureWant `yaml:"allow_failure"`
	Env          map[string]string `yaml:"env"`
	EnvOrder     []string          `yaml:"env_order"`
	Err          string            `yaml:"err"`

	Needs         *[]needWant `yaml:"needs"`
	StartIn       string      `yaml:"start_in"`
	Interruptible string      `yaml:"interruptible"`
}

type needWant struct {
	Job      string `yaml:"job"`
	Project  string `yaml:"project"`
	Pipeline string `yaml:"pipeline"`
	Ref      string `yaml:"ref"`
	Optional bool   `yaml:"optional"`
}

func needsOfWant(needs []model.Need) []needWant {
	out := make([]needWant, 0, len(needs))
	for _, n := range needs {
		out = append(out, needWant{Job: n.Job, Project: n.Project, Pipeline: n.Pipeline, Ref: n.Ref, Optional: n.Optional})
	}

	return out
}

type policyWant struct {
	DefaultOnly *bool `yaml:"default_only"`
	Included    *bool `yaml:"included"`
}

type allowFailureWant struct {
	Allowed     *bool `yaml:"allowed"`
	ExitCodes   []int `yaml:"exit_codes"`
	NoExitCodes bool  `yaml:"no_exit_codes"`
}

func loadJobRulesCases(t *testing.T, file string, needAllowFailure bool) []jobRulesCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(file))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []jobRulesCase
	dec, err := yamlutil.Decode(file, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", file, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", file, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", file)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		if row.Name == "" || row.Src == "" {
			t.Fatalf("%s: row %d: name and src are required", file, i+1)
		}
		if seen[row.Name] {
			t.Fatalf("%s: duplicate name %q", file, row.Name)
		}
		seen[row.Name] = true
		if row.Source == "" {
			t.Fatalf("%s: row %q names no source; an expectation nobody can trace back is a guess", file, row.Name)
		}
		if row.Want.Jobs == nil {
			t.Fatalf("%s: row %q: want.jobs is required ([] for none)", file, row.Name)
		}
		for _, j := range *row.Want.Jobs {
			if j.Name == "" || j.Included == nil || j.When == "" {
				t.Fatalf("%s: row %q: a job states name, included and when", file, row.Name)
			}
			switch j.Path {
			case "rules":
				if j.Index == nil {
					t.Fatalf("%s: row %q: job %q on the rules path states index", file, row.Name, j.Name)
				}
				if j.Policy != nil {
					t.Fatalf("%s: row %q: job %q on the rules path states a policy", file, row.Name, j.Name)
				}
			case "policy":
				if j.Policy == nil || j.Policy.DefaultOnly == nil || j.Policy.Included == nil {
					t.Fatalf("%s: row %q: job %q on the policy path states policy.default_only and policy.included", file, row.Name, j.Name)
				}
				if j.Index != nil || j.Evaluations != nil {
					t.Fatalf("%s: row %q: job %q on the policy path states a rule index", file, row.Name, j.Name)
				}
			default:
				t.Fatalf("%s: row %q: job %q: path is rules or policy, not %q", file, row.Name, j.Name, j.Path)
			}
			switch j.Err {
			case "", "condition", "rule", "policy", "any":
			default:
				t.Fatalf("%s: row %q: job %q: unknown err kind %q", file, row.Name, j.Name, j.Err)
			}
			if needAllowFailure && j.AllowFailure == nil {
				t.Fatalf("%s: row %q: job %q states no allow_failure", file, row.Name, j.Name)
			}
			if af := j.AllowFailure; af != nil && af.NoExitCodes && af.ExitCodes != nil {
				t.Fatalf("%s: row %q: job %q states exit_codes and no_exit_codes", file, row.Name, j.Name)
			}
			if j.StartIn != "" {
				if _, err := time.ParseDuration(j.StartIn); err != nil {
					t.Fatalf("%s: row %q: job %q: start_in: %v", file, row.Name, j.Name, err)
				}
			}
			switch j.Interruptible {
			case "", "true", "false", "unset":
			default:
				t.Fatalf("%s: row %q: job %q: interruptible is true, false or unset, not %q", file, row.Name, j.Name, j.Interruptible)
			}
		}
	}

	return rows
}

// Built per call: the changes: evaluator memoizes per profile
func jobRulesOptions(row jobRulesCase) (resolve.WorkflowOptions, resolve.JobRulesOptions) {
	wf := resolve.WorkflowOptions{Variables: cliVars(row.Vars)}
	jr := resolve.JobRulesOptions{Variables: cliVars(row.Vars)}
	if row.Changes != nil {
		wf.Changes = rules.NewChanges(rules.Base{Source: row.Changes.Source, Changed: row.Changes.Changed})
		jr.Changes = rules.NewChanges(rules.Base{Source: row.Changes.Source, Changed: row.Changes.Changed})
	}

	return wf, jr
}

func jobRulesState(t *testing.T, row jobRulesCase) *resolve.State {
	t.Helper()

	var st *resolve.State
	if len(row.Upstream) == 0 {
		st = typedState(t, row.Src)
	} else {
		st = typedStateReporting(t, row.Src, row.Upstream)
	}
	if row.Phase9 {
		wf, _ := jobRulesOptions(row)
		if diags := runPhase(t, resolve.NewWorkflowPhase(wf), st); !diags.IsEmpty() {
			t.Fatalf("phase 9 reported on the input; the row is about phase 11:\n%s", renderTypedDiags(diags))
		}
	}
	if st.Jobs != nil {
		t.Fatalf("State.Jobs = %d entries before phase 10 ran, want nil", len(st.Jobs))
	}
	seedInstances(t, st)

	return st
}

func seedInstances(t *testing.T, st *resolve.State) {
	t.Helper()

	if diags := runPhase(t, resolve.NewMatrixPhase(), st); !diags.IsEmpty() {
		t.Fatalf("phase 10 reported on the input; the row is about phase 11:\n%s", renderTypedDiags(diags))
	}
}

func TestJobRulesPhase(t *testing.T) {
	t.Parallel()

	runJobRulesTable(t, loadJobRulesCases(t, jobRulesCasesFile, false))
}

func TestJobRulesAllowFailure(t *testing.T) {
	t.Parallel()

	runJobRulesTable(t, loadJobRulesCases(t, jobRulesAllowFailureFile, true))
}

func TestJobRulesOverrides(t *testing.T) {
	t.Parallel()

	runJobRulesTable(t, loadJobRulesCases(t, jobRulesOverridesFile, false))
}

func TestJobRulesPerInstance(t *testing.T) {
	t.Parallel()

	runJobRulesTable(t, loadJobRulesCases(t, jobRulesMatrixFile, false))
}

func runJobRulesTable(t *testing.T, rows []jobRulesCase) {
	t.Helper()

	open, pending := 0, 0
	for _, row := range rows {
		if row.OracleOpen != "" {
			open++
		}
		if row.Pending != "" {
			pending++
		}
	}
	t.Logf("jobrules table: %d rows, %d oracle open, %d pending", len(rows), open, pending)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if row.Pending != "" {
				t.Skip(row.Pending)
			}
			if row.OracleOpen != "" {
				t.Logf("oracle open: %s", row.OracleOpen)
			}

			st := jobRulesState(t, row)
			reference := jobRulesState(t, row)
			seeds := seedsOf(st.Jobs)
			before := st.Diag.Len()

			_, opts := jobRulesOptions(row)
			phase := resolve.NewJobRulesPhase(opts)
			diags := runPhase(t, phase, st)
			if diff := cmp.Diff(row.Want.Diags, jobRulesDiagsOf(diags), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("phase 11 diagnostics (-want +got):\n%s\n%s", diff, renderTypedDiags(diags))
			}
			if st.Diag.Len() != before {
				t.Errorf("State.Diag grew from %d to %d over phase 11", before, st.Diag.Len())
			}
			if st.Halted() {
				t.Error("phase 11 halted the run")
			}

			checkJobRulesRow(t, row, st, seeds)
			if diff := cmp.Diff(reference.Typed, st.Typed); diff != "" {
				t.Errorf("phase 11 changed State.Typed (-before +after):\n%s", diff)
			}

			first := summarizeJobs(st.Jobs)
			seedInstances(t, st)
			if diff := cmp.Diff(row.Want.Diags, jobRulesDiagsOf(runPhase(t, phase, st)), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("phase 11 diagnostics on its second run (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(first, summarizeJobs(st.Jobs)); diff != "" {
				t.Errorf("a second run of phase 11 over the same state decided differently (-first +second):\n%s", diff)
			}

			inPipeline := jobRulesInPipeline(t, row)
			if diff := cmp.Diff(first, summarizeJobs(inPipeline.Jobs)); diff != "" {
				t.Errorf("phase 11 inside the pipeline decided differently from phase 11 alone (-alone +pipeline):\n%s", diff)
			}
		})
	}
}

func jobRulesInPipeline(t *testing.T, row jobRulesCase) *resolve.State {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File:   rootFile,
		Source: []byte(row.Src),
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	wf, jr := jobRulesOptions(row)
	phases := realPhases()
	if row.Phase9 {
		phases = append(phases, resolve.NewWorkflowPhase(wf))
	}
	phases = append(phases, resolve.NewMatrixPhase(), resolve.NewJobRulesPhase(jr))
	mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)
	wantCodes := slices.Clone(row.Upstream)
	for _, d := range row.Want.Diags {
		wantCodes = append(wantCodes, d.Code)
	}
	if diff := cmp.Diff(wantCodes, codesOfDiags(st.Diag), cmpopts.EquateEmpty()); diff != "" {
		t.Fatalf("the pipeline up to phase 11 reported other than the row's upstream and phase 11 codes (-want +got):\n%s\n%s",
			diff, renderTypedDiags(st.Diag))
	}

	return st
}

func typedStateReporting(t *testing.T, src string, codes []string) *resolve.State {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File:   rootFile,
		Source: []byte(src),
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	mustPipeline(t, resolve.PipelineOptions{Phases: realPhases()}).Run(context.Background(), st)

	if diff := cmp.Diff(codes, codesOfDiags(st.Diag)); diff != "" {
		t.Fatalf("phases 1 to 8 reported other than the row's upstream codes (-upstream +got):\n%s\n%s",
			diff, renderTypedDiags(st.Diag))
	}
	if st.Typed == nil {
		t.Fatal("State.Typed is nil after phase 8")
	}

	return st
}

type jobSummary struct {
	Name                  string
	Included              bool
	When                  model.When
	Decision              model.RuleDecision
	Policy                *model.PolicyDecision
	EffectiveAllowFailure model.AllowFailure
	EffectiveNeeds        []model.Need
	EffectiveStartIn      time.Duration
	EffectiveInterrupt    *bool
	Env                   model.Variables
	Err                   string
}

func summarizeJobs(jobs []model.ResolvedJob) []jobSummary {
	if jobs == nil {
		return nil
	}
	out := make([]jobSummary, 0, len(jobs))
	for _, rj := range jobs {
		s := jobSummary{
			Included:              rj.Included,
			When:                  rj.EffectiveWhen,
			Decision:              rj.Decision,
			Policy:                rj.Policy,
			EffectiveAllowFailure: rj.EffectiveAllowFailure,
			EffectiveNeeds:        rj.EffectiveNeeds,
			EffectiveStartIn:      rj.EffectiveStartIn,
			EffectiveInterrupt:    rj.EffectiveInterruptible,
			Env:                   rj.Env,
		}
		if rj.Job != nil {
			s.Name = rj.Name
		}
		if rj.Err != nil {
			s.Err = rj.Err.Error()
		}
		out = append(out, s)
	}

	return out
}

func visibleOrder(p *model.Pipeline) []string {
	out := []string{}
	for _, name := range p.Order {
		if !strings.HasPrefix(name, ".") && p.Jobs[name] != nil {
			out = append(out, name)
		}
	}

	return out
}

type instanceSeed struct {
	Name                  string
	Instance              int
	Total                 int
	Matrix                model.Variables
	EffectiveNeeds        []model.Need
	EffectiveDependencies []string
}

func seedsOf(jobs []model.ResolvedJob) []instanceSeed {
	out := make([]instanceSeed, 0, len(jobs))
	for _, rj := range jobs {
		out = append(out, instanceSeed{
			Name:                  rj.Name,
			Instance:              rj.Instance,
			Total:                 rj.Total,
			Matrix:                rj.Matrix,
			EffectiveNeeds:        slices.Clone(rj.EffectiveNeeds),
			EffectiveDependencies: slices.Clone(rj.EffectiveDependencies),
		})
	}

	return out
}

func typedNamesOf(jobs []model.ResolvedJob) []string {
	out := make([]string, 0, len(jobs))
	var last *model.Job
	for _, rj := range jobs {
		if rj.Job == nil || rj.Job == last {
			continue
		}
		last = rj.Job
		out = append(out, rj.Job.Name)
	}

	return out
}

func checkJobRulesRow(t *testing.T, row jobRulesCase, st *resolve.State, seeds []instanceSeed) {
	t.Helper()

	want := *row.Want.Jobs
	if st.Jobs == nil {
		t.Fatal("State.Jobs is nil after phase 11 over a typed pipeline; empty is not nil")
	}

	got := make([]string, 0, len(st.Jobs))
	for _, rj := range st.Jobs {
		if rj.Job == nil {
			t.Fatal("a ResolvedJob without its typed job")
		}
		got = append(got, rj.Name)
	}
	wantNames := make([]string, 0, len(want))
	for _, j := range want {
		wantNames = append(wantNames, j.Name)
	}
	if diff := cmp.Diff(wantNames, got); diff != "" {
		t.Fatalf("the jobs of State.Jobs (-want +got):\n%s", diff)
	}
	if len(want) > 0 {
		if diff := cmp.Diff(visibleOrder(st.Typed), typedNamesOf(st.Jobs)); diff != "" {
			t.Errorf("State.Jobs does not follow Typed.Order (-typed +jobs):\n%s", diff)
		}
	}
	if len(st.Jobs) > 0 && len(seeds) != len(st.Jobs) {
		t.Fatalf("phase 11 changed the number of entries from the %d phase 10 seeded to %d", len(seeds), len(st.Jobs))
	}

	for i, w := range want {
		checkResolvedJob(t, w, st.Jobs[i], st.Typed, seeds[i])
	}
}

func checkResolvedJob(t *testing.T, w jobWant, rj model.ResolvedJob, typed *model.Pipeline, seed instanceSeed) {
	t.Helper()

	name := w.Name
	if typed.Jobs[rj.Job.Name] != rj.Job {
		t.Errorf("%s: the ResolvedJob does not point at the typed job %q", name, rj.Job.Name)
	}
	kept := instanceSeed{
		Name:                  rj.Name,
		Instance:              rj.Instance,
		Total:                 rj.Total,
		Matrix:                rj.Matrix,
		EffectiveNeeds:        seed.EffectiveNeeds,
		EffectiveDependencies: rj.EffectiveDependencies,
	}
	if diff := cmp.Diff(seed, kept); diff != "" {
		t.Errorf("%s: phase 11 changed what phase 10 seeded (-phase 10 +phase 11):\n%s", name, diff)
	}
	if rj.Included != *w.Included {
		t.Errorf("%s: Included = %v, want %v (when %q, decision %+v, policy %+v, err %v)",
			name, rj.Included, *w.Included, rj.EffectiveWhen, rj.Decision, rj.Policy, rj.Err)
	}
	if rj.EffectiveWhen != model.When(w.When) {
		t.Errorf("%s: EffectiveWhen = %q, want %q", name, rj.EffectiveWhen, w.When)
	}
	if rj.EffectiveWhen == "" {
		t.Errorf("%s: EffectiveWhen is empty; phase 11 always settles it", name)
	}
	if rj.Included && (rj.Err != nil || rj.EffectiveWhen == model.WhenNever) {
		t.Errorf("%s: included with err %v and when %q", name, rj.Err, rj.EffectiveWhen)
	}

	switch w.Path {
	case "rules":
		if rj.Policy != nil {
			t.Errorf("%s: Policy = %+v on the rules path, want nil", name, *rj.Policy)
		}
		d := rj.Decision
		if d.Index != *w.Index {
			t.Errorf("%s: Decision.Index = %d, want %d", name, d.Index, *w.Index)
		}
		if d.Matched != (*w.Index >= 0) {
			t.Errorf("%s: Decision.Matched = %v with Index %d", name, d.Matched, d.Index)
		}
		if d.Matched && (d.Rule == nil || d.Rule != &rj.Rules[d.Index]) {
			t.Errorf("%s: Decision.Rule does not point at Rules[%d]", name, d.Index)
		}
		if w.Evaluations != nil && len(d.Evaluations) != *w.Evaluations {
			t.Errorf("%s: len(Decision.Evaluations) = %d, want %d: %+v", name, len(d.Evaluations), *w.Evaluations, d.Evaluations)
		}
	case "policy":
		if diff := cmp.Diff(model.RuleDecision{Index: -1}, rj.Decision); diff != "" {
			t.Errorf("%s: Decision on the policy path is not {Index: -1} (-want +got):\n%s", name, diff)
		}
		if rj.Policy == nil {
			t.Errorf("%s: Policy is nil on the policy path", name)

			break
		}
		if rj.Policy.DefaultOnly != *w.Policy.DefaultOnly {
			t.Errorf("%s: Policy.DefaultOnly = %v, want %v (%+v)", name, rj.Policy.DefaultOnly, *w.Policy.DefaultOnly, *rj.Policy)
		}
		if rj.Policy.Included != *w.Policy.Included {
			t.Errorf("%s: Policy.Included = %v, want %v (%+v)", name, rj.Policy.Included, *w.Policy.Included, *rj.Policy)
		}
	}

	checkJobErr(t, name, w.Err, rj.Err)
	if rj.Err != nil && (rj.Included || rj.EffectiveWhen != model.WhenNever) {
		t.Errorf("%s: Err %v with Included %v and EffectiveWhen %q; want false and never", name, rj.Err, rj.Included, rj.EffectiveWhen)
	}

	var rule *model.Rule
	if rj.Decision.Matched {
		rule = rj.Decision.Rule
	}

	switch {
	case rule != nil && rule.AllowFailure != nil:
		want := model.AllowFailure{Allowed: rule.AllowFailure.Allowed}
		if diff := cmp.Diff(want, rj.EffectiveAllowFailure); diff != "" {
			t.Errorf("%s: EffectiveAllowFailure is not the matching rule's (-rule +resolved):\n%s", name, diff)
		}
	case rj.AllowFailure != nil:
		if diff := cmp.Diff(*rj.AllowFailure, rj.EffectiveAllowFailure); diff != "" {
			t.Errorf("%s: AllowFailure is not the job's own (-job +resolved):\n%s", name, diff)
		}
	case rj.When == model.WhenManual:
		if rj.EffectiveAllowFailure.ExitCodes == nil && !rj.EffectiveAllowFailure.Allowed {
			t.Errorf("%s: a manual job without allow_failure: settled allow_failure false", name)
		}
	}
	if af := w.AllowFailure; af != nil {
		if af.Allowed != nil && rj.EffectiveAllowFailure.Allowed != *af.Allowed {
			t.Errorf("%s: EffectiveAllowFailure.Allowed = %v, want %v", name, rj.EffectiveAllowFailure.Allowed, *af.Allowed)
		}
		if af.ExitCodes != nil {
			if diff := cmp.Diff(af.ExitCodes, rj.EffectiveAllowFailure.ExitCodes); diff != "" {
				t.Errorf("%s: AllowFailure.ExitCodes (-want +got):\n%s", name, diff)
			}
		}
		if af.NoExitCodes && len(rj.EffectiveAllowFailure.ExitCodes) != 0 {
			t.Errorf("%s: EffectiveAllowFailure.ExitCodes = %v, want none", name, rj.EffectiveAllowFailure.ExitCodes)
		}
	}

	checkOverrides(t, w, rj, rule, seed.EffectiveNeeds)

	if !rj.Decision.Matched && len(rj.Matrix.Order) == 0 {
		if diff := cmp.Diff(rj.Variables, rj.Env); diff != "" {
			t.Errorf("%s: Env without a matching rule is not the job's variables (-job +env):\n%s", name, diff)
		}
	}
	if w.Env != nil {
		if diff := cmp.Diff(w.Env, valuesOf(t, name+" Env", rj.Env)); diff != "" {
			t.Errorf("%s: Env (-want +got):\n%s", name, diff)
		}
	}
	if w.EnvOrder != nil {
		if diff := cmp.Diff(w.EnvOrder, rj.Env.Order); diff != "" {
			t.Errorf("%s: Env.Order (-want +got):\n%s", name, diff)
		}
	}
}

func checkOverrides(t *testing.T, w jobWant, rj model.ResolvedJob, rule *model.Rule, seeded []model.Need) {
	t.Helper()

	name := w.Name
	if rule == nil || !hasJobNeed(rule.Needs) {
		if diff := cmp.Diff(seeded, rj.EffectiveNeeds); diff != "" {
			t.Errorf("%s: EffectiveNeeds is not the one phase 10 seeded (-seeded +resolved):\n%s", name, diff)
		}
		if (rj.Needs == nil) != (rj.EffectiveNeeds == nil) {
			t.Errorf("%s: EffectiveNeeds nil = %v, the job's needs nil = %v", name, rj.EffectiveNeeds == nil, rj.Needs == nil)
		}
	}
	if rule == nil || rule.StartIn == nil {
		if rj.EffectiveStartIn != rj.StartIn {
			t.Errorf("%s: EffectiveStartIn = %v, want the job's own %v", name, rj.EffectiveStartIn, rj.StartIn)
		}
	} else if rj.EffectiveStartIn != *rule.StartIn {
		t.Errorf("%s: EffectiveStartIn = %v, want the matching rule's %v", name, rj.EffectiveStartIn, *rule.StartIn)
	}
	wantInterruptible := rj.Interruptible
	if rule != nil && rule.Interruptible != nil {
		wantInterruptible = rule.Interruptible
	}
	if diff := cmp.Diff(wantInterruptible, rj.EffectiveInterruptible); diff != "" {
		t.Errorf("%s: EffectiveInterruptible (-want +got):\n%s", name, diff)
	}

	if w.Needs != nil {
		if diff := cmp.Diff(*w.Needs, needsOfWant(rj.EffectiveNeeds)); diff != "" {
			t.Errorf("%s: EffectiveNeeds (-want +got):\n%s", name, diff)
		}
	}
	if w.StartIn != "" {
		want, _ := time.ParseDuration(w.StartIn)
		if rj.EffectiveStartIn != want {
			t.Errorf("%s: EffectiveStartIn = %v, want %v", name, rj.EffectiveStartIn, want)
		}
	}
	switch got := rj.EffectiveInterruptible; w.Interruptible {
	case "unset":
		if got != nil {
			t.Errorf("%s: EffectiveInterruptible = %v, want unset", name, *got)
		}
	case "true", "false":
		if got == nil || *got != (w.Interruptible == "true") {
			t.Errorf("%s: EffectiveInterruptible = %s, want %s", name, boolText(got), w.Interruptible)
		}
	}
}

func hasJobNeed(needs []model.Need) bool {
	for _, n := range needs {
		if n.Project == "" && n.Pipeline == "" {
			return true
		}
	}

	return false
}

func boolText(b *bool) string {
	if b == nil {
		return "unset"
	}
	if *b {
		return "true"
	}

	return "false"
}

func checkJobErr(t *testing.T, name, kind string, err error) {
	t.Helper()

	var (
		cond *rules.ConditionError
		rule *rules.RuleError
		pol  *rules.PolicyError
	)
	switch kind {
	case "":
		if err != nil {
			t.Errorf("%s: Err = %v, want nil", name, err)
		}
	case "any":
		if err == nil {
			t.Errorf("%s: Err is nil, want an error", name)
		}
	case "condition":
		if !errors.As(err, &cond) {
			t.Errorf("%s: Err = %T %v, want a *rules.ConditionError", name, err, err)
		}
	case "rule":
		if !errors.As(err, &rule) {
			t.Errorf("%s: Err = %T %v, want a *rules.RuleError", name, err, err)
		}
	case "policy":
		if !errors.As(err, &pol) {
			t.Errorf("%s: Err = %T %v, want a *rules.PolicyError", name, err, err)
		}
	}
}

type absentRepo struct{}

func (absentRepo) Commit(string) gitctx.Value {
	return gitctx.Absent("no such commit")
}

func (absentRepo) MergeBase(string, string) gitctx.Value {
	return gitctx.Absent("no merge base")
}

func (absentRepo) Changed(string, string, bool) ([]string, error) {
	return nil, errors.New("absentRepo: Changed is never asked")
}

func TestJobRulesCompareToFailureFailsThePipeline(t *testing.T) {
	t.Parallel()

	const src = "" +
		"broken:\n" +
		"  script: [make]\n" +
		"  rules:\n" +
		"    - changes:\n" +
		"        paths: [src/**]\n" +
		"        compare_to: nowhere\n" +
		"fine:\n" +
		"  script: [make]\n" +
		"  rules:\n" +
		"    - when: always\n"

	st := typedState(t, src)
	changes := rules.NewChanges(rules.Base{
		Source: "push",
		Git: gitctx.Context{
			HeadSHA: gitctx.Present("0123456789abcdef0123456789abcdef01234567"),
			Shallow: gitctx.Shallow{Incomplete: gitctx.FlagNo},
		},
		Repo: absentRepo{},
	})
	seedInstances(t, st)
	diags := runPhase(t, resolve.NewJobRulesPhase(resolve.JobRulesOptions{Changes: changes}), st)
	const serverText = "Failed to parse rule for broken: rules:changes:compare_to is not a valid ref"
	if diff := cmp.Diff([]jobRulesDiag{{Code: "pipe.rules", Msg: serverText}}, jobRulesDiagsOf(diags)); diff != "" {
		t.Errorf("phase 11 diagnostics (-want +got):\n%s", diff)
	}
	if !st.Diag.IsEmpty() {
		t.Errorf("State.Diag = %v: the phase returns its diagnostics, the pipeline appends them", diagMessages(st.Diag))
	}
	if len(diags.Errs) == 1 {
		if d := diags.Errs[0]; d.Pos.Line != 4 || d.Pos.Col != 7 || !strings.Contains(d.Hint, "creates no pipeline") {
			t.Errorf("diagnostic at line %d col %d with hint %q, want 4:7 (the rule) and a hint that says GitLab creates no pipeline", d.Pos.Line, d.Pos.Col, d.Hint)
		}
	}
	if st.Halted() {
		t.Error("phase 11 halted the run")
	}
	if len(st.Jobs) != 2 {
		t.Fatalf("State.Jobs holds %d entries, want 2", len(st.Jobs))
	}

	broken := st.Jobs[0]
	var re *rules.RuleError
	if !errors.As(broken.Err, &re) {
		t.Fatalf("Err = %T %v, want a *rules.RuleError", broken.Err, broken.Err)
	}
	var cte *rules.CompareToError
	if !errors.As(broken.Err, &cte) || cte.Ref != "nowhere" {
		t.Errorf("Err does not wrap the compare_to failure of %q: %v", "nowhere", broken.Err)
	}
	if got, want := re.SeedText("broken"), "Failed to parse rule for broken: "; !strings.HasPrefix(got, want) {
		t.Errorf("SeedText = %q, want the prefix %q", got, want)
	}
	if broken.Included || broken.EffectiveWhen != model.WhenNever || broken.Decision.Matched {
		t.Errorf("broken: Included %v, EffectiveWhen %q, Matched %v; want false, never, false",
			broken.Included, broken.EffectiveWhen, broken.Decision.Matched)
	}
	if len(broken.Decision.Evaluations) != 1 {
		t.Errorf("broken: %d evaluations, want the failing rule's alone", len(broken.Decision.Evaluations))
	}

	if fine := st.Jobs[1]; !fine.Included || fine.Err != nil || fine.EffectiveWhen != model.WhenAlways {
		t.Errorf("fine: Included %v, Err %v, EffectiveWhen %q; want true, nil, always", fine.Included, fine.Err, fine.EffectiveWhen)
	}
}

func TestJobRulesLeavesHiddenJobsOut(t *testing.T) {
	t.Parallel()

	const src = "" +
		"zeta:\n  script: [make]\n" +
		"alpha:\n  script: [make]\n"

	st := typedState(t, src)
	st.Typed.Jobs[".tmpl"] = &model.Job{Name: ".tmpl", Rules: []model.Rule{{}}}
	st.Typed.Order = append([]string{".tmpl"}, st.Typed.Order...)
	st.Typed.Order = append(st.Typed.Order, ".late")
	st.Typed.Jobs[".late"] = &model.Job{Name: ".late"}

	seedInstances(t, st)
	if diags := runPhase(t, resolve.NewJobRulesPhase(resolve.JobRulesOptions{}), st); !diags.IsEmpty() {
		t.Fatalf("phase 11 reported: %v", diagMessages(diags))
	}
	var got []string
	for _, rj := range st.Jobs {
		got = append(got, rj.Name)
	}
	if diff := cmp.Diff(visibleOrder(st.Typed), got); diff != "" {
		t.Errorf("State.Jobs (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"zeta", "alpha"}, got); diff != "" {
		t.Errorf("State.Jobs is not in document order (-want +got):\n%s", diff)
	}
}

func TestJobRulesWithoutTypedPipeline(t *testing.T) {
	t.Parallel()

	st := typedState(t, "build:\n  script: [make]\n")
	if st.Jobs != nil {
		t.Errorf("State.Jobs = %d entries after phases 1 to 8, want nil", len(st.Jobs))
	}

	bare := &resolve.State{File: rootFile, Jobs: []model.ResolvedJob{{Included: true}}}
	if diags := runPhase(t, resolve.NewJobRulesPhase(resolve.JobRulesOptions{}), bare); !diags.IsEmpty() {
		t.Errorf("phase 11 reported over a state without a model: %v", diagMessages(diags))
	}
	if bare.Jobs != nil {
		t.Errorf("State.Jobs = %+v, want nil: there were no jobs to decide about", bare.Jobs)
	}
}

func TestJobRulesOverridesLeaveTheTypedJobAlone(t *testing.T) {
	t.Parallel()

	const src = "" +
		"prep:\n  stage: build\n  script: [make]\n" +
		"lint:\n  stage: build\n  script: [make]\n" +
		"test:\n" +
		"  stage: test\n" +
		"  script: [make]\n" +
		"  interruptible: true\n" +
		"  allow_failure:\n    exit_codes: [3, 4]\n" +
		"  needs:\n" +
		"    - project: group/upstream\n      job: up\n      ref: main\n" +
		"    - prep\n" +
		"  rules:\n" +
		"    - if: $A\n" +
		"      when: delayed\n" +
		"      start_in: 2 minutes\n" +
		"      interruptible: false\n" +
		"      allow_failure: false\n" +
		"      needs: [lint]\n"

	st := typedState(t, src)
	reference := typedState(t, src)

	matching := resolve.JobRulesOptions{Variables: cliVars([]workflowVar{{Name: "A", Value: "1"}})}
	seedInstances(t, st)
	if diags := runPhase(t, resolve.NewJobRulesPhase(matching), st); !diags.IsEmpty() {
		t.Fatalf("phase 11 reported: %v", diagMessages(diags))
	}
	test := resolvedJobNamed(t, st.Jobs, "test")
	if !test.Decision.Matched || test.Decision.Index != 0 {
		t.Fatalf("test: Decision %+v, want the first rule matched", test.Decision)
	}
	wantNeeds := []needWant{{Job: "up", Project: "group/upstream", Ref: "main"}, {Job: "lint"}}
	if diff := cmp.Diff(wantNeeds, needsOfWant(test.EffectiveNeeds)); diff != "" {
		t.Fatalf("test: EffectiveNeeds under the rule (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(reference.Typed, st.Typed); diff != "" {
		t.Errorf("phase 11 changed State.Typed (-before +after):\n%s", diff)
	}
	if got := st.Typed.Jobs["test"].AllowFailure; got == nil || !cmp.Equal(got.ExitCodes, []int{3, 4}) {
		t.Errorf("the typed job's allow_failure = %+v, want exit_codes [3 4] kept", got)
	}

	for k := range test.EffectiveNeeds {
		test.EffectiveNeeds[k].Job = "rewritten"
		test.EffectiveNeeds[k].Project = "rewritten"
	}
	if diff := cmp.Diff(reference.Typed.Jobs["test"], st.Typed.Jobs["test"]); diff != "" {
		t.Errorf("writing into EffectiveNeeds reached the typed job or its rules (-before +after):\n%s", diff)
	}

	seedInstances(t, st)
	other := resolve.NewJobRulesPhase(resolve.JobRulesOptions{})
	if diags := runPhase(t, other, st); !diags.IsEmpty() {
		t.Fatalf("phase 11 under the second profile reported: %v", diagMessages(diags))
	}
	again := resolvedJobNamed(t, st.Jobs, "test")
	if again.Decision.Matched {
		t.Fatalf("test: the rule matched without $A: %+v", again.Decision)
	}
	if diff := cmp.Diff(needsOfWant(reference.Typed.Jobs["test"].Needs), needsOfWant(again.EffectiveNeeds)); diff != "" {
		t.Errorf("second profile: EffectiveNeeds is not the job's own (-job +resolved):\n%s", diff)
	}
	if again.EffectiveStartIn != 0 {
		t.Errorf("second profile: EffectiveStartIn = %v, want none: the rule's 2m stayed with the first profile", again.EffectiveStartIn)
	}
	if got := again.EffectiveInterruptible; got == nil || !*got {
		t.Errorf("second profile: EffectiveInterruptible = %s, want true", boolText(got))
	}
	if diff := cmp.Diff(model.AllowFailure{ExitCodes: []int{3, 4}}, again.EffectiveAllowFailure); diff != "" {
		t.Errorf("second profile: EffectiveAllowFailure (-want +got):\n%s", diff)
	}
}

func resolvedJobNamed(t *testing.T, jobs []model.ResolvedJob, name string) model.ResolvedJob {
	t.Helper()

	for _, rj := range jobs {
		if rj.Job != nil && rj.Name == name {
			return rj
		}
	}
	t.Fatalf("State.Jobs holds no %q", name)

	return model.ResolvedJob{}
}

func TestJobRulesEnvironment(t *testing.T) {
	t.Parallel()

	runJobRulesTable(t, loadJobRulesCases(t, "../../testdata/jobrules/environment.yaml", false))
}
