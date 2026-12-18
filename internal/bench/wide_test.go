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

const wideKeys = 200_000

func TestWideMappingStaysWithinTheBudget(t *testing.T) {
	requireBudgets(t)

	var src strings.Builder
	src.WriteString(".wide:\n")
	for i := range wideKeys {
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

	t.Logf("metric: wide_mapping_time = %d ms (budget %d ms, %d keys, %d bytes, minimum of %d runs)", best.Milliseconds(), resolveBudget.Milliseconds(), wideKeys, src.Len(), budgetRounds)
	if best > resolveBudget {
		t.Errorf("a mapping of %d keys took %v, over the budget of %v", wideKeys, best, resolveBudget)
	}
}
