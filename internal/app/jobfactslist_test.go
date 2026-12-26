package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/testfs"
)

func TestListVariablesConfigPath(t *testing.T) {
	t.Parallel()

	outside := filepath.Join(testfs.TempDir(t), "outside.yml")
	if err := os.WriteFile(outside, []byte(varlistConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	flag := func(value string) listedRow {
		return listedRow{Value: value, Defined: true, Level: "predefined", Source: "flag", Origin: "flag"}
	}
	def := listedRow{Value: ".gitlab-ci.yml", Defined: true, Level: "predefined", Source: "default", Origin: "default"}

	tests := []struct {
		name       string
		file       func(root string) string
		asTemplate bool
		environ    []string
		want       listedRow
		why        string
	}{
		{name: "the default file", file: func(string) string { return ".gitlab-ci.yml" }, want: def, why: "-f of the root pipeline is the setting"},
		{name: "another file", file: func(string) string { return "ci/other.yml" }, want: flag("ci/other.yml"), why: "-f of the root pipeline is the setting"},
		{name: "a path cleaned lexically", file: func(string) string { return "./ci/../ci/other.yml" }, want: flag("ci/other.yml"), why: "-f of the root pipeline is the setting"},
		{name: "a full path", file: func(root string) string { return filepath.Join(root, "ci", "other.yml") }, want: flag("ci/other.yml"), why: "relative to the root, with slashes"},
		{name: "as a template", file: func(string) string { return "ci/other.yml" }, asTemplate: true, want: def, why: "a template is no project configuration"},
		{name: "a file outside the root", file: func(string) string { return outside }, want: def, why: "-f of the root pipeline is the setting"},
		{name: "the environment over -f", file: func(string) string { return "ci/other.yml" }, environ: []string{"GITLAB_CI=true", "CI_CONFIG_PATH=env.yml"},
			want: listedRow{Value: "env.yml", Defined: true, Level: "predefined", Source: "environment", Origin: "environment"}, why: "-f of the root pipeline is the setting"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := writeRepo(t, map[string]string{".gitlab-ci.yml": varlistConfig, "ci/other.yml": varlistConfig})
			opts := varsOptions(root)
			opts.File = tt.file(root)
			opts.Environ = append(opts.Environ, tt.environ...)
			if tt.asTemplate {
				opts.AsTemplate = new(true)
			}

			_, rec := listVariables(t, opts)
			got := listedRows(t, rec)["CI_CONFIG_PATH"]
			got.Reason = ""
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("CI_CONFIG_PATH (-want +got), why: %s\n%s", tt.why, diff)
			}
		})
	}
}

func TestListVariablesTagMessageFromGit(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("no git: %v", err)
	}
	root := writeRepo(t, map[string]string{".gitlab-ci.yml": varlistConfig})
	nothing := filepath.Join(root, "no-such-gitconfig")
	for _, args := range [][]string{
		{"-c", "init.defaultBranch=main", "init"},
		{"add", "--", ".gitlab-ci.yml"},
		{"commit", "-m", "zzz commit"},
		{"tag", "-a", "-m", "release for $CI_COMMIT_TAG", "v1"},
		{"tag", "v2"},
	} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=zzz", "-c", "user.email=zzz@example.invalid",
			"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+nothing, "GIT_CONFIG_SYSTEM="+nothing)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}

	predef := func(value string) listedRow {
		return listedRow{Value: value, Defined: true, Level: "predefined", Source: "git", Origin: "git"}
	}
	tests := []struct {
		name  string
		ref   string
		noGit bool
		want  listedRow
	}{
		{name: "annotated, listed as written", ref: "v1", want: predef("release for $CI_COMMIT_TAG")},
		{name: "lightweight", ref: "v2", want: predef("")},
		{name: "no such tag", ref: "v3", want: listedRow{Defined: true, Level: "predefined", Source: "unknown", Origin: "unknown"}},
		{name: "no git", ref: "v1", noGit: true, want: listedRow{Defined: true, Level: "predefined", Source: "unknown", Origin: "unknown"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := varsOptions(root)
			opts.NoGit = tt.noGit
			opts.ProfileInput = app.ProfileInput{Profile: "default", Source: "push", Ref: tt.ref, RefTag: true}

			_, rec := listVariables(t, opts)
			got := listedRows(t, rec)["CI_COMMIT_TAG_MESSAGE"]
			got.Reason = ""
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("CI_COMMIT_TAG_MESSAGE (-want +got):\n%s", diff)
			}
		})
	}
}
