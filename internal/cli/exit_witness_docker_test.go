//go:build docker

package cli_test

import (
	"strconv"
	"testing"
	"time"
)

const failingJobConfig = "stages: [one]\ndefault:\n  image: alpine:3\nbad:\n  stage: one\n  script:\n    - exit 3\n"

func runnerAwaiting() map[int]string {
	return nil
}

func failingJobArgs(dir string) []string {
	pipeline := int(time.Now().UnixNano()%900_000_000) + 1_000_000

	return []string{
		"run", "-C", dir, "--no-git", "--source", "push", "--ref", "main",
		"--workspace", "shared", "--concurrency", "1",
		"--docker-host", e2eEndpoint(), "--pull", "never",
		"--skip-checks", "reg.auth,reg.ratelimit",
		"--var", "CI_PROJECT_DIR=/builds/zzz/proj",
		"--pipeline-id", strconv.Itoa(pipeline),
		"--output", "json",
	}
}

func runnerWitnesses() []exitWitness {
	return []exitWitness{
		{
			name:    "run on a job whose script exits 3",
			why:     "SPEC §4.3: code 1 is a failed job",
			command: "run",
			files:   map[string]string{".gitlab-ci.yml": failingJobConfig},
			args:    failingJobArgs,
			premise: map[string]string{"env.runtime": "pass"},
			code:    1,
			stderr:  "$ exit 3",
			skip:    requireRealDaemon,
		},
	}
}

func runnerMatrixRuns() []matrixRun {
	return []matrixRun{
		{
			name: "a job whose script exits 3",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				requireRealDaemon(t)
				writeTree(t, dir, map[string]string{".gitlab-ci.yml": failingJobConfig})
			},
			argv: failingJobArgs,
			code: 1,
		},
	}
}
