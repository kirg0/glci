package bench

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

var (
	sizeBudget         = flag.Int64("size-budget", 0, "budget in bytes of the binary without the docker tag, for the host and for linux/arm64")
	dockerSizeBudget   = flag.Int64("docker-size-budget", 0, "budget in bytes of the binary with the docker tag")
	sizeBaseline       = flag.Int64("size-baseline", 0, "size in bytes of the binary without the docker tag at the previous commit; 0 turns the growth gate off")
	dockerSizeBaseline = flag.Int64("docker-size-baseline", 0, "size in bytes of the binary with the docker tag at the previous commit; 0 turns the growth gate off")
)

func TestBinaryStaysWithinTheBudget(t *testing.T) {
	requireBudgets(t)
	if *sizeBudget <= 0 || *dockerSizeBudget <= 0 {
		t.Fatal("the binary size budgets are given with -args -size-budget and -docker-size-budget")
	}

	tests := []struct {
		metric   string
		tags     []string
		env      []string
		budget   int64
		baseline int64
	}{
		{metric: "binary_size", budget: *sizeBudget, baseline: *sizeBaseline},
		{metric: "binary_size_docker", tags: []string{"-tags", "docker"}, budget: *dockerSizeBudget, baseline: *dockerSizeBaseline},
		{metric: "binary_size_linux_arm64", env: []string{"GOOS=linux", "GOARCH=arm64"}, budget: *sizeBudget},
	}
	dir := testfs.TempDir(t)
	for _, tc := range tests {
		out := filepath.Join(dir, tc.metric)
		args := append([]string{"build"}, tc.tags...)
		args = append(args, "-trimpath", "-ldflags=-s -w", "-o", out, "github.com/kirg0/glci/cmd/glci")
		cmd := exec.Command("go", args...)
		cmd.Env = append(append(os.Environ(), "CGO_ENABLED=0"), tc.env...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, b)
		}
		fi, err := os.Stat(out)
		if err != nil {
			t.Fatal(err)
		}
		size := fi.Size()

		t.Logf("metric: %s = %d bytes (%d MiB, budget %d)", tc.metric, size, size/1048576, tc.budget)
		if size > tc.budget {
			t.Errorf("%s: %d bytes, over the budget of %d", tc.metric, size, tc.budget)
		}
		if tc.baseline > 0 {
			limit := tc.baseline + tc.baseline/10
			t.Logf("metric: %s_baseline = %d bytes (limit %d)", tc.metric, tc.baseline, limit)
			if size > limit {
				t.Errorf("%s: %d bytes, more than 10 %% over the baseline of %d", tc.metric, size, tc.baseline)
			}
		}
	}
}
