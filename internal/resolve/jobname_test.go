package resolve_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

const jobnameCasesDir = "../../testdata/typed/jobname"

var jobnameCodes = []struct {
	pattern *regexp.Regexp
	code    string
}{
	{regexp.MustCompile(`^jobs:.+ name is too long \(maximum is 255 characters\)$`), "cfg.jobname"},
	{regexp.MustCompile(`^jobs:.+ name should be a symbol$`), "cfg.jobname"},
	{regexp.MustCompile(`^jobs:.+ name can't be blank$`), "cfg.jobname"},
	{regexp.MustCompile(`^jobs:.+ config can't be blank$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs .+ config should implement the script:, run:, or trigger: keyword$`), "cfg.script"},
	{regexp.MustCompile(` config contains unknown keys: `), "cfg.schema"},
	{regexp.MustCompile(`^jobs:.+ when should be one of: `), "cfg.schema"},
	{regexp.MustCompile(`^jobs:.* config should contain either a trigger or a needs:pipeline$`), "cfg.script"},
	{regexp.MustCompile(`^services config should be an array$`), "cfg.schema"},
	{regexp.MustCompile(`^image name should be a string$`), "cfg.schema"},
	{regexp.MustCompile(`^image name can't be blank$`), "cfg.schema"},
	{regexp.MustCompile(`^before_script config should be a string or a nested array of strings up to 10 levels deep$`), "cfg.schema"},
	{regexp.MustCompile(`^variable definition must be either a string or a hash$`), "cfg.schema"},
	{regexp.MustCompile(`^stages config should be an array of strings or a nested array of strings up to 10 levels deep$`), "cfg.schema"},
	{regexp.MustCompile("^`.+` does not have a valid subkey for include\\. "), "inc.form"},
}

func jobnameCodeOf(text string) string {
	for _, c := range jobnameCodes {
		if c.pattern.MatchString(text) {
			return c.code
		}
	}

	return ""
}

type jobnameDivergence struct {
	serverOnly []string
	glciOnly   []string
	moved      []string
	tail       int
	why        string
}

var jobnameDivergences = map[string]jobnameDivergence{
	"23_null_bridge_needs": {
		serverOnly: []string{
			"jobs:bridge name can't be blank",
			"jobs:bridge name should be a symbol",
			"jobs:bridge config should contain either a trigger or a needs:pipeline",
		},
		glciOnly: []string{
			"jobs:job name can't be blank",
			"jobs:job name should be a symbol",
			"jobs: config should contain either a trigger or a needs:pipeline",
		},
		tail: 202,
		why:  "a null job name on a job with only needs: the server calls the entry a bridge and names it so; glci names it job, and the third sentence is left without a name",
	},
	"26_include_no_location_and_bad_job": {
		tail: 198,
		serverOnly: []string{"`{\"script\":[\"echo\"]}` does not have a valid subkey for include. " +
			"Valid subkeys are: `local`, `project`, `remote`, `template`, `artifact`, `component`"},
		glciOnly: []string{
			"include: entry names none of local, project, remote, template, component",
			"include config contains unknown keys: script",
			"jobs:bad config contains unknown keys: foo",
		},
		why: "an include: entry with no location key beside a broken job: the server stops at the include with its own wording; " +
			"glci says its own wording, an unknown-key sentence for the entry and the sentence for the job the server never reaches",
	},
	"15g_include_job": {
		tail: 198,
		serverOnly: []string{"`{\"script\":[\"echo\"]}` does not have a valid subkey for include. " +
			"Valid subkeys are: `local`, `project`, `remote`, `template`, `artifact`, `component`"},
		glciOnly: []string{
			"include: entry names none of local, project, remote, template, component",
			"include config contains unknown keys: script",
		},
		why: "an include: entry with no location key: the server's sentence names the entry as JSON and lists artifact; " +
			"glci's own wording omits both, and glci adds an unknown-key sentence the server, stopping at include, never reaches",
	},
}

// Ratchet: changes with jobnameDivergences in one diff; growth moves the border
const knownJobnameDivergences = 3

func TestJobnameAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, jobnameCasesDir)
	if len(jobnameDivergences) != knownJobnameDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff", len(jobnameDivergences), knownJobnameDivergences)
	}
	for name := range jobnameDivergences {
		if !slices.ContainsFunc(cases, func(tc lintCase) bool { return tc.name == name }) {
			t.Errorf("divergence listed for %q, which is not a case of %s", name, jobnameCasesDir)
		}
	}
	applicable := 0
	for _, tc := range cases {
		if tc.oracle.Pending == "" && signedByOracleInstance(t, tc) {
			applicable++
		}
	}
	t.Logf("%d/%d jobname cases applicable on oracle instance %s, %d known divergence(s)",
		applicable, len(cases), gitlabver.OracleInstance(), len(jobnameDivergences))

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

			div, diverges := jobnameDivergences[tc.name]
			want := distinctTexts(tc.oracle.Response.Errors)
			for _, s := range div.serverOnly {
				i := slices.Index(want, s)
				if i < 0 {
					t.Fatalf("divergence lists %q as the server's, which the answer no longer holds: drop it (%s)", s, div.why)
				}
				want = slices.Delete(want, i, i+1)
			}
			for _, s := range want {
				if jobnameCodeOf(s) == "" {
					t.Fatalf("the answer holds %q, a sentence jobnameCodes does not map to an ID", s)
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
				if code := jobnameCodeOf(e.Msg); e.Code != code {
					t.Errorf("errors[%d] %q has code %q, want %q (SPEC §5.4)", i, e.Msg, e.Code, code)
				}
				if e.Pos.File != rootFile || e.Pos.Line == 0 {
					t.Errorf("errors[%d] %q is positioned at %q, want a line of %s", i, e.Msg, e.Pos.String(), rootFile)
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
				t.Errorf("errors with --allow-unknown-keys (-want +glci):\n%s\nthe flag lowers an unknown key only; cfg.jobname stays an error (SPEC §9.8)", diff)
			}
			if diff := cmp.Diff(laxWarns, diagMessages(lax.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings with --allow-unknown-keys (-want +glci):\n%s", diff)
			}
		})
	}
}

func countIn(list, texts []string) int {
	rest := slices.Clone(list)
	n := 0
	for _, s := range texts {
		if i := slices.Index(rest, s); i >= 0 {
			rest = slices.Delete(rest, i, i+1)
			n++
		}
	}

	return n
}

func TestJobnameLengthCasesCountRunes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		runes     int
		multibyte bool
		hidden    bool
		valid     bool
	}{
		{name: "09_cyrillic_255", runes: 255, multibyte: true, valid: true},
		{name: "10_cyrillic_256", runes: 256, multibyte: true, valid: false},
		{name: "11a_ascii_255", runes: 255, valid: true},
		{name: "11b_ascii_256", runes: 256, valid: false},
		{name: "17_hidden_256", runes: 256, hidden: true, valid: true},
	}

	cases := loadLintCases(t, jobnameCasesDir)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			i := slices.IndexFunc(cases, func(tc lintCase) bool { return tc.name == tt.name })
			if i < 0 {
				t.Fatalf("%s is not a case of %s", tt.name, jobnameCasesDir)
			}
			tc := cases[i]

			first, _, _ := bytes.Cut(tc.input, []byte("\n"))
			name, ok := strings.CutSuffix(string(first), ":")
			if !ok {
				t.Fatalf("the first line of input.yml is not a bare key: %.40q", first)
			}
			if got := utf8.RuneCountInString(name); got != tt.runes {
				t.Errorf("the name has %d characters, want %d", got, tt.runes)
			}
			if tt.multibyte && len(name) <= 255 {
				t.Errorf("the name is %d bytes; a multibyte case must exceed 255 bytes to tell characters from bytes", len(name))
			}
			if got := strings.HasPrefix(name, "."); got != tt.hidden {
				t.Errorf("hidden = %v, want %v", got, tt.hidden)
			}
			if tc.oracle.Response.Valid != tt.valid {
				t.Errorf("oracle valid = %v, want %v: the answer no longer says what this case is for", tc.oracle.Response.Valid, tt.valid)
			}

			st, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{})
			var jobname []string
			for _, e := range st.Diag.Errs {
				if e.Code == "cfg.jobname" {
					jobname = append(jobname, e.Msg)
				}
			}
			if wantFinding := !tt.valid; (len(jobname) > 0) != wantFinding {
				t.Errorf("cfg.jobname findings %q, want a finding = %v (%d characters, %d bytes)", jobname, wantFinding, tt.runes, len(name))
			}
		})
	}
}

func TestJobnameSimulatedIsASubsetOfStatic(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, jobnameCasesDir)
	subset, fewer := 0, 0
	for _, tc := range cases {
		sim := loadSimulated(t, jobnameCasesDir, tc.name)

		if sim.Signature.Instance.Version != tc.oracle.Signature.Instance.Version {
			t.Errorf("%s: simulated answer taken on %s, static on %s; the two modes are compared on one instance",
				tc.name, sim.Signature.Instance.Version, tc.oracle.Signature.Instance.Version)

			continue
		}
		var req struct {
			Content string `json:"content"`
			DryRun  bool   `json:"dry_run"`
		}
		if err := json.Unmarshal(sim.Request, &req); err != nil {
			t.Fatalf("%s/oracle-simulated.json request: %v", tc.name, err)
		}
		if !req.DryRun {
			t.Errorf("%s: oracle-simulated.json was not taken with dry_run: true", tc.name)
		}
		if req.Content != string(tc.input) {
			t.Errorf("%s: the simulated request is not input.yml byte for byte", tc.name)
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
			t.Logf("%s: simulated keeps %d of %d static errors", tc.name, len(ss.Errors), len(st.Errors))
		}
	}
	t.Logf("%d/%d cases: simulated errors a subset of static, %d of them strictly fewer", subset, len(cases), fewer)
}

func loadSimulated(t *testing.T, dir, name string) lintOracle {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(dir), name, "oracle-simulated.json"))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var o lintOracle
	if err := dec.Decode(&o); err != nil {
		t.Fatalf("%s/oracle-simulated.json: %v", name, err)
	}
	if o.Signature.Case != name || o.Signature.Ref != "ci/lint" {
		t.Fatalf("%s/oracle-simulated.json is signed for case %q, ref %q", name, o.Signature.Case, o.Signature.Ref)
	}

	return o
}
