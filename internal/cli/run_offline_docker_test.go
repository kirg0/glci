//go:build docker

package cli_test

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRunOfflineWithAnAbsentImageEndsWithCode3(t *testing.T) {
	t.Parallel()
	requireRealDaemon(t)

	const image = "glci-does-not-exist.invalid/zzz:1"
	root := e2eGitRepo(t, "zzz:\n  image: "+image+"\n  script: [echo zzz]\n")
	pipeline := int(time.Now().UnixNano()%900_000_000) + 1_000_000

	got := runCLI(t, []string{
		"run", "-C", root, "--source", "push", "--ref", "main",
		"--docker-host", e2eEndpoint(), "--offline",
		"--skip-checks", "reg.auth,reg.ratelimit",
		"--pipeline-id", strconv.Itoa(pipeline),
	})

	if got.code != 3 {
		t.Errorf("exit code = %d, want 3 (SPEC 4.6 row of run lists 3; a failure before the job starts is a system failure)\nstderr: %s", got.code, got.stderr)
	}
	if want := `image "` + image + `" is not present locally, and --offline pulls no image`; !strings.Contains(got.stderr, want) {
		t.Errorf("stderr = %q, want it to hold %q", got.stderr, want)
	}
}
