package resolve_test

import (
	"html"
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

const (
	visibleCasesDir = "../../testdata/typed/visible"
	entriesCasesDir = "../../testdata/typed/entries"
	retryCasesDir   = "../../testdata/typed/retry"
	environmentDir  = "../../testdata/typed/environment"
	triggerCasesDir = "../../testdata/typed/trigger"
)

var entryCodes = []struct {
	pattern *regexp.Regexp
	code    string
}{
	{regexp.MustCompile(`^retry (?:config|max|when|exit codes) .+$`), "cfg.schema"},
	{regexp.MustCompile(`^Tried to load unspecified class: .+$`), "cfg.yaml"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):(?:(?:rules:rule:)?needs:need:)?parallel:matrix:variables config .+$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):parallel(?::matrix)? (?:config |should be an integer or a hash$)`), "cfg.schema"},
	{regexp.MustCompile(`^jobs (?P<job>\S+) config should implement the script:, run:, or trigger: keyword$`), "cfg.script"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+) config should contain either a trigger or a needs:pipeline$`), "cfg.script"},
	{regexp.MustCompile(`^jobs config should contain at least one visible job$`), "cfg.jobs"},
	{regexp.MustCompile(`^jobs:\.[^:]+ config can't be blank$`), "cfg.schema"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+) config contains unknown keys: .+$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+) rules should be an array containing hashes and arrays of hashes$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+) when should be one of: .+$`), "cfg.schema"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):image config should be a hash or a string$`), "cfg.schema"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):image name should be a string$`), "cfg.schema"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):image name can't be blank$`), "cfg.schema"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):image config contains unknown keys: .+$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):script config should be a string or a nested array of strings up to 10 levels deep$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):artifacts config should be a hash$`), "cfg.schema"},
	{regexp.MustCompile(`^(?:jobs:(?P<job>[^:]+)|default):tags config must be less than the limit of 50 tags$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):rules:rule config contains unknown keys: .+$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):rules:rule when unknown value: .+$`), "cfg.rules"},
	{regexp.MustCompile(`^(?:jobs:(?P<job>[^:]+)|workflow):rules:rule:changes paths has too many entries .+$`), "cfg.rules"},
	{regexp.MustCompile(`^(?:jobs:(?P<job>[^:]+)|workflow):rules:rule:changes .+$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):environment (?:config|name|action) .+$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):trigger:include:include config .+$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):trigger:include:include(?: rules |:rules).+$`), "cfg.rules"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+) allow failure should be a boolean value$`), "cfg.schema"},
	{regexp.MustCompile("^(?P<job>[^:]+): unknown keys in `extends` \\(.*\\)$"), "cfg.extends"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+):tags config should be an array of strings$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?:job|bridge) name can't be blank$`), "cfg.jobname"},
	{regexp.MustCompile(`^jobs {2}config should implement the script:, run:, or trigger: keyword$`), "cfg.script"},
	{regexp.MustCompile(`^(?P<job>\S+) job: (?:undefined need: .+|need \S+ is not defined in current or prior stages)$`), "cfg.needs"},
}

func entryCodeOf(text string) (code, job string, known bool) {
	for _, c := range entryCodes {
		if m := c.pattern.FindStringSubmatch(text); m != nil {
			if i := c.pattern.SubexpIndex("job"); i >= 0 {
				job = m[i]
			}

			return c.code, job, true
		}
	}

	return "", "", false
}

func topKeyBlock(src []byte, name string) (first, last int) {
	if strings.HasPrefix(string(src), "? ''\n:") && (name == "job" || name == "bridge") {
		return 1, len(strings.Split(strings.SplitN(string(src), "\ntest:", 2)[0], "\n"))
	}
	lines := strings.Split(string(src), "\n")
	for i, l := range lines {
		l = strings.TrimRight(l, "\r")
		if rest, ok := strings.CutPrefix(l, name+":"); ok && (rest == "" || rest[0] == ' ') {
			first = i + 1

			break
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

const staticBridgeSentence = "the static answer adds the sentence to a bridge that has trigger and an error of its own; the simulated one does not"

var (
	visibleDivergences = map[string]jobnameDivergence{}
	entriesDivergences = map[string]jobnameDivergence{
		"16_job_identity": {
			serverOnly: []string{"jobs:j config contains unknown keys: identity"},
			tail:       618,
			why:        "identity is an EE key of a job: the server of this instance refuses it, glci follows the EE source and accepts it",
		},
		"17_job_secrets": {
			serverOnly: []string{"jobs:j config contains unknown keys: secrets"},
			tail:       618,
			why:        "secrets is an EE key of a job: the server of this instance refuses it, glci follows the EE source and accepts it",
		},
		"18_job_dast_configuration": {
			serverOnly: []string{"jobs:j config contains unknown keys: dast_configuration"},
			tail:       618,
			why:        "dast_configuration is an EE key of a job: the server of this instance refuses it, glci follows the EE source and accepts it",
		},
		"25_bridge_allow_failure_string": {
			serverOnly: []string{"jobs:test config should contain either a trigger or a needs:pipeline"},
			tail:       601,
			why:        staticBridgeSentence,
		},
		"26_bridge_allow_failure_exit_codes": {
			serverOnly: []string{"jobs:test config should contain either a trigger or a needs:pipeline"},
			tail:       601,
			why:        staticBridgeSentence,
		},
		"27_bridge_allow_failure_integer": {
			serverOnly: []string{"jobs:test config should contain either a trigger or a needs:pipeline"},
			tail:       601,
			why:        staticBridgeSentence,
		},
		"46_empty_name_bridge": {
			serverOnly: []string{"jobs:bridge config should contain either a trigger or a needs:pipeline"},
			tail:       601,
			why:        staticBridgeSentence,
		},
	}
)

// Ratchets: each changes with its divergence map in one diff; growth moves the border
const (
	knownVisibleDivergences = 0
	knownEntriesDivergences = 7
)

func TestVisibleAgainstTheOracle(t *testing.T) {
	t.Parallel()

	runEntryOracleSet(t, "visible", visibleCasesDir, visibleDivergences, knownVisibleDivergences)
}

func TestEntriesAgainstTheOracle(t *testing.T) {
	t.Parallel()

	runEntryOracleSet(t, "entries", entriesCasesDir, entriesDivergences, knownEntriesDivergences)
}

func TestRetryAndParallelAgainstTheOracle(t *testing.T) {
	t.Parallel()

	runEntryOracleSet(t, "retry", retryCasesDir, map[string]jobnameDivergence{}, 0)
}

func TestEnvironmentAgainstTheOracle(t *testing.T) {
	t.Parallel()

	runEntryOracleSet(t, "environment", environmentDir, map[string]jobnameDivergence{}, 0)
}

func TestTriggerIncludeAgainstTheOracle(t *testing.T) {
	t.Parallel()

	runEntryOracleSet(t, "trigger", triggerCasesDir, map[string]jobnameDivergence{}, 0)
}

// Two refused items of one matrix are two findings in both programs, not one the server repeats
func oncePerItem(name string) bool {
	return name == "95_matrix_two_refused_items" || name == "96_needs_matrix_two_refused_items"
}

func runEntryOracleSet(t *testing.T, set, dir string, divergences map[string]jobnameDivergence, known int) {
	t.Helper()

	cases := loadLintCases(t, dir)
	if len(divergences) != known {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff", len(divergences), known)
	}
	for name := range divergences {
		if !slices.ContainsFunc(cases, func(tc lintCase) bool { return tc.name == name }) {
			t.Errorf("divergence listed for %q, which is not a case of %s", name, dir)
		}
	}
	applicable := 0
	for _, tc := range cases {
		if tc.oracle.Pending == "" && signedByOracleInstance(t, tc) {
			applicable++
		}
	}
	t.Logf("%d/%d %s cases applicable on oracle instance %s, %d known divergence(s)",
		applicable, len(cases), set, gitlabver.OracleInstance(), len(divergences))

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

			div, diverges := divergences[tc.name]
			want := tc.oracle.Response.Errors
			if !oncePerItem(tc.name) {
				want = distinctTexts(want)
			}
			for _, s := range div.serverOnly {
				i := slices.Index(want, s)
				if i < 0 {
					t.Fatalf("divergence lists %q as the server's, which the answer no longer holds: drop it (%s)", s, div.why)
				}
				want = slices.Delete(want, i, i+1)
			}
			for _, s := range want {
				if _, _, ok := entryCodeOf(s); !ok {
					t.Fatalf("the answer holds %q, a sentence entryCodes does not map to an ID", s)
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
				if slices.Contains(div.glciOnly, e.Msg) {
					continue
				}
				code, job, _ := entryCodeOf(e.Msg)
				if e.Code != code {
					t.Errorf("errors[%d] %q has code %q, want %q (SPEC §5.4)", i, e.Msg, e.Code, code)
				}
				spec, ok := check.Find(check.ID(e.Code))
				switch {
				case !ok || spec.Severity != check.SeverityBlock:
					t.Errorf("errors[%d] %q: %s is not a Block check of the catalog (SPEC §5.4)", i, e.Msg, e.Code)
				case !spec.Implemented:
					t.Errorf("errors[%d] %q: %s is not marked Implemented in the catalog (SPEC §5.4)", i, e.Msg, e.Code)
				}
				if e.Pos.File != rootFile || e.Pos.Line == 0 {
					t.Errorf("errors[%d] %q is positioned at %q, want a line of %s", i, e.Msg, e.Pos.String(), rootFile)
				} else if first, last := topKeyBlock(tc.input, job); job != "" && (e.Pos.Line < first || e.Pos.Line > last) {
					t.Errorf("errors[%d] %q is positioned at line %d, want within the key %q", i, e.Msg, e.Pos.Line, job)
				}
			}
			if diff := cmp.Diff(tc.oracle.Response.Warnings, oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}

			var laxErrs, laxWarns []string
			for _, s := range said {
				if strings.Contains(s, " config contains unknown keys: ") {
					laxWarns = append(laxWarns, s)
				} else {
					laxErrs = append(laxErrs, s)
				}
			}
			laxWarns = append(laxWarns, diagMessages(st.Warnings)...)
			lax, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{AllowUnknownKeys: true})
			if diff := cmp.Diff(laxErrs, diagMessages(lax.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors with --allow-unknown-keys (-want +glci):\n%s\nthe flag lowers an unknown key only and the refused entry keeps its children hidden (SPEC §9.8)", diff)
			}
			byText := cmpopts.SortSlices(func(a, b string) bool { return a < b })
			if diff := cmp.Diff(laxWarns, diagMessages(lax.Warnings), cmpopts.EquateEmpty(), byText); diff != "" {
				t.Errorf("warnings with --allow-unknown-keys (-want +glci):\n%s", diff)
			}
		})
	}
}

var emptyWithoutInstances = []string{"54_parallel_matrix_null", "55_bridge_parallel_matrix_null", "82_matrix_value_empty_list"}

func TestVisibleAndEntriesSimulatedIsASubsetOfStatic(t *testing.T) {
	t.Parallel()

	for _, dir := range []string{visibleCasesDir, entriesCasesDir, retryCasesDir, environmentDir, triggerCasesDir} {
		cases := loadLintCases(t, dir)
		fewer := 0
		for _, tc := range cases {
			if tc.oracle.Pending != "" {
				continue
			}
			st := tc.oracle.Response
			ss := loadSimulated(t, dir, tc.name).Response
			for i, text := range ss.Errors {
				ss.Errors[i] = html.UnescapeString(text)
			}
			if slices.Contains(emptyWithoutInstances, tc.name) {
				if !st.Valid || len(ss.Errors) != 1 || !strings.HasPrefix(ss.Errors[0], "The resulting pipeline would have been empty.") {
					t.Errorf("%s: a matrix without instances is valid in static and an empty pipeline in simulated, got %q and %q", tc.name, st.Errors, ss.Errors)
				}

				continue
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
			if n := countIn(st.Errors, ss.Errors); n != len(ss.Errors) {
				t.Errorf("%s: simulated errors %q are not a subset of static %q", tc.name, ss.Errors, st.Errors)
			}
			if len(ss.Errors) < len(st.Errors) {
				fewer++
				if len(ss.Errors) != 1 || ss.Errors[0] != st.Errors[0] {
					t.Errorf("%s: simulated errors %q are not the first static error alone (tail 200)", tc.name, ss.Errors)
				}
			}
		}
		t.Logf("%s: %d/%d cases where simulated keeps fewer errors than static", dir, fewer, len(cases))
	}
}
