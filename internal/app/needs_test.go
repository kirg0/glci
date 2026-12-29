package app_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const needsCasesFile = "../../testdata/needs/cases.yaml"

const needsFile = ".gitlab-ci.yml"

type needsCase struct {
	Name       string       `yaml:"name"`
	Src        string       `yaml:"src"`
	Lint       *[]needsDiag `yaml:"lint"`
	List       *[]needsDiag `yaml:"list"`
	Others     []string     `yaml:"others"`
	Source     string       `yaml:"source"`
	OracleOpen string       `yaml:"oracle_open"`
	Probe      string       `yaml:"probe"`
	Server     any          `yaml:"server"`
	ServerJobs []string     `yaml:"server_jobs"`
}

type needsDiag struct {
	Line int    `yaml:"line"`
	Msg  string `yaml:"msg"`
}

func TestStaticNeedsUnderLintAndList(t *testing.T) {
	t.Parallel()

	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupConfiguration}})

	rows := loadNeedsCases(t)
	open := 0
	for _, row := range rows {
		if row.OracleOpen != "" {
			open++
		}
	}
	t.Logf("needs table: %d rows, %d oracle open", len(rows), open)

	for _, tc := range rows {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			if tc.OracleOpen != "" {
				t.Logf("oracle open: %s", tc.OracleOpen)
			}

			root := writeRepo(t, map[string]string{needsFile: tc.Src})

			res, err := app.Lint(context.Background(), app.LintOptions{File: needsFile, Root: root, NoGit: true}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint returned an environment error: %v", err)
			}
			rep := app.ResolveReportOf(res)
			if rep.Reached != 8 {
				t.Errorf("Reached = %d, want 8: lint stops after phase 8 and nothing here halts it", rep.Reached)
			}
			checkNeedsDiags(t, "lint", *tc.Lint, res.Diags)
			for _, w := range res.Warnings.Errs {
				if w.Code == check.CfgNeeds.String() {
					t.Errorf("lint warning %q carries cfg.needs; the check is Block and its findings are errors (ADR-0043)", w.Msg)
				}
			}
			var others []string
			for _, e := range res.Diags.Errs {
				if e.Code != check.CfgNeeds.String() {
					others = append(others, e.Code)
				}
			}
			if diff := cmp.Diff(tc.Others, others, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("other errors of the lint run (-want +got):\n%s\n%s", diff, res.Diags.Error())
			}
			checkNeedsOutcome(t, plan, root, rep, *tc.Lint)

			lres, err := app.List(context.Background(), app.LintOptions{
				File: needsFile, Root: root, NoGit: true,
				ProfileInput: app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("List returned an environment error: %v", err)
			}
			want := *tc.Lint
			if tc.List != nil {
				want = *tc.List
			}
			checkNeedsDiags(t, "list", want, lres.Diags)
		})
	}
}

func checkNeedsDiags(t *testing.T, run string, want []needsDiag, got errs.List) {
	t.Helper()

	var have []needsDiag
	for _, e := range got.Errs {
		if e.Code != check.CfgNeeds.String() {
			continue
		}
		if e.Pos.File != needsFile {
			t.Errorf("%s: %q is placed in %q, want %s", run, e.Msg, e.Pos.File, needsFile)
		}
		have = append(have, needsDiag{Line: e.Pos.Line, Msg: e.Msg})
	}
	if diff := cmp.Diff(want, have, cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("cfg.needs of the %s run (-want +got):\n%s\nevery error: %v", run, diff, got.Error())
	}
}

func checkNeedsOutcome(t *testing.T, plan []check.Step, root string, rep *check.ResolveReport, want []needsDiag) {
	t.Helper()

	env := app.NewCheckEnvFor(config.Checks{}, true, app.CheckInputs{Root: root, NoGit: true, Resolve: rep})
	outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	for _, o := range outcomes {
		if o.Spec.ID != check.CfgNeeds {
			continue
		}
		r := o.Result
		switch {
		case len(want) == 0 && r.Status != check.StatusPass:
			t.Errorf("cfg.needs = %s/%s (%q), want pass: lint reaches phase 8, where the check looks", r.Status, r.Reason, r.Detail)
		case len(want) > 0 && r.Status != check.StatusFail:
			t.Errorf("cfg.needs = %s/%s (%q), want fail", r.Status, r.Reason, r.Detail)
		case len(want) > 0:
			first := fmt.Sprintf("%s:%d:", needsFile, want[0].Line)
			if !strings.HasPrefix(r.Detail, first) || !strings.Contains(r.Detail, want[0].Msg) {
				t.Errorf("cfg.needs Detail = %q, want the first finding %s %q", r.Detail, first, want[0].Msg)
			}
			if more := fmt.Sprintf(" and %d more", len(want)-1); len(want) > 1 && !strings.HasSuffix(r.Detail, more) {
				t.Errorf("cfg.needs Detail = %q, want it to end with %q", r.Detail, more)
			}
		}

		return
	}
	t.Errorf("group B of the registry ran no cfg.needs")
}

func loadNeedsCases(t *testing.T) []needsCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(needsCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []needsCase
	dec, err := yamlutil.Decode(needsCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", needsCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", needsCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", needsCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Src == "":
			t.Fatalf("row %d: name and src are required", i+1)
		case seen[row.Name]:
			t.Fatalf("row %d repeats the name %q; subtests are addressed by name", i+1, row.Name)
		case row.Source == "":
			t.Fatalf("row %q names no source; an expectation nobody can trace back is a guess", row.Name)
		case row.Lint == nil:
			t.Fatalf("row %q: lint is required ([] for none)", row.Name)
		}
		for _, d := range append(slicesOf(row.Lint), slicesOf(row.List)...) {
			if d.Line < 1 || d.Msg == "" {
				t.Fatalf("row %q: a diagnostic states line and msg", row.Name)
			}
		}
		seen[row.Name] = true
	}

	return rows
}

func slicesOf(p *[]needsDiag) []needsDiag {
	if p == nil {
		return nil
	}

	return *p
}

func TestNeedsLimitStaysWithTheProfile(t *testing.T) {
	t.Parallel()

	const limit = 50 // gitlabver's default ci_needs_size_limit
	for _, n := range []int{limit, limit + 1} {
		t.Run(fmt.Sprintf("%d needs", n), func(t *testing.T) {
			t.Parallel()

			var b strings.Builder
			b.WriteString("stages: [build, test]\n")
			names := make([]string, 0, n)
			for i := 1; i <= n; i++ {
				name := fmt.Sprintf("t%02d", i)
				names = append(names, name)
				fmt.Fprintf(&b, "%s:\n  stage: build\n  script: [make]\n", name)
			}
			testLine := 1 + 3*n + 1
			fmt.Fprintf(&b, "test:\n  stage: test\n  script: [make]\n  needs: [%s]\n", strings.Join(names, ", "))
			root := writeRepo(t, map[string]string{needsFile: b.String()})

			res, err := app.Lint(context.Background(), app.LintOptions{File: needsFile, Root: root, NoGit: true}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint returned an environment error: %v", err)
			}
			checkNeedsDiags(t, "lint", nil, res.Diags)
			if !res.Diags.IsEmpty() {
				t.Errorf("lint errors = %v, want none", res.Diags.Error())
			}

			lres, err := app.List(context.Background(), app.LintOptions{
				File: needsFile, Root: root, NoGit: true,
				ProfileInput: app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("List returned an environment error: %v", err)
			}
			var want []needsDiag
			if n > limit {
				want = []needsDiag{{Line: testLine, Msg: fmt.Sprintf(
					"test: one job can only need %d others, but you have listed %d. See needs keyword documentation for more details", limit, n)}}
			}
			checkNeedsDiags(t, "list", want, lres.Diags)
		})
	}
}

func TestNeedNameLength(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		base string
		long bool
	}{
		{name: "an instance name of 255 characters", base: strings.Repeat("a", 251)},
		{name: "an instance name of 256 characters", base: strings.Repeat("a", 252), long: true},
		{name: "255 characters of two bytes each", base: strings.Repeat("é", 251)},
		{name: "256 characters of two bytes each", base: strings.Repeat("é", 252), long: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := "stages: [build, test]\n" +
				"build:\n  stage: build\n  script: [make]\n  needs: [\"" + tc.base + "\"]\n" +
				"\"" + tc.base + "\":\n  stage: test\n  script: [make]\n  parallel: 2\n"
			root := writeRepo(t, map[string]string{needsFile: src})

			res, err := app.Lint(context.Background(), app.LintOptions{File: needsFile, Root: root, NoGit: true}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint returned an environment error: %v", err)
			}
			var want []needsDiag
			for _, inst := range []string{tc.base + " 1/2"} {
				if tc.long {
					want = append(want, needsDiag{Line: 2, Msg: "build job: need `" + inst + "` name is too long (maximum is 255 characters)"})
				} else {
					want = append(want, needsDiag{Line: 2, Msg: "build job: need " + inst + " is not defined in current or prior stages"})
				}
			}
			checkNeedsDiags(t, "lint", want, res.Diags)
		})
	}
}

func TestNeedsLimitOfZeroForbidsNeeds(t *testing.T) {
	t.Parallel()

	const refusal = "j: one job can only need 0 others, but you have listed 1. See needs keyword documentation for more details"
	const zero = "version: 1\ngitlab:\n  limits:\n    ci_needs_size_limit: 0\n"
	tests := []struct {
		name   string
		config string
		needs  string
		want   string
	}{
		{name: "one need under zero", config: zero, needs: "  needs: [build]\n", want: refusal},
		{name: "an empty needs under zero", config: zero, needs: "  needs: []\n"},
		{name: "a cross pipeline need alone under zero", config: zero, needs: "  needs: [{pipeline: $PARENT_PIPELINE_ID, job: x}]\n"},
		{name: "the key left out keeps the default", config: "version: 1\ngitlab:\n  limits:\n    ci_max_includes: 100\n", needs: "  needs: [build]\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, map[string]string{
				".glci/config.yml": tc.config,
				needsFile:          "stages: [build, test]\nbuild:\n  stage: build\n  script: [make]\nj:\n  stage: test\n  script: [make]\n" + tc.needs,
			})
			res, err := app.List(context.Background(), app.LintOptions{
				File: needsFile, Root: root, NoGit: true,
				ProfileInput: app.ProfileInput{Profile: "default", Source: "push", Ref: "main"},
			}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("List returned an environment error: %v", err)
			}
			var got []string
			for _, e := range res.Diags.Errs {
				got = append(got, e.Msg)
			}
			var want []string
			if tc.want != "" {
				want = []string{tc.want}
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("errors of list (-want +got):\n%s", diff)
			}
		})
	}
}
