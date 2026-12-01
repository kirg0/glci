package resolve_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/resolve"
)

const dependenciesCasesDir = "../../testdata/typed/dependencies"

var dependenciesCodes = []struct {
	pattern *regexp.Regexp
	code    string
}{
	{regexp.MustCompile(`^jobs:(?P<job>.+) dependencies the .+ should be part of needs$`), "cfg.dependencies"},
	{regexp.MustCompile(`^jobs:(?P<job>.+) needs corresponding to dependencies must be from the same pipeline$`), "cfg.dependencies"},
	{regexp.MustCompile(`^(?P<job>.+) job: undefined dependency: .+$`), "cfg.dependencies"},
	{regexp.MustCompile(`^(?P<job>.+) job: dependency .+ is not defined in current or prior stages$`), "cfg.dependencies"},
}

func dependenciesCodeOf(text string) (code, job string) {
	for _, c := range dependenciesCodes {
		if m := c.pattern.FindStringSubmatch(text); m != nil {
			return c.code, m[c.pattern.SubexpIndex("job")]
		}
	}

	return "", ""
}

var dependenciesDivergences = map[string]jobnameDivergence{
	"11_cross_project": {
		tail:       203,
		serverOnly: []string{"jobs:c:needs:need has an unsupported type"},
		why: "a cross-project need (project:, job:, ref:) is refused by the CE instance as a need of no type it supports; " +
			"glci's needs entry takes project: as a need it knows and says nothing - a gap of the needs: schema " +
			"(cfg.schema or cfg.needs, not decided), not of cfg.dependencies; the server's entry error also keeps " +
			"the dependencies: check of the job from running, so glci saying nothing about dependencies: here agrees",
	},
}

// Ratchet: changes with dependenciesDivergences in one diff; growth moves the border
const knownDependenciesDivergences = 1

func TestDependenciesAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, dependenciesCasesDir)
	if len(dependenciesDivergences) != knownDependenciesDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(dependenciesDivergences), knownDependenciesDivergences)
	}
	for name := range dependenciesDivergences {
		if !slices.ContainsFunc(cases, func(tc lintCase) bool { return tc.name == name }) {
			t.Errorf("divergence listed for %q, which is not a case of %s", name, dependenciesCasesDir)
		}
	}
	applicable := 0
	for _, tc := range cases {
		if tc.oracle.Pending == "" && signedByOracleInstance(t, tc) {
			applicable++
		}
	}
	t.Logf("%d/%d dependencies cases applicable on oracle instance %s, %d known divergence(s)",
		applicable, len(cases), gitlabver.OracleInstance(), len(dependenciesDivergences))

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

			div, diverges := dependenciesDivergences[tc.name]
			want := distinctTexts(tc.oracle.Response.Errors)
			for _, s := range div.serverOnly {
				i := slices.Index(want, s)
				if i < 0 {
					t.Fatalf("divergence lists %q as the server's, which the answer no longer holds: drop it (%s)", s, div.why)
				}
				want = slices.Delete(want, i, i+1)
			}
			for _, s := range want {
				if code, _ := dependenciesCodeOf(s); code == "" {
					t.Fatalf("the answer holds %q, a sentence dependenciesCodes does not map to an ID", s)
				}
			}

			st, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{})
			said := diagMessages(st.Diag)
			got := slices.Clone(said)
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
			if len(div.serverOnly) > 0 && countIn(said, div.serverOnly) == len(div.serverOnly) {
				t.Errorf("glci now says every text the divergence lists as the server's: the divergence is gone, drop it and close tail %d", div.tail)
			}
			if !diverges {
				if empty := st.Diag.IsEmpty(); empty != tc.oracle.Response.Valid {
					t.Errorf("no errors = %v, oracle valid = %v", empty, tc.oracle.Response.Valid)
				}
			}
			for i, e := range st.Diag.Errs {
				code, job := dependenciesCodeOf(e.Msg)
				if code == "" {
					continue
				}
				if e.Code != code {
					t.Errorf("errors[%d] %q has code %q, want %q (SPEC §5.4)", i, e.Msg, e.Code, code)
				}
				if spec, ok := check.Find(check.ID(e.Code)); !ok || spec.Severity != check.SeverityBlock {
					t.Errorf("errors[%d] %q: %s is not a Block check of the catalog (SPEC §5.4)", i, e.Msg, e.Code)
				}
				first, last := jobBlock(tc.input, job)
				if first == 0 {
					t.Fatalf("errors[%d] %q names job %q, which is no top-level key of input.yml", i, e.Msg, job)
				}
				if e.Pos.File != rootFile || e.Pos.Line < first || e.Pos.Line > last {
					t.Errorf("errors[%d] %q is positioned at %q, want %s within lines %d-%d, the job %q",
						i, e.Msg, e.Pos.String(), rootFile, first, last, job)
				}
			}
			if diff := cmp.Diff(tc.oracle.Response.Warnings, serverWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}

			lax, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{AllowUnknownKeys: true})
			if diff := cmp.Diff(said, diagMessages(lax.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors with --allow-unknown-keys (-strict +lax):\n%s\nthe flag lowers an unknown key only (SPEC §9.8)", diff)
			}
		})
	}
}

func serverWarnings(l errs.List) []string {
	var out []string
	for _, e := range l.Errs {
		if e.Code == "cfg.stages" && strings.HasSuffix(e.Msg, " is declared but no job uses it") {
			continue
		}
		out = append(out, e.Msg)
	}

	return out
}

func jobBlock(src []byte, name string) (first, last int) {
	lines := strings.Split(string(src), "\n")
	first = keyLine(src, name)
	if first == 0 {
		if base, _, ok := strings.Cut(name, " "); ok {
			first = keyLine(src, base)
		}
	}
	if first == 0 {
		return 0, 0
	}
	last = len(lines)
	for i := first; i < len(lines); i++ {
		if l := lines[i]; l != "" && l[0] != ' ' && l[0] != '#' {
			last = i

			break
		}
	}

	return first, last
}

func TestDependenciesSimulatedIsASubsetOfStatic(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, dependenciesCasesDir)
	subset, fewer := 0, 0
	for _, tc := range cases {
		sim := loadSimulated(t, dependenciesCasesDir, tc.name)

		if sim.Signature.Instance.Version != tc.oracle.Signature.Instance.Version {
			t.Errorf("%s: simulated answer taken on %s, static on %s; the two modes are compared on one instance",
				tc.name, sim.Signature.Instance.Version, tc.oracle.Signature.Instance.Version)

			continue
		}

		st, ss := tc.oracle.Response, sim.Response
		if ss.Valid != st.Valid {
			t.Errorf("%s: simulated valid = %v, static valid = %v", tc.name, ss.Valid, st.Valid)
		}
		if diff := cmp.Diff(st.Warnings, ss.Warnings, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%s: warnings (-static +simulated):\n%s", tc.name, diff)
		}
		if ss.MergedYAML != st.MergedYAML {
			t.Errorf("%s: merged_yaml differs between the modes", tc.name)
		}
		if n := countIn(st.Errors, ss.Errors); n != len(ss.Errors) {
			t.Errorf("%s: simulated errors %q are not a subset of static %q", tc.name, ss.Errors, st.Errors)
		} else {
			subset++
		}
		if len(ss.Errors) < len(st.Errors) {
			fewer++
			if !slices.Equal(ss.Errors, st.Errors[:1]) {
				t.Errorf("%s: simulated errors %q are not the first static error of %q (tail 200)", tc.name, ss.Errors, st.Errors)
			}
			t.Logf("%s: simulated keeps %d of %d static errors", tc.name, len(ss.Errors), len(st.Errors))
		}
	}
	t.Logf("%d/%d cases: simulated errors a subset of static, %d of them strictly fewer", subset, len(cases), fewer)
}

func TestDependenciesOfTheParityCorpus(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"neg.dependencies", "neg.dependencies-forward"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := filepath.FromSlash(needsCasesDir + "/" + name)
			var o needsOracleAnswer
			decodeOracleFile(t, filepath.Join(dir, "oracle.json"), &o)
			if o.Signature.Case != name {
				t.Fatalf("oracle.json is signed for case %q", o.Signature.Case)
			}
			v, err := gitlabver.Parse(o.Signature.Instance.Version)
			if err != nil {
				t.Fatalf("signature version %q: %v", o.Signature.Instance.Version, err)
			}
			if !v.Equal(gitlabver.OracleInstance()) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable (ADR-0082)", v, gitlabver.OracleInstance())
			}
			if len(o.ResponseStatic.Errors) == 0 {
				t.Fatal("the static answer refuses nothing; the case is no longer the negative it is named for")
			}
			if diff := cmp.Diff(o.ResponseStatic.Errors, o.ResponseSimulated.Errors, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("the two answers disagree (-static +simulated):\n%s", diff)
			}

			src, err := os.ReadFile(filepath.Join(dir, "input", ".gitlab-ci.yml"))
			if err != nil {
				t.Fatalf("read input: %v", err)
			}
			st, _ := resolveThroughTyped(t, src, resolve.TypedPhaseOptions{})
			if diff := cmp.Diff(o.ResponseStatic.Errors, diagMessages(st.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors (-oracle +glci):\n%s", diff)
			}
			for i, e := range st.Diag.Errs {
				if e.Code != "cfg.dependencies" {
					t.Errorf("errors[%d] %q has code %q, want cfg.dependencies (SPEC §5.4)", i, e.Msg, e.Code)
				}
			}
		})
	}
}

func TestDependenciesBoundaries(t *testing.T) {
	t.Parallel()

	const stages = "stages: [one, two, three]\n"
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "no dependencies key",
			src:  stages + "a:\n  stage: one\n  script: [echo]\nc:\n  stage: two\n  script: [echo]\n",
		},
		{
			name: "empty dependencies without needs",
			src:  stages + "a:\n  stage: one\n  script: [echo]\nc:\n  stage: two\n  script: [echo]\n  dependencies: []\n",
		},
		{
			name: "empty dependencies with needs",
			src:  stages + "a:\n  stage: one\n  script: [echo]\nc:\n  stage: two\n  script: [echo]\n  needs: [a]\n  dependencies: []\n",
		},
		{
			name: "a target of an earlier stage without needs",
			src:  stages + "a:\n  stage: one\n  script: [echo]\nc:\n  stage: two\n  script: [echo]\n  dependencies: [a]\n",
		},
		{
			name: "a target of the same stage without needs",
			src:  stages + "a:\n  stage: two\n  script: [echo]\nc:\n  stage: two\n  script: [echo]\n  dependencies: [a]\n",
		},
		{
			name: "a target of a later stage without needs",
			src:  stages + "z:\n  stage: three\n  script: [echo]\nc:\n  stage: two\n  script: [echo]\n  dependencies: [z]\n",
			want: []string{"c job: dependency z is not defined in current or prior stages"},
		},
		{
			name: "a parallel target without needs",
			src:  stages + "p:\n  stage: one\n  script: [echo]\n  parallel: 2\nc:\n  stage: two\n  script: [echo]\n  dependencies: [p]\n",
		},
		{
			name: "a target outside needs",
			src:  stages + "a:\n  stage: one\n  script: [echo]\nb:\n  stage: one\n  script: [echo]\nc:\n  stage: two\n  script: [echo]\n  needs: [b]\n  dependencies: [a]\n",
			want: []string{"jobs:c dependencies the a should be part of needs"},
		},
		{
			// glci's choice, ADR-0181 D3: the server answers with the first bad target alone
			name: "a missing and a later target in one job are one diagnostic each",
			src:  stages + "z:\n  stage: three\n  script: [echo]\nc:\n  stage: two\n  script: [echo]\n  dependencies: [ghost, z]\n",
			want: []string{
				"c job: undefined dependency: ghost",
				"c job: dependency z is not defined in current or prior stages",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := []byte(tt.src)
			st, _ := resolveThroughTyped(t, src, resolve.TypedPhaseOptions{})
			if diff := cmp.Diff(tt.want, diagMessages(st.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors (-want +glci):\n%s", diff)
			}
			for i, e := range st.Diag.Errs {
				if e.Code != "cfg.dependencies" {
					t.Errorf("errors[%d] %q has code %q, want cfg.dependencies (SPEC §5.4)", i, e.Msg, e.Code)
				}
			}

			tmpl, _ := resolveThroughTyped(t, src, resolve.TypedPhaseOptions{AsTemplate: true})
			for _, e := range tmpl.Diag.Errs {
				if e.Code == "cfg.dependencies" {
					t.Errorf("under --as-template: %q under cfg.dependencies, want none (ADR-0194)", e.Msg)
				}
			}
		})
	}
}
