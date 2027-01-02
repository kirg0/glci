package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/model"
)

func TestJobAndWorkflowExistsReadTheCommit(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	forms := []struct {
		name     string
		ci       string
		workflow bool
	}{
		{name: "job rules", ci: "build:\n  script: [make]\n  rules:\n    - exists: [out/marker]\n"},
		{name: "workflow rules", workflow: true, ci: "workflow:\n  rules:\n    - exists: [out/marker]\n    - when: never\nbuild:\n  script: [make]\n"},
	}
	states := []struct {
		name      string
		committed bool
		worktree  bool
		noGit     bool
		want      bool
		reasonHas string
	}{
		{name: "marker committed", committed: true, want: true},
		{name: "marker only in the working directory", worktree: true, want: false},
		{name: "no marker", want: false},
		{name: "no git", noGit: true, want: true, reasonHas: "were not listed"},
	}

	for _, f := range forms {
		for _, s := range states {
			t.Run(f.name+", "+s.name, func(t *testing.T) {
				t.Parallel()

				files := map[string]string{".gitlab-ci.yml": f.ci, "out/other": "x\n"}
				if s.committed {
					files["out/marker"] = "x\n"
				}
				root := writeRepo(t, files)
				mustGit(t, root, "init", "--initial-branch=main")
				mustGit(t, root, "add", "-A")
				mustGit(t, root, "-c", "commit.gpgsign=false", "commit", "-m", "tree")
				if s.worktree {
					if err := os.WriteFile(filepath.Join(root, "out", "marker"), []byte("x\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}

				in, res, err := app.JobsInputFor(context.Background(), "list", app.LintOptions{
					File: ".gitlab-ci.yml", Root: root, NoGit: s.noGit,
					Environ: []string{}, GitLabVersion: pinnedVersion,
				}, emitter(&recorder{}))
				if err != nil {
					t.Fatalf("JobsInputFor: %v", err)
				}
				if res.Failed() {
					t.Fatalf("diagnostics: %s", res.Diags.Error())
				}

				var have bool
				var decision model.RuleDecision
				if in != nil {
					for _, j := range in.Jobs {
						if j.Name == "build" {
							decision = j.Decision
							have = j.Included
						}
					}
					if f.workflow {
						have = in.Created
					}
				}
				var reasons []string
				for _, ev := range decision.Evaluations {
					for _, c := range ev.Clauses {
						reasons = append(reasons, c.Reason)
					}
				}
				if have != s.want {
					t.Errorf("job included / pipeline created = %v, want %v; reasons %q", have, s.want, reasons)
				}
				if s.reasonHas != "" && !f.workflow && !strings.Contains(strings.Join(reasons, "\n"), s.reasonHas) {
					t.Errorf("reasons = %q, want one holding %q", reasons, s.reasonHas)
				}
			})
		}
	}
}
