package resolve_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

const typedStagesCasesFile = "../../testdata/typedstages/cases.yaml"

type typedStagesCase struct {
	Name        string            `yaml:"name"`
	Src         string            `yaml:"src"`
	AsTemplate  bool              `yaml:"as_template"`
	Errors      []typedStagesDiag `yaml:"errors"`
	Warnings    []typedStagesDiag `yaml:"warnings"`
	Source      string            `yaml:"source"`
	OracleOpen  string            `yaml:"oracle_open"`
	Probe       string            `yaml:"probe"`
	Server      any               `yaml:"server"`
	ServerCount int               `yaml:"server_count"`
	Measured    string            `yaml:"measured"`
	Pending     string            `yaml:"pending"`
	GlciSays    []string          `yaml:"glci_says"`
}

type typedStagesDiag struct {
	Code   string `yaml:"code"`
	Line   int    `yaml:"line"`
	Col    int    `yaml:"col"`
	Msg    string `yaml:"msg"`
	MsgHas string `yaml:"msg_has"`
}

func loadTypedStagesCases(t *testing.T) []typedStagesCase {
	t.Helper()

	src, err := os.ReadFile(filepath.FromSlash(typedStagesCasesFile))
	if err != nil {
		t.Fatalf("reading the table: %v", err)
	}
	var rows []typedStagesCase
	dec, err := yamlutil.Decode(typedStagesCasesFile, src, &rows)
	if err != nil {
		t.Fatalf("decode %s: %v", typedStagesCasesFile, err)
	}
	for _, u := range dec.Unknown {
		t.Errorf("%s: %s", typedStagesCasesFile, u.Msg)
	}
	if len(rows) == 0 {
		t.Fatalf("%s holds no rows", typedStagesCasesFile)
	}

	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		if row.Name == "" || row.Src == "" {
			t.Fatalf("row %d: name and src are required", i+1)
		}
		if seen[row.Name] {
			t.Fatalf("duplicate name %q", row.Name)
		}
		seen[row.Name] = true
		if row.Source == "" {
			t.Fatalf("row %q names no source; an expectation nobody can trace back is a guess", row.Name)
		}
		if row.Pending != "" && row.GlciSays == nil {
			t.Fatalf("row %q is pending and pins no glci_says; a change of glci's answer would go unseen", row.Name)
		}
		for _, list := range [][]typedStagesDiag{row.Errors, row.Warnings} {
			for _, d := range list {
				if d.Code == "" || d.Line == 0 {
					t.Fatalf("row %q: a diagnostic states code and line", row.Name)
				}
				if d.Msg != "" && d.MsgHas != "" {
					t.Fatalf("row %q: a diagnostic states msg or msg_has, not both", row.Name)
				}
				if d.Msg != "" && row.OracleOpen == "" && row.Measured == "" && row.Server == nil {
					t.Fatalf("row %q: an exact msg without oracle_open, measured or probe; the text is held by nothing", row.Name)
				}
			}
		}
	}

	return rows
}

const typedStagesPending = 0

func TestTypedStagesAndParallel(t *testing.T) {
	t.Parallel()

	rows := loadTypedStagesCases(t)
	open, pending := 0, 0
	for _, row := range rows {
		if row.OracleOpen != "" {
			open++
		}
		if row.Pending != "" {
			pending++
		}
	}
	if pending != typedStagesPending {
		t.Errorf("%d pending rows, the ratchet says %d: change both in one diff", pending, typedStagesPending)
	}
	t.Logf("typedstages table: %d rows, %d oracle open, %d pending", len(rows), open, pending)

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()

			if row.OracleOpen != "" {
				t.Logf("oracle open: %s", row.OracleOpen)
			}

			opts := resolve.TypedPhaseOptions{AsTemplate: row.AsTemplate}
			st, _ := resolveThroughTyped(t, []byte(row.Src), opts)
			if st.Halted() {
				t.Fatalf("the run halted before phase 8 could ask:\n%s", renderTypedDiags(st.Diag))
			}
			if row.Pending != "" {
				want := make([]string, len(row.Errors))
				for i, e := range row.Errors {
					want[i] = e.Msg
				}
				said := diagMessages(st.Diag)
				if slices.Equal(said, want) {
					t.Errorf("pending can be removed: glci now agrees with the table (%s)", row.Pending)
				}
				if diff := cmp.Diff(row.GlciSays, said, cmpopts.EquateEmpty()); diff != "" {
					t.Errorf("glci's answer is not the pinned glci_says (-pinned +glci), %s:\n%s", row.Pending, diff)
				}

				return
			}

			compareTypedStagesDiags(t, "errors", st.Diag, row.Errors)
			compareTypedStagesDiags(t, "warnings", st.Warnings, row.Warnings)

			again, _ := resolveThroughTyped(t, []byte(row.Src), opts)
			if diff := cmp.Diff(diagMessages(st.Diag), diagMessages(again.Diag)); diff != "" {
				t.Errorf("errors differ between two runs (-first +second):\n%s", diff)
			}
			if diff := cmp.Diff(diagMessages(st.Warnings), diagMessages(again.Warnings)); diff != "" {
				t.Errorf("warnings differ between two runs (-first +second):\n%s", diff)
			}
		})
	}
}

func compareTypedStagesDiags(t *testing.T, kind string, got errs.List, want []typedStagesDiag) {
	t.Helper()

	if got.Len() != len(want) {
		t.Errorf("%s: got %d, want %d:\n%s", kind, got.Len(), len(want), renderTypedDiags(got))

		return
	}
	for i, w := range want {
		g := got.Errs[i]
		seen := typedStagesDiag{Code: g.Code, Line: g.Pos.Line}
		if w.Col != 0 {
			seen.Col = g.Pos.Col
		}
		if w.Msg != "" {
			seen.Msg = g.Msg
		}
		if w.MsgHas != "" {
			seen.MsgHas = g.Msg
			if strings.Contains(g.Msg, w.MsgHas) {
				seen.MsgHas = w.MsgHas
			}
		}
		if g.Pos.File != rootFile {
			t.Errorf("%s[%d]: %q is reported in file %q, want %q", kind, i, g.Msg, g.Pos.File, rootFile)
		}
		if diff := cmp.Diff(w, seen); diff != "" {
			t.Errorf("%s[%d] (-want +got):\n%s", kind, i, diff)
		}
	}
}
