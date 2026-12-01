package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/testfs"
)

func componentRepo(t *testing.T) string {
	t.Helper()

	dir := testfs.TempDir(t)
	files := map[string]string{
		"templates/build.yml": "spec:\n  inputs:\n    stage:\n      description: the stage\n---\nbuild:\n  stage: $[[ inputs.stage ]]\n  script: [make]\n",
		"README.md":           "Use gitlab.example.invalid/group/components/build@1.0.0\nor gitlab.example.invalid/group/components/build@2.0.0\n",
	}
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", name, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
	}
	mustGit(t, dir, "-c", "init.defaultBranch=main", "init")
	mustGit(t, dir, "add", "--", ".")
	mustGit(t, dir, "-c", "commit.gpgsign=false", "commit", "-m", "the build component")
	mustGit(t, dir, "tag", "1.0.0")
	mustGit(t, dir, "remote", "add", "origin", "https://gitlab.example.invalid/group/components.git")

	return dir
}

func TestComponentChecksRunOverTheRegistryAndTheRealGit(t *testing.T) {
	t.Parallel()
	skipWithoutGit(t)

	dir := componentRepo(t)
	reg, err := app.NewCheckRegistry()
	if err != nil {
		t.Fatalf("NewCheckRegistry = %v", err)
	}
	plan := reg.Plan(check.Selection{Groups: []check.Group{check.GroupEnvironment, check.GroupConfiguration}})

	tests := []struct {
		name    string
		noGit   bool
		want    map[check.ID]string
		version string
	}{
		{
			name: "git",
			want: map[check.ID]string{
				check.CompLayout: "pass", check.CompSpec: "pass", check.CompReadme: "pass", check.CompVersion: "fail",
			},
			version: "README.md:2: build@2.0.0",
		},
		{
			name:  "no git",
			noGit: true,
			want: map[check.ID]string{
				check.CompLayout: "pass", check.CompSpec: "pass", check.CompReadme: "pass", check.CompVersion: "skip/not_applicable",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := app.NewCheckEnvFor(config.Checks{}, true, app.CheckInputs{Root: dir, NoGit: tc.noGit, Environ: runtimeEnviron(nil)})
			outcomes, err := check.Run(t.Context(), plan, env, check.RunOptions{})
			if err != nil {
				t.Fatalf("Run = %v", err)
			}
			got := make(map[check.ID]string, len(tc.want))
			results := make(map[check.ID]check.Result, len(tc.want))
			for _, o := range outcomes {
				if _, ours := tc.want[o.Spec.ID]; !ours {
					continue
				}
				v := o.Result.Status.String()
				if o.Result.Status == check.StatusSkip {
					v += "/" + o.Result.Reason.String()
				}
				got[o.Spec.ID] = v
				results[o.Spec.ID] = o.Result
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("verdicts (-want +got):\n%s", diff)
			}
			if tc.version != "" {
				r := results[check.CompVersion]
				if !strings.Contains(r.Detail, tc.version) {
					t.Errorf("comp.version Detail = %q, want it to hold %q", r.Detail, tc.version)
				}
				if strings.Contains(r.Long, "build@1.0.0") {
					t.Errorf("comp.version Long = %q names build@1.0.0, whose tag exists", r.Long)
				}
			}
		})
	}
}
