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

const durationCasesDir = "../../testdata/typed/duration"

var durationCodes = []struct {
	pattern *regexp.Regexp
	code    string
	key     string
}{
	{regexp.MustCompile(`^(?:jobs:(?P<job>[^:]+)|(?P<job2>default)):timeout config should (?:be a duration|not exceed the limit)$`), "cfg.duration", "timeout"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+) start in should (?:be a duration|not exceed the limit)$`), "cfg.duration", "start_in"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):rules:rule start in should (?:be a duration|not exceed the limit)$`), "cfg.duration", "start_in"},
	{regexp.MustCompile(`^(?P<job>workflow):rules:rule start in should (?:be a duration|not exceed the limit)$`), "cfg.duration", "start_in"},
	{regexp.MustCompile(`^(?:jobs:(?P<job>[^:]+)|(?P<job2>default)):artifacts expire in should be a duration$`), "cfg.duration", "expire_in"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):pages expire in should be a duration$`), "cfg.duration", "expire_in"},
	{regexp.MustCompile(`^(?P<job>workflow):rules:rule when unknown value: delayed$`), "cfg.rules", ""},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):script config should be a string or a nested array of strings up to 10 levels deep$`), "cfg.schema", ""},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):environment auto stop in should be a string$`), "cfg.schema", ""},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):artifacts:reports [a-z ]+ should be an array of strings or a string$`), "cfg.schema", ""},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):artifacts:reports config contains unknown keys: .+$`), "cfg.schema", ""},
}

func durationCodeOf(text string) (code, job, key string) {
	for _, c := range durationCodes {
		if m := c.pattern.FindStringSubmatch(text); m != nil {
			job = m[c.pattern.SubexpIndex("job")]
			if i := c.pattern.SubexpIndex("job2"); i >= 0 && m[i] != "" {
				job = m[i]
			}

			return c.code, job, c.key
		}
	}

	return "", "", ""
}

var durationDivergences = map[string]jobnameDivergence{
	"75_start_in_null_delayed": {
		moved: []string{
			"jobs:j start in should be a duration",
			"jobs:j start in should not exceed the limit",
		},
		tail: 565,
		why:  "start_in: null on a delayed job: the texts are the server's, glci gives them cfg.delayed at the when key, the server asks start_in",
	},
	"87_start_in_bare_hour": {
		glciOnly: []string{
			"jobs:j start in should be a duration",
			"jobs:j start in should not exceed the limit",
		},
		tail: 60,
		why:  "a bare unit is a duration to the server and glci refuses it",
	},
}

// Ratchet: changes with durationDivergences in one diff; growth moves the border
const knownDurationDivergences = 2

func TestDurationAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, durationCasesDir)
	if len(durationDivergences) != knownDurationDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(durationDivergences), knownDurationDivergences)
	}
	for name := range durationDivergences {
		if !slices.ContainsFunc(cases, func(tc lintCase) bool { return tc.name == name }) {
			t.Errorf("divergence listed for %q, which is not a case of %s", name, durationCasesDir)
		}
	}
	applicable := 0
	for _, tc := range cases {
		if tc.oracle.Pending == "" && signedByOracleInstance(t, tc) {
			applicable++
		}
	}
	t.Logf("%d/%d duration cases applicable on oracle instance %s, %d known divergence(s)",
		applicable, len(cases), gitlabver.OracleInstance(), len(durationDivergences))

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

			div, diverges := durationDivergences[tc.name]
			want := distinctTexts(tc.oracle.Response.Errors)
			for _, s := range div.serverOnly {
				i := slices.Index(want, s)
				if i < 0 {
					t.Fatalf("divergence lists %q as the server's, which the answer no longer holds: drop it (%s)", s, div.why)
				}
				want = slices.Delete(want, i, i+1)
			}
			for _, s := range want {
				if code, _, _ := durationCodeOf(s); code == "" {
					t.Fatalf("the answer holds %q, a sentence durationCodes does not map to an ID", s)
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
			lines := strings.Split(string(tc.input), "\n")
			for i, e := range st.Diag.Errs {
				code, job, key := durationCodeOf(e.Msg)
				if code == "" {
					if e.Code == "cfg.duration" {
						t.Errorf("errors[%d] %q is cfg.duration and no sentence of durationCodes", i, e.Msg)
					}

					continue
				}
				if slices.Contains(div.moved, e.Msg) {
					if e.Code == code {
						t.Errorf("errors[%d] %q has the code the table gives it: drop it from the moved texts and close tail %d", i, e.Msg, div.tail)
					}

					continue
				}
				if e.Code != code {
					t.Errorf("errors[%d] %q has code %q, want %q (SPEC §5.4)", i, e.Msg, e.Code, code)
				}
				if spec, ok := check.Find(check.ID(e.Code)); !ok || spec.Severity != check.SeverityBlock || !spec.Implemented {
					t.Errorf("errors[%d] %q: %s is not an implemented Block check of the catalog (SPEC §5.4)", i, e.Msg, e.Code)
				}
				if !positionedIn(tc.input, job, e.Pos.Line) || e.Pos.File != rootFile {
					t.Errorf("errors[%d] %q is positioned at %q, want %s within the key %q or a template it extends",
						i, e.Msg, e.Pos.String(), rootFile, job)
				}
				if key == "" {
					continue
				}
				if e.Pos.Line < 1 || e.Pos.Line > len(lines) {
					t.Errorf("errors[%d] %q: line %d is outside the fixture", i, e.Msg, e.Pos.Line)

					continue
				}
				l := strings.TrimRight(lines[e.Pos.Line-1], "\r")
				if e.Pos.Col < 1 || e.Pos.Col > len(l) || !strings.HasPrefix(l[e.Pos.Col-1:], key+":") {
					t.Errorf("errors[%d] %q is positioned at %q, where the fixture reads %q; want the key %q",
						i, e.Msg, e.Pos.String(), l, key)
				}
			}
			if diff := cmp.Diff(tc.oracle.Response.Warnings, oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}
			if diverges && len(div.serverOnly)+len(div.glciOnly)+len(div.moved) == 0 {
				t.Errorf("divergence of %q lists no text: drop it", tc.name)
			}

			lax, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{AllowUnknownKeys: true})
			strictKnown := slices.DeleteFunc(slices.Clone(said), func(s string) bool { return strings.Contains(s, " config contains unknown keys: ") })
			if diff := cmp.Diff(strictKnown, diagMessages(lax.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors with --allow-unknown-keys (-strict without unknown keys +lax):\n%s\nthe flag lowers an unknown key only (SPEC §9.8)", diff)
			}
		})
	}
}

func TestDurationSimulatedIsASubsetOfStatic(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, durationCasesDir)
	subset, fewer := 0, 0
	for _, tc := range cases {
		sim := loadSimulated(t, durationCasesDir, tc.name)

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
