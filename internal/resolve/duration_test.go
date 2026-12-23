package resolve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/yamlutil"
)

const durationCasesFile = "../../testdata/typed/duration.yaml"

type durationCase struct {
	Name       string `yaml:"name"`
	Input      string `yaml:"input"`
	Seconds    int64  `yaml:"seconds"`
	Fail       bool   `yaml:"fail"`
	Source     string `yaml:"source"`
	OracleOpen string `yaml:"oracle_open"`
	Pending    string `yaml:"pending"`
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
		if row.OracleOpen != "" && !strings.HasPrefix(row.OracleOpen, "unmeasurable: ") && !strings.HasPrefix(row.OracleOpen, "not measured: ") {
			t.Fatalf("%s: row %q: oracle_open must start with \"unmeasurable: \" or \"not measured: \", got %q", durationCasesFile, row.Name, row.OracleOpen)
		}
		if row.Fail == (row.Seconds > 0) {
			t.Fatalf("%s: row %q: a row either fails or states seconds > 0, not both and not neither", durationCasesFile, row.Name)
		}
	}

	return rows
}

const durationRowsUnmeasurable = 5

const durationRowsPending = 0

func TestDurationRowsUnmeasurableStayAtTheRatchet(t *testing.T) {
	t.Parallel()

	got := 0
	for _, row := range loadDurationCases(t) {
		if strings.HasPrefix(row.OracleOpen, "unmeasurable: ") {
			got++
		}
	}
	if got != durationRowsUnmeasurable {
		t.Errorf("rows of duration.yaml with an unmeasurable oracle_open = %d, want %d", got, durationRowsUnmeasurable)
	}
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
	pending := 0
	for _, row := range rows {
		if row.Pending != "" {
			pending++
		}
	}
	if pending != durationRowsPending {
		t.Errorf("%d pending rows, the ratchet says %d: change both in one diff", pending, durationRowsPending)
	}
	t.Logf("%d rows, %d oracle-open", len(rows), open)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if row.Pending != "" {
				got, ok := parseChronicDuration(row.Input)
				switch {
				case ok && got == time.Duration(row.Seconds)*time.Second:
					t.Errorf("pending can be removed: parseChronicDuration(%q) now agrees (%s)", row.Input, row.Pending)
				case ok:
					t.Errorf("parseChronicDuration(%q) = %v, true; pinned: refusal (%s)", row.Input, got, row.Pending)
				}

				return
			}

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
