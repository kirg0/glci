package resolve_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/gitlabver"
)

const needsCasesDir = "../../testdata/resolve"

type needsOracleAnswer struct {
	Signature struct {
		Case     string `json:"case"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	ResponseStatic    needsOracleVerdict `json:"response_static"`
	ResponseSimulated needsOracleVerdict `json:"response_simulated"`
}

type needsOracleErrors struct {
	Signature struct {
		Case     string `json:"case"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	Static    needsOracleVerdict `json:"static"`
	Simulated needsOracleVerdict `json:"simulated"`
}

type needsOracleVerdict struct {
	Errors   []string `json:"errors"`
	Warnings []string `json:"warnings"`
}

func decodeOracleFile(t *testing.T, path string, v any) {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(v); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
}

func keyLine(src []byte, name string) int {
	for i, line := range strings.Split(string(src), "\n") {
		if strings.TrimRight(line, "\r") == name+":" {
			return i + 1
		}
	}

	return 0
}

func TestNeedsForwardAgainstTheOracle(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		needer string
		notes  []string
	}{
		{name: "needs.same-stage"},
		{name: "neg.needs-forward", needer: "build"},
		{name: "neg.needs-forward-optional", needer: "build"},
		{name: "neg.needs-two-jobs", needer: "b", notes: []string{"stages: stage build is declared but no job uses it"}},
		{name: "neg.needs-two-in-one", needer: "build"},
		{name: "neg.needs-dup-and-undefined", needer: "test"},
		{name: "neg.needs-forward-and-cycle", needer: "build"},
		{name: "neg.needs-parallel", needer: "test"},
		{name: "neg.needs-matrix", needer: "test"},
		{name: "neg.needs-rules-after-job", needer: "a"},
		{name: "neg.needs-target-undeclared-stage", needer: "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := filepath.FromSlash(needsCasesDir + "/" + tc.name)
			var o needsOracleAnswer
			decodeOracleFile(t, filepath.Join(dir, "oracle.json"), &o)
			if o.Signature.Case != tc.name {
				t.Fatalf("oracle.json is signed for case %q", o.Signature.Case)
			}
			v, err := gitlabver.Parse(o.Signature.Instance.Version)
			if err != nil {
				t.Fatalf("signature version %q: %v", o.Signature.Instance.Version, err)
			}
			if !v.Equal(gitlabver.OracleInstance()) {
				t.Skipf("answer taken on %s, the oracle instance is %s: not applicable (ADR-0082)", v, gitlabver.OracleInstance())
			}
			if diff := cmp.Diff(o.ResponseStatic.Errors, o.ResponseSimulated.Errors, cmpopts.EquateEmpty()); diff != "" {
				t.Fatalf("the two answers disagree (-static +simulated):\n%s\na config-scoped error is the same in both", diff)
			}
			want := o.ResponseStatic

			var oe needsOracleErrors
			errorsPath := filepath.Join(dir, "oracle-errors.json")
			switch _, err := os.Stat(errorsPath); {
			case err == nil:
				decodeOracleFile(t, errorsPath, &oe)
				if oe.Signature.Case != tc.name || oe.Signature.Instance.Version != o.Signature.Instance.Version {
					t.Fatalf("oracle-errors.json is signed for %q on %s, oracle.json for %q on %s",
						oe.Signature.Case, oe.Signature.Instance.Version, tc.name, o.Signature.Instance.Version)
				}
				for _, side := range []needsOracleVerdict{oe.Static, oe.Simulated} {
					if diff := cmp.Diff(want.Errors, side.Errors, cmpopts.EquateEmpty()); diff != "" {
						t.Fatalf("oracle-errors.json disagrees with oracle.json (-oracle.json +oracle-errors.json):\n%s", diff)
					}
				}
			case errors.Is(err, fs.ErrNotExist):
				if len(want.Errors) != 0 {
					t.Fatalf("the oracle refused the case and oracle-errors.json is missing")
				}
			default:
				t.Fatalf("stat %s: %v", errorsPath, err)
			}

			src, err := os.ReadFile(filepath.Join(dir, "input", ".gitlab-ci.yml"))
			if err != nil {
				t.Fatalf("read input: %v", err)
			}
			upstream := make([]graphDiagWant, 0, len(want.Errors))
			for _, msg := range want.Errors {
				upstream = append(upstream, graphDiagWant{Code: "cfg.needs", Msg: msg})
			}
			st, diags := graphInPipeline(t, graphCase{Name: tc.name, Src: string(src), Upstream: &upstream})
			if st.Graph == nil {
				t.Error("State.Graph is nil; a refused need does not cancel the graph of the profile")
			}

			if diff := cmp.Diff(want.Errors, diagMessages(st.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors (-oracle +glci):\n%s", diff)
			}
			if !diags.IsEmpty() {
				t.Errorf("phase 12 said the verdict again: %v (ADR-0194 - the static half is phase 8's)", diagMessages(diags))
			}
			if diff := cmp.Diff(append(slices.Clone(want.Warnings), tc.notes...), diagMessages(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}

			line := 0
			if tc.needer != "" {
				line = keyLine(src, tc.needer)
				if line == 0 {
					t.Fatalf("the input has no top-level key %q", tc.needer)
				}
			}
			for i, e := range st.Diag.Errs {
				if e.Code != "cfg.needs" {
					t.Errorf("errors[%d] %q has code %q, want cfg.needs (SPEC §5.4, ADR-0043)", i, e.Msg, e.Code)
				}
				if spec, ok := check.Find(check.ID(e.Code)); !ok || spec.Severity != check.SeverityBlock {
					t.Errorf("errors[%d] %q: %s is not a Block check of the catalog (ADR-0043: a constant Block)", i, e.Msg, e.Code)
				}
				if e.Pos.File != rootFile || e.Pos.Line != line {
					t.Errorf("errors[%d] %q is positioned at %q, want %s:%d - the job %q", i, e.Msg, e.Pos.String(), rootFile, line, tc.needer)
				}
			}
		})
	}
}
