//go:build docker

package cli_test

import (
	"context"
	"encoding/json"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kiril/glci/internal/testfs"
)

const e2eImage = "alpine:3"

func e2eEndpoint() string {
	if runtime.GOOS == "windows" {
		return "npipe:////./pipe/docker_engine"
	}

	return "unix:///var/run/docker.sock"
}

func e2eDocker(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := osexec.CommandContext(ctx, "docker", args...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "DOCKER_HOST=") })
	out, err := cmd.CombinedOutput()

	return strings.TrimSpace(string(out)), err
}

func requireRealDaemon(t *testing.T) {
	t.Helper()

	for _, bin := range []string{"docker", "git"} {
		if _, err := osexec.LookPath(bin); err != nil {
			t.Skipf("%s is not on PATH (%v); the end-to-end run is obligatory in the Linux CI job", bin, err)
		}
	}
	if out, err := e2eDocker("info", "--format", "{{.ServerVersion}}"); err != nil {
		t.Skipf("no docker daemon answers (%v: %s); the end-to-end run is obligatory in the Linux CI job", err, out)
	}
	if out, err := e2eDocker("image", "inspect", e2eImage, "--format", "{{.Id}}"); err != nil {
		t.Skipf("image %s is not present locally (%v: %s); run `docker pull %s`, the run below uses --pull never", e2eImage, err, out, e2eImage)
	}
}

func e2eGitRepo(t *testing.T, config string) string {
	t.Helper()

	root := testfs.TempDir(t)
	if err := os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte(config), 0o600); err != nil {
		t.Fatalf("writing .gitlab-ci.yml: %v", err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "zzz@example.invalid"},
		{"config", "user.name", "zzz"},
		{"config", "commit.gpgsign", "false"},
		{"remote", "add", "origin", "https://example.invalid/zzz/proj.git"},
		{"add", "-A"},
		{"commit", "-q", "-m", "zzz fixture"},
	} {
		if out, err := osexec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}

	return root
}

func TestE2ERunExitCodeFollowsTheJobAndTheContainerOutputGoesToStderr(t *testing.T) {
	t.Parallel()

	const passing = "stages: [one]\ndefault:\n  image: alpine:3\nok:\n  stage: one\n  script:\n    - echo zzz-$(echo container)-output\n"
	const failing = "stages: [one]\ndefault:\n  image: alpine:3\nbad:\n  stage: one\n  script:\n    - echo zzz-$(echo container)-output\n    - exit 3\n"
	allowing := func(exitCodes string) string {
		return "stages: [one]\ndefault:\n  image: alpine:3\nbad:\n  stage: one\n  script:\n    - echo zzz-$(echo container)-output\n    - exit 137\n  allow_failure:\n    exit_codes: [" + exitCodes + "]\n"
	}
	tests := []struct {
		name   string
		config string
		code   int
		warns  string
		why    string
	}{
		{"every job passes", passing, 0, "", "SPEC §4.3: code 0 when the pipeline ran clean"},
		{"a script exits 3", failing, 1, "", "SPEC §4.3: a failed job is code 1, whatever the script's own code"},
		{"exit 137 is an allowed exit code", allowing("137"), 0, "failed, allowed to fail", "SPEC §13.2: allow_failure exit_codes lets the listed code through with a warning"},
		{"exit 137 is not an allowed exit code", allowing("1"), 1, "", "SPEC §13.2: a code outside the list is a plain failure"},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requireRealDaemon(t)

			pipeline := int(time.Now().UnixNano()%900_000_000) + 1_000_000 + i
			root := e2eGitRepo(t, tc.config)
			got := runCLI(t, []string{
				"run", "-C", root, "--source", "push", "--ref", "main",
				"--docker-host", e2eEndpoint(), "--pull", "never",
				"--skip-checks", "reg.auth,reg.ratelimit",
				"--pipeline-id", strconv.Itoa(pipeline),
			})
			if got.code != tc.code {
				t.Errorf("exit code = %d, want %d (%s)\nstderr: %s", got.code, tc.code, tc.why, got.stderr)
			}
			if has := strings.Contains(got.stderr, "allowed to fail"); has != (tc.warns != "") {
				t.Errorf("stderr holds the allowed-failure warning = %t, want %t (%s)\nstderr: %s", has, tc.warns != "", tc.why, got.stderr)
			}
			if !strings.Contains(got.stderr, "zzz-container-output") {
				t.Errorf("stderr lacks the container's line (ADR-0318 D9):\n%s", got.stderr)
			}
			if strings.Contains(got.stdout, "zzz-container-output") {
				t.Errorf("stdout carries the container's line (ADR-0318 D9): stdout is the report's:\n%s", got.stdout)
			}
			out, err := e2eDocker("ps", "-a", "-q",
				"--filter", "label=io.glci.managed=true",
				"--filter", "label=io.glci.pipeline="+strconv.Itoa(pipeline))
			if err != nil || out != "" {
				t.Errorf("docker ps for pipeline %d = %q, %v, want no container left", pipeline, out, err)
			}
		})
	}
}

func TestE2ERunAllowedFailureRidesTheJSONStreamAsAnErrorEventWithoutACode(t *testing.T) {
	t.Parallel()
	requireRealDaemon(t)

	const config = "stages: [one]\ndefault:\n  image: alpine:3\nbad:\n  stage: one\n  script:\n    - exit 137\n  allow_failure:\n    exit_codes: [137]\n"
	pipeline := int(time.Now().UnixNano()%900_000_000) + 1_000_000 + 7
	got := runCLI(t, []string{
		"run", "-C", e2eGitRepo(t, config), "--source", "push", "--ref", "main",
		"--docker-host", e2eEndpoint(), "--pull", "never",
		"--skip-checks", "reg.auth,reg.ratelimit",
		"--pipeline-id", strconv.Itoa(pipeline), "--output", "json",
	})

	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstderr: %s", got.code, got.stderr)
	}
	if want := []string{`job "bad": failed, allowed to fail`}; !slices.Equal(errorMessages(t, got.stdout), want) {
		t.Errorf("error events = %q, want %q", errorMessages(t, got.stdout), want)
	}
	for i, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				Code *string `json:"code"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d is not JSON: %v", i+1, err)
		}
		if ev.Event == "error" && (ev.Data.Code == nil || *ev.Data.Code != "") {
			t.Errorf("line %d: error event code = %v, want the empty string", i+1, ev.Data.Code)
		}
	}
}
