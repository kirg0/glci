//go:build docker

package cli_test

import (
	"testing"
)

const pullImageConfig = "stages: [build]\ncompile:\n  stage: build\n  image: zzz/pull-probe:1\n  script: [make]\n"

func TestCheckPullPolicyReachesImagePresent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		extra   []string
		verdict string
		detail  string
		why     string
	}{
		{"missing", []string{"--pull", "missing"}, "pass", "1 image available: 1 local, 0 pullable", "the stand-in runtime holds every image, and missing looks there first"},
		{"never", []string{"--pull", "never"}, "pass", "1 image available: 1 local, 0 pullable", "never is satisfied by the local image"},
		{"no flag", nil, "pass", "1 image available: 1 local, 0 pullable", "control: the default is missing"},
		{"always", []string{"--pull", "always"}, "fail", "1 image not available: zzz/pull-probe:1", "always skips the local image and asks the registry, which the test proxy refuses"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": pullImageConfig})
			got := runCLI(t, checkArgs(dir, append([]string{"--output", "json"}, tc.extra...)...))
			img := checksByID(t, streamedChecks(t, got.stdout))["img.present"]
			if img.verdict() != tc.verdict || img.Detail != tc.detail {
				t.Errorf("img.present = %s %q, want %s %q (%s)\nstderr: %s", img.verdict(), img.Detail, tc.verdict, tc.detail, tc.why, got.stderr)
			}
		})
	}
}

func TestCheckRefusesAnUnknownPullValue(t *testing.T) {
	t.Parallel()

	const want = "glci: unknown value \"sometimes\" for --pull, expected one of always, missing, never\n"
	for _, extra := range [][]string{{"--pull", "sometimes"}, {"--pull", "sometimes", "--output", "json"}, {"--pull", ""}} {
		t.Run(extra[1], func(t *testing.T) {
			t.Parallel()

			dir := treeDir(t, map[string]string{".gitlab-ci.yml": pullImageConfig})
			got := runCLI(t, checkArgs(dir, extra...))
			if got.code != 3 || got.stdout != "" {
				t.Errorf("exit code %d, stdout %q; want 3 and nothing", got.code, got.stdout)
			}
			if extra[1] == "sometimes" && got.stderr != want {
				t.Errorf("stderr = %q, want %q", got.stderr, want)
			}
		})
	}
}
