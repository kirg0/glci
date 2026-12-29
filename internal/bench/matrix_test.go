package bench

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/testfs"
)

const (
	benchIncludesDir = "../../testdata/bench/includes"
	benchProfiles    = "../../testdata/matrix/bench/config.yml"
	matrixBudget     = 1.5
	budgetRounds     = 5
)

var tenProfiles = []string{
	"push-main", "push-develop", "push-feature", "mr-main", "mr-release",
	"nightly", "web", "api", "trigger", "tag",
}

func benchRepo(tb testing.TB) string {
	tb.Helper()

	dir := testfs.TempDir(tb)
	copyFile(tb, benchFile, filepath.Join(dir, "big.yml"))
	copyFile(tb, benchProfiles, filepath.Join(dir, ".glci", "config.yml"))
	entries, err := os.ReadDir(benchIncludesDir)
	if err != nil {
		tb.Fatalf("reading %s: %v", benchIncludesDir, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			tb.Fatalf("%s holds the directory %s; the copy is flat", benchIncludesDir, e.Name())
		}
		copyFile(tb, filepath.Join(benchIncludesDir, e.Name()), filepath.Join(dir, "includes", e.Name()))
	}

	return dir
}

func copyFile(tb testing.TB, from, to string) {
	tb.Helper()

	src, err := os.ReadFile(filepath.FromSlash(from))
	if err != nil {
		tb.Fatalf("reading %s: %v", from, err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o777); err != nil {
		tb.Fatalf("creating the directory of %s: %v", to, err)
	}
	if err := os.WriteFile(to, src, 0o600); err != nil {
		tb.Fatalf("writing %s: %v", to, err)
	}
}

func baseArgs(command, dir string) []string {
	return []string{command, "-C", dir, "-f", "big.yml", "--no-git", "--gitlab-version=" + gitlabver.LatestKnown().String(), "--output", "json"}
}

func matrixArgs(dir string) []string {
	return append(append(baseArgs("matrix", dir), "--offline"), tenProfiles...)
}

func checkArgs(dir string) []string {
	return append(baseArgs("check", dir), "--offline", "--profile", tenProfiles[0])
}

func runGLCI(args []string) (int, string, string) {
	var out, errOut strings.Builder
	root := cli.NewRootCommand()
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&errOut)
	code := cli.Report(&errOut, root.Execute())

	return code, out.String(), errOut.String()
}

func BenchmarkMatrixTenProfiles(b *testing.B) {
	dir := benchRepo(b)
	args := matrixArgs(dir)
	for b.Loop() {
		runGLCI(args)
	}
}

func BenchmarkCheckOneProfile(b *testing.B) {
	dir := benchRepo(b)
	args := checkArgs(dir)
	for b.Loop() {
		runGLCI(args)
	}
}

type profileStarted struct {
	Profile string `json:"profile"`
	Resolve string `json:"resolve"`
}

func checkBudgetPremise(t *testing.T, dir string) {
	t.Helper()

	code, stdout, stderr := runGLCI(matrixArgs(dir))
	if code != 0 && code != 4 {
		t.Fatalf("matrix exit code = %d, want a resolved set (0 or 4)\nstderr:\n%s", code, stderr)
	}
	var got []profileStarted
	for line := range strings.Lines(stdout) {
		var ev struct {
			Event string         `json:"event"`
			Data  profileStarted `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
		}
		if ev.Event == "profile_started" {
			got = append(got, ev.Data)
		}
	}
	want := make([]profileStarted, 0, len(tenProfiles))
	for i, name := range tenProfiles {
		resolve := "fork"
		if i == 0 {
			resolve = "run"
		}
		want = append(want, profileStarted{Profile: name, Resolve: resolve})
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("profile_started (-want +got):\n%s\nSPEC §25.1 budgets the invariant resolve: one real resolve and nine forks", diff)
	}

	code, _, stderr = runGLCI(checkArgs(dir))
	if code != 0 && code != 4 {
		t.Fatalf("check exit code = %d, want a resolved pipeline (0 or 4)\nstderr:\n%s", code, stderr)
	}
}

func checkIDs(t *testing.T, args []string) map[string]bool {
	t.Helper()

	code, stdout, stderr := runGLCI(args)
	if code != 0 && code != 4 {
		t.Fatalf("%v: exit code = %d\nstderr:\n%s", args, code, stderr)
	}
	ran := map[string]bool{}
	for line := range strings.Lines(stdout) {
		var ev struct {
			Event string `json:"event"`
			Data  struct {
				ID     string `json:"id"`
				Reason string `json:"reason"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("a line of the stream is not JSON: %v\n%s", err, line)
		}
		if ev.Event == "check_result" && ev.Data.Reason != "user_skipped" {
			ran[ev.Data.ID] = true
		}
	}
	if len(ran) == 0 {
		t.Fatalf("%v: the stream holds no check_result", args)
	}

	return ran
}

// ADR-0462 D8: check narrowed to the checks matrix runs
func sameChecksArgs(t *testing.T, dir string) []string {
	t.Helper()

	all, ofMatrix := checkIDs(t, checkArgs(dir)), checkIDs(t, matrixArgs(dir))
	var extra []string
	for id := range all {
		if !ofMatrix[id] {
			extra = append(extra, id)
		}
	}
	slices.Sort(extra)
	if len(extra) == 0 {
		t.Fatal("check runs no check that matrix does not: there is nothing to narrow")
	}
	args := append(checkArgs(dir), "--skip-checks="+strings.Join(extra, ","))
	left := checkIDs(t, args)
	want := maps.Clone(all)
	maps.DeleteFunc(want, func(id string, _ bool) bool { return !ofMatrix[id] })
	if diff := cmp.Diff(want, left); diff != "" {
		t.Fatalf("checks left after --skip-checks (-shared with matrix +left):\n%s", diff)
	}

	return args
}

// Not parallel: a timing shares the machine with nothing else of this package
func TestMatrixOfTenProfilesStaysWithinTheBudget(t *testing.T) {
	if raceDetector {
		t.Skip("the budget is of the build without the race detector")
	}
	if len(tenProfiles) != 10 {
		t.Fatalf("tenProfiles holds %d names; SPEC §25.1 budgets ten", len(tenProfiles))
	}
	if _, err := os.Stat(benchFile); err != nil {
		t.Fatalf("bench file: %v; it is committed, run go run testdata/bench/generate.go testdata/bench if it went missing", err)
	}
	dir := benchRepo(t)
	checkBudgetPremise(t, dir)

	runs := map[string][]string{"check": checkArgs(dir), "matrix": matrixArgs(dir), "same": sameChecksArgs(t, dir)}
	best := map[string]time.Duration{}
	for range budgetRounds {
		for _, name := range []string{"check", "matrix", "same"} {
			start := time.Now()
			runGLCI(runs[name])
			if d := time.Since(start); best[name] == 0 || d < best[name] {
				best[name] = d
			}
		}
	}

	ratio := float64(best["matrix"]) / float64(best["check"])
	t.Logf("matrix of %d profiles = %.2f x one check (%v against %v, the minimum of %d interleaved runs each); budget %.1f x (SPEC §25.1)",
		len(tenProfiles), ratio, best["matrix"], best["check"], budgetRounds, matrixBudget)
	t.Logf("metric: matrix_ratio = %.2f x (budget %.1f x, matrix %d against check %d)",
		ratio, matrixBudget, best["matrix"].Milliseconds(), best["check"].Milliseconds())
	same := float64(best["matrix"]) / float64(best["same"])
	t.Logf("metric: matrix_ratio_same_checks = %.2f x (no budget, matrix %d against check %d)",
		same, best["matrix"].Milliseconds(), best["same"].Milliseconds())
	if ratio > matrixBudget {
		t.Errorf("matrix of %d profiles costs %.2f x one check, over the budget of %.1f x (SPEC §25.1, ADR-0253 D6)",
			len(tenProfiles), ratio, matrixBudget)
	}
}
