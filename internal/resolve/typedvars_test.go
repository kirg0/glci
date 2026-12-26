package resolve_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
)

const varsCasesDir = "../../testdata/typed/vars"

type varsDivergence struct {
	glciSays []string
	tail     int
	why      string
}

var varsTypedDivergences = map[string]varsDivergence{}

// Ratchet: changes with varsTypedDivergences in one diff; growth moves the border
const knownVarsTypedDivergences = 0

type varsSimDecl struct {
	level vars.Level
	name  string
	value string
	raw   bool
}

var varsSimulatedDecls = map[string][]varsSimDecl{
	"01_cycle_two":              {{vars.LevelJob, "A", "$B", false}, {vars.LevelJob, "B", "$A", false}},
	"02_cycle_three":            {{vars.LevelJob, "A", "$B", false}, {vars.LevelJob, "B", "$C", false}, {vars.LevelJob, "C", "$A", false}},
	"03_cycles_two_independent": {{vars.LevelJob, "A", "$B", false}, {vars.LevelJob, "B", "$A", false}, {vars.LevelJob, "C", "$D", false}, {vars.LevelJob, "D", "$C", false}},
	"04_self_reference":         {{vars.LevelJob, "A", "$A", false}},
	"05_self_reference_global_and_job": {
		{vars.LevelGlobal, "A", "$A", false}, {vars.LevelJob, "A", "$A", false},
	},
	"06_project_variable_cycle_with_job": {{vars.LevelSecret, "P", "$J", false}, {vars.LevelJob, "J", "$P", false}},
	"07_project_variable_raw_with_job":   {{vars.LevelSecret, "P", "$J", true}, {vars.LevelJob, "J", "$P", false}},
	"19_self_reference_project_and_job":  {{vars.LevelSecret, "A", "$A", false}, {vars.LevelJob, "A", "$A", false}},
	"08_undefined_in_script_and_variables": {
		{vars.LevelJob, "V", "$NOPE", false},
	},
}

var varsSimulatedDiffers = []string{
	"01_cycle_two", "02_cycle_three", "03_cycles_two_independent",
	"06_project_variable_cycle_with_job", "17_workflow_compare_to_invalid_ref",
	"19_self_reference_project_and_job",
	"20_cycle_three_reverse", "21_cycle_entered_from_outside", "22_cycle_root_and_job", "23_cycle_job_and_root",
	"24_cycle_two_references", "26_cycle_declared_backwards", "27_cycle_key_in_root_and_job",
}

func varsCycleTexts(t *testing.T, decls []varsSimDecl) []string {
	t.Helper()

	store := vars.NewStore()
	for _, d := range decls {
		store.Set(vars.Var{Name: d.name, Value: d.value, Raw: d.raw, Level: d.level})
	}
	_, diags := store.Expanded(vars.Options{})

	return diagMessages(diags)
}

func serverCycleTexts(errors []string) []string {
	var out []string
	for _, e := range errors {
		_, text, _ := strings.Cut(e, ": ")
		out = append(out, text)
	}

	return out
}

func varsIncludeVariables(t *testing.T, name string) resolve.IncludeVariables {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(varsCasesDir), name, "project-variables.json"))
	if errors.Is(err, os.ErrNotExist) {
		return resolve.IncludeVariables{}
	}
	if err != nil {
		t.Fatal(err)
	}
	var project []varsProjectVariable
	if err := json.Unmarshal(raw, &project); err != nil {
		t.Fatalf("%s/project-variables.json: %v", name, err)
	}
	var defs []vars.Var
	for _, v := range project {
		defs = append(defs, vars.Var{Name: v.Key, Value: v.Value, Masked: v.Masked, Raw: v.Raw, Level: vars.LevelSecret})
	}
	coll := vars.NewCollection(defs)

	return resolve.IncludeVariables{Collection: func() vars.Collection { return coll }}
}

func TestVarsAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, varsCasesDir)
	if len(varsTypedDivergences) != knownVarsTypedDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff", len(varsTypedDivergences), knownVarsTypedDivergences)
	}
	for name, div := range varsTypedDivergences {
		base, _, _ := strings.Cut(name, "/")
		if !slices.ContainsFunc(cases, func(tc lintCase) bool { return tc.name == base }) {
			t.Errorf("divergence listed for %q, which is not a case of %s", name, varsCasesDir)
		}
		if div.tail == 0 || div.why == "" {
			t.Errorf("divergence %q carries no tail or no reason", name)
		}
	}
	applicable := 0
	for _, tc := range cases {
		if tc.oracle.Pending == "" && signedByOracleInstance(t, tc) {
			applicable++
		}
	}
	t.Logf("%d/%d variables cases applicable on oracle instance %s, %d known divergence(s)",
		applicable, len(cases), gitlabver.OracleInstance(), len(varsTypedDivergences))

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.oracle.Pending != "" {
				t.Skip(tc.oracle.Pending)
			}
			if !signedByOracleInstance(t, tc) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable",
					tc.oracle.Signature.Instance.Version, gitlabver.OracleInstance())
			}

			st, _ := resolveThroughTypedWith(t, tc.input, resolve.TypedPhaseOptions{}, varsIncludeVariables(t, tc.name))
			got := diagMessages(st.Diag)
			want := distinctTexts(tc.oracle.Response.Errors)

			div, diverges := varsTypedDivergences[tc.name]
			switch {
			case diverges:
				if diff := cmp.Diff(div.glciSays, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("glci no longer says what the divergence of tail %d pins (-pinned +glci):\n%s", div.tail, diff)
				}
				if slices.Equal(want, got) {
					t.Errorf("glci says what the server says: drop the divergence of tail %d and close it (%s)", div.tail, div.why)
				}
			default:
				if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("errors (-oracle +glci):\n%s", diff)
				}
				if empty := st.Diag.IsEmpty(); empty != tc.oracle.Response.Valid {
					t.Errorf("no errors = %v, oracle valid = %v", empty, tc.oracle.Response.Valid)
				}
			}
			if diff := cmp.Diff(tc.oracle.Response.Warnings, oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}
		})
	}
}

func TestVarsSimulatedAnswers(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, varsCasesDir)
	simulatedDivergences := 0
	for name := range varsTypedDivergences {
		if strings.HasSuffix(name, "/simulated") {
			simulatedDivergences++
		}
	}
	t.Logf("%d/%d cases answer differently in simulated mode, %d simulated divergence(s) of glci",
		len(varsSimulatedDiffers), len(cases), simulatedDivergences)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.oracle.Pending != "" {
				t.Skip(tc.oracle.Pending)
			}
			if !signedByOracleInstance(t, tc) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable",
					tc.oracle.Signature.Instance.Version, gitlabver.OracleInstance())
			}
			sim := loadVarsSimulated(t, tc.name)
			if sim.Signature.Instance.Version != tc.oracle.Signature.Instance.Version {
				t.Fatalf("simulated answer taken on %s, static on %s", sim.Signature.Instance.Version, tc.oracle.Signature.Instance.Version)
			}
			if len(sim.Response.Warnings) != 0 || len(tc.oracle.Response.Warnings) != 0 {
				t.Errorf("warnings: static %q, simulated %q; no case of this group draws one", tc.oracle.Response.Warnings, sim.Response.Warnings)
			}

			differs := slices.Contains(varsSimulatedDiffers, tc.name)
			if !differs {
				if sim.Response.Valid != tc.oracle.Response.Valid || !slices.Equal(sim.Response.Errors, tc.oracle.Response.Errors) {
					t.Errorf("simulated says valid %v %q, static valid %v %q: the case is not in varsSimulatedDiffers",
						sim.Response.Valid, sim.Response.Errors, tc.oracle.Response.Valid, tc.oracle.Response.Errors)
				}
			} else if !tc.oracle.Response.Valid || sim.Response.Valid {
				t.Errorf("the case is listed as valid statically and refused in simulated mode: static valid %v, simulated valid %v",
					tc.oracle.Response.Valid, sim.Response.Valid)
			}

			decls, declared := varsSimulatedDecls[tc.name]
			if !declared {
				return
			}
			got := varsCycleTexts(t, decls)
			want := serverCycleTexts(sim.Response.Errors)
			div, diverges := varsTypedDivergences[tc.name+"/simulated"]
			if !diverges {
				if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("simulated errors (-oracle +glci):\n%s", diff)
				}

				return
			}
			if diff := cmp.Diff(div.glciSays, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("glci no longer says what the divergence of tail %d pins (-pinned +glci):\n%s", div.tail, diff)
			}
			if slices.Equal(want, got) {
				t.Errorf("glci says what the server says: drop the divergence of tail %d and close it (%s)", div.tail, div.why)
			}
		})
	}
}

func TestVarsCycleTextsOfTheServer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		want []string
	}{
		{"01_cycle_two", []string{`a: circular variable reference detected: ["A", "B"]`}},
		{"02_cycle_three", []string{`a: circular variable reference detected: ["A", "B", "C"]`}},
		{"03_cycles_two_independent", []string{`a: circular variable reference detected: ["A", "B"], ["C", "D"]`}},
		{"06_project_variable_cycle_with_job", []string{`a: circular variable reference detected: ["J", "P"]`}},
		{"20_cycle_three_reverse", []string{`a: circular variable reference detected: ["A", "C", "B"]`}},
		{"21_cycle_entered_from_outside", []string{`a: circular variable reference detected: ["C", "A", "B"]`}},
		{"22_cycle_root_and_job", []string{`a: circular variable reference detected: ["A", "B"]`}},
		{"23_cycle_job_and_root", []string{`a: circular variable reference detected: ["B", "A"]`}},
		{"24_cycle_two_references", []string{`a: circular variable reference detected: ["A", "C", "B"]`}},
		{"25_cycle_root_job_and_rule", nil},
		{"26_cycle_declared_backwards", []string{`a: circular variable reference detected: ["B", "A"]`}},
		{"27_cycle_key_in_root_and_job", []string{`a: circular variable reference detected: ["A", "B"]`}},
		{"28_cycle_job_and_rule", nil},
	}
	for _, tt := range tests {
		sim := loadVarsSimulated(t, tt.name)
		if sim.Signature.Instance.Version != gitlabver.OracleInstance().String() {
			t.Skipf("answer taken on %s, the oracle instance is %s", sim.Signature.Instance.Version, gitlabver.OracleInstance())
		}
		if diff := cmp.Diff(tt.want, sim.Response.Errors, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%s simulated errors (-want +golden):\n%s", tt.name, diff)
		}
		if diff := cmp.Diff(sim.Response.Errors, jobCycleTexts(t, tt.name), cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%s (-oracle +glci):\n%s", tt.name, diff)
		}
	}
}

func jobCycleTexts(t *testing.T, name string) []string {
	t.Helper()

	st, _ := resolveThroughTyped(t, readLintInput(t, varsCasesDir, name), resolve.TypedPhaseOptions{})
	if !st.Diag.IsEmpty() {
		t.Fatalf("%s: phases 1 to 8 = %v, want no errors", name, diagMessages(st.Diag))
	}
	seedInstances(t, st)
	project := varsIncludeVariables(t, name).Collection

	return diagMessages(runPhase(t, resolve.NewJobRulesPhase(resolve.JobRulesOptions{Variables: project}), st))
}

type varsProjectVariable struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Masked bool   `json:"masked"`
	Raw    bool   `json:"raw"`
}

func TestVarsProjectVariablesAreTheInputsTheCasesNeed(t *testing.T) {
	t.Parallel()

	want := map[string][]varsProjectVariable{
		"06_project_variable_cycle_with_job": {{Key: "P", Value: "$J"}},
		"07_project_variable_raw_with_job":   {{Key: "P", Value: "$J", Raw: true}},
		"09_inputs_expand_vars_masked":       {{Key: "SECRET", Value: "abcd1234efgh5678", Masked: true}},
		"19_self_reference_project_and_job":  {{Key: "A", Value: "$A"}},
	}
	entries, err := os.ReadDir(filepath.FromSlash(varsCasesDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range entries {
		raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(varsCasesDir), d.Name(), "project-variables.json"))
		wanted, expected := want[d.Name()]
		switch {
		case err != nil && expected:
			t.Errorf("%s: %v", d.Name(), err)
		case err == nil && !expected:
			t.Errorf("%s carries project-variables.json and the test lists no project variable for it", d.Name())
		case err == nil:
			var got []varsProjectVariable
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("%s/project-variables.json: %v", d.Name(), err)
			}
			if diff := cmp.Diff(wanted, got); diff != "" {
				t.Errorf("%s project variables (-want +got):\n%s", d.Name(), diff)
			}
		}
	}
}

func TestVarsHashIntoStringKeepsTheInspectForm(t *testing.T) {
	t.Parallel()

	tc := loadLintCaseNamed(t, varsCasesDir, "12_inputs_hash_into_string")
	if !signedByOracleInstance(t, tc) {
		t.Skipf("answer taken on %s, the oracle instance is %s: not applicable",
			tc.oracle.Signature.Instance.Version, gitlabver.OracleInstance())
	}
	if !strings.Contains(tc.oracle.Response.MergedYAML, `echo {"k"=>1}`) {
		t.Fatalf("the golden no longer holds the Hash#inspect form: %q", tc.oracle.Response.MergedYAML)
	}
	_, merged := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{})
	wantCmds := commandsOf(t, "oracle merged_yaml", []byte(tc.oracle.Response.MergedYAML))
	gotCmds := commandsOf(t, "snapshot", merged)
	if diff := cmp.Diff(wantCmds, gotCmds); diff != "" {
		t.Errorf("command values (-merged_yaml +snapshot):\n%s", diff)
	}
}

func loadLintCaseNamed(t *testing.T, dir, name string) lintCase {
	t.Helper()

	for _, tc := range loadLintCases(t, dir) {
		if tc.name == name {
			return tc
		}
	}
	t.Fatalf("%s has no case %s", dir, name)

	return lintCase{}
}

type varsSimulatedAnswer struct {
	Signature struct {
		Case     string `json:"case"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	Request struct {
		DryRun      bool `json:"dry_run"`
		IncludeJobs bool `json:"include_jobs"`
	} `json:"request"`
	Response struct {
		Valid    bool     `json:"valid"`
		Errors   []string `json:"errors"`
		Warnings []string `json:"warnings"`
		Jobs     []struct {
			Name string `json:"name"`
		} `json:"jobs"`
	} `json:"response"`
}

func loadVarsSimulated(t *testing.T, name string) varsSimulatedAnswer {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(varsCasesDir), name, "oracle-simulated.json"))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var sim varsSimulatedAnswer
	if err := json.Unmarshal(raw, &sim); err != nil {
		t.Fatalf("%s/oracle-simulated.json: %v", name, err)
	}
	if sim.Signature.Case != name || !sim.Request.DryRun {
		t.Fatalf("%s/oracle-simulated.json is signed for case %q, dry_run %v", name, sim.Signature.Case, sim.Request.DryRun)
	}

	return sim
}

func TestVarsMatrixValueIsNotExpandedInTheJobName(t *testing.T) {
	t.Parallel()

	sim := loadVarsSimulated(t, "16_parallel_matrix_variable")
	if sim.Signature.Instance.Version != gitlabver.OracleInstance().String() {
		t.Skipf("answer taken on %s, the oracle instance is %s", sim.Signature.Instance.Version, gitlabver.OracleInstance())
	}
	if !sim.Request.IncludeJobs {
		t.Fatal("the simulated answer of case 16 was taken without include_jobs: it holds no job names")
	}
	var names []string
	for _, j := range sim.Response.Jobs {
		names = append(names, j.Name)
	}
	if diff := cmp.Diff([]string{"a: [$X]"}, names); diff != "" {
		t.Errorf("job names of the simulated answer (-want +golden):\n%s", diff)
	}
}
