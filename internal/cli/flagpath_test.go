package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiril/glci/internal/testfs"
)

func TestFlagPathWithALeadingSlashIsRefusedOnEveryFlag(t *testing.T) {
	t.Parallel()

	const (
		reason = "absolute filesystem path"
		values = "TARGET: x\n"
	)
	tests := []struct {
		name    string
		why     string
		args    func(repo, outside string) []string
		control func(repo, outside string) []string
	}{
		{
			name: "--input-file",
			why:  "SPEC 24.6: a flag path with one leading slash is the host root, ADR-0240 D1",
			args: func(repo, outside string) []string {
				return []string{"lint", "-C", repo, "-f", filepath.Join(repo, "ci.yml"), "--input-file", flagAbsolute(filepath.Join(outside, "in.yml"))}
			},
			control: func(repo, _ string) []string {
				return []string{"lint", "-C", repo, "-f", filepath.Join(repo, "ci.yml"), "--input-file", "in.yml"}
			},
		},
		{
			name: "--var-file",
			why:  "SPEC 24.6: a flag path with one leading slash is the host root, ADR-0240 D1",
			args: func(repo, outside string) []string {
				return []string{"lint", "-C", repo, "--var-file", flagAbsolute(filepath.Join(outside, "vars.yml"))}
			},
			control: func(repo, _ string) []string {
				return []string{"lint", "-C", repo, "--var-file", "vars.yml"}
			},
		},
		{
			name: "--fixtures literal",
			why:  "SPEC 24.6: a flag path with one leading slash is the host root, ADR-0240 D1",
			args: func(repo, outside string) []string {
				return checkArgs(repo, "--fixtures", flagAbsolute(filepath.Join(outside, "fx.yml")), "--output", "json")
			},
			control: func(repo, _ string) []string {
				return checkArgs(repo, "--fixtures", "fx/a.yml", "--output", "json")
			},
		},
		{
			name: "--fixtures glob",
			why:  "SPEC 24.6: a flag glob with one leading slash is the host root, ADR-0240 D1",
			args: func(repo, outside string) []string {
				return checkArgs(repo, "--fixtures", flagAbsolute(filepath.Join(outside, "*.yml")), "--output", "json")
			},
			control: func(repo, _ string) []string {
				return checkArgs(repo, "--fixtures", "fx/*.yml", "--output", "json")
			},
		},
		{
			name: "-f under --as-template",
			why:  "SPEC 24.6: -f of a template with one leading slash is outside the repository",
			args: func(repo, outside string) []string {
				return checkArgs(repo, "-f", flagAbsolute(filepath.Join(outside, "tpl.yml")), "--as-template", "--fixtures", "fx/a.yml", "--output", "json")
			},
			control: func(repo, _ string) []string {
				return checkArgs(repo, "-f", "templates/tpl.yml", "--as-template", "--fixtures", "fx/a.yml", "--output", "json")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			base := testfs.TempDir(t)
			repo, outside := filepath.Join(base, "repo"), filepath.Join(base, "outside")
			writeTree(t, repo, map[string]string{
				"ci.yml":            treeConfig,
				".gitlab-ci.yml":    "include:\n  - local: ci.yml\n" + okConfig,
				"in.yml":            "{}\n",
				"vars.yml":          values,
				"fx/a.yml":          treeConfig,
				"templates/tpl.yml": tplHiddenOnly,
			})
			writeTree(t, outside, map[string]string{"in.yml": "{}\n", "vars.yml": values, "fx.yml": treeConfig, "tpl.yml": tplHiddenOnly})

			control := runCLI(t, tt.control(repo, outside))
			if control.code != 0 {
				t.Fatalf("control, the relative spelling: exit code = %d, want 0 (stderr: %q)", control.code, control.stderr)
			}

			got := runCLI(t, tt.args(repo, outside))

			if got.code != 2 {
				t.Errorf("exit code = %d, want 2 (%s)\nstderr: %s", got.code, tt.why, got.stderr)
			}
			if tt.name != "-f under --as-template" && !strings.Contains(got.stderr+got.stdout, reason) {
				t.Errorf("output = %q, want it to name %q", got.stderr+got.stdout, reason)
			}
		})
	}
}

func TestTemplateBaselineOfConfigReadsASingleSlashAsTheRepositoryRoot(t *testing.T) {
	t.Parallel()

	repo := treeDir(t, map[string]string{
		".gitlab-ci.yml":   okConfig,
		".glci/config.yml": "template:\n  baseline: '/ci-baseline.json'\n",
	})

	got := runCLI(t, baselineArgs("write", repo, "--output", "json"))

	if got.code != 0 {
		t.Fatalf("baseline write: exit code = %d, want 0: a single slash in config.yml is the root of the repository, SPEC 24.6\nstderr: %s", got.code, got.stderr)
	}
	if text := readText(t, filepath.Join(repo, "ci-baseline.json")); text == "" {
		t.Errorf("ci-baseline.json at the repository root is empty, want the baseline written there")
	}
}
