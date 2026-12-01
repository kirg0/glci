package cli_test

import (
	"strings"
	"testing"

	"github.com/kiril/glci/internal/testfs"
)

const sourceRefIncludes = "include:\n" +
	"  - local: /ci/source-$CI_PIPELINE_SOURCE.yml\n" +
	"  - local: /ci/ref-$CI_COMMIT_REF_NAME.yml\n"

const tagInclude = "include:\n  - local: /ci/tag-$CI_COMMIT_TAG.yml\n"

func profileTree(config string) map[string]string {
	return map[string]string{
		".gitlab-ci.yml":                    config,
		"ci/source-push.yml":                "on-push:\n  script: make push\n",
		"ci/source-merge_request_event.yml": "on-mr:\n  script: make mr\n",
		"ci/source-schedule.yml":            "on-schedule:\n  script: make schedule\n",
		"ci/ref-main.yml":                   "on-main:\n  script: make main\n",
		"ci/ref-v1.yml":                     "on-v1:\n  script: make v1\n",
		"ci/tag-v1.yml":                     "tag-v1:\n  script: make tag\n",
	}
}

func TestProfileFlagsReachTheIncludeFromTheCommandLine(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		config    string
		args      []string
		code      int
		stderr    string
		stderrHas string
		loaded    bool
	}{
		{name: "push and a branch", config: sourceRefIncludes, args: []string{"--source", "push", "--ref", "main"}, code: 0},
		{name: "no --source is push", config: sourceRefIncludes, args: []string{"--ref", "main"}, code: 0},
		{name: "merge_request_event attaches its file", config: sourceRefIncludes,
			args: []string{"--source", "merge_request_event", "--ref", "main"}, code: 0},
		{name: "schedule attaches its file", config: sourceRefIncludes,
			args: []string{"--source", "schedule", "--ref", "main"}, code: 0},
		{name: "a source with no file", config: sourceRefIncludes, args: []string{"--source", "web", "--ref", "main"},
			code: 2, stderrHas: `"ci/source-web.yml" does not exist`},
		{name: "refs/heads/ names the branch", config: sourceRefIncludes, args: []string{"--ref", "refs/heads/main"}, code: 0},
		{name: "a ref with no file", config: sourceRefIncludes, args: []string{"--ref", "topic"},
			code: 2, stderrHas: `"ci/ref-topic.yml" does not exist`},
		{name: "refs/tags/ names the tag as the ref", config: sourceRefIncludes, args: []string{"--ref", "refs/tags/v1"}, code: 0},
		{name: "refs/tags/ is a tag", config: tagInclude, args: []string{"--ref", "refs/tags/v1"}, code: 0},
		{name: "the same name bare is a branch, no tag", config: tagInclude, args: []string{"--ref", "v1"},
			code: 2, stderrHas: `"ci/tag-.yml" does not exist`},
		{name: "refs/heads/ is a branch, no tag", config: tagInclude, args: []string{"--ref", "refs/heads/v1"},
			code: 2, stderrHas: `"ci/tag-.yml" does not exist`},
		{name: "--profile a name with no config.yml", config: sourceRefIncludes, args: []string{"--profile", "x"},
			code: 3, loaded: true, stderrHas: "glci: profile \"x\" is not defined in .glci/config.yml\n"},
		{name: "--profile empty", config: sourceRefIncludes, args: []string{"--profile", ""},
			code: 3, stderr: "glci: invalid value \"\" for --profile: a profile name\n"},
		{name: "--source bogus", config: sourceRefIncludes, args: []string{"--source", "bogus"},
			code: 3, stderrHas: "glci: invalid value \"bogus\" for --source: one of push, web, trigger, schedule,"},
		{name: "--ref refs/tags/", config: sourceRefIncludes, args: []string{"--ref", "refs/tags/"},
			code: 3, stderr: "glci: invalid value \"refs/tags/\" for --ref: a branch name, refs/heads/<branch> or refs/tags/<tag>\n"},
		{name: "--changed empty", config: sourceRefIncludes, args: []string{"--changed", ""},
			code: 3, stderr: "glci: invalid value \"\" for --changed: a path relative to the project root\n"},
	}

	for _, command := range [][]string{{"lint"}, {"dump", "--form", "merged"}, {"dump", "--form", "typed"}} {
		for _, tt := range tests {
			t.Run(strings.Join(command, " ")+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				dir := testfs.TempDir(t)
				writeTree(t, dir, profileTree(tt.config))

				args := append(append(append([]string{}, command...), "-C", dir, "--no-git"), tt.args...)
				got := runCLI(t, args)

				if got.code != tt.code {
					t.Errorf("exit code = %d, want %d (stderr: %q)", got.code, tt.code, got.stderr)
				}
				if tt.stderr != "" && got.stderr != tt.stderr {
					t.Errorf("stderr = %q, want %q", got.stderr, tt.stderr)
				}
				if tt.stderrHas != "" && !strings.Contains(got.stderr, tt.stderrHas) {
					t.Errorf("stderr = %q, want it to mention %q", got.stderr, tt.stderrHas)
				}
				if tt.loaded && strings.Contains(got.stderr, "Profiles defined there") {
					t.Errorf("stderr = %q, want no hint: no config.yml defines a profile", got.stderr)
				}
				if tt.code == 3 && !tt.loaded && got.stdout != "" {
					t.Errorf("stdout = %q, want nothing: the command line was refused before the run", got.stdout)
				}
			})
		}
	}
}

func TestBaseRefAndChangedLeaveLintAndDumpAlone(t *testing.T) {
	t.Parallel()

	config := "build:\n  script: make\n  rules:\n    - changes: [docs/**]\n" +
		"test:\n  script: make test\n  rules:\n    - changes:\n        paths: [src/**]\n        compare_to: refs/heads/no-such-branch\n"
	flagSets := [][]string{
		{"--changed", "docs/a.md"},
		{"--changed", "src/a.go", "--changed", "README.md"},
		{"--base-ref", "no-such-ref"},
		{"--base-ref", "origin/main", "--changed", "docs/a.md"},
	}

	for _, command := range [][]string{{"lint"}, {"lint", "--output", "json"}, {"dump", "--form", "merged"}, {"dump", "--form", "typed"}} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			t.Parallel()

			dir := testfs.TempDir(t)
			writeTree(t, dir, map[string]string{".gitlab-ci.yml": config})
			base := append(append([]string{}, command...), "-C", dir, "--no-git")

			want := runCLI(t, base)
			if want.code != 0 {
				t.Fatalf("without the flags: exit code = %d, want 0 (stderr: %q)", want.code, want.stderr)
			}
			for _, fs := range flagSets {
				got := runCLI(t, append(append([]string{}, base...), fs...))
				if got.code != want.code {
					t.Errorf("%q: exit code = %d, want %d as without it", fs, got.code, want.code)
				}
				if normaliseTimes(got.stdout) != normaliseTimes(want.stdout) {
					t.Errorf("%q: stdout differs from the run without it:\n got %q\nwant %q", fs, got.stdout, want.stdout)
				}
				if normaliseTimes(got.stderr) != normaliseTimes(want.stderr) {
					t.Errorf("%q: stderr differs from the run without it:\n got %q\nwant %q", fs, got.stderr, want.stderr)
				}
			}
		})
	}
}

func normaliseTimes(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		for _, key := range []string{`"ts":`, `"duration_ms":`, `"elapsed_ms":`} {
			for {
				at := strings.Index(line, key)
				if at < 0 {
					break
				}
				end := at + len(key)
				for end < len(line) && line[end] != ',' && line[end] != '}' {
					end++
				}
				line = line[:at] + "\x00" + line[end:]
			}
		}
		lines[i] = line
	}

	return strings.Join(lines, "\n")
}
