package resolve_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
)

func oracleWarnings(l errs.List) []string {
	var out []string
	for _, e := range l.Errs {
		if e.Code == "cfg.stages" || e.Code == "cfg.accepted" || e.Code == "cfg.dupes" || e.Code == "cfg.deprecated" || e.Code == "cfg.inputrefs" {
			continue
		}
		out = append(out, e.Msg)
	}

	return out
}

func TestOracleWarningsDropsOnlyGlciOwnIDs(t *testing.T) {
	t.Parallel()

	l := errs.List{Errs: []errs.Error{
		{Code: "cfg.stages", Msg: "a"},
		{Code: "cfg.accepted", Msg: "b"},
		{Code: "cfg.inputrefs", Msg: "e"},
		{Code: "cfg.dupes", Msg: "f"},
		{Code: "cfg.deprecated", Msg: "g"},
		{Code: "zzz.warn", Msg: "c"},
		{Code: "cfg.unknown_key", Msg: "d"},
	}}
	got := oracleWarnings(l)
	if len(got) != 2 || got[0] != "c" || got[1] != "d" {
		t.Errorf("oracleWarnings = %q, want [c d]", got)
	}
}

func TestOracleWarningsGoThroughOneFilter(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no test files found: %v", err)
	}
	compared := 0
	for _, f := range files {
		if f == "oraclewarnings_test.go" {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if !strings.Contains(line, "cmp.Diff(") || !strings.Contains(line, "Response") || !strings.Contains(line, ".Warnings") {
				continue
			}
			compared++
			if !strings.Contains(line, "oracleWarnings(") {
				t.Errorf("%s:%d compares oracle warnings without oracleWarnings: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
	if compared == 0 {
		t.Fatal("no comparison of oracle warnings found; the gate scanned nothing")
	}
	t.Logf("%d comparisons of oracle warnings", compared)
}
