package resolve_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

const delayedCasesDir = "../../testdata/typed/delayed"

var delayedCodes = []struct {
	pattern *regexp.Regexp
	code    string
}{
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+) start in must be blank$`), "cfg.delayed"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+) start in should be a duration$`), "cfg.delayed"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+) start in should not exceed the limit$`), "cfg.delayed"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):rules:rule config contains disallowed keys: start_in$`), "cfg.delayed"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):rules:rule start in can't be blank$`), "cfg.delayed"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):rules:rule start in should be a duration$`), "cfg.delayed"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):rules:rule start in should not exceed the limit$`), "cfg.delayed"},
	{regexp.MustCompile("^jobs:(?P<job>[^:]+) config key may not be used with `rules`: start_in$"), "cfg.schema"},
	{regexp.MustCompile(`^(?P<job>workflow):rules:rule when unknown value: delayed$`), "cfg.rules"},
	{regexp.MustCompile(`^(?P<job>workflow):rules:rule config contains disallowed keys: start_in$`), "cfg.delayed"},
	{regexp.MustCompile(`^(?P<job>workflow):rules:rule start in can't be blank$`), "cfg.delayed"},
	{regexp.MustCompile(`^(?P<job>workflow):rules:rule start in should be a duration$`), "cfg.delayed"},
	{regexp.MustCompile(`^(?P<job>workflow):rules:rule start in should not exceed the limit$`), "cfg.delayed"},
}

func delayedCodeOf(text string) (code, job string) {
	for _, c := range delayedCodes {
		if m := c.pattern.FindStringSubmatch(text); m != nil {
			return c.code, m[c.pattern.SubexpIndex("job")]
		}
	}

	return "", ""
}

type delayedDivergence struct {
	jobnameDivergence
	glciOnlyWarnings []string
	glciCode         string
}

var delayedDivergences = map[string]delayedDivergence{
	"18_blank_start_in_nul_delayed": {
		jobnameDivergence: jobnameDivergence{
			tail: 614,
			why:  "a NUL start_in carries the server's two texts, glci reports them as cfg.duration instead of cfg.delayed",
		},
		glciCode: "cfg.duration",
	},
}

// Ratchet: changes with delayedDivergences in one diff; growth moves the border
const knownDelayedDivergences = 1

func TestDelayedAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, delayedCasesDir)
	if len(delayedDivergences) != knownDelayedDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(delayedDivergences), knownDelayedDivergences)
	}
	for name := range delayedDivergences {
		if !slices.ContainsFunc(cases, func(tc lintCase) bool { return tc.name == name }) {
			t.Errorf("divergence listed for %q, which is not a case of %s", name, delayedCasesDir)
		}
	}
	applicable := 0
	for _, tc := range cases {
		if tc.oracle.Pending == "" && signedByOracleInstance(t, tc) {
			applicable++
		}
	}
	t.Logf("%d/%d delayed cases applicable on oracle instance %s, %d known divergence(s)",
		applicable, len(cases), gitlabver.OracleInstance(), len(delayedDivergences))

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

			div, diverges := delayedDivergences[tc.name]
			want := distinctTexts(tc.oracle.Response.Errors)
			for _, s := range div.serverOnly {
				i := slices.Index(want, s)
				if i < 0 {
					t.Fatalf("divergence lists %q as the server's, which the answer no longer holds: drop it (%s)", s, div.why)
				}
				want = slices.Delete(want, i, i+1)
			}
			for _, s := range want {
				if code, _ := delayedCodeOf(s); code == "" {
					t.Fatalf("the answer holds %q, a sentence delayedCodes does not map to an ID", s)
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
				code, job := delayedCodeOf(e.Msg)
				if code == "" {
					if e.Code == "cfg.delayed" {
						t.Errorf("errors[%d] %q is cfg.delayed and no sentence of delayedCodes", i, e.Msg)
					}
					continue
				}
				wantCode := code
				if diverges && div.glciCode != "" {
					wantCode = div.glciCode
				}
				if e.Code != wantCode {
					t.Errorf("errors[%d] %q has code %q, want %q (SPEC §5.4)", i, e.Msg, e.Code, wantCode)
				}
				if spec, ok := check.Find(check.ID(e.Code)); !ok || spec.Severity != check.SeverityBlock || !spec.Implemented {
					t.Errorf("errors[%d] %q: %s is not an implemented Block check of the catalog (SPEC §5.4)", i, e.Msg, e.Code)
				}
				if !positionedIn(tc.input, job, e.Pos.Line) || e.Pos.File != rootFile {
					t.Errorf("errors[%d] %q is positioned at %q, want %s within the key %q or a template it extends",
						i, e.Msg, e.Pos.String(), rootFile, job)
				}
			}
			if diff := cmp.Diff(tc.oracle.Response.Warnings, withoutListedWarnings(t, oracleWarnings(st.Warnings), div.glciOnlyWarnings, div.tail), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}
			if diverges && len(div.serverOnly)+len(div.glciOnly)+len(div.glciOnlyWarnings) == 0 && div.glciCode == "" {
				t.Errorf("divergence of %q lists no text: drop it", tc.name)
			}

			lax, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{AllowUnknownKeys: true})
			if diff := cmp.Diff(said, diagMessages(lax.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors with --allow-unknown-keys (-strict +lax):\n%s\nthe flag lowers an unknown key only (SPEC §9.8)", diff)
			}
		})
	}
}

var extendsLine = regexp.MustCompile(`^  extends: *\[?([^\]]*)\]? *$`)

func positionedIn(src []byte, name string, line int) bool {
	first, last := jobBlock(src, name)
	if first == 0 {
		return false
	}
	if line >= first && line <= last {
		return true
	}
	lines := strings.Split(string(src), "\n")
	for _, l := range lines[first-1 : last] {
		m := extendsLine.FindStringSubmatch(strings.TrimRight(l, "\r"))
		if m == nil {
			continue
		}
		for _, parent := range strings.Split(m[1], ",") {
			if pf, pl := jobBlock(src, strings.TrimSpace(parent)); pf != 0 && line >= pf && line <= pl {
				return true
			}
		}
	}

	return false
}

func TestDelayedSimulatedIsASubsetOfStatic(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, delayedCasesDir)
	subset, fewer := 0, 0
	for _, tc := range cases {
		if tc.oracle.Pending != "" {
			continue
		}
		sim := loadSimulated(t, delayedCasesDir, tc.name)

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
		}
	}
	t.Logf("%d/%d cases: simulated errors a subset of static, %d of them strictly fewer", subset, len(cases), fewer)
}

func withoutListedWarnings(t *testing.T, warned, listed []string, tail int) []string {
	t.Helper()

	for _, s := range listed {
		i := slices.Index(warned, s)
		if i < 0 {
			t.Errorf("divergence lists warning %q as glci's, and glci no longer gives it: drop it and close tail %d", s, tail)

			continue
		}
		warned = slices.Delete(warned, i, i+1)
	}

	return warned
}
