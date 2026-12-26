package resolve_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/rules"
)

var inputsTypedGroups = []string{"inputs", "limits"}

type inputsDivergence struct {
	glciSays  []string
	glciWarns []string
	tail      int
	why       string
}

var knownInputsTypedDivergences = map[string]inputsDivergence{}

// Ratchet: changes with knownInputsTypedDivergences in one diff; growth moves the border
const inputsTypedDivergenceRatchet = 0

type inputsTypedCase struct {
	key    string
	input  []byte
	answer *includeAnswerFile
}

func loadInputsTypedCases(t *testing.T) []inputsTypedCase {
	t.Helper()

	var cases []inputsTypedCase
	for _, group := range inputsTypedGroups {
		root := filepath.Join("..", "..", "testdata", "typed", group)
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatalf("reading %s: %v", root, err)
		}
		for _, d := range entries {
			if !d.IsDir() {
				continue
			}
			dir := filepath.Join(root, d.Name())
			input, err := os.ReadFile(filepath.Join(dir, "input.yml"))
			if err != nil {
				t.Fatalf("%s/%s: %v", group, d.Name(), err)
			}
			cases = append(cases, inputsTypedCase{key: group + "/" + d.Name(), input: input, answer: readIncludeAnswer(t, dir)})
		}
	}
	if len(cases) == 0 {
		t.Fatal("testdata/typed/inputs and testdata/typed/limits hold no cases")
	}

	return cases
}

func resolveInputsCase(t *testing.T, tc inputsTypedCase) (*resolve.State, *seamSnapshot) {
	t.Helper()

	target, _ := gitlabver.Resolve(gitlabver.Sources{Flag: gitlabver.OracleInstance().String()})
	if target.Version.String() != gitlabver.OracleInstance().String() {
		t.Fatalf("target = %s, want the oracle instance %s", target.Version, gitlabver.OracleInstance())
	}
	st := &resolve.State{
		File:   rootFile,
		Source: tc.input,
		Prov:   provenance.NewBuilder(),
		Target: target,
	}
	snap := &seamSnapshot{at: resolve.PhaseReference}
	phases := realPhases()
	phases[2] = resolve.NewIncludePhase(resolve.NewLocalLoader(repo(t, nil)), nil, resolve.IncludeVariables{Exists: func() *rules.Exists { return rules.NewExists(fakeTree{}, "") }}, resolve.WithProject(includeProjectFake{}))
	mustPipeline(t, resolve.PipelineOptions{Phases: phases, Hooks: []resolve.Hook{snap}}).Run(context.Background(), st)

	return st, snap
}

func TestInputsAgainstTheOracle(t *testing.T) {
	t.Parallel()

	cases := loadInputsTypedCases(t)
	if len(knownInputsTypedDivergences) != inputsTypedDivergenceRatchet {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(knownInputsTypedDivergences), inputsTypedDivergenceRatchet)
	}
	for key, div := range knownInputsTypedDivergences {
		if !slices.ContainsFunc(cases, func(tc inputsTypedCase) bool { return tc.key == key }) {
			t.Errorf("divergence listed for %q, which is not a case of testdata/typed/inputs or testdata/typed/limits", key)
		}
		if div.tail == 0 || div.why == "" {
			t.Errorf("divergence %q carries no tail or no reason", key)
		}
	}
	awaiting, applicable := 0, 0
	for _, tc := range cases {
		switch {
		case tc.answer == nil:
			awaiting++
		case includeInstanceSigned(t, tc.answer.Signature.Instance.Version):
			applicable++
		}
	}
	t.Logf("%d/%d inputs and limits cases applicable on oracle instance %s, %d awaiting the oracle, %d known divergence(s)",
		applicable, len(cases), gitlabver.OracleInstance(), awaiting, len(knownInputsTypedDivergences))

	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			t.Parallel()

			if tc.answer == nil {
				t.Skip("TODO: oracle: testdata/typed/" + tc.key + " has no oracle.json yet")
			}
			if !includeInstanceSigned(t, tc.answer.Signature.Instance.Version) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable",
					tc.answer.Signature.Instance.Version, gitlabver.OracleInstance())
			}

			st, snap := resolveInputsCase(t, tc)
			if tc.answer.Status == 500 {
				if st.Diag.IsEmpty() {
					t.Errorf("the server answered 500 and glci says nothing: a 500 is a blocking diagnostic of glci (tail 600)")
				}

				return
			}
			if tc.answer.Status != 0 {
				t.Fatalf("answer status %d: only 500 is recorded", tc.answer.Status)
			}
			var verdict includeVerdict
			if err := json.Unmarshal(tc.answer.Response, &verdict); err != nil {
				t.Fatalf("response of %s: %v", tc.key, err)
			}

			got := serverTexts(st.Diag)
			want := distinctTexts(verdict.Errors)
			div, diverges := knownInputsTypedDivergences[tc.key]
			if diverges {
				if diff := cmp.Diff(div.glciSays, got, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("glci no longer says what the divergence of tail %d pins (-pinned +glci):\n%s", div.tail, diff)
				}
				gotWarns := oracleWarnings(st.Warnings)
				if diff := cmp.Diff(div.glciWarns, gotWarns, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("glci warnings no longer say what the divergence of tail %d pins (-pinned +glci):\n%s", div.tail, diff)
				}
				if slices.Equal(want, got) && slices.Equal(verdict.Warnings, gotWarns) {
					t.Errorf("glci says what the server says: drop the divergence of tail %d and close it (%s)", div.tail, div.why)
				}

				return
			}
			if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors (-oracle +glci):\n%s", diff)
			}
			if verdict.Valid {
				if snap.err != nil {
					t.Fatalf("render: %v", snap.err)
				}
				merged := typedLines(t, "snapshot", snap.doc)
				if diff := cmp.Diff(typedLines(t, "merged_yaml", []byte(verdict.MergedYAML)), merged, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("merged form (-merged_yaml +snapshot):\n%s", diff)
				}
			}
			if empty := st.Diag.IsEmpty(); empty != verdict.Valid {
				t.Errorf("no errors = %v, oracle valid = %v", empty, verdict.Valid)
			}
			if diff := cmp.Diff(verdict.Warnings, oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}
		})
	}
}
