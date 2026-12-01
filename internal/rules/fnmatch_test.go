package rules_test

import (
	"os"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/rules"
	"github.com/kiril/glci/internal/yamlutil"
)

const (
	fnmatchCasesFile = "../../testdata/rules/fnmatch.yaml"
	fnmatchInputFile = "../../testdata/rules/fnmatch.in.yaml"
)

const fnmatchCall = "File.fnmatch?(glob, path, File::FNM_PATHNAME | File::FNM_DOTMATCH | File::FNM_EXTGLOB)"

type fnmatchTable struct {
	Signature fnmatchSignature `yaml:"signature"`
	Cases     []fnmatchRow     `yaml:"cases"`
}

type fnmatchSignature struct {
	Instance string `yaml:"instance"`
	Ruby     string `yaml:"ruby"`
	Call     string `yaml:"call"`
	Source   string `yaml:"source"`
}

type fnmatchRow struct {
	Name  string `yaml:"name"`
	Glob  string `yaml:"glob"`
	Path  string `yaml:"path"`
	Match *bool  `yaml:"match"`
	Why   string `yaml:"why"`
}

func loadFnmatchTable(tb testing.TB, file string, generated bool) fnmatchTable {
	tb.Helper()

	src, err := os.ReadFile(file)
	if err != nil {
		tb.Fatalf("read %s: %v", file, err)
	}
	var table fnmatchTable
	dec, err := yamlutil.Decode(file, src, &table)
	if err != nil {
		tb.Fatalf("decode %s: %v", file, err)
	}
	for _, u := range dec.Unknown {
		tb.Errorf("%s: %s", file, u.Msg)
	}
	if len(table.Cases) == 0 {
		tb.Fatalf("%s holds no cases", file)
	}

	seen := make(map[string]bool, len(table.Cases))
	for _, row := range table.Cases {
		if row.Name == "" {
			tb.Fatalf("%s: a row has no name (glob %q)", file, row.Glob)
		}
		if seen[row.Name] {
			tb.Fatalf("%s: row %q is named twice; subtests would shadow each other", file, row.Name)
		}
		seen[row.Name] = true
		if row.Why == "" {
			tb.Fatalf("%s: row %q says nothing about what it pins", file, row.Name)
		}
		if generated && row.Match == nil {
			tb.Fatalf("%s: row %q carries no match; the generator writes one on every row", file, row.Name)
		}
		if !generated && row.Match != nil {
			tb.Fatalf("%s: row %q states a match; the input holds questions only, answers are generated", file, row.Name)
		}
	}

	return table
}

func fnmatchApplicable(t *testing.T, table fnmatchTable) {
	t.Helper()

	v, err := gitlabver.Parse(table.Signature.Instance)
	if err != nil {
		t.Fatalf("%s: signature instance %q: %v", fnmatchCasesFile, table.Signature.Instance, err)
	}
	if v.String() != gitlabver.OracleInstance().String() {
		t.Skipf("%s is signed by instance %s, the oracle instance is %s: rows inapplicable until regenerated (ADR-0082)",
			fnmatchCasesFile, v, gitlabver.OracleInstance())
	}
	if table.Signature.Call != fnmatchCall {
		t.Fatalf("%s was generated against %q, want %q", fnmatchCasesFile, table.Signature.Call, fnmatchCall)
	}
}

func TestFnmatch(t *testing.T) {
	t.Parallel()

	table := loadFnmatchTable(t, fnmatchCasesFile, true)
	fnmatchApplicable(t, table)

	for _, row := range table.Cases {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			got := rules.Fnmatch(row.Glob, row.Path)
			if got != *row.Match {
				t.Errorf("Fnmatch(%q, %q) = %v, want %v (Ruby %s on %s: %s)",
					row.Glob, row.Path, got, *row.Match, table.Signature.Ruby, table.Signature.Instance, row.Why)
			}
		})
	}
}

func TestFnmatchTableIsGenerated(t *testing.T) {
	t.Parallel()

	in := loadFnmatchTable(t, fnmatchInputFile, false)
	out := loadFnmatchTable(t, fnmatchCasesFile, true)

	strip := func(rows []fnmatchRow) []fnmatchRow {
		res := make([]fnmatchRow, len(rows))
		for i, r := range rows {
			r.Match = nil
			res[i] = r
		}

		return res
	}
	if diff := cmp.Diff(strip(in.Cases), strip(out.Cases)); diff != "" {
		t.Errorf("%s does not answer the questions of %s; regenerate it (-input +generated):\n%s",
			fnmatchCasesFile, fnmatchInputFile, diff)
	}

	matched := 0
	for _, r := range out.Cases {
		if *r.Match {
			matched++
		}
	}
	t.Logf("fnmatch table: %d rows, %d match, %d do not; generated on instance %s, Ruby %s; 0 oracle_open",
		len(out.Cases), matched, len(out.Cases)-matched, out.Signature.Instance, out.Signature.Ruby)
}
