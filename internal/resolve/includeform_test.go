package resolve_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/yamlutil"
)

const includeFormCasesFile = "../../testdata/include/forms.yaml"

type includeFormCase struct {
	Name       string            `yaml:"name"`
	Src        string            `yaml:"src"`
	Files      map[string]string `yaml:"files"`
	Code       string            `yaml:"code"`
	Says       string            `yaml:"says"`
	At         string            `yaml:"at"`
	Server     string            `yaml:"server"`
	Why        string            `yaml:"why"`
	OracleOpen string            `yaml:"oracle_open"`
}

func loadIncludeFormCases(t *testing.T) []includeFormCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(includeFormCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []includeFormCase
	dec, err := yamlutil.Decode(includeFormCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", includeFormCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", includeFormCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", includeFormCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		switch {
		case row.Name == "":
			t.Fatalf("%s: row %d: name is required", includeFormCasesFile, i+1)
		case seen[row.Name]:
			t.Fatalf("%s: duplicate name %q", includeFormCasesFile, row.Name)
		case row.Why == "":
			t.Fatalf("%s: row %q names no why", includeFormCasesFile, row.Name)
		case row.Code != "" && (row.Says == "" || row.At == "" || row.Server == ""):
			t.Fatalf("%s: row %q: a refusal states says, at and server", includeFormCasesFile, row.Name)
		case row.Code == "" && (row.Says != "" || row.At != "" || row.Server != "" || row.OracleOpen != ""):
			t.Fatalf("%s: row %q: an accepted entry states no says, at, server or oracle_open", includeFormCasesFile, row.Name)
		case row.At != "" && !strings.Contains(row.Src, row.At):
			t.Fatalf("%s: row %q: at %q is not in src", includeFormCasesFile, row.Name, row.At)
		}
		seen[row.Name] = true
	}

	return rows
}

func TestIncludeJudgesTheFormOfAnEntry(t *testing.T) {
	t.Parallel()

	rows := loadIncludeFormCases(t)
	refusals, open := 0, 0
	for _, row := range rows {
		if row.Code != "" {
			refusals++
		}
		if row.OracleOpen != "" {
			open++
		}
	}
	t.Logf("%d rows, %d refusals, %d accepted, %d server texts oracle-open", len(rows), refusals, len(rows)-refusals, open)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, row.Files)
			_, first := run(t, root, row.Src)
			_, second := run(t, root, row.Src)
			if diff := cmp.Diff(first.Errs, second.Errs); diff != "" {
				t.Errorf("two runs over one tree disagree (-first +second):\n%s", diff)
			}

			if row.Code == "" {
				if !first.IsEmpty() {
					t.Errorf("phase 3 = %v, want no blocking diagnostic (%s)", messages(first), row.Why)
				}

				return
			}
			if first.Len() != 1 {
				t.Fatalf("phase 3 = %v (codes %v), want exactly one %s (%s)", messages(first), codesOf(first), row.Code, row.Why)
			}
			got := first.Errs[0]
			if got.Code != row.Code {
				t.Errorf("code = %q, want %q (%s)", got.Code, row.Code, row.Why)
			}
			if want := siteOf(t, rootFile, row.Src, row.At); got.Pos != want {
				t.Errorf("pos = %s, want %s, where %q starts", got.Pos, want, row.At)
			}
			if got.Msg != row.Says {
				t.Errorf("message = %q\nwant      %q", got.Msg, row.Says)
			}
			if want := "GitLab refuses the pipeline: " + row.Server; got.Hint != want {
				t.Errorf("hint = %q\nwant   %q (%s)", got.Hint, want, row.Why)
			}
		})
	}
}

func siteOf(t *testing.T, file, src, needle string) errs.Position {
	t.Helper()

	at := strings.Index(src, needle)
	if at < 0 {
		t.Fatalf("%q is not in %q", needle, src)
	}
	line := strings.Count(src[:at], "\n") + 1
	col := at - strings.LastIndex(src[:at], "\n")

	return errs.At(file, line, col)
}
