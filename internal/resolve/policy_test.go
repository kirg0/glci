package resolve_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

const policyCasesFile = "../../testdata/typed/policy.yaml"

const rulesOnlyCase = "../../testdata/resolve/neg.rules-only"

type policyCase struct {
	Name       string          `yaml:"name"`
	Src        string          `yaml:"src"`
	Errors     []policyDiagRow `yaml:"errors"`
	Warnings   []policyDiagRow `yaml:"warnings"`
	ServerOnly []string        `yaml:"server_only"`
	Probe      string          `yaml:"probe"`
	Source     string          `yaml:"source"`
	OracleOpen string          `yaml:"oracle_open"`
}

type policyDiagRow struct {
	Code string `yaml:"code"`
	Line int    `yaml:"line"`
	Msg  string `yaml:"msg"`
}

func loadPolicyCases(t *testing.T) []policyCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(policyCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []policyCase
	dec, err := yamlutil.Decode(policyCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", policyCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", policyCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", policyCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		if row.Name == "" || row.Src == "" {
			t.Fatalf("%s: row %d: name and src are required", policyCasesFile, i+1)
		}
		if seen[row.Name] {
			t.Fatalf("%s: duplicate name %q", policyCasesFile, row.Name)
		}
		seen[row.Name] = true
		if row.Source == "" {
			t.Fatalf("%s: row %q names no source; an expectation nobody can trace back is a guess", policyCasesFile, row.Name)
		}
		for _, d := range slices.Concat(row.Errors, row.Warnings) {
			if d.Code == "" || d.Line == 0 || d.Msg == "" {
				t.Fatalf("%s: row %q: a diagnostic states code, line and msg", policyCasesFile, row.Name)
			}
		}
	}

	return rows
}

func typedDiagsOf(rows []policyDiagRow) []typedDiag {
	out := make([]typedDiag, 0, len(rows))
	for _, r := range rows {
		out = append(out, typedDiag{Code: r.Code, Line: r.Line, Msg: r.Msg})
	}

	return out
}

func TestTypedPolicyDiagnostics(t *testing.T) {
	t.Parallel()

	rows := loadPolicyCases(t)
	open := 0
	for _, row := range rows {
		if row.OracleOpen != "" {
			open++
		}
	}
	t.Logf("policy table: %d rows, %d measured on the oracle or glci's own, %d oracle open", len(rows), len(rows)-open, open)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if row.OracleOpen != "" {
				t.Logf("oracle open: %s", row.OracleOpen)
			}
			parsed, diags := resolve.Parse("ci.yml", []byte(row.Src))
			if !diags.IsEmpty() {
				t.Fatalf("parse: %v", diags.Error())
			}
			res, diags := runTyped(t, "ci.yml", parsed.Body, typedOptions{})
			if res.Pipeline == nil {
				t.Fatal("pipeline is nil; phase 8 hands a pipeline over even when it reports errors")
			}

			compareTypedDiags(t, "errors", diags, typedDiagsOf(row.Errors))
			compareTypedDiags(t, "warnings", res.Warnings, typedDiagsOf(row.Warnings))

			lax, laxDiags := runTyped(t, "ci.yml", parsed.Body, typedOptions{AllowUnknownKeys: true})
			if diff := cmp.Diff(diags, laxDiags); diff != "" {
				t.Errorf("errors with --allow-unknown-keys (-without +with):\n%s", diff)
			}
			if diff := cmp.Diff(res.Warnings, lax.Warnings); diff != "" {
				t.Errorf("warnings with --allow-unknown-keys (-without +with):\n%s", diff)
			}
		})
	}
}

func TestTypedCarriesPolicyIntoTheModel(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		body         string
		only, except *model.Filter
	}{
		{name: "absent", body: ""},
		{name: "array_form_is_refs", body: "  only: [main, '/^r/']\n", only: &model.Filter{Refs: []string{"main", "/^r/"}}},
		{
			name: "hash_form",
			body: "  only:\n    refs: [main]\n    variables: ['$A == \"x\"']\n    changes: [src/*.go]\n    kubernetes: active\n",
			only: &model.Filter{Refs: []string{"main"}, Variables: []string{`$A == "x"`}, Changes: []string{"src/*.go"}, Kubernetes: "active"},
		},
		{
			name:   "except_hash_form_only_what_is_written",
			body:   "  except:\n    variables: ['$SKIP']\n",
			except: &model.Filter{Variables: []string{"$SKIP"}},
		},
		{
			name: "written_empty_is_not_absent",
			body: "  only:\n    refs: []\n    changes: []\n",
			only: &model.Filter{Refs: []string{}, Changes: []string{}},
		},
		{
			name: "written_null_is_empty",
			body: "  only:\n    refs:\n    variables:\n",
			only: &model.Filter{Refs: []string{}, Variables: []string{}},
		},
		{name: "null_only_is_not_written", body: "  only:\n"},
		{name: "refused_scalar_is_no_filter", body: "  only: main\n"},
		{name: "both", body: "  only: [main]\n  except: [tags]\n", only: &model.Filter{Refs: []string{"main"}}, except: &model.Filter{Refs: []string{"tags"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := "build:\n  script: [make]\n" + tc.body
			parsed, diags := resolve.Parse("ci.yml", []byte(src))
			if !diags.IsEmpty() {
				t.Fatalf("parse: %v", diags.Error())
			}
			res, _ := runTyped(t, "ci.yml", parsed.Body, typedOptions{})
			job, ok := res.Pipeline.Jobs["build"]
			if !ok {
				t.Fatal("job build is missing from the model")
			}
			if diff := cmp.Diff(tc.only, job.Only); diff != "" {
				t.Errorf("Only (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.except, job.Except); diff != "" {
				t.Errorf("Except (-want +got):\n%s", diff)
			}
			for what, f := range map[string]*model.Filter{"Only": job.Only, "Except": job.Except} {
				if f == nil {
					continue
				}
				want := map[string]*model.Filter{"Only": tc.only, "Except": tc.except}[what]
				for _, l := range []struct {
					name      string
					got, want []string
				}{{"Refs", f.Refs, want.Refs}, {"Variables", f.Variables, want.Variables}, {"Changes", f.Changes, want.Changes}} {
					if (l.got == nil) != (l.want == nil) {
						t.Errorf("%s.%s is nil: %v, want nil: %v - a written sub-key and an absent one decide differently", what, l.name, l.got == nil, l.want == nil)
					}
				}
			}
		})
	}
}

type rulesOnlyOracle struct {
	Signature struct {
		Case     string `json:"case"`
		Instance struct {
			Version string `json:"version"`
		} `json:"instance"`
	} `json:"signature"`
	ResponseStatic struct {
		Errors   []string `json:"errors"`
		Warnings []string `json:"warnings"`
	} `json:"response_static"`
	ResponseSimulated struct {
		Errors   []string `json:"errors"`
		Warnings []string `json:"warnings"`
	} `json:"response_simulated"`
}

func TestRulesOnlyAgainstTheOracle(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.FromSlash(rulesOnlyCase + "/oracle.json"))
	if err != nil {
		t.Fatalf("read oracle.json: %v", err)
	}
	var o rulesOnlyOracle
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&o); err != nil {
		t.Fatalf("parse oracle.json: %v", err)
	}
	if o.Signature.Case != filepath.Base(rulesOnlyCase) {
		t.Fatalf("oracle.json is signed for case %q", o.Signature.Case)
	}
	v, err := gitlabver.Parse(o.Signature.Instance.Version)
	if err != nil {
		t.Fatalf("signature version %q: %v", o.Signature.Instance.Version, err)
	}
	if !v.Equal(gitlabver.OracleInstance()) {
		t.Skipf("answer taken on %s, the oracle instance is %s: not applicable (ADR-0082)", v, gitlabver.OracleInstance())
	}
	if diff := cmp.Diff(o.ResponseStatic.Errors, o.ResponseSimulated.Errors); diff != "" {
		t.Fatalf("the two answers disagree (-static +simulated):\n%s\na config-scoped error is the same in both", diff)
	}

	src, err := os.ReadFile(filepath.FromSlash(rulesOnlyCase + "/input/.gitlab-ci.yml"))
	if err != nil {
		t.Fatalf("read input: %v", err)
	}
	st, _ := resolveThroughTyped(t, src, resolve.TypedPhaseOptions{})

	if diff := cmp.Diff(o.ResponseStatic.Errors, diagMessages(st.Diag), cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("errors (-oracle +glci):\n%s", diff)
	}
	for i, e := range st.Diag.Errs {
		if e.Code != "cfg.schema" {
			t.Errorf("errors[%d] %q has code %q, want cfg.schema (SPEC §5.4, ADR-0173)", i, e.Msg, e.Code)
		}
		if e.Pos.File != rootFile || e.Pos.Line == 0 {
			t.Errorf("errors[%d] %q is positioned at %q, want a line of %s", i, e.Msg, e.Pos.String(), rootFile)
		}
	}
	for _, w := range st.Warnings.Errs {
		if strings.Contains(w.Msg, "legacy syntax") {
			t.Errorf("warning %q beside rules:; the job is refused, not told it is legacy", w.Msg)
		}
	}
	if diff := cmp.Diff(o.ResponseStatic.Warnings, oracleWarnings(st.Warnings), cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("warnings (-oracle +glci):\n%s", diff)
	}
}

func TestPolicyMixingAfterExtends(t *testing.T) {
	t.Parallel()

	const msg = "jobs:build config key may not be used with `rules`: only"
	for _, tc := range []struct {
		name string
		src  string
		line int
	}{
		{
			name: "only_from_the_template",
			src: "" +
				".tmpl:\n" +
				"  only: [main]\n" +
				"build:\n" +
				"  extends: .tmpl\n" +
				"  script: [make]\n" +
				"  rules:\n" +
				"    - if: $A\n",
			line: 2,
		},
		{
			name: "rules_from_the_template",
			src: "" +
				".tmpl:\n" +
				"  rules:\n" +
				"    - if: $A\n" +
				"build:\n" +
				"  extends: .tmpl\n" +
				"  script: [make]\n" +
				"  only: [main]\n",
			line: 7,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			st, _ := resolveThroughTyped(t, []byte(tc.src), resolve.TypedPhaseOptions{})
			if diff := cmp.Diff([]string{msg}, diagMessages(st.Diag)); diff != "" {
				t.Fatalf("errors (-want +got):\n%s", diff)
			}
			if e := st.Diag.Errs[0]; e.Code != "cfg.schema" || e.Pos.File != rootFile || e.Pos.Line != tc.line {
				t.Errorf("%q is %s at %s, want cfg.schema at %s:%d - where only: was written", e.Msg, e.Code, e.Pos.String(), rootFile, tc.line)
			}
			if !st.Warnings.IsEmpty() {
				t.Errorf("warnings beside rules: %v; the job is refused, not told it is legacy", diagMessages(st.Warnings))
			}
		})
	}
}
