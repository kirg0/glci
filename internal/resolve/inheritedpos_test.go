package resolve_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/gitlabver"
	"github.com/kiril/glci/internal/provenance"
	"github.com/kiril/glci/internal/resolve"
)

const inheritedPosSource = `variables:
  INHERITED: global
  WRITTEN: global
.base:
  variables:
    FROM_EXTENDS: extended
.ref:
  vars:
    FROM_REF: referenced
bare:
  script: echo
own:
  extends: .base
  variables:
    OWN: own
    REFERENCED: !reference [.ref, vars, FROM_REF]
  script: echo
writes:
  variables:
    WRITTEN: job
  script: echo
declined:
  inherit:
    variables: false
  variables:
    OWN: own
  script: echo
`

func TestInheritedGlobalCopiesStandAtTheGlobal(t *testing.T) {
	t.Parallel()

	target, _ := gitlabver.Resolve(gitlabver.Sources{})
	st := &resolve.State{File: rootFile, Source: []byte(inheritedPosSource), Prov: provenance.NewBuilder(), Target: target}
	mustPipeline(t, resolve.PipelineOptions{Phases: realPhases()}).Run(context.Background(), st)
	if !st.Diag.IsEmpty() || st.Typed == nil {
		t.Fatalf("phases 1 to 8 on the fixture: typed %t, diagnostics %v", st.Typed != nil, st.Diag)
	}
	p := st.Typed
	lines := strings.Split(inheritedPosSource, "\n")

	want := map[string][]string{
		"bare":     {"INHERITED", "WRITTEN"},
		"own":      {"OWN", "REFERENCED", "FROM_EXTENDS", "INHERITED", "WRITTEN"},
		"writes":   {"WRITTEN", "INHERITED"},
		"declined": {"OWN"},
	}
	got := map[string][]string{}
	for name := range want {
		j, ok := p.Jobs[name]
		if !ok {
			t.Fatalf("job %s is missing after phase 8", name)
		}
		got[name] = j.Variables.Order
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("variable names of the jobs after phase 8 (-want +got):\n%s", diff)
	}

	globals := map[string]string{"INHERITED": "INHERITED: global", "WRITTEN": "WRITTEN: global"}
	for name, at := range globals {
		g, ok := p.Variables.Values[name]
		if !ok {
			t.Fatalf("the global %s is missing after phase 8", name)
		}
		if l := sourceLine(lines, g.Pos.Line); g.Pos.Col < 1 || g.Pos.Col > len(l) || l[g.Pos.Col-1:] != at {
			t.Errorf("the global %s is placed at %d:%d (%q), want its own key %q", name, g.Pos.Line, g.Pos.Col, l, at)
		}
	}

	copies := []struct{ job, name string }{
		{"bare", "INHERITED"}, {"bare", "WRITTEN"},
		{"own", "INHERITED"}, {"own", "WRITTEN"},
		{"writes", "INHERITED"},
	}
	for _, c := range copies {
		v, ok := p.Jobs[c.job].Variables.Values[c.name]
		if !ok {
			continue
		}
		if g := p.Variables.Values[c.name]; v.Pos != g.Pos {
			t.Errorf("%s:%s, the copy phase 7 planted (resolve/globals.go:68, Tree.SetAt), is placed at %d:%d (%q), "+
				"want the key of the global at %d:%d; internal/check/vars.go inheritedGlobal tells a copy from a "+
				"written variable by the position being equal to the global's, so var.empty and var.shadow now report "+
				"the copy as the job's own",
				c.job, c.name, v.Pos.Line, v.Pos.Col, sourceLine(lines, v.Pos.Line), g.Pos.Line, g.Pos.Col)
		}
	}

	written := []struct{ job, name, at string }{
		{"own", "OWN", "    OWN: own"},
		{"own", "REFERENCED", "    REFERENCED: !reference [.ref, vars, FROM_REF]"},
		{"own", "FROM_EXTENDS", "    FROM_EXTENDS: extended"},
		{"writes", "WRITTEN", "    WRITTEN: job"},
		{"declined", "OWN", "    OWN: own"},
	}
	for _, w := range written {
		v, ok := p.Jobs[w.job].Variables.Values[w.name]
		if !ok {
			continue
		}
		if got := sourceLine(lines, v.Pos.Line); got != w.at {
			t.Errorf("%s:%s is placed at line %d, which is %q; a variable the job wrote keeps its own line %q",
				w.job, w.name, v.Pos.Line, got, w.at)
		}
		if v.Pos.Col != 5 {
			t.Errorf("%s:%s is placed at column %d, want 5, the first letter of its key", w.job, w.name, v.Pos.Col)
		}
	}

}

func sourceLine(lines []string, n int) string {
	if n < 1 || n > len(lines) {
		return ""
	}

	return lines[n-1]
}
