package bench

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kirg0/glci/internal/testfs"
)

const (
	wideKeys        = 200_000
	wideBaseKeys    = 50_000
	wideRatioBudget = 8.0
)

func wideRepo(t *testing.T, keys int) string {
	t.Helper()
	var src strings.Builder
	src.WriteString(".wide:\n")
	for i := range keys {
		src.WriteString("  k" + strconv.Itoa(i) + ": v\n")
	}
	src.WriteString("job:\n  script: [make]\n")

	dir := testfs.TempDir(t)
	if err := os.WriteFile(filepath.Join(dir, "big.yml"), []byte(src.String()), 0o600); err != nil {
		t.Fatalf("writing the wide mapping: %v", err)
	}
	config := "version: 1\ngitlab:\n  limits:\n    max_yaml_size_bytes: " + strconv.Itoa(wideKeys*80*4) + "\n"
	if err := os.MkdirAll(filepath.Join(dir, ".glci"), 0o777); err != nil {
		t.Fatalf("creating .glci: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".glci", "config.yml"), []byte(config), 0o600); err != nil {
		t.Fatalf("writing the config: %v", err)
	}
	return dir
}

func TestWideMappingStaysWithinTheBudget(t *testing.T) {
	requireBudgets(t)

	sizes := []int{wideBaseKeys, wideKeys}
	runs := map[int][]string{}
	for _, keys := range sizes {
		runs[keys] = lintArgs(wideRepo(t, keys))
	}
	best := map[int]time.Duration{}
	for range budgetRounds {
		for _, keys := range sizes {
			start := time.Now()
			code, _, stderr := runGLCI(runs[keys])
			d := time.Since(start)
			if code != 0 && code != 4 {
				t.Fatalf("lint of %d keys: exit code = %d, want a resolved pipeline (0 or 4)\nstderr:\n%s", keys, code, stderr)
			}
			best[keys] = minimum(best[keys], d)
		}
	}

	ratio := float64(best[wideKeys]) / float64(best[wideBaseKeys])
	t.Logf("metric: wide_mapping_ratio = %.2f x (budget %.1f x, %d keys %d ms against %d keys %d ms, minimum of %d interleaved runs each)",
		ratio, wideRatioBudget, wideKeys, best[wideKeys].Milliseconds(), wideBaseKeys, best[wideBaseKeys].Milliseconds(), budgetRounds)
	if ratio > wideRatioBudget {
		t.Errorf("a mapping of %d keys costs %.2f x one of %d keys, over the budget of %.1f x", wideKeys, ratio, wideBaseKeys, wideRatioBudget)
	}
}
