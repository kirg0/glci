package resolve_test

import (
	"context"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

const yamlCasesDir = "../../testdata/typed/yaml"

type yamlDivergence struct {
	tail   int
	errs   []string
	merged []string
}

func resolveYAMLCase(t *testing.T, src []byte) (*resolve.State, []string) {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{Flag: gitlabver.OracleInstance().String()})
	st := &resolve.State{
		File:   rootFile,
		Source: src,
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	snap := &seamSnapshot{at: resolve.PhaseReference}
	mustPipeline(t, resolve.PipelineOptions{Phases: realPhases(), Hooks: []resolve.Hook{snap}}).Run(context.Background(), st)
	if snap.err != nil && !st.Diag.IsEmpty() {
		return st, nil
	}
	if snap.err != nil {
		return st, []string{"render: " + snap.err.Error()}
	}

	return st, typedLines(t, "snapshot", snap.doc)
}

// Not report.Canon: it prints 5 and '5' alike, and a tag is what tells them apart
func typedLines(t *testing.T, name string, src []byte) []string {
	t.Helper()

	var doc any
	if _, err := yamlutil.DecodeLoaded(name, src, &doc); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if root, isMapping := doc.(map[string]any); doc == nil || isMapping && len(root) == 0 {
		return nil
	}

	return appendTypedLines(nil, "", doc)
}

func appendTypedLines(lines []string, path string, value any) []string {
	switch typed := value.(type) {
	case map[string]any:
		if len(typed) == 0 {
			return append(lines, path+" = {}")
		}
		for _, key := range slices.Sorted(maps.Keys(typed)) {
			lines = appendTypedLines(lines, path+"/"+key, typed[key])
		}

		return lines
	case []any:
		if len(typed) == 0 {
			return append(lines, path+" = []")
		}
		for i, item := range typed {
			lines = appendTypedLines(lines, fmt.Sprintf("%s/%d", path, i), item)
		}

		return lines
	case int64, uint64, *big.Int:
		return append(lines, fmt.Sprintf("%s = int %d", path, typed))
	default:
		return append(lines, fmt.Sprintf("%s = %T %v", path, typed, typed))
	}
}

// Ratchet: the cases compared by the class of the refusal alone, because glci words a syntax error its own way
const libyamlRefusalRatchet = 25

func libyamlRefusal(texts []string) bool {
	return len(texts) == 1 && slices.ContainsFunc([]string{
		"(<unknown>): did not find expected ",
		"(<unknown>): mapping keys are not allowed in this context at ",
		"(<unknown>): mapping values are not allowed in this context at ",
	}, func(class string) bool { return strings.HasPrefix(texts[0], class) })
}

func TestYAMLAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadLintCases(t, yamlCasesDir)
	if len(knownYAMLDivergences) != yamlDivergenceRatchet {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(knownYAMLDivergences), yamlDivergenceRatchet)
	}
	for name, div := range knownYAMLDivergences {
		if !slices.ContainsFunc(cases, func(tc lintCase) bool { return tc.name == name }) {
			t.Errorf("divergence listed for %q, which is not a case of %s", name, yamlCasesDir)
		}
		if yamlDivergenceReasons[div.tail] == "" {
			t.Errorf("divergence %q names tail %d, which has no reason", name, div.tail)
		}
	}
	byClass := 0
	for _, tc := range cases {
		if _, diverges := knownYAMLDivergences[tc.name]; !diverges && libyamlRefusal(distinctTexts(tc.oracle.Response.Errors)) {
			byClass++
		}
	}
	if byClass != libyamlRefusalRatchet {
		t.Errorf("%d cases are compared by the class of the refusal alone, the ratchet says %d: change both in one diff",
			byClass, libyamlRefusalRatchet)
	}
	t.Logf("%d yaml cases, %d known divergence(s), %d compared by class", len(cases), len(knownYAMLDivergences), byClass)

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

			st, merged := resolveYAMLCase(t, tc.input)
			got := serverTexts(st.Diag)
			if tc.oracle.Status == 500 {
				div, diverges := knownYAMLDivergences[tc.name]
				switch {
				case !diverges && st.Diag.IsEmpty():
					t.Error("the server answered 500 and glci says nothing: a 500 is a blocking diagnostic of glci (tail 600)")
				case diverges && !st.Diag.IsEmpty():
					t.Errorf("glci refuses what the server answers with 500: drop the divergence of tail %d", div.tail)
				case diverges:
					if diff := cmp.Diff(div.merged, merged, cmpopts.EquateEmpty()); diff != "" {
						t.Errorf("the snapshot is no longer what the divergence of tail %d pins (-pinned +glci):\n%s", div.tail, diff)
					}
				}

				return
			}

			want := distinctTexts(tc.oracle.Response.Errors)
			wantMerged := typedLines(t, "merged_yaml", []byte(tc.oracle.Response.MergedYAML))
			errsDiff := cmp.Diff(want, got, cmpopts.EquateEmpty())
			mergedDiff := cmp.Diff(wantMerged, merged, cmpopts.EquateEmpty())

			if div, diverges := knownYAMLDivergences[tc.name]; diverges {
				reason := yamlDivergenceReasons[div.tail]
				if errsDiff == "" && mergedDiff == "" {
					t.Errorf("glci says what the server says: drop the divergence of tail %d (%s)", div.tail, reason)
				}
				if diff := cmp.Diff(div.errs, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("glci no longer says what the divergence of tail %d pins (-pinned +glci):\n%s", div.tail, diff)
				}
				if diff := cmp.Diff(div.merged, merged, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("the snapshot is no longer what the divergence of tail %d pins (-pinned +glci):\n%s", div.tail, diff)
				}

				return
			}
			if libyamlRefusal(want) {
				if len(st.Diag.Errs) != 1 || st.Diag.Errs[0].Code != "cfg.yaml" || !strings.HasPrefix(st.Diag.Errs[0].Msg, "YAML syntax error: ") {
					t.Errorf("the server refuses the syntax with %q, glci says %v, want one cfg.yaml syntax error", want, st.Diag)
				}
			} else if errsDiff != "" {
				t.Errorf("errors (-oracle +glci):\n%s", errsDiff)
			}
			if mergedDiff != "" {
				t.Errorf("merged form at the %s seam (-merged_yaml +snapshot):\n%s", resolve.PhaseReference, mergedDiff)
			}
			if empty := st.Diag.IsEmpty(); empty != tc.oracle.Response.Valid {
				t.Errorf("no errors = %v, oracle valid = %v", empty, tc.oracle.Response.Valid)
			}
			if diff := cmp.Diff(distinctTexts(tc.oracle.Response.Warnings), oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}
		})
	}
}
