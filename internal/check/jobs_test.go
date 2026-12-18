package check_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/yamlutil"
)

const jobCasesFile = "../../testdata/checks/jobs.yaml"

var jobProfileCheckIDs = []check.ID{
	check.JobTags, check.JobManual, check.JobExcluded, check.JobTrigger, check.ResConcurrency,
	check.JobNeedsExcluded, check.PipeEmpty, check.PipeRules,
}

var clauseKinds = map[string]model.ClauseKind{
	"if":      model.ClauseIf,
	"changes": model.ClauseChanges,
	"exists":  model.ClauseExists,
}

var policyKinds = map[string]model.PolicyKind{
	"refs":       model.PolicyRefs,
	"variables":  model.PolicyVariables,
	"changes":    model.PolicyChanges,
	"kubernetes": model.PolicyKubernetes,
}

type jobCase struct {
	Name   string     `yaml:"name"`
	Check  check.ID   `yaml:"check"`
	Why    string     `yaml:"why"`
	Input  string     `yaml:"input"`
	Jobs   []jobInRow `yaml:"jobs"`
	Needs  []string   `yaml:"needs"`
	Rules  []ruleDiag `yaml:"rules"`
	Absent []string   `yaml:"absent"`
	Status string     `yaml:"status"`
	Reason string     `yaml:"reason"`
	Detail string     `yaml:"detail"`
	Long   *string    `yaml:"long"`
}

type ruleDiag struct {
	Msg  string `yaml:"msg"`
	Hint string `yaml:"hint"`
	File string `yaml:"file"`
	Line int    `yaml:"line"`
	Col  int    `yaml:"col"`
}

type jobInRow struct {
	Name          string       `yaml:"name"`
	Stage         string       `yaml:"stage"`
	Included      bool         `yaml:"included"`
	When          model.When   `yaml:"when"`
	OwnWhen       model.When   `yaml:"own_when"`
	Tags          []string     `yaml:"tags"`
	ResourceGroup string       `yaml:"resource_group"`
	Err           string       `yaml:"err"`
	Trigger       *triggerRow  `yaml:"trigger"`
	Rules         *decisionRow `yaml:"rules"`
	Policy        *policyRow   `yaml:"policy"`
}

type triggerRow struct {
	Project string `yaml:"project"`
	Branch  string `yaml:"branch"`
}

type decisionRow struct {
	Matched     bool      `yaml:"matched"`
	Index       *int      `yaml:"index"`
	Evaluations []evalRow `yaml:"evaluations"`
}

type evalRow struct {
	Index     int         `yaml:"index"`
	Condition string      `yaml:"condition"`
	Satisfied bool        `yaml:"satisfied"`
	Clauses   []clauseRow `yaml:"clauses"`
	Variables []condVar   `yaml:"variables"`
}

type clauseRow struct {
	Kind      string `yaml:"kind"`
	Satisfied bool   `yaml:"satisfied"`
	Pattern   string `yaml:"pattern"`
	Path      string `yaml:"path"`
	Reason    string `yaml:"reason"`
}

type condVar struct {
	Name    string `yaml:"name"`
	Input   bool   `yaml:"input"`
	Defined bool   `yaml:"defined"`
	Value   string `yaml:"value"`
	Masked  bool   `yaml:"masked"`
}

type policyRow struct {
	Included    bool         `yaml:"included"`
	DefaultOnly bool         `yaml:"default_only"`
	Only        []verdictRow `yaml:"only"`
	Except      []verdictRow `yaml:"except"`
}

type verdictRow struct {
	Kind      string    `yaml:"kind"`
	Satisfied bool      `yaml:"satisfied"`
	Match     string    `yaml:"match"`
	Path      string    `yaml:"path"`
	Reason    string    `yaml:"reason"`
	Variables []condVar `yaml:"variables"`
}

func loadJobCases(t *testing.T) []jobCase {
	t.Helper()

	src, err := os.ReadFile(jobCasesFile)
	if err != nil {
		t.Fatalf("read %s: %v", jobCasesFile, err)
	}
	var cases []jobCase
	dec, err := yamlutil.Decode(jobCasesFile, src, &cases)
	if err != nil {
		t.Fatalf("decode %s: %v", jobCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", jobCasesFile, u.Msg)
	}
	if len(cases) == 0 {
		t.Fatalf("%s holds no rows", jobCasesFile)
	}

	seen := map[string]bool{}
	for _, c := range cases {
		if seen[c.Name] {
			t.Errorf("%s: row %q appears twice", jobCasesFile, c.Name)
		}
		seen[c.Name] = true
		if !slices.Contains(jobProfileCheckIDs, c.Check) {
			t.Errorf("%s: row %q runs %q, which is no profile check of group E", jobCasesFile, c.Name, c.Check)
		}
		if _, ok := varStatuses[c.Status]; !ok {
			t.Errorf("%s: row %q: unknown status %q", jobCasesFile, c.Name, c.Status)
		}
		if _, ok := varReasons[c.Reason]; !ok {
			t.Errorf("%s: row %q: unknown reason %q", jobCasesFile, c.Name, c.Reason)
		}
		if !slices.Contains([]string{"", "absent", "not_created"}, c.Input) {
			t.Errorf("%s: row %q: unknown input %q", jobCasesFile, c.Name, c.Input)
		}
		if c.Long == nil {
			t.Errorf("%s: row %q states no long; an empty Long is written long: \"\"", jobCasesFile, c.Name)
		}
		if c.Why == "" {
			t.Errorf("%s: row %q has no why", jobCasesFile, c.Name)
		}
		for _, j := range c.Jobs {
			if j.Rules != nil && j.Policy != nil {
				t.Errorf("%s: row %q: job %q is decided by both rules and only/except", jobCasesFile, c.Name, j.Name)
			}
			for _, k := range j.kinds() {
				if _, ok := clauseKinds[k]; !ok && !strings.HasPrefix(k, "policy:") {
					t.Errorf("%s: row %q: job %q: unknown clause kind %q", jobCasesFile, c.Name, j.Name, k)
				}
				if p, ok := strings.CutPrefix(k, "policy:"); ok {
					if _, known := policyKinds[p]; !known {
						t.Errorf("%s: row %q: job %q: unknown policy kind %q", jobCasesFile, c.Name, j.Name, p)
					}
				}
			}
		}
	}

	return cases
}

func (j jobInRow) kinds() []string {
	var out []string
	if j.Rules != nil {
		for _, ev := range j.Rules.Evaluations {
			for _, c := range ev.Clauses {
				out = append(out, c.Kind)
			}
		}
	}
	if j.Policy != nil {
		for _, v := range slices.Concat(j.Policy.Only, j.Policy.Except) {
			out = append(out, "policy:"+v.Kind)
		}
	}

	return out
}

func condVars(rows []condVar) []model.ConditionVariable {
	out := make([]model.ConditionVariable, 0, len(rows))
	for _, v := range rows {
		out = append(out, model.ConditionVariable{Name: v.Name, Input: v.Input, Defined: v.Defined, Value: v.Value, Masked: v.Masked})
	}

	return out
}

func verdicts(rows []verdictRow) []model.PolicyVerdict {
	out := make([]model.PolicyVerdict, 0, len(rows))
	for _, v := range rows {
		out = append(out, model.PolicyVerdict{
			Kind:      policyKinds[v.Kind],
			Satisfied: v.Satisfied,
			Match:     v.Match,
			Path:      v.Path,
			Reason:    v.Reason,
			Variables: condVars(v.Variables),
		})
	}

	return out
}

func (j jobInRow) resolved() model.ResolvedJob {
	job := &model.Job{Name: j.Name, Stage: j.Stage, When: j.OwnWhen, Tags: j.Tags, ResourceGroup: j.ResourceGroup}
	if j.Trigger != nil {
		job.Trigger = &model.Trigger{Project: j.Trigger.Project, Branch: j.Trigger.Branch}
	}
	rj := model.ResolvedJob{Job: job, Name: j.Name, Included: j.Included, EffectiveWhen: j.When, Decision: model.RuleDecision{Index: -1}}
	if j.Err != "" {
		rj.Err = errors.New(j.Err)
	}
	if d := j.Rules; d != nil {
		job.Rules = []model.Rule{}
		rj.Decision.Matched = d.Matched
		if d.Index != nil {
			rj.Decision.Index = *d.Index
		}
		for _, ev := range d.Evaluations {
			me := model.RuleEvaluation{Index: ev.Index, Condition: ev.Condition, Satisfied: ev.Satisfied, Variables: condVars(ev.Variables)}
			for _, c := range ev.Clauses {
				me.Clauses = append(me.Clauses, model.ClauseVerdict{Kind: clauseKinds[c.Kind], Satisfied: c.Satisfied, Pattern: c.Pattern, Path: c.Path, Reason: c.Reason})
			}
			rj.Decision.Evaluations = append(rj.Decision.Evaluations, me)
		}
	}
	if p := j.Policy; p != nil {
		rj.Policy = &model.PolicyDecision{Included: p.Included, DefaultOnly: p.DefaultOnly, Only: verdicts(p.Only), Except: verdicts(p.Except)}
	}

	return rj
}

func (c jobCase) input() *check.JobsInput {
	if c.Input == "absent" {
		return nil
	}
	in := &check.JobsInput{Created: c.Input != "not_created"}
	for _, j := range c.Jobs {
		in.Jobs = append(in.Jobs, j.resolved())
	}
	for _, msg := range c.Needs {
		in.Needs = append(in.Needs, errs.New(check.JobNeedsExcluded.String(), errs.Position{}, msg))
	}
	for _, d := range c.Rules {
		in.Rules = append(in.Rules, errs.New(check.PipeRules.String(), errs.Position{File: d.File, Line: d.Line, Col: d.Col}, d.Msg).WithHint(d.Hint))
	}

	return in
}

func (c jobCase) markersPresent() []string {
	var values []string
	for _, j := range c.Jobs {
		if j.Rules != nil {
			for _, ev := range j.Rules.Evaluations {
				for _, v := range ev.Variables {
					values = append(values, v.Value)
				}
			}
		}
		if j.Policy != nil {
			for _, vr := range slices.Concat(j.Policy.Only, j.Policy.Except) {
				for _, v := range vr.Variables {
					values = append(values, v.Value)
				}
			}
		}
	}

	return values
}

func jobCheck(t *testing.T, id check.ID) check.Check {
	t.Helper()

	for _, c := range check.JobChecks() {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("check.JobChecks has no %s", id)

	return check.Check{}
}

func TestJobCheckTable(t *testing.T) {
	t.Parallel()

	cases := loadJobCases(t)
	statuses := map[check.ID]map[check.Status]int{}
	for _, c := range cases {
		if statuses[c.Check] == nil {
			statuses[c.Check] = map[check.Status]int{}
		}
		statuses[c.Check][varStatuses[c.Status]]++
	}
	for _, id := range jobProfileCheckIDs {
		for _, st := range []check.Status{check.StatusPass, check.StatusFail, check.StatusSkip} {
			if statuses[id][st] == 0 {
				t.Errorf("%s: the table has no row where %s ends in %s", jobCasesFile, id, st)
			}
		}
	}

	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			c := jobCheck(t, tc.Check)
			run := func() check.Result {
				return c.Run(t.Context(), check.NewEnv(check.EnvOptions{Jobs: tc.input()}))
			}
			got := run()
			if again := run(); !cmp.Equal(got, again) {
				t.Errorf("a second run differs (-first +second):\n%s", cmp.Diff(got, again))
			}

			want := check.Result{Status: varStatuses[tc.Status], Reason: varReasons[tc.Reason], Detail: tc.Detail, Long: *tc.Long}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("Run (-want +got):\n%s", diff)
			}

			present := tc.markersPresent()
			for _, marker := range tc.Absent {
				if !slices.Contains(present, marker) {
					t.Errorf("absent %q is no value of the jobs of the row; the row proves nothing", marker)
				}
				if all := fmt.Sprintf("%+v", got); strings.Contains(all, marker) {
					t.Errorf("the result holds %q:\n%s", marker, all)
				}
			}
			if t.Failed() {
				t.Logf("why: %s", tc.Why)
			}
		})
	}
	t.Logf("%d rows over %d checks", len(cases), len(statuses))
}

func TestJobChecksAreTheirCatalogRows(t *testing.T) {
	t.Parallel()

	wantScope := map[check.ID]check.Scope{
		check.JobTags:          check.ScopeProfile,
		check.JobManual:        check.ScopeProfile,
		check.JobExcluded:      check.ScopeProfile,
		check.JobTrigger:       check.ScopeProfile,
		check.ResConcurrency:   check.ScopeProfile,
		check.JobNeedsExcluded: check.ScopeProfile,
		check.PipeEmpty:        check.ScopeProfile,
		check.PipeRules:        check.ScopeProfile,
		check.JobUnsupported:   check.ScopeResolve,
		check.ArtPaths:         check.ScopeResolve,
		check.ArtSize:          check.ScopeProfile,
		check.CacheWritable:    check.ScopeGlobal,
		check.SvcPorts:         check.ScopeProfile,
	}
	deps := map[check.ID][]check.ID{check.PipeEmpty: {check.CfgScript, check.CfgJobs}}
	if runtimeBuilt {
		wantScope[check.ImgPresent] = check.ScopeProfile
		wantScope[check.ImgPlatform] = check.ScopeProfile
		wantScope[check.SvcImages] = check.ScopeProfile
		wantScope[check.SvcReady] = check.ScopeProfile
		deps[check.ImgPresent] = []check.ID{check.EnvRuntime}
		deps[check.ImgPlatform] = []check.ID{check.EnvRuntime}
		deps[check.SvcImages] = []check.ID{check.EnvRuntime}
		deps[check.SvcReady] = []check.ID{check.EnvRuntime}
	}
	env := check.NewEnv(check.EnvOptions{JobCacheDir: "/work/project/.glci/cache"})
	got := map[check.ID]check.Scope{}
	for _, c := range check.JobChecks() {
		got[c.ID] = c.Scope
		if c.Spec != row(t, c.ID) {
			t.Errorf("%s: Spec = %+v, want the catalog row %+v", c.ID, c.Spec, row(t, c.ID))
		}
		if c.Group != check.GroupRunnable {
			t.Errorf("%s: Group = %s, want %s", c.ID, c.Group, check.GroupRunnable)
		}
		if !c.Implemented || c.Run == nil {
			t.Errorf("%s: Implemented %t, Run present %t; both must hold", c.ID, c.Implemented, c.Run != nil)
		}
		if diff := cmp.Diff(deps[c.ID], c.DependsOn); diff != "" {
			t.Errorf("%s: DependsOn (-want +got):\n%s", c.ID, diff)
		}
		var keys []check.ResourceKey
		if c.Resources != nil {
			keys = c.Resources(env)
		}
		var want []check.ResourceKey
		if c.ID == check.CacheWritable {
			want = []check.ResourceKey{"fs:writable:/work/project/.glci/cache"}
		}
		if diff := cmp.Diff(want, keys); diff != "" {
			t.Errorf("%s: Resources (-want +got):\n%s", c.ID, diff)
		}
	}
	if diff := cmp.Diff(wantScope, got); diff != "" {
		t.Errorf("scopes of check.JobChecks (-want +got):\n%s", diff)
	}
}

func TestJobChecksWithoutAPipeline(t *testing.T) {
	t.Parallel()

	tests := []struct {
		id     check.ID
		detail string
	}{
		{check.JobUnsupported, "there is no resolved configuration to take job keys from"},
		{check.ArtPaths, "there is no resolved configuration to take artifact paths from"},
	}
	for _, tc := range tests {
		t.Run(string(tc.id), func(t *testing.T) {
			t.Parallel()

			got := jobCheck(t, tc.id).Run(t.Context(), check.NewEnv(check.EnvOptions{Jobs: &check.JobsInput{Created: true}}))
			want := check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: tc.detail}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("Run (-want +got):\n%s", diff)
			}
		})
	}
}

const unsupportedCasesFile = "../../testdata/checks/unsupported.yaml"

type unsupportedFile struct {
	Sweep []sweepRow       `yaml:"sweep"`
	Rows  []unsupportedRow `yaml:"rows"`
}

type sweepRow struct {
	Key   string `yaml:"key"`
	Label string `yaml:"label"`
	Job   string `yaml:"job"`
	Why   string `yaml:"why"`
}

type unsupportedRow struct {
	Name   string `yaml:"name"`
	Why    string `yaml:"why"`
	CI     string `yaml:"ci"`
	Status string `yaml:"status"`
	Detail string `yaml:"detail"`
	Long   string `yaml:"long"`
}

const unsupportedHeader = "GitLab acts on these keys; glci accepts them and does nothing locally. Job and keys:"

func loadUnsupported(t *testing.T) unsupportedFile {
	t.Helper()

	src, err := os.ReadFile(unsupportedCasesFile)
	if err != nil {
		t.Fatalf("read %s: %v", unsupportedCasesFile, err)
	}
	var f unsupportedFile
	dec, err := yamlutil.Decode(unsupportedCasesFile, src, &f)
	if err != nil {
		t.Fatalf("decode %s: %v", unsupportedCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", unsupportedCasesFile, u.Msg)
	}
	if len(f.Sweep) == 0 || len(f.Rows) == 0 {
		t.Fatalf("%s: sweep holds %d entries and rows %d; both are needed", unsupportedCasesFile, len(f.Sweep), len(f.Rows))
	}
	for _, r := range f.Rows {
		if r.Why == "" {
			t.Errorf("%s: row %q has no why", unsupportedCasesFile, r.Name)
		}
		if r.Status != "pass" && r.Status != "fail" {
			t.Errorf("%s: row %q: status %q, want pass or fail", unsupportedCasesFile, r.Name, r.Status)
		}
	}

	return f
}

func TestJobUnsupportedSweepsTheAcceptedJobKeysOfTheDictionary(t *testing.T) {
	t.Parallel()

	f := loadUnsupported(t)
	dict := accepted(t)

	var listed []string
	for _, s := range f.Sweep {
		listed = append(listed, s.Key)
	}
	slices.Sort(listed)
	if diff := cmp.Diff(dict, listed); diff != "" {
		t.Errorf("sweep of %s against the outermost accepted job keys of the dictionary (-dictionary +sweep):\n%s", unsupportedCasesFile, diff)
	}

	c := jobCheck(t, check.JobUnsupported)
	for _, s := range f.Sweep {
		t.Run(s.Key, func(t *testing.T) {
			t.Parallel()

			ci := "probe:\n" + indent(s.Job)
			got := c.Run(t.Context(), check.NewEnv(check.EnvOptions{Pipeline: typedCI(t, ci)}))
			want := check.Result{
				Status: check.StatusFail,
				Detail: "1 job with keys taken without effect: probe",
				Long:   unsupportedHeader + "\nprobe: " + s.Label,
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("Run (-want +got):\n%s\nci:\n%s", diff, ci)
				if s.Why != "" {
					t.Logf("why: %s", s.Why)
				}
			}
		})
	}
	t.Logf("%d outermost accepted job keys in the dictionary, %d swept", len(dict), len(f.Sweep))
}

func TestJobUnsupportedTable(t *testing.T) {
	t.Parallel()

	f := loadUnsupported(t)
	c := jobCheck(t, check.JobUnsupported)
	for _, tc := range f.Rows {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			pipe := typedCI(t, tc.CI)
			run := func() check.Result { return c.Run(t.Context(), check.NewEnv(check.EnvOptions{Pipeline: pipe})) }
			got := run()
			if again := run(); !cmp.Equal(got, again) {
				t.Errorf("a second run differs (-first +second):\n%s", cmp.Diff(got, again))
			}
			want := check.Result{Status: varStatuses[tc.Status], Detail: tc.Detail, Long: tc.Long}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("Run (-want +got):\n%s", diff)
			}
			if t.Failed() {
				t.Logf("why: %s", tc.Why)
			}
		})
	}
}

func accepted(t *testing.T) []string {
	t.Helper()

	var out []string
	var walk func(keys []*schema.Key)
	walk = func(keys []*schema.Key) {
		for _, k := range keys {
			if k.State == schema.StateAccepted {
				out = append(out, k.Path)

				continue
			}
			walk(k.Children)
		}
	}
	walk(schema.New().Section(schema.SectionJob))
	if len(out) == 0 {
		t.Fatalf("the dictionary holds no accepted job key; the sweep would prove nothing")
	}
	slices.Sort(out)

	return out
}

func indent(body string) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "  " + l
	}

	return strings.Join(lines, "\n") + "\n"
}

func TestArtPaths(t *testing.T) {
	t.Parallel()

	const explain = "The runner refuses an artifact path that is not a subpath of the project directory, and uploads nothing for it. Job and path:"
	tests := []struct {
		name   string
		why    string
		ci     string
		status check.Status
		detail string
		long   string
	}{
		{
			name:   "no artifacts",
			why:    "decision of the item, no paths is Pass",
			ci:     "build:\n  script: make\n",
			status: check.StatusPass,
			detail: "no job declares artifact paths",
		},
		{
			name:   "artifacts with reports only",
			why:    "decision of the item, the check reads artifacts:paths and nothing else",
			ci:     "build:\n  script: make\n  artifacts:\n    reports:\n      junit: report.xml\n",
			status: check.StatusPass,
			detail: "no job declares artifact paths",
		},
		{
			name:   "paths inside",
			why:    "decision of the item, a/../b cleans to b, ..dist is a name and no parent, ./ is the project",
			ci:     "build:\n  script: make\n  artifacts:\n    paths:\n      - dist/\n      - a/../b\n      - ..dist\n      - ./\n",
			status: check.StatusPass,
			detail: "4 artifact paths stay inside the working directory",
		},
		{
			name:   "one path inside",
			why:    "decision of the item, one path inside is Pass; the count is singular",
			ci:     "build:\n  script: make\n  artifacts:\n    paths:\n      - dist/\n",
			status: check.StatusPass,
			detail: "1 artifact path stays inside the working directory",
		},
		{
			name:   "variables are not judged",
			why:    "decision of the item, a path with $ is not judged, as its value is known only to the runner",
			ci:     "build:\n  script: make\n  artifacts:\n    paths:\n      - $CI_PROJECT_DIR/../out\n      - ${OUT}/../../x\n",
			status: check.StatusPass,
			detail: "2 artifact paths stay inside the working directory",
		},
		{
			name:   "every form of outside",
			why:    "decision of the item, an absolute path, .., ../x, a/../../b and ./../x leave the project; the absolute one says so",
			ci:     "build:\n  script: make\n  artifacts:\n    paths:\n      - /tmp/out\n      - ..\n      - ../x\n      - dist/\n      - a/../../b\n      - ./../y\n",
			status: check.StatusFail,
			detail: "5 artifact paths outside the working directory: build: /tmp/out, build: .., build: ../x, build: a/../../b, build: ./../y",
			long:   explain + "\nbuild: /tmp/out (absolute)\nbuild: ..\nbuild: ../x\nbuild: a/../../b\nbuild: ./../y",
		},
		{
			name:   "hidden jobs are not judged",
			why:    "decision of the item, only visible jobs; the hidden template reaches the check through the job that extends it",
			ci:     ".tpl:\n  artifacts:\n    paths:\n      - ../tpl\n.lonely:\n  script: make\n  artifacts:\n    paths:\n      - ../lonely\nbuild:\n  extends: .tpl\n  script: make\ntest:\n  script: go test\n  artifacts:\n    paths:\n      - ../test\n",
			status: check.StatusFail,
			detail: "2 artifact paths outside the working directory: build: ../tpl, test: ../test",
			long:   explain + "\nbuild: ../tpl\ntest: ../test",
		},
	}
	c := jobCheck(t, check.ArtPaths)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := c.Run(t.Context(), check.NewEnv(check.EnvOptions{Pipeline: typedCI(t, tc.ci)}))
			want := check.Result{Status: tc.status, Detail: tc.detail, Long: tc.long}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("Run (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
		})
	}
}

func TestArtPathsReadsCachePaths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		ci     string
		status check.Status
		why    string
	}{
		{"cache outside", "build:\n  script: make\n  cache:\n    paths:\n      - ../x\n", check.StatusFail, "tail 274: cache:paths is judged like artifacts:paths"},
		{"cache absolute", "build:\n  script: make\n  cache:\n    paths:\n      - /tmp/zzz\n", check.StatusFail, "tail 274: an absolute cache path leaves the project"},
		{"cache inside", "build:\n  script: make\n  cache:\n    paths:\n      - dist/\n", check.StatusPass, "control: a path inside is no finding"},
		{"cache list second element", "build:\n  script: make\n  cache:\n    - key: zzz-a\n      paths:\n        - dist/\n    - key: zzz-b\n      paths:\n        - ../x\n", check.StatusFail, "every element of a cache list is judged"},
		{"cache variable", "build:\n  script: make\n  cache:\n    paths:\n      - $ZZZ/../x\n", check.StatusPass, "a path with $ is not judged"},
		{"cache untracked only", "build:\n  script: make\n  cache:\n    untracked: true\n", check.StatusPass, "no paths, nothing to judge"},
	}
	c := jobCheck(t, check.ArtPaths)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := c.Run(t.Context(), check.NewEnv(check.EnvOptions{Pipeline: typedCI(t, tc.ci)}))
			if got.Status != tc.status {
				t.Fatalf("status = %v, want %v (%s); detail %q", got.Status, tc.status, tc.why, got.Detail)
			}
			if tc.status == check.StatusFail && !strings.Contains(got.Detail, "build: ") {
				t.Errorf("detail = %q, want the job named as in \"build: <path>\" (%s)", got.Detail, tc.why)
			}
		})
	}
}

type writableProbe struct {
	t    *testing.T
	want string
	err  error

	mu    sync.Mutex
	calls []string
}

func (p *writableProbe) probe(dir string) error {
	p.mu.Lock()
	p.calls = append(p.calls, dir)
	p.mu.Unlock()
	if dir != p.want {
		p.t.Errorf("Writable(%q) asked, the probe expects only %q", dir, p.want)

		return errors.New("unexpected question")
	}

	return p.err
}

func (p *writableProbe) asked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return slices.Clone(p.calls)
}

func TestCacheWritable(t *testing.T) {
	t.Parallel()

	const dir = "/work/project/.glci/cache"
	tests := []struct {
		name    string
		why     string
		dir     string
		offline bool
		err     error
		want    check.Result
		asked   []string
	}{
		{
			name:  "writable",
			why:   "decision of the item, a probe without error is Pass",
			dir:   dir,
			want:  check.Result{Status: check.StatusPass, Detail: "/work/project/.glci/cache is writable"},
			asked: []string{dir},
		},
		{
			name: "not writable",
			why:  "decision of the item, the error of the probe is Fail with the error in Long",
			dir:  dir,
			err:  errors.New("mkdir /work/project/.glci/cache: read-only file system"),
			want: check.Result{
				Status: check.StatusFail,
				Detail: "/work/project/.glci/cache is not writable",
				Long:   "glci keeps the cache: of jobs in this directory, so a job with cache: cannot save it. The error:\nmkdir /work/project/.glci/cache: read-only file system",
			},
			asked: []string{dir},
		},
		{
			name:    "offline still probes",
			why:     "decision of the item, the class fs is no network: --offline does not skip it",
			dir:     dir,
			offline: true,
			want:    check.Result{Status: check.StatusPass, Detail: "/work/project/.glci/cache is writable"},
			asked:   []string{dir},
		},
		{
			name:  "no project directory",
			why:   "decision of the item, an empty Root is Skip/not_applicable and the probe is not asked",
			want:  check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: "the project directory is not known in this run"},
			asked: nil,
		},
	}
	c := jobCheck(t, check.CacheWritable)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p := &writableProbe{t: t, want: dir, err: tc.err}
			env := check.NewEnv(check.EnvOptions{JobCacheDir: tc.dir, Offline: tc.offline, Writable: p.probe})
			got := c.Run(t.Context(), env)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Run (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
			if diff := cmp.Diff(tc.asked, p.asked()); diff != "" {
				t.Errorf("questions to Writable (-want +got):\n%s\nwhy: %s", diff, tc.why)
			}
		})
	}
}

func TestCacheWritableOverTheRegistryUnderOffline(t *testing.T) {
	t.Parallel()

	const dir = "/work/project/.glci/cache"
	reg, err := withImplemented(t, check.NewRegistry()).Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupRunnable}})
	p := &writableProbe{t: t, want: dir}
	env := check.NewEnv(check.EnvOptions{Offline: true, JobCacheDir: dir, Writable: p.probe})
	if keys := check.PlanResources(plan, env); !slices.Contains(keys, check.ResourceKey("fs:writable:"+dir)) {
		t.Errorf("PlanResources = %v, want fs:writable:%s among them", keys, dir)
	}
	outcomes, err := check.Run(context.Background(), plan, env, check.RunOptions{})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	var got *check.Result
	for _, o := range outcomes {
		if o.Spec.ID == check.CacheWritable {
			got = &o.Result
		}
	}
	if got == nil {
		t.Fatalf("no outcome for %s", check.CacheWritable)
	}
	if got.Status != check.StatusPass || got.Reason != check.SkipReasonNone {
		t.Errorf("%s under --offline = %s/%s %q, want pass", check.CacheWritable, got.Status, got.Reason, got.Detail)
	}
	if diff := cmp.Diff([]string{dir}, p.asked()); diff != "" {
		t.Errorf("questions to Writable (-want +got):\n%s", diff)
	}
}
