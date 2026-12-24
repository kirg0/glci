package vars_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/vars"
)

func valuesOf(c vars.Collection) map[string]string {
	out := map[string]string{}
	for _, v := range c.Vars() {
		out[v.Name] = v.Value
	}

	return out
}

func TestRunnerVariables(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		defs []vars.Var
		want map[string]string
	}{
		{
			name: "a reference to a name declared later",
			why:  "GitLab sorts the variables by their references, so the order of declaration does not matter",
			defs: []vars.Var{{Name: "ZZZ_URL", Value: "u:$ZZZ_PASS"}, {Name: "ZZZ_PASS", Value: "secret"}},
			want: map[string]string{"ZZZ_URL": "u:secret", "ZZZ_PASS": "secret"},
		},
		{
			name: "a chain declared against its references",
			why:  "C refers to B and B to A, declared in the reverse order",
			defs: []vars.Var{{Name: "C", Value: "$B"}, {Name: "B", Value: "$A"}, {Name: "A", Value: "hello"}},
			want: map[string]string{"A": "hello", "B": "hello", "C": "hello"},
		},
		{
			name: "a raw variable is not expanded when it is referred to",
			why:  "expand_raw_refs is false: the reference to B keeps the raw text of B",
			defs: []vars.Var{{Name: "A", Value: "x$B"}, {Name: "B", Value: "p$q", Raw: true}},
			want: map[string]string{"A": "x$B", "B": "p$q"},
		},
		{
			name: "an undefined reference stays",
			why:  "keep_undefined is true",
			defs: []vars.Var{{Name: "A", Value: "a$ZZZ_X"}},
			want: map[string]string{"A": "a$ZZZ_X"},
		},
		{
			name: "a doubled dollar stays",
			why:  "the folding of $$ belongs to the runner step, not to this one",
			defs: []vars.Var{{Name: "A", Value: "a$$ZZZ_X"}},
			want: map[string]string{"A": "a$$ZZZ_X"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, list := vars.NewCollection(tc.defs).RunnerVariables()
			if !list.IsEmpty() {
				t.Errorf("why: %s\ndiagnostics: %v", tc.why, list)
			}
			if diff := cmp.Diff(tc.want, valuesOf(got)); diff != "" {
				t.Errorf("why: %s\nvalues (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(varNames(tc.defs), varNames(got.Vars())); diff != "" {
				t.Errorf("why: %s\norder of the collection (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunnerVariablesOnACycleKeepsTheCollection(t *testing.T) {
	t.Parallel()

	defs := []vars.Var{
		{Name: "A", Value: "$B"},
		{Name: "B", Value: "$A"},
		{Name: "ZZZ_PLAIN", Value: "$ZZZ_LEAF"},
		{Name: "ZZZ_LEAF", Value: "leaf"},
	}
	got, list := vars.NewCollection(defs).RunnerVariables()

	if n := len(list.Errs); n != 1 {
		t.Fatalf("%d diagnostics, want one: %v", n, list)
	}
	if want := "circular variable reference detected: [\"A\", \"B\"]"; list.Errs[0].Msg != want {
		t.Errorf("message = %q, want %q", list.Errs[0].Msg, want)
	}
	want := map[string]string{"A": "$B", "B": "$A", "ZZZ_PLAIN": "$ZZZ_LEAF", "ZZZ_LEAF": "leaf"}
	if diff := cmp.Diff(want, valuesOf(got)); diff != "" {
		t.Errorf("a cycle leaves the whole collection as it was, not only the cycle (-want +got):\n%s", diff)
	}
}

func TestRunnerPass(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		why  string
		defs []vars.Var
		want map[string]string
	}{
		{
			name: "the result of a substitution is not scanned again",
			why:  "the runner substitutes once: a raw value with a reference reaches A as text",
			defs: []vars.Var{{Name: "A", Value: "x$B"}, {Name: "B", Value: "p$q", Raw: true}},
			want: map[string]string{"A": "xp$q", "B": "p$q"},
		},
		{
			name: "a reference to a name declared later resolves",
			why:  "the runner sees the whole set, not the part declared above",
			defs: []vars.Var{{Name: "A", Value: "$B"}, {Name: "B", Value: "v"}},
			want: map[string]string{"A": "v", "B": "v"},
		},
		{
			name: "a doubled dollar folds",
			why:  "SPEC §11.2: the runner reads $$ as one $",
			defs: []vars.Var{{Name: "A", Value: "a$$b"}},
			want: map[string]string{"A": "a$b"},
		},
		{
			name: "an undefined reference is empty",
			why:  "the runner has no variable of that name",
			defs: []vars.Var{{Name: "A", Value: "[$ZZZ_NONE]"}},
			want: map[string]string{"A": "[]"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			out := vars.RunnerPass(tc.defs, nil)
			got := map[string]string{}
			for _, v := range out {
				got[v.Name] = v.Value
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("why: %s\nvalues (-want +got):\n%s", tc.why, diff)
			}
			if diff := cmp.Diff(varNames(tc.defs), varNames(out)); diff != "" {
				t.Errorf("why: %s\norder (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestRunnerVariablesLeavesAFileReference(t *testing.T) {
	t.Parallel()

	defs := []vars.Var{
		{Name: "ZZZ_X", Value: "a$ZZZ_F"},
		{Name: "ZZZ_Y", Value: "${ZZZ_F}b"},
		{Name: "ZZZ_F", Value: "zzz-file-content", File: true},
	}
	got, list := vars.NewCollection(defs).RunnerVariables()
	if !list.IsEmpty() {
		t.Errorf("diagnostics: %v", list)
	}
	want := map[string]string{"ZZZ_X": "a$ZZZ_F", "ZZZ_Y": "${ZZZ_F}b", "ZZZ_F": "zzz-file-content"}
	if diff := cmp.Diff(want, valuesOf(got)); diff != "" {
		t.Errorf("a reference to a file variable stays as written, the file variable itself is untouched (-want +got):\n%s", diff)
	}
}

func TestRunnerVariablesFindsACycleThroughAFileVariable(t *testing.T) {
	t.Parallel()

	defs := []vars.Var{
		{Name: "ZZZ_A", Value: "$ZZZ_F"},
		{Name: "ZZZ_F", Value: "$ZZZ_A", File: true},
	}
	got, list := vars.NewCollection(defs).RunnerVariables()

	if n := len(list.Errs); n != 1 {
		t.Fatalf("%d diagnostics, want one: %v", n, list)
	}
	msg := list.Errs[0].Msg
	if !strings.HasPrefix(msg, "circular variable reference detected: [") || !strings.Contains(msg, `"ZZZ_A"`) || !strings.Contains(msg, `"ZZZ_F"`) {
		t.Errorf("message = %q, want a cycle naming ZZZ_A and ZZZ_F", msg)
	}
	want := map[string]string{"ZZZ_A": "$ZZZ_F", "ZZZ_F": "$ZZZ_A"}
	if diff := cmp.Diff(want, valuesOf(got)); diff != "" {
		t.Errorf("a cycle leaves the collection as it was (-want +got):\n%s", diff)
	}
}

func TestRunnerPassGivesAFileReferenceItsPath(t *testing.T) {
	t.Parallel()

	const dir = "/builds/zzz/proj.tmp/"
	fileRef := func(name string) string { return dir + name }
	file := vars.Var{Name: "ZZZ_F", Value: "zzz-file-content", File: true}
	tests := []struct {
		name string
		why  string
		defs []vars.Var
		want map[string]string
	}{
		{
			name: "a reference gets the path",
			why:  "the runner writes the file variable to a file and expands the name to its path",
			defs: []vars.Var{{Name: "ZZZ_X", Value: "a$ZZZ_F"}, {Name: "ZZZ_Y", Value: "${ZZZ_F}b"}, file},
			want: map[string]string{"ZZZ_X": "a" + dir + "ZZZ_F", "ZZZ_Y": dir + "ZZZ_Fb", "ZZZ_F": "zzz-file-content"},
		},
		{
			name: "a raw variable keeps the reference",
			why:  "a raw value is not substituted",
			defs: []vars.Var{{Name: "ZZZ_X", Value: "a$ZZZ_F", Raw: true}, file},
			want: map[string]string{"ZZZ_X": "a$ZZZ_F", "ZZZ_F": "zzz-file-content"},
		},
		{
			name: "a doubled dollar folds before the name",
			why:  "$$ZZZ_F is the text $ZZZ_F, not a reference",
			defs: []vars.Var{{Name: "ZZZ_X", Value: "$$ZZZ_F"}, file},
			want: map[string]string{"ZZZ_X": "$ZZZ_F", "ZZZ_F": "zzz-file-content"},
		},
		{
			name: "a later plain variable of the name wins",
			why:  "the last of a name wins: the plain value, not the path",
			defs: []vars.Var{file, {Name: "ZZZ_X", Value: "[$ZZZ_F]"}, {Name: "ZZZ_F", Value: "zzz-plain"}},
			want: map[string]string{"ZZZ_X": "[zzz-plain]", "ZZZ_F": "zzz-plain"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := map[string]string{}
			for _, v := range vars.RunnerPass(tc.defs, fileRef) {
				got[v.Name] = v.Value
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("why: %s\nvalues (-want +got):\n%s", tc.why, diff)
			}
		})
	}
}

func TestExpandAllCycleMessageNamesTheMembers(t *testing.T) {
	t.Parallel()

	_, list := vars.NewCollection([]vars.Var{{Name: "A", Value: "$B"}, {Name: "B", Value: "$A"}}).ExpandAll(vars.Options{})
	if len(list.Errs) != 1 {
		t.Fatalf("%d diagnostics, want one: %v", len(list.Errs), list)
	}
	if want := "circular variable reference detected: [\"A\", \"B\"]"; list.Errs[0].Msg != want {
		t.Errorf("message = %q, want %q", list.Errs[0].Msg, want)
	}
	if strings.Contains(list.Errs[0].Msg, "->") {
		t.Errorf("message %q still draws the cycle with an arrow", list.Errs[0].Msg)
	}
}

func TestPipelineFlagOverridesTheEnvironment(t *testing.T) {
	t.Parallel()

	environ := env(map[string]string{
		"GITLAB_CI":       "true",
		"CI_PIPELINE_ID":  "77",
		"CI_PIPELINE_IID": "7",
		"CI_PIPELINE_URL": "https://gitlab.example.com/g/p/-/pipelines/77",
		"CI_PROJECT_URL":  "https://gitlab.example.com/g/p",
	})
	tests := []struct {
		name                       string
		flag                       int
		wantID, wantIID, wantURLAt string
		wantSource                 vars.Source
	}{
		{"flag set", 5, "5", "5", "/-/pipelines/5", vars.SourceFlag},
		{"no flag", 0, "77", "7", "/-/pipelines/77", vars.SourceEnv},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, _ := vars.Synthesize(vars.Facts{Env: environ, PipelineFlag: tc.flag, Job: &vars.Job{ID: 1, Name: "zzz", Stage: "test"}, Now: fixedNow}, vars.MomentJob)
			id, _ := res.Lookup("CI_PIPELINE_ID")
			iid, _ := res.Lookup("CI_PIPELINE_IID")
			url, _ := res.Lookup("CI_PIPELINE_URL")
			if id.Value != tc.wantID || iid.Value != tc.wantIID {
				t.Errorf("CI_PIPELINE_ID = %q, CI_PIPELINE_IID = %q, want %q and %q", id.Value, iid.Value, tc.wantID, tc.wantIID)
			}
			if !strings.HasSuffix(url.Value, tc.wantURLAt) {
				t.Errorf("CI_PIPELINE_URL = %q, want it to end with %q", url.Value, tc.wantURLAt)
			}
			if id.Source != tc.wantSource || iid.Source != tc.wantSource {
				t.Errorf("sources = %v and %v, want %v", id.Source, iid.Source, tc.wantSource)
			}
		})
	}
}

func TestMaskInMasksATokenByItsName(t *testing.T) {
	t.Parallel()

	secret := vars.Var{Name: "CI_JOB_TOKEN", Value: "tok123", Masked: false}
	if got := vars.MaskIn("a tok123 b", []vars.Var{secret}); got != "a [MASKED] b" {
		t.Errorf("MaskIn = %q, want %q: the name of a credential decides, not the flag", got, "a [MASKED] b")
	}
	control := vars.Var{Name: "ZZZ_PLAIN", Value: "tok123", Masked: false}
	if got := vars.MaskIn("a tok123 b", []vars.Var{control}); got != "a tok123 b" {
		t.Errorf("MaskIn = %q, want the text untouched for a variable that is neither flagged nor a credential by name", got)
	}
}
