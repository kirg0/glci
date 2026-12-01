package resolve_test

import (
	"context"
	"html"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/provenance"
	"github.com/kiril/glci/internal/report"
	"github.com/kiril/glci/internal/resolve"
)

const varnameCasesDir = "../../testdata/typed/varname"

var varnameCodes = []struct {
	pattern *regexp.Regexp
	code    string
}{
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):(?:rules:rule:|services:service:)?variables:.+ key must be an alphanumeric string$`), "cfg.varname"},
	{regexp.MustCompile(`^(?P<job>workflow):rules:rule:variables:.+ key must be an alphanumeric string$`), "cfg.varname"},
	{regexp.MustCompile(`^(?P<job>variables):.+ key must be an alphanumeric string$`), "cfg.varname"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):(?:rules:rule:|services:service:)?variables:.+ config uses invalid data keys: .+$`), "cfg.schema"},
	{regexp.MustCompile(`^(?P<job>variables):.+ config uses invalid data keys: .+$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+) when should be one of: .+$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs (?P<job>false|true) config should implement the script:, run:, or trigger: keyword$`), "cfg.script"},
	{disallowedClass, "cfg.yaml"},
}

func varnameCodeOf(text string) (code, job string) {
	for _, c := range varnameCodes {
		if m := c.pattern.FindStringSubmatch(text); m != nil {
			if i := c.pattern.SubexpIndex("job"); i >= 0 {
				return c.code, m[i]
			}

			return c.code, ""
		}
	}

	return "", ""
}

var varnameDivergences = map[string]jobnameDivergence{}

type varnameParseDivergence struct {
	server []string
	glci   []string
	tail   int
	why    string
}

const tailCollectionKeyAtParse = 213

var varnameParseDivergences = map[string]varnameParseDivergence{
	"13_root_complex_key": {
		server: []string{"variables:a:b key must be an alphanumeric string"},
		glci:   []string{"YAML syntax error: found an invalid key for this map"},
		tail:   tailCollectionKeyAtParse,
		why: "a sequence as a mapping key is valid YAML and Psych reads it; glci's parser refuses it as a syntax error, " +
			"so the run stops at phase 1 and phase 8 never asks the key",
	},
	"25_root_mapping_key": {
		server: []string{`variables:{"a"=>"b"} key must be an alphanumeric string`},
		glci:   []string{"YAML syntax error: found an invalid key for this map"},
		tail:   tailCollectionKeyAtParse,
		why: "a mapping as a mapping key is valid YAML and Psych reads it; glci's parser refuses it as a syntax error, " +
			"so the run stops at phase 1 and phase 8 never asks the key",
	},
}

// Ratchet: changes with either divergence map in one diff; growth moves the border
const knownVarnameDivergences = 2

func TestVarnameAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, varnameCasesDir)
	divergences := len(varnameDivergences) + len(varnameParseDivergences)
	if divergences != knownVarnameDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			divergences, knownVarnameDivergences)
	}
	listed := slices.Concat(slices.Collect(maps.Keys(varnameDivergences)), slices.Collect(maps.Keys(varnameParseDivergences)))
	if len(listed) != len(keySet(listed)) {
		t.Errorf("a case is listed twice among %q: one answer, one entry", listed)
	}
	for _, name := range listed {
		if !slices.ContainsFunc(cases, func(tc lintCase) bool { return tc.name == name }) {
			t.Errorf("%q is listed, and it is not a case of %s", name, varnameCasesDir)
		}
	}
	applicable := 0
	for _, tc := range cases {
		if tc.oracle.Pending == "" && signedByOracleInstance(t, tc) {
			applicable++
		}
	}
	t.Logf("%d/%d varname cases applicable on oracle instance %s, %d known divergence(s) (%d of them at phase 1), 0 at the seam",
		applicable, len(cases), gitlabver.OracleInstance(), divergences, len(varnameParseDivergences))

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.oracle.Pending != "" {
				t.Skip(tc.oracle.Pending)
			}
			if !signedByOracleInstance(t, tc) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable (ADR-0082)",
					tc.oracle.Signature.Instance.Version, gitlabver.OracleInstance())
			}

			if pd, ok := varnameParseDivergences[tc.name]; ok {
				if diff := cmp.Diff(pd.server, tc.oracle.Response.Errors, cmpopts.EquateEmpty()); diff != "" {
					t.Fatalf("the answer no longer holds the text listed (-listed +answer):\n%s\nthe entry is stale (%s)", diff, pd.why)
				}
				st := resolveAsFarAsItGoes(t, tc.input, resolve.TypedPhaseOptions{})
				if st.Typed != nil {
					t.Errorf("glci now reaches phase 8: the divergence at phase 1 is gone, drop it (tail %d)", pd.tail)
				}
				if diff := cmp.Diff(pd.glci, diagMessages(st.Diag), cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("errors (-listed +glci):\n%s\nthe entry is stale (%s)", diff, pd.why)
				}
				for i, e := range st.Diag.Errs {
					if e.Code != "cfg.yaml" {
						t.Errorf("errors[%d] %q has code %q, want cfg.yaml - the listed refusal is the parser's", i, e.Msg, e.Code)
					}
				}

				return
			}

			st := resolveAsFarAsItGoes(t, tc.input, resolve.TypedPhaseOptions{})
			var seam []byte
			if st.Typed != nil {
				st, seam = resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{})
			}

			div, diverges := varnameDivergences[tc.name]
			want := distinctTexts(tc.oracle.Response.Errors)
			for _, s := range div.serverOnly {
				i := slices.Index(want, s)
				if i < 0 {
					t.Fatalf("divergence lists %q as the server's, which the answer no longer holds: drop it (%s)", s, div.why)
				}
				want = slices.Delete(want, i, i+1)
			}
			for _, s := range want {
				if code, _ := varnameCodeOf(s); code == "" {
					t.Fatalf("the answer holds %q, a sentence varnameCodes does not map to an ID", s)
				}
			}

			got := diagMessages(st.Diag)
			for _, s := range div.glciOnly {
				i := slices.Index(got, s)
				if i < 0 {
					t.Errorf("divergence lists %q as glci's, and glci no longer says it: drop it and close tail %d", s, div.tail)

					continue
				}
				got = slices.Delete(got, i, i+1)
			}

			if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors (-oracle +glci):\n%s", diff)
			}
			if !diverges {
				if empty := st.Diag.IsEmpty(); empty != tc.oracle.Response.Valid {
					t.Errorf("no errors = %v, oracle valid = %v", empty, tc.oracle.Response.Valid)
				}
			}
			for i, e := range st.Diag.Errs {
				code, job := varnameCodeOf(e.Msg)
				if code == "" {
					if e.Code == "cfg.varname" {
						t.Errorf("errors[%d] %q is cfg.varname and no sentence of varnameCodes", i, e.Msg)
					}

					continue
				}
				if e.Code != code {
					t.Errorf("errors[%d] %q has code %q, want %q (SPEC §5.4)", i, e.Msg, e.Code, code)
				}
				if spec, ok := check.Find(check.ID(e.Code)); !ok || spec.Severity != check.SeverityBlock || !spec.Implemented {
					t.Errorf("errors[%d] %q: %s is not an implemented Block check of the catalog (SPEC §5.4)", i, e.Msg, e.Code)
				}
				if job == "" {
					if line, col := firstDateLiteral(tc.input); e.Pos.File != rootFile || e.Pos.Line != line || e.Pos.Col != col {
						t.Errorf("errors[%d] %q is positioned at %q, want %s:%d:%d - the scalar refused",
							i, e.Msg, e.Pos.String(), rootFile, line, col)
					}

					continue
				}
				if !positionedInSpelling(tc.input, job, e.Pos.Line) || e.Pos.File != rootFile {
					t.Errorf("errors[%d] %q is positioned at %q, want %s within the key %q",
						i, e.Msg, e.Pos.String(), rootFile, job)
				}
			}
			if seam == nil {
				if tc.oracle.Response.Valid {
					t.Errorf("glci stops before the parity seam on an answer the server accepts")
				}
			} else if tc.oracle.Response.MergedYAML != "" {
				want, got := canonOf(t, "merged_yaml", []byte(tc.oracle.Response.MergedYAML)), canonOf(t, "seam", seam)
				if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("the tree at the parity seam (-merged_yaml +glci):\n%s", diff)
				}
			}
			if diff := cmp.Diff(tc.oracle.Response.Warnings, serverWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}
			if diverges && len(div.serverOnly)+len(div.glciOnly) == 0 {
				t.Errorf("divergence of %q lists no text: drop it", tc.name)
			}

			if seam == nil {
				return
			}
			lax, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{AllowUnknownKeys: true})
			if diff := cmp.Diff(varnameErrors(st.Diag.Errs), varnameErrors(lax.Diag.Errs), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("cfg.varname errors with --allow-unknown-keys (-strict +lax):\n%s\nthe flag lowers an unknown key only (SPEC §9.8)", diff)
			}
		})
	}
}

func keySet(l []string) map[string]bool {
	out := make(map[string]bool, len(l))
	for _, s := range l {
		out[s] = true
	}

	return out
}

func resolveAsFarAsItGoes(t *testing.T, src []byte, opts resolve.TypedPhaseOptions) *resolve.State {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{
		File:   rootFile,
		Source: src,
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	phases := realPhases()
	phases[len(phases)-1] = resolve.NewTypedPhase(opts)
	mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

	return st
}

// Psych's booleans; y and n are not among them (case 12)
var psychBooleans = map[string][]string{
	"true":  {"true", "True", "TRUE", "yes", "Yes", "YES", "on", "On", "ON"},
	"false": {"false", "False", "FALSE", "no", "No", "NO", "off", "Off", "OFF"},
}

func positionedInSpelling(src []byte, name string, line int) bool {
	spellings, isBool := psychBooleans[name]
	if !isBool {
		return positionedIn(src, name, line)
	}

	return slices.ContainsFunc(spellings, func(s string) bool { return positionedIn(src, s, line) })
}

func canonOf(t *testing.T, name string, src []byte) []string {
	t.Helper()

	lines, list := report.Canon(name, src)
	if !list.IsEmpty() {
		t.Fatalf("%s has no canonical form: %v", name, list.Errs)
	}

	return lines
}

func varnameErrors(l []errs.Error) []string {
	var out []string
	for _, e := range l {
		if e.Code == "cfg.varname" {
			out = append(out, e.Msg)
		}
	}

	return out
}

func TestVarnameNotAskedOfATemplate(t *testing.T) {
	t.Parallel()

	for _, tc := range loadLintCases(t, varnameCasesDir) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			opts := resolve.TypedPhaseOptions{AsTemplate: true}
			st := resolveAsFarAsItGoes(t, tc.input, opts)
			if st.Typed != nil {
				st, _ = resolveThroughTyped(t, tc.input, opts)
			}
			for _, e := range st.Diag.Errs {
				if e.Code == "cfg.varname" {
					t.Errorf("under --as-template: %q under cfg.varname, want none", e.Msg)
				}
			}
			for _, e := range st.Warnings.Errs {
				if e.Code == "cfg.varname" {
					t.Errorf("under --as-template: warning %q under cfg.varname, want none", e.Msg)
				}
			}
		})
	}
}

func TestVarnameNotAskedOfAHiddenJob(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		want []string
	}{
		{name: "20_hidden_base", want: nil},
		{name: "21_hidden_base_extends", want: []string{"jobs:test:variables:simple variable key must be an alphanumeric string"}},
	}
	cases := loadLintCases(t, varnameCasesDir)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			i := slices.IndexFunc(cases, func(tc lintCase) bool { return tc.name == tt.name })
			if i < 0 {
				t.Fatalf("%s is not a case of %s", tt.name, varnameCasesDir)
			}
			tc := cases[i]
			if diff := cmp.Diff(tt.want, tc.oracle.Response.Errors, cmpopts.EquateEmpty()); diff != "" {
				t.Fatalf("the answer of %s changed (-row +answer):\n%s", tt.name, diff)
			}

			st, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{})
			got := varnameErrors(st.Diag.Errs)
			if diff := cmp.Diff(tt.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("cfg.varname errors (-oracle +glci):\n%s", diff)
			}
			for _, msg := range got {
				if strings.Contains(msg, ".base") {
					t.Errorf("%q names the hidden job; a hidden job is not asked", msg)
				}
			}
		})
	}
}

var varnameSimulatedEscaped = map[string]string{
	"25_root_mapping_key": `the key {"a"=>"b"} reads {"a"=&gt;"b"} in the simulated answer`,
}

func TestVarnameSimulatedIsASubsetOfStatic(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, varnameCasesDir)
	for name := range varnameSimulatedEscaped {
		if !slices.ContainsFunc(cases, func(tc lintCase) bool { return tc.name == name }) {
			t.Errorf("escaped answer listed for %q, which is not a case of %s", name, varnameCasesDir)
		}
	}
	subset := 0
	var fewer []string
	for _, tc := range cases {
		sim := loadSimulated(t, varnameCasesDir, tc.name)

		if sim.Signature.Instance.Version != tc.oracle.Signature.Instance.Version {
			t.Errorf("%s: simulated answer taken on %s, static on %s; the two modes are compared on one instance",
				tc.name, sim.Signature.Instance.Version, tc.oracle.Signature.Instance.Version)

			continue
		}

		st, ss := tc.oracle.Response, sim.Response
		simErrors := ss.Errors
		if why, escaped := varnameSimulatedEscaped[tc.name]; escaped {
			simErrors = make([]string, len(ss.Errors))
			for i, s := range ss.Errors {
				simErrors[i] = html.UnescapeString(s)
			}
			if slices.Equal(simErrors, ss.Errors) {
				t.Errorf("%s: listed as escaped (%s), and the simulated answer holds no escape: drop it", tc.name, why)
			}
		}
		if ss.Valid != st.Valid {
			t.Errorf("%s: simulated valid = %v, static valid = %v", tc.name, ss.Valid, st.Valid)
		}
		if diff := cmp.Diff(st.Warnings, ss.Warnings, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%s: warnings (-static +simulated):\n%s", tc.name, diff)
		}
		if ss.MergedYAML != st.MergedYAML {
			t.Errorf("%s: merged_yaml differs between the modes", tc.name)
		}
		if n := countIn(st.Errors, simErrors); n != len(simErrors) {
			t.Errorf("%s: simulated errors %q are not a subset of static %q", tc.name, simErrors, st.Errors)
		} else {
			subset++
		}
		if len(simErrors) < len(st.Errors) {
			fewer = append(fewer, tc.name)
			if !slices.Equal(simErrors, st.Errors[:1]) {
				t.Errorf("%s: simulated errors %q are not the first static error of %q (tail 200)", tc.name, simErrors, st.Errors)
			}
		}
	}
	wantFewer := []string{"22_two_bool_keys", "32_job_var_no_mapping"}
	if diff := cmp.Diff(wantFewer, fewer); diff != "" {
		t.Errorf("cases where the simulated answer is shorter (-want +got):\n%s", diff)
	}
	t.Logf("%d/%d cases: simulated errors a subset of static, %d of them strictly fewer, %d compared unescaped",
		subset, len(cases), len(fewer), len(varnameSimulatedEscaped))
}
