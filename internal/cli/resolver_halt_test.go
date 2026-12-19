package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/kirg0/glci/internal/testfs"
)

func TestAnExtendsFailureStopsTheResolverBeforeLaterPhases(t *testing.T) {
	t.Parallel()

	const src = "a:\n  extends: b\nb:\n  extends: a\nc:\n  script: !reference [.nope, script]\n"
	for _, args := range [][]string{{"lint"}, {"dump", "--form", "merged"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, src)

			got := runCLI(t, append(append([]string{}, args...), "-f", path))
			if got.code != 2 {
				t.Errorf("exit code = %d, want 2 (stdout: %q, stderr: %q)", got.code, got.stdout, got.stderr)
			}
			if !strings.Contains(got.stderr, "cfg.extends:") {
				t.Errorf("stderr = %q, want cfg.extends", got.stderr)
			}
			for _, banned := range []string{"cfg.reference:", "cfg.script:"} {
				if strings.Contains(got.stderr, banned) {
					t.Errorf("stderr = %q, want no %s: the resolver stopped at phase 4", got.stderr, banned)
				}
			}
			if args[0] == "dump" && got.stdout != "" {
				t.Errorf("stdout = %q, want no document", got.stdout)
			}
		})
	}
}

func TestJobsPastTheParallelLimitAreRefusedAndTheirNeedsAreNotChecked(t *testing.T) {
	t.Parallel()

	const src = "" +
		"a: {stage: build, parallel: 9000, script: [x]}\n" +
		"b: {stage: build, parallel: 9000, script: [x]}\n" +
		"c: {stage: test, needs: [a, b], script: [x]}\n"
	tests := []struct {
		name string
		args []string
	}{
		{name: "lint", args: []string{"lint"}},
		{name: "list", args: []string{"list"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(testfs.TempDir(t), "ci.yml")
			writeFile(t, path, src)

			got := runCLI(t, append(append([]string{}, tt.args...), "-f", path))
			if got.code != 2 {
				t.Errorf("exit code = %d, want 2 (stdout: %q, stderr: %q)", got.code, got.stdout, got.stderr)
			}
			out := got.stdout + got.stderr
			for _, want := range []string{
				"cfg.schema: jobs:a:parallel config must be less than or equal to 200",
				"cfg.schema: jobs:b:parallel config must be less than or equal to 200",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("output = %q, want %q", out, want)
				}
			}
			for _, banned := range []string{"cfg.needs", "undefined need", "cfg.limits"} {
				if strings.Contains(out, banned) {
					t.Errorf("output = %q, want no %q", out, banned)
				}
			}
		})
	}
}
