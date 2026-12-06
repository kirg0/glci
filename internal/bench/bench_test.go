package bench

import (
	"os"
	"testing"
)

const benchFile = "../../testdata/bench/big.yml"

func lintArgs(dir string) []string {
	return append(baseArgs("lint", dir), "--offline")
}

func BenchmarkResolve(b *testing.B) {
	dir := benchRepo(b)
	for b.Loop() {
		runGLCI(lintArgs(dir))
	}
}

func TestBenchFileExists(t *testing.T) {
	t.Parallel()

	info, err := os.Stat(benchFile)
	if err != nil {
		t.Skipf("bench file not found: %v (run go run testdata/bench/generate.go testdata/bench)", err)
	}

	if info.Size() < 100_000 {
		t.Errorf("bench file too small: %d bytes (expected ~500 KB for 5000 lines)", info.Size())
	}

	content, err := os.ReadFile(benchFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := 0
	for _, b := range content {
		if b == '\n' {
			lines++
		}
	}
	if lines < 4500 {
		t.Errorf("bench file has %d lines, expected ~5000", lines)
	}

	includes, err := os.ReadDir(benchIncludesDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(includes) != 50 {
		t.Errorf("%s holds %d files, want 50", benchIncludesDir, len(includes))
	}
}
