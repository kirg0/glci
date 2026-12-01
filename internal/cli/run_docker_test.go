//go:build docker

package cli_test

import (
	"testing"
)

const jobStartRefusal = "the job has no image"

const runTakesRuntimeFlags = true

const jobRefusalEmitsJobEvents = true

func TestRunTakesPullPrivilegedAndDockerHostWhereCheckDoes(t *testing.T) {
	t.Parallel()

	dir := treeDir(t, map[string]string{".gitlab-ci.yml": treeConfig})
	tests := []struct {
		name   string
		args   []string
		code   int
		stderr string
		why    string
	}{
		{"pull never reaches the job start", []string{"--pull", "never"}, 3, "glci: job \"compile\": the job has no image\n", "the flag passes the gate and the first job fails on its own image"},
		{"pull unknown", []string{"--pull", "sometimes"}, 3, "glci: unknown value \"sometimes\" for --pull, expected one of always, missing, never\n", "the policy is validated as check validates it"},
		{"pull empty", []string{"--pull", ""}, 3, "glci: unknown value \"\" for --pull, expected one of always, missing, never\n", "an explicit empty policy is not the default"},
		{"privileged reaches the job start", []string{"--privileged"}, 3, "glci: job \"compile\": the job has no image\n", "the flag passes the gate and the first job fails on its own image"},
		{"docker host that answers nothing", []string{"--docker-host", "tcp://127.0.0.1:1"}, 4, "", "env.runtime fails the gate: code 4, not the not-implemented refusal"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := runCLI(t, runArgs(dir, tc.args...))
			if got.code != tc.code || got.stderr != tc.stderr {
				t.Errorf("%v: code %d, stderr %q; want %d, %q (%s)", tc.args, got.code, got.stderr, tc.code, tc.stderr, tc.why)
			}
		})
	}
}
