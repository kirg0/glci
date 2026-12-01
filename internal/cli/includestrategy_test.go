package cli_test

import (
	"strings"
	"testing"
)

func TestLintOverIncludeStrategies(t *testing.T) {
	t.Parallel()

	const (
		remote = "https://zzz.example/ci/a.yml"
		root   = "zzz_root:\n  script: [echo zzz]\n"
	)
	remoteCI := "include:\n  - remote: " + remote + "\n" + root
	projectCI := "include:\n  - project: g/p\n    ref: main\n    file: ci/a.yml\n" + root
	rule := func(body string) string { return "includes:\n  - match: " + remote + "\n    " + body }

	tests := []struct {
		name   string
		why    string
		files  map[string]string
		code   int
		stdout string
		stderr string
	}{
		{
			name:   "skip is a warning and the exit code stays 0",
			why:    "ADR-0349 D8: inc.skipped is Warn",
			files:  map[string]string{".gitlab-ci.yml": remoteCI, ".glci/config.yml": rule("strategy: skip\n    reason: zzz reason\n")},
			code:   0,
			stderr: `remote file "` + remote + `" is skipped by strategy skip: zzz reason`,
		},
		{
			name: "http on a project include is a Block of the form",
			why:  "ADR-0349 D4",
			files: map[string]string{
				".gitlab-ci.yml":   projectCI,
				".glci/config.yml": "includes:\n  - match: g/p@main:ci/a.yml\n    strategy: http\n",
			},
			code:   2,
			stderr: `strategy "http" does not apply to include:project "g/p@main:ci/a.yml"`,
		},
		{
			name:   "gitlab_api on a remote include is a Block of the form",
			why:    "ADR-0349 D4",
			files:  map[string]string{".gitlab-ci.yml": remoteCI, ".glci/config.yml": rule("strategy: gitlab_api\n    url: https://gitlab.zzz.example\n")},
			code:   2,
			stderr: `strategy "gitlab_api" does not apply to include:remote "` + remote + `"`,
		},
		{
			name:   "local_file with a missing copy is a Block of the form",
			why:    "ADR-0349 D6",
			files:  map[string]string{".gitlab-ci.yml": remoteCI, ".glci/config.yml": rule("strategy: local_file\n    path: vendor/none.yml\n")},
			code:   2,
			stderr: `local_file copy "vendor/none.yml" of remote file "` + remote + `" does not exist`,
		},
		{
			name: "pinned over a copy of another sum is a Block of the form",
			why:  "ADR-0349 D6",
			files: map[string]string{
				".gitlab-ci.yml":   remoteCI,
				"vendor/a.yml":     "zzz_copy:\n  script: [echo zzz]\n",
				".glci/config.yml": rule("strategy: pinned\n    file: vendor/a.yml\n    sha256: \"" + strings.Repeat("a", 64) + "\"\n"),
			},
			code:   2,
			stderr: `pinned copy "vendor/a.yml" of remote file "` + remote + `" has sha256 `,
		},
		{
			name:   "cached over an empty cache is a Block of the form",
			why:    "ADR-0349 D7",
			files:  map[string]string{".gitlab-ci.yml": remoteCI, ".glci/config.yml": rule("strategy: cached\n")},
			code:   2,
			stderr: `has no copy in the include cache, and strategy cached forbids fetching it`,
		},
		{
			name:   "a rule with a missing required field is a configuration error",
			why:    "ADR-0349 D5; SPEC §4.3: an invalid .glci/config.yml is code 3",
			files:  map[string]string{".gitlab-ci.yml": remoteCI, ".glci/config.yml": rule("strategy: local_file\n")},
			code:   3,
			stderr: `includes[0].path is required by strategy "local_file"`,
		},
		{
			name:   "a field the strategy does not read is a configuration error",
			why:    "ADR-0349 D5; SPEC §4.3: an invalid .glci/config.yml is code 3",
			files:  map[string]string{".gitlab-ci.yml": remoteCI, ".glci/config.yml": rule("strategy: cached\n    path: vendor/a.yml\n")},
			code:   3,
			stderr: `includes[0].path is not read by strategy "cached"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, tt.files)
			args := []string{"lint", "-C", dir, "--no-git"}

			got := runCLI(t, args)

			if got.code != tt.code {
				t.Errorf("exit code = %d, want %d (%s)\nstdout: %s\nstderr: %s", got.code, tt.code, tt.why, got.stdout, got.stderr)
			}
			if !strings.Contains(got.stderr+got.stdout, tt.stderr) {
				t.Errorf("output holds no %q (%s)\nstdout: %s\nstderr: %s", tt.stderr, tt.why, got.stdout, got.stderr)
			}
		})
	}
}
