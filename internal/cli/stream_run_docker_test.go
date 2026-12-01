//go:build docker

package cli_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/testfs"
)

const runStreamPipeline = 7331001

type runStreamRun struct {
	root string
	got  cliRun
}

func runStreamArgs(root string, extra ...string) []string {
	args := []string{
		"run", "-C", root, "--source", "push", "--ref", "main",
		"--docker-host", e2eEndpoint(), "--pull", "never",
		"--skip-checks", "reg.auth,reg.ratelimit",
		"--pipeline-id", strconv.Itoa(runStreamPipeline),
		"--concurrency", "1", "--non-interactive",
	}

	return append(args, extra...)
}

func runStreamRepo(t *testing.T) string {
	t.Helper()

	root := e2eGitRepo(t, runStreamConfig)
	if err := os.MkdirAll(filepath.Join(root, ".glci"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".glci", "config.yml"), []byte(runStreamLocalConfig), 0o600); err != nil {
		t.Fatalf("writing .glci/config.yml: %v", err)
	}
	writeSecretStore(t, root, secretsMaster, map[string]string{"ZZZ_RUN_TOKEN": runStreamSecret})

	return root
}

func runStream(t *testing.T, extra ...string) runStreamRun {
	t.Helper()

	root := runStreamRepo(t)
	got := runCLI(t, runStreamArgs(root, extra...))
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", got.code, got.stdout, got.stderr)
	}

	return runStreamRun{root: root, got: got}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestRunStreamMatchesTheGolden(t *testing.T) {
	skipOnTerminal(t)
	requireRealDaemon(t)
	t.Setenv("GLCI_MASTER_PASSWORD", secretsMaster)

	first := runStream(t, "--output", "json")
	second := runStream(t, "--output", "json")
	one := projectRunStream(t, normaliseGoldenStream(t, first.got.stdout, first.root))
	two := projectRunStream(t, normaliseGoldenStream(t, second.got.stdout, second.root))
	if diff := cmp.Diff(one, two); diff != "" {
		t.Errorf("two runs of the same input differ (-first +second):\n%s", diff)
	}
	checkRunStream(t, one)
	if t.Failed() {
		return
	}

	golden := filepath.Join(streamGoldenDir, runStreamName+".ndjson")
	if *update {
		if err := os.WriteFile(golden, []byte(one), 0o644); err != nil {
			t.Fatalf("writing the golden: %v", err)
		}

		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("reading the golden: %v; it is written by `go test -tags docker ./internal/cli -run TestRunStreamMatchesTheGolden -update`", err)
	}
	if diff := cmp.Diff(string(want), one); diff != "" {
		t.Errorf("stream (-golden +got):\n%s\na changed stream is a changed contract (SPEC §16.1): only fields may be added after 0.1", diff)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestRunConsoleAndLogFileKeepTheirMaskedLinesWhileTheStreamCarriesTheEvents(t *testing.T) {
	skipOnTerminal(t)
	requireRealDaemon(t)
	t.Setenv("GLCI_MASTER_PASSWORD", secretsMaster)

	r := runStream(t, "--output", "json")
	for _, line := range []string{"[first] out [MASKED]\n", "[first] err [MASKED]\n", "[second] second-ok\n"} {
		if !strings.Contains(r.got.stderr, line) {
			t.Errorf("stderr lacks %q (ADR-0323 D7: the console is on stderr under --output json):\n%s", line, r.got.stderr)
		}
	}
	if strings.Contains(r.got.stdout, "[first]") {
		t.Errorf("stdout carries console lines (ADR-0323 D7):\n%s", r.got.stdout)
	}
	for name, text := range map[string]string{"stdout": r.got.stdout, "stderr": r.got.stderr} {
		if strings.Contains(text, runStreamSecret) {
			t.Errorf("%s holds the masked value", name)
		}
	}
	file, err := os.ReadFile(filepath.Join(r.root, ".glci", "logs", strconv.Itoa(runStreamPipeline), "first.log"))
	if err != nil {
		t.Fatalf("reading the job log: %v", err)
	}
	if !strings.Contains(string(file), "out [MASKED]\n") || strings.Contains(string(file), runStreamSecret) {
		t.Errorf("job log = %q, want the masked line and no secret", file)
	}
}

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestRunPlainOutputPrintsNoJobEventsAndJSONFileCarriesThem(t *testing.T) {
	skipOnTerminal(t)
	requireRealDaemon(t)
	t.Setenv("GLCI_MASTER_PASSWORD", secretsMaster)

	plain := runStream(t)
	for _, kind := range []string{"job_started", "job_log", "job_finished"} {
		if strings.Contains(plain.got.stdout+plain.got.stderr, kind) {
			t.Errorf("plain output mentions %s (ADR-0323 D7: plain prints no job_* events):\n%s\n%s", kind, plain.got.stdout, plain.got.stderr)
		}
	}
	if !strings.Contains(plain.got.stderr, "[first] out [MASKED]\n") {
		t.Errorf("control: plain stderr lacks the console line:\n%s", plain.got.stderr)
	}

	path := filepath.Join(testfs.TempDir(t), "events.ndjson")
	withFile := runStream(t, "--json", path)
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the --json file: %v", err)
	}
	checkRunStream(t, string(file))
	for _, kind := range []string{"job_started", "job_log", "job_finished"} {
		if strings.Contains(withFile.got.stdout+withFile.got.stderr, kind) {
			t.Errorf("--json PATH puts %s into the plain output (ADR-0323 D7)", kind)
		}
	}
}
