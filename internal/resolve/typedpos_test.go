package resolve_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/errs"
)

const typedPosInclude = "tpl.yml"

func TestDiagnosticsNameTheFileThatHoldsTheNode(t *testing.T) {
	t.Parallel()

	const includeIt = "include:\n  - local: " + typedPosInclude + "\n"
	tests := []struct {
		what     string
		ci, tpl  string
		code     string
		file, at string
	}{
		{
			what: "a job of an include without script",
			ci:   includeIt + "root-job:\n  script: [make]\n",
			tpl:  "tpl-job:\n  stage: test\n",
			code: "cfg.script", file: typedPosInclude, at: "tpl-job:",
		},
		{
			what: "a job of the root without script next to an include",
			ci:   includeIt + "root-job:\n  stage: test\n",
			tpl:  "tpl-job:\n  script: [make]\n",
			code: "cfg.script", file: rootFile, at: "root-job:",
		},
		{
			what: "a value of a job of an include",
			ci:   includeIt + "root-job:\n  script: [make]\n",
			tpl:  "tpl-job:\n  script: [make]\n  when: sometimes\n",
			code: "cfg.schema", file: typedPosInclude, at: "when: sometimes",
		},
		{
			what: "a rules:if of a job of an include",
			ci:   includeIt + "root-job:\n  script: [make]\n",
			tpl:  "tpl-job:\n  script: [make]\n  rules:\n    - if: '$A =='\n",
			code: "cfg.rules", file: typedPosInclude, at: "'$A =='",
		},
		{
			what: "a key a root job extends from an include",
			ci:   includeIt + "root-job:\n  extends: .tpl\n  script: [make]\n",
			tpl:  ".tpl:\n  environment: production\n",
			code: "cfg.accepted", file: typedPosInclude, at: "environment: production",
		},
		{
			what: "a key a root job writes over an extends from an include",
			ci:   includeIt + "root-job:\n  extends: .tpl\n  script: [make]\n  environment: staging\n",
			tpl:  ".tpl:\n  environment: production\n",
			code: "cfg.accepted", file: rootFile, at: "environment: staging",
		},
		{
			what: "an extends of a job of an include",
			ci:   includeIt + "root-job:\n  script: [make]\n",
			tpl:  "tpl-job:\n  extends: .nope\n  script: [make]\n",
			code: "cfg.extends", file: typedPosInclude, at: "extends: .nope",
		},
		{
			what: "a !reference of a job of an include",
			ci:   includeIt + "root-job:\n  script: [make]\n",
			tpl:  "tpl-job:\n  script: !reference [.none, script]\n",
			code: "cfg.reference", file: typedPosInclude, at: "!reference [.none, script]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.what, func(t *testing.T) {
			t.Parallel()

			st := rulePosState(t, rulePosCase{CI: tt.ci, Files: map[string]string{typedPosInclude: tt.tpl}})
			var found []errs.Error
			for _, d := range append(st.Diag.Errs, st.Warnings.Errs...) {
				if d.Code == tt.code {
					found = append(found, d)
				}
			}
			if len(found) != 1 {
				t.Fatalf("%d %s diagnostics, want 1: errors %v, warnings %v", len(found), tt.code, st.Diag, st.Warnings)
			}
			pos := found[0].Pos
			if pos.File != tt.file {
				t.Fatalf("%s at %s, want the file %q", tt.code, pos, tt.file)
			}
			src := map[string]string{rootFile: tt.ci, typedPosInclude: tt.tpl}[tt.file]
			l := sourceLine(strings.Split(src, "\n"), pos.Line)
			if pos.Col < 1 || pos.Col > len(l) || !strings.HasPrefix(l[pos.Col-1:], tt.at) {
				t.Errorf("%s at %s reads %q, want %q", tt.code, pos, l, tt.at)
			}
		})
	}
}
