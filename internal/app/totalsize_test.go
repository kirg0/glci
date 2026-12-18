package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/errs"
)

const totalConfig = "version: 1\ngitlab:\n  limits:\n    ci_max_total_yaml_size_bytes: 120\n"

const totalSmall = "inner:\n  script: [make]\n"

func totalRefusals(list errs.List) []errs.Error {
	var out []errs.Error
	for _, e := range list.Errs {
		if e.Code == "inc.limits" && strings.Contains(e.Msg, "ci_max_total_yaml_size_bytes is 120") {
			out = append(out, e)
		}
	}

	return out
}

func TestATriggerIncludeChildHasItsOwnTotalSizeList(t *testing.T) {
	t.Parallel()

	includes := func(names ...string) string {
		return "include:\n  - local: " + strings.Join(names, "\n  - local: ") + "\n"
	}
	tests := []struct {
		name  string
		files map[string]string
		want  int
		why   string
	}{
		{
			name: "three files in the parent and three in the child are two lists",
			files: map[string]string{
				".gitlab-ci.yml": includes("p1.yml", "p2.yml", "p3.yml") + "child:\n  trigger:\n    include:\n      - local: c1.yml\n      - local: c2.yml\n      - local: c3.yml\n",
				"p1.yml":         totalSmall, "p2.yml": "p2:\n  script: [make]\n", "p3.yml": "p3:\n  script: [make]\n",
				"c1.yml": totalSmall, "c2.yml": "c2:\n  script: [make]\n", "c3.yml": "c3:\n  script: [make]\n",
			},
			want: 0,
			why:  "40 x 3 = 120 is not over 120 in each list",
		},
		{
			name: "a child file with four includes is refused inside the child",
			files: map[string]string{
				".gitlab-ci.yml": "child:\n  trigger:\n    include: child.yml\n",
				"child.yml":      includes("c1.yml", "c2.yml", "c3.yml", "c4.yml") + totalSmall,
				"c1.yml":         totalSmall, "c2.yml": "c2:\n  script: [make]\n", "c3.yml": "c3:\n  script: [make]\n", "c4.yml": "c4:\n  script: [make]\n",
			},
			want: 1,
			why:  "the four includes of the child file are one list of the child run",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tt.files[".glci/config.yml"] = totalConfig
			root := writeRepo(t, tt.files)
			res, err := app.Lint(context.Background(), app.LintOptions{File: ".gitlab-ci.yml", Root: root, NoGit: true, GitLabVersion: pinnedVersion}, emitter(&recorder{}))
			if err != nil {
				t.Fatalf("Lint: %v", err)
			}

			found := totalRefusals(res.Diags)
			if len(found) != tt.want {
				t.Fatalf("why: %s\ntotal-size refusals = %v, want %d; full list: %.600v", tt.why, found, tt.want, res.Diags.Error())
			}
			if tt.want == 1 && !strings.HasPrefix(found[0].Msg, "jobs:child:trigger:include: include: local \"c4.yml\" brings this include list to 4 files") {
				t.Errorf("why: %s\nrefusal = %q, want it raised from the child run like its other errors", tt.why, found[0].Msg)
			}
		})
	}
}
