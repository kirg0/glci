package resolve_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

const varsNamesDir = "../../testdata/vars/oracle/level2"

var varsNameCases = []string{
	"push.workflow-name-255",
	"push.workflow-name-dollar",
	"push.workflow-name-spaces",
	"push.workflow-name-undef",
}

type varsNameDivergence struct {
	glciName string
	glciHas  bool
	tail     int
	why      string
}

var varsNameDivergences = map[string]varsNameDivergence{}

// Ratchet: changes with varsNameDivergences in one diff; growth moves the border
const knownVarsNameDivergences = 0

func TestWorkflowNameAgainstTheProbes(t *testing.T) {
	t.Parallel()

	if len(varsNameDivergences) != knownVarsNameDivergences {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(varsNameDivergences), knownVarsNameDivergences)
	}
	for _, name := range varsNameCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			raw, err := os.ReadFile(filepath.Join(varsNamesDir, name, "oracle-jobs.json"))
			if os.IsNotExist(err) {
				t.Skipf("TODO: oracle - %s has no golden yet", name)
			}
			if err != nil {
				t.Fatal(err)
			}
			var golden struct {
				Signature struct {
					Case     string `json:"case"`
					Instance struct {
						Version string `json:"version"`
					} `json:"instance"`
				} `json:"signature"`
				Pipeline *struct {
					Name *string `json:"name"`
				} `json:"pipeline"`
			}
			if err := json.Unmarshal(raw, &golden); err != nil {
				t.Fatalf("%s/oracle-jobs.json: %v", name, err)
			}
			if golden.Signature.Case != name || golden.Pipeline == nil {
				t.Fatalf("the golden of %s is signed for %q and carries pipeline %v", name, golden.Signature.Case, golden.Pipeline)
			}
			if golden.Signature.Instance.Version != gitlabver.OracleInstance().String() {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable",
					golden.Signature.Instance.Version, gitlabver.OracleInstance())
			}

			src, err := os.ReadFile(filepath.Join(varsNamesDir, name, "input", ".gitlab-ci.yml"))
			if err != nil {
				t.Fatal(err)
			}
			st, diags := runWorkflow(t, string(src), resolve.WorkflowOptions{})
			if !diags.IsEmpty() {
				t.Fatalf("phase 9: %v", diagMessages(diags))
			}
			gotName, gotHas := st.Workflow.Name, st.Workflow.HasName

			wantHas := golden.Pipeline.Name != nil
			wantName := ""
			if wantHas {
				wantName = *golden.Pipeline.Name
			}
			div, diverges := varsNameDivergences[name]
			if !diverges {
				if gotHas != wantHas || gotName != wantName {
					t.Errorf("pipeline name: glci %q (set %v), the instance %q (set %v)", gotName, gotHas, wantName, wantHas)
				}

				return
			}
			if gotHas == wantHas && gotName == wantName {
				t.Errorf("glci says what the instance says: drop the divergence of tail %d (%s)", div.tail, div.why)
			}
			if gotHas != div.glciHas || gotName != div.glciName {
				t.Errorf("glci names the pipeline %q (set %v), the divergence of tail %d pins %q and %v",
					gotName, gotHas, div.tail, div.glciName, div.glciHas)
			}
		})
	}
}
