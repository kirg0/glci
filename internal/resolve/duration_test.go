package resolve

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kiril/glci/internal/yamlutil"
)

const durationCasesFile = "../../testdata/typed/duration.yaml"

type durationCase struct {
	Name       string `yaml:"name"`
	Input      string `yaml:"input"`
	Seconds    int64  `yaml:"seconds"`
	Fail       bool   `yaml:"fail"`
	Source     string `yaml:"source"`
	OracleOpen string `yaml:"oracle_open"`
}

func loadDurationCases(t *testing.T) []durationCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(durationCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []durationCase
	dec, err := yamlutil.Decode(durationCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", durationCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", durationCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", durationCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		if row.Name == "" {
			t.Fatalf("%s: row %d: name is required", durationCasesFile, i+1)
		}
		if seen[row.Name] {
			t.Fatalf("%s: duplicate name %q", durationCasesFile, row.Name)
		}
		seen[row.Name] = true
		if row.Source == "" {
			t.Fatalf("%s: row %q names no source; an expectation nobody can trace back is a guess", durationCasesFile, row.Name)
		}
		if row.Fail == (row.Seconds > 0) {
			t.Fatalf("%s: row %q: a row either fails or states seconds > 0, not both and not neither", durationCasesFile, row.Name)
		}
	}

	return rows
}

func TestParseChronicDuration(t *testing.T) {
	t.Parallel()

	rows := loadDurationCases(t)
	open := 0
	for _, row := range rows {
		if row.OracleOpen != "" {
			open++
		}
	}
	t.Logf("%d rows, %d oracle-open", len(rows), open)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			got, ok := parseChronicDuration(row.Input)
			if row.Fail {
				if ok {
					t.Errorf("parseChronicDuration(%q) = %v, true; want refusal (%s)", row.Input, got, row.Source)
				}

				return
			}
			want := time.Duration(row.Seconds) * time.Second
			if !ok || got != want {
				t.Errorf("parseChronicDuration(%q) = %v, %v; want %v, true (%s)", row.Input, got, ok, want, row.Source)
			}
		})
	}
}
