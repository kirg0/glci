package resolve_test

import (
	"regexp"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

const cachekeyCasesDir = "../../testdata/typed/cachekey"

var cachekeyCodes = []struct {
	pattern *regexp.Regexp
	code    string
}{
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):cache:key config cannot contain the "/" character$`), "cfg.cachekey"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):cache:key config cannot be "\." or "\.\."$`), "cfg.cachekey"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):cache:key should be a hash, a string or a symbol$`), "cfg.cachekey"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):cache:key config contains unknown keys: .+$`), "cfg.schema"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):cache:key config must use exactly one of these keys: files, files_commits$`), "cfg.cachekey"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):cache:key:files config has too many items \(maximum is 2\)$`), "cfg.cachekey"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):cache:key:files config requires at least 1 item$`), "cfg.cachekey"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):cache:key:prefix config cannot contain the "/" character$`), "cfg.cachekey"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):cache:key:prefix config should be a string or symbol$`), "cfg.cachekey"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):cache:key:files_commits config has too many items \(maximum is 2\)$`), "cfg.cachekey"},
	{regexp.MustCompile(`^(?:jobs:)?(?P<job>[^:]+):cache:key:files_commits config requires at least 1 item$`), "cfg.cachekey"},
	{regexp.MustCompile(`^(?P<job>)cache:key config cannot contain the "/" character$`), "cfg.cachekey"},
	{regexp.MustCompile(`^(?P<job>)cache:key config cannot be "\." or "\.\."$`), "cfg.cachekey"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+) config contains unknown keys: .+$`), "cfg.schema"},
	{regexp.MustCompile(`^jobs:(?P<job>[^:]+) when should be one of: .+$`), "cfg.schema"},
}

func cachekeyCodeOf(text string) (code, job string) {
	for _, c := range cachekeyCodes {
		if m := c.pattern.FindStringSubmatch(text); m != nil {
			return c.code, m[c.pattern.SubexpIndex("job")]
		}
	}

	return "", ""
}

var cachekeyDivergences = map[string]jobnameDivergence{}

// Ratchet: changes with cachekeyDivergences in one diff; growth moves the border
const knownCachekeyDivergences = 0

func TestCachekeyAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, cachekeyCasesDir)
	if len(cachekeyDivergences) != knownCachekeyDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(cachekeyDivergences), knownCachekeyDivergences)
	}
	for name := range cachekeyDivergences {
		if !slices.ContainsFunc(cases, func(tc lintCase) bool { return tc.name == name }) {
			t.Errorf("divergence listed for %q, which is not a case of %s", name, cachekeyCasesDir)
		}
	}
	applicable := 0
	for _, tc := range cases {
		if tc.oracle.Pending == "" && signedByOracleInstance(t, tc) {
			applicable++
		}
	}
	t.Logf("%d/%d cachekey cases applicable on oracle instance %s, %d known divergence(s)",
		applicable, len(cases), gitlabver.OracleInstance(), len(cachekeyDivergences))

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

			div, diverges := cachekeyDivergences[tc.name]
			want := distinctTexts(tc.oracle.Response.Errors)
			for _, s := range div.serverOnly {
				i := slices.Index(want, s)
				if i < 0 {
					t.Fatalf("divergence lists %q as the server's, which the answer no longer holds: drop it (%s)", s, div.why)
				}
				want = slices.Delete(want, i, i+1)
			}
			for _, s := range want {
				if code, _ := cachekeyCodeOf(s); code == "" {
					t.Fatalf("the answer holds %q, a sentence cachekeyCodes does not map to an ID", s)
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
			if len(div.serverOnly) > 0 {
				rest := slices.Clone(said)
				for _, s := range want {
					if i := slices.Index(rest, s); i >= 0 {
						rest = slices.Delete(rest, i, i+1)
					}
				}
				if countIn(rest, div.serverOnly) == len(div.serverOnly) {
					t.Errorf("glci now says every text the divergence lists as the server's: the divergence is gone, drop it and close tail %d", div.tail)
				}
			}
			if !diverges {
				if empty := st.Diag.IsEmpty(); empty != tc.oracle.Response.Valid {
					t.Errorf("no errors = %v, oracle valid = %v", empty, tc.oracle.Response.Valid)
				}
			}
			for i, e := range st.Diag.Errs {
				code, job := cachekeyCodeOf(e.Msg)
				if code == "" {
					if e.Code == "cfg.cachekey" {
						t.Errorf("errors[%d] %q is cfg.cachekey and no sentence of cachekeyCodes", i, e.Msg)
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
					job = "cache"
				}
				if !positionedIn(tc.input, job, e.Pos.Line) || e.Pos.File != rootFile {
					t.Errorf("errors[%d] %q is positioned at %q, want %s within the key %q",
						i, e.Msg, e.Pos.String(), rootFile, job)
				}
			}
			if diff := cmp.Diff(tc.oracle.Response.Warnings, oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}
			if diverges && len(div.serverOnly)+len(div.glciOnly) == 0 {
				t.Errorf("divergence of %q lists no text: drop it", tc.name)
			}

			lax, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{AllowUnknownKeys: true})
			if diff := cmp.Diff(cachekeyErrors(st.Diag.Errs), cachekeyErrors(lax.Diag.Errs), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("cfg.cachekey errors with --allow-unknown-keys (-strict +lax):\n%s\nthe flag lowers an unknown key only (SPEC §9.8)", diff)
			}
		})
	}
}

func cachekeyErrors(l []errs.Error) []string {
	var out []string
	for _, e := range l {
		if e.Code == "cfg.cachekey" {
			out = append(out, e.Msg)
		}
	}

	return out
}

func TestCachekeyNotAskedOfATemplate(t *testing.T) {
	t.Parallel()

	for _, tc := range loadLintCases(t, cachekeyCasesDir) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			st, _ := resolveThroughTyped(t, tc.input, resolve.TypedPhaseOptions{AsTemplate: true})
			for _, e := range st.Diag.Errs {
				if e.Code == "cfg.cachekey" {
					t.Errorf("under --as-template: %q under cfg.cachekey, want none", e.Msg)
				}
			}
			for _, e := range st.Warnings.Errs {
				if e.Code == "cfg.cachekey" {
					t.Errorf("under --as-template: warning %q under cfg.cachekey, want none", e.Msg)
				}
			}
		})
	}
}

func TestCachekeySimulatedIsASubsetOfStatic(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, cachekeyCasesDir)
	subset := 0
	var fewer []string
	for _, tc := range cases {
		sim := loadSimulated(t, cachekeyCasesDir, tc.name)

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
			fewer = append(fewer, tc.name)
			if !slices.Equal(ss.Errors, st.Errors[:1]) {
				t.Errorf("%s: simulated errors %q are not the first static error of %q (tail 200)", tc.name, ss.Errors, st.Errors)
			}
		}
	}
	wantFewer := []string{"13_key_hash_unknown", "21_default_cache_key_slash", "25_two_jobs_two_bad_keys",
		"31_key_unknown_only", "35_root_cache_key_slash", "36_root_cache_list_key_dot"}
	if diff := cmp.Diff(wantFewer, fewer); diff != "" {
		t.Errorf("cases where the simulated answer is shorter (-want +got):\n%s", diff)
	}
	t.Logf("%d/%d cases: simulated errors a subset of static, %d of them strictly fewer", subset, len(cases), len(fewer))
}

func TestCachekeyHashWithAnErrorOfItsOwnAsksNoChild(t *testing.T) {
	t.Parallel()

	const (
		filesBlank  = "jobs:j:cache:key:files config requires at least 1 item"
		prefixSlash = "jobs:j:cache:key:prefix config cannot contain the \"/\" character"
		unknownKey  = "jobs:j:cache:key config contains unknown keys: foo"
		oneOf       = "jobs:j:cache:key config must use exactly one of these keys: files, files_commits"
	)
	tests := []struct {
		name       string
		src        string
		strict     []string
		lax        []string
		childAsked bool
	}{
		{
			name:   "unknown key beside an empty files list and a bad prefix",
			src:    "j:\n  script: [echo]\n  cache:\n    key:\n      files: []\n      prefix: a/b\n      foo: x\n",
			strict: []string{unknownKey},
			lax:    []string{},
		},
		{
			name:   "both files and files_commits beside an empty list and a bad prefix",
			src:    "j:\n  script: [echo]\n  cache:\n    key:\n      files: []\n      files_commits: [b]\n      prefix: a/b\n",
			strict: []string{oneOf},
			lax:    []string{oneOf},
		},
		{
			name:       "control: a hash of known keys with the same children",
			src:        "j:\n  script: [echo]\n  cache:\n    key:\n      files: []\n      prefix: a/b\n",
			strict:     []string{filesBlank, prefixSlash},
			lax:        []string{filesBlank, prefixSlash},
			childAsked: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for mode, opts := range map[string]resolve.TypedPhaseOptions{
				"strict": {},
				"lax":    {AllowUnknownKeys: true},
			} {
				st, _ := resolveThroughTyped(t, []byte(tt.src), opts)
				got := diagMessages(st.Diag)
				slices.Sort(got)
				want := slices.Clone(tt.strict)
				if mode == "lax" {
					want = slices.Clone(tt.lax)
				}
				slices.Sort(want)
				if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("%s errors (-want +got):\n%s", mode, diff)
				}
				if !tt.childAsked && slices.ContainsFunc(got, func(s string) bool {
					return slices.Contains([]string{filesBlank, prefixSlash}, s)
				}) {
					t.Errorf("%s: a hash with an error of its own asked a child (ADR-0204)", mode)
				}
			}
		})
	}
}
