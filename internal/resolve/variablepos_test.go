package resolve_test

import (
	"strings"
	"testing"

	"github.com/kiril/glci/internal/model"
)

const variablePosInclude = "vars.yml"

func TestVariablePositionsNameTheFileThatDeclaresThem(t *testing.T) {
	t.Parallel()

	c := rulePosCase{
		CI: "include:\n  - local: " + variablePosInclude + "\n" +
			"variables:\n  ROOT_GLOBAL: root\n" +
			"root-job:\n  extends: .tpl\n  variables:\n    ROOT_OWN: own\n  script: [make]\n",
		Files: map[string]string{
			variablePosInclude: "variables:\n  INCLUDED_GLOBAL: included\n" +
				".tpl:\n  variables:\n    FROM_TPL: template\n" +
				"included-job:\n  variables:\n    INCLUDED_OWN: own\n  script: [make]\n",
		},
	}
	files := map[string]string{rootFile: c.CI, variablePosInclude: c.Files[variablePosInclude]}

	st := rulePosState(t, c)
	if !st.Diag.IsEmpty() || st.Typed == nil {
		t.Fatalf("phases 1 to 8: typed %t, diagnostics %v", st.Typed != nil, st.Diag)
	}
	p := st.Typed

	jobVar := func(job, name string) (model.Variable, bool) {
		j, ok := p.Jobs[job]
		if !ok {
			return model.Variable{}, false
		}
		v, ok := j.Variables.Values[name]

		return v, ok
	}
	global := func(name string) (model.Variable, bool) {
		v, ok := p.Variables.Values[name]

		return v, ok
	}

	tests := []struct {
		what string
		get  func() (model.Variable, bool)
		file string
		at   string
	}{
		{what: "a global of the root", get: func() (model.Variable, bool) { return global("ROOT_GLOBAL") }, file: rootFile, at: "ROOT_GLOBAL: root"},
		{what: "a global of an include", get: func() (model.Variable, bool) { return global("INCLUDED_GLOBAL") }, file: variablePosInclude, at: "INCLUDED_GLOBAL: included"},
		{what: "a variable a root job writes", get: func() (model.Variable, bool) { return jobVar("root-job", "ROOT_OWN") }, file: rootFile, at: "ROOT_OWN: own"},
		{what: "a variable a root job extends from an include", get: func() (model.Variable, bool) { return jobVar("root-job", "FROM_TPL") }, file: variablePosInclude, at: "FROM_TPL: template"},
		{what: "a variable a job of an include writes", get: func() (model.Variable, bool) { return jobVar("included-job", "INCLUDED_OWN") }, file: variablePosInclude, at: "INCLUDED_OWN: own"},
	}

	for _, tt := range tests {
		v, ok := tt.get()
		if !ok {
			t.Errorf("%s: missing after phase 8", tt.what)

			continue
		}
		if v.Pos.File != tt.file {
			t.Errorf("%s: pos.file = %q, want %q, the file that declares it", tt.what, v.Pos.File, tt.file)

			continue
		}
		l := sourceLine(strings.Split(files[tt.file], "\n"), v.Pos.Line)
		if v.Pos.Col < 1 || v.Pos.Col > len(l) || l[v.Pos.Col-1:] != tt.at {
			t.Errorf("%s: %s:%d:%d reads %q, want %q", tt.what, v.Pos.File, v.Pos.Line, v.Pos.Col, l, tt.at)
		}
	}
}
