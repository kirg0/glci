package resolve_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
)

const resolveCasesDir = "../../testdata/resolve"

const checkNoVisibleJob = "cfg.jobs"

const textNoVisibleJobVerdict = "jobs config should contain at least one visible job"

var noVisibleJobCases = []string{
	"novisible.no-jobs",
	"novisible.hidden-only",
	"novisible.hidden-workflow-false",
	"empty.mapping",
}

type resolveOracle struct {
	Signature struct {
		Case     string `json:"case"`
		Ref      string `json:"ref"`
		Instance struct {
			Version  string `json:"version"`
			Revision string `json:"revision"`
		} `json:"instance"`
		TakenAt string `json:"taken_at"`
	} `json:"signature"`
	RequestStatic     json.RawMessage `json:"request_static"`
	RequestSimulated  json.RawMessage `json:"request_simulated"`
	ResponseStatic    resolveAnswer   `json:"response_static"`
	ResponseSimulated resolveAnswer   `json:"response_simulated"`
}

type resolveAnswer struct {
	Valid      bool     `json:"valid"`
	Errors     []string `json:"errors"`
	Warnings   []string `json:"warnings"`
	MergedYAML *string  `json:"merged_yaml"`
	Includes   []any    `json:"includes"`
}

func loadResolveOracle(t *testing.T, name string) resolveOracle {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(resolveCasesDir), name, "oracle.json"))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var o resolveOracle
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		t.Fatalf("%s/oracle.json: %v", name, err)
	}
	if o.Signature.Case != name {
		t.Fatalf("%s/oracle.json is signed for case %q", name, o.Signature.Case)
	}

	return o
}

func readResolveCaseInput(t *testing.T, name string) []byte {
	t.Helper()

	src, err := os.ReadFile(filepath.Join(filepath.FromSlash(resolveCasesDir), name, "input", ".gitlab-ci.yml"))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}

	return src
}

// OracleInstance, not LatestKnown: that would make every golden inapplicable, ADR-0082
func signedByOracle(t *testing.T, name string, o resolveOracle) bool {
	t.Helper()

	v, err := gitlabver.Parse(o.Signature.Instance.Version)
	if err != nil {
		t.Fatalf("%s: signature version %q: %v", name, o.Signature.Instance.Version, err)
	}

	return v.String() == gitlabver.OracleInstance().String()
}

func TestNoVisibleJobAgainstTheOracle(t *testing.T) {
	t.Parallel()

	applicable := 0
	for _, name := range noVisibleJobCases {
		if signedByOracle(t, name, loadResolveOracle(t, name)) {
			applicable++
		}
	}
	t.Logf("%d/%d no-visible-job goldens applicable on oracle instance %s",
		applicable, len(noVisibleJobCases), gitlabver.OracleInstance())

	for _, name := range noVisibleJobCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			oracle := loadResolveOracle(t, name)
			if !signedByOracle(t, name, oracle) {
				t.Skipf("golden taken on %s, the oracle instance is %s: not applicable (ADR-0082)",
					oracle.Signature.Instance.Version, gitlabver.OracleInstance())
			}

			if diff := cmp.Diff(oracle.ResponseStatic.Errors, oracle.ResponseSimulated.Errors, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("the two modes of the golden disagree (-static +simulated):\n%s\n"+
					"the verdict is structural and must not depend on ref or dry_run", diff)
			}
			if want := []string{textNoVisibleJobVerdict}; !cmp.Equal(want, oracle.ResponseStatic.Errors) {
				t.Fatalf("the golden says %v, want exactly %v: the case no longer holds the verdict it was taken for",
					oracle.ResponseStatic.Errors, want)
			}
			if oracle.ResponseStatic.Valid || oracle.ResponseSimulated.Valid {
				t.Errorf("the golden says valid=%v/%v, want false in both modes",
					oracle.ResponseStatic.Valid, oracle.ResponseSimulated.Valid)
			}
			if oracle.ResponseSimulated.MergedYAML == nil {
				t.Errorf("the golden carries no merged_yaml: the server refuses the configuration and still " +
					"builds the tree, which is why dump keeps printing a document for these cases")
			}

			st, _ := resolveThroughTyped(t, readResolveCaseInput(t, name), resolve.TypedPhaseOptions{})

			if diff := cmp.Diff(oracle.ResponseStatic.Errors, diagMessages(st.Diag), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors (-oracle +glci):\n%s", diff)
			}
			// cfg.stages notes are glci's own, ci/lint has none: tail 163
			var serverWarnings errs.List
			for _, w := range st.Warnings.Errs {
				if w.Code != checkStagesCode {
					serverWarnings.Add(w)
				}
			}
			if diff := cmp.Diff(oracle.ResponseStatic.Warnings, diagMessages(serverWarnings), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("warnings (-oracle +glci):\n%s", diff)
			}
			if got := st.Diag.IsEmpty(); got != oracle.ResponseStatic.Valid {
				t.Errorf("no errors = %v, oracle valid = %v", got, oracle.ResponseStatic.Valid)
			}
			for i, e := range st.Diag.Errs {
				if e.Code != checkNoVisibleJob {
					t.Errorf("errors[%d] %q has code %q, want %q (SPEC §5.4)", i, e.Msg, e.Code, checkNoVisibleJob)
				}
				if e.Pos.File != rootFile {
					t.Errorf("errors[%d] %q is positioned at %q, want a position in %s", i, e.Msg, e.Pos.String(), rootFile)
				}
			}
		})
	}
}

func TestNoVisibleJobIsNotAskedOfATemplate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		src  []byte
		jobs []string
	}{
		{name: "hidden_only", src: readResolveCaseInput(t, "novisible.hidden-only"), jobs: []string{".hidden"}},
		{name: "hidden_under_a_false_workflow", src: readResolveCaseInput(t, "novisible.hidden-workflow-false"), jobs: []string{".hidden"}},
		{name: "no_jobs_at_all", src: readResolveCaseInput(t, "novisible.no-jobs")},
		{name: "blank_document", src: []byte("null\n")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			st, _ := resolveThroughTyped(t, tt.src, resolve.TypedPhaseOptions{AsTemplate: true})

			if !st.Diag.IsEmpty() {
				t.Errorf("errors under --as-template = %v, want none: hidden jobs are what a template is made of (SPEC §4.4)",
					diagMessages(st.Diag))
			}
			if diff := cmp.Diff(tt.jobs, st.Typed.Order, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("Pipeline.Order (-want +got):\n%s", diff)
			}

			plain, _ := resolveThroughTyped(t, tt.src, resolve.TypedPhaseOptions{})
			if diff := cmp.Diff([]string{textNoVisibleJobVerdict}, diagMessages(plain.Diag)); diff != "" {
				t.Errorf("errors without --as-template (-want +got):\n%s", diff)
			}
		})
	}
}

func TestEveryBlankDocumentIsRefusedAlike(t *testing.T) {
	t.Parallel()

	sources := []struct {
		name  string
		src   []byte
		notes []string
	}{
		{name: "null", src: []byte("null\n")},
		{name: "null_without_a_final_newline", src: []byte("null")},
		{name: "tilde", src: []byte("~\n")},
		{name: "false", src: []byte("false\n")},
		{name: "yaml11_no", src: []byte("no\n")},
		{name: "yaml11_off", src: []byte("off\n")},
		{name: "empty_quoted_string", src: []byte("''\n")},
		{name: "empty_flow_mapping", src: []byte("{}\n")},
		{name: "empty_flow_sequence", src: []byte("[]\n")},
		{name: "comment", src: []byte("# nothing\n")},
		{name: "comment_crlf", src: []byte("# nothing\r\n# more\r\n"), notes: []string{"cfg.crlf"}},
		{name: "bare_divider", src: []byte("---\n")},
		{name: "two_bare_dividers", src: []byte("---\n---\n")},
		{name: "bom_alone", src: []byte{0xEF, 0xBB, 0xBF}, notes: []string{"cfg.bom"}},
		{name: "bom_and_a_comment", src: append([]byte{0xEF, 0xBB, 0xBF}, "# c\n"...), notes: []string{"cfg.bom"}},
	}

	for _, s := range sources {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()

			st, _ := resolveThroughTyped(t, s.src, resolve.TypedPhaseOptions{})

			if diff := cmp.Diff([]string{textNoVisibleJobVerdict}, diagMessages(st.Diag)); diff != "" {
				t.Errorf("errors (-want +got):\n%s\n"+
					"every blank document is the empty mapping (ADR-0139), and the empty mapping has no visible job", diff)
			}
			for i, e := range st.Diag.Errs {
				if e.Code != checkNoVisibleJob {
					t.Errorf("errors[%d] has code %q, want %q", i, e.Code, checkNoVisibleJob)
				}
				if e.Pos.File != rootFile {
					t.Errorf("errors[%d] is positioned at %q, want a position in %s", i, e.Pos.String(), rootFile)
				}
			}
			var notes []string
			for _, w := range st.Warnings.Errs {
				notes = append(notes, w.Code)
			}
			if diff := cmp.Diff(s.notes, notes); diff != "" {
				t.Errorf("warning codes (-want +got):\n%s\nwarnings %v; the only warnings of a blank document are its encoding notes",
					diff, diagMessages(st.Warnings))
			}
		})
	}
}
