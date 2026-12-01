package cli_test

import (
	"testing"
)

func includesMatrixFixtures() map[string][]matrixRun {
	runs := func(words ...string) []matrixRun {
		argv := func(dir string) []string {
			return append(append([]string{"includes"}, words...), "-C", dir, "--no-git")
		}
		setup := func(config string) func(t *testing.T, dir string) {
			return func(t *testing.T, dir string) {
				t.Helper()
				writeTree(t, dir, map[string]string{".gitlab-ci.yml": config, "zzz.yml": "zzz_included:\n  stage: build\n  script: [make]\n"})
			}
		}

		return []matrixRun{
			{name: "a configuration with a local include", setup: setup("include:\n  - local: zzz.yml\n" + okConfig), argv: argv, code: 0},
			{name: "a configuration that does not parse", setup: setup(brokenConfig), argv: argv, code: 2},
			{name: "a directory without a configuration", setup: func(*testing.T, string) {}, argv: argv, code: 3},
		}
	}

	return map[string][]matrixRun{
		"includes list": runs("list"),
		"includes why":  runs("why", "zzz.yml"),
	}
}
