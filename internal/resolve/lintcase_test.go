package resolve_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kirg0/glci/internal/gitlabver"
)

type lintOracle struct {
	Signature struct {
		Case     string `json:"case"`
		Ref      string `json:"ref"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	Request  json.RawMessage `json:"request"`
	Status   int             `json:"status"`
	Response struct {
		Valid      bool     `json:"valid"`
		Errors     []string `json:"errors"`
		Warnings   []string `json:"warnings"`
		MergedYAML string   `json:"merged_yaml"`
		Includes   []any    `json:"includes"`
		Message    string   `json:"message"`
	} `json:"response"`
	Pending string `json:"pending"`
}

type lintCase struct {
	name   string
	input  []byte
	oracle lintOracle
}

func loadLintCases(t *testing.T, dir string) []lintCase {
	t.Helper()

	entries, err := os.ReadDir(filepath.FromSlash(dir))
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}
	var cases []lintCase
	for _, d := range entries {
		if !d.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(dir), d.Name(), "oracle.json"))
		if errors.Is(err, fs.ErrNotExist) {
			var awaiting lintOracle
			awaiting.Signature.Case = d.Name()
			awaiting.Signature.Ref = "ci/lint"
			awaiting.Pending = "TODO: oracle: the answer of the instance is not taken yet"
			cases = append(cases, lintCase{name: d.Name(), input: readLintInput(t, dir, d.Name()), oracle: awaiting})

			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", d.Name(), err)
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		// A misspelled "pending" ignored would run a case meant to be skipped
		dec.DisallowUnknownFields()
		var o lintOracle
		if err := dec.Decode(&o); err != nil {
			t.Fatalf("%s/oracle.json: %v", d.Name(), err)
		}
		if o.Signature.Case != d.Name() {
			t.Fatalf("%s/oracle.json is signed for case %q", d.Name(), o.Signature.Case)
		}
		if o.Signature.Ref != "ci/lint" {
			t.Fatalf("%s/oracle.json is signed for ref %q, want ci/lint: level 1 of SPEC §18.1", d.Name(), o.Signature.Ref)
		}
		cases = append(cases, lintCase{name: d.Name(), input: readLintInput(t, dir, d.Name()), oracle: o})
	}
	if len(cases) == 0 {
		t.Fatalf("%s holds no cases", dir)
	}

	return cases
}

func readLintInput(t *testing.T, dir, name string) []byte {
	t.Helper()

	src, err := os.ReadFile(filepath.Join(filepath.FromSlash(dir), name, "input.yml"))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}

	return src
}

// OracleInstance, not LatestKnown: a golden can only come from the pinned instance (ADR-0082)
func signedByOracleInstance(t *testing.T, tc lintCase) bool {
	t.Helper()

	v, err := gitlabver.Parse(tc.oracle.Signature.Instance.Version)
	if err != nil {
		t.Fatalf("%s: signature version %q: %v", tc.name, tc.oracle.Signature.Instance.Version, err)
	}

	return v.String() == gitlabver.OracleInstance().String()
}

// Static ci/lint repeats a sentence (a Hash validated twice, an inherited node once per job, two blank names printed alike), simulated says it once: ADR-0206
func distinctTexts(texts []string) []string {
	seen := make(map[string]bool, len(texts))
	var out []string
	for _, s := range texts {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}

	return out
}

const typedOracleRoot = "../../testdata/typed"

// Ratchet: growth needs each new repeat to be one of the mechanisms of distinctTexts
const collapsedServerRepeats = 37

func TestServerRepeatsAreCollapsedInAKnownNumberOfAnswers(t *testing.T) {
	t.Parallel()

	sets, err := os.ReadDir(filepath.FromSlash(typedOracleRoot))
	if err != nil {
		t.Fatalf("reading %s: %v", typedOracleRoot, err)
	}
	total, answers := 0, 0
	for _, set := range sets {
		if !set.IsDir() {
			continue
		}
		dir := typedOracleRoot + "/" + set.Name()
		var collapsed []string
		for _, tc := range loadLintCases(t, dir) {
			answers++
			if !oncePerItem(tc.name) && !slices.Equal(distinctTexts(tc.oracle.Response.Errors), tc.oracle.Response.Errors) {
				collapsed = append(collapsed, tc.name)
			}
		}
		if len(collapsed) > 0 {
			t.Logf("%s: %d answer(s) with repeats collapsed: %v", set.Name(), len(collapsed), collapsed)
		}
		total += len(collapsed)
	}
	t.Logf("%d/%d answers of %s hold an exact repeat, collapsed to one", total, answers, typedOracleRoot)
	if total != collapsedServerRepeats {
		t.Errorf("%d answers hold an exact repeat, the ratchet says %d: name the mechanism of the new ones (distinctTexts) and change the constant in one diff",
			total, collapsedServerRepeats)
	}
}
