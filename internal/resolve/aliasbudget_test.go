package resolve_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/resolve"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	bombItems   = 999
	bombPerCopy = bombItems + 1

	roomyYAMLSize = int64(1) << 40
)

func aliasBomb(copies int, tail string) string {
	var b strings.Builder
	b.WriteString(".bomb:\n  src: &a [" + strings.TrimSuffix(strings.Repeat("[], ", bombItems), ", ") + "]\n")
	for i := range copies {
		b.WriteString("  k" + strconv.Itoa(i) + ": *a\n")
	}
	b.WriteString(tail)

	return b.String()
}

type loadRecorder struct {
	inner resolve.Loader
	mu    sync.Mutex
	asked []string
}

func (l *loadRecorder) Load(target, caller string) (string, []byte, error) {
	l.mu.Lock()
	l.asked = append(l.asked, target)
	l.mu.Unlock()

	return l.inner.Load(target, caller)
}

func runBudgeted(t *testing.T, root, src string) (*resolve.State, []string) {
	t.Helper()

	loader := &loadRecorder{inner: resolve.NewLocalLoader(root)}
	target, _ := gitlabver.Resolve(gitlabver.Sources{Limits: gitlabver.Limits{MaxYAMLSizeBytes: roomyYAMLSize}})
	st := &resolve.State{File: rootFile, Source: []byte(src), Prov: provenance.NewBuilder(), Target: target}
	phases := []resolve.Phase{
		resolve.NewParsePhase(),
		resolve.NewAnchorsPhase(),
		resolve.NewIncludePhase(loader, nil, resolve.IncludeVariables{}),
		resolve.NewExtendsPhase(),
	}
	mustPipeline(t, resolve.PipelineOptions{Phases: phases}).Run(context.Background(), st)

	return st, loader.asked
}

func bodyKeys(t *testing.T, st *resolve.State) []string {
	t.Helper()

	entries, ok := yamlutil.Mapping(st.File, st.Body())
	if !ok {
		t.Fatalf("the body is not a mapping: %v", messages(st.Diag))
	}
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, e.Key)
	}

	return keys
}

func TestTheAliasBudgetIsOnePerConfigurationAcrossItsFiles(t *testing.T) {
	t.Parallel()

	const rootCopies = 300
	tests := []struct {
		name       string
		copiesInA  int
		wantBudget bool
	}{
		{"300k in the root and 100k in an include are within 500k", 100, false},
		{"300k in the root and 300k in an include are not", 300, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repo(t, map[string]string{
				"a.yml": aliasBomb(tt.copiesInA, ".from_a:\n  script: [x]\n"),
				"b.yml": ".from_b:\n  script: [x]\n",
			})
			src := aliasBomb(rootCopies, "include:\n  - local: a.yml\n  - local: b.yml\n")

			st, asked := runBudgeted(t, root, src)
			keys := bodyKeys(t, st)

			if !tt.wantBudget {
				if !st.Diag.IsEmpty() || st.Halted() {
					t.Fatalf("diagnostics = %v, halted = %v, want a clean run", messages(st.Diag), st.Halted())
				}
				if want := []string{"a.yml", "b.yml"}; !slices.Equal(asked, want) {
					t.Errorf("loader asked for %v, want %v", asked, want)
				}
				for _, k := range []string{".from_a", ".from_b"} {
					if !slices.Contains(keys, k) {
						t.Errorf("body keys = %v, want %s attached", keys, k)
					}
				}

				return
			}

			if st.Diag.Len() != 1 {
				t.Fatalf("diagnostics = %v, want exactly one", messages(st.Diag))
			}
			if !st.Halted() {
				t.Error("the run is not halted after the budget ran out in an include")
			}
			got := st.Diag.Errs[0]
			if got.Code != "cfg.yaml" || got.Msg != "anchor expansion node budget exhausted, the configuration expands to too many nodes" {
				t.Errorf("diagnostic = %s %q, want cfg.yaml with the budget text", got.Code, got.Msg)
			}
			if want := []string{"a.yml"}; !slices.Equal(asked, want) {
				t.Errorf("loader asked for %v, want %v: the include after the exhausted one is not read", asked, want)
			}
			for _, k := range []string{".from_a", ".from_b"} {
				if slices.Contains(keys, k) {
					t.Errorf("body keys = %v, want %s not attached", keys, k)
				}
			}
			if !slices.Contains(keys, ".bomb") {
				t.Errorf("body keys = %v, want the root kept", keys)
			}

			wantAlias := (500_000-rootCopies*bombPerCopy)/bombPerCopy + 1
			assertAliasAt(t, got.Pos, "a.yml", aliasBomb(tt.copiesInA, ""), "k"+strconv.Itoa(wantAlias-1))
		})
	}
}

func assertAliasAt(t *testing.T, pos errs.Position, file, src, key string) {
	t.Helper()

	if pos.File != file {
		t.Errorf("diagnostic is in %q, want %q", pos.File, file)
	}
	lines := strings.Split(src, "\n")
	if pos.Line < 1 || pos.Line > len(lines) {
		t.Fatalf("diagnostic line %d is outside the fixture of %d lines", pos.Line, len(lines))
	}
	text := lines[pos.Line-1]
	if want := "  " + key + ": *a"; text != want {
		t.Errorf("diagnostic is on line %d %q, want the line %q of the alias that ran the budget out", pos.Line, text, want)
	}
	if pos.Col < 1 || !strings.HasPrefix(text[pos.Col-1:], "*a") {
		t.Errorf("diagnostic column %d of %q does not stand on the alias", pos.Col, text)
	}
}

func TestTheAliasBudgetVerdictDoesNotDependOnTheRun(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{"a.yml": aliasBomb(300, "")})
	src := aliasBomb(300, "include: a.yml\n")

	first, _ := runBudgeted(t, root, src)
	second, _ := runBudgeted(t, root, src)
	if !slices.Equal(messages(first.Diag), messages(second.Diag)) || first.Diag.Errs[0].Pos != second.Diag.Errs[0].Pos {
		t.Errorf("two runs differ:\n%v\n%v", first.Diag.Errs, second.Diag.Errs)
	}
}

func TestTheAliasBudgetOfTheRootFileAloneStopsTheRun(t *testing.T) {
	t.Parallel()

	st, asked := runBudgeted(t, repo(t, map[string]string{"a.yml": ".from_a:\n  script: [x]\n"}), aliasBomb(501, "include: a.yml\n"))

	if st.Diag.Len() != 1 || !strings.Contains(st.Diag.Errs[0].Msg, "node budget exhausted") {
		t.Fatalf("diagnostics = %v, want exactly the budget", messages(st.Diag))
	}
	if len(asked) != 0 {
		t.Errorf("loader asked for %v, want nothing after the root ran the budget out", asked)
	}
	if !st.Halted() {
		t.Error("the run is not halted")
	}
	assertAliasAt(t, st.Diag.Errs[0].Pos, rootFile, aliasBomb(501, "include: a.yml\n"), "k500")
}

func TestAnExtendsOnAnIncludeBehindTheExhaustedBudgetIsNotReportedAsMissing(t *testing.T) {
	t.Parallel()

	root := repo(t, map[string]string{
		"a.yml": aliasBomb(300, ""),
		"b.yml": ".from_b:\n  script: [x]\n",
	})
	src := aliasBomb(300, "include:\n  - local: a.yml\n  - local: b.yml\njob:\n  extends: .from_b\n  script: [x]\n")

	st, _ := runBudgeted(t, root, src)

	if got := codesOfDiags(st.Diag); !slices.Equal(got, []string{"cfg.yaml"}) {
		t.Fatalf("codes = %v, want exactly [cfg.yaml]: %v", got, messages(st.Diag))
	}
	if !strings.Contains(st.Diag.Errs[0].Msg, "node budget exhausted") {
		t.Errorf("message = %q, want the budget", st.Diag.Errs[0].Msg)
	}
	if !st.Halted() {
		t.Error("the run is not halted: later phases read a configuration that lacks the included files")
	}
}
