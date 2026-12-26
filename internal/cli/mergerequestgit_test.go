package cli_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

const (
	tagOfMR    = `: a pipeline of source "merge_request_event" `
	neverRuns  = ` never runs for a tag`
	mrProfiles = "profiles:\n  mr:\n    source: merge_request_event\n  rel:\n    tag: true\n  both:\n    source: merge_request_event\n    tag: true\n"
)

func mrFixtureConfig(fields string) string {
	return "template:\n  fixtures:\n    - path: fixtures/mr.yml\n" + fields
}

func TestTagWithASourceThatNeverRunsForOneIsRefused(t *testing.T) {
	t.Parallel()

	refFlag := `invalid value "refs/tags/v1" for --ref`
	tests := []struct {
		name   string
		config string
		args   []string
		code   int
		want   string
	}{
		{name: "flag and flag", args: []string{"lint", "--source", "merge_request_event", "--ref", "refs/tags/v1"}, code: 3,
			want: refFlag + tagOfMR + "(--source)" + neverRuns},
		{name: "external pull request", args: []string{"lint", "--source", "external_pull_request_event", "--ref", "refs/tags/v1"}, code: 3,
			want: refFlag + `: a pipeline of source "external_pull_request_event" (--source)` + neverRuns},
		{name: "source of the profile, tag of the flag", config: mrProfiles,
			args: []string{"lint", "--profile", "mr", "--ref", "refs/tags/v1"}, code: 3,
			want: refFlag + tagOfMR + `(profile "mr")` + neverRuns},
		{name: "source of the flag, tag of the profile", config: mrProfiles,
			args: []string{"lint", "--profile", "rel", "--source", "merge_request_event"}, code: 3,
			want: `tag of profile "rel" is refused` + tagOfMR + "(--source)" + neverRuns},
		{name: "both of the profile", config: mrProfiles, args: []string{"lint", "--profile", "both"}, code: 3,
			want: `tag of profile "both" is refused` + tagOfMR + `(profile "both")` + neverRuns},
		{name: "both of the fixture", config: mrFixtureConfig("      source: merge_request_event\n      tag: true\n"),
			args: []string{"check"}, code: 3,
			want: "tag of fixture fixtures/mr.yml is refused" + tagOfMR + "(fixture fixtures/mr.yml)" + neverRuns},
		{name: "tag of the fixture, source of the flag", config: mrFixtureConfig("      tag: true\n"),
			args: []string{"check", "--source", "merge_request_event"}, code: 3,
			want: "tag of fixture fixtures/mr.yml is refused" + tagOfMR + "(--source)" + neverRuns},
		{name: "source of the fixture, tag of the flag", config: mrFixtureConfig("      source: merge_request_event\n"),
			args: []string{"check", "--ref", "refs/tags/v1"}, code: 3,
			want: refFlag + tagOfMR + "(fixture fixtures/mr.yml)" + neverRuns},
		{name: "vars", args: []string{"vars", "--source", "merge_request_event", "--ref", "refs/tags/v1"}, code: 3,
			want: refFlag + tagOfMR + "(--source)" + neverRuns},
		{name: "list", args: []string{"list", "--source", "merge_request_event", "--ref", "refs/tags/v1"}, code: 3,
			want: refFlag + tagOfMR + "(--source)" + neverRuns},
		{name: "run", args: []string{"run", "--source", "merge_request_event", "--ref", "refs/tags/v1"}, code: 3,
			want: refFlag + tagOfMR + "(--source)" + neverRuns},
		{name: "without git", args: []string{"lint", "--no-git", "--source", "merge_request_event", "--ref", "refs/tags/v1"}, code: 3,
			want: refFlag + tagOfMR + "(--source)" + neverRuns},
		{name: "one bad profile of the matrix", config: "profiles:\n  a:\n    source: push\n  z:\n    source: merge_request_event\n    tag: true\n",
			args: []string{"matrix"}, code: 3,
			want: `tag of profile "z" is refused` + tagOfMR + `(profile "z")` + neverRuns},
		{name: "the same refusal of every profile of the matrix is said once", config: "profiles:\n  a: {}\n  b: {}\n",
			args: []string{"matrix", "--source", "merge_request_event", "--ref", "refs/tags/v1"}, code: 3,
			want: refFlag + tagOfMR + "(--source)" + neverRuns},

		{name: "control: a bad profile that is not selected", config: mrProfiles, args: []string{"lint"}},
		{name: "control: profiles list judges nobody", config: mrProfiles, args: []string{"profiles", "list"}},
		{name: "control: a schedule runs for a tag", args: []string{"lint", "--source", "schedule", "--ref", "refs/tags/v1"}},
		{name: "control: a branch under MR", args: []string{"lint", "--source", "merge_request_event", "--ref", "main"}},
		{name: "control: the profile says tag: false", config: "profiles:\n  p:\n    source: merge_request_event\n    tag: false\n",
			args: []string{"lint", "--profile", "p", "--ref", "refs/tags/v1"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			files := map[string]string{".gitlab-ci.yml": okConfig, "fixtures/mr.yml": okConfig}
			if tc.config != "" {
				files[".glci/config.yml"] = tc.config
			}
			writeTree(t, dir, files)

			got := runCLI(t, append(append([]string{}, tc.args...), "-C", dir))
			if got.code != tc.code {
				t.Errorf("exit code = %d, want %d\nstdout: %q\nstderr: %q", got.code, tc.code, got.stdout, got.stderr)
			}
			if tc.want == "" {
				if strings.Contains(got.stderr+got.stdout, "never runs for a tag") {
					t.Errorf("refused\nstdout: %q\nstderr: %q", got.stdout, got.stderr)
				}
				return
			}
			if !strings.Contains(got.stderr, tc.want) {
				t.Errorf("stderr = %q, want it to contain %q", got.stderr, tc.want)
			}
			if n := strings.Count(got.stderr, "never runs for a tag"); n != 1 {
				t.Errorf("stderr holds %d refusals, want 1: %q", n, got.stderr)
			}
		})
	}
}

func TestTagAndBaseRefRefusalsComeInOneList(t *testing.T) {
	t.Parallel()

	dir := baseRefRepo(t, map[string]string{".gitlab-ci.yml": okConfig})
	got := runCLI(t, []string{"lint", "-C", dir, "--source", "merge_request_event", "--ref", "refs/tags/v1", "--base-ref", "nope"})
	if got.code != 3 {
		t.Errorf("exit code = %d, want 3\nstderr: %q", got.code, got.stderr)
	}
	tag := strings.Index(got.stderr, `invalid value "refs/tags/v1" for --ref`+tagOfMR+"(--source)"+neverRuns)
	base := strings.Index(got.stderr, `invalid value "nope" for --base-ref`)
	if tag < 0 || base < 0 || tag > base {
		t.Errorf("stderr = %q, want the refusal of the tag and then the one of the base ref", got.stderr)
	}
}

func varsRow(t *testing.T, out cliRun, name string) []string {
	t.Helper()

	for _, line := range strings.Split(out.stdout, "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == name {
			return f
		}
	}
	t.Fatalf("no row of %s\ncode %d\nstdout: %q\nstderr: %q", name, out.code, out.stdout, out.stderr)

	return nil
}

func gitLine(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}

	return strings.TrimSpace(string(out))
}

func mrRepo(t *testing.T) string {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not on PATH (%v); this case asks the real git and is obligatory in CI, where it is installed", err)
	}
	root := testfs.TempDir(t)
	src := filepath.Join(root, "src")
	commit := func(dir, name string) {
		writeTree(t, dir, map[string]string{name: name + "\n"})
		gitRun(t, dir, "add", "--all")
		gitRun(t, dir, "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", name)
	}
	writeTree(t, src, map[string]string{".gitlab-ci.yml": okConfig})
	gitInit(t, src)
	commit(src, "one")
	gitRun(t, src, "branch", "older")
	commit(src, "two")
	gitRun(t, src, "checkout", "--quiet", "-b", "feature")
	commit(src, "three")
	commit(src, "three-more")
	gitRun(t, src, "checkout", "--quiet", "main")
	commit(src, "four")
	dst := filepath.Join(root, "clone")
	gitRun(t, root, "clone", "--quiet", "--branch", "feature", src, dst)

	return dst
}

func TestVarsOfAMergeRequestComeFromGit(t *testing.T) {
	t.Parallel()

	dir := mrRepo(t)
	tests := []struct {
		name    string
		args    []string
		against string
		target  string
	}{
		{name: "no base ref", against: "origin/main", target: "main"},
		{name: "a branch of the remote", args: []string{"--base-ref", "older"}, against: "origin/older", target: "older"},
		{name: "a revision", args: []string{"--base-ref", "HEAD~1"}, against: "HEAD~1", target: "main"},
		{name: "changed paths keep the base", args: []string{"--changed", "a.txt"}, against: "origin/main", target: "main"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, append([]string{"vars", "-C", dir, "--source", "merge_request_event"}, tc.args...))
			want := gitLine(t, dir, "merge-base", tc.against, "HEAD")
			if v := varsRow(t, got, "CI_MERGE_REQUEST_DIFF_BASE_SHA")[1]; v != want {
				t.Errorf("CI_MERGE_REQUEST_DIFF_BASE_SHA = %s, want git merge-base %s HEAD = %s", v, tc.against, want)
			}
			if v := varsRow(t, got, "CI_MERGE_REQUEST_TARGET_BRANCH_NAME")[1]; v != tc.target {
				t.Errorf("CI_MERGE_REQUEST_TARGET_BRANCH_NAME = %s, want %s", v, tc.target)
			}
		})
	}
}

func TestVarsOfAMergeRequestWithoutAMergeBase(t *testing.T) {
	t.Parallel()

	dir := mrRepo(t)
	got := runCLI(t, []string{"vars", "-C", dir, "--no-git", "--source", "merge_request_event", "--base-ref", "older"})
	row := strings.Join(varsRow(t, got, "CI_MERGE_REQUEST_DIFF_BASE_SHA"), " ")
	if !strings.Contains(row, `"" predefined (unknown): no merge base: `) {
		t.Errorf("row = %q, want an unknown value with the reason of git", row)
	}
	if v := varsRow(t, got, "CI_MERGE_REQUEST_TARGET_BRANCH_NAME")[1]; v != "older" {
		t.Errorf("target branch = %s, want the base ref as written", v)
	}
}

func TestVarsTakeTheProjectIDOfLocalYml(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		local string
		args  []string
		code  int
		want  string
		err   string
	}{
		{name: "stated", local: "project_id: 42\n", want: "42"},
		{name: "a flag variable wins", local: "project_id: 42\n", args: []string{"--var", "CI_PROJECT_ID=99"}, want: "99"},
		{name: "zero", local: "project_id: 0\n", code: 3, err: ".glci/local.yml:1:1: project_id must be a positive integer, got 0"},
		{name: "quoted", local: "project_id: \"42\"\n", code: 3, err: ".glci/local.yml:1:13: project_id must be an integer"},
		{name: "overflow", local: "project_id: 9223372036854775808\n", code: 3, err: ".glci/local.yml:1:13: project_id is out of range for an integer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeTree(t, dir, map[string]string{".gitlab-ci.yml": okConfig, ".glci/local.yml": tc.local})

			got := runCLI(t, append([]string{"vars", "-C", dir, "--no-git"}, tc.args...))
			if got.code != tc.code {
				t.Fatalf("exit code = %d, want %d\nstderr: %q", got.code, tc.code, got.stderr)
			}
			if tc.err != "" {
				if !strings.Contains(got.stderr, tc.err) {
					t.Errorf("stderr = %q, want it to contain %q", got.stderr, tc.err)
				}
				return
			}
			if v := varsRow(t, got, "CI_PROJECT_ID")[1]; v != tc.want {
				t.Errorf("CI_PROJECT_ID = %s, want %s", v, tc.want)
			}
		})
	}
}

func TestVarsOfAScheduleOnATag(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	writeTree(t, dir, map[string]string{".gitlab-ci.yml": okConfig})

	got := runCLI(t, []string{"vars", "-C", dir, "--no-git", "--source", "schedule", "--ref", "refs/tags/v1"})
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %q", got.code, got.stderr)
	}
	if v := varsRow(t, got, "CI_COMMIT_TAG")[1]; v != "v1" {
		t.Errorf("CI_COMMIT_TAG = %s, want v1", v)
	}
}
