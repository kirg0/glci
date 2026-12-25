package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/testfs"
)

const inputsProbesDir = "../../testdata/inputs/oracle/level2"

var inputsProbeCases = []string{
	"api.01_root_nospec_one_input",
	"api.02_root_spec_four_invalid",
	"api.03_root_spec_unknown_inputs",
	"api.04_root_spec_21_inputs",
}

type inputsProbeDivergence struct {
	glciSays string
	tail     int
	why      string
}

var knownInputsProbeDivergences = map[string]inputsProbeDivergence{
	"api.02_root_spec_four_invalid": {
		glciSays: "--input gives input \"a\" a value that is not a number, --input gives input \"b\" a value that is not a number, " +
			"--input gives input \"c\" a value that is not a number, --input gives input \"d\" a value that is not a number",
		tail: 508,
		why:  "glci words each wrong value its own way and lists all four, the server gives the first three in its words",
	},
	"api.04_root_spec_21_inputs": {
		glciSays: "",
		tail:     508,
		why:      "glci takes 21 values, the server refuses more than 20 inputs of POST /pipeline before it reads the configuration",
	},
}

// Ratchet: changes with knownInputsProbeDivergences in one diff; growth moves the border
const inputsProbeDivergenceRatchet = 2

const inputsProbeServerRefusal = "GitLab refuses the pipeline: "

type inputsProbeGolden struct {
	Signature struct {
		Case     string `json:"case"`
		Source   string `json:"source"`
		Ref      string `json:"ref"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	Refusal *struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"refusal"`
	Jobs []struct {
		Name string `json:"name"`
	} `json:"jobs"`
}

func readInputsProbeGolden(t *testing.T, name string) inputsProbeGolden {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(inputsProbesDir, name, "oracle-jobs.json"))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var golden inputsProbeGolden
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("%s/oracle-jobs.json: %v", name, err)
	}

	return golden
}

func readInputsProbeInputs(t *testing.T, name string) (values map[string]any, order []string) {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(inputsProbesDir, name, "pipeline-inputs.json"))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("%s/pipeline-inputs.json does not open with an object: %v %v", name, tok, err)
	}
	values = map[string]any{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			t.Fatalf("%s/pipeline-inputs.json: %v", name, err)
		}
		var value any
		if err := dec.Decode(&value); err != nil {
			t.Fatalf("%s/pipeline-inputs.json: %v", name, err)
		}
		values[key.(string)] = value
		order = append(order, key.(string))
	}
	if _, err := dec.Token(); err != nil && err != io.EOF {
		t.Fatalf("%s/pipeline-inputs.json: %v", name, err)
	}

	return values, order
}

func glciInputsProbe(t *testing.T, name string) (refused bool, says string) {
	t.Helper()

	values, order := readInputsProbeInputs(t, name)
	root := testfs.TempDir(t)
	if err := copyVarsProbeInput(filepath.Join(inputsProbesDir, name, "input"), root); err != nil {
		t.Fatalf("copy %s: %v", name, err)
	}
	commitVarsProbeTree(t, root)

	res, err := app.List(t.Context(), app.LintOptions{
		File:        ".gitlab-ci.yml",
		Root:        root,
		Inputs:      values,
		InputsOrder: order,
		ProfileInput: app.ProfileInput{
			Profile: "default",
			Source:  "api",
			Ref:     "main",
		},
	}, events.NewEmitter(varsProbeSink{}, nil))
	if err != nil {
		t.Fatalf("app.List: %v", err)
	}

	var texts []string
	for _, e := range res.Diags.Errs {
		if text, ok := strings.CutPrefix(e.Hint, inputsProbeServerRefusal); ok {
			texts = append(texts, text)

			continue
		}
		texts = append(texts, e.Msg)
	}

	return res.Failed(), strings.Join(texts, ", ")
}

func TestInputsProbes(t *testing.T) {
	t.Parallel()

	if len(knownInputsProbeDivergences) != inputsProbeDivergenceRatchet {
		t.Fatalf("%d known divergences listed, the ratchet says %d: change both in one diff",
			len(knownInputsProbeDivergences), inputsProbeDivergenceRatchet)
	}
	var compared, mismatched, skipped atomic.Int64
	t.Cleanup(func() {
		fmt.Printf("inputs probes: %d/%d cases, %d mismatches (%d skipped), %d known divergence(s)\n",
			compared.Load(), len(inputsProbeCases), mismatched.Load(), skipped.Load(), len(knownInputsProbeDivergences))
	})

	for _, name := range inputsProbeCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			golden := readInputsProbeGolden(t, name)
			if golden.Signature.Case != name {
				t.Fatalf("the golden of %s is signed for case %q", name, golden.Signature.Case)
			}
			signed, err := gitlabver.Parse(golden.Signature.Instance.Version)
			if err != nil {
				t.Fatalf("%s: signature version %q: %v", name, golden.Signature.Instance.Version, err)
			}
			if signed.String() != gitlabver.OracleInstance().String() {
				skipped.Add(1)
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable", signed, gitlabver.OracleInstance())
			}
			if golden.Refusal == nil || golden.Refusal.Reason != "config_error" {
				t.Fatalf("%s: the golden is not a config_error refusal: %+v", name, golden.Refusal)
			}
			if len(golden.Jobs) != 0 {
				t.Fatalf("%s: a refused pipeline lists %d jobs", name, len(golden.Jobs))
			}
			want := strings.TrimPrefix(golden.Refusal.Message, "`.gitlab-ci.yml`: ")

			refused, says := glciInputsProbe(t, name)
			compared.Add(1)
			div, known := knownInputsProbeDivergences[name]
			if !known {
				if !refused || says != want {
					mismatched.Add(1)
					t.Errorf("refused = %v, glci says %q, the server refuses with %q", refused, says, want)
				}

				return
			}
			if refused && says == want {
				t.Errorf("glci answers like the instance: drop the divergence of tail %d (%s)", div.tail, div.why)
			}
			if diff := cmp.Diff(div.glciSays, says); diff != "" {
				t.Errorf("what glci says (-pinned +now), tail %d:\n%s", div.tail, diff)
			}
		})
	}
}

func TestEveryInputsProbeCaseIsListed(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(inputsProbesDir)
	if err != nil {
		t.Fatalf("read %s: %v", inputsProbesDir, err)
	}
	var onDisk []string
	for _, e := range entries {
		if e.IsDir() {
			onDisk = append(onDisk, e.Name())
		}
	}
	slices.Sort(onDisk)
	if diff := cmp.Diff(inputsProbeCases, onDisk); diff != "" {
		t.Errorf("inputsProbeCases and the directories of %s (-listed +disk):\n%s", inputsProbesDir, diff)
	}
	for name := range knownInputsProbeDivergences {
		if !slices.Contains(inputsProbeCases, name) {
			t.Errorf("divergence listed for %q, which is not in inputsProbeCases", name)
		}
	}
	for _, name := range inputsProbeCases {
		for _, file := range []string{"input/.gitlab-ci.yml", "oracle-jobs.json", "pipeline-inputs.json"} {
			if _, err := os.Stat(filepath.Join(inputsProbesDir, name, filepath.FromSlash(file))); err != nil {
				t.Errorf("case %s: %v", name, err)
			}
		}
	}
	fmt.Printf("inputs probe corpus: %d cases\n", len(inputsProbeCases))
}
