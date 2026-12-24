package cli_test

import (
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

const mergeRequestIncludes = "include:\n" +
	"  - local: /ci/source-$CI_MERGE_REQUEST_SOURCE_BRANCH_NAME.yml\n" +
	"  - local: /ci/target-$CI_MERGE_REQUEST_TARGET_BRANCH_NAME.yml\n" +
	"  - local: /ci/mr-$CI_MERGE_REQUEST_IID.yml\n" +
	"workflow:\n" +
	"  name: \"MR !$CI_MERGE_REQUEST_IID $CI_MERGE_REQUEST_SOURCE_BRANCH_NAME into $CI_MERGE_REQUEST_TARGET_BRANCH_NAME\"\n"

func TestMergeRequestVariablesReachTheIncludeFromTheCommandLine(t *testing.T) {
	t.Parallel()

	const sha = "0123456789abcdef0123456789abcdef01234567"
	tests := []struct {
		name      string
		args      []string
		code      int
		stderrHas []string
	}{
		{name: "merge request, no base ref: the default branch is the target",
			args: []string{"--source", "merge_request_event", "--ref", "feature/x"}, code: 0},
		{name: "merge request under --strict-vars",
			args: []string{"--source", "merge_request_event", "--ref", "feature/x", "--strict-vars"}, code: 0},
		{name: "the base ref is the target branch",
			args: []string{"--source", "merge_request_event", "--ref", "feature/x", "--base-ref", "develop"}, code: 0},
		{name: "origin/ is taken off the base ref",
			args: []string{"--source", "merge_request_event", "--ref", "feature/x", "--base-ref", "origin/develop"}, code: 0},
		{name: "refs/heads/ is taken off the base ref",
			args: []string{"--source", "merge_request_event", "--ref", "feature/x", "--base-ref", "refs/heads/develop"}, code: 0},
		{name: "a sha base ref names no branch: the default branch is the target",
			args: []string{"--source", "merge_request_event", "--ref", "feature/x", "--base-ref", sha}, code: 0},
		{name: "a base ref with no file is the target all the same",
			args: []string{"--source", "merge_request_event", "--ref", "feature/x", "--base-ref", "stable"},
			code: 2, stderrHas: []string{`"ci/target-stable.yml" does not exist`}},
		{name: "the source branch is the ref",
			args: []string{"--source", "merge_request_event", "--ref", "topic"},
			code: 2, stderrHas: []string{`"ci/source-topic.yml" does not exist`}},
		{name: "push has no merge request to synthesise",
			args: []string{"--source", "push", "--ref", "feature/x"},
			code: 2, stderrHas: []string{`"ci/source-.yml" does not exist`}},
	}

	for _, command := range [][]string{{"lint"}, {"dump", "--form", "merged"}} {
		for _, tt := range tests {
			t.Run(strings.Join(command, " ")+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				dir := testfs.TempDir(t)
				writeTree(t, dir, map[string]string{
					".gitlab-ci.yml":          mergeRequestIncludes,
					"ci/source-feature/x.yml": "from-source:\n  script: make source\n",
					"ci/target-main.yml":      "into-main:\n  script: make main\n",
					"ci/target-develop.yml":   "into-develop:\n  script: make develop\n",
					"ci/mr-1.yml":             "mr-1:\n  script: make mr\n",
				})

				args := append(append(append([]string{}, command...), "-C", dir, "--no-git"), tt.args...)
				got := runCLI(t, args)

				if got.code != tt.code {
					t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
				}
				for _, want := range tt.stderrHas {
					if !strings.Contains(got.stderr, want) {
						t.Errorf("stderr = %q, want it to mention %q", got.stderr, want)
					}
				}
				if tt.code == 0 && strings.Contains(got.stderr, "does not exist") {
					t.Errorf("stderr = %q, want every include attached", got.stderr)
				}
			})
		}
	}
}

func TestPushLeavesEveryMergeRequestVariableEmptyInTheInclude(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"source-$CI_MERGE_REQUEST_SOURCE_BRANCH_NAME", "target-$CI_MERGE_REQUEST_TARGET_BRANCH_NAME", "mr-$CI_MERGE_REQUEST_IID"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeTree(t, dir, map[string]string{".gitlab-ci.yml": "include:\n  - local: /ci/" + name + ".yml\n"})

			got := runCLI(t, []string{"lint", "-C", dir, "--no-git", "--source", "push", "--ref", "feature/x"})

			prefix, _, _ := strings.Cut(name, "$")
			want := `"ci/` + prefix + `.yml" does not exist`
			if got.code != 2 || !strings.Contains(got.stderr, want) {
				t.Errorf("exit code = %d, stderr = %q, want 2 and a mention of %q", got.code, got.stderr, want)
			}
		})
	}
}

func TestLintTakesTheMotivatingCommandLine(t *testing.T) {
	t.Parallel()

	dir := testfs.TempDir(t)
	writeTree(t, dir, map[string]string{".gitlab-ci.yml": "a:\n  script: make\n"})
	got := runCLI(t, []string{"lint", "-C", dir, "--no-git", "--source", "merge_request_event", "--ref", "feature/x", "--non-interactive", "--fail-on", "warn"})

	if got.code != 0 {
		t.Errorf("exit code = %d, want 0: both flags are honoured, and lint runs no check for them to act on (stderr: %q)", got.code, got.stderr)
	}
}
