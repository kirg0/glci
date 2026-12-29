package check_test

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	varCasesFile = "../../testdata/checks/vars.yaml"
	varCIFile    = ".gitlab-ci.yml"
	posToken     = "<pos>"
)

var varCheckIDs = []check.ID{check.VarUndefined, check.VarEmpty, check.VarFile, check.VarShadow, check.VarProtected}

var varLevels = map[string]vars.Level{
	"--var":      vars.LevelCLI,
	"--var-file": vars.LevelVarFile,
	"profile":    vars.LevelProfile,
	"secret":     vars.LevelSecret,
	"config":     vars.LevelSaved,
	"host":       vars.LevelHost,
	"predefined": vars.LevelPredefined,
}

var varStatuses = map[string]check.Status{
	"pass": check.StatusPass,
	"fail": check.StatusFail,
	"skip": check.StatusSkip,
}

var varReasons = map[string]check.SkipReason{
	"none":           check.SkipReasonNone,
	"not_applicable": check.SkipReasonNotApplicable,
}

var positionedLine = regexp.MustCompile(`^` + regexp.QuoteMeta(varCIFile) + `:(\d+):(\d+): (.*)$`)

type varCase struct {
	Name       string        `yaml:"name"`
	Check      check.ID      `yaml:"check"`
	Why        string        `yaml:"why"`
	CI         string        `yaml:"ci"`
	NoVars     bool          `yaml:"no_vars"`
	NoPipe     bool          `yaml:"no_pipeline"`
	Profile    varProfile    `yaml:"profile"`
	ProjectDir string        `yaml:"project_dir"`
	Chain      []varChainRow `yaml:"chain"`
	Declared   []varDeclRow  `yaml:"declared"`
	Ignore     []string      `yaml:"ignore"`
	Status     string        `yaml:"status"`
	Reason     string        `yaml:"reason"`
	Detail     string        `yaml:"detail"`
	Long       *[]varLongRow `yaml:"long"`
}

type varProfile struct {
	Source    string `yaml:"source"`
	Ref       string `yaml:"ref"`
	Tag       bool   `yaml:"tag"`
	Protected bool   `yaml:"protected"`
}

type varChainRow struct {
	Name   string `yaml:"name"`
	Value  string `yaml:"value"`
	Level  string `yaml:"level"`
	Origin string `yaml:"origin"`
}

type varDeclRow struct {
	Name      string `yaml:"name"`
	Secret    bool   `yaml:"secret"`
	File      bool   `yaml:"file"`
	Protected bool   `yaml:"protected"`
}

type varLongRow struct {
	At   string `yaml:"at"`
	Text string `yaml:"text"`
}

func loadVarCases(t *testing.T) []varCase {
	t.Helper()

	src, err := os.ReadFile(varCasesFile)
	if err != nil {
		t.Fatalf("read %s: %v", varCasesFile, err)
	}
	var cases []varCase
	dec, err := yamlutil.Decode(varCasesFile, src, &cases)
	if err != nil {
		t.Fatalf("decode %s: %v", varCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", varCasesFile, u.Msg)
	}
	if len(cases) == 0 {
		t.Fatalf("%s holds no rows", varCasesFile)
	}

	seen := map[string]bool{}
	for _, c := range cases {
		if seen[c.Name] {
			t.Errorf("%s: row %q appears twice", varCasesFile, c.Name)
		}
		seen[c.Name] = true
		if !slices.Contains(varCheckIDs, c.Check) {
			t.Errorf("%s: row %q runs %q, which is no var.* check", varCasesFile, c.Name, c.Check)
		}
		if _, ok := varStatuses[c.Status]; !ok {
			t.Errorf("%s: row %q: unknown status %q", varCasesFile, c.Name, c.Status)
		}
		if _, ok := varReasons[c.Reason]; !ok {
			t.Errorf("%s: row %q: unknown reason %q", varCasesFile, c.Name, c.Reason)
		}
		if c.Long == nil {
			t.Errorf("%s: row %q states no long; an empty Long is written long: []", varCasesFile, c.Name)
		}
		if c.Why == "" {
			t.Errorf("%s: row %q has no why", varCasesFile, c.Name)
		}
		for _, ch := range c.Chain {
			if _, ok := varLevels[ch.Level]; !ok {
				t.Errorf("%s: row %q: unknown chain level %q", varCasesFile, c.Name, ch.Level)
			}
		}
		if c.CI == "" {
			for _, l := range *c.Long {
				if l.At != "" {
					t.Errorf("%s: row %q has no ci, and a line of long points at %q in it", varCasesFile, c.Name, l.At)
				}
			}
		}
	}

	return cases
}

type typedMark struct{ calls int }

func (m *typedMark) AfterPhase(id resolve.PhaseID, _ *resolve.State) {
	if id == resolve.PhaseTyped {
		m.calls++
	}
}

func typedCI(t *testing.T, src string) *model.Pipeline {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{File: varCIFile, Source: []byte(src), Prov: provenance.NewBuilder(), Target: target}
	mark := &typedMark{}
	p, err := resolve.NewPipeline(resolve.PipelineOptions{
		Phases: []resolve.Phase{
			resolve.NewParsePhase(),
			resolve.NewAnchorsPhase(),
			resolve.NewIncludePhase(nil, nil, resolve.IncludeVariables{}),
			resolve.NewExtendsPhase(),
			resolve.NewReferencePhase(),
			resolve.NewDefaultsPhase(),
			resolve.NewGlobalsPhase(),
			resolve.NewTypedPhase(resolve.TypedPhaseOptions{}),
		},
		Hooks: []resolve.Hook{mark},
	})
	if err != nil {
		t.Fatalf("assemble phases 1 to 8: %v", err)
	}
	p.Run(context.Background(), st)
	if mark.calls != 1 || st.Typed == nil {
		t.Fatalf("phase 8 ran %d times; the fixture stops before it: %v", mark.calls, st.Diag)
	}
	if !st.Diag.IsEmpty() {
		t.Fatalf("phases 1 to 8 reported errors on the fixture; the row is about the checks: %v", st.Diag)
	}

	return st.Typed
}

func lexIfNames(t *testing.T) func(string) ([]vars.Ref, error) {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})

	return func(expr string) ([]vars.Ref, error) {
		tokens, err := rules.Lex(expr, target)
		if err != nil {
			return nil, err
		}
		var refs []vars.Ref
		for _, tok := range tokens {
			if tok.Kind == rules.KindVariable {
				refs = append(refs, vars.Ref{Name: tok.Value, Text: tok.Text, Start: tok.Offset, End: tok.Offset + len(tok.Text)})
			}
		}

		return refs, nil
	}
}

func (c varCase) input(t *testing.T) *check.VarsInput {
	t.Helper()

	if c.NoVars {
		return nil
	}
	profile := vars.Profile{Source: "push", Ref: "main", Tag: c.Profile.Tag, Protected: c.Profile.Protected}
	if c.Profile.Source != "" {
		profile.Source = c.Profile.Source
	}
	if c.Profile.Ref != "" {
		profile.Ref = c.Profile.Ref
	}
	predef, _ := vars.ConfigPredefined(vars.Facts{Profile: profile})
	store := vars.NewStore()
	for _, ch := range c.Chain {
		store.Set(vars.Var{Name: ch.Name, Value: ch.Value, Level: varLevels[ch.Level], Origin: ch.Origin})
	}
	declared := make([]check.DeclaredVar, 0, len(c.Declared))
	for _, d := range c.Declared {
		declared = append(declared, check.DeclaredVar{Name: d.Name, Secret: d.Secret, File: d.File, Protected: d.Protected})
	}

	return &check.VarsInput{
		Chain:      store.Raw(),
		Predefined: predef,
		ProjectDir: c.ProjectDir,
		Declared:   declared,
		Ignore:     c.Ignore,
		IfNames:    lexIfNames(t),
	}
}

func varCheck(t *testing.T, id check.ID) check.Check {
	t.Helper()

	for _, c := range check.VarChecks() {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("check.VarChecks has no %s", id)

	return check.Check{}
}

type gotLine struct {
	pos  string
	line int
	col  int
	text string
}

func splitLong(t *testing.T, long string) []gotLine {
	t.Helper()

	if long == "" {
		return nil
	}
	var out []gotLine
	for _, l := range strings.Split(long, "\n") {
		if m := positionedLine.FindStringSubmatch(l); m != nil {
			line, _ := strconv.Atoi(m[1])
			col, _ := strconv.Atoi(m[2])
			out = append(out, gotLine{pos: l[:len(l)-len(m[3])-2], line: line, col: col, text: m[3]})

			continue
		}
		if strings.HasPrefix(l, varCIFile+":") {
			t.Errorf("line %q names %s with no line and column; a finding in the configuration is placed", l, varCIFile)
		}
		out = append(out, gotLine{text: l})
	}

	return out
}

func textAt(src string, line, col int) (string, bool) {
	lines := strings.Split(src, "\n")
	if line < 1 || line > len(lines) {
		return "", false
	}
	l := lines[line-1]
	if col < 1 || col > len(l)+1 {
		return "", false
	}

	return l[col-1:], true
}

func TestVarChecksWithoutAResolvedConfiguration(t *testing.T) {
	t.Parallel()

	const unresolved = "there is no resolved configuration to scan for variables"
	in := &check.VarsInput{Declared: []check.DeclaredVar{{Name: "ZZZ_DECLARED", File: true, Protected: true}}}
	for _, id := range varCheckIDs {
		t.Run(string(id), func(t *testing.T) {
			t.Parallel()

			c := varCheck(t, id)
			got := c.Run(t.Context(), check.NewEnv(check.EnvOptions{Vars: in}))
			want := check.Result{Status: check.StatusSkip, Reason: check.SkipReasonNotApplicable, Detail: unresolved}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("without a pipeline (-want +got):\n%s", diff)
			}

			control := c.Run(t.Context(), check.NewEnv(check.EnvOptions{Vars: in, Pipeline: &model.Pipeline{}}))
			if control.Detail == unresolved {
				t.Errorf("with an empty resolved pipeline %s still reads %q; the nil pipeline is not what the row above measures", id, control.Detail)
			}
		})
	}
}

func TestVarCheckTable(t *testing.T) {
	t.Parallel()

	cases := loadVarCases(t)
	statuses := map[check.ID]map[check.Status]int{}
	for _, c := range cases {
		if statuses[c.Check] == nil {
			statuses[c.Check] = map[check.Status]int{}
		}
		statuses[c.Check][varStatuses[c.Status]]++
	}
	for _, id := range varCheckIDs {
		for _, st := range []check.Status{check.StatusPass, check.StatusFail, check.StatusSkip} {
			if statuses[id][st] == 0 {
				t.Errorf("%s: the table has no row where %s ends in %s", varCasesFile, id, st)
			}
		}
	}

	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			if tc.NoPipe && tc.CI != "" {
				t.Fatalf("%s: row %q has both no_pipeline and ci", varCasesFile, tc.Name)
			}
			pipe := &model.Pipeline{}
			if tc.NoPipe {
				pipe = nil
			}
			if tc.CI != "" {
				pipe = typedCI(t, tc.CI)
			}
			c := varCheck(t, tc.Check)
			run := func() check.Result {
				env := check.NewEnv(check.EnvOptions{Pipeline: pipe, Vars: tc.input(t)})

				return c.Run(t.Context(), env)
			}
			got := run()
			if again := run(); !cmp.Equal(got, again) {
				t.Errorf("a second run differs (-first +second):\n%s", cmp.Diff(got, again))
			}

			lines := splitLong(t, got.Long)
			gotTexts := make([]string, 0, len(lines))
			for _, l := range lines {
				gotTexts = append(gotTexts, l.text)
			}
			wantTexts := make([]string, 0, len(*tc.Long))
			for _, l := range *tc.Long {
				wantTexts = append(wantTexts, l.Text)
			}
			if diff := cmp.Diff(wantTexts, gotTexts); diff != "" {
				t.Errorf("lines of Long (-want +got):\n%s\nLong:\n%s", diff, got.Long)
			}
			for i, l := range lines {
				if i >= len(*tc.Long) {
					break
				}
				want := (*tc.Long)[i].At
				switch {
				case want == "" && l.pos != "":
					t.Errorf("line %d %q is placed at %s, want no position", i+1, l.text, l.pos)
				case want != "" && l.pos == "":
					t.Errorf("line %d %q has no position, want one pointing at %q", i+1, l.text, want)
				case want != "":
					at, ok := textAt(tc.CI, l.line, l.col)
					if !ok {
						t.Errorf("line %d %q is placed at %s, outside the fixture", i+1, l.text, l.pos)
					} else if !strings.HasPrefix(at, want) {
						t.Errorf("line %d %q is placed at %s, which points at %q; want %q", i+1, l.text, l.pos, at, want)
					}
				}
			}

			wantDetail := tc.Detail
			if strings.Contains(wantDetail, posToken) {
				first := ""
				if len(lines) > 0 {
					first = lines[0].pos
				}
				wantDetail = strings.ReplaceAll(wantDetail, posToken, first)
			}
			if got.Status != varStatuses[tc.Status] || got.Reason != varReasons[tc.Reason] || got.Detail != wantDetail {
				t.Errorf("Run = %s/%s %q, want %s/%s %q", got.Status, got.Reason, got.Detail, tc.Status, tc.Reason, wantDetail)
			}
			if t.Failed() {
				t.Logf("why: %s", tc.Why)
			}
		})
	}
	t.Logf("%d rows over %d checks", len(cases), len(statuses))
}

func TestVarUndefinedAsksNothingAboutANameOfTheNote(t *testing.T) {
	t.Parallel()

	const src = "variables:\n  IMAGE: r.example.com/$NAME\na:\n  variables:\n    NAME: app\n  script: [x]\nb:\n  script: [x, echo $OTHER]\n"
	tc := varCase{Name: "prompt", Check: check.VarUndefined}
	got := varCheck(t, check.VarUndefined).Run(t.Context(),
		check.NewEnv(check.EnvOptions{Pipeline: typedCI(t, src), Vars: tc.input(t), Prompt: true}))

	if got.Status != check.StatusNeedsInput {
		t.Fatalf("status = %v, want needs_input: $OTHER is the control that the form asks at all", got.Status)
	}
	var asked []string
	for _, f := range got.Fixes {
		asked = append(asked, f.Field)
	}
	if diff := cmp.Diff([]string{"OTHER"}, asked); diff != "" {
		t.Errorf("names the form asks (-want +got), ADR-0462 D3:\n%s\nLong:\n%s", diff, got.Long)
	}
	if !strings.Contains(got.Long, "NAME is defined only in jobs:a, used in variables:IMAGE") {
		t.Errorf("Long holds no note on NAME beside the finding:\n%s", got.Long)
	}
}

func TestVarChecksAreTheirCatalogRows(t *testing.T) {
	t.Parallel()

	env := check.NewEnv(check.EnvOptions{})
	var got []check.ID
	for _, c := range check.VarChecks() {
		got = append(got, c.ID)
		if c.Spec != row(t, c.ID) {
			t.Errorf("%s: Spec = %+v, want the catalog row %+v", c.ID, c.Spec, row(t, c.ID))
		}
		if !c.Implemented || c.Run == nil {
			t.Errorf("%s: Implemented %t, Run present %t; both must hold", c.ID, c.Implemented, c.Run != nil)
		}
		if len(c.DependsOn) != 0 {
			t.Errorf("%s: DependsOn = %v, want none", c.ID, c.DependsOn)
		}
		if c.Resources != nil {
			if keys := c.Resources(env); len(keys) != 0 {
				t.Errorf("%s: Resources = %v, want none; the variables arrive in EnvOptions.Vars", c.ID, keys)
			}
		}
	}
	if diff := cmp.Diff(append(slices.Clone(varCheckIDs), check.VarExpand), got); diff != "" {
		t.Errorf("check.VarChecks IDs (-want +got):\n%s", diff)
	}
}

func TestVarChecksRunOverTheRegistry(t *testing.T) {
	t.Parallel()

	reg, err := withImplemented(t, check.NewRegistry()).Build()
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupData}})
	pipe := typedCI(t, "build:\n  variables:\n    CI_JOB_NAME: mine\n  script: echo $NOPE\n")
	in := &check.VarsInput{
		Chain:    vars.NewStore().Raw(),
		Declared: []check.DeclaredVar{{Name: "KEY", Secret: true, File: true, Protected: true}},
		IfNames:  lexIfNames(t),
	}
	in.Predefined, _ = vars.ConfigPredefined(vars.Facts{Profile: vars.Profile{Source: "push", Ref: "main"}})

	outcomes, err := check.Run(t.Context(), plan, check.NewEnv(check.EnvOptions{Pipeline: pipe, Vars: in}), check.RunOptions{})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	got := map[check.ID]string{}
	for _, o := range outcomes {
		if slices.Contains(varCheckIDs, o.Spec.ID) {
			got[o.Spec.ID] = o.Result.Status.String()
		}
	}
	want := map[check.ID]string{
		check.VarUndefined: "fail",
		check.VarEmpty:     "pass",
		check.VarFile:      "pass",
		check.VarShadow:    "fail",
		check.VarProtected: "fail",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("outcomes of group D (-want +got):\n%s", diff)
	}
}
