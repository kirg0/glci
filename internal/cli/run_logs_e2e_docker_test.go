//go:build docker

package cli_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestE2ERunPrefixesTheConsoleLinesAndWritesTheJobLog(t *testing.T) {
	t.Parallel()
	requireRealDaemon(t)

	const config = "stages: [one]\ndefault:\n  image: alpine:3\nok:\n  stage: one\n  script:\n    - echo zzz-$(echo container)-output\n"
	pipeline := int(time.Now().UnixNano()%900_000_000) + 1_000_000
	root := e2eGitRepo(t, config)
	got := runCLI(t, []string{
		"run", "-C", root, "--source", "push", "--ref", "main",
		"--docker-host", e2eEndpoint(), "--pull", "never",
		"--skip-checks", "reg.auth,reg.ratelimit",
		"--pipeline-id", strconv.Itoa(pipeline),
	})
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if !strings.Contains(got.stderr, "[ok] zzz-container-output\n") {
		t.Errorf("stderr lacks the prefixed line \"[ok] zzz-container-output\" (ADR-0322 D3):\n%s", got.stderr)
	}
	file, err := os.ReadFile(filepath.Join(root, ".glci", "logs", strconv.Itoa(pipeline), "ok.log"))
	if err != nil {
		t.Fatalf("reading the job log (ADR-0322 D4): %v", err)
	}
	if !strings.Contains(string(file), "zzz-container-output\n") || strings.Contains(string(file), "[ok]") {
		t.Errorf("job log = %q, want the container's line without the console prefix (ADR-0322 D2)", file)
	}
}
