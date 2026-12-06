package bench

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	childEnv        = "GLCI_TEST_BENCH_CHILD"
	memStatsEnv     = "GLCI_TEST_BENCH_MEMSTATS"
	startupBudget   = 200 * time.Millisecond
	resolveBudget   = 1000 * time.Millisecond
	checkHotBudget  = 2000 * time.Millisecond
	checkColdBudget = 5000 * time.Millisecond
	peakMemBudget   = 268435456
)

var budgets = flag.Bool("budgets", false, "enforce the absolute time and memory budgets")

func TestMain(m *testing.M) {
	if os.Getenv(childEnv) == "1" {
		code := cli.Execute()
		if path := os.Getenv(memStatsEnv); path != "" {
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			if err := os.WriteFile(path, []byte(strconv.FormatUint(ms.Sys, 10)), 0o600); err != nil {
				fmt.Fprintf(os.Stderr, "write memstats: %v\n", err)
				code = 2
			}
		}
		os.Exit(code)
	}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name == "CI" || strings.HasPrefix(name, "CI_") || strings.HasPrefix(name, "GITLAB_") || strings.HasPrefix(name, "GLCI_") {
			if err := os.Unsetenv(name); err != nil {
				fmt.Fprintf(os.Stderr, "unset %s: %v\n", name, err)
				os.Exit(2)
			}
		}
	}
	os.Exit(m.Run())
}

func requireBudgets(t *testing.T) {
	t.Helper()

	if !*budgets {
		t.Skip("absolute budgets are enforced with -args -budgets")
	}
	if raceDetector {
		t.Skip("the budget is of the build without the race detector")
	}
	if _, err := os.Stat(benchFile); err != nil {
		t.Fatalf("bench file: %v; it is committed, run go run testdata/bench/generate.go testdata/bench if it went missing", err)
	}
}

func childEnviron(cacheDir string, extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name == "CI" || strings.HasPrefix(name, "CI_") || strings.HasPrefix(name, "GITLAB_") || strings.HasPrefix(name, "GLCI_") {
			continue
		}
		env = append(env, kv)
	}

	env = append(env, childEnv+"=1", "GLCI_CACHE_DIR="+cacheDir)

	return append(env, extra...)
}

type childRun struct {
	firstByte time.Duration
	total     time.Duration
}

func runChild(t *testing.T, args, env []string) childRun {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = env
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(stdout)
	if _, err := r.Peek(1); err != nil {
		t.Fatalf("the child wrote nothing to stdout: %v", err)
	}
	first := time.Since(start)
	if _, err := io.Copy(io.Discard, r); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	total := time.Since(start)
	if code := cmd.ProcessState.ExitCode(); code != 0 && code != 4 {
		t.Fatalf("child exit code = %d (%v), want a resolved pipeline (0 or 4)", code, err)
	}

	return childRun{firstByte: first, total: total}
}

func minimum(best, d time.Duration) time.Duration {
	if best == 0 || d < best {
		return d
	}

	return best
}

func TestCheckStaysWithinTheBudget(t *testing.T) {
	requireBudgets(t)

	hotDir := benchRepo(t)
	hotCache := testfs.TempDir(t)
	hotArgs := checkArgs(hotDir)
	runChild(t, hotArgs, childEnviron(hotCache))
	var startup, hot time.Duration
	for range budgetRounds {
		r := runChild(t, hotArgs, childEnviron(hotCache))
		startup = minimum(startup, r.firstByte)
		hot = minimum(hot, r.total)
	}

	var cold time.Duration
	for range budgetRounds {
		dir := benchRepo(t)
		r := runChild(t, checkArgs(dir), childEnviron(testfs.TempDir(t)))
		cold = minimum(cold, r.total)
	}

	t.Logf("metric: startup_time = %d ms (budget %d ms, minimum of %d runs)", startup.Milliseconds(), startupBudget.Milliseconds(), budgetRounds)
	t.Logf("metric: check_hot_time = %d ms (budget %d ms, minimum of %d runs)", hot.Milliseconds(), checkHotBudget.Milliseconds(), budgetRounds)
	t.Logf("metric: check_cold_time = %d ms (budget %d ms, minimum of %d runs)", cold.Milliseconds(), checkColdBudget.Milliseconds(), budgetRounds)
	if startup > startupBudget {
		t.Errorf("first output after %v, over the budget of %v", startup, startupBudget)
	}
	if hot > checkHotBudget {
		t.Errorf("hot check took %v, over the budget of %v", hot, checkHotBudget)
	}
	if cold > checkColdBudget {
		t.Errorf("cold check took %v, over the budget of %v", cold, checkColdBudget)
	}
}

func TestResolveStaysWithinTheBudget(t *testing.T) {
	requireBudgets(t)

	dir := benchRepo(t)
	args := lintArgs(dir)
	var best time.Duration
	for range budgetRounds {
		start := time.Now()
		code, _, stderr := runGLCI(args)
		d := time.Since(start)
		if code != 0 && code != 4 {
			t.Fatalf("lint exit code = %d, want a resolved pipeline (0 or 4)\nstderr:\n%s", code, stderr)
		}
		best = minimum(best, d)
	}

	t.Logf("metric: resolve_time = %d ms (budget %d ms, minimum of %d runs)", best.Milliseconds(), resolveBudget.Milliseconds(), budgetRounds)
	if best > resolveBudget {
		t.Errorf("phases 1-8 took %v, over the budget of %v", best, resolveBudget)
	}
}

func TestPeakMemoryStaysWithinTheBudget(t *testing.T) {
	requireBudgets(t)

	dir := benchRepo(t)
	stats := filepath.Join(testfs.TempDir(t), "memstats")
	runChild(t, checkArgs(dir), childEnviron(testfs.TempDir(t), memStatsEnv+"="+stats))
	raw, err := os.ReadFile(stats)
	if err != nil {
		t.Fatalf("the child left no memory statistics: %v", err)
	}
	peak, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		t.Fatalf("memory statistics %q: %v", raw, err)
	}

	t.Logf("metric: peak_memory = %d bytes (%d MiB, budget %d)", peak, peak/1048576, peakMemBudget)
	if peak > peakMemBudget {
		t.Errorf("peak memory %d bytes, over the budget of %d", peak, peakMemBudget)
	}
}
