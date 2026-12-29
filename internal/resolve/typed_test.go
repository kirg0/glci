package resolve_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

func TestTypedSeparatesRootKeysFromJobs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		src    string
		stages []string
		jobs   []string
		codes  []string
	}{
		{
			name:   "a job and the stages it names",
			src:    "stages:\n  - build\n  - test\nbuild:\n  stage: build\n  script: [make]\n",
			stages: []string{"build", "test"},
			jobs:   []string{"build"},
		},
		{
			name:   "nested stages are flattened in depth and not made unique",
			src:    "stages: [[build, test], build]\nbuild:\n  stage: build\n  script: [make]\n",
			stages: []string{"build", "test", "build"},
			jobs:   []string{"build"},
		},
		{
			name:  "every root key of the dictionary is configuration",
			src:   "variables:\n  A: '1'\ndefault:\n  image: golang\nworkflow:\n  rules:\n    - when: always\n",
			codes: []string{"cfg.jobs"},
		},
		{
			name: "a misspelled root key is a job, which is how GitLab reads it",
			src:  "varibles:\n  script: [make]\n",
			jobs: []string{"varibles"},
		},
		{
			name: "a hidden job leaves the model in phase 8",
			src:  ".hidden:\n  script: [make]\nbuild:\n  script: [make]\n",
			jobs: []string{"build"},
		},
		{
			name:  "an empty document is a pipeline with nothing in it",
			src:   "",
			codes: []string{"cfg.jobs"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			parsed, diags := resolve.Parse("ci.yml", []byte(tt.src))
			if !diags.IsEmpty() {
				t.Fatalf("parse: %v", diags.Error())
			}

			res, diags := runTyped(t, "ci.yml", parsed.Body, typedOptions{})
			pipe := res.Pipeline
			if diff := cmp.Diff(tt.codes, codesOfDiags(diags), cmpopts.EquateEmpty()); diff != "" {
				t.Fatalf("error codes (-want +got):\n%s\n%s", diff, diags.Error())
			}

			if got := pipe.Stages; !equal(got, tt.stages) {
				t.Errorf("stages = %v, want %v", got, tt.stages)
			}
			if got := pipe.Order; !equal(got, tt.jobs) {
				t.Errorf("jobs = %v, want %v", got, tt.jobs)
			}
			for _, name := range tt.jobs {
				job, ok := pipe.Jobs[name]
				if !ok {
					t.Fatalf("job %q is in the order and not in the map", name)
				}
				if job.Name != name {
					t.Errorf("job %q carries the name %q", name, job.Name)
				}
			}
		})
	}
}

func TestTypedRefusesADocumentThatIsNotAMapping(t *testing.T) {
	t.Parallel()

	parsed, diags := resolve.Parse("ci.yml", []byte("- build\n- test\n"))
	if !diags.IsEmpty() {
		t.Fatalf("parse: %v", diags.Error())
	}

	res, diags := runTyped(t, "ci.yml", parsed.Body, typedOptions{})
	pipe := res.Pipeline
	if diags.Len() != 1 {
		t.Fatalf("diagnostics = %d, want 1: %v", diags.Len(), diags.Error())
	}
	if got := diags.Errs[0].Code; got != "cfg.schema" {
		t.Errorf("code = %q, want %q", got, "cfg.schema")
	}
	if got := diags.Errs[0].Pos; got.File != "ci.yml" || got.Line == 0 {
		t.Errorf("pos = %q, want the file and the line the document starts on", got.String())
	}
	if pipe == nil {
		t.Error("pipeline is nil; an empty pipeline and a missing one are different answers")
	}
}

func TestTypedDiagnostics(t *testing.T) {
	t.Parallel()

	for _, tc := range loadTypedCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.pending != "" {
				t.Skip(tc.pending)
			}

			parsed, diags := resolve.Parse("ci.yml", []byte(tc.src))
			if !diags.IsEmpty() {
				t.Fatalf("parse: %v", diags.Error())
			}
			if !parsed.Warnings.IsEmpty() {
				t.Errorf("phase 1 warned on a row of the phase 8 table; every diagnostic of a row is phase 8's:\n%s",
					renderTypedDiags(parsed.Warnings))
			}

			opts := typedOptions{AllowUnknownKeys: tc.allowUnknown, AsTemplate: tc.asTemplate}
			if tc.target != "" {
				opts.Target = typedTarget(t, tc.target)
			}

			res, diags := runTyped(t, "ci.yml", parsed.Body, opts)
			if res.Pipeline == nil {
				t.Fatal("pipeline is nil; phase 8 hands a pipeline over even when it reports errors")
			}

			compareTypedDiags(t, "errors", diags, tc.errors)
			compareTypedDiags(t, "warnings", res.Warnings, tc.warnings)

			if tc.checkJobs {
				if diff := cmp.Diff(tc.jobs, res.Pipeline.Order, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("Pipeline.Order (-want +got):\n%s", diff)
				}
				for _, name := range res.Pipeline.Order {
					if job, ok := res.Pipeline.Jobs[name]; !ok || job.Name != name {
						t.Errorf("job %q is in the order and not in the map under its own name", name)
					}
				}
			}

			again, diagsAgain := runTyped(t, "ci.yml", parsed.Body, opts)
			if diff := cmp.Diff(diags, diagsAgain); diff != "" {
				t.Errorf("errors differ between two runs over the same tree (-first +second):\n%s", diff)
			}
			if diff := cmp.Diff(res.Warnings, again.Warnings); diff != "" {
				t.Errorf("warnings differ between two runs over the same tree (-first +second):\n%s", diff)
			}
		})
	}
}

func TestTypedCarriesVariablesIntoTheModel(t *testing.T) {
	t.Parallel()

	src := "" +
		"variables:\n" +
		"  A: 1\n" +
		"  B:\n" +
		"    value: two\n" +
		"    expand: false\n" +
		"  C:\n" +
		"    value: c\n" +
		"    description: pick one\n" +
		"    options: [c, e]\n" +
		"build:\n" +
		"  script: [make]\n" +
		"  variables:\n" +
		"    D: |\n" +
		"      multi\n" +
		"    E:\n" +
		"      value: \"5\"\n" +
		"      expand: true\n"

	parsed, diags := resolve.Parse("ci.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("parse: %v", diags.Error())
	}
	res, diags := runTyped(t, "ci.yml", parsed.Body, typedOptions{})
	if !diags.IsEmpty() {
		t.Fatalf("typed: %v", diags.Error())
	}

	no, yes := false, true
	wantRoot := model.Variables{
		Values: map[string]model.Variable{
			"A": {Value: "1"},
			"B": {Value: "two", Expand: &no},
			"C": {Value: "c", Description: "pick one", Options: []string{"c", "e"}},
		},
		Order: []string{"A", "B", "C"},
	}
	wantJob := model.Variables{
		Values: map[string]model.Variable{
			"D": {Value: "multi\n"},
			"E": {Value: "5", Expand: &yes},
		},
		Order: []string{"D", "E"},
	}
	ignorePos := cmpopts.IgnoreFields(model.Variable{}, "Pos")

	if diff := cmp.Diff(wantRoot, res.Pipeline.Variables, ignorePos); diff != "" {
		t.Errorf("root variables (-want +got):\n%s", diff)
	}
	job, ok := res.Pipeline.Jobs["build"]
	if !ok {
		t.Fatal("job build is missing from the model")
	}
	if diff := cmp.Diff(wantJob, job.Variables, ignorePos); diff != "" {
		t.Errorf("job variables (-want +got):\n%s", diff)
	}

	if got := res.Pipeline.Variables.Values["A"].Pos.Line; got != 2 {
		t.Errorf("root variable A at line %d, want 2", got)
	}
	if got := job.Variables.Values["D"].Pos.Line; got != 13 {
		t.Errorf("job variable D at line %d, want 13", got)
	}
}

func TestTypedPhaseReadsTheRunsTargetAndAppendsItsWarnings(t *testing.T) {
	t.Parallel()

	src := "" +
		"build:\n" +
		"  run:\n" +
		"    - name: a\n" +
		"      script: b\n" +
		"  release:\n" +
		"    tag_name: v1\n" +
		"  zeta: 1\n" +
		".x:\n" +
		"  script: [make]\n"
	const (
		gateText    = "run: is available since GitLab 17.4, target version is 16.11"
		unknownText = "jobs:build config contains unknown keys: zeta"
	)

	tests := []struct {
		name         string
		opts         resolve.TypedPhaseOptions
		wantErrs     []string
		wantWarnings []string
		wantOrder    []string
	}{
		{
			name:         "without flags an unknown key is an error and hidden jobs leave",
			wantErrs:     []string{gateText, unknownText},
			wantWarnings: []string{"seeded by an earlier phase", "cfg.accepted"},
			wantOrder:    []string{"build"},
		},
		{
			name:         "with both flags the unknown key warns and the hidden job stays",
			opts:         resolve.TypedPhaseOptions{AllowUnknownKeys: true, AsTemplate: true},
			wantErrs:     []string{gateText},
			wantWarnings: []string{"seeded by an earlier phase", "cfg.accepted", unknownText},
			wantOrder:    []string{"build", ".x"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			parsed, diags := resolve.Parse("ci.yml", []byte(src))
			if !diags.IsEmpty() {
				t.Fatalf("parse: %v", diags.Error())
			}

			st := &resolve.State{File: "ci.yml", Target: typedTarget(t, "16.11")}
			st.SetBody(parsed.Body)
			st.Warnings.Add(errs.New("cfg.version", errs.At("ci.yml", 1, 1), "seeded by an earlier phase"))

			diags = resolve.NewTypedPhase(tt.opts).Run(context.Background(), st)

			if diff := cmp.Diff(tt.wantErrs, typedTexts(diags)); diff != "" {
				t.Errorf("errors (-want +got):\n%s", diff)
			}
			var gotWarnings []string
			for _, w := range st.Warnings.Errs {
				if w.Code == "cfg.accepted" {
					gotWarnings = append(gotWarnings, w.Code)

					continue
				}
				gotWarnings = append(gotWarnings, w.Msg)
			}
			if diff := cmp.Diff(tt.wantWarnings, gotWarnings); diff != "" {
				t.Errorf("State.Warnings (-want +got):\n%s", diff)
			}

			if st.Typed == nil {
				t.Fatal("State.Typed is nil after phase 8")
			}
			if diff := cmp.Diff(tt.wantOrder, st.Typed.Order); diff != "" {
				t.Errorf("State.Typed.Order (-want +got):\n%s", diff)
			}
		})
	}
}

// No key without a job's shape: it would refuse jobs: and hide every job's diagnostics, ADR-0204
func TestTypedReportsInTheSameOrderEveryRun(t *testing.T) {
	t.Parallel()

	src := "" +
		"default:\n  foo: 1\n  variables:\n    A: '1'\n" +
		"variables:\n  V: {value: x, options: [y]}\n  W: {value: z, options: [q]}\n" +
		"zeta:\n  script: [make]\n  type: build\n  release: {tag_name: v1}\n  b: 1\n  a: 2\n" +
		"alpha:\n  script: [make]\n  secrets: {DB: {vault: a/b@c}}\n  image: {name: x, foo: 1}\n" +
		".blank: {}\n" +
		"Mixed:\n  script: [make]\n  Artifacts: {}\n"

	parsed, diags := resolve.Parse("ci.yml", []byte(src))
	if !diags.IsEmpty() {
		t.Fatalf("parse: %v", diags.Error())
	}

	opts := typedOptions{Target: typedTarget(t, "18.11")}
	first, firstErrs := runTyped(t, "ci.yml", parsed.Body, opts)
	if firstErrs.Len() < 5 || first.Warnings.Len() < 2 {
		t.Fatalf("the body is meant to trip many diagnostics, got %d errors and %d warnings:\n%s%s",
			firstErrs.Len(), first.Warnings.Len(), renderTypedDiags(firstErrs), renderTypedDiags(first.Warnings))
	}

	for run := 2; run <= 5; run++ {
		next, nextErrs := runTyped(t, "ci.yml", parsed.Body, opts)
		if diff := cmp.Diff(firstErrs, nextErrs); diff != "" {
			t.Errorf("run %d: errors differ from run 1 (-first +run):\n%s", run, diff)
		}
		if diff := cmp.Diff(first.Warnings, next.Warnings); diff != "" {
			t.Errorf("run %d: warnings differ from run 1 (-first +run):\n%s", run, diff)
		}
		if diff := cmp.Diff(first.Pipeline.Order, next.Pipeline.Order); diff != "" {
			t.Errorf("run %d: job order differs from run 1 (-first +run):\n%s", run, diff)
		}
	}
}

const typedCasesFile = "../../testdata/typed/cases.yaml"

type typedCase struct {
	name         string
	src          string
	target       string
	pending      string
	allowUnknown bool
	asTemplate   bool
	errors       []typedDiag
	warnings     []typedDiag
	jobs         []string
	checkJobs    bool
}

type typedDiag struct {
	Code       string
	Line       int
	Msg        string
	Hint       string
	HintHas    string
	HintLacks  string
	Candidates int
}

func loadTypedCases(t *testing.T) []typedCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(typedCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	parsed, diags := yamlutil.Parse(typedCasesFile, src)
	if !diags.IsEmpty() {
		t.Fatalf("parsing the table: %v", diags.Error())
	}
	value, ok := yamlutil.Value(parsed.Body)
	if !ok {
		t.Fatal("the table has no value")
	}
	rows, ok := value.([]any)
	if !ok || len(rows) == 0 {
		t.Fatalf("the table is %T, want a non-empty sequence of rows", value)
	}

	seen := make(map[string]bool, len(rows))
	cases := make([]typedCase, 0, len(rows))
	for i, row := range rows {
		m, ok := row.(map[string]any)
		if !ok {
			t.Fatalf("row %d is %T, want a mapping", i+1, row)
		}
		where := fmt.Sprintf("row %d", i+1)

		var tc typedCase
		for key, v := range m {
			switch key {
			case "name":
				tc.name = fixtureString(t, where, key, v)
			case "src":
				tc.src = fixtureString(t, where, key, v)
			case "target":
				tc.target = fixtureString(t, where, key, v)
			case "pending":
				tc.pending = fixtureString(t, where, key, v)
			case "allow_unknown":
				tc.allowUnknown = fixtureBool(t, where, key, v)
			case "as_template":
				tc.asTemplate = fixtureBool(t, where, key, v)
			case "errors":
				tc.errors = fixtureDiags(t, where, key, v)
			case "warnings":
				tc.warnings = fixtureDiags(t, where, key, v)
			case "jobs":
				tc.jobs = fixtureStrings(t, where, key, v)
				tc.checkJobs = true
			default:
				t.Fatalf("%s: unknown field %q", where, key)
			}
		}
		if tc.name == "" || tc.src == "" {
			t.Fatalf("%s: name and src are required", where)
		}
		if seen[tc.name] {
			t.Fatalf("%s: duplicate name %q", where, tc.name)
		}
		seen[tc.name] = true
		cases = append(cases, tc)
	}

	return cases
}

func fixtureString(t *testing.T, where, key string, v any) string {
	t.Helper()

	s, ok := v.(string)
	if !ok {
		t.Fatalf("%s: %s is %T, want a string (quote versions: \"16.11\")", where, key, v)
	}

	return s
}

func fixtureBool(t *testing.T, where, key string, v any) bool {
	t.Helper()

	b, ok := v.(bool)
	if !ok {
		t.Fatalf("%s: %s is %T, want a bool", where, key, v)
	}

	return b
}

func fixtureInt(t *testing.T, where, key string, v any) int {
	t.Helper()

	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case uint64:
		return int(n)
	default:
		t.Fatalf("%s: %s is %T, want an integer", where, key, v)

		return 0
	}
}

func fixtureStrings(t *testing.T, where, key string, v any) []string {
	t.Helper()

	if v == nil {
		return nil
	}
	items, ok := v.([]any)
	if !ok {
		t.Fatalf("%s: %s is %T, want a sequence", where, key, v)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, fixtureString(t, where, key, item))
	}

	return out
}

func fixtureDiags(t *testing.T, where, key string, v any) []typedDiag {
	t.Helper()

	items, ok := v.([]any)
	if !ok {
		t.Fatalf("%s: %s is %T, want a sequence", where, key, v)
	}
	out := make([]typedDiag, 0, len(items))
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("%s: %s[%d] is %T, want a mapping", where, key, i, item)
		}
		at := fmt.Sprintf("%s %s[%d]", where, key, i)

		var d typedDiag
		for field, fv := range m {
			switch field {
			case "code":
				d.Code = fixtureString(t, at, field, fv)
			case "line":
				d.Line = fixtureInt(t, at, field, fv)
			case "msg":
				d.Msg = fixtureString(t, at, field, fv)
			case "hint":
				d.Hint = fixtureString(t, at, field, fv)
			case "hint_has":
				d.HintHas = fixtureString(t, at, field, fv)
			case "hint_lacks":
				d.HintLacks = fixtureString(t, at, field, fv)
			case "candidates":
				d.Candidates = fixtureInt(t, at, field, fv)
			default:
				t.Fatalf("%s: unknown field %q", at, field)
			}
		}
		if d.Code == "" || d.Line == 0 {
			t.Fatalf("%s: code and line are required", at)
		}
		out = append(out, d)
	}

	return out
}

func compareTypedDiags(t *testing.T, kind string, got errs.List, want []typedDiag) {
	t.Helper()

	if got.Len() != len(want) {
		t.Errorf("%s: got %d, want %d:\n%s", kind, got.Len(), len(want), renderTypedDiags(got))

		return
	}

	for i, w := range want {
		g := got.Errs[i]
		seen := typedDiag{Code: g.Code, Line: g.Pos.Line}
		if w.Msg != "" {
			seen.Msg = g.Msg
		}
		if w.Hint != "" {
			seen.Hint = g.Hint
		}
		if w.HintHas != "" {
			seen.HintHas = g.Hint
			if strings.Contains(g.Hint, w.HintHas) {
				seen.HintHas = w.HintHas
			}
		}
		if w.HintLacks != "" {
			seen.HintLacks = w.HintLacks
			if strings.Contains(g.Hint, w.HintLacks) {
				seen.HintLacks = "present in " + g.Hint
			}
		}
		if w.Candidates != 0 {
			seen.Candidates = typedCandidates(g.Hint)
		}
		if diff := cmp.Diff(w, seen); diff != "" {
			t.Errorf("%s[%d] (-want +got):\n%s", kind, i, diff)
		}
		if g.Pos.File != "ci.yml" {
			t.Errorf("%s[%d] is positioned in %q, want ci.yml", kind, i, g.Pos.File)
		}
	}
}

func typedCandidates(hint string) int {
	const lead = "did you mean "

	i := strings.Index(hint, lead)
	if i < 0 {
		return 0
	}
	rest := hint[i+len(lead):]
	if end := strings.IndexByte(rest, '?'); end >= 0 {
		rest = rest[:end]
	}

	return len(strings.Split(rest, " or "))
}

func renderTypedDiags(l errs.List) string {
	var b strings.Builder
	for _, e := range l.Errs {
		fmt.Fprintf(&b, "  %s line %d: %q hint=%q\n", e.Code, e.Pos.Line, e.Msg, e.Hint)
	}

	return b.String()
}

func typedTexts(l errs.List) []string {
	var out []string
	for _, e := range l.Errs {
		out = append(out, e.Msg)
	}

	return out
}

func typedTarget(t *testing.T, version string) gitlabver.Target {
	t.Helper()

	v, err := gitlabver.Parse(version)
	if err != nil {
		t.Fatalf("gitlabver.Parse(%q): %v", version, err)
	}

	return gitlabver.Target{Version: v, Limits: gitlabver.DefaultLimits(), Source: gitlabver.SourceFlag}
}

func equal(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}

	return true
}

func TestNeedsHashAnswersAsAListOfOne(t *testing.T) {
	t.Parallel()

	entries := []string{
		"{job: build}", "{job: ghost}", "{job: build, artifacts: false}", "{foo: bar}",
		"{pipeline: zzz/up}", "{project: g/p, job: b, ref: main, artifacts: true}",
	}
	answers := func(t *testing.T, src string) []string {
		t.Helper()

		parsed, diags := resolve.Parse("ci.yml", []byte(src))
		if !diags.IsEmpty() {
			t.Fatalf("parse: %v", diags.Error())
		}
		res, diags := runTyped(t, "ci.yml", parsed.Body, typedOptions{})
		var out []string
		for _, e := range diags.Errs {
			out = append(out, e.Code+": "+e.Msg)
		}
		for _, n := range res.Pipeline.Jobs["j"].Needs {
			artifacts := n.Artifacts == nil || *n.Artifacts
			out = append(out, fmt.Sprintf("need job=%q pipeline=%q project=%q artifacts=%v", n.Job, n.Pipeline, n.Project, artifacts))
		}

		return out
	}
	for _, body := range []string{"  script: [make]\n", "  trigger: g/p\n"} {
		for _, key := range []string{"  needs: %s\n", "  rules:\n    - needs: %s\n"} {
			for _, entry := range entries {
				head := "build:\n  stage: build\n  script: [make]\nj:\n" + body
				hash := head + fmt.Sprintf(key, entry)
				list := head + fmt.Sprintf(key, "["+entry+"]")
				if diff := cmp.Diff(answers(t, list), answers(t, hash)); diff != "" {
					t.Errorf("%q (-list +hash):\n%s", hash, diff)
				}
			}
		}
	}
}
