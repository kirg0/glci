package resolve_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

const includeReadsCasesFile = "../../testdata/include/reads.yaml"

type includeReadsCase struct {
	Name      string            `yaml:"name"`
	Src       string            `yaml:"src"`
	Template  string            `yaml:"template"`
	Files     map[string]string `yaml:"files"`
	Variables map[string]string `yaml:"variables"`
	Reads     []string          `yaml:"reads"`
	Commit    *bool             `yaml:"commit"`
	Why       string            `yaml:"why"`
}

func TestIncludeRecordsWhatItReads(t *testing.T) {
	t.Parallel()

	for _, tc := range loadIncludeReadsCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			first := includeReadsOf(t, tc)
			if diff := cmp.Diff(tc.Reads, orEmpty(first.Variables)); diff != "" {
				t.Errorf("IncludeReads.Variables (-want +got):\n%s\nwhy: %s", diff, tc.Why)
			}
			if first.Commit != *tc.Commit {
				t.Errorf("IncludeReads.Commit = %v, want %v\nwhy: %s", first.Commit, *tc.Commit, tc.Why)
			}

			if diff := cmp.Diff(first, includeReadsOf(t, tc)); diff != "" {
				t.Errorf("two runs over one row disagree (-first +second):\n%s", diff)
			}
		})
	}
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}

	return s
}

func includeReadsOf(t *testing.T, tc includeReadsCase) resolve.IncludeReads {
	t.Helper()

	root := repo(t, tc.Files)
	defs := make([]vars.Var, 0, len(tc.Variables))
	for name, value := range tc.Variables {
		defs = append(defs, vars.Var{Name: name, Value: value, Level: vars.LevelProfile})
	}
	coll := vars.NewCollection(defs)
	variables := resolve.IncludeVariables{Collection: func() vars.Collection { return coll }}

	file, src := rootFile, []byte(tc.Src)
	ph := resolve.NewIncludePhase(resolve.NewLocalLoader(root), nil, variables)
	if tc.Template != "" {
		file, src = resolve.TemplateRootFile, resolve.TemplateRoot(tc.Template)
		none := func() ([]resolve.ValueSource, errs.List) { return nil, errs.List{} }
		ph = resolve.NewTemplateIncludePhase(resolve.NewLocalLoader(root), none, variables)
	}

	parsed, diags := resolve.Parse(file, src)
	if !diags.IsEmpty() {
		t.Fatalf("Parse: %v", diags)
	}
	body, diags := resolve.ExpandAnchors(file, parsed.Body, yamlutil.NewAliasBudget())
	if !diags.IsEmpty() {
		t.Fatalf("ExpandAnchors: %v", diags)
	}
	st := stateOver(file, body, nil)
	st.Specs = parsed.Specs
	st.Target, _ = gitlabver.Resolve(gitlabver.Sources{})

	_, diags = resolve.RunIncludePhase(ph, st)
	if !diags.IsEmpty() {
		t.Fatalf("phase 3 refused the row: %v\nwhy: %s", diags, tc.Why)
	}

	return st.IncludeReads
}

func loadIncludeReadsCases(t *testing.T) []includeReadsCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(includeReadsCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []includeReadsCase
	dec, err := yamlutil.Decode(includeReadsCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", includeReadsCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", includeReadsCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", includeReadsCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "" || row.Why == "":
			t.Fatalf("%s: row %d lacks a name or a why", includeReadsCasesFile, i+1)
		case seen[row.Name]:
			t.Fatalf("%s: duplicate name %q", includeReadsCasesFile, row.Name)
		case (row.Src == "") == (row.Template == ""):
			t.Fatalf("%s: row %q states both or neither of src and template", includeReadsCasesFile, row.Name)
		case row.Reads == nil:
			t.Fatalf("%s: row %q does not state reads; [] states none", includeReadsCasesFile, row.Name)
		case row.Commit == nil:
			t.Fatalf("%s: row %q does not state commit", includeReadsCasesFile, row.Name)
		case !slices.IsSorted(row.Reads):
			t.Fatalf("%s: row %q: reads are not sorted", includeReadsCasesFile, row.Name)
		}
		seen[row.Name] = true
	}

	return rows
}
